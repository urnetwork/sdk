//go:build !ios_extension && !js && !sidecar_http

// TM10's separate CAA decision (QD-2242). A preview reads the current zone
// as the enrolled operator. One matching decision can send one weak-host
// request after a second read. Neither step acts on mail record groups.
package sdk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A confirmation explicitly echoes the two names displayed on this device.
type sidecarTeamMailDecision struct {
	Domain    string `json:"domain"`
	Action    string `json:"mail_policy"`
	Host      string `json:"host"`
	Owner     string `json:"owner"`
	Challenge string `json:"challenge"`
	Accepted  bool   `json:"accepted"`
}

// Only a new review carries a challenge and the CAA explanation. Strict
// and approved answers describe the mapping, never certificate readiness.
type sidecarTeamMailPreview struct {
	Ok         bool   `json:"ok"`
	Domain     string `json:"domain"`
	State      string `json:"state"`
	Host       string `json:"host"`
	Owner      string `json:"owner"`
	Challenge  string `json:"challenge,omitempty"`
	Disclosure string `json:"disclosure,omitempty"`
}

// One immutable review on the configured Team, without a saved bearer or
// transport. A fresh preview, decision, API replacement or close retires it.
type sidecarTeamMailPolicyReview struct {
	binding   sidecarTeamMailBinding
	challenge string
	expires   time.Time
	scope     *sidecarTeamMemberRead
}

// Keep preview and acceptance disjoint, including absent versus null fields.
func (self *sidecarTeamMailDecision) decode(requestJson string) bool {
	if decodeClientControlJson([]byte(requestJson), self) != nil {
		return false
	}
	switch self.Action {
	case "preview":
		var preview struct {
			Domain string `json:"domain"`
			Action string `json:"mail_policy"`
		}
		return sidecarTeamDecode(requestJson, &preview) == nil
	case "accept":
		return sidecarTeamDecode(requestJson, self) == nil && self.Accepted &&
			self.Challenge != "" && self.Host != "" && self.Owner != ""
	default:
		return false
	}
}

// Acquire the opening review once, before reading the network. A second
// invocation cannot reuse it even if the first result is lost.
func (self *SidecarTeam) takeMailPolicyReview() (*sidecarTeamMailPolicyReview, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	previous := self.mailPolicyReview
	self.mailPolicyReview = nil
	self.mailPolicyEpoch++
	return previous, self.mailPolicyEpoch
}

// Recheck a daemon's signed head outside locks, then the enrollment and
// bound sign-in, including the two HTTP installations, without waiting.
func (self *sidecarTeamMemberRead) mailPolicyCurrent(ctx context.Context) bool {
	if remote, ok := self.config.(*teamDaemonReadScope); ok && !remote.stillStanding(ctx) {
		return false
	}
	return self.refusal(ctx, nil) == nil
}

// Pin both route publications. The ordinary read fences GET and the caller
// checks this additional POST generation under the same API lock.
func (self *sidecarTeamRead) mailPolicyStrategy() *connect.ClientStrategy {
	api := self.session.api
	if !api.mutex.TryLock() {
		return nil
	}
	defer api.mutex.Unlock()
	post := api.captureHttpPostInstallationWithLock()
	if !post.origin.builtIn || post.origin.strategy == nil {
		return nil
	}
	pin := apiHttpPostInstallation{api: api, generation: post.generation, owner: post.owner}
	configured := self.configured
	self.configured = func() *sidecarTeamRefusal {
		if !api.httpPostInstallationCurrentWithLock(pin) {
			return teamMemberReadChanged()
		}
		return configured()
	}
	return post.origin.strategy
}

