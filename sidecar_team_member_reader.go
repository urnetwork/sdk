//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The current signed config supplying a page's role evidence.
type teamMemberReadConfig interface {
	NetworkId() sidecar.Id
	MemberRole(sidecar.Id) (bridge.MemberRole, bool)
	Current() bool
}

// The API, owner and signed member scope of a single directory request.
type sidecarTeamMemberRead struct {
	team           *SidecarTeam
	local          *sidecar.Sidecar
	config         teamMemberReadConfig
	credential     *sidecarTeamCredential
	session        *apiTeamMemberSession
	deviceEpoch    uint64
	getEpoch       uint64
	getOwner       *deviceAuthPublicationGate
	clientStrategy *connect.ClientStrategy
}

// MembersForMemberWithApi reads one page on the opening member's API and local verified enrollment.
func (self *SidecarTeam) MembersForMemberWithApi(api *Api, expectedMemberId string, requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			After *Id `json:"after,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		expected, err := ParseId(expectedMemberId)
		if err != nil || expected.id == ([16]byte{}) {
			return teamMemberReadRefuse(sidecarTeamRequestRefusal("a member-bound call needs a valid expected member id"))
		}
		if api == nil {
			return teamMemberReadRefuse(&sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: ErrNetworkCredentialRequired.Error()})
		}
		if api.ctx == nil || api.ctx.Err() != nil || self.ctx.Err() != nil {
			return teamMemberReadRefuse(teamMemberReadClosed())
		}
		ctx, cancel := self.memberReadContext(api)
		defer cancel()
		read, refusal := self.captureMemberRead(ctx, api, expected)
		if refusal != nil {
			return teamMemberReadRefuse(refusal)
		}
		after := ""
		if request.After != nil {
			after = request.After.String()
		}
		return read.page(ctx, after)
	})
}

// Binds the request timeout to both the Team and the API lifetimes.
func (self *SidecarTeam) memberReadContext(api *Api) (context.Context, context.CancelFunc) {
	ctx, cancel := self.callCtx()
	stop := context.AfterFunc(api.ctx, cancel)
	if api.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() {
		stop()
		cancel()
	}
}

// Captures the opening local SDK owner, the supplied API and the expected member's verified config.
func (self *SidecarTeam) captureMemberRead(ctx context.Context, api *Api, expected *Id) (*sidecarTeamMemberRead, *sidecarTeamRefusal) {
	owner := self.owner
	if owner == nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the local member configuration is unavailable"}
	}
	if !owner.stateLock.TryLock() {
		return nil, teamMemberReadChanged()
	}
	local, closed := owner.local, owner.closed
	owner.stateLock.Unlock()
	if closed {
		return nil, teamMemberReadClosed()
	}
	if local == nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the local member configuration is unavailable"}
	}

	read := &sidecarTeamMemberRead{team: self, local: local}
	if !read.captureApi(api) {
		if api.ctx.Err() != nil {
			return nil, teamMemberReadClosed()
		}
		return nil, teamMemberReadChanged()
	}
	if !isNetworkCredential(read.session.target.byJwt) {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeCredential, Message: ErrNetworkCredentialRequired.Error()}
	}
	credential := sidecarTeamCredentialOf(read.session.target.byJwt)
	if credential.memberId == nil || credential.memberId.Cmp(expected) != 0 {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeWrongMember, Message: "the api's network credential does not match the expected member"}
	}
	networkId := local.NetworkId()
	if networkId == nil || credential.networkId == nil || sidecar.Id(credential.networkId.id) != *networkId {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeWrongNetwork, Message: "the api's network credential does not match the sidecar's network"}
	}
	config, err := local.CaptureMemberTeamScope(ctx, sidecar.Id(expected.id))
	if api.ctx.Err() != nil || self.ctx.Err() != nil {
		return nil, teamMemberReadClosed()
	}
	if err != nil || config.NetworkId() != *networkId {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the local member configuration is unavailable"}
	}
	read.credential, read.config = credential, config
	return read, nil
}

// Captures the epochs and existing session under the API's credential and GET publication interlock.
func (self *sidecarTeamMemberRead) captureApi(api *Api) bool {
	if !api.authMutationLock.TryLock() {
		return false
	}
	defer api.authMutationLock.Unlock()
	if api.ctx.Err() != nil {
		return false
	}
	self.session = api.captureTeamMemberSession()
	api.mutex.Lock()
	defer api.mutex.Unlock()
	self.deviceEpoch, self.getEpoch, self.getOwner = api.deviceAuthGeneration, api.httpGetRawGeneration, api.httpGetRawOwner
	self.clientStrategy = api.clientStrategy
	return api.ctx.Err() == nil
}

// Checks the scope at dispatch and publication without waiting on a busy credential or owner.
func (self *sidecarTeamMemberRead) refusal(ctx context.Context, ended *networkCredentialEndStamp) *sidecarTeamRefusal {
	api := self.session.api
	if api.ctx.Err() != nil || self.team.ctx.Err() != nil {
		return teamMemberReadClosed()
	}
	if !api.authMutationLock.TryLock() {
		return teamMemberReadChanged()
	}
	defer api.authMutationLock.Unlock()
	if !api.mutex.TryLock() {
		return teamMemberReadChanged()
	}
	defer api.mutex.Unlock()
	return self.refusalWithApiLock(ctx, ended)
}

// Checks the original API binding or its exact post-rejection state with both API locks held.
func (self *sidecarTeamMemberRead) refusalWithApiLock(ctx context.Context, ended *networkCredentialEndStamp) *sidecarTeamRefusal {
	api := self.session.api
	if api.ctx.Err() != nil || self.team.ctx.Err() != nil {
		return teamMemberReadClosed()
	}
	if ctx.Err() != nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the team request ended"}
	}
	owner := self.team.owner
	if !owner.stateLock.TryLock() {
		return teamMemberReadChanged()
	}
	defer owner.stateLock.Unlock()
	if owner.closed {
		return teamMemberReadClosed()
	}
	if owner.local != self.local || owner.team != self.team || api.httpGetRawOwner != self.getOwner {
		return teamMemberReadChanged()
	}
	target := self.session.target
	if ended == nil {
		if api.networkByJwt != target.byJwt || api.networkByJwtStore != target.store || api.networkByJwtGeneration != target.generation ||
			api.deviceAuthGeneration != self.deviceEpoch || api.httpGetRawGeneration != self.getEpoch {
			return teamMemberReadChanged()
		}
	} else if api.networkByJwt != "" || api.networkByJwtStore != nil || api.networkByJwtRejected != target.byJwt ||
		api.networkByJwtGeneration != ended.network || api.deviceAuthGeneration != ended.device || api.httpGetRawGeneration != ended.get {
		return teamMemberReadChanged()
	}
	if !self.config.Current() {
		return teamMemberReadChanged()
	}
	if api.ctx.Err() != nil || self.team.ctx.Err() != nil {
		return teamMemberReadClosed()
	}
	if ctx.Err() != nil {
		return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the team request ended"}
	}
	return nil
}

// A dispatch refusal is local, without an HTTP verdict or provider text.
type teamMemberDispatchRefusal struct {
	refusal *sidecarTeamRefusal
}

// Error supplies the bounded local refusal.
func (self *teamMemberDispatchRefusal) Error() string {
	return self.refusal.Message
}

// Rechecks the binding in the per-call GET after the normal client-info lookup has finished.
func (self *sidecarTeamMemberRead) guardedSession() *apiTeamMemberSession {
	session := *self.session
	get := session.httpGetRaw
	if get == nil {
		get = func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
			return connect.HttpGetWithStrategyRaw(ctx, self.clientStrategy, requestUrl, byJwt)
		}
	}
	session.httpGetRaw = func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if refusal := self.refusal(ctx, nil); refusal != nil {
			return nil, &teamMemberDispatchRefusal{refusal: refusal}
		}
		return get(ctx, requestUrl, byJwt)
	}
	return &session
}

// Reads a single page and checks the same scope after its reply has been rendered.
func (self *sidecarTeamMemberRead) page(ctx context.Context, after string) (string, error) {
	if refusal := self.refusal(ctx, nil); refusal != nil {
		return teamMemberReadRefuse(refusal)
	}
	api := self.session.api
	response, err := api.teamMembersFor(ctx, after, self.guardedSession())
	if ConfirmedClientRefreshRejection(err) {
		return self.reject(ctx, confirmedRejectionCause(err))
	}
	var guarded *teamMemberDispatchRefusal
	if errors.As(err, &guarded) {
		return teamMemberReadRefuse(guarded.refusal)
	}
	if err != nil {
		return self.publish(ctx, &sidecarTeamMembersAnswer{sidecarTeamRefusal: *sidecarTeamMemberRouteRefusal(err)}, nil)
	}
	page := &sidecarTeamMembersPage{}
	if json.Unmarshal(response, page) != nil {
		return self.publish(ctx, &sidecarTeamMembersAnswer{sidecarTeamRefusal: sidecarTeamRefusal{
			Code: sidecarTeamCodeError, Message: "the answer did not parse",
		}}, nil)
	}
	decoded, err := json.Marshal(page)
	if err != nil || bytes.Contains(decoded, []byte(self.session.target.byJwt)) {
		return self.publish(ctx, &sidecarTeamMembersAnswer{sidecarTeamRefusal: sidecarTeamRefusal{
			Code: sidecarTeamCodeError, Message: "the team route returned an invalid answer",
		}}, nil)
	}
	answer := &sidecarTeamMembersAnswer{sidecarTeamRefusal: sidecarTeamRefusal{Ok: true}, More: page.More}
	for _, member := range page.Members {
		if row := sidecarTeamMemberOf(member, self.credential.memberId, self.signedRole); row != nil {
			answer.Members = append(answer.Members, row)
		}
	}
	return self.publish(ctx, answer, nil)
}

// The row's role in the original signed config, if this SDK knows it.
func (self *sidecarTeamMemberRead) signedRole(memberId sidecar.Id) (string, bool) {
	role, known := self.config.MemberRole(memberId)
	word := sidecarMailRoleWord(role)
	return word, known && sidecarTeamRoleValid(word)
}

// Applies the stock confirmed rejection to precisely the captured credential and GET installation.
func (self *sidecarTeamMemberRead) reject(ctx context.Context, cause string) (string, error) {
	stamp, ended := self.session.api.endNetworkCredentialWithCheck(self.session.target, cause, false, func() bool {
		return self.refusalWithApiLock(ctx, nil) == nil
	})
	if !ended {
		if refusal := self.refusal(ctx, nil); refusal != nil {
			return teamMemberReadRefuse(refusal)
		}
		return teamMemberReadRefuse(teamMemberReadChanged())
	}
	return self.publish(ctx, &sidecarTeamMembersAnswer{sidecarTeamRefusal: sidecarTeamRefusal{
		Code: sidecarTeamCodeSignedOut, Message: "the server rejected the team's sign-in",
	}}, &stamp)
}

// Checks the scope at the point where an encoded reply can leave this read.
func (self *sidecarTeamMemberRead) publish(ctx context.Context, answer *sidecarTeamMembersAnswer, ended *networkCredentialEndStamp) (string, error) {
	encoded, err := sidecarTeamJson(answer)
	if err != nil {
		return "", err
	}
	if refusal := self.refusal(ctx, ended); refusal != nil {
		return teamMemberReadRefuse(refusal)
	}
	return encoded, nil
}

// Encodes a refusal without scheduling an aggregate refresh.
func teamMemberReadRefuse(refusal *sidecarTeamRefusal) (string, error) {
	return sidecarTeamJson(&sidecarTeamMembersAnswer{sidecarTeamRefusal: *refusal})
}

// The Team, Sidecar owner or API has closed.
func teamMemberReadClosed() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeClosed, Message: "the team reader closed"}
}

// The original request scope no longer owns the result.
func teamMemberReadChanged() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeSessionChanged, Message: "the team's sign-in changed during the request"}
}
