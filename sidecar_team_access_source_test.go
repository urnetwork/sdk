//go:build !ios_extension && !sidecar_http && !js && !ios && !android

package sdk

// The access pages' reads of a member device (sidecar_team_access_source.go): the
// core's values as the pages have them, over a daemon as in place, and its words.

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

// The core's read and check by the daemon's methods, unconfirmed since they change nothing.
func TestSidecarTeamRemoteAccessMethods(t *testing.T) {
	memberId, deviceId, ruleId := sidecar.Id{1}, sidecar.Id{2}, sidecar.Id{3}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodTeamAccess: &sidecar.TeamAccess{
			N: 41, TimeMs: 1_700_000_000_000, HasDocument: true, SignaturesNeeded: 2, Admins: 3,
			Roles: []*sidecar.TeamAccessRole{{Key: "group:design", Kind: sidecar.TeamAccessRoleGroup, Name: "design",
				People: []*sidecar.TeamAccessPerson{{MemberId: &memberId, Member: true, InForce: true}}, DeviceIds: []sidecar.Id{}, Reach: []int{1, 7}}},
			Rules: []*sidecar.TeamAccessRule{
				{RuleId: ruleId, Kind: sidecar.TeamAccessRuleGrant, Src: []string{"group:design"}, Dst: []string{"*"}, Allow: []string{"dial"}},
				{RuleId: ruleId, Kind: sidecar.TeamAccessRuleGrant, Index: 1, Src: []string{"group:design"}, Dst: []string{"*"}, Allow: []string{"dial"}},
			},
			Devices:   []*sidecar.TeamAccessDevice{{SidecarId: deviceId, MemberId: &memberId, Name: "a laptop"}},
			Addresses: &sidecar.TeamAccessAddresses{Block: "100.80.0.0/16", Services: "100.80.0.0/24", HostCount: 9, Taken: 1},
			Proposals: []*sidecar.TeamAccessProposal{{ProposalId: "ab", Change: sidecar.TeamAccessChangeRoles, Shown: true, Needed: 2,
				Signers: []*sidecar.TeamAccessSigner{{MemberId: &memberId, SidecarId: &deviceId}},
				Roles:   []*sidecar.TeamAccessRoleChange{{MemberId: memberId, Before: "member", After: "admin"}}}},
		},
		sidecarControlMethodTeamAccessCheck: &sidecar.TeamAccessAnswer{Answer: "perhaps", Reason: "of a newer daemon", Rule: &sidecar.TeamAccessRule{RuleId: ruleId}},
	}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	read, err := core.teamAccess(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	access := sidecarTeamAccessOf(read)
	member, device, rule := connect.Id(memberId).String(), connect.Id(deviceId).String(), connect.Id(ruleId).String()
	if access.stateNumber != 41 || !access.hasDocument || access.signaturesNeeded != 2 || access.adminCount != 3 || access.addresses.DeviceLimit != 9 {
		t.Errorf("read %+v", access)
	}
	// one rule written twice is two rows, and a role names the ones it has
	if len(access.rules) != 2 || access.rules[0].id != rule || access.rules[1].id == rule || access.rules[1].number != 2 || !slices.Equal(access.roles[0].reach, []int{1}) {
		t.Errorf("rules %+v, reach %v", access.rules, access.roles[0].reach)
	}
	if person := access.roles[0].people[0]; person.memberId != member || !person.inTeam || access.devices[0].id != device || access.devices[0].memberId != member {
		t.Errorf("person %+v, device %+v", person, access.devices[0])
	}
	if proposal := access.proposals[0]; proposal.memberId != "" || proposal.signers[0].deviceId != device || proposal.roles[0].memberId != member || proposal.roles[0].after != SidecarTeamRoleAdmin {
		t.Errorf("proposal %+v", proposal)
	}

	question := &sidecar.TeamAccessQuestion{SidecarId: &deviceId, Host: sidecar.Id{9}, Protocol: SidecarTeamAccessUdp, Port: 53}
	if _, err := core.checkTeamAccess(context.Background(), question); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 2)
	params := &sidecar.DaemonTeamAccessCheckParams{}
	for i, each := range []struct {
		method string
		params any
	}{
		{method: sidecar.DaemonMethodTeamAccess, params: &sidecar.DaemonTeamAccessParams{}},
		{method: sidecar.DaemonMethodTeamAccessCheck, params: params},
	} {
		decoder := json.NewDecoder(bytes.NewReader(calls[i].params))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(each.params); err != nil || calls[i].method != each.method || calls[i].confirmed {
			t.Errorf("call %d is %s, confirmed %t: %v", i, calls[i].method, calls[i].confirmed, err)
		}
	}
	if params.Network != "the paired network" || params.Question.Host != question.Host || *params.Question.SidecarId != deviceId || params.Question.Port != 53 {
		t.Errorf("asked %+v on %q", params.Question, params.Network)
	}

	// a daemon from before them has no page to show
	daemon.replies = map[string]any{}
	_, err = core.teamAccess(context.Background())
	if refusal := sidecarTeamErrorOf(sidecarTeamAccessError(err)); refusal.code != SidecarViewUpdateRequired {
		t.Errorf("an older daemon: %v is %q", err, refusal.code)
	}
}

