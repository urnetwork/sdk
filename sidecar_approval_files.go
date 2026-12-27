//go:build !ios_extension && !js

// The files of a message to support that waits for its decision (DESIGN-COMPUTE §28.8; the core's
// approval_compute_support_files.go), on SidecarApprovals. The device whose agent wrote the message holds its files, so
// it alone approves it, once its app showed the person each file whole:
//
//	Files      on the item: each file's name, type, size and hash, and InText where the item's Text holds it whole
//	           already, as it does a text file of the size a card shows
//	ReadFile   any other file whole, a text's lines or an image's bytes, for the app to draw
//	SayFileShown
//	           the app drew the file that it read, whole, and the person has it in front of them. Nothing else makes a
//	           file count as shown (decision 1623): an agent can write a file that begins like a picture and is none
//	Decide     approves only once every file is in the text or was said to be shown; before that it answers a refusal
//	           that says so, and nothing is signed. Withheld says why another device, or a file that changed, takes no approval, and
//	           the item then offers deny alone. An app of ur's reads each file through the daemon's approvals.file, which
//	           answers no agent's process, since its list names them without a line of theirs; the computer's own unlock
//	           approves the message then as every other of the computer's own, by the files shown

package sdk

import (
	"context"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// One file whole.
type SidecarApprovalFile struct {
	Index int64  `json:"index"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	// A text file's text, each line escaped, the lines joined by line feeds.
	Text string `json:"text,omitempty"`
	// An image's bytes, for the app to draw.
	Image []byte `json:"image,omitempty"`
}

// A backend whose device holds the files of a waiting message.
type sidecarApprovalFilesBackend interface {
	file(ctx context.Context, approvalId sidecar.Id, index int) (*sidecar.SupportFileShown, error)
}

// See sidecarApprovalFilesBackend: read whole and held to the hash the request signed.
func (self *sidecarApprovalsCoreBackend) file(ctx context.Context, approvalId sidecar.Id, index int) (*sidecar.SupportFileShown, error) {
	approver, err := self.local.ApprovalApprover()
	if err != nil {
		return nil, err
	}
	return approver.ForHost(sidecar.ApprovalHostAppLocal).File(ctx, approvalId, index)
}

// One file of a message that waits on the daemon, for the person at its computer alone.
const sidecarControlMethodApprovalsFile = "approvals.file"

// approvals.file's params, the index from 0.
type sidecarControlApprovalFileParams struct {
	Network    string `json:"network,omitempty"`
	ApprovalId *Id    `json:"approval_id"`
	Index      int    `json:"index"`
}

// approvals.file's reply.
type sidecarControlApprovalFileReply struct {
	*sidecar.SupportFileCard
	Lines []string `json:"lines,omitempty"`
	Image []byte   `json:"image,omitempty"`
}

// See sidecarApprovalFilesBackend: the daemon's own read, held to the hash the request signed.
func (self *sidecarApprovalsRemoteBackend) file(ctx context.Context, approvalId sidecar.Id, index int) (*sidecar.SupportFileShown, error) {
	params := &sidecarControlApprovalFileParams{Network: self.network(), ApprovalId: newId([16]byte(approvalId)), Index: index}
	reply := &sidecarControlApprovalFileReply{}
	// an image is up to some MB, which the app's other calls don't wait for
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodApprovalsFile, params, false, reply); err != nil {
		return nil, err
	}
	if reply.SupportFileCard == nil || reply.Index != index || reply.Sha256 == "" {
		return nil, errSidecarApprovalUnknown
	}
	return &sidecar.SupportFileShown{SupportFileCard: *reply.SupportFileCard, Lines: reply.Lines, Image: reply.Image}, nil
}

// What this app read and drew of one item's files.
type sidecarApprovalFilesSeen struct {
	// the hash of each file read, by its index
	read map[int64]string
	// those of the files that the app said it drew
	shown []string
}

// One file of the message approvalId's item names, by its card's index, whole. It counts as shown to the person once the
// app has drawn it and says so with SayFileShown, and an approval waits for that. Read within ReadTimeout on the caller's
// thread.
func (self *SidecarApprovals) ReadFile(approvalId *Id, index int64) (*SidecarApprovalFile, error) {
	return traceWithReturnError(func() (*SidecarApprovalFile, error) {
		if err := self.callErr(); err != nil {
			return nil, err
		}
		if approvalId == nil || index < 0 {
			return nil, errSidecarApprovalsArgument
		}
		backend, ok := self.backend.(sidecarApprovalFilesBackend)
		if !ok {
			return nil, errSidecarApprovalUnknown
		}
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.ReadTimeout)
		defer cancel()
		id := sidecar.Id(approvalId.id)
		shown, err := backend.file(ctx, id, int(index))
		if err != nil {
			return nil, err
		}
		self.noteFileRead(id, index, shown.Sha256)
		return &SidecarApprovalFile{
			Index: index, Name: shown.Name, Type: shown.Type, Text: strings.Join(shown.Lines, "\n"), Image: shown.Image,
		}, nil
	})
}

// The app has drawn the file that ReadFile answered for index, whole, a picture as a picture, and the person has it in front
// of them. Until it says so of each file that is not InText, the message can't be approved here
// (SidecarApprovalFileCard.Shown). Of a file that could not be drawn it is never said, and a file that this app hasn't read
// stays unseen.
func (self *SidecarApprovals) SayFileShown(approvalId *Id, index int64) {
	trace(func() {
		if approvalId == nil || !self.noteFileShown(sidecar.Id(approvalId.id), index) {
			return
		}
		self.wakeListeners()
	})
}

// Notes that the app read a file whole, the oldest item's forgotten past DecidedMaxCount items.
func (self *SidecarApprovals) noteFileRead(id sidecar.Id, index int64, sha256 string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.filesSeen == nil {
		self.filesSeen = map[sidecar.Id]*sidecarApprovalFilesSeen{}
	}
	if self.filesSeen[id] == nil {
		self.filesSeen[id] = &sidecarApprovalFilesSeen{read: map[int64]string{}}
		self.filesSeenOrder = append(self.filesSeenOrder, id)
		if self.settings.DecidedMaxCount < len(self.filesSeenOrder) {
			delete(self.filesSeen, self.filesSeenOrder[0])
			self.filesSeenOrder = slices.Delete(self.filesSeenOrder, 0, 1)
		}
	}
	self.filesSeen[id].read[index] = sha256
}

// Whether the file at index counts as shown only now.
func (self *SidecarApprovals) noteFileShown(id sidecar.Id, index int64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	seen := self.filesSeen[id]
	if seen == nil || seen.read[index] == "" || slices.Contains(seen.shown, seen.read[index]) {
		return false
	}
	seen.shown = append(seen.shown, seen.read[index])
	return true
}

// Whether the app drew the file of the item id. Called under stateLock.
func (self *SidecarApprovals) isFileShownWithLock(id sidecar.Id, file *SidecarApprovalFileCard) bool {
	seen := self.filesSeen[id]
	return file.InText || seen != nil && slices.Contains(seen.shown, file.Sha256)
}

// item's files with those marked that the app drew, in a list of their own. Called under stateLock.
func (self *SidecarApprovals) markFilesWithLock(item *SidecarApprovalItem) {
	if item.Files == nil || item.ApprovalId == nil {
		return
	}
	item.Files = item.Files.copied()
	for _, file := range item.Files.Files.getAll() {
		file.Shown = self.isFileShownWithLock(sidecar.Id(item.ApprovalId.id), file)
	}
}

// The hashes of item's files, all of them shown in its text or drawn by the app, in the message's order; nil for an item
// that names none. errSidecarApprovalFiles where one was not shown.
func (self *SidecarApprovals) filesShownOf(id sidecar.Id, item *SidecarApprovalItem) ([]string, error) {
	if item.Files == nil {
		return nil, nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	shown := []string{}
	for _, file := range item.Files.Files.getAll() {
		if !self.isFileShownWithLock(id, file) {
			return nil, errSidecarApprovalFiles
		}
		shown = append(shown, file.Sha256)
	}
	return shown, nil
}
