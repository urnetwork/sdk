//go:build !ios_extension && (!js || sidecar_page)

// A support message the app builds a piece at a time (AN-39; QD-641, storage over RAM): each file named by its place
// in the app's own storage rather than carried as base64 in one JSON string, which three 10 MiB files would make a
// 40 MB string that Kotlin holds, gomobile copies and the decoder copies again. Support().NewMessage() answers one:
//
//	SetText, SetEntry, SetKind, SetLogs, SetSecretConfirmed
//	                      Send(requestJson)'s text, entry, kind, logs and secret_confirmed (sidecar_support_conversation.go)
//	SetFileRoot(dir)      the directory of the app's own storage its files are read beneath: absolute, an existing
//	                      directory, and never the Sidecar's StateDir, inside it or above it
//	AddFile(name, path)   one more file: name its base name, as the body and the card show it; path absolute beneath
//	                      the root, or relative to it. Checked at once as Send's check opens it (the core's
//	                      SupportCheckFileSource), refused file_refused for no root, a place outside it, a link
//	                      anywhere along it, a missing file, one of another kind or with a second link, past
//	                      SupportSettings.FileMaxByteCount (10 MiB) or past FileMaxCount (3) files
//	Send(callback)        the person's own message, tier human, the same message Send(requestJson) makes of the same
//	                      bytes, on a goroutine of its own, callback.Result answered once with Send's answer, the
//	                      core's SupportSendAnswer, or the error Send(requestJson) would answer. Locally the core
//	                      checks, scans and seals each file in pieces (the core's support_send_files.go), so no file
//	                      is held whole; a text file alone is read whole for the secret scan, one at a time, as the
//	                      scan reads every text. Remotely the files go in support.send's request, as Send's do: each
//	                      checked and read the same way, and refused file_refused, naming the file, where the request
//	                      would pass the daemon's bound (sidecarSupportSettings.RemoteRequestByteCount), before anything
//	                      is sent
//
// Authority and cleanup, the contract between the app's picker and the sdk: the app copies what the person picked into
// a directory of its own storage, set as the root, and names each copy; the sdk and the core read beneath that root
// alone, never follow a link there, and never move or remove the app's files. Once Send answers queued or
// approval_pending, the outbox holds its own sealed copy of each file, so the app removes its copies when Send's
// callback has answered, or keeps them to send the message again with SetSecretConfirmed after secret_warned. A file
// changed after AddFile is read as it is when Send runs, and one changed while Send reads it is refused file_refused.
// A message holds no descriptor between calls, so one the app drops needs no close. Safe for concurrent use; each Send
// sends the message as it stood when Send was called.

package sdk

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/urnetwork/sidecar"
)

// A root that is no absolute directory, or the Sidecar's StateDir, inside it or above it.
var errSidecarSupportFileRoot = errors.New("support: a message's file root is an absolute directory of the app's own storage, apart from the Sidecar's state")

// Answers a message's Send once: the answer's JSON, or the error Send(requestJson) would answer.
type SidecarSupportSendCallback interface {
	Result(answerJson string, err error)
}

// One support message the app builds (see the file header).
type SidecarSupportMessage struct {
	support *SidecarSupport

	stateLock       sync.Mutex
	text            string
	entry           string
	kind            string
	logs            bool
	secretConfirmed bool
	root            string
	files           []*sidecar.SupportFileSource
	// a page's, in place of files: it has no storage of its own to read one from
	held []*sidecar.SupportFile
}

// A new, empty message of the person's.
func (self *SidecarSupport) NewMessage() *SidecarSupportMessage {
	return &SidecarSupportMessage{support: self}
}

// The message's text, at most 16 KiB of UTF-8, which Send checks as it checks Send(requestJson)'s.
func (self *SidecarSupportMessage) SetText(text string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.text = text
}

// The item it continues; empty opens one.
func (self *SidecarSupportMessage) SetEntry(entry string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.entry = entry
}

// FB section 4's hint: bug, feature, question, praise, security, other or empty.
func (self *SidecarSupportMessage) SetKind(kind string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.kind = kind
}

// Attach the support log's bundle, which the person saw first (Logs).
func (self *SidecarSupportMessage) SetLogs(logs bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.logs = logs
}

