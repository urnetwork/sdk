//go:build !js

// The VPN component's forwarding store (DESIGN-DETAILS 4.2.2's store; §18.6's posture row; owner decision 197;
// SDK-M8-16): one directory per network under the component's own container, never an app group, every record sealed
// under the network's forwarding root key by device.NewSealedPostureStore, so a copy of the files opens to nothing.
//
//	<ForwardStateDir>/fwd/networks                 the networks with a forwarding role here, in the order they joined,
//	                                               which the router takes a colliding block by (§17.4); ids only
//	<ForwardStateDir>/fwd/<network_id hex>/        the network's records, each sealed:
//	  posture/<name>                               device.PostureStore's records: manifest, base entry, rows, state
//	  genesis, compiled, log/<n>, rows/<sha256>,   the Forwarder's records (sidecar.ForwarderStore)
//	  head/<version>-<sha256>, gen/<g>
//	  setup                                        the ForwardingHandOff without its token
//	  name-zones                                   the zones the private names answer under, as the app last handed them
//	  stores                                       once the component moved between a Community network's stores: the
//	                                               genesis hashes of those it followed, the first's records named as above
//	  at-<genesis8>-posture/<name>,                another store's posture and Forwarder's records
//	  at-<genesis8>-genesis, ...
//
// A record is replaced whole: temp, fsync, rename and the directory fsynced, so a kill leaves the old record or the new
// one. Rows stream through the seal in 64 KiB chunks both ways; the Forwarder's writes go through Create, which the
// adapter holds whole until Commit, as the Forwarder writes a record it holds whole already.
//
// A head's signing keys go through CreateBatched instead (sidecar.ForwarderBatchStore; QD-1837): each is still sealed,
// written to a temp file and renamed in whole, but only handed toward the drive (internal/storesync's Member: fsync(2)
// on darwin, nothing on Linux and Android, FlushFileBuffers on Windows) with its directory not flushed, and the
// Forwarder's SyncBatch then makes every record under the network's directory durable at once (storesync's Sync: one
// F_FULLFSYNC on darwin after fsync(2) on each directory, one syncfs on Linux and Android). The format is the same.
//
// Absent means only that nothing was ever written under the name: a directory that exists and cannot be read fails
// every call, which a posture restores as pending, never legacy (DP1). Logs name no path, since a path names the
// network (I-13). Untagged: the tunnel links it. Safe for concurrent use.

package sdk

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"

	"github.com/urnetwork/sdk/internal/storesync"
)

// The store's layout's names (the file's comment). Format values.
const (
	deviceForwardDirectoryName    = "fwd"
	deviceForwardNetworksFileName = "networks"
	deviceForwardPosturePrefix    = "posture/"
	deviceForwardSetupName        = "setup"
	deviceForwardNameZonesName    = "name-zones"
	deviceForwardStoresName       = "stores"
	deviceForwardStorePrefix      = "at-"
	deviceForwardTempPrefix       = ".tmp-"
)

// What one segment of a record's name may be: lowercase letters, digits and dashes, starting with a letter or digit.
var deviceForwardSegmentPattern = &lazyRegexp{expression: `^[a-z0-9][a-z0-9-]{0,127}$`}

type deviceForwardFileOps struct {
	open      func(string) (*os.File, error)
	openFile  func(string, int, os.FileMode) (*os.File, error)
	readDir   func(string) ([]os.DirEntry, error)
	readFile  func(string) ([]byte, error)
	stat      func(string) (os.FileInfo, error)
	mkdir     func(string, os.FileMode) error
	rename    func(string, string) error
	remove    func(string) error
	removeAll func(string) error
	syncDir   func(string) error
	// flushes a record's temp file before its rename: F_FULLFSYNC on darwin
	syncFile func(*os.File) error
	// hands a batched record's temp file to the drive before its rename (storesync.Member)
	syncBatchedFile func(*os.File) error
	// makes every record under the network's directory durable, the batch's sync (storesync.Sync)
	syncBatch func(string) error
}

