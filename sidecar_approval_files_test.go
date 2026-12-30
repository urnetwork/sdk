//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A backend whose device holds the files of a waiting message, and what each approval named as shown.
type testApprovalFilesBackend struct {
	testApprovalsBackend
	files []*sidecar.SupportFileShown
	shown [][]string
}

func (self *testApprovalFilesBackend) file(ctx context.Context, approvalId sidecar.Id, index int) (*sidecar.SupportFileShown, error) {
	if len(self.files) <= index {
		return nil, sidecar.ErrApprovalFileUnknown
	}
	return self.files[index], nil
}

func (self *testApprovalFilesBackend) decide(ctx context.Context, item *SidecarApprovalItem, decision string, selected []uint32, signer SidecarPresenceSigner) (string, error) {
	self.shown = append(self.shown, item.filesShown)
	return self.testApprovalsBackend.decide(ctx, item, decision, selected, signer)
}

// An app approves a message with files only once each was in the item's text, or read whole and said to be drawn; a denial
// needs none.
func TestDecideApprovesFilesOnceEachIsShown(t *testing.T) {
	text, picture := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cards := &sidecar.SupportFileCards{Files: []*sidecar.SupportFileCard{
		{Index: 0, Name: "notes.txt", Type: sidecar.ApprovalFileText, Bytes: 6, Sha256: text, InText: true},
		{Index: 1, Name: "screen.png", Type: sidecar.ApprovalFilePng, Bytes: 3, Sha256: picture},
	}}
	bound := sidecarApprovalFilesOf(cards)
	if bound.Files.Len() != 2 || bound.Files.Get(1).Index != 1 || bound.Files.Get(1).ByteCount != 3 || !bound.Files.Get(0).InText || sidecarApprovalFilesOf(nil) != nil {
		t.Fatalf("the files: %+v", bound)
	}

	local := newTestSidecarWorld(t).open(t)
	backend := &testApprovalFilesBackend{files: []*sidecar.SupportFileShown{
		{SupportFileCard: *cards.Files[0], Lines: []string{"step 3", "failed"}}, {SupportFileCard: *cards.Files[1], Image: []byte("png")},
	}}
	local.stateLock.Lock()
	local.approvalsBackend = backend
	local.stateLock.Unlock()
	approvals := local.GetApprovals()
	newItem := func() *SidecarApprovalItem {
		return &SidecarApprovalItem{ApprovalId: NewId(), Kind: SidecarApprovalKindRequest, Action: "support_send", RequestSha256: testShownSha256, Files: bound,
			Decisions: newSidecarDecisionList([]string{SidecarDecisionApprove, SidecarDecisionDeny}), source: sidecarApprovalSourceRequest}
	}
	item, denied := newItem(), newItem()
	backend.set(item, denied)
	approve := func() *SidecarResult {
		return awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
			approvals.DecideRequest(item.ApprovalId, item.RequestSha256, SidecarDecisionApprove, nil, callback)
		})
	}
	if result := approve(); result.Ok || result.Code != SidecarCodeInvalidArgument || len(backend.shown) != 0 {
		t.Fatalf("before the image was shown: %+v", result)
	}
	// another item's image is not this one's, and one that this app hasn't read can't have been drawn
	if _, err := approvals.ReadFile(denied.ApprovalId, 1); err != nil {
		t.Fatal(err)
	}
	approvals.SayFileShown(denied.ApprovalId, 1)
	approvals.SayFileShown(item.ApprovalId, 1)
	approvals.SayFileShown(nil, 1)
	if result := approve(); result.Ok {
		t.Fatalf("another item's image counted: %+v", result)
	}
	for _, index := range []int64{-1, 2} {
		if file, err := approvals.ReadFile(item.ApprovalId, index); err == nil {
			t.Errorf("file %d: %+v", index, file)
		}
	}
	if file, err := approvals.ReadFile(item.ApprovalId, 0); err != nil || file.Text != "step 3\nfailed" || file.Image != nil || file.Name != "notes.txt" {
		t.Fatalf("the text: %+v, %v", file, err)
	}
	if file, err := approvals.ReadFile(item.ApprovalId, 1); err != nil || string(file.Image) != "png" || file.Text != "" || file.Type != "png" {
		t.Fatalf("the image: %+v, %v", file, err)
	}
	// it was read, and nothing says that it could be drawn
	if result := approve(); result.Ok || result.Code != SidecarCodeInvalidArgument || len(backend.shown) != 0 {
		t.Fatalf("read and not drawn: %+v", result)
	}
	approvals.SayFileShown(item.ApprovalId, 1)
	if result := approve(); !result.Ok || len(backend.shown) != 1 || !slices.Equal(backend.shown[0], []string{text, picture}) {
		t.Fatalf("once each was shown: %+v, %v", result, backend.shown)
	}
	result := awaitTestApprovalsResult(t, func(callback SidecarResultCallback) {
		approvals.DecideRequest(denied.ApprovalId, denied.RequestSha256, SidecarDecisionDeny, nil, callback)
	})
	if !result.Ok || len(backend.shown) != 2 || backend.shown[1] != nil {
		t.Fatalf("a denial: %+v, %v", result, backend.shown)
	}
}
