//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_reads_answers.go -- the answers of the two reads that only the person's own sign-in gets, their networks
// and their Team's settings, and whether an answer is whole. Who may ask is sidecar_team_reads.go's on a member device,
// and the server's alone in a browser (sidecar_team_page_js.go).

import (
	"strings"
	"time"
)

// The switcher displays only this person's own memberships. Roles here are server labels.
type sidecarTeamNetwork struct {
	NetworkId   *Id     `json:"network_id"`
	NetworkName *string `json:"network_name"`
	Role        string  `json:"role"`
	Tier        string  `json:"tier"`
}

// A successful empty list differs from a refusal.
type sidecarTeamNetworksAnswer struct {
	Version int32 `json:"v"`
	sidecarTeamRefusal
	Networks *[]*sidecarTeamNetwork `json:"networks,omitempty"`
	More     bool                   `json:"more,omitempty"`
	// the Teams the person belongs to and does not sign in to now
	Closed []*sidecarTeamClosedNetwork `json:"closed,omitempty"`
}

// One of GET /account/networks' closed Teams.
type sidecarTeamClosedNetwork struct {
	NetworkId   *Id     `json:"network_id"`
	NetworkName *string `json:"network_name"`
	Role        string  `json:"role"`
	Reason      string  `json:"reason"`
}

// GET /account/networks.
type teamReadNetworks struct {
	Networks []*sidecarTeamNetwork       `json:"networks"`
	More     bool                        `json:"more"`
	Closed   []*sidecarTeamClosedNetwork `json:"closed"`
}

// Whether each network is named once, with a role and a plan there is, and each
// closed Team with a role.
func (self *teamReadNetworks) whole() bool {
	if self.Networks == nil {
		return false
	}
	seen := map[[16]byte]bool{}
	for _, network := range self.Networks {
		if network == nil || network.NetworkName == nil || !teamReadId(network.NetworkId) || seen[network.NetworkId.id] ||
			!sidecarTeamRoleValid(network.Role) || (network.Tier != "free" && network.Tier != "pro" && network.Tier != "team") {
			return false
		}
		seen[network.NetworkId.id] = true
	}
	for _, network := range self.Closed {
		if network == nil || network.NetworkName == nil || !teamReadId(network.NetworkId) || seen[network.NetworkId.id] ||
			!sidecarTeamRoleValid(network.Role) {
			return false
		}
		seen[network.NetworkId.id] = true
	}
	return true
}

// Only nonzero identities can bind this read.
func teamReadId(id *Id) bool {
	return id != nil && id.id != ([16]byte{})
}

// The server verifies the sign-in. Reject obvious non-person credentials before dispatch,
// using the same exclusions as requirePersonNetworkSignIn. An absent member claim selects
// the implicit member for the account read (identity_recover.go), never administrative access.
func teamReadPerson(byJwt string) (*sidecarTeamCredential, *Id) {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok || claims["client_id"] != nil || claims["device_id"] != nil || claims["api_key_id"] != nil {
		return nil, nil
	}
	for _, name := range []string{"strict_exp", "guest_mode", "lag_guest"} {
		if flag, set := claims[name]; set && flag != false {
			return nil, nil
		}
	}
	credential := sidecarTeamCredentialOf(byJwt)
	if !teamReadId(credential.networkId) || !teamReadId(credential.userId) {
		return nil, nil
	}
	if _, explicit := claims["member_id"]; explicit {
		if !teamReadId(credential.memberId) {
			return nil, nil
		}
		return credential, credential.memberId
	}
	return credential, credential.userId
}

// The API supplied an incomplete or inconsistent answer.
func teamReadMalformed() *sidecarTeamRefusal {
	return &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the team route returned an invalid answer"}
}

// Only fields named by the server's GetNetworkTeamSettingsResult. Required
// pointers distinguish a missing answer from a disabled feature or zero seats.
type teamReadSettings struct {
	Idp *struct {
		Connected   *bool                  `json:"connected"`
		SsoRequired *bool                  `json:"sso_required"`
		Providers   []*sidecarTeamProvider `json:"providers"`
		More        bool                   `json:"more"`
		AccessDays  int64                  `json:"access_days"`
		Keys        []*sidecarTeamIdpKey   `json:"keys"`
		KeyUrl      string                 `json:"key_url"`
	} `json:"idp"`
	LateMembers []*struct {
		MemberId       *Id       `json:"member_id"`
		Email          string    `json:"email"`
		Role           string    `json:"role"`
		ReauthDeadline time.Time `json:"reauth_deadline"`
	} `json:"late_members"`
	MoreLateMembers bool `json:"more_late_members"`
	Scim            *struct {
		Enabled *bool `json:"enabled"`
	} `json:"scim"`
	teamReadDomains
	Seats *struct {
		Paid *int64 `json:"paid"`
		Used *int64 `json:"used"`
	} `json:"seats"`
}

