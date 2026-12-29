//go:build !ios_extension && !js

// Compute() on a network whose log is on its own devices: Community, and a Pro network whose store is at home
// (DESIGN-COMPUTE §14.3, D-CACL-9). api cannot tell a device there for its owner's, so it takes the owner's own sign-in
// for the charges, a statement, the spend view, the terms, a purchase, a redemption and an acceptance:
//
//	SetApi(api)   the app's own Api, holding the person's sign-in, as Team().SetApi takes it. With none, api's refusal
//	              reaches the app as it did
//	a call        the core, or the daemon, sends it with the device's token first, as on every network. Where api refuses
//	              that with a code that says it cannot tell the person, and its plan sheet then says that it takes the
//	              owner's sign-in, the Api sends it once more with the network credential, where that is this network's
//	a view        what api answered goes to the core or the daemon to be checked and named, as one it fetched itself
//	may_buy       Balance and Tiers say whether the person may buy, which is their sign-in's to say there
//
// The network credential stays in the Api: neither the core, where agents and harness tools run on the same client, nor
// a daemon is given it (I-6). A hosted network's calls send what they always did.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Whether a sign-in may buy, as api last answered it: kept while the app's Api holds the same one, so a balance that is
// read again asks once.
type sidecarComputeSignInRight struct {
	api        *Api
	generation uint64
	network    string
	mayBuy     bool
}

// Sets the app's own Api, whose network credential the calls api takes from the owner alone go out with (the file's
// comment). nil clears it.
func (self *SidecarCompute) SetApi(api *Api) {
	trace(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		if self.api != api {
			self.api, self.signInRight = api, nil
		}
	})
}

func (self *SidecarCompute) currentApi() *Api {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.api
}

// The network the calls are for: the core's own, or the daemon's as it names it.
func (self *SidecarCompute) networkText() string {
	if self.args.remote != nil {
		return sidecarSupportNetwork(self.args.remote)
	}
	if self.args.local != nil {
		if networkId := self.args.local.NetworkId(); networkId != nil {
			return networkId.String()
		}
	}
	return ""
}

// The person's sign-in for the network plans, a device's own read of them, are of; nil where api doesn't ask for it, or
// the app's Api holds none of that network's.
func (self *SidecarCompute) signInOf(plans *sidecar.ComputeTiers) *apiTeamMemberSession {
	api := self.currentApi()
	if api == nil || plans == nil || !plans.OwnerSignIn || plans.NetworkId == nil {
		return nil
	}
	return api.computeSignInSession(connect.Id(*plans.NetworkId))
}

// The person's sign-in for the call api refused the device with refusal, and its network; nil where the refusal stands.
func (self *SidecarCompute) signInFor(ctx context.Context, refusal *sidecarComputeRefusal) (*apiTeamMemberSession, *sidecar.Id) {
	if refusal == nil || !slices.Contains(computeSignInRefusalCodes, refusal.Code) {
		return nil, nil
	}
	if api := self.currentApi(); api == nil || !api.HasNetworkCredential() {
		return nil, nil
	}
	_, plans, err := self.deviceTiers(ctx)
	if err != nil {
		return nil, nil
	}
	if session := self.signInOf(plans); session != nil {
		return session, plans.NetworkId
	}
	return nil, nil
}

// One call with the person's sign-in, a nil body selecting GET: api's answer, or its refusal as the core's client
// answers one, so every caller reads both alike.
func (self *SidecarCompute) sendSignedIn(ctx context.Context, session *apiTeamMemberSession, method string, path string, query string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, self.settings.SignInTimeout)
	defer cancel()
	requestUrl := session.api.apiUrl + path
	if query != "" {
		requestUrl += "?" + query
	}
	result, err := session.sendCompute(ctx, requestUrl, body)
	var refusal *ComputeApiError
	if errors.As(err, &refusal) {
		return nil, &sidecar.SidecarApiError{
			Route: method + " " + path, Status: refusal.StatusCode, Code: refusal.Code,
			RetryAfterMs: uint32(min(refusal.RetryAfterMs, math.MaxUint32)), MaxNanoUsd: refusal.MaxNanoUsd,
		}
	}
	if err != nil {
		return nil, err
	}
	return []byte(result.Json), nil
}

// The refusal as the core's client answers one.
func sidecarComputeRefusalApiError(refusal *sidecarComputeRefusal) error {
	return &sidecar.SidecarApiError{Status: http.StatusForbidden, Code: refusal.Code, RetryAfterMs: refusal.RetryAfterMs, MaxNanoUsd: refusal.MaxNanoUsd}
}

// Sends the act api refused the device with refusal, args its body, with the person's sign-in; refusal, as an error,
// where it stands.
func (self *SidecarCompute) actSignedIn(ctx context.Context, refusal *sidecarComputeRefusal, path string, args any) ([]byte, error) {
	session, _ := self.signInFor(ctx, refusal)
	if session == nil {
		return nil, sidecarComputeRefusalApiError(refusal)
	}
	body, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	return self.sendSignedIn(ctx, session, http.MethodPost, path, "", body)
}

