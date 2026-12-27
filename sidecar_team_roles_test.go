//go:build !ios_extension && !js

package sdk

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The Team screen's role change and approval over ur daemon: the plan and the open changes are unconfirmed reads, the
// two signatures its Confirm methods sent confirmed, each with what the person was shown; a request naming no member, no
// role or no effect asks the daemon for nothing, and the daemon's refusal reaches the person in its words.
func TestSidecarTeamRolesAreTheDaemonsAnswers(t *testing.T) {
	proposalId := strings.Repeat("ab", 32)
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminMemberRolePlan: map[string]any{
			"member_id": teamTestOtherMemberId, "role": "member", "new_role": "admin", "admin_set": true, "signatures": 2,
			"admin_count": 4, "admin_threshold": 2,
		},
		sidecarControlMethodAdminMemberRole: map[string]any{"entry_version": 9, "proposal_id": proposalId},
		sidecarControlMethodAdminMemberProposals: map[string]any{"proposals": []map[string]any{{
			"proposal_id": proposalId, "moves": []map[string]any{{"member_id": teamTestOtherMemberId, "role": "member", "new_role": "admin"}},
			"admin_count": 4, "admin_threshold": 2, "signed_by": []string{teamTestMemberId}, "signatures": 2,
			"proposed_at": 9, "not_after_ms": 1800000000000, "may_sign": true, "effect": "synthetic-effect",
			"inboxes": []map[string]any{{"repo_id": teamTestOtherMemberId, "inbox": "admin", "keys": "waiting", "notice": "synthetic notice", "holds": true}},
		}}},
		sidecarControlMethodAdminMemberCosign: map[string]any{"entry_version": 10, "completes": true},
	}}
	team := newTestTeam(t, &sidecarTeamRemoteCore{remote: daemon})
	answerOf := teamTestAnswerOf(t)
	role := `{"member_id":"` + teamTestOtherMemberId + `","role":"admin"}`

	plan, _ := answerOf(team.PlanChangeRole(role))["plan"].(map[string]any)
	connect.AssertEqual(t, plan["role"], "member")
	connect.AssertEqual(t, plan["new_role"], "admin")
	connect.AssertEqual(t, plan["signatures"], float64(2))
	connect.AssertEqual(t, plan["admin_count"], float64(4))
	changed := answerOf(team.ChangeRole(role))
	connect.AssertEqual(t, changed["ok"], true)
	change, _ := changed["change"].(map[string]any)
	connect.AssertEqual(t, change["proposal_id"], proposalId)
	proposals, _ := answerOf(team.MemberProposals())["proposals"].([]any)
	if len(proposals) != 1 {
		t.Fatalf("the open changes: %v", proposals)
	}
	proposal, _ := proposals[0].(map[string]any)
	connect.AssertEqual(t, proposal["may_sign"], true)
	connect.AssertEqual(t, proposal["signed_by"], []any{teamTestMemberId})
	// what the cosigner reads before signing: an inbox whose keys the change may take along
	inboxes, _ := proposal["inboxes"].([]any)
	if len(inboxes) != 1 {
		t.Fatalf("the inboxes the change may lose: %v", inboxes)
	}
	inbox, _ := inboxes[0].(map[string]any)
	connect.AssertEqual(t, inbox["notice"], "synthetic notice")
	connect.AssertEqual(t, inbox["keys"], "waiting")
	approve := `{"proposal_id":"` + proposalId + `","effect":"synthetic-effect"}`
	approved := answerOf(team.ApproveMemberProposal(approve))
	connect.AssertEqual(t, approved["ok"], true)
	cosign, _ := approved["cosign"].(map[string]any)
	connect.AssertEqual(t, cosign["completes"], true)

	calls := daemon.taken()
	for i, want := range []struct {
		method    string
		confirmed bool
		params    string
	}{
		{sidecarControlMethodAdminMemberRolePlan, false, role},
		// what may hold the change is read again before it is signed
		{sidecarControlMethodAdminMemberRolePlan, false, role},
		{sidecarControlMethodAdminMemberRole, true, role},
		// whom the change waits for
		{sidecarControlMethodApprovalsList, false, ""},
		{sidecarControlMethodAdminMemberProposals, false, ""},
		{sidecarControlMethodAdminMemberCosign, true, approve},
	} {
		if len(calls) <= i {
			t.Fatalf("the daemon heard %d calls", len(calls))
		}
		connect.AssertEqual(t, calls[i].method, want.method)
		connect.AssertEqual(t, calls[i].confirmed, want.confirmed)
		if want.params != "" {
			connect.AssertEqual(t, string(calls[i].params), want.params)
		}
	}

	for name, answer := range map[string]map[string]any{
		"no member": answerOf(team.PlanChangeRole(`{"role":"admin"}`)),
		"no role":   answerOf(team.ChangeRole(`{"member_id":"` + teamTestOtherMemberId + `"}`)),
		"a word":    answerOf(team.ChangeRole(`{"member_id":"` + teamTestOtherMemberId + `","role":"Admin"}`)),
		"no effect": answerOf(team.ApproveMemberProposal(`{"proposal_id":"` + proposalId + `"}`)),
	} {
		if answer["ok"] == true || answer["code"] != sidecarTeamCodeRequest {
			t.Errorf("%s: %v", name, answer)
		}
	}
	connect.AssertEqual(t, len(daemon.taken()), len(calls))

	daemon.refusal = &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: sidecar.ErrMemberRoleSelf.Error()}
	refused := answerOf(team.ChangeRole(role))
	if message, _ := refused["message"].(string); refused["ok"] == true || !strings.Contains(message, sidecar.ErrMemberRoleSelf.Error()) {
		t.Errorf("a refused change: %v", refused)
	}
}