// A word the core never says is no answer: unknown, and never allowed.
func TestSidecarTeamAccessTakesNoUnknownAnswer(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamAccessCore{testTeamCore: &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "owner"}}}
	team, api, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	source := &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}
	question := &sidecarTeamAccessQuestion{role: "group:design", hostId: connect.Id{2}.String(), protocol: SidecarTeamAccessTcp, port: 22}
	for word, want := range map[string]string{
		sidecar.TeamAccessAllowed: SidecarTeamAccessAllowed, sidecar.TeamAccessDenied: SidecarTeamAccessDenied,
		sidecar.TeamAccessUnknown: SidecarTeamAccessUnknown, "perhaps": SidecarTeamAccessUnknown, "": SidecarTeamAccessUnknown,
	} {
		core.answer = &sidecar.TeamAccessAnswer{Answer: word}
		answer, err := source.check(context.Background(), question)
		if err != nil || answer.answer != want {
			t.Errorf("%q is %+v, %v", word, answer, err)
		}
	}
	for err, want := range map[error]string{
		sidecar.ErrTeamAccessNotHeld: SidecarTeamAccessNotHeld, sidecar.ErrTeamAccessUpgrade: SidecarTeamAccessUpgrade,
		sidecar.ErrTeamAccessForked: SidecarTeamAccessForked, errors.New("closed"): SidecarTeamErrorFailed,
	} {
		core.err = err
		_, refused := source.access(context.Background())
		remote := sidecarTeamAccessError(&sidecarControlError{Message: "team.access: " + err.Error()})
		if code := sidecarTeamErrorOf(refused).code; code != want || want != SidecarTeamErrorFailed && sidecarTeamErrorOf(remote).code != want {
			t.Errorf("%v is %q here and %q from a daemon, want %q", err, code, sidecarTeamErrorOf(remote).code, want)
		}
	}
}

// A save of the rules that nobody answered may have been made. One that was refused, or that no daemon was there to take,
// was not, and a plan saves nothing.
func TestSidecarTeamRulesSaveWithoutAnAnswerIsUnknown(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamAccessCore{testTeamCore: &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "owner"}}}
	team, api, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	source := &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}
	for _, each := range []struct {
		err  error
		want string
	}{
		{err: context.DeadlineExceeded, want: SidecarTeamErrorUnknown},
		{err: errSidecarRemoteOffline, want: SidecarTeamErrorUnknown},
		{err: errSidecarRemoteClosed, want: SidecarTeamErrorUnknown},
		{err: &sidecarControlError{Message: "team.rules.save: " + context.DeadlineExceeded.Error()}, want: SidecarTeamErrorUnknown},
		{err: errSidecarRemoteNotSent, want: SidecarTeamErrorFailed},
		{err: sidecar.ErrAclSaveStale, want: SidecarTeamErrorChanged},
	} {
		core.err = fmt.Errorf("save: %w", each.err)
		for name, err := range map[string]error{
			"the rules": source.saveRules(t.Context(), nil, nil, "ab"), "the switch": source.saveOwnSessions(t.Context(), true, "ab"), "the unlock": source.saveComputerUnlock(t.Context(), true, "ab"),
		} {
			if code := sidecarTeamErrorOf(err).code; err == nil || code != each.want {
				t.Errorf("%s: %v is %q, want %q", name, each.err, code, each.want)
			}
		}
		if _, err := source.planRules(t.Context(), nil, nil); err == nil || sidecarTeamErrorOf(err).code == SidecarTeamErrorUnknown {
			t.Errorf("a plan: %v is %v", each.err, err)
		}
	}
}

// A key's tag is the one that was shown: another behind the same name makes no key,
// and nothing goes out.
func TestSidecarTeamKeyTagIsTheOneShown(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamAccessCore{testTeamCore: &testTeamCore{signedKnown: true, roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "owner"}}}
	team, api, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	source := &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}
	tag := func(tagId string) *sidecar.TeamAccess {
		return &sidecar.TeamAccess{Roles: []*sidecar.TeamAccessRole{
			{Key: "group:db", Kind: sidecar.TeamAccessRoleGroup, Name: "db"},
			{Key: "tag:db", Kind: sidecar.TeamAccessRoleTag, Name: "db", TagId: tagId},
			{Key: "tag:old", Kind: sidecar.TeamAccessRoleTag, Name: "old", TagId: "not an id"},
		}}
	}
	core.access = tag(teamTestTagId)
	roles, err := source.keyRoles(context.Background())
	if err != nil || len(roles) != 1 || roles[0].tagId != teamTestTagId {
		t.Fatalf("the roles are %+v, %v", roles, err)
	}
	if tagIds, err := source.keyTagIds(context.Background(), roles[0]); err != nil || !slices.Equal(tagIds, []string{teamTestTagId}) {
		t.Errorf("the key's tags are %q, %v", tagIds, err)
	}
	if tagIds, err := source.keyTagIds(context.Background(), nil); err != nil || tagIds != nil {
		t.Errorf("a key of the person's own has %q, %v", tagIds, err)
	}
	server.take()
	core.access = tag("ffeeddccbbaa99887766554433221100")
	made, err := source.add(context.Background(), &sidecarTeamAsked{way: SidecarTeamWayAuthKey, uses: 1, expireSeconds: 3600, keyRole: roles[0]})
	if made != nil || sidecarTeamErrorOf(err).code != SidecarTeamErrorChanged {
		t.Errorf("made %+v, %v", made, err)
	}
	for _, request := range server.take() {
		if request.method == http.MethodPost {
			t.Errorf("sent %s", request.path)
		}
	}
}

