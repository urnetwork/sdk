//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_tls_sign_in_page_js.go -- the sign-in of public names on ur.io (sidecar_tls_sign_in.go), over the Worker's
// core. A browser publishes no name: the device of the person's own that does changes its sign-in, and a name's routes
// and invited accounts are the network's rules, which the browser saves with the person's passkey.

import (
	"context"
	"net/http"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The core asks for the passkey while it saves the rules, for up to two minutes.
const sidecarTlsSignInConfirmWait = 2 * time.Minute

// The page's own request that ends an endpoint's charges (networkAsks in sidecar.ur.io's loader.js).
const sidecarPageNetworkChargesEnd = "endpoint_charges_end"

// The sign-in core and the network reader of the Worker's core, or none once the Sidecar closed. Called with the
// Sidecar's stateLock held.
func sidecarTlsSignInCoreOfWithLock(self *Sidecar) (sidecarTlsSignInCore, func() (string, uint64)) {
	if self.closed || self.core == nil {
		return &sidecarTlsSignInNoCore{}, func() (string, uint64) { return "", 0 }
	}
	return &sidecarTlsSignInLocalCore{local: self.core}, sidecarConnectedAppsLocalNetwork(self.core)
}

func sidecarTlsSignInLocalWithLock(self *Sidecar) *sidecar.Sidecar {
	return self.core
}

// The page holds the person's sign-in itself.
func sidecarBridgeHoldSignIn(owner *Sidecar, api *Api) (release func()) {
	return func() {}
}

// The person's sign-in to ur.io, which stays in the page and ends an endpoint's charges at api from there.
type sidecarTlsSignInPayer struct {
	network SidecarPageNetwork
}

// nil where the page makes no request.
func (self *SidecarTlsSignIn) payer() *sidecarTlsSignInPayer {
	self.stateLock.Lock()
	owner := self.owner
	self.stateLock.Unlock()
	if owner == nil {
		return nil
	}
	network := owner.pageNetwork()
	if network == nil {
		return nil
	}
	return &sidecarTlsSignInPayer{network: network}
}

// One request to end an endpoint's charges. The page answers only for the sign-in whose Worker this is, and api ends
// charges in that person's network alone, whatever host is named.
func (self *sidecarTlsSignInPayer) chargesEnd(networkId string) (func(ctx context.Context, body []byte) ([]byte, error), string) {
	if self == nil {
		return nil, "Visitors pay nothing for new connections now. Open this page again to end the charges visitors already agreed to."
	}
	return func(ctx context.Context, body []byte) ([]byte, error) {
		status, answer, err := self.network.Ask(ctx, sidecarPageNetworkChargesEnd, body)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, &connect.HttpStatusError{StatusCode: status, Body: answer}
		}
		return answer, nil
	}, ""
}
