//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The changes of a person's role and the signatures on another admin's, by a member
// device (sidecar_team_role_source.go): the daemon's methods and params, the app's key
// between the two calls, and each refusal by the page's own id, over a daemon as in
// place. What the core itself refuses is its own tests' (sidecartest's role_change_test).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The core of a member device whose roles are changed by another: a daemon's, or this
// one, which records what it was asked.
type testTeamRoleCore struct {
	*testTeamAccessCore
	// nil for this one
	remote *sidecarTeamRemoteCore

	rolePlan   *sidecar.SidecarRolePlan
	rightsPlan *sidecar.SidecarRightsPlan
	reply      *sidecarControlTeamRoleReply
	asked      []string
	// what each signature had left of its time, nil where nobody asks
	bounds *testPresenceBounds
}

func (self *testTeamRoleCore) planRole(ctx context.Context, memberId sidecar.Id, role string, address string) (*sidecar.SidecarRolePlan, error) {
	if self.remote != nil {
		return self.remote.planRole(ctx, memberId, role, address)
	}
	self.asked = append(self.asked, fmt.Sprintf("plan %s %s", role, address))
	return self.rolePlan, self.err
}

func (self *testTeamRoleCore) signRole(ctx context.Context, memberId sidecar.Id, role string, address string, digest string, losesKeys bool) (*sidecarControlTeamRoleReply, error) {
	if self.remote != nil {
		return self.remote.signRole(ctx, memberId, role, address, digest, losesKeys)
	}
	if self.bounds != nil {
		self.bounds.note(ctx, "role")
	}
	self.asked = append(self.asked, fmt.Sprintf("sign %s %s %s", role, address, digest))
	return self.reply, self.err
}

func (self *testTeamRoleCore) planRoleRights(ctx context.Context, asked *sidecarTeamCoreRights) (*sidecar.SidecarRightsPlan, error) {
	if self.remote != nil {
		return self.remote.planRoleRights(ctx, asked)
	}
	return self.rightsPlan, self.err
}

func (self *testTeamRoleCore) signRoleRights(ctx context.Context, asked *sidecarTeamCoreRights, digest string) (*sidecarControlTeamRoleReply, error) {
	if self.remote != nil {
		return self.remote.signRoleRights(ctx, asked, digest)
	}
	return self.reply, self.err
}

func (self *testTeamRoleCore) signTeamChange(ctx context.Context, proposalId string, change string, addresses map[sidecar.Id]string, digest string) (*sidecarControlTeamRoleReply, error) {
	if self.remote != nil {
		return self.remote.signTeamChange(ctx, proposalId, change, addresses, digest)
	}
	if self.bounds != nil {
		self.bounds.note(ctx, "cosign")
	}
	self.asked = append(self.asked, fmt.Sprintf("cosign %s %s %s", proposalId, change, digest))
	return self.reply, self.err
}

// A source over that core, for a person signed in to the test server's Team.
func newTestTeamRoleSource(t *testing.T, core *testTeamRoleCore) (*sidecarTeamCoreSource, *teamTestServer) {
	t.Helper()
	server := newTeamTestServer()
	teamTestServeTeam(server)
	// a read for a member goes only where the core says that the sign-in's network is its own
	core.testTeamAccessCore = &testTeamAccessCore{testTeamCore: &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true,
		signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "owner"}}}
	team, api, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	return &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}, server
}

func testTeamRoleAsked() sidecarTeamRoleAsked {
	return sidecarTeamRoleAsked{memberId: teamTestOtherMemberId, address: "priya@team-test.example", role: SidecarTeamRoleAdmin}
}