// Reads the view command names with the person's sign-in; nil with no error where refusal, api's to the device, stands.
func (self *SidecarCompute) viewSignedIn(ctx context.Context, refusal *sidecarComputeRefusal, commandOf func(networkId sidecar.Id) (*sidecar.AdminCommand, error)) (*sidecar.AdminCommand, []byte, error) {
	session, networkId := self.signInFor(ctx, refusal)
	if session == nil {
		return nil, nil, nil
	}
	return self.viewWith(ctx, session, networkId, commandOf)
}

// Reads the view command names with the person's sign-in for the network of networkId.
func (self *SidecarCompute) viewWith(ctx context.Context, session *apiTeamMemberSession, networkId *sidecar.Id,
	commandOf func(networkId sidecar.Id) (*sidecar.AdminCommand, error)) (*sidecar.AdminCommand, json.RawMessage, error) {
	command, err := commandOf(*networkId)
	if err != nil {
		return nil, nil, err
	}
	view, err := sidecar.ParseComputeViewCommand(command.Path, command.Body)
	if err != nil {
		return nil, nil, err
	}
	body, err := self.sendSignedIn(ctx, session, command.Method, command.Path, view.Query.Encode(), nil)
	if err != nil {
		return nil, nil, err
	}
	if self.args.local != nil {
		if current := self.args.local.NetworkId(); current == nil || *current != *networkId {
			return nil, nil, fmt.Errorf("%w: the network changed during the read", errSidecarComputeRequest)
		}
	}
	return command, body, nil
}

// A view as JSON: read asks the core, in a ctx that may hold api's answer, or the daemon, to which it hands that answer.
// Both first read with the device's token, answer nil; where api refuses that and takes the person's sign-in, read is
// asked once more with what api answered the sign-in.
func (self *SidecarCompute) readView(ctx context.Context, read func(ctx context.Context, answer json.RawMessage) (string, error), commandOf func(networkId sidecar.Id) (*sidecar.AdminCommand, error)) (string, error) {
	word, err := read(ctx, nil)
	if err != nil {
		return "", err
	}
	refusal := sidecarComputeRemoteRefusal(word)
	if refusal == nil {
		return word, nil
	}
	command, body, err := self.viewSignedIn(ctx, refusal, commandOf)
	if err != nil {
		return sidecarComputeJson(nil, err)
	}
	if command == nil {
		return word, nil
	}
	if self.args.remote == nil {
		if ctx, err = sidecar.ContextWithComputeViewAnswer(ctx, command.Path, body); err != nil {
			return "", err
		}
	}
	return read(ctx, body)
}

// Whether the person's sign-in for the network of plans, a device's own read of them, may buy, as api answers it;
// false where api doesn't ask for one or the app's Api holds none of that network's.
func (self *SidecarCompute) signInMayBuy(ctx context.Context, plans *sidecar.ComputeTiers) (bool, error) {
	session := self.signInOf(plans)
	if session == nil {
		return false, nil
	}
	body, err := self.sendSignedIn(ctx, session, http.MethodGet, "/compute/tiers", "", nil)
	if err != nil {
		return false, err
	}
	answer := struct {
		MayBuy *bool `json:"may_buy"`
	}{}
	if json.Unmarshal(body, &answer) != nil || answer.MayBuy == nil {
		return false, fmt.Errorf("%w: the plan sheet does not say whether the person may buy", sidecar.ErrSidecarApiReply)
	}
	right := &sidecarComputeSignInRight{
		api: session.api, generation: session.target.generation, network: self.networkText(), mayBuy: *answer.MayBuy,
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.api == session.api {
		self.signInRight = right
	}
	return right.mayBuy, nil
}

// answer, a device's balance, with may_buy as the person's sign-in has it where api takes that for a purchase. A
// balance is worth showing without it, so a sign-in api doesn't answer now leaves the device's own.
func (self *SidecarCompute) balanceSignedIn(ctx context.Context, answer string) string {
	balance := struct {
		MayBuy      bool `json:"may_buy"`
		OwnerSignIn bool `json:"owner_sign_in"`
	}{}
	if json.Unmarshal([]byte(answer), &balance) != nil || balance.MayBuy || !balance.OwnerSignIn {
		return answer
	}
	api := self.currentApi()
	if api == nil || !api.HasNetworkCredential() {
		return answer
	}
	generation, network := api.captureTeamMemberSession().target.generation, self.networkText()
	mayBuy, known := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		right := self.signInRight
		if right == nil || right.api != api || right.generation != generation || right.network != network {
			return false, false
		}
		return right.mayBuy, true
	}()
	if !known {
		_, plans, err := self.deviceTiers(ctx)
		if err != nil {
			return answer
		}
		if mayBuy, err = self.signInMayBuy(ctx, plans); err != nil {
			return answer
		}
	}
	fields := map[string]json.RawMessage{}
	if !mayBuy || json.Unmarshal([]byte(answer), &fields) != nil {
		return answer
	}
	fields["may_buy"] = json.RawMessage("true")
	if signedIn, err := json.Marshal(fields); err == nil {
		return string(signedIn)
	}
	return answer
}
