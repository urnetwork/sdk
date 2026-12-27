//go:build !ios_extension && !sidecar_http && !js

// The Team People page's member-bound read (AN-86 of the Android needs; android-ui-account-team's TM1), on an Api the
// caller passes rather than the one SetApi set, for the member the app expects, under this Sidecar's own verified
// enrollment (the core's CaptureMemberTeamScope):
//
//	MembersForMemberWithApi(api, expectedMemberId, json)   {"after"}: a page of the team's people as Members answers it,
//	                          {"ok", "members", "more"} or {"ok": false, "code", "message"}, each role the signed one
//	                          where the captured config signs it, and me on the expected member's own row alone
//
// Before anything is sent it captures the Api's network credential with its generation and backing LocalState (that
// store's observation of the credential and its sign-in epochs), the Api's installed GET and that installation's epoch,
// and this Sidecar's core, and refuses (credential, wrong_member, wrong_network) unless the credential names the
// expected member in this Sidecar's network. It then captures the core's scope for that member, which the call's
// deadline lets wait for a write in flight on the same keychain; closing the Api, the Team, the Sidecar or the backing
// store ends that wait. The GET carries the captured credential over the captured transport, and the whole capture is
// checked again, taking no busy lock, at dispatch, after the reply and before an answer leaves: any change (a sign-in,
// even with the same bytes, a new GET, a store closed or replaced, a moved config, an ended enrollment or generation)
// refuses with session_changed, closed or unavailable and publishes nothing. So does a lock another call holds at that
// instant, in the SDK or the core, with session_changed or unavailable: nothing changed then, and the caller can read
// again. IsOwnerForMemberWithApi answers one bool, which cannot say so, and reads again itself (sidecar_team_owner.go).
// An invitation is sent once and its receipt comes once, so it makes its checks again itself too
// (sidecar_team_member_invite.go), and so does the list of the person's own networks (sidecar_team_reads.go).
// A confirmed 401 ends exactly the captured credential, as any admin call's does, and only while the capture holds. A
// read changes no Team state and tells no listener, and nothing here logs a request, an answer or a credential
// (I-7, I-13).

package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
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

// The API, owner and signed member scope of a single Team request.
type sidecarTeamMemberRead struct {
	team             *SidecarTeam
	local            *sidecar.Sidecar
	config           teamMemberReadConfig
	credential       *sidecarTeamCredential
	session          *apiTeamMemberSession
	deviceEpoch      uint64
	getEpoch         uint64
	getOwner         *deviceAuthPublicationGate
	postInstallation *apiHttpPostInstallation
	storeStamp       localNetworkCredentialStamp
	clientStrategy   *connect.ClientStrategy
	// Only a read of the configured API additionally checks SetApi: nil while it
	// stands, unsettled at a lock other work holds. A cached settings read keeps
	// a digest in place of the original credential.
	configured   func() *sidecarTeamRefusal
	cachedDigest *[sha256.Size]byte
	// captureApi captured nothing for a lock other work held at that instant, and for no change of the sign-in
	busy bool
}