// The person read what the scan warned on and still sends it (secret_warned, FB section 10.1).
func (self *SidecarSupportMessage) SetSecretConfirmed(confirmed bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.secretConfirmed = confirmed
}

// The directory of the app's own storage the message's files are read beneath, set before AddFile. Refused for a
// directory that is not absolute, does not exist, or is the Sidecar's StateDir, inside it or above it; a new root
// drops the files added under the old one.
func (self *SidecarSupportMessage) SetFileRoot(dir string) error {
	return traceWithError(func() error {
		root, err := self.support.checkedFileRoot(dir)
		if err != nil {
			return err
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if root != self.root {
			self.root = root
			self.files = nil
		}
		return nil
	})
}

// One more file, checked at once as Send's check opens it: name its base name, path absolute beneath the root or
// relative to it. file_refused for no root, a place outside it, a link anywhere along it, a missing file, one of another
// kind, one past its bound or past the files a message takes.
func (self *SidecarSupportMessage) AddFile(name string, path string) error {
	return traceWithError(func() error {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		index := len(self.files)
		refused := &sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalFileRefused, FileIndex: index}
		if self.root == "" {
			return refused
		}
		relative, ok := sidecarSupportFilePlace(self.root, path)
		if !ok {
			return refused
		}
		source := &sidecar.SupportFileSource{Name: name, Path: relative}
		if err := sidecar.SupportCheckFileSource(self.root, source, index, self.support.fileSettings()); err != nil {
			return err
		}
		self.files = append(self.files, source)
		return nil
	})
}

// Sends the message as it stands, the person's own, tier human, on a goroutine of its own; callback answers once.
func (self *SidecarSupportMessage) Send(callback SidecarSupportSendCallback) {
	request := self.snapshot()
	go func() {
		answer, err := traceWithReturnError(func() (string, error) {
			return self.support.sendMessage(request)
		})
		if callback != nil {
			callback.Result(answer, err)
		}
	}()
}

// A message as one Send sends it.
type sidecarSupportMessageRequest struct {
	text            string
	entry           string
	kind            string
	logs            bool
	secretConfirmed bool
	root            string
	files           []*sidecar.SupportFileSource
	held            []*sidecar.SupportFile
}

// The message as it stands now.
func (self *SidecarSupportMessage) snapshot() *sidecarSupportMessageRequest {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &sidecarSupportMessageRequest{
		text: self.text, entry: self.entry, kind: self.kind, logs: self.logs, secretConfirmed: self.secretConfirmed,
		root: self.root, files: slices.Clone(self.files), held: slices.Clone(self.held),
	}
}

// path as a place beneath root: an absolute one only where it lies beneath root, a relative one as it is; false for
// one that names the root or climbs out of it. The check that opens it refuses a .. and a link.
func sidecarSupportFilePlace(root string, path string) (string, bool) {
	if path == "" {
		return "", false
	}
	if filepath.IsAbs(path) {
		relative, err := filepath.Rel(root, filepath.Clean(path))
		if err != nil {
			return "", false
		}
		path = relative
	}
	if !filepath.IsLocal(path) {
		return "", false
	}
	return path, true
}

// dir as a message's file root, cleaned: an absolute, existing directory apart from the Sidecar's StateDir, neither
// it, inside it nor above it, each compared with its links resolved.
func (self *SidecarSupport) checkedFileRoot(dir string) (string, error) {
	if dir == "" || !filepath.IsAbs(dir) {
		return "", errSidecarSupportFileRoot
	}
	root := filepath.Clean(dir)
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", errSidecarSupportFileRoot
	}
	stateDir := ""
	if self.sidecar != nil && self.sidecar.settings != nil {
		stateDir = self.sidecar.settings.StateDir
	}
	if stateDir != "" {
		state, err := filepath.EvalSymlinks(filepath.Clean(stateDir))
		if err != nil {
			state = filepath.Clean(stateDir)
		}
		if sidecarSupportPathWithin(resolved, state) || sidecarSupportPathWithin(state, resolved) {
			return "", errSidecarSupportFileRoot
		}
	}
	return root, nil
}

// Whether path is base or lies beneath it.
func sidecarSupportPathWithin(path string, base string) bool {
	relative, err := filepath.Rel(base, path)
	return err == nil && (relative == "." || (relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))))
}