// A role that would lose the admin inbox's keys is refused with the plan and nothing is signed, unless the person read
// that and goes on.
func TestSidecarTeamChangeRoleIsHeldForTheAdminInboxsKeys(t *testing.T) {
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminMemberRolePlan: map[string]any{
			"member_id": teamTestOtherMemberId, "role": "admin", "new_role": "member", "admin_set": true, "signatures": 1,
			"admin_count": 1, "admin_threshold": 1, "inboxes": []map[string]any{{
				"repo_id": teamTestMemberId, "inbox": "admin", "keys": "waiting", "notice": "synthetic notice", "holds": true,
			}},
		},
		sidecarControlMethodAdminMemberRole: map[string]any{"entry_version": 9},
	}}
	team := newTestTeam(t, &sidecarTeamRemoteCore{remote: daemon})
	answerOf := teamTestAnswerOf(t)
	request := `{"member_id":"` + teamTestOtherMemberId + `","role":"member"}`
	held := answerOf(team.ChangeRole(request))
	plan, _ := held["plan"].(map[string]any)
	if inboxes, _ := plan["inboxes"].([]any); held["ok"] == true || held["code"] != sidecarTeamCodeInboxKeys || held["message"] != "synthetic notice" || len(inboxes) != 1 {
		t.Fatalf("a held change: %v", held)
	}
	loses := strings.TrimSuffix(request, "}") + `,"lose_inboxes":true}`
	if changed := answerOf(team.ChangeRole(loses)); changed["ok"] != true {
		t.Fatalf("a change by a person who read what is lost: %v", changed)
	}
	calls := daemon.taken()
	if len(calls) != 2 || calls[0].method != sidecarControlMethodAdminMemberRolePlan || calls[1].method != sidecarControlMethodAdminMemberRole ||
		string(calls[1].params) != loses {
		t.Errorf("the daemon heard %d calls: %+v", len(calls), calls)
	}
}