// One change of a role from the plan to the signature over a daemon: the plan is a
// read, the first call the person's confirmed act, and the key signs the bytes that the
// daemon answered it with. The params are the daemon's own.
func TestSidecarTeamRemoteRoleChange(t *testing.T) {
	signer := newTestPresenceSigner(t)
	memberId, deviceId, actId := teamTestSidecarId(t, teamTestOtherMemberId), sidecar.Id{2}, sidecar.Id{9}
	countersigned := []byte("the act's countersigned bytes, as the daemon built them")
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodTeamRolesPlan: &sidecar.SidecarRolePlan{
			MemberId: memberId, Needed: 2, NeededBefore: 1, NeededAfter: 2, NeedsOwner: true, Replaces: "ab", Digest: "the plan",
			Roles: []*sidecar.TeamAccessRoleChange{{MemberId: memberId, Before: SidecarTeamRoleMember, After: SidecarTeamRoleAdmin}},
		},
		sidecarControlMethodTeamRolesChangeBegin:  map[string]any{"act_id": actId, "countersigned": countersigned},
		sidecarControlMethodTeamRolesChangeFinish: &sidecar.DaemonTeamRoleReply{ProposalId: "cd", Position: 12},
	}}
	core := &testTeamRoleCore{remote: &sidecarTeamRemoteCore{remote: daemon, presenceSigner: signer}}
	source, _ := newTestTeamRoleSource(t, core)
	core.access = &sidecar.TeamAccess{OneOwner: true, Devices: []*sidecar.TeamAccessDevice{
		{SidecarId: deviceId, MemberId: &memberId, Name: "a laptop"}, {SidecarId: sidecar.Id{3}, Name: "a server"},
	}}
	asked := testTeamRoleAsked()
	plan, err := source.planRole(t.Context(), asked)
	if err != nil {
		t.Fatal(err)
	}
	if plan.digest != "the plan" || plan.from != SidecarTeamRoleMember || plan.signaturesNeeded != 2 || plan.neededBefore != 1 || plan.neededAfter != 2 || !plan.needsOwner ||
		!plan.replaces || !slices.Equal(plan.devices, []sidecarTeamRoleDevice{{id: connect.Id(deviceId).String(), name: "a laptop"}}) {
		t.Errorf("the plan is %+v", plan)
	}
	if one, err := source.oneOwner(t.Context()); err != nil || !one {
		t.Errorf("one Owner: %t, %v", one, err)
	}
	signed, err := source.changeRole(t.Context(), asked, plan.digest, true)
	if err != nil || signed.signature != SidecarTeamSignatureProposed || signed.endsMillis == 0 {
		t.Fatalf("signed %+v, %v", signed, err)
	}

	calls := daemon.taken()
	planParams, beginParams, finishParams := &sidecar.DaemonTeamRoleParams{}, &sidecar.DaemonTeamRoleParams{}, &sidecar.DaemonPresenceFinishParams{}
	want := []struct {
		method string
		params any
	}{
		{method: sidecar.DaemonMethodTeamRolesPlan, params: planParams},
		{method: sidecar.DaemonMethodTeamRolesChangeBegin, params: beginParams},
		{method: sidecar.DaemonMethodTeamRolesChangeFinish, params: finishParams},
	}
	if len(calls) != len(want) {
		t.Fatalf("%d calls", len(calls))
	}
	for i, each := range want {
		testTeamRoleDecode(t, calls[i], each.method, i != 0, each.params)
	}
	for _, params := range []*sidecar.DaemonTeamRoleParams{planParams, beginParams} {
		if params.Network != "the paired network" || params.MemberId != memberId || params.Role != SidecarTeamRoleAdmin || params.Address == nil || *params.Address != asked.address {
			t.Errorf("asked %+v", params)
		}
	}
	if planParams.Digest != "" || beginParams.Digest != "the plan" || planParams.LoseInboxes || !beginParams.LoseInboxes || finishParams.ActId != actId || !signer.verifies(finishParams.Evidence, countersigned) {
		t.Errorf("the plan %+v, the first call %+v, the second %+v", planParams, beginParams, finishParams)
	}
}

