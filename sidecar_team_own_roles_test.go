//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// ur daemon as a role's person asks it: a plan without its people's members answers which it needs.
type testOwnRolesDaemon struct {
	testAuthFeaturesDaemon
	needs []string
}

func (self *testOwnRolesDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if err := self.testAuthFeaturesDaemon.call(ctx, method, params, confirmed, result); err != nil {
		return err
	}
	request, ok := params.(*sidecar.TeamRoleRequest)
	if plan, isPlan := result.(*sidecar.TeamRolePlanAnswer); ok && isPlan && request.Members == nil && 0 < len(self.needs) {
		*plan = sidecar.TeamRolePlanAnswer{NeedMembers: self.needs}
	}
	return nil
}

// A team's own roles over ur daemon: the list as it answers it, a plan whose people this device looks up among the
// team's members, and a save with that plan's digest, the one confirmed call.
func TestSidecarTeamOwnRolesAreTheDaemonsAnswers(t *testing.T) {
	digest := strings.Repeat("cd", 32)
	memberId, err := sidecar.ParseId(teamTestOtherMemberId)
	if err != nil {
		t.Fatal(err)
	}
	role := &sidecar.TeamRoleAnswer{
		RoleId: memberId, Name: "contractors", Group: "contractors", Tag: "contractors", Range: "100.80.32.0/24", HostCount: 254, HeldCount: 1,
		People: []*sidecar.TeamRolePersonAnswer{{Email: "lena@team-test.example", MemberId: &memberId, Role: "member"}},
		Reach:  []*sidecar.AclTeamRoleReach{{To: []string{"tag:build"}, Ports: []string{"tcp:22"}, Allow: []string{"dial"}}},
	}
	daemon := &testOwnRolesDaemon{needs: []string{"lena@team-test.example"}, testAuthFeaturesDaemon: testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminRolesList: &sidecar.TeamRolesAnswer{Roles: []*sidecar.TeamRoleAnswer{role},
			AddressMoves: &sidecar.TeamAddressMovesAnswer{State: sidecar.TeamAddressMovesWaiting, Devices: []sidecar.Id{memberId}}},
		sidecarControlMethodAdminRolesPlan: &sidecar.TeamRolePlanAnswer{Digest: digest, Role: role, AddressMoves: &sidecar.TeamAddressMovesAnswer{State: sidecar.TeamAddressMovesReady}, Rules: &sidecar.AclSavePreviewAnswer{
			Resolutions: []*sidecar.AclSaveResolutionAnswer{{Kind: "user", Text: "lena@team-test.example", Id: teamTestOtherMemberId, Role: "member"}},
		}},
		sidecarControlMethodAdminRolesSave: &sidecar.TeamRoleSaveAnswer{EntryVersion: 12},
	}}}
	server := newTeamTestServer()
	server.set("GET /network/members", 0, `{"members":[{"member_id":"`+teamTestMemberId+`","email":"sam@team-test.example","role":"admin"},`+
		`{"member_id":"`+teamTestOtherMemberId+`","email":"Lena@team-test.example","role":"member"}]}`)
	team, _, _ := newTestTeamWithApi(t, server, &sidecarTeamRemoteCore{remote: daemon}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	answerOf := teamTestAnswerOf(t)

	own := answerOf(team.OwnRoles())
	roles, _ := own["roles"].([]any)
	if len(roles) != 1 {
		t.Fatalf("the roles: %v", roles)
	}
	listed, _ := roles[0].(map[string]any)
	connect.AssertEqual(t, listed["name"], "contractors")
	connect.AssertEqual(t, listed["range"], "100.80.32.0/24")
	// whether a device's address moves with its role, and which device the team waits for
	moves, _ := own["address_moves"].(map[string]any)
	connect.AssertEqual(t, moves["state"], "waiting")
	connect.AssertEqual(t, moves["devices"], []any{teamTestOtherMemberId})

	change := `"name":"contractors","new":true,"add_people":["lena@team-test.example"],"add_reach":[{"to":["tag:build"],"ports":["tcp:22"]}]`
	members := `,"members":{"lena@team-test.example":"` + teamTestOtherMemberId + `"}`
	planned := answerOf(team.PlanOwnRole("{" + change + "}"))
	connect.AssertEqual(t, planned["ok"], true)
	plan, _ := planned["plan"].(map[string]any)
	connect.AssertEqual(t, plan["digest"], digest)
	connect.AssertEqual(t, plan["address_moves"], map[string]any{"state": "ready"})
	rules, _ := plan["rules"].(map[string]any)
	resolutions, _ := rules["resolutions"].([]any)
	if len(resolutions) != 1 {
		t.Fatalf("the plan shows no member behind an email: %v", plan)
	}
	resolution, _ := resolutions[0].(map[string]any)
	connect.AssertEqual(t, resolution["text"], "lena@team-test.example")
	connect.AssertEqual(t, resolution["id"], teamTestOtherMemberId)
	saved := answerOf(team.SaveOwnRole("{" + change + `,"digest":"` + digest + `"}`))
	connect.AssertEqual(t, saved["ok"], true)
	entry, _ := saved["saved"].(map[string]any)
	connect.AssertEqual(t, entry["entry_version"], float64(12))
	calls := daemon.taken()
	for i, want := range []struct {
		method    string
		confirmed bool
		params    string
	}{
		{sidecarControlMethodAdminRolesList, false, "null"},
		{sidecarControlMethodAdminRolesPlan, false, "{" + change + "}"},
		{sidecarControlMethodAdminRolesPlan, false, "{" + change + members + "}"},
		{sidecarControlMethodAdminRolesPlan, false, "{" + change + `,"digest":"` + digest + `"}`},
		{sidecarControlMethodAdminRolesPlan, false, "{" + change + members + `,"digest":"` + digest + `"}`},
		{sidecarControlMethodAdminRolesSave, true, "{" + change + members + `,"digest":"` + digest + `"}`},
	} {
		if len(calls) <= i {
			t.Fatalf("the daemon heard %d calls", len(calls))
		}
		connect.AssertEqual(t, calls[i].method, want.method)
		connect.AssertEqual(t, calls[i].confirmed, want.confirmed)
		connect.AssertEqual(t, string(calls[i].params), want.params)
	}
	connect.AssertEqual(t, len(calls), 6)

	// what no device is asked for: a change nobody can read, one nobody looked at, and a person who is no member
	for name, answer := range map[string]map[string]any{
		"a word":    answerOf(team.PlanOwnRole(`{"name":"contractors","management_role":"king"}`)),
		"no digest": answerOf(team.SaveOwnRole(`{"name":"contractors","remove":true}`)),
	} {
		if answer["ok"] == true || answer["code"] != sidecarTeamCodeRequest {
			t.Errorf("%s: %v", name, answer)
		}
	}
	connect.AssertEqual(t, len(daemon.taken()), len(calls))
	daemon.needs = []string{"nobody@team-test.example"}
	nobody := answerOf(team.PlanOwnRole(`{"name":"contractors","add_people":["nobody@team-test.example"]}`))
	if message, _ := nobody["message"].(string); nobody["ok"] == true || !strings.Contains(message, "no member nobody@team-test.example") {
		t.Errorf("a person who is no member: %v", nobody)
	}

	daemon.refusal = &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: sidecar.ErrTeamRoleRange.Error()}
	refused := answerOf(team.PlanOwnRole(`{"name":"contractors","range":"/19"}`))
	if message, _ := refused["message"].(string); refused["ok"] == true || !strings.Contains(message, sidecar.ErrTeamRoleRange.Error()) {
		t.Errorf("a refused range: %v", refused)
	}
	none := newTestTeam(t, &sidecarTeamNoCore{})
	if answer := answerOf(none.OwnRoles()); answer["ok"] == true || answer["code"] != sidecarTeamCodeClosed {
		t.Errorf("a team with no device of its own: %v", answer)
	}
}

