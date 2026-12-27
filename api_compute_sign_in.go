//go:build !sidecar_page

package sdk

// The compute calls of a network whose log is on its own devices: Community, and a Pro network whose store is at home
// (sidecar DESIGN-COMPUTE §14.3, D-CACL-9). api holds no projection there that names the owner's devices, so it
// answers a device's client token neither the charges, a statement, the spend view nor the compute terms, and takes
// neither a purchase, a redemption, a refund nor an acceptance from one. It takes the owner's own sign-in, the network
// credential this Api keeps beside the device's client token (api_network_credential.go).
//
// Each call goes out as it always did. Only where api refuses a client token with a code that says it cannot tell the
// person, and says that it takes the owner's sign-in (owner_sign_in: in the refusal itself for the app's own client,
// which is no Sidecar's, else in the plan sheet, GET /compute/tiers, read with the same token), does the call go once
// more, with the network credential. On a hosted network no call carries another credential than before,
// and a refusal there costs an Api that holds the network credential that one more read. A refused call did nothing, so
// an act is done once. The credential is sent by this Api alone: neither the Sidecar nor a daemon is given it (I-6).

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/urnetwork/connect"
)

// The codes api refuses a client token with where it cannot tell the device for its owner's.
var computeSignInRefusalCodes = []string{
	"consented_device_required", "may_not_see", "may_not_buy", "role_required", "credential_refused",
}

// The captured network credential where it is networkId's own sign-in; nil where the Api holds none, an API key, which
// names no network, or another network's.
func (self *Api) computeSignInSession(networkId connect.Id) *apiTeamMemberSession {
	session := self.captureTeamMemberSession()
	signedIn, ok := credentialNetworkId(session.target.byJwt)
	if !ok || signedIn != networkId || !isNetworkCredential(session.target.byJwt) {
		return nil
	}
	return session
}

// The sign-in a call that api refused byJwt with err goes out with once more (the file's comment); nil where the refusal stands.
func (self *Api) computeSignInFor(ctx context.Context, byJwt string, err error) *apiTeamMemberSession {
	var refusal *ComputeApiError
	if isNetworkCredential(byJwt) || !errors.As(err, &refusal) || !slices.Contains(computeSignInRefusalCodes, refusal.Code) {
		return nil
	}
	networkId, ok := credentialNetworkId(byJwt)
	if !ok {
		return nil
	}
	session := self.computeSignInSession(networkId)
	if session == nil || refusal.ownerSignIn {
		return session
	}
	body, err := self.getHttpGetRaw()(ctx, self.apiUrl+"/compute/tiers", byJwt)
	tiers := struct {
		OwnerSignIn bool `json:"owner_sign_in"`
	}{}
	if err != nil || json.Unmarshal(body, &tiers) != nil || !tiers.OwnerSignIn {
		return nil
	}
	return session
}

// One compute call with the captured sign-in, a nil body selecting GET: its answer, or its refusal as computeApiResultOf
// reads one. api's confirmed rejection of the sign-in ends it, as any admin call's does.
func (self *apiTeamMemberSession) sendCompute(ctx context.Context, requestUrl string, requestBody []byte) (*ComputeApiResult, error) {
	body, err := self.send(ctx, requestUrl, requestBody)
	if err != nil && ConfirmedClientRefreshRejection(err) {
		self.api.rejectNetworkCredential(self.target, confirmedRejectionCause(err))
	}
	return computeApiResultOf(body, err)
}
