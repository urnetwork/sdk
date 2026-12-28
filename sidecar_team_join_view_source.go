//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_join_view_source.go -- the calls of joining a Team, each made once
// with the person's own sign-in.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/urnetwork/connect"
)

type sidecarTeamJoinApiSource struct {
	api *Api
}

// See sidecarTeamJoinSource.
func (self *sidecarTeamJoinApiSource) signIn(ctx context.Context) (*sidecarTeamJoinSignIn, error) {
	answer, err := connect.HttpGetWithRawFunction(
		ctx,
		self.api.getHttpGetRaw(),
		self.api.apiUrl+"/network/user",
		self.api.GetByJwt(),
		&GetNetworkUserResult{},
		connect.NewNoopApiCallback[*GetNetworkUserResult](),
	)
	switch {
	case err != nil:
		return nil, sidecarTeamJoinError(err, SidecarTeamErrorFailed)
	case answer == nil || answer.NetworkUser == nil:
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return sidecarTeamJoinSignInOf(answer.NetworkUser), nil
}

// See sidecarTeamJoinSource.
func (self *sidecarTeamJoinApiSource) networkId() string {
	networkId, _, _ := networkCredentialIdentity(self.api.GetByJwt())
	return networkId
}

// The addresses that user signs in with, the account's own first.
func sidecarTeamJoinSignInOf(user *NetworkUser) *sidecarTeamJoinSignIn {
	signIn := &sidecarTeamJoinSignIn{networkName: sidecarViewLine(user.NetworkName)}
	seen := map[string]bool{}
	add := func(address string) {
		// a phone number, or a wallet's address, is none an invitation is made for
		if address = sidecarViewLine(address); strings.Contains(address, "@") && !seen[address] {
			seen[address] = true
			signIn.addresses = append(signIn.addresses, address)
		}
	}
	add(user.UserAuth)
	if user.UserAuths != nil {
		for _, userAuth := range user.UserAuths.getAll() {
			add(userAuth.UserAuth)
		}
	}
	return signIn
}

// What a call that failed says. unknown is the id of one that no server answered.
func sidecarTeamJoinError(err error, unknown string) error {
	if errors.Is(err, ErrNetworkCredentialRequired) {
		return &sidecarTeamError{code: SidecarTeamErrorSignedOut}
	}
	var status *connect.HttpStatusError
	if !errors.As(err, &status) {
		return &sidecarTeamError{code: unknown}
	}
	refusal, _ := sidecarTeamStatusError(status)
	refusal.message = sidecarViewLine(refusal.message)
	return refusal
}

// Sends request to a route of the Team's and decodes its answer into result.
func (self *sidecarTeamJoinApiSource) post(
	ctx context.Context,
	send func(ctx context.Context, requestBody []byte) ([]byte, error),
	request any,
	result any,
) error {
	body, err := json.Marshal(request)
	if err != nil {
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	answer, err := send(ctx, body)
	if err != nil {
		// it may have been done
		return sidecarTeamJoinError(err, SidecarTeamErrorUnknown)
	}
	if json.Unmarshal(answer, result) != nil {
		return &sidecarTeamError{code: SidecarTeamErrorUnknown}
	}
	return nil
}

// A route's own refusal.
type sidecarTeamJoinRefusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (self *sidecarTeamJoinRefusal) err() error {
	code := self.Code
	if code == "" {
		// what SidecarTeam gives for a refusal with words alone
		code = "refused"
	}
	return &sidecarTeamError{code: code, message: sidecarViewLine(self.Message)}
}

// See sidecarTeamJoinSource.
func (self *sidecarTeamJoinApiSource) join(ctx context.Context, inviteBearer string) (*sidecarTeamJoined, error) {
	result := &struct {
		NetworkId      *Id                     `json:"network_id"`
		InvitedRole    string                  `json:"invited_role"`
		WaitingForSeat bool                    `json:"waiting_for_seat"`
		Error          *sidecarTeamJoinRefusal `json:"error"`
	}{}
	if err := self.post(ctx, self.api.teamInviteAccept, &struct {
		InviteBearer string `json:"invite_bearer"`
	}{InviteBearer: inviteBearer}, result); err != nil {
		return nil, err
	}
	switch {
	case result.Error != nil && result.NetworkId != nil:
		// the server names the Team to a person who is in it, and to nobody else
		return &sidecarTeamJoined{networkId: result.NetworkId.String(), wasMember: true}, result.Error.err()
	case result.Error != nil:
		return nil, result.Error.err()
	case result.NetworkId == nil:
		return nil, &sidecarTeamError{code: SidecarTeamErrorUnknown}
	}
	joined := &sidecarTeamJoined{networkId: result.NetworkId.String(), role: SidecarTeamRoleMember, waitingForSeat: result.WaitingForSeat}
	if sidecarTeamRoleKnown(result.InvitedRole) {
		joined.role = result.InvitedRole
	}
	return joined, nil
}

// See sidecarTeamJoinSource.
func (self *sidecarTeamJoinApiSource) open(ctx context.Context, networkId string) (*sidecarTeamSecret, error) {
	id, err := ParseId(networkId)
	if err != nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	result := &struct {
		ByJwt string                  `json:"by_jwt"`
		Error *sidecarTeamJoinRefusal `json:"error"`
	}{}
	if err := self.post(ctx, self.api.teamNetworkSwitch, &struct {
		NetworkId string `json:"network_id"`
	}{NetworkId: networkId}, result); err != nil {
		return nil, err
	}
	if result.Error != nil {
		return nil, result.Error.err()
	}
	// a sign-in of another network is none
	if signedIn, ok := credentialNetworkId(result.ByJwt); !ok || !isNetworkCredential(result.ByJwt) || signedIn != connect.Id(id.id) {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return newSidecarTeamSecret([]byte(result.ByJwt)), nil
}

// The link that opens an app on joining with invite, which is a secret as the
// invitation is. The invitation is behind the "#", which no browser sends, and
// its own "#" is %23 there. invite itself where the network has no such link.
func (self *Api) teamInviteLink(invite string) string {
	if invite == "" || self.linkHostName == "" {
		return invite
	}
	return "https://" + self.linkHostName + "/c#" + strings.Replace(invite, "#", "%23", 1)
}
