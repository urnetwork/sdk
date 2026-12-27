//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_page_requests.go -- the requests that change who is in a Team, or has access to it, on ur.io. The server takes them from
// the person's own sign-in alone, which stays in the page: the page makes them here by their names (SidecarPageNetwork),
// after the person's key said yes (sidecar's RemoveMember, SuspendMember, SignMemberAct and MakeMemberInvite). All but the
// invite carry what this device signed about it, without which that sign-in does nothing. Nobody signed what it answers. A
// "denied" that isn't true leaves the person to the signature that follows, which is what every device goes by, and a
// bearer that isn't one makes no invite.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The names of the requests in the frame's closed list (networkAsks in sidecar.ur.io's loader.js).
const (
	sidecarPageNetworkTeamInvite  = "team_invite"
	sidecarPageNetworkTeamRemove  = "team_remove"
	sidecarPageNetworkTeamSuspend = "team_suspend"
	sidecarPageNetworkTeamRestore = "team_restore"
	// another person's device, a proxy or one of the Team's servers
	sidecarPageNetworkTeamClientRemove = "team_client_remove"
	sidecarPageNetworkTeamKey          = "team_key"
	sidecarPageNetworkTeamKeyEnd       = "team_key_end"
)

const (
	sidecarTeamPageRemoveTimeout = 30 * time.Second
	// until the person signed in again, which the server asks for an invite where their sign-in is old and the page asks
	// of them before it sends it once more (owner decision 1356)
	sidecarTeamPageInviteTimeout = 10 * time.Minute
	// the unsigned removals that a refusal names, at most
	sidecarTeamPageUnsignedCount = 32
)

