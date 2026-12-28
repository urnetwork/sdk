//go:build !ios_extension && !js

package sdk

// sidecar_tls_sign_in_daemon.go -- the sign-in of public names in an app (sidecar_tls_sign_in.go): over the core in this
// process or over ur daemon, which `ur bridge public-tls` acts on, and with the network sign-in that Connected apps holds.

import (
	"context"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// An app confirmed a save itself, so nobody is asked while it runs.
const sidecarTlsSignInConfirmWait time.Duration = 0

// The sign-in core and the network reader of a Sidecar's backends: the local core's, the daemon's, or none once it
// closed. Called with the Sidecar's stateLock held, so it reads the fields directly.
func sidecarTlsSignInCoreOfWithLock(self *Sidecar) (sidecarTlsSignInCore, func() (string, uint64)) {
	switch {
	case self.closed:
	case self.local != nil:
		return &sidecarTlsSignInLocalCore{local: self.local}, sidecarConnectedAppsLocalNetwork(self.local)
	case self.remote != nil:
		return &sidecarTlsSignInRemoteCore{remote: self.remote}, sidecarTlsSignInRemoteNetwork(self.remote)
	}
	return &sidecarTlsSignInNoCore{}, func() (string, uint64) { return "", 0 }
}

// The core in this process, whose events a change of network comes with; nil over ur daemon.
func sidecarTlsSignInLocalWithLock(self *Sidecar) *sidecar.Sidecar {
	return self.local
}

// The daemon's side: its tls methods on the network the call names, the writes sent confirmed.
type sidecarTlsSignInRemoteCore struct {
	remote sidecarBackend
}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInRemoteCore) state(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
	reply := &sidecar.TlsSignInState{}
	params := &sidecarControlTlsSignInStateParams{Network: network}
	if err := self.remote.call(ctx, sidecarControlMethodTlsSignInState, params, false, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed.
func (self *sidecarTlsSignInRemoteCore) setRoutes(ctx context.Context, network string, name string, routes []sidecar.TlsSignInRoute) (*sidecar.TlsSignInRulesResult, error) {
	reply := &sidecar.TlsSignInRulesResult{}
	params := &sidecarControlTlsSetRoutesParams{Network: network, Name: name, Routes: routes}
	if err := sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodTlsSetRoutes, params, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed.
func (self *sidecarTlsSignInRemoteCore) setInvites(ctx context.Context, network string, name string, invites []string) (*sidecar.TlsSignInRulesResult, error) {
	reply := &sidecar.TlsSignInRulesResult{}
	params := &sidecarControlTlsSetInvitesParams{Network: network, Name: name, Invites: invites}
	if err := sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodTlsSetInvites, params, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed.
func (self *sidecarTlsSignInRemoteCore) setSignIn(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, audience string, visitorPays string, openRoutes bool) (*sidecarTlsSignInRefile, error) {
	reply := &sidecarControlTlsSetSignInReply{}
	params := &sidecarControlTlsSetSignInParams{Network: network, Name: endpoint.Name, Audience: audience, VisitorPays: visitorPays, OpenRoutes: openRoutes}
	if err := sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodTlsSetSignIn, params, reply); err != nil {
		return nil, err
	}
	return reply.refile()
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed.
func (self *sidecarTlsSignInRemoteCore) chargesEnded(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, grantId string) error {
	params := &sidecarControlTlsChargesEndedParams{Network: network, Name: endpoint.Name, GrantId: grantId}
	return self.remote.call(ctx, sidecarControlMethodTlsChargesEnded, params, true, &struct{}{})
}

// The paired network the daemon's calls name, its revision moving each time the pairing names another. Sampled under
// the controller's stateLock, as the local reader is.
func sidecarTlsSignInRemoteNetwork(remote sidecarBackend) func() (string, uint64) {
	var selected string
	var revision uint64
	return func() (string, uint64) {
		if current := sidecarSupportNetwork(remote); current != selected {
			selected = current
			revision++
		}
		return selected, revision
	}
}

// Has Connected apps hold api while a screen changes a name's sign-in with it.
func sidecarBridgeHoldSignIn(owner *Sidecar, api *Api) (release func()) {
	return owner.ConnectedApps().holdApi(api)
}

// The person's network sign-in, which ends an endpoint's charges at api.
type sidecarTlsSignInPayer struct {
	api *Api
}

// The one that the Sidecar's Connected apps holds (its SetApi): BR5 takes no credential of its own (the plan's
// section 5). nil for none.
func (self *SidecarTlsSignIn) payer() *sidecarTlsSignInPayer {
	self.stateLock.Lock()
	owner := self.owner
	self.stateLock.Unlock()
	if owner == nil {
		return nil
	}
	owner.stateLock.Lock()
	apps := owner.connectedApps
	owner.stateLock.Unlock()
	if apps == nil {
		return nil
	}
	apps.stateLock.Lock()
	api := apps.api
	apps.stateLock.Unlock()
	if api == nil {
		return nil
	}
	return &sidecarTlsSignInPayer{api: api}
}

// One request to end an endpoint's charges, with the sign-in as it is now, or why it is not networkId's own.
func (self *sidecarTlsSignInPayer) chargesEnd(networkId string) (func(ctx context.Context, body []byte) ([]byte, error), string) {
	if self == nil {
		return nil, "Visitors pay nothing for new connections now. Sign in under Connected apps, then change it again here to end the charges visitors already agreed to."
	}
	session := self.api.captureTeamMemberSession()
	claims, valid := unverifiedCredentialClaims(session.target.byJwt)
	credentialNetworkId, _ := claims["network_id"].(string)
	if !valid || claims["client_id"] != nil || credentialNetworkId == "" || !strings.EqualFold(credentialNetworkId, networkId) {
		return nil, "The sign-in under Connected apps is not this network's own. Sign in to this network, then change it again here."
	}
	return func(ctx context.Context, body []byte) ([]byte, error) {
		return session.send(ctx, session.api.apiUrl+apiEndpointChargesEndPath, body)
	}, ""
}