type testTeamAccessCore struct {
	*testTeamCore
	access *sidecar.TeamAccess
	answer *sidecar.TeamAccessAnswer
	plan   *sidecarControlTeamSessionsPlanReply
	// what a plan of edits answers
	rulesPlan *sidecar.AclPolicyEditPlan
	// what a plan of turning own roles on answers
	rolesOnPlan *sidecar.SidecarRolesOnPlan
	err         error
}

func (self *testTeamAccessCore) planRolesOn(ctx context.Context) (*sidecar.SidecarRolesOnPlan, error) {
	return self.rolesOnPlan, self.err
}

func (self *testTeamAccessCore) turnRolesOn(ctx context.Context, digest string) error {
	return self.err
}

func (self *testTeamAccessCore) planOwnSessions(ctx context.Context, on bool) (*sidecarControlTeamSessionsPlanReply, error) {
	return self.plan, self.err
}

func (self *testTeamAccessCore) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	return self.err
}

func (self *testTeamAccessCore) planComputerUnlock(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	return &sidecarTeamRulesPlan{digest: "ab"}, self.err
}

func (self *testTeamAccessCore) saveComputerUnlock(ctx context.Context, on bool, digest string) error {
	return self.err
}

func (self *testTeamAccessCore) seeRulesTaken(ctx context.Context, version uint64) error {
	return self.err
}

func (self *testTeamAccessCore) planRules(ctx context.Context, editing *sidecar.AclPolicyEditing) (*sidecar.AclPolicyEditPlan, error) {
	return self.rulesPlan, self.err
}

func (self *testTeamAccessCore) saveRules(ctx context.Context, editing *sidecar.AclPolicyEditing, digest string) error {
	return self.err
}

func (self *testTeamAccessCore) teamAccess(ctx context.Context) (*sidecar.TeamAccess, error) {
	return self.access, self.err
}

func (self *testTeamAccessCore) checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error) {
	return self.answer, self.err
}

// The daemon's methods and the core's words are the ones the pages know.
func TestSidecarTeamAccessWordsMatchTheCore(t *testing.T) {
	root := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "daemon_team_access.go"))
	for own, name := range map[string]string{
		sidecarControlMethodTeamAccess:       "DaemonMethodTeamAccess",
		sidecarControlMethodTeamAccessCheck:  "DaemonMethodTeamAccessCheck",
		sidecarControlMethodTeamSessionsPlan: "DaemonMethodTeamSessionsPlan",
		sidecarControlMethodTeamSessionsSave: "DaemonMethodTeamSessionsSave",
	} {
		if !strings.Contains(root[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, root[name])
		}
	}
	connect.AssertEqual(t,
		[]string{
			SidecarTeamAccessBuiltIn, SidecarTeamAccessGroup, SidecarTeamAccessTag, SidecarTeamAccessDeviceSuspended, SidecarTeamAccessDeviceParked,
			SidecarTeamAccessDeviceExpired, SidecarTeamAccessRuleGrant, SidecarTeamAccessRuleRequest,
			SidecarTeamAccessNotHeld, SidecarTeamAccessUpgrade, SidecarTeamAccessForked,
			SidecarTeamAccessReasonRule, SidecarTeamAccessReasonNoRule, SidecarTeamAccessReasonOwnDevices, SidecarTeamAccessReasonShared, SidecarTeamAccessReasonSealed,
			SidecarTeamAccessReasonUnadmitted, SidecarTeamAccessReasonRevoked, SidecarTeamAccessReasonExpired, SidecarTeamAccessReasonParked, SidecarTeamAccessReasonSuspended,
			SidecarTeamChangeRoles, SidecarTeamChangeMemberAdmit, SidecarTeamChangeMemberRemove, SidecarTeamChangeDeviceAdmit, SidecarTeamChangeEnclaveAdmit, SidecarTeamChangeDeviceRevoke,
			SidecarTeamChangeSuspend, SidecarTeamChangeUnsuspend, SidecarTeamChangeOther,
		},
		[]string{
			sidecar.TeamAccessRoleBuiltIn, sidecar.TeamAccessRoleGroup, sidecar.TeamAccessRoleTag, sidecar.TeamAccessDeviceSuspended, sidecar.TeamAccessDeviceParked,
			sidecar.TeamAccessDeviceExpired, sidecar.TeamAccessRuleGrant, sidecar.TeamAccessRuleRequest,
			sidecar.TeamAccessReasonNotHeld, sidecar.TeamAccessReasonUpgrade, sidecar.TeamAccessReasonForked,
			sidecar.TeamAccessReasonRule, sidecar.TeamAccessReasonNoRule, sidecar.TeamAccessReasonOwnDevices, sidecar.TeamAccessReasonShared, sidecar.TeamAccessReasonSealed,
			sidecar.AclReasonUnadmitted.String(), sidecar.AclReasonRevoked.String(), sidecar.AclReasonExpired.String(), sidecar.AclReasonParked.String(), sidecar.AclReasonSuspended.String(),
			sidecar.TeamAccessChangeRoles, sidecar.TeamAccessChangeMemberAdmit, sidecar.TeamAccessChangeMemberRemove, sidecar.TeamAccessChangeDeviceAdmit, sidecar.TeamAccessChangeEnclaveAdmit, sidecar.TeamAccessChangeDeviceRevoke,
			sidecar.TeamAccessChangeSuspend, sidecar.TeamAccessChangeUnsuspend, sidecar.TeamAccessChangeOther,
		})
}

