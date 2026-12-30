//go:build !sidecar_page

package sdk

// Which credential an API request carries (AUTHZ-CLIENT.md).
//
// The network credential is the network's sign-in token (a by_jwt without a
// client_id) or an API key. A client token is the by_jwt of one client. A
// device installs its client token as the API's credential when it starts,
// and a device that an embed backend provisions holds nothing else. The server
// refuses a client token on the routes that administer the network or the
// account (server api/route_authz.go, AUTHZ1.md). The API keeps the network
// credential beside the device's client token and sends it on those routes
// only; every other request carries the API's current credential. Without a
// network credential an admin request fails before it is sent. It never falls
// back to the client token.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

// ErrNetworkCredentialRequired is the error of an API call that administers
// the network or the account when the API holds no network credential. The
// request is not sent.
var ErrNetworkCredentialRequired = errors.New("this call administers the network or the account and needs the network credential (the network's sign-in token or an API key); the api holds none")

type apiRouteAccess int

const (
	// any credential: the public, client and own-client routes. On an
	// own-client route the server limits a client token to its own client. The
	// own-client payout routes (a provider client's subnet wallet) belong here
	// too: the provider's client token is their credential, and the server
	// refuses it only for an Embed network, whose backend never sends it there.
	apiRouteAccessClient apiRouteAccess = iota
	// network or account administration that the URnetwork apps sent with the
	// device's client token before this sdk. The server refuses a client token
	// here for an Embed network, and for every network once those app builds
	// are gone (AUTHZ-CLIENT.md)
	apiRouteAccessAppAdmin
	// network or account administration: the server refuses every client token
	apiRouteAccessNetwork
)