// One page on the opening member's API and this Sidecar's verified local enrollment (the file's comment).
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
		read, refusal := self.captureMemberScope(api, expected, nil)
		if refusal != nil {
			return teamMemberReadRefuse(refusal)
		}
		if stopStore := read.cancelOnStoreClose(cancel); stopStore != nil {
			defer stopStore()
		}
		if refusal := read.captureConfig(ctx, expected); refusal != nil {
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

// Captures the opening local SDK owner and supplied API credential. A POST caller supplies
// its installation capture. A nil capture binds the request to the current GET.
func (self *SidecarTeam) captureMemberScope(api *Api, expected *Id, postInstallation *apiHttpPostInstallation) (*sidecarTeamMemberRead, *sidecarTeamRefusal) {
	owner := self.owner
	if owner == nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the local member configuration is unavailable"}
	}
	if !owner.stateLock.TryLock() {
		return nil, teamMemberReadUnsettled()
	}
	local, closed := owner.local, owner.closed
	owner.stateLock.Unlock()
	if closed {
		return nil, teamMemberReadClosed()
	}
	if local == nil {
		return nil, &sidecarTeamRefusal{Code: sidecarTeamCodeUnavailable, Message: "the local member configuration is unavailable"}
	}

	read := &sidecarTeamMemberRead{team: self, local: local, postInstallation: postInstallation}
	if !read.captureApi(api) {
		if api.ctx.Err() != nil {
			return nil, teamMemberReadClosed()
		}
		if read.busy {
			return nil, teamMemberReadUnsettled()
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
	read.credential = credential
	return read, nil
}

// Binds the request to its original backing store before the native capture can wait.
func (self *sidecarTeamMemberRead) cancelOnStoreClose(cancel context.CancelFunc) func() bool {
	store := self.session.target.store
	if store == nil {
		return nil
	}
	stop := context.AfterFunc(store.ctx, cancel)
	if store.ctx.Err() != nil {
		cancel()
	}
	return stop
}

// Captures the expected member's verified config under the original request and credential lifetimes.
func (self *sidecarTeamMemberRead) captureConfig(ctx context.Context, expected *Id) *sidecarTeamRefusal {
	config, err := self.local.CaptureMemberTeamScope(ctx, sidecar.Id(expected.id))
	if self.session.api.ctx.Err() != nil || self.team.ctx.Err() != nil {
		return teamMemberReadClosed()
	}
	if store := self.session.target.store; store != nil && store.ctx.Err() != nil {
		return teamMemberReadChanged()
	}
	if err != nil || config.NetworkId() != sidecar.Id(self.credential.networkId.id) {
		return &sidecarTeamRefusal{
			Code: sidecarTeamCodeUnavailable, Message: "the local member configuration is unavailable",
			unsettled: errors.Is(err, sidecar.ErrMemberTeamScopeBusy),
		}
	}
	self.config = config
	return nil
}

// Captures the existing API session and exact backing credential under their publication interlocks.
func (self *sidecarTeamMemberRead) captureApi(api *Api) bool {
	self.busy = false
	if !api.authMutationLock.TryLock() {
		self.busy = true
		return false
	}
	defer api.authMutationLock.Unlock()
	if api.ctx.Err() != nil {
		return false
	}
	if !api.mutex.TryLock() {
		self.busy = true
		return false
	}
	self.session = &apiTeamMemberSession{
		api: api,
		target: networkRenewalTarget{
			byJwt: api.networkByJwt, generation: api.networkByJwtGeneration, store: api.networkByJwtStore,
		},
		httpGetRaw: api.httpGetRaw, httpPostRaw: api.httpPostRaw,
	}
	self.deviceEpoch = api.deviceAuthGeneration
	if self.postInstallation != nil {
		*self.postInstallation = api.captureHttpPostInstallationWithLock()
	} else {
		self.getEpoch, self.getOwner = api.httpGetRawGeneration, api.httpGetRawOwner
		self.clientStrategy = api.clientStrategy
	}
	api.mutex.Unlock()
	target := self.session.target
	if store := target.store; store != nil && target.byJwt != "" {
		if !store.authStateLock.TryLock() {
			self.busy = true
			return false
		}
		defer store.authStateLock.Unlock()
		stamp := store.networkCredentialStampWithLock()
		if stamp.signedOut || !stamp.observation.known ||
			stamp.observation.digest != sha256.Sum256([]byte(target.byJwt)) || !store.networkCredentialStampCurrentWithLock(stamp) {
			return false
		}
		self.storeStamp = stamp
	}
	return api.ctx.Err() == nil
}

// Checks the scope at dispatch and publication without waiting on a busy credential or owner.
func (self *sidecarTeamMemberRead) refusal(ctx context.Context, ended *networkCredentialEndStamp) *sidecarTeamRefusal {
	api := self.session.api
	if api.ctx.Err() != nil || self.team.ctx.Err() != nil {
		return teamMemberReadClosed()
	}
	if !api.authMutationLock.TryLock() {
		return teamMemberReadUnsettled()
	}
	defer api.authMutationLock.Unlock()
	store := self.session.target.store
	stamp := self.storeStamp
	if store != nil {
		if !store.authStateLock.TryLock() {
			return teamMemberReadUnsettled()
		}
		defer store.authStateLock.Unlock()
		if ended != nil {
			stamp = ended.store
		}
		if !store.networkCredentialStampCurrentWithLock(stamp) {
			return teamMemberReadChanged()
		}
	}
	if !api.mutex.TryLock() {
		return teamMemberReadUnsettled()
	}
	defer api.mutex.Unlock()
	if refusal := self.refusalWithApiLock(ctx, ended); refusal != nil {
		return refusal
	}
	if store != nil && !store.networkCredentialStampCurrentWithLock(stamp) {
		return teamMemberReadChanged()
	}
	return nil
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
		return teamMemberReadUnsettled()
	}
	defer owner.stateLock.Unlock()
	if owner.closed {
		return teamMemberReadClosed()
	}
	if owner.local != self.local || owner.team != self.team {
		return teamMemberReadChanged()
	}
	if self.configured != nil {
		if refusal := self.configured(); refusal != nil {
			return refusal
		}
	}
	if self.postInstallation != nil {
		if !api.httpPostInstallationCurrentWithLock(*self.postInstallation) {
			return teamMemberReadChanged()
		}
	} else {
		getEpoch := self.getEpoch
		if ended != nil {
			getEpoch = ended.get
		}
		if api.httpGetRawOwner != self.getOwner || api.httpGetRawGeneration != getEpoch {
			return teamMemberReadChanged()
		}
	}
	target := self.session.target
	if ended == nil {
		sameCredential := api.networkByJwt == target.byJwt
		if self.cachedDigest != nil {
			sameCredential = sha256.Sum256([]byte(api.networkByJwt)) == *self.cachedDigest
		}
		if !sameCredential || api.networkByJwtStore != target.store || api.networkByJwtGeneration != target.generation ||
			api.deviceAuthGeneration != self.deviceEpoch {
			return teamMemberReadChanged()
		}
	} else if api.networkByJwt != "" || api.networkByJwtStore != nil || api.networkByJwtRejected != target.byJwt ||
		api.networkByJwtGeneration != ended.network || api.deviceAuthGeneration != ended.device {
		return teamMemberReadChanged()
	}
	if !self.config.Current() {
		return teamMemberReadUnsettled()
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

// The bounded local refusal.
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

// Applies a confirmed rejection while the captured credential and route installation are current.
func (self *sidecarTeamMemberRead) endRejectedCredential(ctx context.Context, cause string) (networkCredentialEndStamp, bool) {
	return self.session.api.endNetworkCredentialWithCheck(self.session.target, cause, false, &networkCredentialEndAdmission{
		store: self.storeStamp,
		currentWithApiLock: func() bool {
			return self.refusalWithApiLock(ctx, nil) == nil
		},
	})
}

// Returns the read's rejection only while its exact end stamp remains current.
func (self *sidecarTeamMemberRead) reject(ctx context.Context, cause string) (string, error) {
	stamp, ended := self.endRejectedCredential(ctx, cause)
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

// The same answer to an app from a read that met a busy lock or a config that moved on, which a new read can settle.
func teamMemberReadUnsettled() *sidecarTeamRefusal {
	refusal := teamMemberReadChanged()
	refusal.unsettled = true
	return refusal
}