// The admission of somebody who is a member already is a change of their role on the page, from the one to the other, and
// never that a person is let in; that of anybody else stays what it is.
func TestSidecarTeamAccessAnswersAMembersOtherRole(t *testing.T) {
	memberId := sidecar.Id{5}
	member := sidecarTeamAccessIdOf(&memberId)
	for _, c := range []struct {
		before string
		want   *sidecarTeamAccessProposal
	}{
		{before: "admin", want: &sidecarTeamAccessProposal{change: SidecarTeamChangeRoles, roles: []*sidecarTeamAccessRoleChange{{memberId: member, before: "admin", after: "member"}}}},
		{want: &sidecarTeamAccessProposal{change: SidecarTeamChangeMemberAdmit, memberId: member, role: "member"}},
	} {
		access := sidecarTeamAccessOf(&sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{{
			ProposalId: "ab", Change: sidecar.TeamAccessChangeMemberAdmit, Shown: true, MemberId: &memberId, RoleBefore: c.before, Role: "member", Digest: "cd",
		}}})
		connect.AssertEqual(t, 1, len(access.proposals))
		made := access.proposals[0]
		connect.AssertEqual(t, true, made.shown)
		connect.AssertEqual(t, c.want, &sidecarTeamAccessProposal{change: made.change, memberId: made.memberId, role: made.role, roles: made.roles})
	}
}

// The switch for people's own Bot sessions by the daemon's methods: its plan is a
// read, its save the person's confirmed act that names the plan, and each refusal of
// the core's is one the page has words for.
func TestSidecarTeamRemoteOwnSessionsMethods(t *testing.T) {
	signerId, memberId := sidecar.Id{4}, sidecar.Id{5}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodTeamSessionsPlan: &sidecar.DaemonTeamSessionsPlanReply{From: SidecarTeamOwnSessionsOff, To: SidecarTeamOwnSessionsOn,
			Added: []string{"a rule"}, Digest: "ab", LeftOut: []*sidecar.ConfigLeftOutRecord{{Record: SidecarTeamRecordServices, SignerId: signerId, MemberId: &memberId}},
			Pending: []*sidecar.ConfigLeftOutRecord{{Record: SidecarTeamRecordPolicy, SignerId: signerId, MemberId: &memberId}}},
		sidecarControlMethodTeamSessionsSave: &sidecar.DaemonTeamSessionsSaveReply{N: 7},
	}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	plan, err := core.planOwnSessions(context.Background(), true)
	if err != nil || plan.Digest != "ab" || len(plan.Added) != 1 || plan.LeftOut[0].SignerId != signerId ||
		len(plan.Pending) != 1 || plan.Pending[0].Record != SidecarTeamRecordPolicy {
		t.Fatalf("the plan is %+v, %v", plan, err)
	}
	if err := core.saveOwnSessions(context.Background(), true, "ab"); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 2)
	planParams, saveParams := &sidecar.DaemonTeamSessionsPlanParams{}, &sidecar.DaemonTeamSessionsSaveParams{}
	for i, params := range []any{planParams, saveParams} {
		decoder := json.NewDecoder(bytes.NewReader(calls[i].params))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(params); err != nil || calls[i].confirmed != (i == 1) {
			t.Errorf("call %d, confirmed %t: %v", i, calls[i].confirmed, err)
		}
	}
	if !planParams.On || !saveParams.On || saveParams.Digest != "ab" || saveParams.Network != "the paired network" {
		t.Errorf("asked %+v and %+v", planParams, saveParams)
	}

	for err, want := range map[error]string{
		sidecar.ErrAclPolicyRole: SidecarTeamErrorRole, sidecar.ErrConfigWriterNotWriter: SidecarTeamRulesErrorDevice,
		sidecar.ErrAclSaveUnconfirmed: SidecarTeamErrorChanged, sidecar.ErrAclSaveStale: SidecarTeamErrorChanged,
		sidecar.ErrAclAttachEnclavesOff: SidecarTeamOwnSessionsEnclavesOff, sidecar.ErrAclAttachNoDocument: SidecarTeamRulesNoPolicy,
		sidecar.ErrAclUnlockNoPolicy: SidecarTeamRulesNoPolicy,
	} {
		for where, refused := range map[string]error{"here": err, "by a daemon": &sidecarControlError{Message: err.Error()}} {
			if code := sidecarTeamErrorOf(sidecarTeamRulesError(refused)).code; code != want {
				t.Errorf("%v %s is %q, want %q", err, where, code, want)
			}
		}
	}
	connect.AssertEqual(t,
		[]string{SidecarTeamOwnSessionsOn, SidecarTeamOwnSessionsSome, SidecarTeamOwnSessionsOff, SidecarTeamOwnSessionsEnclavesOff},
		[]string{sidecar.AclAttachOn, sidecar.AclAttachSome, sidecar.AclAttachOff, sidecar.AclAttachEnclavesOff})
	connect.AssertEqual(t,
		[]string{SidecarTeamRecordServices, SidecarTeamRecordVersions, SidecarTeamRecordPolicy, SidecarTeamRecordBridge},
		[]string{sidecar.ConfigHeadServiceSettingsPath, sidecar.ConfigHeadVersioningRulesPath, sidecar.ConfigHeadPolicyPath, sidecar.ConfigHeadBridgeBlockPath})
}