// apiAdminRouteAccess is the App admin and Network only classes of server
// api/route_authz.go, keyed the same way ("METHOD pattern"). Every other route
// takes any credential. TestApiAdminRoutesMatchTheServer compares the two
// tables at the pinned server commit (testdata/server-route-pin.txt). A route
// no sdk call sends yet is listed too, so a later call to it carries the
// network credential from its first request. Made on first use, so it isn't
// carried from init (the ios network extension's memory budget). Read-only once
// returned.
var apiAdminRouteAccess = sync.OnceValue(func() map[string]apiRouteAccess {
	return map[string]apiRouteAccess{
		"GET /lag/drift-test":                     apiRouteAccessNetwork,
		"POST /lag/drift-test":                    apiRouteAccessNetwork,
		"GET /network/sessions":                   apiRouteAccessNetwork,
		"POST /network/revoke-session":            apiRouteAccessNetwork,
		"POST /network/revoke-other-sessions":     apiRouteAccessNetwork,
		"GET /network/session-operations/([^/]+)": apiRouteAccessNetwork,
		// account deletion and the sign-in method routes: network only on the
		// server since decision 1, step 1 (AUTHZ-CLIENT.md, Transition). The sdk
		// sends the network credential on both classes, so a device's client token
		// never reaches them from here either way.
		"POST /auth/network-delete":               apiRouteAccessNetwork,
		"POST /auth/code-create":                  apiRouteAccessNetwork,
		"POST /auth/terminal-sign-in":             apiRouteAccessNetwork,
		"POST /auth/add-auth":                     apiRouteAccessNetwork,
		"POST /auth/remove-auth":                  apiRouteAccessNetwork,
		"POST /auth/regenerate-seedphrase":        apiRouteAccessNetwork,
		"POST /auth/generate-seedphrase":          apiRouteAccessNetwork,
		"GET /network/clients":                    apiRouteAccessAppAdmin,
		"GET /network/user":                       apiRouteAccessAppAdmin,
		"POST /network/ranking-visibility":        apiRouteAccessAppAdmin,
		"POST /network/points-ranking-visibility": apiRouteAccessAppAdmin,
		"POST /network/emoji":                     apiRouteAccessAppAdmin,
		"POST /network/block-location":            apiRouteAccessAppAdmin,
		"POST /network/unblock-location":          apiRouteAccessAppAdmin,
		"POST /preferences/set-preferences":       apiRouteAccessAppAdmin,
		"POST /stripe/customer-portal":            apiRouteAccessAppAdmin,
		// the epoch earnings email setting (api.go EpochEarningsEmailUpdate)
		"POST /preferences/set-epoch-earnings-email": apiRouteAccessAppAdmin,
		// the server's class for the USDC payout wallet routes, which the sdk no
		// longer calls since USDC payouts ended (2026-11-12); drop these with the
		// server's routes
		"POST /account/payout-wallet":          apiRouteAccessAppAdmin,
		"GET /account/payout-wallet":           apiRouteAccessAppAdmin,
		"POST /account/wallet":                 apiRouteAccessAppAdmin,
		"GET /account/wallets":                 apiRouteAccessAppAdmin,
		"POST /account/wallets/remove":         apiRouteAccessAppAdmin,
		"POST /account/wallets/verify-seeker":  apiRouteAccessAppAdmin,
		"GET /account/payments":                apiRouteAccessAppAdmin,
		"GET /account/unlink-referral-network": apiRouteAccessAppAdmin,
		"POST /account/set-referral":           apiRouteAccessAppAdmin,
		"POST /account/change-name":            apiRouteAccessAppAdmin,
		"POST /account/claim-name":             apiRouteAccessAppAdmin,
		"GET /account/balance-codes":           apiRouteAccessAppAdmin,
		// purchases paid with the network's own money: an ephemeral key of the
		// network's Stripe customer, which uses its saved payment methods, and the
		// network's Gamma deposit. App admin on the server since 2026-12-15
		// (server AUTHZ1.md section 12)
		"POST /stripe/payment-intent":             apiRouteAccessAppAdmin,
		"POST /subscription/stripe/payment-sheet": apiRouteAccessAppAdmin,
		"POST /subscription/stripe/trial-answer":  apiRouteAccessAppAdmin,
		"POST /pay/gamma/intent":                  apiRouteAccessAppAdmin,
		"POST /pay/gift/gamma-intent":             apiRouteAccessAppAdmin,
		"GET /pay/gift/gamma-orders":              apiRouteAccessAppAdmin,

		"POST /auth/network-refresh":            apiRouteAccessNetwork,
		"GET /stats/providers":                  apiRouteAccessNetwork,
		"POST /stats/providers-last-n":          apiRouteAccessNetwork,
		"POST /stats/provider-last-n":           apiRouteAccessNetwork,
		"POST /stats/providers-overview-last-n": apiRouteAccessNetwork,
		"GET /stats/providers-overview-last-90": apiRouteAccessNetwork,
		"POST /stats/provider-last-90":          apiRouteAccessNetwork,
		"POST /network/register-client-v1":      apiRouteAccessNetwork,
		"POST /network/remove-clients":          apiRouteAccessNetwork,
		"GET /network/proxies":                  apiRouteAccessNetwork,
		"POST /network/proxy/rotate-exit":       apiRouteAccessNetwork,
		"POST /network/proxy/wg-config":         apiRouteAccessNetwork,
		"POST /network/user/update":             apiRouteAccessNetwork,
		"POST /network/client-data-cap":         apiRouteAccessNetwork,
		"GET /network/client-data-caps":         apiRouteAccessNetwork,
		"POST /network/client-acl-group":        apiRouteAccessNetwork,
		"GET /network/embed":                    apiRouteAccessNetwork,
		"POST /network/embed/request":           apiRouteAccessNetwork,
		"POST /network/embed/accept":            apiRouteAccessNetwork,
		"GET /wallet/balance":                   apiRouteAccessNetwork,
		"POST /wallet/circle-init":              apiRouteAccessNetwork,
		"POST /wallet/circle-transfer-out":      apiRouteAccessNetwork,
		"POST /test/balance-drain":              apiRouteAccessNetwork,
		"POST /test/balance-restore":            apiRouteAccessNetwork,
		"GET /subscription/details":             apiRouteAccessNetwork,
		"POST /subscription/cancel":             apiRouteAccessNetwork,
		"POST /subscription/resume":             apiRouteAccessNetwork,
		// the change of a monthly card plan to yearly: what it costs, and the
		// charge (plan_change_api.go)
		"POST /subscription/stripe/plan-change/preview": apiRouteAccessNetwork,
		"POST /subscription/stripe/plan-change":         apiRouteAccessNetwork,
		"POST /device/add":                              apiRouteAccessNetwork,
		"POST /device/create-share-code":                apiRouteAccessNetwork,
		"GET /device/share-code/([^/]+)/qr.png":         apiRouteAccessNetwork,
		"POST /device/share-status":                     apiRouteAccessNetwork,
		"POST /device/confirm-share":                    apiRouteAccessNetwork,
		"GET /device/associations":                      apiRouteAccessNetwork,
		"POST /device/remove-association":               apiRouteAccessNetwork,
		"POST /device/set-association-name":             apiRouteAccessNetwork,
		"POST /sn/wallet/network-consent":               apiRouteAccessNetwork,
		// a proxy's OpenVPN profiles, as its WireGuard config above (api.go
		// CreateProxyOpenVpnProfile, RevokeProxyOpenVpnProfiles)
		"POST /network/proxy/openvpn-profile":        apiRouteAccessNetwork,
		"POST /network/proxy/openvpn-profile/revoke": apiRouteAccessNetwork,
		// the payout wallet disconnect and the account email change, network
		// credential only (api_sn_wallet_disconnect.go, api_email_change.go)
		"POST /sn/wallet/disconnect-code":   apiRouteAccessNetwork,
		"POST /sn/wallet/disconnect":        apiRouteAccessNetwork,
		"GET /auth/email-change":            apiRouteAccessNetwork,
		"POST /auth/email-change":           apiRouteAccessNetwork,
		"POST /auth/email-change/confirm":   apiRouteAccessNetwork,
		"POST /auth/email-change/cancel":    apiRouteAccessNetwork,
		"GET /sn/fleet/claim":               apiRouteAccessNetwork,
		"POST /sn/fleet/authorization":      apiRouteAccessNetwork,
		"POST /sn/fleet/hotkey-signatures":  apiRouteAccessNetwork,
		"POST /sn/fleet/top-up":             apiRouteAccessNetwork,
		"POST /sn/wallet/hotkey-consent":    apiRouteAccessNetwork,
		"POST /sn/wallet/hotkey-delegation": apiRouteAccessNetwork,
		"POST /account/api-key":             apiRouteAccessNetwork,
		"POST /account/api-key/remove":      apiRouteAccessNetwork,
		"GET /account/api-keys":             apiRouteAccessNetwork,
		// agent keys: the one-switch revoke, the caps, and each key's usage
		"POST /account/api-key/revoke": apiRouteAccessNetwork,
		"POST /account/api-key/policy": apiRouteAccessNetwork,
		"GET /account/usage":           apiRouteAccessNetwork,
		"POST /oauth/authorize":        apiRouteAccessNetwork,
		"POST /oauth/consent":          apiRouteAccessNetwork,
		// Pay with Gamma's automatic charge switches
		"GET /pay/gamma/settings":       apiRouteAccessNetwork,
		"POST /pay/gamma/settings":      apiRouteAccessNetwork,
		"GET /network/auth-keys":        apiRouteAccessNetwork,
		"POST /network/auth-keys":       apiRouteAccessNetwork,
		"POST /network/auth-key-revoke": apiRouteAccessNetwork,
		// names an auth key in bytes only the network's devices read, which a
		// device or ur.io sends with the network credential
		"POST /network/auth-key-name": apiRouteAccessNetwork,
		// ur.io's consent page reads and answers ur-cli's device grant with the
		// person's sign-in, as it does the two routes above (§7.8)
		"POST /oauth/device_consent": apiRouteAccessNetwork,
		"POST /oauth/device_approve": apiRouteAccessNetwork,
		// Account › Connected apps: the person's own sign-ins at the TLS edge and
		// its charge grants (server oauth/charge_grant.go), which tls-signin-sdk
		// calls
		"GET /oauth/charge-grants":        apiRouteAccessNetwork,
		"POST /oauth/charge-grant-revoke": apiRouteAccessNetwork,
		// BR5's Off cutover (QD-1868): TlsSignIn sends it with the person's network credential
		"POST /oauth/endpoint-charges-end": apiRouteAccessNetwork,

		// §7.5-§7.11's team routes (§7.17), sent by a person signed in to the
		// team through the Account and Team screens' SidecarTeam (sidecar_team.go,
		// api_team.go), as are GET /network/dns, GET /network/usage and the team's
		// checkout below. The server's role gate (TEAM-M6-03) checks that person's
		// role and answers a role that does not permit the route
		// RolePermissionRefused, a 403 that leaves the person signed in. The sdk
		// holds one network credential, the person's own, and never picks another
		// member's
		"POST /network/team-create":          apiRouteAccessNetwork,
		"POST /network/team-delete":          apiRouteAccessNetwork,
		"GET /network/members":               apiRouteAccessNetwork,
		"POST /network/member-invite":        apiRouteAccessNetwork,
		"GET /network/member-invites":        apiRouteAccessNetwork,
		"POST /network/member-invite-revoke": apiRouteAccessNetwork,
		"POST /network/member-remove":        apiRouteAccessNetwork,
		"POST /network/member-leave":         apiRouteAccessNetwork,
		"POST /network/member-suspend":       apiRouteAccessNetwork,
		"POST /network/member-restore":       apiRouteAccessNetwork,
		"POST /network/idp":                  apiRouteAccessNetwork,
		"POST /network/idp-secret":           apiRouteAccessNetwork,
		"POST /network/idp-key":              apiRouteAccessNetwork,
		"POST /network/idp-key-use":          apiRouteAccessNetwork,
		"POST /network/idp-remove":           apiRouteAccessNetwork,
		"POST /network/sso-required":         apiRouteAccessNetwork,
		"POST /network/member-readmit":       apiRouteAccessNetwork,
		"GET /network/domains":               apiRouteAccessNetwork,
		"POST /network/domain-add":           apiRouteAccessNetwork,
		"POST /network/domain-verify":        apiRouteAccessNetwork,
		"POST /network/domain-remove":        apiRouteAccessNetwork,
		"POST /network/scim-token":           apiRouteAccessNetwork,
		"GET /network/scim-changes":          apiRouteAccessNetwork,
		"GET /network/team-charges":          apiRouteAccessNetwork,
		"POST /network/team-charges":         apiRouteAccessNetwork,
		"POST /mail/disable":                 apiRouteAccessNetwork,
		"GET /oauth/applications":            apiRouteAccessNetwork,
		"POST /oauth/application-revoke":     apiRouteAccessNetwork,
		"GET /network/oauth-clients":         apiRouteAccessNetwork,
		"POST /network/oauth-clients":        apiRouteAccessNetwork,
		"POST /network/oauth-client-revoke":  apiRouteAccessNetwork,
		"GET /network/admin-events":          apiRouteAccessNetwork,
		"POST /network/audit-webhook":        apiRouteAccessNetwork,
		// AN-12's reads: a team's IdP, SCIM, domains and seats for its Owners
		// and Admins, and the networks the person signs in to, which every role
		// may read. The server takes no client token, API key or admin token on
		// either
		"GET /network/team-settings": apiRouteAccessNetwork,
		"GET /account/networks":      apiRouteAccessNetwork,
		"GET /account/removal-teams": apiRouteAccessNetwork,
		// a person's own sign-in, which every role may send (§7.5): the invitee's,
		// which joins it to a team from an invite, and the caller's, which buys it
		// a credential of another network it signs in to. The server takes no
		// client token, API key or admin token on either
		"POST /network/member-invite-accept": apiRouteAccessNetwork,
		"POST /auth/network-switch":          apiRouteAccessNetwork,

		// Web setup requires the signed-in network's billing contact. Reading
		// usage through GET /compute/paygo keeps the current credential.
		"POST /compute/paygo": apiRouteAccessNetwork,

		// §12.8's record API stays the console's and network credentials'. A
		// sidecar reads and writes its zone with a service token at /dns/ instead
		"GET /network/dns":                     apiRouteAccessNetwork,
		"POST /network/dns/connect":            apiRouteAccessNetwork,
		"POST /network/dns/dmarc-manage":       apiRouteAccessNetwork,
		"POST /network/dns/records":            apiRouteAccessNetwork,
		"POST /network/dns/label-reclaim":      apiRouteAccessNetwork,
		"POST /network/dns/alias-claim":        apiRouteAccessNetwork,
		"POST /network/dns/alias-release":      apiRouteAccessNetwork,
		"POST /network/dns/custom-host-add":    apiRouteAccessNetwork,
		"POST /network/dns/custom-host-remove": apiRouteAccessNetwork,

		// the owner's or a Team admin's act that turns the mail on again after
		// POST /mail/disable (§15.15)
		"POST /mail/enable-again": apiRouteAccessNetwork,

		// a Team admin's direct MX (§15.4, §15.15), an outward action, while
		// POST /mail/enable and GET /mail/status take a device's client token
		"POST /mail/direct-mx":   apiRouteAccessNetwork,
		"DELETE /mail/direct-mx": apiRouteAccessNetwork,
		// an Owner's or Admin's appeals and the network's abuse cases, never a
		// client token (§14.8, §21.8, §21.16), while GET /smtp/status and
		// GET /abuse/status take one
		"POST /smtp/appeal":  apiRouteAccessNetwork,
		"GET /abuse/cases":   apiRouteAccessNetwork,
		"POST /abuse/appeal": apiRouteAccessNetwork,
		// the network's usage and a team's checkout (§20.14). A device reads its
		// network's limits at GET /sidecar/limits with its client token
		"GET /network/usage":             apiRouteAccessNetwork,
		"POST /network/team-checkout":    apiRouteAccessNetwork,
		"GET /network/team-billing":      apiRouteAccessNetwork,
		"POST /network/team-seats-quote": apiRouteAccessNetwork,
		"POST /network/team-seats":       apiRouteAccessNetwork,
		// Both choices for the Team launch notice require the network credential.
		"POST /team-launch/notice": apiRouteAccessNetwork,
		// the network's name, a claim on one and the holder's answer to a claim
		// (DESIGN-NAMES.md): a person's acts, never a device's
		"GET /network/name":               apiRouteAccessNetwork,
		"POST /network/name/x-start":      apiRouteAccessNetwork,
		"POST /network/name/x-finish":     apiRouteAccessNetwork,
		"POST /network/name/claim":        apiRouteAccessNetwork,
		"POST /network/name/claim-cancel": apiRouteAccessNetwork,
		"POST /network/name/hand-over":    apiRouteAccessNetwork,
		"POST /network/name/object":       apiRouteAccessNetwork,
		"POST /network/name/show-handle":  apiRouteAccessNetwork,
	}
})

