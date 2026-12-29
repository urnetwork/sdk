//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A recovery's decisions on ur.io's page are the ones that the core gives this person: none where they may not stop it.
func TestPendingPageOffersARecoveryToWhoMayDecideIt(t *testing.T) {
	const approve, deny, revoke = sidecarApprovalApprove, sidecarApprovalDeny, sidecarApprovalRevoke
	at := time.UnixMilli(1)
	for _, c := range []struct {
		kind      string
		decisions []string
		want      [3]bool
	}{
		{SidecarApprovalKindRecoveryWindow, []string{approve, deny}, [3]bool{true, true, false}},
		{SidecarApprovalKindRecoveryWindow, []string{approve}, [3]bool{}},
		{SidecarApprovalKindRecoveryRebind, []string{revoke, deny}, [3]bool{false, true, true}},
		{SidecarApprovalKindRecoveryUnseen, []string{deny}, [3]bool{false, true, false}},
		{SidecarApprovalKindRevocationProposal, []string{approve, deny}, [3]bool{}},
	} {
		item := &sidecar.SidecarApprovalItem{ApprovalId: sidecar.NewId(), Kind: c.kind, Decisions: c.decisions, StopBy: sidecar.SidecarStopByOwner, Alone: true, ActivatesAfter: at}
		detail := sidecarPendingPageAuthorityCard(item, nil, sidecar.SidecarAdmissionClaims{}, SidecarSignOutHintEnds).detail
		connect.AssertEqual(t, [3]bool{detail.CanApprove, detail.CanDeny, detail.CanRevoke}, c.want)
		// that the device's app is signed out stands with the answer that does it
		connect.AssertEqual(t, detail.SignOutHintId == SidecarSignOutHintEnds, detail.CanRevoke)
	}
	// denying one from a device that the same code let in doesn't stop it, and the page says so
	item := &sidecar.SidecarApprovalItem{Kind: SidecarApprovalKindRecoveryWindow, Decisions: []string{approve, deny}, StopBy: sidecar.SidecarStopByOwner, Alone: true, DenyAsksSignature: true, ActivatesAfter: at}
	ids := []string{}
	for _, note := range sidecarPendingPageAuthorityCard(item, nil, sidecar.SidecarAdmissionClaims{MemberMine: true}, "").detail.Meanings.getAll() {
		ids = append(ids, note.Id)
	}
	connect.AssertEqual(t, ids, []string{sidecar.ApprovalNoteDoesRecoverMine, sidecar.ApprovalNoteDoesRecoverSameCode, sidecar.ApprovalNoteDoesRecoverFrom})
	// a browser that waits says what the code served to it can do
	ids = []string{}
	item = &sidecar.SidecarApprovalItem{Kind: SidecarApprovalKindAdmission, Decisions: []string{approve, deny}, Browser: true}
	for _, note := range sidecarPendingPageAuthorityCard(item, nil, sidecar.SidecarAdmissionClaims{}, "").detail.Meanings.getAll() {
		ids = append(ids, note.Id)
	}
	connect.AssertEqual(t, ids, []string{sidecar.ApprovalNoteDoesAdmitDevice, sidecar.ApprovalNoteDoesAdmitBrowser})
}

// ur.io's page says whom an approval lets into the Team, by the invite that this browser keeps, and shows no address that
// the request only claims as an invited one.
func TestPendingPageSaysWhomAnAdmissionLetsIn(t *testing.T) {
	item := &sidecar.SidecarApprovalItem{ApprovalId: sidecar.NewId(), Kind: SidecarApprovalKindAdmission, Decisions: []string{sidecarApprovalApprove}}
	claims := sidecar.SidecarAdmissionClaims{MemberEmail: "kim@team-test.example"}
	if detail := sidecarPendingPageAuthorityCard(item, nil, claims, "").detail; detail.Invited || detail.InvitedEmail != "" || detail.GivesRoleId != "" || detail.InTeam {
		t.Fatalf("a claimed address is shown as an invited one: %+v", detail)
	}
	item.Invite = &sidecar.SidecarApprovalInvite{SidecarMemberInvite: sidecar.SidecarMemberInvite{Email: "priya@team-test.example",
		Role: bridge.MemberRole_MEMBER_ROLE_ADMIN, AdmitRole: bridge.MemberRole_MEMBER_ROLE_MEMBER}}
	detail := sidecarPendingPageAuthorityCard(item, nil, claims, "").detail
	connect.AssertEqual(t, []string{detail.InvitedEmail, detail.GivesRoleId, detail.ClaimedMemberEmail}, []string{"priya@team-test.example", SidecarTeamRoleMember, "kim@team-test.example"})
	connect.AssertEqual(t, []bool{detail.Invited, detail.InTeam}, []bool{true, false})
	item.Invite.MemberStands = true
	connect.AssertEqual(t, sidecarPendingPageAuthorityCard(item, nil, claims, "").detail.InTeam, true)
}