func testTeamRoleDecode(t *testing.T, call testAuthFeaturesCall, method string, confirmed bool, params any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(call.params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(params); err != nil || call.method != method || call.confirmed != confirmed {
		t.Errorf("%s, confirmed %t, want %s: %v", call.method, call.confirmed, method, err)
	}
}

// The signature on another admin's change over a daemon names the row and the server's
// addresses of its people, "" for one that the server doesn't have.
func TestSidecarTeamRemoteChangeSign(t *testing.T) {
	memberId, goneId := teamTestSidecarId(t, teamTestOtherMemberId), sidecar.Id{7}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		// the Team's log covers no act yet: nothing to countersign
		sidecarControlMethodTeamChangesSignBegin:  map[string]any{"act_id": sidecar.Id{9}},
		sidecarControlMethodTeamChangesSignFinish: &sidecar.DaemonTeamRoleReply{Position: 12},
	}}
	core := &testTeamRoleCore{remote: &sidecarTeamRemoteCore{remote: daemon}}
	source, server := newTestTeamRoleSource(t, core)
	// the Team was not read yet, so each address is asked for by its person's id
	server.set("GET /network/members", 0, `{"members":[{"member_id":"`+teamTestOtherMemberId+`","user_id":"`+teamTestOtherUserId+`","email":"priya@team-test.example","role":"member"}]}`)
	core.access = &sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{
		{ProposalId: "ab", Change: sidecar.TeamAccessChangeRoles, Shown: true, Needed: 2, Counted: 1, MaySign: true, Completes: true, Digest: "what it says", Roles: []*sidecar.TeamAccessRoleChange{
			{MemberId: memberId, Before: SidecarTeamRoleMember, After: SidecarTeamRoleAdmin}, {MemberId: goneId, Before: SidecarTeamRoleAdmin, After: SidecarTeamRoleMember},
		}},
		{ProposalId: "cd", Change: sidecar.TeamAccessChangeDeviceRevoke, Shown: true, MaySign: true, Digest: "a device"},
		{ProposalId: "ef", Change: sidecar.TeamAccessChangeMemberRemove, Shown: true, Signed: true, MemberId: &memberId, Digest: "signed"},
	}}
	if count, err := source.waitingChanges(t.Context()); err != nil || count != 1 {
		t.Errorf("%d wait, %v", count, err)
	}
	access, err := source.access(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(server.seen(), func(request teamSeenRequest) bool {
		return request.path == "/network/members" && strings.Contains(request.rawQuery, teamTestMemberId)
	}) {
		t.Errorf("asked %+v, and not from the id before the person's", server.seen())
	}
	proposal := access.proposals[0]
	signed, err := source.signChange(t.Context(), proposal, access.emails)
	if err != nil || signed.signature != SidecarTeamSignatureDone {
		t.Fatalf("signed %+v, %v", signed, err)
	}
	calls := daemon.taken()
	if len(calls) != 2 {
		t.Fatalf("%d calls", len(calls))
	}
	params, finish := &sidecar.DaemonTeamChangeSignParams{}, &sidecar.DaemonPresenceFinishParams{}
	testTeamRoleDecode(t, calls[0], sidecar.DaemonMethodTeamChangesSignBegin, true, params)
	testTeamRoleDecode(t, calls[1], sidecar.DaemonMethodTeamChangesSignFinish, true, finish)
	if params.Network != "the paired network" || params.ProposalId != "ab" || params.Digest != "what it says" ||
		len(params.Addresses) != 2 || params.Addresses[memberId] != "priya@team-test.example" || params.Addresses[goneId] != "" {
		t.Errorf("signed %+v", params)
	}
	if len(finish.Evidence) != 0 {
		t.Errorf("a key signed for an act that needs none: %x", finish.Evidence)
	}
}

// Each refusal of the core's, in place and in a daemon's words, is one that the page
// knows; one it doesn't know is a failure, never a change that was made.
func TestSidecarTeamRoleRefusals(t *testing.T) {
	core := &testTeamRoleCore{}
	source, _ := newTestTeamRoleSource(t, core)
	proposal := &sidecarTeamAccessProposal{id: "ab", change: SidecarTeamChangeRoles, digest: "cd", roles: []*sidecarTeamAccessRoleChange{{memberId: teamTestOtherMemberId}}}
	for _, each := range []struct {
		err  error
		want string
	}{
		{err: sidecar.ErrSidecarAddressDiffers, want: SidecarTeamErrorAddressUnconfirmed},
		{err: sidecar.ErrSidecarAddressUnsaid, want: SidecarTeamErrorAddressUnconfirmed},
		{err: sidecar.ErrSidecarRoleOwner, want: SidecarTeamErrorRole},
		{err: sidecar.ErrSidecarRightsOff, want: SidecarTeamErrorChanged},
		{err: sidecar.ErrSidecarRightsNotHeld, want: SidecarTeamErrorTooFewAdmins},
		{err: sidecar.ErrSidecarRightsNoDevice, want: SidecarTeamErrorNoDevice},
		{err: sidecar.ErrSidecarRoleLastOwner, want: SidecarTeamErrorLastOwner},
		{err: sidecar.ErrSidecarRoleStep, want: SidecarTeamErrorMemberFirst},
		{err: sidecar.ErrSidecarRoleNoDevice, want: SidecarTeamErrorNoDevice},
		{err: sidecar.ErrSidecarRoleSigners, want: SidecarTeamErrorTooFewAdmins},
		{err: sidecar.ErrSidecarRoleMember, want: SidecarTeamRoleNotAdmitted},
		{err: sidecar.ErrSidecarRoleSuperseded, want: SidecarTeamChangeSuperseded},
		{err: sidecar.ErrSidecarRoleThreshold, want: SidecarTeamChangeAllAdmins},
		{err: sidecar.ErrSidecarApprovalAuthority, want: SidecarTeamErrorRole},
		{err: sidecar.ErrSidecarApprovalChanged, want: SidecarTeamErrorChanged},
		{err: sidecar.ErrSidecarRoleSame, want: SidecarTeamErrorChanged},
		{err: sidecar.ErrInboxKeysLost, want: SidecarTeamErrorInboxKeys},
		{err: sidecar.ErrSidecarTeamProposalUnknown, want: SidecarTeamErrorChanged},
		{err: errors.New("closed"), want: SidecarTeamErrorFailed},
	} {
		for _, err := range []error{
			fmt.Errorf("sign: %w", each.err), &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: "team.roles.change.begin: " + each.err.Error()},
		} {
			core.err = err
			_, planErr := source.planRole(t.Context(), testTeamRoleAsked())
			_, changeErr := source.changeRole(t.Context(), testTeamRoleAsked(), "cd", false)
			_, signErr := source.signChange(t.Context(), proposal, map[string]string{})
			_, rightsPlanErr := source.planRights(t.Context(), testTeamRightsAsked(t))
			_, rightsErr := source.signRights(t.Context(), testTeamRightsAsked(t), "cd")
			for _, refused := range []error{planErr, changeErr, signErr, rightsPlanErr, rightsErr} {
				if refused == nil || sidecarTeamErrorOf(refused).code != each.want {
					t.Errorf("%v is %v, want %s", err, refused, each.want)
				}
			}
		}
	}

	// without an answer the signature may have been made, and a plan signs nothing
	for _, err := range []error{errSidecarRemoteOffline, errSidecarRemoteClosed, context.DeadlineExceeded} {
		core.err = fmt.Errorf("sign: %w", err)
		_, changeErr := source.changeRole(t.Context(), testTeamRoleAsked(), "cd", false)
		_, planErr := source.planRole(t.Context(), testTeamRoleAsked())
		if sidecarTeamErrorOf(changeErr).code != SidecarTeamErrorUnknown || planErr == nil || sidecarTeamErrorOf(planErr).code == SidecarTeamErrorUnknown {
			t.Errorf("%v: %v and %v", err, changeErr, planErr)
		}
	}
	// a daemon from before them
	core.err = &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	if _, err := source.planRole(t.Context(), testTeamRoleAsked()); sidecarTeamErrorOf(err).code != SidecarViewUpdateRequired {
		t.Errorf("an older daemon: %v", err)
	}
}