var deviceForwardPathOps = &deviceForwardFileOps{
	open: os.Open, openFile: os.OpenFile, readDir: os.ReadDir, readFile: os.ReadFile,
	stat: os.Stat, mkdir: os.Mkdir, rename: os.Rename, remove: os.Remove, removeAll: os.RemoveAll,
	syncDir: syncSdkPostureDirectory, syncFile: (*os.File).Sync, syncBatchedFile: storesync.Member,
	syncBatch: func(directory string) error {
		return storesync.Sync(os.Open, os.ReadDir, directory)
	},
}

func newDeviceForwardRootOps(root *os.Root) *deviceForwardFileOps {
	readDir := func(path string) ([]os.DirEntry, error) {
		return fs.ReadDir(root.FS(), filepath.ToSlash(path))
	}
	return &deviceForwardFileOps{
		open: root.Open, openFile: root.OpenFile, readFile: root.ReadFile,
		stat: root.Stat, mkdir: root.Mkdir, rename: root.Rename, remove: root.Remove, removeAll: root.RemoveAll,
		syncFile: (*os.File).Sync, syncBatchedFile: storesync.Member, readDir: readDir,
		syncBatch: func(directory string) error {
			return storesync.Sync(root.Open, readDir, directory)
		},
		syncDir: func(path string) error {
			if runtime.GOOS == "windows" {
				return nil
			}
			dir, err := root.Open(path)
			if err != nil {
				return sdkPostureStoreFault(err)
			}
			defer dir.Close()
			if err := dir.Sync(); err != nil {
				return sdkPostureStoreFault(err)
			}
			return nil
		},
	}
}

// One network's records on disk: a device.PostureStore whose names are one segment or two, the first a directory.
type sdkForwardFileStore struct {
	directoryPath string
	fileDirectory string
	ops           *deviceForwardFileOps

	stateLock sync.Mutex
	// directories made durable, by path
	madeDirectories map[string]bool
}

var _ sidecardevice.PostureStore = (*sdkForwardFileStore)(nil)

// The records under directoryPath, absolute. Makes nothing until the first write.
func newSdkForwardFileStore(directoryPath string) (*sdkForwardFileStore, error) {
	if directoryPath == "" || !filepath.IsAbs(directoryPath) {
		return nil, errors.New("the forwarding store's directory is not absolute")
	}
	return &sdkForwardFileStore{
		directoryPath: directoryPath, fileDirectory: directoryPath, ops: deviceForwardPathOps,
		madeDirectories: map[string]bool{},
	}, nil
}

// A live forwarding role resolves records relative to its leased directory handle.
func newRootedSdkForwardFileStore(root *os.Root, ops *deviceForwardFileOps, directory string) *sdkForwardFileStore {
	return &sdkForwardFileStore{
		directoryPath: filepath.Join(root.Name(), directory), fileDirectory: directory, ops: ops,
		madeDirectories: map[string]bool{},
	}
}

// The file of name, or an error for a name outside the store.
func (self *sdkForwardFileStore) path(name string) (string, error) {
	segments := strings.Split(name, "/")
	if 2 < len(segments) {
		return "", fmt.Errorf("%w: a record name outside the store", sidecardevice.ErrPostureStoreFailed)
	}
	for _, segment := range segments {
		if !deviceForwardSegmentPattern.MatchString(segment) {
			return "", fmt.Errorf("%w: a record name outside the store", sidecardevice.ErrPostureStoreFailed)
		}
	}
	return filepath.Join(append([]string{self.fileDirectory}, segments...)...), nil
}

// Streams the record; device.ErrPostureStoreAbsent only for one that is not there.
func (self *sdkForwardFileStore) Open(name string) (io.ReadCloser, error) {
	path, err := self.path(name)
	if err != nil {
		return nil, err
	}
	file, err := self.ops.open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, sidecardevice.ErrPostureStoreAbsent
	}
	if err != nil {
		return nil, sdkPostureStoreFault(err)
	}
	return file, nil
}

// Replaces the record whole and durably with what write writes.
func (self *sdkForwardFileStore) Write(name string, write func(writer io.Writer) error) error {
	return self.write(name, write, false)
}

