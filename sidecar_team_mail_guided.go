//go:build !ios_extension && !js && !sidecar_http

// QD-2244, DESIGN §15.9.1. Review one suggested DMARC step on a writable
// administrator's device. A fresh affirmative copy returns the exact TXT.
// This path cannot apply a change, initiate managed policy or publish a key.
package sdk

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Guided review never accepts a source, policy text, network or report from an app.
type sidecarTeamGuidedDecision struct {
	Domain    string `json:"domain"`
	Action    string `json:"guided_policy"`
	Challenge string `json:"challenge"`
	Accepted  bool   `json:"accepted"`
}

// The native review stays on the enrolled device. Only the affirmative answer includes TXT.
type sidecarTeamGuidedAnswer struct {
	Ok        bool   `json:"ok"`
	Domain    string `json:"domain"`
	Current   string `json:"current"`
	Next      string `json:"next"`
	Challenge string `json:"challenge,omitempty"`
	Record    string `json:"record,omitempty"`
}

// The opening credential digest, enrollment and API generations bind one opaque native review.
// No report, token for an HTTP call, copied record or source list is retained here.
type sidecarTeamGuidedReview struct {
	scope     *sidecarTeamMemberRead
	actor     string
	personal  bool
	opened    time.Time
	expires   time.Time
	domain    string
	current   string
	next      string
	challenge string
	review    string
}

// A preview has no decision fields, including no null fields. Copy requires literal acceptance.
func (self *sidecarTeamGuidedDecision) decode(requestJson string) bool {
	if decodeClientControlJson([]byte(requestJson), self) != nil {
		return false
	}
	switch self.Action {
	case "preview":
		var preview struct {
			Domain string `json:"domain"`
			Action string `json:"guided_policy"`
		}
		return sidecarTeamDecode(requestJson, &preview) == nil
	case "copy":
		return self.Accepted && self.Challenge != "" && sidecarTeamDecode(requestJson, self) == nil
	default:
		return false
	}
}

// Consume the last decision even when the caller declines, the tier read fails or the result is lost.
func (self *SidecarTeam) takeGuidedMailReview() (*sidecarTeamGuidedReview, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	previous := self.guidedMailReview
	self.guidedMailReview = nil
	self.guidedMailEpoch++
	return previous, self.guidedMailEpoch
}

// Refuse clock rollback and expiry at the boundary.
func (self *sidecarTeamGuidedReview) live(now time.Time) bool {
	return self != nil && !now.Before(self.opened) && now.Before(self.expires)
}

// Only a complete authenticated membership answer for this exact network, signed role and account type
// can support a copy. The server reads the live tier. A cached settings label cannot authorize disclosure.
func (self *sidecarTeamRead) guidedMailTier(ctx context.Context, role string, personal bool) *sidecarTeamRefusal {
	body, err := self.session.api.teamNetworksFor(ctx, self.guardedSession())
	if refusal := self.refusal(ctx, nil); refusal != nil {
		return refusal
	}
	if ConfirmedClientRefreshRejection(err) {
		end, ok := self.endRejectedCredential(ctx, confirmedRejectionCause(err))
		if !ok || self.refusal(ctx, &end) != nil {
			return teamMemberReadChanged()
		}
		return &sidecarTeamRefusal{Code: sidecarTeamCodeSignedOut, Message: "The server rejected the network sign-in."}
	}
	if err != nil {
		return teamReadUnavailable()
	}
	var result struct {
		Networks []*sidecarTeamNetwork `json:"networks"`
		More     bool                  `json:"more"`
	}
	if decodeClientControlJson(body, &result) != nil || result.More || result.Networks == nil {
		return teamReadMalformed()
	}
	seen := map[[16]byte]bool{}
	for _, network := range result.Networks {
		if network == nil || !teamReadId(network.NetworkId) || network.NetworkName == nil || seen[network.NetworkId.id] ||
			!sidecarTeamRoleValid(network.Role) || network.Tier != "free" && network.Tier != "pro" && network.Tier != "team" {
			return teamReadMalformed()
		}
		seen[network.NetworkId.id] = true
		if network.NetworkId.id != self.credential.networkId.id {
			continue
		}
		if role != network.Role || personal && network.Tier != "pro" || !personal && network.Tier != "team" {
			return teamReadUnavailable()
		}
	}
	if !seen[self.credential.networkId.id] {
		return teamReadUnavailable()
	}
	return nil
}

// Validate a single copyable ASCII record and its one policy tag, without reconstructing the
// customer's other tags. Only the device's original bytes may reach the clipboard.
func guidedMailRecord(record, next string, limit int) bool {
	if record == "" || len(record) > limit {
		return false
	}
	for _, ch := range record {
		if ch < ' ' || ch > '~' {
			return false
		}
	}
	tags := map[string]string{}
	for index, field := range strings.Split(strings.TrimSuffix(strings.TrimSpace(record), ";"), ";") {
		name, value, found := strings.Cut(field, "=")
		name, value = strings.ToLower(strings.TrimSpace(name)), strings.TrimSpace(value)
		if !found || name == "" || value == "" || tags[name] != "" {
			return false
		}
		if index == 0 && (name != "v" || value != "DMARC1") {
			return false
		}
		tags[name] = value
	}
	return strings.EqualFold(tags["p"], next) && strings.EqualFold(tags["adkim"], "s")
}

// Read only through the installed mail component. Do not construct a missing component
// or issue a daemon command. The component belongs to the same scope as the signed role.
type guidedMailReader func(*sidecar.MailClient, context.Context, *sidecar.GuidedMailPolicyRequest) (*sidecar.GuidedMailPolicy, error)