type apiAdminRoutePattern struct {
	method  string
	pattern *regexp.Regexp
	access  apiRouteAccess
}

// the admin routes with a path parameter, matched the way the server's router
// matches a route (an anchored regexp). Compiled on first use, so they are not
// carried from init (the ios network extension's memory budget). Read-only once
// returned.
var apiAdminRoutePatterns = sync.OnceValue(func() []apiAdminRoutePattern {
	patterns := []apiAdminRoutePattern{}
	for route, access := range apiAdminRouteAccess() {
		method, pattern, _ := strings.Cut(route, " ")
		if regexp.QuoteMeta(pattern) == pattern {
			continue
		}
		patterns = append(patterns, apiAdminRoutePattern{
			method:  method,
			pattern: regexp.MustCompile("^" + pattern + "$"),
			access:  access,
		})
	}
	return patterns
})

// apiSessionRenewingRoutes carry the network credential when the API holds
// one, and no credential otherwise: never the device's client token. The
// server signs a session in for each, and reads an optional bearer to renew
// that sign-in's session instead (2026-11-18): an add-sign-in's verify sent
// with the sign-in renews it, where one sent with none minted a session that
// nothing used, counted against the account's cap. A sign-in's own verify
// (signed out) sends none, and gets a session of its own. The other routes here
// take the same choice of credential for their own reason.
var apiSessionRenewingRoutes = map[string]bool{
	"POST /auth/verify": true,
	// a claim by rights, a report and a case are for somebody signed in and
	// somebody who isn't. The server reads who is asking where a person says it,
	// and never from a device
	"POST /names/claim":    true,
	"POST /names/report":   true,
	"POST /names/case":     true,
	"POST /names/case-act": true,
}