// Replaces the record whole with what write writes: durably, or where batched with its data only handed to the drive
// and neither it nor its directory flushed, so durable at the next syncBatch (the file's comment).
func (self *sdkForwardFileStore) write(name string, write func(writer io.Writer) error, batched bool) error {
	path, err := self.path(name)
	if err != nil {
		return err
	}
	directory := filepath.Dir(path)
	if err := self.makeDirectories(directory); err != nil {
		return err
	}
	suffix := make([]byte, 8)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	tempPath := filepath.Join(directory, deviceForwardTempPrefix+hex.EncodeToString(suffix))
	file, err := self.ops.openFile(tempPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return sdkPostureStoreFault(err)
	}
	keep := false
	defer func() {
		if !keep {
			file.Close()
			self.ops.remove(tempPath)
		}
	}()
	buffered := bufio.NewWriter(file)
	if err := write(buffered); err != nil {
		return err
	}
	if err := buffered.Flush(); err != nil {
		return sdkPostureStoreFault(err)
	}
	syncFile := self.ops.syncFile
	if batched {
		syncFile = self.ops.syncBatchedFile
	}
	if err := syncFile(file); err != nil {
		return sdkPostureStoreFault(err)
	}
	if err := file.Close(); err != nil {
		return sdkPostureStoreFault(err)
	}
	if err := self.ops.rename(tempPath, path); err != nil {
		return sdkPostureStoreFault(err)
	}
	keep = true
	if batched {
		return nil
	}
	return self.ops.syncDir(directory)
}

// Makes every record written so far durable, batched ones among them, whichever process wrote them: one sync of the
// network's directory (the file's comment). Nothing to do before the first record makes it.
func (self *sdkForwardFileStore) syncBatch() error {
	if _, err := self.ops.stat(self.fileDirectory); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return sdkPostureStoreFault(err)
	}
	if err := self.ops.syncBatch(self.fileDirectory); err != nil {
		return sdkPostureStoreFault(err)
	}
	return nil
}

// Takes the record away; absent is not an error.
func (self *sdkForwardFileStore) Remove(name string) error {
	path, err := self.path(name)
	if err != nil {
		return err
	}
	if err := self.ops.remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return sdkPostureStoreFault(err)
	}
	return nil
}

