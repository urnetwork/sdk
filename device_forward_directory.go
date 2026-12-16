//go:build !js

// Forwarding storage has one owner per process. The owner keeps its lease until the
// forwarding jobs and the bridges that use the store have stopped.

package sdk

import (
	"context"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var errDeviceForwardDirectoryUnavailable = errors.New("the forwarding state directory could not be opened")

type deviceForwardPath struct {
	path      string
	anchor    string
	ancestor  os.FileInfo
	remainder string
}

// Resolve existing aliases while leaving missing directories for the admitted owner to create.
func resolveDeviceForwardPath(path string) (deviceForwardPath, error) {
	var remainder string
	for path = filepath.Clean(path); ; path = filepath.Dir(path) {
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil {
			info, err := os.Stat(resolved)
			// Load the identity here, since SameFile would otherwise do I/O on Windows.
			if err != nil || !info.IsDir() || !os.SameFile(info, info) {
				return deviceForwardPath{}, errDeviceForwardDirectoryUnavailable
			}
			return deviceForwardPath{
				path: filepath.Join(resolved, remainder), anchor: resolved, ancestor: info, remainder: remainder,
			}, nil
		}
		if !errors.Is(err, fs.ErrNotExist) || path == filepath.Dir(path) {
			return deviceForwardPath{}, errDeviceForwardDirectoryUnavailable
		}
		// An existing path that could not resolve may be a dangling link. Claiming its
		// unresolved name would allow another owner to reach the same store later.
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return deviceForwardPath{}, errDeviceForwardDirectoryUnavailable
		}
		remainder = filepath.Join(filepath.Base(path), remainder)
	}
}

func (self deviceForwardPath) sameDirectory(other deviceForwardPath) bool {
	return self.path == other.path || (self.remainder == other.remainder && os.SameFile(self.ancestor, other.ancestor))
}

type deviceForwardDirectory struct {
	state, store deviceForwardPath
	stateRoot    *os.Root
	root         *os.Root
	ops          *deviceForwardFileOps
	active       bool
	done         chan struct{}
	wakes        map[*deviceForwardDirectoryWake]struct{}
	avoid        atomic.Pointer[[]netip.Prefix]
}

type deviceForwardDirectoryWake struct{ run func() }

var deviceForwardDirectories struct {
	sync.Mutex
	owners []*deviceForwardDirectory
}

// A pending request keeps its original resolved target through retries.
type deviceForwardDirectoryRequest struct {
	state, store deviceForwardPath
}

func newDeviceForwardDirectoryRequest(stateDir string) (deviceForwardDirectoryRequest, error) {
	state, err := resolveDeviceForwardPath(stateDir)
	if err != nil {
		return deviceForwardDirectoryRequest{}, err
	}
	store, err := resolveDeviceForwardPath(filepath.Join(state.path, deviceForwardDirectoryName))
	if err != nil {
		return deviceForwardDirectoryRequest{}, err
	}
	return deviceForwardDirectoryRequest{state: state, store: store}, nil
}

// Try reserves the intended paths, opens the real directories, and checks their identities before
// admitting forwarding. Missing aliases may resolve to the same directory after creation.
func (self deviceForwardDirectoryRequest) try(ctx context.Context) (*deviceForwardDirectory, *deviceForwardDirectory, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	candidate := &deviceForwardDirectory{state: self.state, store: self.store, done: make(chan struct{})}
	deviceForwardDirectories.Lock()
	for _, owner := range deviceForwardDirectories.owners {
		if owner.state.sameDirectory(self.state) || owner.store.sameDirectory(self.store) {
			deviceForwardDirectories.Unlock()
			return nil, owner, nil
		}
	}
	deviceForwardDirectories.owners = append(deviceForwardDirectories.owners, candidate)
	deviceForwardDirectories.Unlock()
	keep := false
	defer func() {
		if !keep {
			candidate.finish()
		}
	}()
	if err := candidate.open(self); err != nil {
		return nil, nil, err
	}
	deviceForwardDirectories.Lock()
	defer deviceForwardDirectories.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	for _, owner := range deviceForwardDirectories.owners {
		if owner != candidate && owner.active &&
			(owner.state.sameDirectory(candidate.state) || owner.store.sameDirectory(candidate.store)) {
			return nil, owner, nil
		}
	}
	candidate.active = true
	keep = true
	return candidate, nil, nil
}