func apiRouteAccessFor(method string, path string) apiRouteAccess {
	if access, ok := apiAdminRouteAccess()[method+" "+path]; ok {
		return access
	}
	for _, route := range apiAdminRoutePatterns() {
		if route.method == method && route.pattern.MatchString(path) {
			return route.access
		}
	}
	return apiRouteAccessClient
}

// every API key starts with this. The server authenticates an API key as the
// network without reading it as a JWT.
const apiKeyPrefix = "urn_"

func unverifiedCredentialClaims(byJwt string) (gojwt.MapClaims, bool) {
	if byJwt == "" || strings.HasPrefix(byJwt, apiKeyPrefix) {
		return nil, false
	}
	claims := gojwt.MapClaims{}
	if _, _, err := gojwt.NewParser().ParseUnverified(byJwt, claims); err != nil {
		return nil, false
	}
	return claims, true
}

// credentialNamesClient reports whether a credential is a client token: a JWT
// whose claims, read without verifying the signature, name a client. The
// server's gate reads a bearer the same way (jwt.ByJwtNamesClientUnverified).
func credentialNamesClient(byJwt string) bool {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok {
		return false
	}
	clientId, present := claims["client_id"]
	return present && clientId != nil
}

// isNetworkCredential reports whether the server would take a credential as
// the network's own rather than a client's: a network token, an API key, or
// anything else that does not name a client
func isNetworkCredential(byJwt string) bool {
	return byJwt != "" && !credentialNamesClient(byJwt)
}

