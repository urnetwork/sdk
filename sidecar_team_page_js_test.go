//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_team_page_js_test.go -- a Team as ur.io reads it: the server's answers
// for the page's own sign-in, what they take off the screen, and what is never
// sent. The transport is the test's, and no request leaves it.

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"
)

const (
	testTeamPageUrl      = "https://api.example"
	testTeamPageOtherId  = "00000000-0000-0000-0000-00000000b002"
	testTeamPageSettings = `{
		"idp":{"connected":true,"sso_required":true,"providers":[
			{"idp_id":"00000000-0000-0000-0000-00000000f001","issuer":"https://idp.example","client_id":"test-app","client_auth":"private_key_jwt"}]},
		"scim":{"enabled":true},"domains":[{"domain":"team.example","verified":false,"txt_name":"challenge.team.example","txt_value":"dns-proof"}],
		"seats":{"paid":9,"used":2}}`
)

// The server of a test: a Team of two, whose settings it can refuse.
type testTeamPageServer struct {
	stateLock sync.Mutex
	// the status that the settings are refused with, 0 for none
	refuses int
	posted  []string
	// the last body of each route
	bodies map[string]string
	// what the network's mail switch is answered, nil for {}
	switched func(route string) ([]byte, error)
	// what a call was answered nothing for
	unknown []string
}

func (self *testTeamPageServer) refuse(status int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refuses = status
}

func (self *testTeamPageServer) posts() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.posted...)
}

func (self *testTeamPageServer) get(_ context.Context, url string, _ string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	route, _, _ := strings.Cut(strings.TrimPrefix(url, testTeamPageUrl), "?")
	switch route {
	case "/network/usage":
		return []byte(`{"limits":{"tier":"team"}}`), nil
	case "/network/members":
		return []byte(`{"members":[
			{"member_id":"` + credentialTestUserId + `","user_id":"` + credentialTestUserId + `","email":"me@team.example","role":"owner"},
			{"member_id":"` + testTeamPageOtherId + `","user_id":"` + testTeamPageOtherId + `","email":"other@team.example","role":"member"}]}`), nil
	case "/network/team-settings":
		if self.refuses != 0 {
			return nil, &connect.HttpStatusError{StatusCode: self.refuses}
		}
		return []byte(testTeamPageSettings), nil
	case "/account/networks":
		return []byte(`{"networks":[
			{"network_id":"` + credentialTestNetworkId + `","network_name":"team","role":"owner","tier":"team"},
			{"network_id":"` + credentialTestOtherNetworkId + `","network_name":"own","role":"owner","tier":"free"}]}`), nil
	}
	self.unknown = append(self.unknown, route)
	return []byte(`{}`), nil
}

func (self *testTeamPageServer) post(_ context.Context, url string, body []byte, _ string) ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	route := strings.TrimPrefix(url, testTeamPageUrl)
	self.posted = append(self.posted, route)
	if self.bodies == nil {
		self.bodies = map[string]string{}
	}
	self.bodies[route] = string(body)
	if self.switched != nil {
		return self.switched(route)
	}
	return []byte(`{}`), nil
}

func testTeamPageJwt(t *testing.T, networkId string, claims gojwt.MapClaims) string {
	t.Helper()
	all := gojwt.MapClaims{"network_id": networkId, "user_id": credentialTestUserId, "member_id": credentialTestUserId, "network_name": "team"}
	for name, value := range claims {
		all[name] = value
	}
	return credentialTestJwt(t, all)
}

// The page's Api, signed in to the Team.
func newTestTeamPage(t *testing.T) (*testTeamPageServer, *Api) {
	t.Helper()
	server := &testTeamPageServer{}
	api := newApi(t.Context(), nil, testTeamPageUrl)
	t.Cleanup(api.Close)
	api.setHttpGetRaw(server.get)
	api.setHttpPostRaw(server.post)
	api.SetByJwt(testTeamPageJwt(t, credentialTestNetworkId, nil))
	return server, api
}