// open prepares descriptor-relative I/O. A pending path whose captured identity changed must reopen.
func (self *deviceForwardDirectory) open(request deviceForwardDirectoryRequest) error {
	anchor, err := os.OpenRoot(request.state.anchor)
	if err != nil {
		return errDeviceForwardDirectoryUnavailable
	}
	defer anchor.Close()
	anchorInfo, err := anchor.Stat(".")
	if err != nil || !os.SameFile(anchorInfo, request.state.ancestor) {
		return errDeviceForwardDirectoryUnavailable
	}
	stateRoot, err := openDeviceForwardRoot(anchor, request.state.remainder, request.state.remainder != "")
	if err != nil {
		return errDeviceForwardDirectoryUnavailable
	}
	self.stateRoot = stateRoot
	state, err := request.state.opened(stateRoot)
	if err != nil {
		return err
	}
	root, err := openDeviceForwardRoot(stateRoot, deviceForwardDirectoryName, request.store.remainder != "")
	if err != nil {
		return errDeviceForwardDirectoryUnavailable
	}
	store, err := request.store.opened(root)
	if err != nil {
		root.Close()
		return err
	}
	deviceForwardDirectories.Lock()
	self.state, self.store, self.root = state, store, root
	self.ops = newDeviceForwardRootOps(root)
	deviceForwardDirectories.Unlock()
	return nil
}

func openDeviceForwardRoot(ancestor *os.Root, path string, create bool) (*os.Root, error) {
	if path == "" {
		return ancestor.OpenRoot(".")
	}
	if !create {
		return ancestor.OpenRoot(path)
	}
	root := ancestor
	for _, name := range strings.Split(filepath.ToSlash(path), "/") {
		child, err := openLexicalDeviceForwardRoot(root, name)
		if root != ancestor {
			root.Close()
		}
		if err != nil {
			return nil, err
		}
		root = child
	}
	return root, nil
}

// A component that was absent when the request was captured may be created at its
// lexical name. Check both observations against the opened directory handle.
func openLexicalDeviceForwardRoot(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	missing := errors.Is(err, fs.ErrNotExist)
	if missing {
		if err := parent.Mkdir(name, LocalStorageDirectoryPermissions); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		info, err = parent.Lstat(name)
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || !os.SameFile(info, info) {
		return nil, errDeviceForwardDirectoryUnavailable
	}
	root, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	opened, openedErr := root.Stat(".")
	current, currentErr := parent.Lstat(name)
	if openedErr != nil || currentErr != nil || !current.IsDir() || current.Mode()&os.ModeSymlink != 0 ||
		!os.SameFile(opened, info) || !os.SameFile(opened, current) {
		root.Close()
		return nil, errDeviceForwardDirectoryUnavailable
	}
	if missing {
		if err := newDeviceForwardRootOps(parent).syncDir("."); err != nil {
			root.Close()
			return nil, err
		}
	}
	return root, nil
}

func (self deviceForwardPath) opened(root *os.Root) (deviceForwardPath, error) {
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(info, info) || (self.remainder == "" && !os.SameFile(info, self.ancestor)) {
		return deviceForwardPath{}, errDeviceForwardDirectoryUnavailable
	}
	return deviceForwardPath{path: self.path, anchor: self.path, ancestor: info}, nil
}

func (self deviceForwardDirectoryRequest) wait(ctx context.Context, timeout time.Duration) (*deviceForwardDirectory, *deviceForwardDirectory, error) {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		owner, busy, err := self.try(ctx)
		if err != nil || owner != nil {
			return owner, nil, err
		}
		select {
		case <-busy.done:
			if err := waitCtx.Err(); err != nil {
				return nil, busy, err
			}
		case <-waitCtx.Done():
			return nil, busy, waitCtx.Err()
		}
	}
}

// watchRelease arms a one-shot wake without keeping a pending device's wait worker alive.
func (self *deviceForwardDirectory) watchRelease(run func()) func() {
	deviceForwardDirectories.Lock()
	defer deviceForwardDirectories.Unlock()
	select {
	case <-self.done:
		return nil
	default:
	}
	if self.wakes == nil {
		self.wakes = map[*deviceForwardDirectoryWake]struct{}{}
	}
	wake := &deviceForwardDirectoryWake{run: run}
	self.wakes[wake] = struct{}{}
	return func() {
		deviceForwardDirectories.Lock()
		defer deviceForwardDirectories.Unlock()
		delete(self.wakes, wake)
	}
}

func (self *deviceForwardDirectory) finish() {
	if self.root != nil {
		self.root.Close()
	}
	if self.stateRoot != nil {
		self.stateRoot.Close()
	}
	deviceForwardDirectories.Lock()
	var wakes map[*deviceForwardDirectoryWake]struct{}
	if i := slices.Index(deviceForwardDirectories.owners, self); i >= 0 {
		deviceForwardDirectories.owners = slices.Delete(deviceForwardDirectories.owners, i, i+1)
		wakes, self.wakes = self.wakes, nil
		close(self.done)
	}
	deviceForwardDirectories.Unlock()
	for wake := range wakes {
		wake.run()
	}
}
