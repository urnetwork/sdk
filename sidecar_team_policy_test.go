//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// ur daemon as a policy's person asks it: a plan without its emails' members answers which it needs.
type testPolicyDaemon struct {
	testAuthFeaturesDaemon
	needs []string
}

func (self *testPolicyDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if err := self.testAuthFeaturesDaemon.call(ctx, method, params, confirmed, result); err != nil {
		return err
	}
	request, ok := params.(*sidecar.AclPolicyRequest)
	if plan, isPlan := result.(*sidecar.AclPolicyPlanAnswer); ok && isPlan && request.Members == nil && 0 < len(self.needs) {
		*plan = sidecar.AclPolicyPlanAnswer{NeedMembers: self.needs}
	}
	return nil
}

// A network's policy over ur daemon: the document as it answers it, a plan whose emails this device looks up among the
// members, and a save of exactly that document with the plan's digest, the one confirmed call.
func TestSidecarTeamPolicyIsTheDaemonsAnswer(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	const source = `{"grants":[{"src":["user:lena@team-test.example"],"dst":["autogroup:self"],"allow":["dial"]}]}`
	shown := string(sidecar.AclImplicitPolicySource())
	daemon := &testPolicyDaemon{needs: []string{"lena@team-test.example"}, testAuthFeaturesDaemon: testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAclShow: &sidecar.AclPolicyDocument{Source: shown},
		sidecarControlMethodAclPushPlan: &sidecar.AclPolicyPlanAnswer{Digest: digest, Tests: &sidecar.AclPolicyTestAnswer{}, AclSavePreviewAnswer: sidecar.AclSavePreviewAnswer{
			Resolutions: []*sidecar.AclSaveResolutionAnswer{{Kind: "user", Text: "lena@team-test.example", Id: teamTestOtherMemberId, Role: "member"}},
		}},
		sidecarControlMethodAclPush: &sidecar.AclPolicySaveAnswer{EntryVersion: 12},
	}}}
	server := newTeamTestServer()
	server.set("GET /network/members", 0, `{"members":[{"member_id":"`+teamTestMemberId+`","email":"sam@team-test.example","role":"admin"},`+
		`{"member_id":"`+teamTestOtherMemberId+`","email":"Lena@team-test.example","role":"member"}]}`)
	team, _, _ := newTestTeamWithApi(t, server, &sidecarTeamRemoteCore{remote: daemon}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	answerOf := teamTestAnswerOf(t)
	requestOf := func(fields map[string]any) string {
		t.Helper()
		request, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return string(request)
	}

	policy, _ := answerOf(team.Policy())["policy"].(map[string]any)
	connect.AssertEqual(t, policy["source"], shown)
	connect.AssertEqual(t, policy["saved"], false)

	planned := answerOf(team.PlanPolicy(requestOf(map[string]any{"source": source})))
	connect.AssertEqual(t, planned["ok"], true)
	plan, _ := planned["plan"].(map[string]any)
	connect.AssertEqual(t, plan["digest"], digest)
	resolutions, _ := plan["resolutions"].([]any)
	if len(resolutions) != 1 {
		t.Fatalf("the plan shows no member behind an email: %v", plan)
	}
	saved := answerOf(team.SavePolicy(requestOf(map[string]any{"source": source, "digest": digest})))
	connect.AssertEqual(t, saved["ok"], true)
	entry, _ := saved["saved"].(map[string]any)
	connect.AssertEqual(t, entry["n"], float64(12))

	members := map[string]sidecar.Id{}
	memberId, err := sidecar.ParseId(teamTestOtherMemberId)
	if err != nil {
		t.Fatal(err)
	}
	members["lena@team-test.example"] = memberId
	calls := daemon.taken()
	for i, want := range []struct {
		method    string
		confirmed bool
		params    *sidecar.AclPolicyRequest
	}{
		{sidecarControlMethodAclShow, false, nil},
		{sidecarControlMethodAclPushPlan, false, &sidecar.AclPolicyRequest{Source: source}},
		{sidecarControlMethodAclPushPlan, false, &sidecar.AclPolicyRequest{Source: source, Members: members}},
		{sidecarControlMethodAclPushPlan, false, &sidecar.AclPolicyRequest{Source: source, Digest: digest}},
		{sidecarControlMethodAclPushPlan, false, &sidecar.AclPolicyRequest{Source: source, Members: members, Digest: digest}},
		{sidecarControlMethodAclPush, true, &sidecar.AclPolicyRequest{Source: source, Members: members, Digest: digest}},
	} {
		if len(calls) <= i {
			t.Fatalf("the daemon heard %d calls", len(calls))
		}
		params, err := json.Marshal(want.params)
		if err != nil {
			t.Fatal(err)
		}
		connect.AssertEqual(t, calls[i].method, want.method)
		connect.AssertEqual(t, calls[i].confirmed, want.confirmed)
		connect.AssertEqual(t, string(calls[i].params), string(params))
	}
	connect.AssertEqual(t, len(calls), 6)

	// what no device is asked for: no document, one that does not parse, and a save of one nobody looked at
	for name, answer := range map[string]map[string]any{
		"no document":      answerOf(team.PlanPolicy(`{"source":""}`)),
		"an unknown word":  answerOf(team.PlanPolicy(requestOf(map[string]any{"source": `{"grants":[{"src":["everyone"],"dst":["*"],"allow":["dial"]}]}`}))),
		"no plan was seen": answerOf(team.SavePolicy(requestOf(map[string]any{"source": source}))),
	} {
		if answer["ok"] == true || answer["code"] != sidecarTeamCodeRequest || answer["message"] == "" {
			t.Errorf("%s: %v", name, answer)
		}
	}
	connect.AssertEqual(t, len(daemon.taken()), len(calls))

	daemon.refusal = &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: sidecar.ErrAclSaveStale.Error()}
	refused := answerOf(team.SavePolicy(requestOf(map[string]any{"source": source, "digest": digest})))
	if message, _ := refused["message"].(string); refused["ok"] == true || !strings.Contains(message, sidecar.ErrAclSaveStale.Error()) {
		t.Errorf("a policy that changed since: %v", refused)
	}
	none := newTestTeam(t, &sidecarTeamNoCore{})
	if answer := answerOf(none.Policy()); answer["ok"] == true || answer["code"] != sidecarTeamCodeClosed {
		t.Errorf("a team with no device of its own: %v", answer)
	}
}