// A role that takes a paid seat while the Team has none free is refused as an invitation past the seats is, by the plan,
// the change and the signature on another admin's change alike, with the limit's own sentence: the refusal of the core on
// this device, api's and a daemon's read the same. The plan and the waiting change name it before anybody signs.
func TestSidecarTeamRoleNeedsAFreeSeat(t *testing.T) {
	refusal := &sidecar.QuotaRefusal{LimitKey: sidecar.QuotaLimitKeyTeamSeats, Limit: 3, Used: 3, Upgrade: true}
	core := &testTeamRoleCore{}
	source, _ := newTestTeamRoleSource(t, core)
	proposal := &sidecarTeamAccessProposal{id: "ab", change: SidecarTeamChangeRoles, digest: "cd", roles: []*sidecarTeamAccessRoleChange{{memberId: teamTestOtherMemberId}}}
	own := &sidecar.TeamSeatsError{Refusal: refusal}
	byApi := fmt.Errorf("%w: %w", sidecar.ErrSidecarActRefused, &sidecar.SidecarApiError{Status: http.StatusPaymentRequired, QuotaRefusal: refusal})
	for name, err := range map[string]error{
		"this device": own, "api": byApi,
		"a daemon": &sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: own.Error(), Reason: sidecar.QuotaLimitKeyTeamSeats, Limit: refusal.Limit},
	} {
		core.err = err
		_, planErr := source.planRole(t.Context(), testTeamRoleAsked())
		_, changeErr := source.changeRole(t.Context(), testTeamRoleAsked(), "cd", false)
		_, signErr := source.signChange(t.Context(), proposal, map[string]string{})
		for act, refused := range map[string]error{"the plan": planErr, "the change": changeErr, "the signature": signErr} {
			if refused == nil {
				t.Errorf("%s by %s went on", act, name)
			} else if refused := sidecarTeamErrorOf(refused); refused.code != SidecarTeamErrorUpgrade || refused.message != sidecar.LimitSentence(refusal) {
				t.Errorf("%s by %s: %+v", act, name, refused)
			}
		}
	}

	// a plan that says so, this device's own or a daemon's, is no question to confirm
	memberId, asked := teamTestSidecarId(t, teamTestOtherMemberId), testTeamRoleAsked()
	core.err, core.access = nil, &sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{{
		ProposalId: "ab", Change: sidecar.TeamAccessChangeRoles, Shown: true, Needed: 2, Counted: 1, MaySign: true, Digest: "cd",
		Roles: []*sidecar.TeamAccessRoleChange{{MemberId: memberId, Before: SidecarTeamRoleAuditor, After: SidecarTeamRoleAdmin}},
	}}}
	core.rolePlan = &sidecar.SidecarRolePlan{MemberId: memberId, Needed: 1, Digest: "cd",
		Roles: []*sidecar.TeamAccessRoleChange{{MemberId: memberId, Before: SidecarTeamRoleAuditor, After: asked.role}}}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{sidecarControlMethodTeamRolesPlan: core.rolePlan}}
	for _, remote := range []*sidecarTeamRemoteCore{nil, {remote: daemon}} {
		core.remote = remote
		core.rolePlan.Seats = sidecar.TeamSeatsAnswerOf(refusal)
		if plan, err := source.planRole(t.Context(), asked); plan != nil || err == nil || sidecarTeamErrorOf(err).code != SidecarTeamErrorUpgrade ||
			sidecarTeamErrorOf(err).message != sidecar.LimitSentence(refusal) {
			t.Errorf("over a daemon %t, the plan without a free seat: %+v, %v", remote != nil, plan, err)
		}
		core.rolePlan.Seats = nil
		if plan, err := source.planRole(t.Context(), asked); err != nil || plan.digest != "cd" {
			t.Errorf("over a daemon %t, the plan with one: %+v, %v", remote != nil, plan, err)
		}
	}
	core.remote = nil

	// the admin who is asked to sign another's change reads it there, and it waits for no signature of theirs
	for _, each := range []struct {
		seats  *sidecar.TeamSeatsAnswer
		reason string
		count  int64
	}{{seats: sidecar.TeamSeatsAnswerOf(refusal), reason: SidecarTeamErrorUpgrade}, {count: 1}} {
		core.access.Proposals[0].Seats = each.seats
		access, err := source.access(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if reason := access.proposals[0].notSignable(true); reason != each.reason {
			t.Errorf("the change that waits can't be signed for %q, want %q", reason, each.reason)
		}
		if count, err := source.waitingChanges(t.Context()); err != nil || count != each.count {
			t.Errorf("%d changes wait for the person, %v, want %d", count, err, each.count)
		}
	}

	// the refusal of any other act of a member device
	for _, err := range []error{own, byApi} {
		if answer := source.team.coreRefusal(err); answer.Code != sidecarTeamCodeUpgrade || answer.LimitKey != refusal.LimitKey || answer.Limit != refusal.Limit || answer.Message != sidecar.LimitSentence(refusal) {
			t.Errorf("%v: %+v", err, answer)
		}
	}
}