// A plan that does not say what its save does to the team's rules, the members its emails name among it, as an older ur
// answers one, is shown to nobody and nothing is saved under it.
func TestSidecarTeamOwnRolePlanWithoutItsRulesIsRefused(t *testing.T) {
	digest := strings.Repeat("cd", 32)
	role := &sidecar.TeamRoleAnswer{Name: "contractors", Range: "100.80.32.0/24"}
	for name, plan := range map[string]*sidecar.TeamRolePlanAnswer{
		"no rules":  {Digest: digest, Role: role},
		"no digest": {Role: role, Rules: &sidecar.AclSavePreviewAnswer{}},
	} {
		daemon := &testAuthFeaturesDaemon{replies: map[string]any{
			sidecarControlMethodAdminRolesPlan: plan,
			sidecarControlMethodAdminRolesSave: &sidecar.TeamRoleSaveAnswer{EntryVersion: 12},
		}}
		team := newTestTeam(t, &sidecarTeamRemoteCore{remote: daemon})
		answerOf := teamTestAnswerOf(t)
		planned := answerOf(team.PlanOwnRole(`{"name":"contractors","range":"/23"}`))
		if message, _ := planned["message"].(string); planned["ok"] == true || planned["plan"] != nil || !strings.Contains(message, "update ur") {
			t.Errorf("%s: the plan answers %v", name, planned)
		}
		if saved := answerOf(team.SaveOwnRole(`{"name":"contractors","range":"/23","digest":"` + digest + `"}`)); saved["ok"] == true {
			t.Errorf("%s: the save answers %v", name, saved)
		}
		for _, call := range daemon.taken() {
			if call.method == sidecarControlMethodAdminRolesSave {
				t.Errorf("%s: the daemon was asked to save", name)
			}
		}
	}
}