// A role that takes a paid seat where the Team has none free is refused as an invitation past the seats is, by the plan and
// by the change alike, with the limit for an app that words it itself; nothing is signed, whatever the person read of the
// inboxes. The open changes name it for the admin who is asked.
func TestSidecarTeamRoleNeedsAFreeSeat(t *testing.T) {
	refusal := &sidecar.QuotaRefusal{LimitKey: sidecar.QuotaLimitKeyTeamSeats, Limit: 3, Used: 3, Upgrade: true}
	seats := map[string]any{"limit_key": refusal.LimitKey, "limit": 3, "used": 3, "notice": sidecar.LimitSentence(refusal)}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminMemberRolePlan: map[string]any{
			"member_id": teamTestOtherMemberId, "role": "auditor", "new_role": "member", "signatures": 1, "admin_count": 1, "admin_threshold": 1, "seats": seats,
		},
		sidecarControlMethodAdminMemberProposals: map[string]any{"proposals": []map[string]any{{
			"proposal_id": strings.Repeat("ab", 32), "moves": []map[string]any{{"member_id": teamTestOtherMemberId, "role": "auditor", "new_role": "admin"}},
			"admin_count": 4, "admin_threshold": 2, "signed_by": []string{teamTestMemberId}, "signatures": 2,
			"proposed_at": 9, "not_after_ms": 1800000000000, "may_sign": true, "effect": "synthetic-effect", "seats": seats,
		}}},
	}}
	team := newTestTeam(t, &sidecarTeamRemoteCore{remote: daemon})
	answerOf := teamTestAnswerOf(t)
	role := `{"member_id":"` + teamTestOtherMemberId + `","role":"member"}`
	for name, answer := range map[string]map[string]any{"the plan": answerOf(team.PlanChangeRole(role)), "the change": answerOf(team.ChangeRole(role))} {
		plan, _ := answer["plan"].(map[string]any)
		if answer["ok"] == true || answer["code"] != sidecarTeamCodeUpgrade || answer["limit_key"] != refusal.LimitKey || answer["limit"] != float64(3) ||
			answer["message"] != sidecar.LimitSentence(refusal) || plan["role"] != "auditor" {
			t.Errorf("%s: %v", name, answer)
		}
	}
	proposals, _ := answerOf(team.MemberProposals())["proposals"].([]any)
	if len(proposals) != 1 {
		t.Fatalf("the open changes: %v", proposals)
	}
	proposal, _ := proposals[0].(map[string]any)
	if named, _ := proposal["seats"].(map[string]any); named["notice"] != sidecar.LimitSentence(refusal) {
		t.Errorf("the open change names %v", named)
	}
	for _, call := range daemon.taken() {
		if call.confirmed {
			t.Errorf("%s was signed", call.method)
		}
	}

	// a core on this device, a phone's: its own refusal and api's read alike
	for _, err := range []error{
		&sidecar.TeamSeatsError{Refusal: refusal},
		fmt.Errorf("%w: %w", sidecar.ErrSidecarActRefused, &sidecar.SidecarApiError{Status: http.StatusPaymentRequired, QuotaRefusal: refusal}),
	} {
		if answer := team.coreRefusal(err); answer.Code != sidecarTeamCodeUpgrade || answer.LimitKey != refusal.LimitKey || answer.Limit != 3 || answer.Message != sidecar.LimitSentence(refusal) {
			t.Errorf("%v: %+v", err, answer)
		}
	}
	if bound := sidecarTeamProposalOf(&sidecar.MemberProposal{Seats: refusal}); bound.Seats == nil || bound.Seats.Notice != sidecar.LimitSentence(refusal) {
		t.Errorf("a phone's open change names %+v", bound.Seats)
	}
}