// A key that signs nothing leaves the change unsigned: the second call never goes out.
func TestSidecarTeamRoleNeedsThePersonsKey(t *testing.T) {
	refusing := newTestPresenceSigner(t)
	refusing.setMode(testPresenceRefuse)
	for name, signer := range map[string]SidecarPresenceSigner{"refused": refusing, "no key": nil} {
		daemon := &testAuthFeaturesDaemon{replies: map[string]any{
			sidecarControlMethodTeamRolesChangeBegin:  map[string]any{"act_id": sidecar.Id{9}, "countersigned": []byte("bytes")},
			sidecarControlMethodTeamRolesChangeFinish: &sidecar.DaemonTeamRoleReply{Position: 12},
		}}
		source, _ := newTestTeamRoleSource(t, &testTeamRoleCore{remote: &sidecarTeamRemoteCore{remote: daemon, presenceSigner: signer}})
		_, err := source.changeRole(t.Context(), testTeamRoleAsked(), "cd", false)
		if err == nil || sidecarTeamErrorOf(err).code != SidecarTeamErrorPresence {
			t.Errorf("%s: %v", name, err)
		}
		if calls := daemon.taken(); len(calls) != 1 {
			t.Errorf("%s: %d calls", name, len(calls))
		}
	}
	// the daemon's own refusals of the two calls
	for code, want := range map[string]string{SidecarCodeRevokeCancelled: SidecarTeamErrorPresence, SidecarCodeRevokeRefused: SidecarTeamErrorFailed} {
		daemon := &testAuthFeaturesDaemon{replies: map[string]any{
			sidecarControlMethodTeamRolesChangeBegin:  map[string]any{"act_id": sidecar.Id{9}},
			sidecarControlMethodTeamRolesChangeFinish: map[string]any{"refusal": map[string]any{"code": code}},
		}}
		source, _ := newTestTeamRoleSource(t, &testTeamRoleCore{remote: &sidecarTeamRemoteCore{remote: daemon}})
		if _, err := source.changeRole(t.Context(), testTeamRoleAsked(), "cd", false); err == nil || sidecarTeamErrorOf(err).code != want {
			t.Errorf("%s: %v, want %s", code, err, want)
		}
	}
	// a key that says why
	if err := sidecarTeamErrorOf(sidecarTeamRoleError(testTeamRoleKeyFailure{})); err.code != SidecarTeamErrorPresence || err.presenceId != SidecarPresenceKeyLost {
		t.Errorf("a lost key: %+v", err)
	}
}