// The same of a change that names people, once their members were looked up in the server's list: a plan that counts the
// rules alone shows nobody which member stands behind an email, so it is refused and nothing is saved.
func TestSidecarTeamOwnRolePlanWithoutItsPeoplesMembersIsRefused(t *testing.T) {
	digest := strings.Repeat("cd", 32)
	daemon := &testOwnRolesDaemon{needs: []string{"lena@team-test.example"}, testAuthFeaturesDaemon: testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminRolesPlan: &sidecar.TeamRolePlanAnswer{Digest: digest, Role: &sidecar.TeamRoleAnswer{Name: "contractors", Range: "100.80.32.0/24"}},
		sidecarControlMethodAdminRolesSave: &sidecar.TeamRoleSaveAnswer{EntryVersion: 12},
	}}}
	server := newTeamTestServer()
	server.set("GET /network/members", 0, `{"members":[{"member_id":"`+teamTestOtherMemberId+`","email":"lena@team-test.example","role":"member"}]}`)
	team, _, _ := newTestTeamWithApi(t, server, &sidecarTeamRemoteCore{remote: daemon}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	answerOf := teamTestAnswerOf(t)
	planned := answerOf(team.PlanOwnRole(`{"name":"contractors","add_people":["lena@team-test.example"]}`))
	if message, _ := planned["message"].(string); planned["ok"] == true || planned["plan"] != nil || !strings.Contains(message, "update ur") {
		t.Errorf("the plan answers %v", planned)
	}
	saved := answerOf(team.SaveOwnRole(`{"name":"contractors","add_people":["lena@team-test.example"],"digest":"` + digest + `"}`))
	if message, _ := saved["message"].(string); saved["ok"] == true || !strings.Contains(message, "update ur") {
		t.Errorf("the save answers %v", saved)
	}
	// each asked who the person is and then for the plan with their member, and neither went on to save
	calls := daemon.taken()
	connect.AssertEqual(t, len(calls), 4)
	for _, call := range calls {
		connect.AssertEqual(t, call.method, sidecarControlMethodAdminRolesPlan)
	}
}

// A role's person who is on none of the member pages read, of a list that goes on, may well be a member: the refusal
// names them and does not say that they are none, and no more pages are read than the settings allow.
func TestSidecarTeamOwnRoleLookupTellsAnUnreadListFromNoMember(t *testing.T) {
	daemon := &testOwnRolesDaemon{needs: []string{"lena@team-test.example"}, testAuthFeaturesDaemon: testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminRolesPlan: &sidecar.TeamRolePlanAnswer{},
	}}}
	server := newTeamTestServer()
	server.set("GET /network/members", 0, `{"members":[{"member_id":"`+teamTestMemberId+`","email":"sam@team-test.example","role":"admin"}],"more":true}`)
	team, _, _ := newTestTeamWithApi(t, server, &sidecarTeamRemoteCore{remote: daemon}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	team.settings.OwnRoleMemberPageCount = 2
	server.take()
	answer := teamTestAnswerOf(t)(team.PlanOwnRole(`{"name":"contractors","add_people":["lena@team-test.example"]}`))
	message, _ := answer["message"].(string)
	if answer["ok"] == true || answer["code"] != sidecarTeamCodeRequest || !strings.Contains(message, "lena@team-test.example") {
		t.Errorf("a person further down the list: %v", answer)
	}
	if strings.Contains(message, "no member") || strings.Contains(message, "invite") {
		t.Errorf("the refusal says that a person nobody looked up is no member: %s", message)
	}
	pageCount := 0
	for _, request := range server.seen() {
		if request.path == "/network/members" {
			pageCount += 1
		}
	}
	connect.AssertEqual(t, pageCount, 2)
}