// The switch for a computer's own unlock by the daemon's methods: its plan is a read, its save the person's confirmed act
// that names the plan, and an answer about another change than the one asked for is none.
func TestSidecarTeamRemoteComputerUnlockMethods(t *testing.T) {
	signerId, memberId := sidecar.Id{4}, sidecar.Id{5}
	daemon := &testAuthFeaturesDaemon{replies: map[string]any{
		sidecar.DaemonMethodApprovalsUnlockPolicy: &sidecar.DaemonApprovalsUnlockPolicyReply{State: sidecar.AclUnlockOn, Change: &sidecar.DaemonApprovalsUnlockPolicyChange{
			Digest: "ab", FailedTests: 1, LeftOut: []*sidecar.ConfigLeftOutRecord{{Record: SidecarTeamRecordServices, SignerId: signerId, MemberId: &memberId}},
			Pending: []*sidecar.ConfigLeftOutRecord{{Record: SidecarTeamRecordPolicy, SignerId: signerId, MemberId: &memberId}}}},
		sidecar.DaemonMethodApprovalsUnlockSet: &sidecar.DaemonApprovalsUnlockPolicyReply{State: sidecar.AclUnlockOff},
	}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	plan, err := core.planComputerUnlock(context.Background(), false)
	if err != nil || plan.digest != "ab" || plan.failedTests != 1 || plan.unchanged || plan.previewOnly || len(plan.leftOut) != 1 || plan.leftOut[0].record != SidecarTeamRecordServices ||
		len(plan.pending) != 1 || plan.pending[0].record != SidecarTeamRecordPolicy {
		t.Fatalf("the plan is %+v, %v", plan, err)
	}
	if err := core.saveComputerUnlock(context.Background(), false, "ab"); err != nil {
		t.Fatal(err)
	}
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 2)
	for i, digest := range []string{"", "ab"} {
		params := &sidecar.DaemonApprovalsUnlockPolicyParams{}
		decoder := json.NewDecoder(bytes.NewReader(calls[i].params))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(params); err != nil || calls[i].confirmed != (i == 1) || params.On == nil || *params.On || params.Digest != digest || params.Network != "the paired network" {
			t.Errorf("call %d, confirmed %t: %+v, %v", i, calls[i].confirmed, params, err)
		}
	}
	if plan, err = core.planComputerUnlock(context.Background(), true); err != nil || plan.digest != "" {
		t.Errorf("an answer about another change: %+v, %v", plan, err)
	}
	connect.AssertEqual(t,
		[]string{SidecarTeamUnlockOn, SidecarTeamUnlockSome, SidecarTeamUnlockOff},
		[]string{string(sidecar.AclUnlockOn), string(sidecar.AclUnlockSome), string(sidecar.AclUnlockOff)})
}