// credentialNetworkId is the network a JWT names, read unverified. Only the
// server knows the network of an API key.
func credentialNetworkId(byJwt string) (connect.Id, bool) {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok {
		return connect.Id{}, false
	}
	value, ok := claims["network_id"].(string)
	if !ok {
		return connect.Id{}, false
	}
	networkId, err := connect.ParseId(value)
	if err != nil || networkId == (connect.Id{}) {
		return connect.Id{}, false
	}
	return networkId, true
}

// credentialMemberId reads the person a credential acts as in its network,
// without verifying it: its member_id, or its user_id in a personal network,
// whose credentials have no member_id. An owner keeps that id as the member's
// when the network becomes a team in place. A member_id that is no id, null
// too, names nobody, as the core reads it: it is never read as the user's.
func credentialMemberId(byJwt string) (connect.Id, bool) {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok {
		return connect.Id{}, false
	}
	value, ok := claims["member_id"]
	if !ok {
		value = claims["user_id"]
	}
	text, _ := value.(string)
	memberId, err := connect.ParseId(text)
	if err != nil || memberId == (connect.Id{}) {
		return connect.Id{}, false
	}
	return memberId, true
}

// credentialNamesTeam is whether a credential signs in a Team's member, without
// verifying it: only those have a member_id. False says nothing: a Team's owner
// may still hold the credential of the time before it was a Team.
func credentialNamesTeam(byJwt string) bool {
	claims, ok := unverifiedCredentialClaims(byJwt)
	return ok && claims["member_id"] != nil
}

