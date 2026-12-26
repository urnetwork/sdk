//go:build !ios_extension

package sdk

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

// Answers GET /account/removal-teams, or as a server from before the route.
type testingAccountDeletionTeams struct {
	stateLock sync.Mutex
	body      string
	status    int
	// answers to refuse before one is given
	failing     int
	credentials []string
}

func (self *testingAccountDeletionTeams) answer(byJwt string) ([]byte, error) {
	if self == nil {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "Not Found"}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.credentials = append(self.credentials, byJwt)
	if 0 < self.failing {
		self.failing -= 1
		return nil, &connect.HttpStatusError{StatusCode: http.StatusBadGateway, Status: "Bad Gateway"}
	}
	if self.status != 0 {
		return nil, &connect.HttpStatusError{StatusCode: self.status, Status: http.StatusText(self.status)}
	}
	return []byte(self.body), nil
}

func testingAccountDeletionTeam(code string, more string) string {
	return fmt.Sprintf(`{"network_id":%q,"network_name":"acme","code":%q%s}`, credentialTestOtherNetworkId, code, more)
}

func testingAccountDeletionTeamsShown(snapshot *AccountDeletionSnapshot) string {
	shown := []string{}
	for _, team := range snapshot.Teams.getAll() {
		shown = append(shown, fmt.Sprintf("%s %s %d", team.Name, team.ReasonId, team.RemovalCount))
	}
	if snapshot.TeamsUnread {
		shown = append(shown, "unread")
	}
	return strings.Join(shown, ", ")
}

// Whoever deletes their account is told, before the confirmation, of each Team that still needs their signature and what
// they can do first; of none when no Team does or the server is from before the route; and that it isn't known where it
// couldn't be read twice.
func TestAccountDeletionTellsOfTheTeamsLeftShort(t *testing.T) {
	unsigned := testingAccountDeletionTeam("admins_unsigned", `,"unsigned_member_ids":["`+credentialTestUserId+`","`+credentialTestNetworkId+`"]`)
	for _, test := range []struct {
		name  string
		teams *testingAccountDeletionTeams
		want  string
		asked int
	}{
		{"a server from before the route", nil, "", 0},
		{"no Team", &testingAccountDeletionTeams{body: `{"teams":[]}`}, "", 1},
		{"removals to sign, and too few", &testingAccountDeletionTeams{body: `{"teams":[` + unsigned + `,` + testingAccountDeletionTeam("too_few_admins", "") + `]}`},
			"acme admins_unsigned 2, acme too_few_admins 0", 1},
		{"a log that didn't read", &testingAccountDeletionTeams{body: `{"teams":[` + testingAccountDeletionTeam("log_unread", "") + `]}`}, "acme log_unread 0", 1},
		{"a reason from a newer server", &testingAccountDeletionTeams{body: `{"teams":[` + testingAccountDeletionTeam("another", "") + `]}`}, "acme log_unread 0", 1},
		{"the second answer", &testingAccountDeletionTeams{body: `{"teams":[` + unsigned + `]}`, failing: 1}, "acme admins_unsigned 2", 2},
		{"no answer", &testingAccountDeletionTeams{status: http.StatusBadGateway}, "unread", 2},
		{"an answer without them", &testingAccountDeletionTeams{body: `{}`}, "unread", 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newTestingAccountDeletion(t, &testingAccountDeletionServer{detailsBody: testingAccountDeletionDetails(), teams: test.teams}, testingAccountDeletionNetworkJwt)
			if snapshot := fixture.vc.GetSnapshot(); !snapshot.Checking || snapshot.Teams.Len() != 0 || snapshot.TeamsUnread {
				t.Fatalf("before the check: %+v", snapshot)
			}
			fixture.vc.Start()
			fixture.waitCheckEnded(t)
			snapshot := fixture.vc.GetSnapshot()
			connect.AssertEqual(t, testingAccountDeletionTeamsShown(snapshot), test.want)
			// none of it holds up the deletion
			connect.AssertEqual(t, snapshot.Checking || snapshot.CheckFailed, false)
			if test.teams != nil {
				connect.AssertEqual(t, len(test.teams.credentials), test.asked)
			}
		})
	}
}

// A Team's sign-in can't ask of the account's subscriptions and still tells of the Team. An answer read before stays while
// a later check doesn't answer, and signing in as somebody else takes it away.
func TestAccountDeletionTellsATeamSignIn(t *testing.T) {
	teams := &testingAccountDeletionTeams{body: `{"teams":[` + testingAccountDeletionTeam("too_few_admins", "") + `]}`}
	byJwt := credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": credentialTestKeyClientId,
	})
	fixture := newTestingAccountDeletion(t, &testingAccountDeletionServer{teams: teams}, byJwt)
	fixture.vc.Start()
	fixture.waitCheckEnded(t)
	snapshot := fixture.vc.GetSnapshot()
	connect.AssertEqual(t, testingAccountDeletionTeamsShown(snapshot), "acme too_few_admins 0")
	connect.AssertEqual(t, snapshot.CheckFailed, true)
	connect.AssertEqual(t, teams.credentials, []string{byJwt})

	teams.stateLock.Lock()
	teams.status = http.StatusBadGateway
	teams.stateLock.Unlock()
	fixture.vc.Refresh()
	fixture.waitCheckEnded(t)
	connect.AssertEqual(t, testingAccountDeletionTeamsShown(fixture.vc.GetSnapshot()), "acme too_few_admins 0")

	fixture.vc.api.SetByJwt(credentialTestNetworkJwt(t, credentialTestOtherNetworkId))
	connect.AssertEqual(t, testingAccountDeletionTeamsShown(fixture.vc.GetSnapshot()), "unread")
}
