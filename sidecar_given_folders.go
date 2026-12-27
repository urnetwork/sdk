//go:build !ios_extension && !js

package sdk

// sidecar_given_folders.go -- the folders of a phone that the person gives to their agents (DESIGN-COMPUTE §16.3), as
// the app opens them for the core: an iPhone's by a security-scoped bookmark and under file coordination, an Android
// phone's by a document tree whose right it keeps. Which folders there are, what an agent may do there and what it asks
// the person for is the core's (harness_given_folder.go); the app opens what a bookmark names, and nothing else.
//
// A path is relative to its folder, "/" between its parts, with no "." or ".." among them. "" is the folder itself.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// What an act in a folder answers, "" where it is done.
const (
	// the OS doesn't let the app into the folder any more
	SidecarGivenFolderErrorRight = "right_lost"
	SidecarGivenFolderErrorGone  = "gone"
	// the app or the cloud that has the folder doesn't answer
	SidecarGivenFolderErrorAway = "away"
	// there is no such file, or for a new one there is one
	SidecarGivenFolderErrorNoFile = "no_file"
	SidecarGivenFolderErrorExists = "exists"
	SidecarGivenFolderErrorFailed = "failed"
)

// A folder as CheckFolder finds it. The app fills it in.
type SidecarGivenFolderCheck struct {
	// a SidecarGivenFolderError* value
	ErrorId string
	// what opens the folder from now on, empty for the same: an iPhone says so of a folder that was moved
	Bookmark []byte
	// its name now, "" for one that the OS doesn't say
	Name string
}

func NewSidecarGivenFolderCheck() *SidecarGivenFolderCheck {
	return &SidecarGivenFolderCheck{}
}

// What is in a directory, as ListFolder finds it. The app fills it in.
type SidecarGivenFolderFiles struct {
	// a SidecarGivenFolderError* value
	ErrorId string

	entries []*sidecar.GivenFolderEntry
}

func NewSidecarGivenFolderFiles() *SidecarGivenFolderFiles {
	return &SidecarGivenFolderFiles{}
}

func (self *SidecarGivenFolderFiles) AddFile(name string, byteCount int64, modifiedMillis int64) {
	self.entries = append(self.entries, &sidecar.GivenFolderEntry{Name: name, ByteCount: byteCount, ModifiedMs: modifiedMillis})
}

func (self *SidecarGivenFolderFiles) AddFolder(name string) {
	self.entries = append(self.entries, &sidecar.GivenFolderEntry{Name: name, Directory: true})
}

// A file as OpenFile opens it. The app fills it in.
type SidecarGivenFolderFile struct {
	// a SidecarGivenFolderError* value
	ErrorId string
	// the file, open for reading, which the sdk closes
	Descriptor int32
}

func NewSidecarGivenFolderFile() *SidecarGivenFolderFile {
	return &SidecarGivenFolderFile{Descriptor: -1}
}

// What the app does in a folder. Each call is made on a thread of the sdk's and may take as long as a cloud needs; it
// never throws, and follows no link that leads out of the folder.
type SidecarGivenFolderHost interface {
	CheckFolder(bookmark []byte) *SidecarGivenFolderCheck
	ListFolder(bookmark []byte, directory string) *SidecarGivenFolderFiles
	OpenFile(bookmark []byte, path string) *SidecarGivenFolderFile
	// Puts data at path whole or not at all, with the folders above it. Without replaces nothing may be there.
	WriteFile(bookmark []byte, path string, data []byte, replaces bool) string
	// Deletes one file, never a folder.
	RemoveFile(bookmark []byte, path string) string
	// The person took the folder back: the app gives up its right to it. Its files stay.
	DropFolder(bookmark []byte)
}