// The daemon's role methods and their bodies are ur's.
func TestSidecarTeamRemoteRoleMethodsMatchUr(t *testing.T) {
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_admin_member_role.go"))
	for own, name := range map[string]string{
		sidecarControlMethodAdminMemberRolePlan:  "urMethodAdminMemberRolePlan",
		sidecarControlMethodAdminMemberRole:      "urMethodAdminMemberRole",
		sidecarControlMethodAdminMemberProposals: "urMethodAdminMemberProposals",
		sidecarControlMethodAdminMemberCosign:    "urMethodAdminMemberCosign",
	} {
		if !strings.Contains(cli[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, cli[name])
		}
	}
	for declaration, fields := range map[string][]string{
		"urMemberRoleParams":    {`json:"network,omitempty"`, `json:"member_id"`, `json:"role"`},
		"urMemberRolePlanReply": {`json:"member_id"`, `json:"role"`, `json:"new_role"`, `json:"admin_set,omitempty"`, `json:"signatures"`, `json:"admin_count"`, `json:"admin_threshold"`, `json:"seats,omitempty"`},
		"urMemberRoleMove":      {`json:"member_id"`, `json:"role"`, `json:"new_role,omitempty"`},
		"urMemberProposalReply": {
			`json:"proposal_id"`, `json:"moves"`, `json:"admin_count"`, `json:"admin_threshold"`, `json:"signed_by"`, `json:"signatures"`,
			`json:"windowed,omitempty"`, `json:"proposed_at"`, `json:"not_after_ms"`, `json:"may_sign,omitempty"`, `json:"presence,omitempty"`, `json:"inboxes,omitempty"`, `json:"seats,omitempty"`, `json:"effect"`,
		},
		"urMemberSeats":           {`json:"limit_key"`, `json:"limit"`, `json:"used"`, `json:"notice"`},
		"urMemberProposalsParams": {`json:"network,omitempty"`},
		"urMemberProposalsReply":  {`json:"proposals"`},
		"urMemberCosignParams":    {`json:"network,omitempty"`, `json:"proposal_id"`, `json:"effect"`},
		"urMemberCosignReply":     {`json:"entry_version,omitempty"`, `json:"pending,omitempty"`, `json:"completes,omitempty"`},
	} {
		for _, field := range fields {
			if !strings.Contains(cli[declaration], field) {
				t.Errorf("%s lacks %s", declaration, field)
			}
		}
	}
}

// A core on this device, a phone's, names what a cosigner's signature may take along, as ur daemon's reply does: the
// shared inboxes and the Team's record whose keys may go, and the repos that may lose what was moved into them.
func TestSidecarTeamLocalProposalNamesWhatItMayTakeAlong(t *testing.T) {
	inboxes := []*sidecar.InboxKeys{
		{RepoId: sidecar.NewId(), Inbox: protocol.RepoInbox_REPO_INBOX_ADMIN, Keys: sidecar.InboxKeysWaiting},
		{RepoId: sidecar.NewId(), Keys: sidecar.InboxKeysWaiting, Record: true},
		{RepoId: sidecar.NewId(), Keys: sidecar.InboxKeysNobody, Moved: true, Name: "synthetic repo"},
	}
	bound := sidecarTeamProposalOf(&sidecar.MemberProposal{
		ProposalId: []byte{0xab}, MaySign: true, Effect: "synthetic-effect", Inboxes: inboxes,
	})
	connect.AssertEqual(t, bound.ProposalId, "ab")
	connect.AssertEqual(t, bound.MaySign, true)
	connect.AssertEqual(t, bound.Effect, "synthetic-effect")
	if len(bound.Inboxes) != len(inboxes) {
		t.Fatalf("%d of the %d rows", len(bound.Inboxes), len(inboxes))
	}
	for i, kind := range []string{"admin", "record", "moved"} {
		row := bound.Inboxes[i]
		connect.AssertEqual(t, row.RepoId.String(), inboxes[i].RepoId.String())
		connect.AssertEqual(t, row.Inbox, kind)
		connect.AssertEqual(t, row.Keys, inboxes[i].Keys)
		connect.AssertEqual(t, row.Notice, inboxes[i].Notice())
	}
	if none := sidecarTeamProposalOf(&sidecar.MemberProposal{}); len(none.Inboxes) != 0 {
		t.Errorf("a proposal that takes nothing along names %d rows", len(none.Inboxes))
	}
}