// Every domain of the network, as GET /network/domains and the settings name
// them (the server's NetworkDomainState).
type teamReadDomains struct {
	Domains []*struct {
		Domain     string     `json:"domain"`
		Verified   *bool      `json:"verified"`
		TxtName    *string    `json:"txt_name"`
		TxtValue   *string    `json:"txt_value"`
		VerifyTime *time.Time `json:"verify_time,omitempty"`
		CheckTime  *time.Time `json:"check_time,omitempty"`
		FailTime   *time.Time `json:"fail_time,omitempty"`
	} `json:"domains"`
	MoreDomains bool `json:"more_domains"`
}

// Replaces the state's domains with these, each verified one with its records
// from the state's zone. An incomplete answer changes nothing and is false.
func (self *teamReadDomains) project(state *sidecarTeamState) bool {
	if self.Domains == nil {
		return false
	}
	byName := map[string]*sidecarTeamDomain{}
	for _, row := range self.Domains {
		if row == nil || strings.TrimSpace(row.Domain) == "" || row.Verified == nil ||
			row.TxtName == nil || row.TxtValue == nil || byName[row.Domain] != nil {
			return false
		}
		byName[row.Domain] = &sidecarTeamDomain{Domain: row.Domain, Verified: *row.Verified,
			TxtName: *row.TxtName, TxtValue: *row.TxtValue, VerifyMillis: sidecarTeamMillis(row.VerifyTime),
			CheckMillis: sidecarTeamMillis(row.CheckTime), FailMillis: sidecarTeamMillis(row.FailTime)}
	}
	if state.Dns != nil {
		for _, dns := range sidecarTeamDomainsOf(state.Dns.CustomDomains, nil) {
			domain := byName[dns.Domain]
			if domain == nil {
				byName[dns.Domain] = dns
			} else if domain.Verified {
				domain.AcmeChallengeTarget, domain.DkimCnames, domain.MailZone = dns.AcmeChallengeTarget, dns.DkimCnames, dns.MailZone
			}
		}
	}
	state.Domains, state.MoreDomains, state.DomainsWhole = sidecarTeamDomainsOf(nil, byName), self.MoreDomains, true
	return true
}

// Replace the previous inventory atomically. Keep the last added provider's
// original fields if still present. The session's SCIM URL has no enrollment
// or API stamp. Only project the enabled flag the scoped GET supplies.
// DNS contributes ACME and DKIM routing data. Settings decide verification.
func (self *teamReadSettings) project(state *sidecarTeamState) bool {
	source := self.Idp
	if source == nil || source.Connected == nil || source.SsoRequired == nil || source.Providers == nil ||
		*source.Connected != (len(source.Providers) > 0) || self.Scim == nil || self.Scim.Enabled == nil ||
		self.Seats == nil || self.Seats.Paid == nil || *self.Seats.Paid < 0 ||
		self.Seats.Used == nil || *self.Seats.Used < 0 {
		return false
	}
	idp := &sidecarTeamIdp{Connected: source.Connected, SsoRequired: source.SsoRequired, Providers: &source.Providers, More: source.More, AccessDays: max(source.AccessDays, 0)}
	seen := map[[16]byte]bool{}
	for _, provider := range source.Providers {
		if provider == nil || !teamReadId(provider.IdpId) || seen[provider.IdpId.id] ||
			strings.TrimSpace(provider.Issuer) == "" || provider.ClientId == "" ||
			(provider.ClientAuth != "private_key_jwt" && provider.ClientAuth != "client_secret") {
			return false
		}
		seen[provider.IdpId.id] = true
		if idp.IdpId == nil || state.Idp != nil && state.Idp.IdpId != nil && state.Idp.IdpId.Cmp(provider.IdpId) == 0 {
			idp.IdpId, idp.Issuer, idp.ClientId, idp.ClientAuth = provider.IdpId, provider.Issuer, provider.ClientId, provider.ClientAuth
		}
	}
	if !idp.readKeys(source.Keys, source.KeyUrl) {
		return false
	}
	lateMembers := []*sidecarTeamLateMember{}
	for _, late := range self.LateMembers {
		if late == nil || !teamReadId(late.MemberId) || late.ReauthDeadline.IsZero() {
			return false
		}
		lateMembers = append(lateMembers, &sidecarTeamLateMember{MemberId: late.MemberId, Email: late.Email, Role: late.Role, EndMillis: late.ReauthDeadline.UnixMilli()})
	}
	scim := &sidecarTeamScim{On: *self.Scim.Enabled, Enabled: self.Scim.Enabled}
	if !self.teamReadDomains.project(state) {
		return false
	}
	state.Idp, state.Scim = idp, scim
	state.LateMembers, state.LateMembersMore = lateMembers, self.MoreLateMembers
	state.Seats = &sidecarTeamSeats{Paid: *self.Seats.Paid, Used: *self.Seats.Used}
	return true
}
