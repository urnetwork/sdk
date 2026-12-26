//go:build !ios_extension && !sidecar_page

package sdk

// account_deletion_teams.go -- what the delete-account sheet says of the person's Teams (owner decision 1446). Where the
// person is an Owner or Admin whose signature a Team still needs, and they go without giving it, the Team can't change its
// admins any more. So the sheet names each such Team before the delete button, with what the person can do first, and
// opens the Team's removals for it. The deletion is not held up: api doesn't refuse it.
//
// GET /account/removal-teams answers it for the account's own sign-in, and for a Team's sign-in of that Team alone.

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/urnetwork/connect"
)

// A Team that the person's deletion would leave with too few admins (AccountDeletionSnapshot.Teams).
type AccountDeletionTeam struct {
	NetworkId string `json:"network_id"`
	// written by a person: shown as it is, never as this app's own words
	Name string `json:"name"`
	// what the person can do before they go, of the SidecarTeamError* values: AdminsUnsigned, sign the removals that wait;
	// TooFewAdmins, make somebody else an Owner or Admin; LogUnread, nothing is known of this Team now, so ask again
	ReasonId string `json:"reason_id"`
	// with AdminsUnsigned, how many removals wait
	RemovalCount int64 `json:"removal_count"`
}

type AccountDeletionTeamList struct {
	exportedList[*AccountDeletionTeam]
}

func NewAccountDeletionTeamList() *AccountDeletionTeamList {
	return &AccountDeletionTeamList{
		exportedList: *newExportedList[*AccountDeletionTeam](),
	}
}

// The person's Teams as one check read them. Immutable.
type accountDeletionTeams struct {
	teams []*AccountDeletionTeam
	// they were read: what is not known doesn't replace what was
	known bool
}

// Asks once more where the first answer didn't come, as checkStorage.
func (self *AccountDeletionViewController) checkTeams() accountDeletionTeams {
	if self.api == nil || self.ctx.Err() != nil {
		return accountDeletionTeams{}
	}
	target, current := self.api.currentNetworkTarget(self.target)
	if !current || strings.HasPrefix(target.byJwt, apiKeyPrefix) {
		return accountDeletionTeams{}
	}
	for range 2 {
		if teams, err := self.readTeams(target); err == nil {
			return accountDeletionTeams{teams: teams, known: true}
		}
	}
	return accountDeletionTeams{}
}

func (self *AccountDeletionViewController) readTeams(target networkRenewalTarget) ([]*AccountDeletionTeam, error) {
	ctx, cancel := self.requestContext(self.settings.TeamsTimeout)
	defer cancel()
	body, err := self.api.getHttpGetRawWithAdmission(self.api.admitDeletion(target), target.generation)(
		ctx, fmt.Sprintf("%s/account/removal-teams", self.api.apiUrl), target.byJwt,
	)
	var status *connect.HttpStatusError
	switch {
	case errors.As(err, &status) && status.StatusCode == http.StatusNotFound:
		// a server from before the route
		return nil, nil
	case err != nil:
		return nil, err
	}
	return accountDeletionTeamsOf(body)
}

func accountDeletionTeamsOf(body []byte) ([]*AccountDeletionTeam, error) {
	answer := struct {
		Teams *[]struct {
			NetworkId         *Id    `json:"network_id"`
			NetworkName       string `json:"network_name"`
			Code              string `json:"code"`
			UnsignedMemberIds []*Id  `json:"unsigned_member_ids"`
		} `json:"teams"`
	}{}
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, err
	}
	if answer.Teams == nil {
		return nil, errors.New("an answer without the person's Teams")
	}
	teams := []*AccountDeletionTeam{}
	for _, read := range *answer.Teams {
		if read.NetworkId == nil {
			return nil, errors.New("a Team without its id")
		}
		team := &AccountDeletionTeam{NetworkId: read.NetworkId.String(), Name: read.NetworkName, ReasonId: read.Code}
		switch read.Code {
		case SidecarTeamErrorAdminsUnsigned:
			team.RemovalCount = int64(len(read.UnsignedMemberIds))
		case SidecarTeamErrorTooFewAdmins:
		default:
			// a reason this app doesn't know: that something waits there is still said
			team.ReasonId = SidecarTeamErrorLogUnread
		}
		teams = append(teams, team)
	}
	return teams, nil
}

func (self accountDeletionTeams) list() *AccountDeletionTeamList {
	list := NewAccountDeletionTeamList()
	for _, team := range self.teams {
		copied := *team
		list.Add(&copied)
	}
	return list
}