// The app's side of the given folders, at each start of a phone's app; nil takes it away. A computer's agents have folders
// by their paths and none of these.
func (self *Sidecar) SetGivenFolderHost(host SidecarGivenFolderHost) {
	trace(func() {
		local, _ := self.backends()
		if local == nil {
			return
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.removeGivenFolders != nil {
			self.removeGivenFolders()
			self.removeGivenFolders = nil
		}
		if host != nil {
			self.removeGivenFolders = local.SetGivenFolderAccess(&sidecarGivenFolderAccess{host: host})
		}
	})
}

// The app's host as the core uses it.
type sidecarGivenFolderAccess struct {
	host SidecarGivenFolderHost
}

func sidecarGivenFolderErrorOf(errorId string) error {
	switch errorId {
	case "":
		return nil
	case SidecarGivenFolderErrorRight:
		return sidecar.ErrGivenFolderRight
	case SidecarGivenFolderErrorGone:
		return sidecar.ErrGivenFolderGone
	case SidecarGivenFolderErrorAway:
		return sidecar.ErrGivenFolderAway
	case SidecarGivenFolderErrorNoFile:
		return sidecar.ErrGivenFolderFileNone
	case SidecarGivenFolderErrorExists:
		return sidecar.ErrGivenFolderFileExists
	}
	return sidecar.ErrGivenFolderFailed
}

// Calls the app, and answers without it once ctx ends: dropped then gets what comes after all. A call that has begun can't be
// taken back, so a change is never left this way (see Write).
func sidecarGivenFolderCall[T any](ctx context.Context, call func() T, dropped func(answer T)) (T, error) {
	answers := make(chan T, 1)
	go connect.HandleError(func() {
		answer, answered := *new(T), false
		// also where the app's side fails without an answer
		defer func() {
			if answered {
				answers <- answer
			}
			close(answers)
		}()
		answer = call()
		answered = true
	})
	select {
	case answer, ok := <-answers:
		if !ok {
			return answer, sidecar.ErrGivenFolderFailed
		}
		return answer, nil
	case <-ctx.Done():
		go func() {
			if answer, ok := <-answers; ok && dropped != nil {
				dropped(answer)
			}
		}()
		return *new(T), fmt.Errorf("%w: %w", sidecar.ErrGivenFolderAway, ctx.Err())
	}
}

func (self *sidecarGivenFolderAccess) Check(ctx context.Context, bookmark []byte) (*sidecar.GivenFolderCheck, error) {
	check, err := sidecarGivenFolderCall(ctx, func() *SidecarGivenFolderCheck { return self.host.CheckFolder(bookmark) }, nil)
	if err != nil {
		return nil, err
	}
	if check == nil {
		return nil, sidecar.ErrGivenFolderFailed
	}
	if err := sidecarGivenFolderErrorOf(check.ErrorId); err != nil {
		return nil, err
	}
	return &sidecar.GivenFolderCheck{Bookmark: check.Bookmark, Name: check.Name}, nil
}

func (self *sidecarGivenFolderAccess) List(ctx context.Context, bookmark []byte, directory string) ([]*sidecar.GivenFolderEntry, error) {
	files, err := sidecarGivenFolderCall(ctx, func() *SidecarGivenFolderFiles { return self.host.ListFolder(bookmark, directory) }, nil)
	if err != nil {
		return nil, err
	}
	if files == nil {
		return nil, sidecar.ErrGivenFolderFailed
	}
	return files.entries, sidecarGivenFolderErrorOf(files.ErrorId)
}

func (self *SidecarGivenFolderFile) open() (io.ReadCloser, error) {
	if self == nil {
		return nil, sidecar.ErrGivenFolderFailed
	}
	if err := sidecarGivenFolderErrorOf(self.ErrorId); err != nil {
		return nil, err
	}
	if self.Descriptor < 0 {
		return nil, sidecar.ErrGivenFolderFailed
	}
	file := os.NewFile(uintptr(self.Descriptor), "given-folder")
	if file == nil {
		return nil, sidecar.ErrGivenFolderFailed
	}
	return file, nil
}

func (self *sidecarGivenFolderAccess) Open(ctx context.Context, bookmark []byte, name string) (io.ReadCloser, error) {
	file, err := sidecarGivenFolderCall(ctx, func() *SidecarGivenFolderFile { return self.host.OpenFile(bookmark, name) }, func(late *SidecarGivenFolderFile) {
		if opened, err := late.open(); err == nil {
			opened.Close()
		}
	})
	if err != nil {
		return nil, err
	}
	return file.open()
}

// Waits for the app whatever ctx says: whether a change happened is known only from its answer, and the next one must not
// begin beside it.
func (self *sidecarGivenFolderAccess) Write(ctx context.Context, bookmark []byte, name string, data []byte, replaces bool) error {
	errorId, err := sidecarGivenFolderCall(context.WithoutCancel(ctx), func() string { return self.host.WriteFile(bookmark, name, data, replaces) }, nil)
	return errors.Join(err, sidecarGivenFolderErrorOf(errorId))
}

func (self *sidecarGivenFolderAccess) Remove(ctx context.Context, bookmark []byte, name string) error {
	errorId, err := sidecarGivenFolderCall(context.WithoutCancel(ctx), func() string { return self.host.RemoveFile(bookmark, name) }, nil)
	return errors.Join(err, sidecarGivenFolderErrorOf(errorId))
}

func (self *sidecarGivenFolderAccess) Drop(bookmark []byte) {
	go connect.HandleError(func() { self.host.DropFolder(bookmark) })
}