// The names held, sorted; a write in progress is never listed.
func (self *sdkForwardFileStore) List() ([]string, error) {
	names := []string{}
	entries, err := self.ops.readDir(self.fileDirectory)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, sdkPostureStoreFault(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), deviceForwardTempPrefix) || !deviceForwardSegmentPattern.MatchString(entry.Name()) {
			continue
		}
		if !entry.IsDir() {
			names = append(names, entry.Name())
			continue
		}
		children, err := self.ops.readDir(filepath.Join(self.fileDirectory, entry.Name()))
		if err != nil {
			return nil, sdkPostureStoreFault(err)
		}
		for _, child := range children {
			if !child.IsDir() && !strings.HasPrefix(child.Name(), deviceForwardTempPrefix) && deviceForwardSegmentPattern.MatchString(child.Name()) {
				names = append(names, entry.Name()+"/"+child.Name())
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

// What the record takes on disk, 0 for none.
func (self *sdkForwardFileStore) byteCount(name string) int64 {
	path, err := self.path(name)
	if err != nil {
		return 0
	}
	info, err := self.ops.stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// Makes directory and its parents up to the network's, 0700, each new one durable in its parent.
func (self *sdkForwardFileStore) makeDirectories(directory string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.madeDirectories[directory] {
		return nil
	}
	missing := []string{}
	for path := directory; ; path = filepath.Dir(path) {
		if _, err := self.ops.stat(path); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return sdkPostureStoreFault(err)
		}
		missing = append(missing, path)
		if path == filepath.Dir(path) {
			break
		}
	}
	for i := len(missing) - 1; 0 <= i; i -= 1 {
		if err := self.ops.mkdir(missing[i], LocalStorageDirectoryPermissions); err != nil && !errors.Is(err, fs.ErrExist) {
			return sdkPostureStoreFault(err)
		}
		if err := self.ops.syncDir(filepath.Dir(missing[i])); err != nil {
			return err
		}
	}
	self.madeDirectories[directory] = true
	return nil
}

// Removes every record of the network, its directory included: the sidecar's own sign-out (4.2.6's wiped).
func (self *sdkForwardFileStore) removeAll() error {
	if err := self.ops.removeAll(self.fileDirectory); err != nil {
		return sdkPostureStoreFault(err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	clear(self.madeDirectories)
	return self.ops.syncDir(filepath.Dir(self.fileDirectory))
}

// The network's records as a batch writes them (deviceForwarderStore's CreateBatched): each swapped in whole at its
// Write but durable only at the store's syncBatch, so no PostureStore whose Write is durable when it returns. Only the
// batch's seal writes through it.
type sdkForwardBatchFiles struct {
	files *sdkForwardFileStore
}

var _ sidecardevice.PostureStore = (*sdkForwardBatchFiles)(nil)

// The store's record, as it reads any.
func (self *sdkForwardBatchFiles) Open(name string) (io.ReadCloser, error) {
	return self.files.Open(name)
}

// Replaces the record whole, durable at the store's next syncBatch.
func (self *sdkForwardBatchFiles) Write(name string, write func(writer io.Writer) error) error {
	return self.files.write(name, write, true)
}

// The store's removal, durable or not as the store's is.
func (self *sdkForwardBatchFiles) Remove(name string) error {
	return self.files.Remove(name)
}

// The store's names, batched records among them once written.
func (self *sdkForwardBatchFiles) List() ([]string, error) {
	return self.files.List()
}

// A view of a store under a name prefix: the posture's records as posture/<name>, which device.Posture names alone.
type deviceForwardPrefixStore struct {
	store  sidecardevice.PostureStore
	prefix string
}

var _ sidecardevice.PostureStore = (*deviceForwardPrefixStore)(nil)

func (self *deviceForwardPrefixStore) Open(name string) (io.ReadCloser, error) {
	return self.store.Open(self.prefix + name)
}

func (self *deviceForwardPrefixStore) Write(name string, write func(writer io.Writer) error) error {
	return self.store.Write(self.prefix+name, write)
}

func (self *deviceForwardPrefixStore) Remove(name string) error {
	return self.store.Remove(self.prefix + name)
}

func (self *deviceForwardPrefixStore) List() ([]string, error) {
	names, err := self.store.List()
	if err != nil {
		return nil, err
	}
	viewed := []string{}
	for _, name := range names {
		if rest, ok := strings.CutPrefix(name, self.prefix); ok {
			viewed = append(viewed, rest)
		}
	}
	return viewed, nil
}

// The Forwarder's records over the sealed store (sidecar.ForwarderBatchStore): its absent is the root's, and a record
// is held until Commit, then written whole, durably, or through the batch at CreateBatched.
type deviceForwarderStore struct {
	// what stands before each record's name on disk: none for the first store the component followed, at-<genesis8>- for
	// another (deviceForwardStoreNames)
	prefix string
	sealed sidecardevice.PostureStore
	// the same seal under the same root key over files' batched writes (sdkForwardBatchFiles); sealed where nil
	batched sidecardevice.PostureStore
	files   *sdkForwardFileStore
}

var _ sidecar.ForwarderBatchStore = (*deviceForwarderStore)(nil)

// The Forwarder's records over files, sealed under rootKey; sealed is the network's seal over the same files and key,
// which the posture's records share.
func newDeviceForwarderStore(files *sdkForwardFileStore, sealed sidecardevice.PostureStore, rootKey []byte) (*deviceForwarderStore, error) {
	batched, err := sidecardevice.NewSealedPostureStore(&sdkForwardBatchFiles{files: files}, rootKey)
	if err != nil {
		return nil, err
	}
	return &deviceForwarderStore{sealed: sealed, batched: batched, files: files}, nil
}

// The same store's records of another log, under prefix.
func (self *deviceForwarderStore) under(prefix string) *deviceForwarderStore {
	return &deviceForwarderStore{prefix: prefix, sealed: self.sealed, batched: self.batched, files: self.files}
}

// Streams the record; sidecar.ErrSidecarStoreAbsent only for one never written.
func (self *deviceForwarderStore) Open(name string) (io.ReadCloser, error) {
	reader, err := self.sealed.Open(self.prefix + name)
	if errors.Is(err, sidecardevice.ErrPostureStoreAbsent) {
		return nil, fmt.Errorf("%w: %w", sidecar.ErrSidecarStoreAbsent, err)
	}
	return reader, err
}

// A writer that replaces name at Commit, durably.
func (self *deviceForwarderStore) Create(name string) (sidecar.SidecarStoreWriter, error) {
	name = self.prefix + name
	if _, err := self.files.path(name); err != nil {
		return nil, err
	}
	return &deviceForwarderStoreWriter{seal: self.sealed, name: name}, nil
}

// A writer that replaces name whole at Commit, durable at the next SyncBatch.
func (self *deviceForwarderStore) CreateBatched(name string) (sidecar.SidecarStoreWriter, error) {
	name = self.prefix + name
	if _, err := self.files.path(name); err != nil {
		return nil, err
	}
	seal := self.batched
	if seal == nil {
		seal = self.sealed
	}
	return &deviceForwarderStoreWriter{seal: seal, name: name}, nil
}

// Makes every record committed so far durable, at one sync of the network's directory.
func (self *deviceForwarderStore) SyncBatch() error {
	return self.files.syncBatch()
}

// Absent is not an error.
func (self *deviceForwarderStore) Remove(name string) error {
	return self.sealed.Remove(self.prefix + name)
}

// Each record of this log whose name starts with prefix, sorted by name, with what it takes on disk.
func (self *deviceForwarderStore) List(prefix string) ([]sidecar.SidecarStoreEntry, error) {
	names, err := self.sealed.List()
	if err != nil {
		return nil, err
	}
	entries := []sidecar.SidecarStoreEntry{}
	for _, stored := range names {
		name, ok := strings.CutPrefix(stored, self.prefix)
		if !ok || (self.prefix == "" && strings.HasPrefix(name, deviceForwardStorePrefix)) {
			// another log's
			continue
		}
		if strings.HasPrefix(name, prefix) && !strings.HasPrefix(name, deviceForwardPosturePrefix) {
			entries = append(entries, sidecar.SidecarStoreEntry{Name: name, ByteCount: self.files.byteCount(stored)})
		}
	}
	return entries, nil
}

// The stores of one network whose logs the component has followed, by their genesis hashes: the stores record, 32 bytes
// each, absent while there is one. A posture refuses every state off the chain it is anchored to, and a Forwarder every
// page, so a device that leaves its island for its network's own store, another log, starts a posture and records of that
// store's beside the ones it leaves, which it finds again if it returns, with their pins and floor (owner decision 816).
// The first store's records have plain names, as a component has that never left one.
type deviceForwardStoreNames [][]byte

// What stands before the names of genesisSha256's records, and its floor's item in the key store; false for a store the
// component never followed.
func (self deviceForwardStoreNames) of(genesisSha256 []byte) (prefix string, floorItem string, ok bool) {
	for i, held := range self {
		if !bytes.Equal(held, genesisSha256) {
			continue
		}
		if i == 0 {
			return "", deviceForwardFloorItem, true
		}
		name := hex.EncodeToString(held[:8])
		return deviceForwardStorePrefix + name + "-", deviceForwardFloorItem + "." + name, true
	}
	return "", "", false
}

// The names with genesisSha256 among them, refused where another store's short name is the same.
func (self deviceForwardStoreNames) with(genesisSha256 []byte) (deviceForwardStoreNames, error) {
	if _, _, ok := self.of(genesisSha256); ok {
		return self, nil
	}
	if len(genesisSha256) != sha256.Size || slices.ContainsFunc(self, func(held []byte) bool { return bytes.Equal(held[:8], genesisSha256[:8]) }) {
		return nil, errors.New("a store's genesis hash that names no records of its own")
	}
	return append(slices.Clone(self), bytes.Clone(genesisSha256)), nil
}

// Every floor item the names have, the first store's among them.
func (self deviceForwardStoreNames) floorItems() []string {
	items := []string{deviceForwardFloorItem}
	for _, held := range self {
		if _, item, _ := self.of(held); !slices.Contains(items, item) {
			items = append(items, item)
		}
	}
	return items
}

func parseDeviceForwardStoreNames(data []byte) (deviceForwardStoreNames, error) {
	if len(data) == 0 || len(data)%sha256.Size != 0 {
		return nil, errors.New("the stores record does not decode")
	}
	names := deviceForwardStoreNames{}
	for held := range slices.Chunk(data, sha256.Size) {
		names = append(names, bytes.Clone(held))
	}
	return names, nil
}

// One record being written, through the seal of Create or of CreateBatched.
type deviceForwarderStoreWriter struct {
	seal   sidecardevice.PostureStore
	name   string
	buffer bytes.Buffer
	done   bool
}

func (self *deviceForwarderStoreWriter) Write(p []byte) (int, error) {
	if self.done {
		return 0, errors.New("the record was committed or closed")
	}
	return self.buffer.Write(p)
}

// Seals and swaps the record in: durably, or for a batched record durable at the next SyncBatch.
func (self *deviceForwarderStoreWriter) Commit() error {
	if self.done {
		return errors.New("the record was committed or closed")
	}
	self.done = true
	data := self.buffer.Bytes()
	return self.seal.Write(self.name, func(writer io.Writer) error {
		_, err := writer.Write(data)
		return err
	})
}

// Drops what was written unless Commit took it. Safe to call again.
func (self *deviceForwarderStoreWriter) Close() error {
	self.done = true
	self.buffer.Reset()
	return nil
}

// The networks file under the component's container: the ids with a forwarding role, in the order they joined.
type deviceForwardNetworks struct {
	directoryPath string
	rootedFiles   *sdkForwardFileStore

	stateLock sync.Mutex
}

// The networks listed, in join order; none for no file. A file that does not read is an error, so the device keeps
// every role it cannot list pending rather than forgetting it.
func (self *deviceForwardNetworks) list() ([]connect.Id, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.listWithLock()
}

func (self *deviceForwardNetworks) listWithLock() ([]connect.Id, error) {
	files, err := self.fileStore()
	if err != nil {
		return nil, err
	}
	data, err := files.ops.readFile(filepath.Join(files.fileDirectory, deviceForwardNetworksFileName))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, sdkPostureStoreFault(err)
	}
	networkIds := []connect.Id{}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		networkId, err := connect.ParseId(line)
		if err != nil {
			return nil, fmt.Errorf("%w: the networks file does not read", sidecardevice.ErrPostureStoreFailed)
		}
		networkIds = append(networkIds, networkId)
	}
	return networkIds, nil
}

// Adds networkId at the end, once.
func (self *deviceForwardNetworks) add(networkId connect.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	networkIds, err := self.listWithLock()
	if err != nil {
		return err
	}
	if slices.Contains(networkIds, networkId) {
		return nil
	}
	return self.writeWithLock(append(networkIds, networkId))
}

// Drops networkId.
func (self *deviceForwardNetworks) remove(networkId connect.Id) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	networkIds, err := self.listWithLock()
	if err != nil {
		return err
	}
	if !slices.Contains(networkIds, networkId) {
		return nil
	}
	return self.writeWithLock(slices.DeleteFunc(networkIds, func(listed connect.Id) bool { return listed == networkId }))
}

// Writes the file whole and durably.
func (self *deviceForwardNetworks) writeWithLock(networkIds []connect.Id) error {
	files, err := self.fileStore()
	if err != nil {
		return err
	}
	return files.Write(deviceForwardNetworksFileName, func(writer io.Writer) error {
		for _, networkId := range networkIds {
			if _, err := io.WriteString(writer, networkId.String()+"\n"); err != nil {
				return err
			}
		}
		return nil
	})
}

func (self *deviceForwardNetworks) fileStore() (*sdkForwardFileStore, error) {
	if self.rootedFiles != nil {
		return self.rootedFiles, nil
	}
	return newSdkForwardFileStore(self.directoryPath)
}