// A plan says what the policy has afterwards of each rule that the edits write, without the comments that the core shows
// around it.
func TestSidecarTeamRulesPlanHasTheWrittenTexts(t *testing.T) {
	edits := []*sidecarTeamRulesEdit{
		{serial: 7, act: sidecarTeamRulesEditSet, kind: SidecarTeamAccessRuleGrant, at: sidecarTeamRuleAt{text: "{ old }"}},
		{serial: 8, act: sidecarTeamRulesEditAdd, kind: SidecarTeamAccessRuleGrant},
		{serial: 9, act: sidecarTeamRulesEditRemove, kind: SidecarTeamAccessRuleGrant, at: sidecarTeamRuleAt{text: "{ gone }"}},
	}
	plan := sidecarTeamRulesPlanOf(&sidecar.AclPolicyEditPlan{Changes: []*sidecar.AclPolicyEditChange{
		{Act: sidecar.AclPolicyEditRuleSet, Edit: 0, Before: "// above\n{ old } // beside", After: "// above\n{ set } // beside"},
		{Act: sidecar.AclPolicyEditRuleAdd, Edit: 1, After: "{ added }"},
		{Act: sidecar.AclPolicyEditRuleRemove, Edit: 2, Before: "{ gone }"},
		// what a person who left was taken out of
		{Act: sidecar.AclPolicyEditRuleSet, Edit: 3, Before: "{ theirs }", After: "{ }"},
	}, Pending: []*sidecar.ConfigLeftOutRecord{{Record: SidecarTeamRecordBridge, SignerId: sidecar.Id{4}}}}, edits)
	connect.AssertEqual(t, plan.texts, map[int64]string{7: "{ set }", 8: "{ added }"})
	// a role's row names the provider's group that it follows, and a rule's none
	followed := sidecarTeamRulesPlanOf(&sidecar.AclPolicyEditPlan{Changes: []*sidecar.AclPolicyEditChange{
		{Act: sidecar.AclPolicyEditRoleDirectory, Role: "Night shift", Before: "{ role }", After: "{ follows }", FollowsGroup: "night-crew"},
	}}, nil)
	connect.AssertEqual(t, len(followed.items), 1)
	connect.AssertEqual(t, *followed.items[0], SidecarTeamRulesChangeItem{MarkId: SidecarTeamRulesMarkChanged, KindId: SidecarTeamAccessOwn,
		Before: "{ role }", After: "{ follows }", Group: "Night shift", FollowsGroup: "night-crew"})
	connect.AssertEqual(t, plan.items[0].FollowsGroup, "")
	// what others changed and the save puts in force too
	connect.AssertEqual(t, plan.pending, []sidecarTeamLeftOut{{record: SidecarTeamRecordBridge, deviceId: sidecar.Id{4}.String()}})
}

// The repos that a save moves readers of, and the enclaves that its ssh rules let nobody into yet, reach the page.
func TestSidecarTeamRulesPlanHasTheReposAndTheClosedEnclaves(t *testing.T) {
	plan := sidecarTeamRulesPlanOf(&sidecar.AclPolicyEditPlan{
		RepoCount: 1, Repos: []*sidecar.AclPolicyEditRepo{{RepoId: sidecar.Id{1}, AddedCount: 2, RemovedCount: 3}, nil, {RepoId: sidecar.Id{2}, AddedCount: 4}},
		EnclaveChecks: []*sidecar.AclEnclaveCheckAnswer{{Dst: []string{"tag:prod", "tag:db"}, Users: []string{"root"}}, nil, {Dst: []string{"tag:db"}}},
	}, nil)
	change := (&sidecarTeamRulesChangeState{plan: plan}).draw(newSidecarTeamAccessBook(newTestTeamAccessSource().policy, nil))
	connect.AssertEqual(t, change.RepoCount, int64(1))
	connect.AssertEqual(t, change.Repos.getAll(), []*SidecarTeamRulesRepo{{RepoId: sidecar.Id{1}.String(), AddedCount: 2, RemovedCount: 3}, {RepoId: sidecar.Id{2}.String(), AddedCount: 4}})
	names := []string{}
	for _, part := range change.ClosedEnclaves.getAll() {
		names = append(names, part.Text)
	}
	connect.AssertEqual(t, names, []string{"tag:prod", "tag:db"})
}

// What a save does to the addresses of the Team's devices reaches the page: a role by its id, a built-in one by its name,
// and a save that changes no role says nothing of them.
func TestSidecarTeamRulesPlanHasTheAddressMoves(t *testing.T) {
	roleId, updateId := sidecar.Id{8}, sidecar.Id{9}
	plan := sidecarTeamRulesPlanOf(&sidecar.AclPolicyEditPlan{AddressMoves: &sidecar.TeamAddressMovesAnswer{
		State: sidecar.TeamAddressMovesWaiting, Devices: []sidecar.Id{updateId}, DevicesMore: true, MovingCount: 4,
		Moving: []*sidecar.TeamAddressMoveAnswer{
			{SidecarId: sidecar.Id{1}, Address: "100.80.1.1", Role: "role:" + roleId.String(), Range: "100.80.16.0/24", Waits: true},
			{SidecarId: sidecar.Id{2}, Address: "100.80.1.2", Role: sidecar.TeamAccessRoleBuiltIn + ":" + SidecarTeamRoleAuditor, Range: "100.80.17.0/24"},
			{SidecarId: sidecar.Id{3}, Address: "100.80.16.9"},
		},
	}}, nil)
	connect.AssertEqual(t, plan.addresses, &sidecarTeamAddressMoves{
		stateId: SidecarTeamAddressesStay, updateIds: []string{updateId.String()}, moreUpdates: true, moveCount: 4,
		moves: []*sidecarTeamAddressMove{
			{deviceId: sidecar.Id{1}.String(), address: "100.80.1.1", roleId: roleId.String(), addressRange: "100.80.16.0/24", waits: true},
			{deviceId: sidecar.Id{2}.String(), address: "100.80.1.2", builtIn: SidecarTeamRoleAuditor, addressRange: "100.80.17.0/24"},
			{deviceId: sidecar.Id{3}.String(), address: "100.80.16.9"},
		},
	})
	connect.AssertEqual(t, []string{sidecar.TeamAddressMovesOn, sidecar.TeamAddressMovesReady}, []string{SidecarTeamAddressesMove, SidecarTeamAddressesTurnOn})
	if plan = sidecarTeamRulesPlanOf(&sidecar.AclPolicyEditPlan{}, nil); plan.addresses != nil {
		t.Errorf("a save of no role has the moves %+v", plan.addresses)
	}
}

