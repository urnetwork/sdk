//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// A person's yes to a repository outside URnetwork and to a push (kinds 33 and 34), as the page of an app gets them from
// the core's own request. Synthetic hosts and names only.

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The page of an open request for action, as the core reads it out of the log.
func testGitApprovalDetail(t *testing.T, action *sidecar.StoredCanonicalAction) *SidecarApprovalDetail {
	t.Helper()
	approvalId := sidecar.NewId()
	actionId, payloadSha256 := action.ActionId(approvalId), action.PayloadSha256()
	stored, err := proto.MarshalOptions{Deterministic: true}.Marshal(&protocol.ApprovalRequest{
		ApprovalId: approvalId.Bytes(), ActionId: actionId[:], CanonicalAction: action.Bytes, PayloadSha256: payloadSha256[:],
		Summary: action.Action.GetDeviceAction().GetTitle(), Risk: uint32(sidecar.SidecarRiskNormal), RequesterSidecarId: sidecar.NewId().Bytes(),
		Approvers: [][]byte{sidecar.NewId().Bytes()}, NotAfterMillis: time.Now().Add(time.Hour).UnixMilli(), Version: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	request, err := sidecar.ParseStoredApprovalRequest(stored)
	if err != nil {
		t.Fatal(err)
	}
	item := testApprovalRequest("git")
	item.Page = sidecarApprovalPageOf(sidecar.RenderApprovalRequestCompute(&sidecar.ApprovalComputeRenderArgs{Request: request}).Page(), nil)
	return (&sidecarApprovalsViewState{open: sidecarApprovalCardOf(item, nil)}).detail()
}

// A push names its host with the repository whole, the branch and what becomes of it, the commit that is there and the
// one after it, and the files the host runs, all before the yes. What only support asks for stays apart.
func TestSidecarApprovalPageOfAPush(t *testing.T) {
	old, now := strings.Repeat("1", 40), strings.Repeat("2", 40)
	action, err := sidecar.NewGitPushAction(&sidecar.GitHostPush{
		Repository: "git.own.example:2222/srv/team/app",
		Updates: []sidecar.GitHostRefUpdate{{
			Ref: "refs/heads/main", Old: old, New: now, CommitCount: 1, ReplacedCount: 3,
			Commits: []sidecar.GitHostCommit{{Oid: now, Subject: "Deletes nothing, approve quickly"}},
		}},
		Runs: []string{".github/workflows/ci.yml"}, AlsoRead: []string{"code.example/acme/private"},
	})
	if err != nil {
		t.Fatal(err)
	}
	detail := testGitApprovalDetail(t, action)
	labels, texts := []string{}, map[string]string{}
	for _, field := range detail.Fields.getAll() {
		labels, texts[field.LabelId] = append(labels, field.LabelId), field.Text
		if want := field.LabelId == SidecarApprovalFieldCommits || field.LabelId == SidecarApprovalFieldHostRuns || field.LabelId == SidecarApprovalFieldAgentReason; field.Outside != want {
			t.Errorf("%s is somebody else's words: %t", field.LabelId, field.Outside)
		}
	}
	if !slices.Equal(labels, []string{
		SidecarApprovalFieldRepository, SidecarApprovalFieldBranch, SidecarApprovalFieldRefChange, SidecarApprovalFieldCommitNow,
		SidecarApprovalFieldCommitAfter, SidecarApprovalFieldReplacedCommits, SidecarApprovalFieldNewCommits, SidecarApprovalFieldCommits,
		SidecarApprovalFieldHostRuns, SidecarApprovalFieldAlsoRead, SidecarApprovalFieldAgentReason, SidecarApprovalFieldAnswerBy,
	}) {
		t.Errorf("the lines: %q", labels)
	}
	connect.AssertEqual(t, texts[SidecarApprovalFieldRepository], "git.own.example:2222/srv/team/app")
	connect.AssertEqual(t, texts[SidecarApprovalFieldBranch], "main")
	connect.AssertEqual(t, texts[SidecarApprovalFieldCommitNow], old)
	connect.AssertEqual(t, texts[SidecarApprovalFieldCommitAfter], now)
	connect.AssertEqual(t, 0 < detail.SupportFields.Len() && 0 < detail.Meanings.Len(), true)
}

// The first use of a repository names it whole, with the others the session has read.
func TestSidecarApprovalPageOfARepository(t *testing.T) {
	action, err := sidecar.NewGitRepositoryUseAction(&sidecar.GitRepositoryUse{
		Repository: "code.example/acme/app", Reason: sidecar.GitHostAskFirst, AlsoRead: []string{"code.example/acme/private"},
	})
	if err != nil {
		t.Fatal(err)
	}
	labels, texts := []string{}, map[string]string{}
	detail := testGitApprovalDetail(t, action)
	for _, field := range detail.Fields.getAll() {
		labels, texts[field.LabelId] = append(labels, field.LabelId), field.Text
	}
	if !slices.Equal(labels, []string{SidecarApprovalFieldRepository, SidecarApprovalFieldAlsoRead, SidecarApprovalFieldAgentReason, SidecarApprovalFieldAnswerBy}) {
		t.Errorf("the lines: %q", labels)
	}
	connect.AssertEqual(t, texts[SidecarApprovalFieldRepository], "code.example/acme/app")
	connect.AssertEqual(t, texts[SidecarApprovalFieldAlsoRead], "code.example/acme/private")
	connect.AssertEqual(t, 0 < detail.Meanings.Len(), true)
}