// sameNetworkOrUnknown is false only when both credentials name a network and
// the networks differ
func sameNetworkOrUnknown(a string, b string) bool {
	aNetworkId, aOk := credentialNetworkId(a)
	bNetworkId, bOk := credentialNetworkId(b)
	return !aOk || !bOk || aNetworkId == bNetworkId
}

// An explicit login replaces the whole session, so it also replaces the
// network credential: the login itself when it is one, else none. A client
// token that a caller sets with SetByJwt never inherits an earlier login's.
// No LocalState backs the login until a device starts from one, so renewal
// waits for that. Callers hold authMutationLock and mutex.
func (self *Api) setLoginNetworkByJwtWithLock(byJwt string) {
	self.endClientSignInWithLock()
	if isNetworkCredential(byJwt) {
		self.networkByJwt = byJwt
	} else {
		self.networkByJwt = ""
	}
	self.networkByJwtStore = nil
	self.networkByJwtSessionOnly = false
	self.networkByJwtRejected = ""
	self.networkCredentialChangedWithLock()
}

// Keeps the network credential beside the client token a device installs.
// A device started after a relaunch adopts the sign-in token its LocalState
// pairs with the client (the apps save both at sign-in), unless the API
// already holds the login's. A network credential of another network than the
// device's client is dropped rather than sent for it, and one the server
// rejected is not adopted again. The LocalState backs the kept credential, and
// renews it, when it stores exactly that token beside the device's client
// token (api_network_credential_renewal.go). A LocalState that keeps the
// network credential for the session only (SessionOnlyNetworkCredential)
// backs none: the credential the API holds is renewed in memory and never
// written back, and after a relaunch there is none to adopt, except one from
// before that rule whose account isn't known to have a sign-in method yet
// (settleStoredSignIn). Reports whether
// the kept credential or its backing changed. Callers hold authMutationLock,
// the LocalState auth lock and mutex.
func (self *Api) keepNetworkByJwtForDeviceWithLock(prepared *deviceAuthStartup, deviceByJwt string) bool {
	self.keepClientSignInWithLock(prepared.localState, deviceByJwt)
	networkByJwt := self.networkByJwt
	networkByJwtStore := self.networkByJwtStore
	networkByJwtSessionOnly := self.networkByJwtSessionOnly
	if !sameNetworkOrUnknown(self.networkByJwt, deviceByJwt) {
		self.networkByJwt = ""
	}
	if self.networkByJwt == "" && prepared.localState != nil {
		storedByJwt := prepared.state.ByJwt
		// shipped Apple extensions stored their client token as by_jwt
		// (selectStartupClientJwt); a client token is never adopted
		if isNetworkCredential(storedByJwt) && sameNetworkOrUnknown(storedByJwt, deviceByJwt) &&
			storedByJwt != self.networkByJwtRejected {
			self.networkByJwt = storedByJwt
		}
	}
	self.networkByJwtStore = nil
	self.networkByJwtSessionOnly = false
	if prepared.localState != nil && self.networkByJwt != "" && credentialNamesClient(deviceByJwt) {
		if prepared.state.ByJwt == self.networkByJwt && prepared.localState.keepsNetworkCredentialBesideDeviceWithLock() {
			// also a session-only store's, until its account is known to have a sign-in method (settleStoredSignIn);
			// a sign-in of now leaves such a store as the device's token goes in, and is renewed in memory
			self.networkByJwtStore = prepared.localState
		} else if prepared.localState.sessionOnlyNetworkCredential() {
			self.networkByJwtSessionOnly = true
		}
	}
	if self.networkByJwt == networkByJwt && self.networkByJwtStore == networkByJwtStore &&
		self.networkByJwtSessionOnly == networkByJwtSessionOnly {
		return false
	}
	self.networkCredentialChangedWithLock()
	return true
}