// A Team of more people than the server lists at once is read to its last page, once each: the pages name everybody that
// a rule or a role can be given to. A page that can't be read leaves those after it unnamed, and the rest stands.
func TestSidecarTeamAccessNamesPeopleOfEveryPage(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	person := func(memberId string, name string) string {
		return `{"member_id":"` + memberId + `","email":"` + name + `@team-test.example","role":"member"}`
	}
	page := func(more string, people ...string) string {
		return `{"members":[` + strings.Join(people, ",") + `],"more":` + more + `}`
	}
	ids := []string{}
	for i := range byte(4) {
		ids = append(ids, connect.Id{0xf0 + i}.String())
	}
	server.set("GET /network/members", 0, page("true", person(teamTestMemberId, "sam"), person(ids[0], "one")))
	server.set("GET /network/members?after="+ids[0], 0, page("true", person(ids[1], "two"), person(ids[2], "three")))
	server.set("GET /network/members?after="+ids[2], 0, page("false", person(ids[3], "four")))
	core := &testTeamAccessCore{testTeamCore: &testTeamCore{
		network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true, signedKnown: true,
		roles: map[sidecar.Id]string{teamTestSidecarId(t, teamTestMemberId): "owner"},
	}}
	core.access = &sidecar.TeamAccess{HasDocument: true}
	team, api, _ := newTestTeamWithApi(t, server, core, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	source := &sidecarTeamCoreSource{api: api, team: team, settings: defaultSidecarTeamSourceSettings()}
	teamTestRead(t, team)
	server.take()

	named := func(when string, reads int, names ...string) {
		t.Helper()
		access, err := source.access(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for i, name := range names {
			want := ""
			if name != "" {
				want = name + "@team-test.example"
			}
			if access.emails[ids[i]] != want {
				t.Errorf("%s: person %d is %q, want %q", when, i, access.emails[ids[i]], want)
			}
		}
		asked := []string{}
		for _, request := range server.take() {
			if request.path == "/network/members" {
				asked = append(asked, request.rawQuery)
			}
		}
		if len(asked) != reads {
			t.Errorf("%s: read the pages %q, want %d", when, asked, reads)
		}
	}
	named("every page", 2, "one", "two", "three", "four")
	server.set("GET /network/members?after="+ids[2], http.StatusInternalServerError, "")
	named("without the last page", 2, "one", "two", "three", "")
}

// A waiting change that the apps have no words for says so and is signed on no page: what a newer daemon names.
func TestSidecarTeamAccessChangeWithoutWords(t *testing.T) {
	memberId := sidecar.NewId()
	for change, words := range map[string]bool{
		sidecar.TeamAccessChangeMemberRemove: true, sidecar.TeamAccessChangeRoleRights: true,
		sidecar.TeamAccessChangeRecoveryCode: true, sidecar.TeamAccessChangeRoleFollow: true, "a later kind": false,
	} {
		access := sidecarTeamAccessOf(&sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{{ProposalId: "ab", Change: change, Shown: true, MaySign: true, Digest: "cd", MemberId: &memberId}}})
		if proposal := access.proposals[0]; proposal.shown != words || !words && proposal.notSignable(true) != SidecarTeamChangeNotShown {
			t.Errorf("%s: shown %t, %q", change, proposal.shown, proposal.notSignable(true))
		}
	}
}

// A member's enclave that waits says whose it is, until when and by which key, and is signed on its page; one that the
// daemon says nothing of is signed nowhere.
func TestSidecarTeamAccessSaysWhoseEnclaveWaits(t *testing.T) {
	member, machine := sidecar.NewId(), sidecar.NewId()
	enclave := &sidecar.TeamAccessEnclave{TagId: sidecar.NewId(), NotAfterMs: 1798156800000, IdentityKeySha256: strings.Repeat("cd", 32)}
	for _, known := range []bool{true, false} {
		proposal := &sidecar.TeamAccessProposal{
			ProposalId: "ab", Change: sidecar.TeamAccessChangeEnclaveAdmit, Shown: true, MaySign: true, Completes: true, Digest: "ef",
			MemberId: &member, SidecarId: &machine, Needed: 1, Signers: []*sidecar.TeamAccessSigner{{MemberId: &member}},
		}
		wantId, wantReason, wantCount := SidecarTeamChangeOther, SidecarTeamChangeNotShown, int64(0)
		if known {
			proposal.Enclave = enclave
			wantId, wantReason, wantCount = SidecarTeamChangeEnclaveAdmit, "", 1
		}
		read := &sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{proposal}}
		access := sidecarTeamAccessOf(read)
		change := newSidecarTeamAccessBook(access, nil).change(access.proposals[0], true)
		if change.ChangeId != wantId || change.ReasonId != wantReason || change.Subject == nil || change.Subject.MemberId != member.String() || change.Subject.DeviceId != machine.String() {
			t.Errorf("known %t: %+v", known, change)
		}
		if known && (change.EnclaveEndsMillis != enclave.NotAfterMs || change.EnclaveKeySha256 != enclave.IdentityKeySha256) {
			t.Errorf("until %d by %q", change.EnclaveEndsMillis, change.EnclaveKeySha256)
		}
		if count := sidecarTeamWaitingChangesOf(read); count != wantCount {
			t.Errorf("known %t: %d wait for the person", known, count)
		}
	}
}