// Has the page send the request name, and reads into result what it says that the server answered. An error wraps
// sidecar.ErrMemberAnswerUnknown where the request may have been done; any other says that it wasn't.
func (self *sidecarTeamAccessPageSource) askServer(ctx context.Context, name string, timeout time.Duration, request any, result any) error {
	network := self.owner.pageNetwork()
	if network == nil {
		return &sidecarTeamError{code: SidecarTeamErrorUnavailable}
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	askCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	status, reply, err := network.Ask(askCtx, name, body)
	switch {
	case errors.Is(err, ErrSidecarPageNetworkUnsent):
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	case err != nil:
		return fmt.Errorf("%w: %w", sidecar.ErrMemberAnswerUnknown, err)
	case http.StatusBadRequest <= status && status < http.StatusInternalServerError, status == http.StatusServiceUnavailable:
		refusal, _ := sidecarTeamStatusError(&connect.HttpStatusError{StatusCode: status, Body: reply})
		// the server's words cross a page that nobody checks: the app's own say it
		refusal.message = ""
		return refusal
	case status != http.StatusOK:
		return fmt.Errorf("%w: status %d", sidecar.ErrMemberAnswerUnknown, status)
	}
	if err := json.Unmarshal(reply, result); err != nil {
		return fmt.Errorf("%w: the answer did not parse", sidecar.ErrMemberAnswerUnknown)
	}
	return nil
}

// The refusal of a route that answers 200 with an error in it: nothing was done.
func sidecarTeamPageRouteError(refused *sidecarTeamRouteError) error {
	switch code := sidecarTeamStatementCodes[refused.Code]; code {
	case "":
	case SidecarTeamErrorUnknown:
		return fmt.Errorf("%w: the statement was used before", sidecar.ErrMemberAnswerUnknown)
	default:
		return &sidecarTeamError{code: code}
	}
	switch refused.Code {
	case "":
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	case SidecarTeamErrorRole, SidecarTeamErrorUpgrade, SidecarTeamErrorLimited, SidecarTeamErrorUnavailable, SidecarTeamErrorSignInAgain, SidecarTeamErrorLastOwner:
		return &sidecarTeamError{code: refused.Code}
	case SidecarTeamErrorAdminsUnsigned, SidecarTeamErrorTooFewAdmins, SidecarTeamErrorLogUnread:
		// a removal that waits: ending the access in its place asks the person anew, as each of those removals does
		waits := &sidecarTeamError{code: refused.Code, canSuspend: refused.CanSuspend}
		for _, memberId := range refused.UnsignedMemberIds[:min(len(refused.UnsignedMemberIds), sidecarTeamPageUnsignedCount)] {
			if memberId != nil {
				waits.unsignedMemberIds = append(waits.unsignedMemberIds, memberId.String())
			}
		}
		return waits
	}
	return &sidecarTeamError{code: SidecarTeamErrorFailed}
}

// What the server ended with the person's access, as the page says.
type sidecarTeamPageDenial struct {
	DeactivatedClientCount int64                  `json:"deactivated_client_count,omitempty"`
	RevokedAuthKeyCount    int64                  `json:"revoked_auth_key_count,omitempty"`
	DeletedApiKeyCount     int64                  `json:"deleted_api_key_count,omitempty"`
	BundleStillAdmits      bool                   `json:"bundle_still_admits,omitempty"`
	Error                  *sidecarTeamRouteError `json:"error,omitempty"`
}

// A request about a person, with what this device signed about it.
type sidecarTeamPagePersonAsk struct {
	MemberId  string `json:"member_id"`
	Statement []byte `json:"statement"`
}

// Has the server deny the person. nil where they have no access any more, also where they had none before.
func (self *sidecarTeamAccessPageSource) denyPerson(ctx context.Context, memberId string, statement []byte) (*sidecarTeamPageDenial, error) {
	denial := &sidecarTeamPageDenial{}
	if err := self.askServer(ctx, sidecarPageNetworkTeamRemove, sidecarTeamPageRemoveTimeout,
		&sidecarTeamPagePersonAsk{MemberId: memberId, Statement: statement}, denial); err != nil {
		return nil, err
	}
	if denial.Error != nil && strings.TrimSpace(denial.Error.Message) != sidecarTeamNoSuchMemberMessage {
		return nil, sidecarTeamPageRouteError(denial.Error)
	}
	return denial, nil
}

// Has the server end the person's access, or give it back. nil where it is so now, also where it was before.
func (self *sidecarTeamAccessPageSource) setPersonSuspended(ctx context.Context, memberId string, suspends bool, statement []byte) error {
	name := sidecarPageNetworkTeamRestore
	if suspends {
		name = sidecarPageNetworkTeamSuspend
	}
	answer := &struct {
		Suspended bool                   `json:"suspended"`
		Error     *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	if err := self.askServer(ctx, name, sidecarTeamPageRemoveTimeout, &sidecarTeamPagePersonAsk{MemberId: memberId, Statement: statement}, answer); err != nil {
		return err
	}
	switch {
	case answer.Error != nil:
		return sidecarTeamPageRouteError(answer.Error)
	case answer.Suspended != suspends:
		return fmt.Errorf("%w: it says the other", sidecar.ErrMemberAnswerUnknown)
	}
	return nil
}

// Has the server end a device of the network that isn't this person's own. nil where it is gone, also where it was before.
func (self *sidecarTeamAccessPageSource) endClient(ctx context.Context, clientId string, statement []byte) error {
	answer := &struct {
		Error *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	if err := self.askServer(ctx, sidecarPageNetworkTeamClientRemove, sidecarTeamPageRemoveTimeout, &struct {
		ClientId  string `json:"client_id"`
		Statement []byte `json:"statement"`
	}{ClientId: clientId, Statement: statement}, answer); err != nil {
		return err
	}
	if answer.Error == nil || answer.Error.Code == "" {
		// a refusal without a code is a client that the network no longer has
		return nil
	}
	return sidecarTeamPageRouteError(answer.Error)
}

// Has the server make the invite: its bearer, and when it ends.
func (self *sidecarTeamAccessPageSource) requestInvite(ctx context.Context, ask *sidecar.MemberInviteAsk) (string, time.Time, error) {
	made := &struct {
		InviteBearer string                 `json:"invite_bearer,omitempty"`
		ExpireTime   *time.Time             `json:"expire_time,omitempty"`
		Error        *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	if err := self.askServer(ctx, sidecarPageNetworkTeamInvite, sidecarTeamPageInviteTimeout, &struct {
		Email      string `json:"email"`
		Role       string `json:"role"`
		ExpireDays int    `json:"expire_days"`
	}{Email: ask.Email, Role: sidecarMailRoleWord(ask.Role), ExpireDays: ask.ExpireDays}, made); err != nil {
		return "", time.Time{}, err
	}
	if made.Error != nil {
		return "", time.Time{}, sidecarTeamPageRouteError(made.Error)
	}
	// never later than the person agreed to
	expireAt := time.Now().Add(time.Duration(ask.ExpireDays) * 24 * time.Hour)
	if made.ExpireTime != nil && made.ExpireTime.Before(expireAt) {
		expireAt = *made.ExpireTime
	}
	return made.InviteBearer, expireAt, nil
}

// Has the server make the auth key of ask, whose devices wait for a person's yes until this device signed what lets them in: the
// name goes to no server.
func (self *sidecarTeamAccessPageSource) requestAuthKey(ctx context.Context, ask *sidecar.AuthKeyAsk) (*sidecar.AuthKeyMinted, error) {
	made := &struct {
		AuthKeyId  *Id                    `json:"auth_key_id,omitempty"`
		AuthKey    string                 `json:"auth_key,omitempty"`
		ExpireTime *time.Time             `json:"expire_time,omitempty"`
		Error      *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	if err := self.askServer(ctx, sidecarPageNetworkTeamKey, sidecarTeamPageInviteTimeout, &struct {
		Tag        string `json:"tag"`
		MaxUses    int    `json:"max_uses"`
		ExpireDays int    `json:"expire_days"`
	}{Tag: hex.EncodeToString(ask.TagId.Bytes()), MaxUses: ask.MaxUses, ExpireDays: ask.ExpireDays}, made); err != nil {
		return nil, err
	}
	if made.Error != nil {
		return nil, sidecarTeamPageRouteError(made.Error)
	}
	if made.AuthKeyId == nil || made.AuthKey == "" {
		return nil, fmt.Errorf("%w: it names no key", sidecar.ErrMemberAnswerUnknown)
	}
	minted := &sidecar.AuthKeyMinted{AuthKeyId: sidecar.Id(made.AuthKeyId.toConnectId()), AuthKey: made.AuthKey}
	if made.ExpireTime != nil {
		minted.NotAfter = *made.ExpireTime
	}
	return minted, nil
}

// Ends, by this device's signature, that an auth key lets devices in without a question. nil where it had ended already.
func (self *sidecarTeamAccessPageSource) endLettingIn(ctx context.Context, delegationId []byte) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	_, err = core.SignDelegationRevoke(ctx, delegationId, false, 0, time.Time{}, sidecar.SidecarActConfirmed, self.presence(ctx))
	if err == nil || errors.Is(err, sidecar.ErrSidecarActPending) || errors.Is(err, sidecar.ErrAgentPlanNothing) {
		return nil
	}
	return sidecarTeamPageError(err, sidecarTeamSignError)
}

// Has the server end a key that nobody was given.
func (self *sidecarTeamAccessPageSource) endAuthKey(ctx context.Context, authKeyId sidecar.Id) error {
	ended := &struct {
		Error *sidecarTeamRouteError `json:"error,omitempty"`
	}{}
	if err := self.askServer(ctx, sidecarPageNetworkTeamKeyEnd, sidecarTeamPageRemoveTimeout, &struct {
		AuthKeyId string `json:"auth_key_id"`
	}{AuthKeyId: connect.Id(authKeyId).String()}, ended); err != nil {
		return err
	}
	if ended.Error != nil {
		return sidecarTeamPageRouteError(ended.Error)
	}
	return nil
}

// What the core says of an invite or a removal, by the page's ids, nil for no error.
func sidecarTeamPagePersonError(err error) *sidecarTeamError {
	var refusal *sidecarTeamError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errSidecarViewLeft):
		return &sidecarTeamError{code: SidecarTeamErrorSignedOut}
	case errors.Is(err, sidecar.ErrMemberRemovalOwed):
		return &sidecarTeamError{code: SidecarTeamErrorSignatureOwed}
	case errors.Is(err, sidecar.ErrMemberAnswerUnknown):
		return &sidecarTeamError{code: SidecarTeamErrorUnknown}
	case errors.As(err, &refusal):
		return refusal
	case errors.Is(err, sidecar.ErrMemberPlanChanged), errors.Is(err, sidecar.ErrMemberPlanNoMember):
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case errors.Is(err, sidecar.ErrMemberInviteMalformed):
		return &sidecarTeamError{code: sidecarTeamViewRequest}
	}
	return sidecarTeamErrorOf(sidecarTeamPageError(err, sidecarTeamSignError))
}