type testTeamRoleKeyFailure struct{}

func (testTeamRoleKeyFailure) Error() string {
	return "the key is gone"
}

func (testTeamRoleKeyFailure) presenceId() string {
	return SidecarPresenceKeyLost
}

// The keys that the core finds lost are on the plan of a removal and of a change of a
// role, in one line each.
func TestSidecarTeamPlansNameTheKeysThatGo(t *testing.T) {
	memberId, repoId := teamTestSidecarId(t, teamTestOtherMemberId), sidecar.Id{4}
	inboxes := []*sidecarTeamRevokeInbox{nil, {RepoId: newId([16]byte(repoId)), Inbox: SidecarInboxKindAdmin, Keys: SidecarInboxKeysNobody, Notice: "Nobody\nelse reads it.", Holds: true}}
	want := sidecarInboxKeysLosses{{
		KindId: SidecarInboxKindAdmin, RepoId: connect.Id(repoId).String(), KeysId: SidecarInboxKeysNobody, Notice: "Nobody else reads it.", Holds: true,
	}}
	core := &testTeamRoleCore{}
	source, _ := newTestTeamRoleSource(t, core)
	core.roles[memberId] = SidecarTeamRoleAdmin
	core.testTeamCore.plan = &sidecarTeamRevokePlan{PlanId: "ab", Role: SidecarTeamRoleAdmin, Signatures: 1, Inboxes: inboxes}
	if removal, err := source.planRemoval(t.Context(), teamTestOtherMemberId); err != nil || removal.planId != "ab" || !slices.Equal(removal.losses, want) {
		t.Errorf("the removal: %+v, %v", removal, err)
	}

	core.access = &sidecar.TeamAccess{}
	core.rolePlan = &sidecar.SidecarRolePlan{MemberId: memberId, Needed: 1, Digest: "cd",
		Roles:   []*sidecar.TeamAccessRoleChange{{MemberId: memberId, Before: SidecarTeamRoleAdmin, After: SidecarTeamRoleMember}},
		Inboxes: []*sidecar.InboxKeysAnswer{nil, {RepoId: repoId, Inbox: SidecarInboxKindAdmin, Keys: SidecarInboxKeysNobody, Notice: "Nobody\nelse reads it.", Holds: true}}}
	asked := testTeamRoleAsked()
	asked.role = SidecarTeamRoleMember
	if change, err := source.planRole(t.Context(), asked); err != nil || !slices.Equal(change.losses, want) {
		t.Errorf("the role: %+v, %v", change, err)
	}
}

// A plan that does more than was asked, or something else, is not shown as what was
// asked, so nobody signs it.
func TestSidecarTeamRolePlanIsTheOneAsked(t *testing.T) {
	memberId, other := teamTestSidecarId(t, teamTestOtherMemberId), sidecar.Id{7}
	makes := func(memberId sidecar.Id, role string) *sidecar.TeamAccessRoleChange {
		return &sidecar.TeamAccessRoleChange{MemberId: memberId, Before: SidecarTeamRoleMember, After: role}
	}
	core := &testTeamRoleCore{}
	source, _ := newTestTeamRoleSource(t, core)
	core.access = &sidecar.TeamAccess{}
	for name, roles := range map[string][]*sidecar.TeamAccessRoleChange{
		"nothing": {}, "another person": {makes(other, SidecarTeamRoleAdmin)}, "another role": {makes(memberId, SidecarTeamRoleOwner)},
		"two people": {makes(memberId, SidecarTeamRoleAdmin), makes(other, SidecarTeamRoleAdmin)}, "none": {nil},
	} {
		core.rolePlan = &sidecar.SidecarRolePlan{MemberId: memberId, Needed: 1, Digest: "ab", Roles: roles}
		if plan, err := source.planRole(t.Context(), testTeamRoleAsked()); plan != nil || sidecarTeamErrorOf(err).code != SidecarTeamErrorFailed {
			t.Errorf("%s: %+v, %v", name, plan, err)
		}
	}
	core.rolePlan = &sidecar.SidecarRolePlan{MemberId: memberId, Needed: 1, Digest: "ab", Roles: []*sidecar.TeamAccessRoleChange{makes(memberId, SidecarTeamRoleAdmin)}}
	if plan, err := source.planRole(t.Context(), testTeamRoleAsked()); err != nil || plan.digest != "ab" {
		t.Errorf("%+v, %v", plan, err)
	}
}