// Whoever signs another admin's removal or change of a role reads which shared inboxes may be lost for everyone with it.
func TestSidecarTeamAccessNamesWhatAWaitingChangeTakesAlong(t *testing.T) {
	member, repo := sidecar.NewId(), sidecar.NewId()
	inboxes := []*sidecar.InboxKeysAnswer{
		{RepoId: repo, Inbox: SidecarInboxKindAdmin, Keys: SidecarInboxKeysWaiting, Notice: "synthetic\nnotice", Holds: true},
		nil, {RepoId: repo, Inbox: SidecarInboxKindRecord, Keys: SidecarInboxKeysNobody}, {RepoId: repo, Inbox: SidecarInboxKindMoved, Keys: SidecarInboxKeysUnread},
	}
	access := sidecarTeamAccessOf(&sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{
		{ProposalId: "ab", Change: sidecar.TeamAccessChangeMemberRemove, Shown: true, MaySign: true, Digest: "cd", MemberId: &member, Inboxes: inboxes},
		{ProposalId: "ef", Change: sidecar.TeamAccessChangeMemberRemove, Shown: true, MaySign: true, Digest: "gh", MemberId: &member},
	}})
	book := newSidecarTeamAccessBook(access, nil)
	change := book.change(access.proposals[0], true)
	kinds := []string{}
	for _, loss := range change.InboxKeys.getAll() {
		kinds = append(kinds, loss.KindId)
	}
	if first := change.InboxKeys.Get(0); change.ReasonId != "" || !slices.Equal(kinds, []string{SidecarInboxKindAdmin, SidecarInboxKindRecord, SidecarInboxKindMoved}) ||
		*first != (SidecarInboxKeysLoss{KindId: SidecarInboxKindAdmin, RepoId: repo.String(), KeysId: SidecarInboxKeysWaiting, Holds: true, Notice: "synthetic notice"}) {
		t.Errorf("the change takes along %q, first %+v, and can't be signed for %q", kinds, first, change.ReasonId)
	}
	if none := book.change(access.proposals[1], true); none.InboxKeys == nil || none.InboxKeys.Len() != 0 {
		t.Errorf("a change that takes nothing along names %+v", none.InboxKeys)
	}
}

// A recovery code that waits says whose it is and whether it ends one that counts, and never the code.
func TestSidecarTeamAccessSaysWhoseCodeWaits(t *testing.T) {
	member := sidecar.NewId()
	for _, replaces := range []bool{false, true} {
		access := sidecarTeamAccessOf(&sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{{
			ProposalId: "ab", Change: sidecar.TeamAccessChangeRecoveryCode, Shown: true, MaySign: true, Completes: true, Digest: "cd",
			MemberId: &member, Replaces: replaces, Needed: 1, Signers: []*sidecar.TeamAccessSigner{{MemberId: &member}},
		}}})
		book := newSidecarTeamAccessBook(access, nil)
		change := book.change(access.proposals[0], true)
		if change.ChangeId != SidecarTeamChangeRecoveryCode || change.ReasonId != "" || !change.Completes || change.Replaces != replaces ||
			change.Subject == nil || change.Subject.MemberId != member.String() || change.SignedCount != 0 || change.NeededCount != 1 {
			t.Errorf("replaces %t: %+v", replaces, change)
		}
		if count := sidecarTeamWaitingChangesOf(&sidecar.TeamAccess{Proposals: []*sidecar.TeamAccessProposal{{
			ProposalId: "ab", Change: sidecar.TeamAccessChangeRecoveryCode, Shown: true, MaySign: true, Digest: "cd", MemberId: &member,
		}}}); count != 1 {
			t.Errorf("%d changes wait for the person", count)
		}
	}
}