// Waits until what holds, for as long as a read and the pause after one take.
func testTeamPageUntil(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !holds(); {
		if deadline.Before(time.Now()) {
			t.Fatalf("not within its time: %s", what)
		}
		select {
		case <-t.Context().Done():
			t.Fatal(what)
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestSidecarTeamPageOffersNoRemovalAndSendsNone(t *testing.T) {
	server, api := newTestTeamPage(t)
	people := api.OpenSidecarTeamPeopleViewController()
	defer people.Close()
	people.Start()
	testTeamPageUntil(t, "the people", func() bool { return len(people.GetSnapshot().Rows.getAll()) == 2 })
	people.OpenPerson(testTeamPageOtherId)
	testTeamPageUntil(t, "the person's page", func() bool { return people.GetSnapshot().Person != nil })
	person := people.GetSnapshot().Person
	connect.AssertEqual(t, person.Row.Email, "other@team.example")
	connect.AssertEqual(t, person.RemoveReasonId, SidecarTeamNotHere)
	connect.AssertEqual(t, person.RoleReasonId, SidecarTeamNotHere)
	people.OpenRemoval(testTeamPageOtherId)
	people.OpenRoleChange(testTeamPageOtherId)
	// the acts run in order: a person that closes was asked after the removal
	people.ClosePerson()
	testTeamPageUntil(t, "the person's page closed", func() bool { return people.GetSnapshot().Person == nil })
	if snapshot := people.GetSnapshot(); snapshot.Removal != nil || snapshot.RoleChange != nil {
		t.Fatal("a browser opened a removal, or the change of a role")
	}

	// and where something calls past the page, the source sends nothing either
	source := newSidecarTeamViewSource(nil, api)
	for _, err := range []error{
		func() error { _, err := source.planRemoval(t.Context(), testTeamPageOtherId); return err }(),
		func() error { _, err := source.removePerson(t.Context(), testTeamPageOtherId, "", false); return err }(),
		source.approve(t.Context(), &sidecarTeamAdmission{memberId: testTeamPageOtherId}),
		func() error {
			_, err := source.planRole(t.Context(), sidecarTeamRoleAsked{memberId: testTeamPageOtherId, role: SidecarTeamRoleAdmin})
			return err
		}(),
		func() error {
			_, err := source.changeRole(t.Context(), sidecarTeamRoleAsked{memberId: testTeamPageOtherId, role: SidecarTeamRoleAdmin}, "ab", false)
			return err
		}(),
		func() error {
			_, err := source.signChange(t.Context(), &sidecarTeamAccessProposal{id: "ab", digest: "cd"}, nil)
			return err
		}(),
		func() error {
			_, err := source.add(t.Context(), &sidecarTeamAsked{way: SidecarTeamWayInvite, email: "new@team.example", role: SidecarTeamRoleMember, expireDays: 7})
			return err
		}(),
	} {
		if err == nil {
			t.Fatal("a browser signed for the network, or invited a person whom it could not let in")
		}
	}
	connect.AssertEqual(t, server.posts(), []string{})
}

func TestSidecarTeamPageDropsSettingsAtARefusal(t *testing.T) {
	for _, status := range []int{401, 403} {
		server, api := newTestTeamPage(t)
		source := newSidecarTeamViewSource(nil, api)
		sub := source.listen(func() {})
		read := func() *sidecarTeamFacts { facts, _ := source.facts(); return facts }
		testTeamPageUntil(t, "the settings", func() bool { facts := read(); return facts != nil && facts.signInFacts.known })
		held := read()
		connect.AssertEqual(t, held.seatsPaid, int64(9))
		connect.AssertEqual(t, len(held.signInFacts.providers), 1)
		connect.AssertEqual(t, held.domainFacts.domains[0].records[0].Value, "dns-proof")

		server.refuse(status)
		source.refresh()
		testTeamPageUntil(t, "the settings left", func() bool { facts := read(); return facts == nil || !facts.keeping(held).signInFacts.known })
		if facts := read(); facts != nil {
			now := facts.keeping(held)
			if now.seatsKnown || now.domainFacts.whole || len(now.domainFacts.domains) != 0 {
				t.Fatalf("a %d left some of the settings: %+v", status, now)
			}
		}
		sub.Close()
	}
}

func TestSidecarTeamPageForgetsAnotherSignIn(t *testing.T) {
	_, api := newTestTeamPage(t)
	source := newSidecarTeamViewSource(nil, api)
	defer source.listen(func() {}).Close()
	read := func() *sidecarTeamFacts { facts, _ := source.facts(); return facts }
	testTeamPageUntil(t, "the settings", func() bool { facts := read(); return facts != nil && facts.signInFacts.known })
	api.SetByJwt(testTeamPageJwt(t, credentialTestOtherNetworkId, nil))
	// at once, before anything is read again
	if facts := read(); facts != nil && (facts.signInFacts.known || facts.seatsKnown || facts.domainFacts.whole) {
		t.Fatal("another sign-in sees the settings of the one before")
	}
	api.SetByJwt("")
	if facts := read(); facts != nil && (facts.networkId != "" || facts.signInFacts.known) {
		t.Fatal("a Team stayed after the sign-out")
	}
}

func TestSidecarTeamPageReadsForAPersonAlone(t *testing.T) {
	server, api := newTestTeamPage(t)
	team := newSidecarTeamViewSource(nil, api).team
	team.SetApi(api)
	networks, err := team.Networks()
	if err != nil || !strings.Contains(networks, `"network_name":"own"`) {
		t.Fatalf("a person's networks: %s, %v", networks, err)
	}
	for _, claims := range []gojwt.MapClaims{{"api_key_id": credentialTestKeyClientId}, {"guest_mode": true}} {
		api.SetByJwt(testTeamPageJwt(t, credentialTestNetworkId, claims))
		networks, err := team.Networks()
		if err != nil || strings.Contains(networks, "network_name") || strings.Contains(networks, `"ok":true`) {
			t.Fatalf("%v read a person's networks: %s, %v", claims, networks, err)
		}
	}
	connect.AssertEqual(t, server.posts(), []string{})
}

func TestSidecarTeamPageLeavesWithItsApi(t *testing.T) {
	_, api := newTestTeamPage(t)
	team := sidecarTeamOfPage(api)
	if sidecarTeamOfPage(api) != team {
		t.Fatal("two screens of a page read two Teams")
	}
	api.Close()
	testTeamPageUntil(t, "the Team left", func() bool {
		sidecarTeamsOfPage.stateLock.Lock()
		defer sidecarTeamsOfPage.stateLock.Unlock()
		return sidecarTeamsOfPage.teams[api] == nil
	})
}

// A key takes the role that the page's own device read from the policy, by the server's id of its tag, and still lets nobody
// in by itself; an id that isn't one changes nothing.
func TestSidecarTeamPageMakesAKeyWithARole(t *testing.T) {
	server, api := newTestTeamPage(t)
	server.switched = func(route string) ([]byte, error) {
		return []byte(`{"auth_key_id":"` + testTeamPageOtherId + `","auth_key":"ur-fixture-auth-key","expire_time":"2027-01-27T00:00:00Z"}`), nil
	}
	add := api.OpenSidecarTeamAddViewController()
	defer add.Close()
	add.Start()
	const tagId = "00112233445566778899aabbccddeeff"
	form := func() *SidecarTeamAddForm { return add.GetSnapshot().Form }
	testTeamPageUntil(t, "the ways", func() bool {
		if form() == nil {
			add.OpenForm(SidecarTeamWayAuthKey)
		}
		return form() != nil && form().CanSend && form().KeyRoleReasonId == ""
	})
	id := form().Id
	add.SetKeyTag(id, tagId, "Servers")
	testTeamPageUntil(t, "the role", func() bool { return form().KeyRole != nil && form().KeyRole.Name == "Servers" })
	add.SetKeyTag(id, "tag:servers", "Another")
	add.SetUses(id, 2)
	testTeamPageUntil(t, "the uses", func() bool { return form().Uses == 2 })
	connect.AssertEqual(t, form().KeyRole.Name, "Servers")
	add.Send(id)
	testTeamPageUntil(t, "the key", func() bool { return form().Secret != "" })
	server.stateLock.Lock()
	body := server.bodies["/network/auth-keys"]
	server.stateLock.Unlock()
	if !strings.Contains(body, `"tags":["`+tagId+`"]`) || strings.Contains(body, "pre_approved") {
		t.Errorf("the server was asked for %s", body)
	}
}

// The page's Worker is told whom the server lists and when that was asked, and nothing before it is known.
func TestSidecarTeamPageSaysWhomTheServerLists(t *testing.T) {
	_, api := newTestTeamPage(t)
	team := api.OpenSidecarTeamViewController()
	defer team.Close()
	connect.AssertEqual(t, team.ListedMembers(), "")
	before := time.Now().UnixMilli()
	team.Start()
	testTeamPageUntil(t, "the list", func() bool { return team.ListedMembers() != "" })
	listed := strings.Fields(team.ListedMembers())
	connect.AssertEqual(t, listed[1:], []string{credentialTestUserId, testTeamPageOtherId})
	if readMillis, err := strconv.ParseInt(listed[0], 10, 64); err != nil || readMillis < before || time.Now().UnixMilli() < readMillis {
		t.Errorf("read at %s, asked at %d", listed[0], before)
	}
	api.SetByJwt("")
	testTeamPageUntil(t, "nobody's list", func() bool { return team.ListedMembers() == "" })
}