// ur daemon may host several networks and refuses a call that names none of them, so each of the Team page's calls for
// its policy, its own roles and its people names the network this Sidecar follows, whatever the app's own JSON said.
func TestSidecarTeamNamesItsNetworkToTheDaemon(t *testing.T) {
	digest := strings.Repeat("ab", 32)
	methods := map[string]any{
		sidecarControlMethodAclShow:        &sidecar.AclPolicyDocument{Source: "{}"},
		sidecarControlMethodAclPushPlan:    &sidecar.AclPolicyPlanAnswer{Digest: digest, Tests: &sidecar.AclPolicyTestAnswer{}},
		sidecarControlMethodAclPush:        &sidecar.AclPolicySaveAnswer{EntryVersion: 12},
		sidecarControlMethodAdminRolesList: &sidecar.TeamRolesAnswer{},
		sidecarControlMethodAdminRolesPlan: &sidecar.TeamRolePlanAnswer{Digest: digest, Rules: &sidecar.AclSavePreviewAnswer{}},
		sidecarControlMethodAdminRolesSave: &sidecar.TeamRoleSaveAnswer{EntryVersion: 13},

		sidecarControlMethodAdminMemberPlan:       map[string]any{"member_id": teamTestOtherMemberId, "role": "member", "signatures": 1},
		sidecarControlMethodAdminMemberAct:        map[string]any{"entry_version": 14},
		sidecarControlMethodAdminMemberInviteLink: map[string]any{"link": "https://team-test.example/join"},
		sidecarControlMethodAdminMemberRolePlan:   map[string]any{"member_id": teamTestOtherMemberId, "role": "member", "new_role": "admin"},
		sidecarControlMethodAdminMemberRole:       map[string]any{"entry_version": 15},
		sidecarControlMethodAdminMemberProposals:  map[string]any{"proposals": []map[string]any{}},
		sidecarControlMethodAdminMemberCosign:     map[string]any{"entry_version": 16},
		sidecarControlMethodAdminDelegationRevoke: map[string]any{},
	}
	daemon := &testTeamPairedDaemon{testAuthFeaturesDaemon: &testAuthFeaturesDaemon{replies: methods}}
	core := &sidecarTeamRemoteCore{remote: daemon}
	team := newTestTeam(t, core)
	answerOf := teamTestAnswerOf(t)
	policy := `{"source":"{\"grants\":[{\"src\":[\"autogroup:member\"],\"dst\":[\"*\"],\"allow\":[\"dial\"]}]}","digest":"` + digest + `","network":"another"}`
	role := `{"name":"contractors","new":true,"digest":"` + digest + `","network":"another"}`
	for name, answer := range map[string]map[string]any{
		"Policy": answerOf(team.Policy()), "PlanPolicy": answerOf(team.PlanPolicy(policy)), "SavePolicy": answerOf(team.SavePolicy(policy)),
		"OwnRoles": answerOf(team.OwnRoles()), "PlanOwnRole": answerOf(team.PlanOwnRole(role)), "SaveOwnRole": answerOf(team.SaveOwnRole(role)),
	} {
		if answer["ok"] != true {
			t.Errorf("%s: %v", name, answer)
		}
	}
	memberId := teamTestSidecarId(t, teamTestOtherMemberId)
	for name, call := range map[string]func() error{
		"planMemberRevoke": func() error {
			_, err := core.planMemberRevoke(t.Context(), memberId)
			return err
		},
		"signMemberRevoke": func() error {
			_, err := core.signMemberRevoke(t.Context(), memberId, false)
			return err
		},
		"inviteLink": func() error {
			_, err := core.inviteLink(t.Context(), &sidecar.MemberInviteIssue{Bearer: "synthetic-bearer", ExpireTime: time.UnixMilli(1_900_000_000_000)}, "member")
			return err
		},
		"planMemberRole": func() error {
			_, err := core.planMemberRole(t.Context(), memberId, bridge.MemberRole_MEMBER_ROLE_ADMIN)
			return err
		},
		"changeMemberRole": func() error {
			_, err := core.changeMemberRole(t.Context(), memberId, bridge.MemberRole_MEMBER_ROLE_ADMIN, false)
			return err
		},
		"memberProposals": func() error {
			_, err := core.memberProposals(t.Context())
			return err
		},
		"cosignMemberProposal": func() error {
			_, err := core.cosignMemberProposal(t.Context(), strings.Repeat("0c", 32), "synthetic-effect")
			return err
		},
		"endPreApproval": func() error {
			_, err := core.endPreApproval(t.Context(), teamTestDelegationId(1))
			return err
		},
	} {
		if err := call(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	called := map[string]bool{}
	for _, call := range daemon.taken() {
		if _, own := methods[call.method]; !own {
			// what the team reads for its state
			continue
		}
		called[call.method] = true
		var params sidecarControlNetworkParams
		if err := json.Unmarshal(call.params, &params); err != nil || params.Network != credentialTestNetworkId {
			t.Errorf("%s names the network %q: %s, %v", call.method, params.Network, call.params, err)
		}
	}
	for method := range methods {
		if !called[method] {
			t.Errorf("%s was not called", method)
		}
	}
}

// The daemon's policy methods are ur's; their bodies are one type in both.
func TestSidecarTeamRemotePolicyMethodsMatchUr(t *testing.T) {
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "cmd_acl.go"))
	for own, name := range map[string]string{
		sidecarControlMethodAclShow:     "urMethodAclShow",
		sidecarControlMethodAclPushPlan: "urMethodAclPushPlan",
		sidecarControlMethodAclPush:     "urMethodAclPush",
	} {
		if !strings.Contains(cli[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, cli[name])
		}
	}
}