// The same SDK owner, actor, signed role and zone must still stand at
// admission. Consume a declined or malformed decision without sending it.
func (self *SidecarTeam) changeMailPolicy(expectedId, requestJson string, personal bool) (string, error) {
	previous, epoch := self.takeMailPolicyReview()
	request := &sidecarTeamMailDecision{}
	if !request.decode(requestJson) || !self.settings.mailPolicyName(request.Domain) {
		return sidecarTeamJson(sidecarTeamRequestRefusal("Review the exact mail policy host first."))
	}
	if request.Action == "accept" && (previous == nil || request.Challenge != previous.challenge ||
		request.Host != "mta-sts."+request.Domain || request.Host != previous.binding.host ||
		request.Owner != previous.binding.owner || !self.now().Before(previous.expires)) {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	read, refusal := self.openTeamRead(self.currentApi(), "")
	if refusal != nil {
		return sidecarTeamJson(refusal)
	}
	if personal != (read.credential.memberId == nil) || expectedId != read.expected.String() {
		return sidecarTeamJson(&sidecarTeamRefusal{Code: sidecarTeamCodeWrongMember, Message: "The sign-in does not match the expected mail administrator."})
	}
	ctx, cancel := self.memberReadContext(read.session.api)
	defer cancel()
	if stop := read.cancelOnStoreClose(cancel); stop != nil {
		defer stop()
	}
	strategy := read.mailPolicyStrategy()
	if strategy == nil {
		return sidecarTeamJson(teamReadUnavailable())
	}
	if refusal := read.capture(ctx); refusal != nil {
		return sidecarTeamJson(refusal)
	}
	role, signed := read.signedRole(sidecar.Id(read.expected.id))
	if !signed || role != "owner" && (personal || role != "admin") {
		return sidecarTeamJson(&sidecarTeamRefusal{Code: sidecarTeamCodeRole, Message: RolePermissionRefusedMessage})
	}
	current := func(ctx context.Context) bool {
		if !read.mailPolicyCurrent(ctx) {
			return false
		}
		if request.Action == "accept" && (!previous.scope.mailPolicyCurrent(ctx) || !self.now().Before(previous.expires)) {
			return false
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.mailPolicyEpoch == epoch && ctx.Err() == nil
	}
	var zone sidecarTeamMailZone
	if refusal := read.mailPolicyRoute(ctx, current, strategy, nil, &zone); refusal != nil {
		return sidecarTeamJson(refusal)
	}
	binding := zone.binding(self.settings, sidecar.Id(read.credential.networkId.id), request.Domain)
	if binding == nil {
		return sidecarTeamJson(teamReadMalformed())
	}
	if request.Action == "accept" {
		if *binding != previous.binding || binding.state != "review" {
			return sidecarTeamJson(teamMemberReadChanged())
		}
		add := &sidecar.DnsCustomHostAddRequest{
			Host: binding.host, Owner: binding.owner,
			Mode: sidecar.DnsCustomHostModeWeak, WeakDisclosureAccepted: true,
		}
		var answer sidecar.DnsCustomHostAnswer
		if refusal := read.mailPolicyRoute(ctx, current, strategy, add, &answer); refusal != nil {
			return sidecarTeamJson(refusal)
		}
		if answer.Removed || answer.Disclosure != sidecar.DnsCustomHostWeakDisclosure || !binding.approved(answer.CustomHost) {
			return sidecarTeamJson(teamReadMalformed())
		}
		binding.state = "approved"
		self.Refresh()
	}
	result := &sidecarTeamMailPreview{
		Ok: true, Domain: request.Domain, State: binding.state, Host: binding.host, Owner: binding.owner,
	}
	var review *sidecarTeamMailPolicyReview
	if binding.state == "review" {
		if self.settings.MailPolicyReviewLifetime <= 0 {
			return sidecarTeamJson(teamReadUnavailable())
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		result.Challenge = hex.EncodeToString(nonce[:])
		result.Disclosure = sidecar.DnsCustomHostWeakDisclosure
		review = &sidecarTeamMailPolicyReview{
			binding: *binding, challenge: result.Challenge, expires: self.now().Add(self.settings.MailPolicyReviewLifetime),
			scope: read.detachedScope(),
		}
	}
	if !current(ctx) || !self.publishMailPolicy(epoch, review) {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	return sidecarTeamJson(result)
}

// A later invocation always wins, regardless of HTTP completion order.
func (self *SidecarTeam) publishMailPolicy(epoch uint64, review *sidecarTeamMailPolicyReview) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.mailPolicyEpoch != epoch || self.ctx.Err() != nil {
		return false
	}
	self.mailPolicyReview = review
	return true
}

// Send one of two network-only requests on the captured sign-in. Recheck
// immediately before the connected POST and reject an ambiguous result.
// A lost reply requires a fresh preview, never a second automatic attempt.
func (self *sidecarTeamRead) mailPolicyRoute(ctx context.Context, current func(context.Context) bool, strategy *connect.ClientStrategy, add *sidecar.DnsCustomHostAddRequest, result any) *sidecarTeamRefusal {
	session := self.guardedSession()
	route := sidecar.NetworkDnsPath
	var body []byte
	if add == nil {
		get := session.httpGetRaw
		session.httpGetRaw = func(ctx context.Context, url, byJwt string) ([]byte, error) {
			if !current(ctx) {
				return nil, &teamMemberDispatchRefusal{refusal: teamMemberReadChanged()}
			}
			return get(ctx, url, byJwt)
		}
	} else {
		route = sidecar.NetworkDnsCustomHostAddPath
		encoded, err := sidecarTeamBody(add)
		if err != nil {
			return teamReadMalformed()
		}
		body = encoded
		session.httpPostRaw = func(ctx context.Context, url string, body []byte, byJwt string) ([]byte, error) {
			return connect.HttpPostOnceWithStrategyRaw(ctx, strategy, url, body, byJwt, func(ctx context.Context) error {
				if !current(ctx) {
					return &teamMemberDispatchRefusal{refusal: teamMemberReadChanged()}
				}
				return nil
			})
		}
	}
	if !current(ctx) {
		return teamMemberReadChanged()
	}
	response, err := session.send(ctx, session.api.apiUrl+route, body)
	if !current(ctx) {
		return teamMemberReadChanged()
	}
	if ConfirmedClientRefreshRejection(err) {
		end, ok := self.endRejectedCredential(ctx, confirmedRejectionCause(err))
		if !ok || self.refusal(ctx, &end) != nil {
			return teamMemberReadChanged()
		}
		return &sidecarTeamRefusal{Code: sidecarTeamCodeSignedOut, Message: "The server rejected the network sign-in."}
	}
	if err != nil {
		return sidecarTeamMemberRouteRefusal(err)
	}
	if decodeClientControlJson(response, result) != nil {
		return teamReadMalformed()
	}
	return nil
}
