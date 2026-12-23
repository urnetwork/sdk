//go:build !ios_extension && !js

// The files of a message to support that waits for its decision (DESIGN-COMPUTE §28.8; the core's
// approval_compute_support_files.go), on SidecarApprovals. The device whose agent wrote the message holds its files, so
// it alone approves it, once its app showed the person each file whole:
//
//	Files      on the item: each file's name, type, size and hash, and InText where the item's Text holds it whole
//	           already, as it does a text file of the size a card shows
//	ReadFile   any other file whole, a text's lines or an image's bytes, for the app to show; the app calls it as it
//	           shows the file, since each file read here counts as shown to the person
//	Decide     approves only once every file is in the text or was read; before that it answers a refusal that says so,
//	           and nothing is signed. Withheld says why another device, or a file that changed, takes no approval, and
//	           the item then offers deny alone. A remote-mode app signs none of its daemon's own requests (D-SDK-9), so
//	           ur approve on that computer shows and approves its text files

package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// An approval of a message whose files the app did not all show.
var errSidecarApprovalFiles = errors.New("show each of the message's files whole before approving it")

// One file of a waiting message. json in the C ABI and js.
type SidecarApprovalFileCard struct {
	// Its place in the message, which ReadFile takes.
	Index int64 `json:"index"`
	// Escaped as untrusted text.
	Name string `json:"name"`
	// text, png or jpeg.
	Type      string `json:"type"`
	ByteCount int64  `json:"byte_count"`
	// The hash the request signed, in hex.
	Sha256 string `json:"sha256"`
	// The item's Text holds it whole.
	InText bool `json:"in_text,omitempty"`
}

// A message's files, in its order.
type SidecarApprovalFileCardList struct {
	exportedList[*SidecarApprovalFileCard]
}

// An empty list.
func NewSidecarApprovalFileCardList() *SidecarApprovalFileCardList {
	return &SidecarApprovalFileCardList{
		exportedList: *newExportedList[*SidecarApprovalFileCard](),
	}
}

// The files of a waiting message as this device can show them.
type SidecarApprovalFiles struct {
	Files *SidecarApprovalFileCardList `json:"files"`
	// Why this device takes no approval of them; empty where it holds each whole.
	Withheld string `json:"withheld,omitempty"`
}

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

// The core's cards as the app binds them; nil for none.
func sidecarApprovalFilesOf(cards *sidecar.SupportFileCards) *SidecarApprovalFiles {
	if cards == nil {
		return nil
	}
	bound := &SidecarApprovalFiles{Files: NewSidecarApprovalFileCardList(), Withheld: cards.Withheld}
	for _, card := range cards.Files {
		bound.Files.Add(&SidecarApprovalFileCard{
			Index: int64(card.Index), Name: card.Name, Type: card.Type, ByteCount: card.Bytes, Sha256: card.Sha256, InText: card.InText,
		})
	}
	return bound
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

// One file of the message approvalId's item names, by its card's index, whole: the app shows it to the person, and it
// counts as shown when they approve. Read within ReadTimeout on the caller's thread.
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
		self.noteFileShown(id, shown.Sha256)
		return &SidecarApprovalFile{
			Index: index, Name: shown.Name, Type: shown.Type, Text: strings.Join(shown.Lines, "\n"), Image: shown.Image,
		}, nil
	})
}

// Notes that the app read a file whole, the oldest item's forgotten past DecidedMaxCount items.
func (self *SidecarApprovals) noteFileShown(id sidecar.Id, sha256 string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.filesShown == nil {
		self.filesShown = map[sidecar.Id][]string{}
	}
	if _, held := self.filesShown[id]; !held {
		self.filesShownOrder = append(self.filesShownOrder, id)
		if self.settings.DecidedMaxCount < len(self.filesShownOrder) {
			delete(self.filesShown, self.filesShownOrder[0])
			self.filesShownOrder = slices.Delete(self.filesShownOrder, 0, 1)
		}
	}
	if !slices.Contains(self.filesShown[id], sha256) {
		self.filesShown[id] = append(self.filesShown[id], sha256)
	}
}

// The hashes of item's files, all of them shown in its text or read here, in the message's order; nil for an item that
// names none. errSidecarApprovalFiles where one was not shown.
func (self *SidecarApprovals) filesShownOf(id sidecar.Id, item *SidecarApprovalItem) ([]string, error) {
	if item.Files == nil {
		return nil, nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	shown := []string{}
	for _, file := range item.Files.Files.getAll() {
		if !file.InText && !slices.Contains(self.filesShown[id], file.Sha256) {
			return nil, errSidecarApprovalFiles
		}
		shown = append(shown, file.Sha256)
	}
	return shown, nil
}
