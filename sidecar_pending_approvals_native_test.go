//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The native entry point needs no Team API route and a same-credential relogin retires the review on the same handles.
func TestSidecarPendingApprovalsBindsItsOpeningSignIn(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, gets := owner.api(t, ctx, nil)
	networkId, memberId := owner.wire.networkId.String(), owner.memberId.String()
	var review *sidecarPendingApprovalsReview
	var body string
	var err error
	for ctx.Err() == nil {
		review, err = owner.local.getPendingForMemberWithApi(api, networkId, memberId)
		if err == nil && review != nil {
			body, err = review.json()
			if err == nil {
				break
			}
		}
		runtime.Gosched()
	}
	if body == "" || err != nil || gets.Load() != 0 || strings.Contains(body, jwt) {
		t.Fatalf("the native review did not publish on the enrolled sign-in: %v", err)
	}
	var sources map[string]struct {
		Status string            `json:"status"`
		Items  []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal([]byte(body), &sources); err != nil {
		t.Fatal(err)
	}
	if len(sources) != 3 || sources["authority"].Items == nil || sources["record"].Items == nil ||
		sources["directory"].Items == nil || sources["directory"].Status != "not_applicable" {
		t.Fatalf("the three source reads did not distinguish coverage: %s", body)
	}
	if other, err := owner.local.getPendingForMemberWithApi(api, networkId, sidecar.NewId().String()); other != nil || err == nil {
		t.Fatal("a different expected member received the review")
	}
	api.SetByJwt(jwt)
	if body, err := review.json(); body != "" || !errors.Is(err, errSidecarPendingApprovalsChanged) {
		t.Fatal("the old review published after the same sign-in bytes were restored")
	}
}

// A synthetic encoder can change the opening sign-in after the row was ready but before bytes leave native code.
type testPendingApprovalsEncoder func() ([]byte, error)

func (self testPendingApprovalsEncoder) MarshalJSON() ([]byte, error) {
	return self()
}

func TestSidecarPendingApprovalsRefusesSignInChangedDuringEncoding(t *testing.T) {
	world := newTestTeamPageRead(t)
	networkId := teamTestSidecarId(t, credentialTestNetworkId)
	memberId := teamTestSidecarId(t, teamTestMemberId)
	signIn := captureSidecarDisclosureSignIn(world.owner, world.owner.Core(), world.api, networkId, memberId)
	if signIn == nil || !signIn.current() {
		t.Fatal("the synthetic actor did not acquire its original sign-in")
	}
	encoder := testPendingApprovalsEncoder(func() ([]byte, error) {
		world.api.SetByJwt(world.jwt)
		return []byte(`{"record":{"status":"complete","items":[]}}`), nil
	})
	if data, err := encodeSidecarPendingApprovals(t.Context(), signIn.current, encoder); data != "" || !errors.Is(err, errSidecarPendingApprovalsChanged) {
		t.Fatal("the old sign-in published encoded bytes")
	}
}

// Opened authority details and the coverage of the two unavailable sources survive JSON. A cleanup row has
// separate detail status because a review has never shown the workers affected by revoking it.
func TestSidecarPendingApprovalsPreservesSourceAndCardFields(t *testing.T) {
	approvalId := sidecar.NewId()
	encoded, err := json.Marshal(sidecarPendingApprovalsPresentationOf(&sidecar.MemberPendingApprovals{
		AuthorityStatus: sidecar.MemberPendingApprovalComplete,
		RecordStatus:    sidecar.MemberPendingApprovalUnavailable,
		DirectoryStatus: sidecar.MemberPendingApprovalNotApplicable,
		Authority: []*sidecar.SidecarApprovalItem{
			{ApprovalId: approvalId, Kind: sidecar.SidecarApprovalCleanup, Position: 7, Decisions: []string{SidecarDecisionDeny}},
			{ApprovalId: sidecar.NewId(), Kind: sidecar.SidecarApprovalAdmission, SidecarId: &approvalId,
				SafetyNumber: "1234567890", Decisions: []string{SidecarDecisionApprove, SidecarDecisionDeny}},
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, field := range []string{`"authority":{"status":"complete"`, `"record":{"status":"unavailable","items":[]}`,
		`"directory":{"status":"not_applicable","items":[]}`, `"details_status":"unavailable"`,
		`"kind":"admissions_near_cap"`, `"kind":"admission"`, `"position":7`, `"safety_number":"1234567890"`} {
		if !strings.Contains(body, field) {
			t.Fatalf("the review projection lost %s: %s", field, body)
		}
	}
	if strings.Contains(body, `"cleanup":`) {
		t.Fatal("the inventory fabricated a cleanup preview")
	}
}