// How a signature ended, by what the core answered it.
func TestSidecarTeamRoleSignatures(t *testing.T) {
	core := &testTeamRoleCore{}
	source, _ := newTestTeamRoleSource(t, core)
	last := &sidecarTeamAccessProposal{id: "ab", change: SidecarTeamChangeMemberRemove, memberId: teamTestOtherMemberId, completes: true, digest: "cd", notAfterMillis: 70}
	first := *last
	first.completes = false
	for _, each := range []struct {
		reply  *sidecarControlTeamRoleReply
		change string
		// of a change that this signature completes, and of one that waits on
		completed string
		waiting   string
	}{
		{reply: &sidecarControlTeamRoleReply{Position: 4}, change: SidecarTeamSignatureDone, completed: SidecarTeamSignatureDone, waiting: SidecarTeamSignatureProposed},
		{reply: &sidecarControlTeamRoleReply{Position: 4, ProposalId: "ef"}, change: SidecarTeamSignatureProposed, completed: SidecarTeamSignatureDone, waiting: SidecarTeamSignatureProposed},
		{reply: &sidecarControlTeamRoleReply{Pending: true}, change: SidecarTeamSignaturePending, completed: SidecarTeamSignaturePending, waiting: SidecarTeamSignaturePending},
	} {
		core.reply = each.reply
		changed, err := source.changeRole(t.Context(), testTeamRoleAsked(), "cd", false)
		if err != nil || changed.signature != each.change || (changed.endsMillis != 0) != (each.change == SidecarTeamSignatureProposed) {
			t.Errorf("%+v: %+v, %v", each.reply, changed, err)
		}
		for proposal, want := range map[*sidecarTeamAccessProposal]string{last: each.completed, &first: each.waiting} {
			signed, err := source.signChange(t.Context(), proposal, map[string]string{})
			if err != nil || signed.signature != want || signed.endsMillis != 0 && signed.endsMillis != 70 {
				t.Errorf("%+v on %+v: %+v, %v", each.reply, proposal, signed, err)
			}
		}
	}
	// the page says when a change ends by itself before the core is read again
	if lifetime := sidecar.DefaultSidecarSettings().RoleChangeTimeout; lifetime.Milliseconds() != sidecarTeamRoleChangeLifetimeMillis {
		t.Errorf("a change waits %s in the core", lifetime)
	}
}

// The daemon's names for the calls are the ones the core serves.
func TestSidecarTeamRemoteRoleMethodsMatchUr(t *testing.T) {
	root := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "daemon_team_roles.go"))
	for own, name := range map[string]string{
		sidecarControlMethodTeamRolesPlan:         "DaemonMethodTeamRolesPlan",
		sidecarControlMethodTeamRolesChangeBegin:  "DaemonMethodTeamRolesChangeBegin",
		sidecarControlMethodTeamRolesChangeFinish: "DaemonMethodTeamRolesChangeFinish",
		sidecarControlMethodTeamChangesSignBegin:  "DaemonMethodTeamChangesSignBegin",
		sidecarControlMethodTeamChangesSignFinish: "DaemonMethodTeamChangesSignFinish",
	} {
		if !strings.Contains(root[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, root[name])
		}
	}
	for own, name := range map[string]string{
		sidecarControlMethodTeamRightsPlan:         sidecar.DaemonMethodTeamRightsPlan,
		sidecarControlMethodTeamRightsChangeBegin:  sidecar.DaemonMethodTeamRightsChangeBegin,
		sidecarControlMethodTeamRightsChangeFinish: sidecar.DaemonMethodTeamRightsChangeFinish,
		sidecarControlMethodTeamRulesPlan:          sidecar.DaemonMethodTeamRulesPlan,
		sidecarControlMethodTeamRulesSave:          sidecar.DaemonMethodTeamRulesSave,
		sidecarControlMethodTeamRolesOnPlan:        sidecar.DaemonMethodTeamRolesOnPlan,
		sidecarControlMethodTeamRolesOn:            sidecar.DaemonMethodTeamRolesOn,
	} {
		if own != name {
			t.Errorf("the daemon has %q for %q", name, own)
		}
	}
}

func testTeamRightsAsked(t *testing.T) *sidecarTeamRightsAsked {
	t.Helper()
	return &sidecarTeamRightsAsked{
		roleId: testTeamOwnRoleId, rights: []string{SidecarTeamRightRead, SidecarTeamRightDevices}, memberIds: []string{teamTestOtherMemberId},
		addresses: map[string]string{teamTestOtherMemberId: "priya@team-test.example"},
	}
}