// The file bounds a message's files are checked against: the local core's, else the format's defaults, which the
// daemon's core shares.
func (self *SidecarSupport) fileSettings() *sidecar.SupportSettings {
	if client, _, err := self.backend(); err == nil && client != nil {
		return client.Settings()
	}
	return sidecar.DefaultSupportSettings()
}

// Sends request as Send(requestJson) sends the same message: locally the core reads its files from storage; remotely
// they are read here and carried in support.send's request within the daemon's bound.
func (self *SidecarSupport) sendMessage(request *sidecarSupportMessageRequest) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	if remote != nil {
		return self.sendMessageRemote(remote, request)
	}
	if !self.sidecar.beginLocalWork() {
		return "", sidecar.ErrSidecarClosed
	}
	defer self.sidecar.localWork.Done()
	args := &sidecar.SupportSendArgs{
		Surface: sidecar.SupportSurfacePerson, Text: request.text, Entry: request.entry, Kind: request.kind,
		Logs: request.logs, SecretConfirmed: request.secretConfirmed, Files: request.held,
	}
	if 0 < len(request.files) {
		args.FileRoot, args.FileSources = request.root, request.files
	}
	result, err := client.Send(self.ctx(), args)
	answer, err := client.SendAnswer(sidecar.SupportSurfacePerson, result, err)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(answer)
	return string(encoded), err
}

// The remote backend's send: the files read, each checked as Send checks it, only once their bytes fit what the
// daemon's request bound leaves beside the message, else file_refused naming the first that passes it, answered as the
// daemon answers a refusal; then support.send, confirmed, its decoded bytes cleared once the call returns.
func (self *SidecarSupport) sendMessageRemote(remote sidecarBackend, request *sidecarSupportMessageRequest) (string, error) {
	params := &sidecarControlSupportParams{
		Network: sidecarSupportNetwork(remote), Text: request.text, Entry: request.entry, Kind: request.kind,
		Logs: request.logs, SecretConfirmed: request.secretConfirmed,
	}
	refuse := func(err error) (string, error) {
		var refusal *sidecar.SupportRefusalError
		if !errors.As(err, &refusal) {
			return "", err
		}
		encoded, err := json.Marshal(sidecar.SupportRefusalAnswer(refusal))
		return string(encoded), err
	}
	if 0 < len(request.files) {
		bare, err := json.Marshal(params)
		if err != nil {
			return "", err
		}
		room := self.settings.RemoteRequestByteCount - self.settings.RemoteEnvelopeByteCount - int64(len(bare))
		for _, source := range request.files {
			room -= sidecarSupportFileFrameByteCount(source.Name)
		}
		// base64 takes 4 bytes for each 3, a file's last group counted in its frame
		maxByteCount := max(room, 0) / 4 * 3
		files, err := sidecar.SupportReadFileSources(request.root, request.files, 0, maxByteCount, self.fileSettings())
		if err != nil {
			return refuse(err)
		}
		defer func() {
			for _, file := range files {
				clear(file.Data)
			}
		}()
		for _, file := range files {
			params.Files = append(params.Files, &sidecarControlSupportFile{Name: file.Name, Data: file.Data})
		}
		encoded, err := json.Marshal(params)
		if err != nil {
			return "", err
		}
		if self.settings.RemoteRequestByteCount-self.settings.RemoteEnvelopeByteCount < int64(len(encoded)) {
			// the estimate's margin failed: refused as past the bound rather than sent to a daemon that would close
			return refuse(&sidecar.SupportRefusalError{Refusal: sidecar.SupportRefusalFileRefused, FileIndex: len(files) - 1})
		}
	}
	answer := &sidecarSupportSendAnswer{}
	// the person confirmed it in the app's UI, as support.send asks (D-CORE-13)
	if err := remote.call(self.ctx(), sidecarControlMethodSupportSend, params, true, answer); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(answer)
	return string(encoded), err
}

// The most one file's JSON frame in support.send's files takes beside its data's even groups: {"name":"…","data":"…"}
// and a comma, its name escaped at most six bytes to a byte, its data's last base64 group, the files list's own
// brackets and key counted once with each file.
func sidecarSupportFileFrameByteCount(name string) int64 {
	return int64(len(`,"files":[{"name":"","data":"===="}]`) + 6*len(name))
}