// networkCredentialChangedWithLock starts a new generation of the kept network
// credential: a renewal that read the old one is discarded, and renewal of a
// new credential starts over. Callers hold mutex.
func (self *Api) networkCredentialChangedWithLock() {
	self.networkByJwtGeneration += 1
	self.networkRenewalHalted = false
}

// networkCredential is the API's current credential when that is a network
// credential, else the one it kept beside a device's client token
func (self *Api) networkCredential() string {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.networkCredentialWithLock()
}

func (self *Api) networkCredentialWithLock() string {
	if isNetworkCredential(self.byJwt) {
		return self.byJwt
	}
	return self.networkByJwt
}

// HasNetworkCredential reports whether the API can make the calls that
// administer the network or the account. Without a network credential they
// fail with ErrNetworkCredentialRequired, for example on a device that an
// embed backend provisioned with only a client token.
func (self *Api) HasNetworkCredential() bool {
	return self.networkCredential() != ""
}

// apiRequestPath is the route path of a request to this API, without its query,
// or false for a url outside this API
func (self *Api) apiRequestPath(requestUrl string) (string, bool) {
	baseUrl := strings.TrimRight(self.apiUrl, "/")
	if baseUrl == "" || !strings.HasPrefix(requestUrl, baseUrl+"/") {
		return "", false
	}
	path := requestUrl[len(baseUrl):]
	if i := strings.IndexAny(path, "?#"); 0 <= i {
		path = path[:i]
	}
	return path, true
}

// requestByJwt is the credential a request carries. A route that administers
// the network carries the network credential, even when the caller read the
// device's client token; a session-renewing route (apiSessionRenewingRoutes)
// carries the network credential or none; every other request carries byJwt
// unchanged. Without the network credential an admin request is refused
// before anything is sent, so the refusal is marked as one
// (connect.RequestNotSentError): a keyed call's operation ends with it at
// once, rather than retrying it as an unknown outcome until its deadline.
func (self *Api) requestByJwt(method string, requestUrl string, byJwt string) (string, error) {
	path, ok := self.apiRequestPath(requestUrl)
	if ok && apiSessionRenewingRoutes[method+" "+path] {
		if isNetworkCredential(byJwt) {
			return byJwt, nil
		}
		return self.networkCredential(), nil
	}
	if !ok || apiRouteAccessFor(method, path) == apiRouteAccessClient {
		return byJwt, nil
	}
	if isNetworkCredential(byJwt) {
		return byJwt, nil
	}
	if networkByJwt := self.networkCredential(); networkByJwt != "" {
		return networkByJwt, nil
	}
	return "", &connect.RequestNotSentError{Err: fmt.Errorf("%w: %s %s", ErrNetworkCredentialRequired, method, path)}
}

// The request seams every API call goes through. Each sends the credential
// requestByJwt selects for its route over the installed transport. A confirmed
// rejection of the network credential it sent rejects that credential, with
// the response's cause (api_auth_logout_cause.go). Each reports its result to
// the can't-reach rule (cant_reach.go), for which an answer ends a run of
// failures.

// An invocation-bound request supplies its credential generation so dispatch
// cannot attribute its rejection to a later sign-in with equal token bytes.
func (self *Api) getHttpPostRaw(expectedNetworkGeneration ...uint64) connect.HttpPostRawFunction {
	return self.getHttpPostRawWithAdmission(nil, expectedNetworkGeneration...)
}