// Two members under one email are nobody's to choose between: the change is refused, as ur acl push refuses it, and the
// signing device is not told the one that came last.
func TestSidecarTeamOwnRoleLookupRefusesTwoMembersOfOneEmail(t *testing.T) {
	daemon := &testOwnRolesDaemon{needs: []string{"lena@team-test.example"}, testAuthFeaturesDaemon: testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminRolesPlan: &sidecar.TeamRolePlanAnswer{},
	}}}
	server := newTeamTestServer()
	server.set("GET /network/members", 0, `{"members":[{"member_id":"`+teamTestMemberId+`","email":"lena@team-test.example","role":"admin"},`+
		`{"member_id":"`+teamTestOtherMemberId+`","email":"Lena@team-test.example","role":"member"}]}`)
	team, _, _ := newTestTeamWithApi(t, server, &sidecarTeamRemoteCore{remote: daemon}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	answer := teamTestAnswerOf(t)(team.PlanOwnRole(`{"name":"contractors","add_people":["lena@team-test.example"]}`))
	message, _ := answer["message"].(string)
	if answer["ok"] == true || answer["code"] != sidecarTeamCodeRequest || !strings.Contains(message, "more than one member as lena@team-test.example") {
		t.Errorf("two members of one email: %v", answer)
	}
	if calls := daemon.taken(); len(calls) != 1 {
		t.Errorf("the signing device was asked %d times, the second with a member nobody chose", len(calls))
	}
}

// So are two on two pages of the list: the pages after the one that names the email's first member are read as well.
func TestSidecarTeamOwnRoleLookupRefusesTwoMembersOfOneEmailOnTwoPages(t *testing.T) {
	daemon := &testOwnRolesDaemon{needs: []string{"lena@team-test.example"}, testAuthFeaturesDaemon: testAuthFeaturesDaemon{replies: map[string]any{
		sidecarControlMethodAdminRolesPlan: &sidecar.TeamRolePlanAnswer{},
	}}}
	server := newTeamTestServer()
	server.set("GET /network/members", 0, `{"members":[{"member_id":"`+teamTestMemberId+`","email":"lena@team-test.example","role":"admin"}],"more":true}`)
	server.set("GET /network/members?after="+teamTestMemberId, 0, `{"members":[{"member_id":"`+teamTestOtherMemberId+`","email":"Lena@team-test.example","role":"member"}]}`)
	team, _, _ := newTestTeamWithApi(t, server, &sidecarTeamRemoteCore{remote: daemon}, teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	answer := teamTestAnswerOf(t)(team.PlanOwnRole(`{"name":"contractors","add_people":["lena@team-test.example"]}`))
	message, _ := answer["message"].(string)
	if answer["ok"] == true || answer["code"] != sidecarTeamCodeRequest || !strings.Contains(message, "more than one member as lena@team-test.example") {
		t.Errorf("two members of one email on two pages: %v", answer)
	}
	if calls := daemon.taken(); len(calls) != 1 {
		t.Errorf("the signing device was asked %d times, the second with a member nobody chose", len(calls))
	}
}

// A change reads the same through JSON as the plan of it, and one that is none is refused before anything is asked.
func TestSidecarTeamOwnRoleRequest(t *testing.T) {
	request := &sidecar.TeamRoleRequest{}
	if err := json.Unmarshal([]byte(`{"name":"contractors","management_role":"none"}`), request); err != nil {
		t.Fatal(err)
	}
	if change, err := request.Change(); err != nil || change.ManagementRole == nil || *change.ManagementRole != 0 {
		t.Fatalf("no management role: %+v, %v", change, err)
	}
	if _, err := request.PlanDigest(); !errors.Is(err, sidecar.ErrAclSaveUnconfirmed) {
		t.Errorf("a save nobody looked at: %v", err)
	}
	request.AddReach = []*sidecar.AclTeamRoleReach{nil}
	if _, err := request.Change(); !errors.Is(err, sidecar.ErrTeamRoleChange) {
		t.Errorf("an access that is none: %v", err)
	}
}

// The daemon's own-role methods are ur's; their bodies are one type in both.
func TestSidecarTeamRemoteOwnRoleMethodsMatchUr(t *testing.T) {
	cli := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "admin_roles_cmd.go"))
	for own, name := range map[string]string{
		sidecarControlMethodAdminRolesList: "urMethodAdminRolesList",
		sidecarControlMethodAdminRolesPlan: "urMethodAdminRolesPlan",
		sidecarControlMethodAdminRolesSave: "urMethodAdminRolesSave",
	} {
		if !strings.Contains(cli[name], strconv.Quote(own)) {
			t.Errorf("%s is not %q: %s", name, own, cli[name])
		}
	}
}