// The rights of an own role from the plan to the signature over a daemon, whose params
// are the daemon's own. A plan about anything but what was asked is no plan, and a person
// whose address the server doesn't have is said to have none.
func TestSidecarTeamRemoteRoleRights(t *testing.T) {
	signer := newTestPresenceSigner(t)
	memberId, roleId, actId := teamTestSidecarId(t, teamTestOtherMemberId), teamTestSidecarId(t, testTeamOwnRoleId), sidecar.Id{9}
	countersigned := []byte("the act's countersigned bytes, as the daemon built them")
	read := &sidecar.SidecarRightsPlan{
		RoleId: roleId, Before: []string{}, After: []string{"read", "devices"}, Needed: 2, NeedsOwner: true, Waiting: []string{"ab"}, Digest: "the plan",
		People: []*sidecar.TeamAccessRightsChange{{MemberId: memberId, Gains: []string{"read", "devices"}}},
	}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodTeamRightsPlan:         read,
		sidecarControlMethodTeamRightsChangeBegin:  map[string]any{"act_id": actId, "countersigned": countersigned},
		sidecarControlMethodTeamRightsChangeFinish: &sidecar.DaemonTeamRoleReply{ProposalId: "cd", Position: 12},
	}}
	core := &testTeamRoleCore{remote: &sidecarTeamRemoteCore{remote: daemon, presenceSigner: signer}}
	source, _ := newTestTeamRoleSource(t, core)
	asked := testTeamRightsAsked(t)
	plan, err := source.planRights(t.Context(), asked)
	if err != nil {
		t.Fatal(err)
	}
	if plan.digest != "the plan" || plan.signaturesNeeded != 2 || !plan.needsOwner || !plan.replaces || !slices.Equal(plan.after, asked.rights) ||
		len(plan.people) != 1 || plan.people[0].memberId != teamTestOtherMemberId || !slices.Equal(plan.people[0].gains, asked.rights) {
		t.Errorf("the plan is %+v", plan)
	}
	signed, err := source.signRights(t.Context(), asked, plan.digest)
	if err != nil || signed.signature != SidecarTeamSignatureProposed || signed.endsMillis == 0 {
		t.Fatalf("signed %+v, %v", signed, err)
	}
	calls := daemon.taken()
	if len(calls) != 3 {
		t.Fatalf("%d calls", len(calls))
	}
	planParams, beginParams, finishParams := &sidecar.DaemonTeamRightsParams{}, &sidecar.DaemonTeamRightsParams{}, &sidecar.DaemonPresenceFinishParams{}
	testTeamRoleDecode(t, calls[0], sidecar.DaemonMethodTeamRightsPlan, false, planParams)
	testTeamRoleDecode(t, calls[1], sidecar.DaemonMethodTeamRightsChangeBegin, true, beginParams)
	testTeamRoleDecode(t, calls[2], sidecar.DaemonMethodTeamRightsChangeFinish, true, finishParams)
	for _, params := range []*sidecar.DaemonTeamRightsParams{planParams, beginParams} {
		if params.Network != "the paired network" || params.RoleId != roleId || !slices.Equal(params.Rights, asked.rights) || !slices.Equal(params.MemberIds, []sidecar.Id{memberId}) ||
			params.Addresses[memberId] != "priya@team-test.example" {
			t.Errorf("asked %+v", params)
		}
	}
	if planParams.Digest != "" || beginParams.Digest != "the plan" || finishParams.ActId != actId || !signer.verifies(finishParams.Evidence, countersigned) {
		t.Errorf("the plan %+v, the first call %+v, the second %+v", planParams, beginParams, finishParams)
	}

	for name, change := range map[string]func(){
		"another role":     func() { read.RoleId = sidecar.Id{7} },
		"another right":    func() { read.After = []string{"read"} },
		"nobody it is for": func() { read.People = nil },
		"no digest":        func() { read.Digest = "" },
	} {
		held := *read
		change()
		if plan, err := source.planRights(t.Context(), asked); plan != nil || sidecarTeamErrorOf(err).code != SidecarTeamErrorFailed {
			t.Errorf("a plan of %s is %+v, %v", name, plan, err)
		}
		*read = held
	}
}

// A person whom the server has no address for is still said to be shown, or the daemon
// would refuse every change of their role.
func TestSidecarTeamRoleSaysThatThereIsNoAddress(t *testing.T) {
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{sidecarControlMethodTeamRolesPlan: &sidecar.SidecarRolePlan{}}}
	core := &testTeamRoleCore{remote: &sidecarTeamRemoteCore{remote: daemon}}
	source, _ := newTestTeamRoleSource(t, core)
	asked := testTeamRoleAsked()
	asked.address = ""
	_, _ = source.planRole(t.Context(), asked)
	calls := daemon.taken()
	if len(calls) != 1 {
		t.Fatalf("%d calls", len(calls))
	}
	params := &sidecar.DaemonTeamRoleParams{}
	testTeamRoleDecode(t, calls[0], sidecar.DaemonMethodTeamRolesPlan, false, params)
	if params.Address == nil || *params.Address != "" {
		t.Errorf("asked %+v", params)
	}
}