// The optional admission runs after request preparation, at the boundary to
// the transport. It returns before the transport runs.
func (self *Api) getHttpPostRawWithAdmission(admit func(context.Context) error, expectedNetworkGeneration ...uint64) connect.HttpPostRawFunction {
	httpPostRaw := self.transportHttpPostRaw()
	return func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
		byJwt, err := self.requestByJwt(http.MethodPost, requestUrl, byJwt)
		if err != nil {
			return nil, err
		}
		// a sidecar's token mints only with its proof (api_dpop.go)
		proof, err := self.dpopProof(http.MethodPost, requestUrl, byJwt)
		if err != nil {
			return nil, err
		}
		target, tracked := self.networkRequestTarget(byJwt)
		if 0 < len(expectedNetworkGeneration) && target.generation != expectedNetworkGeneration[0] {
			tracked = false
		}
		ctx = self.clientInfoContext(ctx)
		var result []byte
		var requestErr error
		if admit != nil {
			if err := admit(ctx); err != nil {
				return nil, err
			}
		}
		if proof != "" {
			result, requestErr = self.transportHttpDpopRaw()(ctx, http.MethodPost, requestUrl, requestBodyBytes, byJwt, proof)
		} else {
			result, requestErr = httpPostRaw(ctx, requestUrl, requestBodyBytes, byJwt)
		}
		noteCantReachApiResult(requestErr)
		if requestErr == nil {
			self.noteBalanceNews(http.MethodPost, requestUrl)
		}
		if tracked && ConfirmedClientRefreshRejection(requestErr) {
			if self.rejectNetworkCredential(target, confirmedRejectionCause(requestErr)) {
				requestErr = errors.Join(requestErr, self.GetCredentialPersistenceError())
			}
		}
		return result, requestErr
	}
}

// A read bound to an invocation can supply the network credential generation
// it captured, so a rejection cannot end a later sign-in with equal bytes.
func (self *Api) getHttpGetRaw(expectedNetworkGeneration ...uint64) connect.HttpGetRawFunction {
	return self.getHttpGetRawWithAdmission(nil, expectedNetworkGeneration...)
}

func (self *Api) getHttpGetRawWithAdmission(admit func(context.Context) error, expectedNetworkGeneration ...uint64) connect.HttpGetRawFunction {
	httpGetRaw := self.transportHttpGetRaw()
	return func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		byJwt, err := self.requestByJwt(http.MethodGet, requestUrl, byJwt)
		if err != nil {
			return nil, err
		}
		// a sidecar's token renews only with its proof (api_dpop.go)
		proof, err := self.dpopProof(http.MethodGet, requestUrl, byJwt)
		if err != nil {
			return nil, err
		}
		target, tracked := self.networkRequestTarget(byJwt)
		if 0 < len(expectedNetworkGeneration) && target.generation != expectedNetworkGeneration[0] {
			tracked = false
		}
		ctx = self.clientInfoContext(ctx)
		var result []byte
		var requestErr error
		if admit != nil {
			if err := admit(ctx); err != nil {
				return nil, err
			}
		}
		if proof != "" {
			result, requestErr = self.transportHttpDpopRaw()(ctx, http.MethodGet, requestUrl, nil, byJwt, proof)
		} else {
			result, requestErr = httpGetRaw(ctx, requestUrl, byJwt)
		}
		noteCantReachApiResult(requestErr)
		if requestErr == nil {
			self.noteBalanceNews(http.MethodGet, requestUrl)
		}
		if tracked && ConfirmedClientRefreshRejection(requestErr) {
			if self.rejectNetworkCredential(target, confirmedRejectionCause(requestErr)) {
				requestErr = errors.Join(requestErr, self.GetCredentialPersistenceError())
			}
		}
		return result, requestErr
	}
}

func (self *Api) getHttpPostStreamRaw() connect.HttpPostStreamRawFunction {
	httpPostStreamRaw := self.transportHttpPostStreamRaw()
	return func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
		byJwt, err := self.requestByJwt(http.MethodPost, requestUrl, byJwt)
		if err != nil {
			return nil, err
		}
		target, tracked := self.networkRequestTarget(byJwt)
		ctx = self.clientInfoContext(ctx)
		result, requestErr := httpPostStreamRaw(ctx, requestUrl, body, byJwt)
		noteCantReachApiResult(requestErr)
		if tracked && ConfirmedClientRefreshRejection(requestErr) {
			if self.rejectNetworkCredential(target, confirmedRejectionCause(requestErr)) {
				requestErr = errors.Join(requestErr, self.GetCredentialPersistenceError())
			}
		}
		return result, requestErr
	}
}