// The production reader is the native device's authenticated assessment.
func (self *SidecarTeam) changeGuidedMailPolicy(expectedId, requestJson string, personal bool) (string, error) {
	return self.guidedMailPolicy(expectedId, requestJson, personal, (*sidecar.MailClient).GuidedMailPolicy)
}

// Recheck the signed local role, live tier and captured sign-in on each side of the native read.
// A later invocation retires an earlier call even when the earlier call finishes last.
func (self *SidecarTeam) guidedMailPolicy(expectedId, requestJson string, personal bool, readPolicy guidedMailReader) (string, error) {
	previous, epoch := self.takeGuidedMailReview()
	request := &sidecarTeamGuidedDecision{}
	if !request.decode(requestJson) || !self.settings.mailPolicyName(request.Domain) {
		return sidecarTeamJson(sidecarTeamRequestRefusal("Review one guided policy first."))
	}
	copying := request.Action == "copy"
	if copying && (!previous.live(self.now()) || previous.actor != expectedId || previous.personal != personal || request.Domain != previous.domain || request.Challenge != previous.challenge) {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	read, refusal := self.openTeamRead(self.currentApi(), "")
	if refusal != nil {
		return sidecarTeamJson(refusal)
	}
	if read.local == nil || read.remote != nil {
		return sidecarTeamJson(teamReadUnavailable())
	}
	if personal != (read.credential.memberId == nil) || expectedId != read.expected.String() {
		return sidecarTeamJson(&sidecarTeamRefusal{Code: sidecarTeamCodeWrongMember, Message: "The signed-in administrator changed."})
	}
	// refusalWithApiLock calls configured under the SDK owner's lock. In particular
	// the same installation must still hold after the last authenticated tier read.
	owner := self.owner
	client, _ := owner.component(SidecarComponentMail).(*sidecar.MailClient)
	if client == nil {
		return sidecarTeamJson(teamReadUnavailable())
	}
	configured := read.configured
	read.configured = func() *sidecarTeamRefusal {
		if current, _ := owner.components[SidecarComponentMail].(*sidecar.MailClient); current != client {
			return teamMemberReadChanged()
		}
		return configured()
	}
	ctx, cancel := self.memberReadContext(read.session.api)
	defer cancel()
	if stop := read.cancelOnStoreClose(cancel); stop != nil {
		defer stop()
	}
	if refusal := read.capture(ctx); refusal != nil {
		return sidecarTeamJson(refusal)
	}
	role, signed := read.signedRole(sidecar.Id(read.expected.id))
	if !signed || role != "owner" && (personal || role != "admin") {
		return sidecarTeamJson(&sidecarTeamRefusal{Code: sidecarTeamCodeRole, Message: RolePermissionRefusedMessage})
	}
	current := func() bool {
		if read.refusal(ctx, nil) != nil || copying && (!previous.live(self.now()) || previous.scope.refusal(ctx, nil) != nil) {
			return false
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.guidedMailEpoch == epoch && ctx.Err() == nil
	}
	if !current() {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	if refusal := read.guidedMailTier(ctx, role, personal); refusal != nil {
		return sidecarTeamJson(refusal)
	}
	native := &sidecar.GuidedMailPolicyRequest{Network: read.credential.networkId.String(), Domain: request.Domain}
	if copying {
		native.Review = previous.review
	}
	if !current() {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	opened := self.now()
	policy, err := readPolicy(client, ctx, native)
	if !current() {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	if err != nil || policy == nil || policy.Domain != request.Domain ||
		!(policy.Current == "none" && policy.Next == "quarantine" || policy.Current == "quarantine" && policy.Next == "reject") {
		return sidecarTeamJson(teamReadUnavailable())
	}
	settings := sidecar.DefaultMailGuidedSettings()
	answer := &sidecarTeamGuidedAnswer{Ok: true, Domain: policy.Domain, Current: policy.Current, Next: policy.Next}
	var review *sidecarTeamGuidedReview
	if copying {
		if policy.Review != "" || policy.Current != previous.current || policy.Next != previous.next ||
			!guidedMailRecord(policy.Record, policy.Next, settings.RecordBytes) {
			return sidecarTeamJson(teamReadMalformed())
		}
		answer.Record = policy.Record
	} else {
		if policy.Record != "" || len(policy.Review) != hex.EncodedLen(sha256.Size) || strings.ToLower(policy.Review) != policy.Review || settings.ReviewLifetime <= 0 {
			return sidecarTeamJson(teamReadMalformed())
		}
		if _, err := hex.DecodeString(policy.Review); err != nil {
			return sidecarTeamJson(teamReadMalformed())
		}
		var nonce [16]byte
		rand.Read(nonce[:])
		answer.Challenge = hex.EncodeToString(nonce[:])
		review = &sidecarTeamGuidedReview{
			scope: read.detachedScope(), actor: expectedId, personal: personal, opened: opened, expires: opened.Add(settings.ReviewLifetime),
			domain: policy.Domain, current: policy.Current, next: policy.Next, review: policy.Review, challenge: answer.Challenge,
		}
	}
	if refusal := read.guidedMailTier(ctx, role, personal); refusal != nil {
		return sidecarTeamJson(refusal)
	}
	encoded, err := sidecarTeamJson(answer)
	if err != nil {
		return "", err
	}
	if !current() || review != nil && !review.live(self.now()) {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.guidedMailEpoch != epoch || self.ctx.Err() != nil {
		return sidecarTeamJson(teamMemberReadChanged())
	}
	self.guidedMailReview = review
	return encoded, nil
}
