//go:build !sidecar_page

// Deleting a person's account and deleting a Team are distinct requests.
// Both stay bound to the network sign-in that initiated the request, even
// with a device active or a second login installed before dispatch.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"

	"github.com/urnetwork/connect"
)

// An empty answer means success. A last_team_owner refusal names the Team
// that needs another Owner before the person can delete their account.
type NetworkDeleteResult struct {
	Error *ApiError `json:"error,omitempty"`
	// Only a committed personal deletion can identify a network's local
	// payout key. An empty value never authorizes cleanup (QD-2063).
	DeletedNetworkId string `json:"deleted_network_id,omitempty"`
}

// The result of a self-account or confirmed Team deletion.
type NetworkDeleteCallback connect.ApiCallback[*NetworkDeleteResult]

// Delete the person's own account and personal network, preserving Teams.
func (self *Api) NetworkDelete(callback NetworkDeleteCallback) {
	self.requestDeletion(self.captureNetworkTarget(), nil, callback)
}

// Delete the Team the Owner explicitly confirmed. Never infer a target
// from the current network after the confirmation was shown.
func (self *Api) TeamDelete(expectedNetworkId string, expectedNetworkName string, expectedMemberId string, callback NetworkDeleteCallback) {
	self.requestDeletion(self.captureNetworkTarget(), &teamDeletionConfirmation{
		NetworkId:   expectedNetworkId,
		NetworkName: expectedNetworkName,
		MemberId:    expectedMemberId,
	}, callback)
}

// The three values captured when the Owner opened the confirmation.
type teamDeletionConfirmation struct {
	NetworkId   string `json:"network_id"`
	NetworkName string `json:"network_name"`
	MemberId    string `json:"member_id"`
}

// A pre-conversion credential has no member claim. The first Owner's member
// id is that person's user id. Only the server verifies the sign-in, current
// Team name and live Owner role.
func (self *teamDeletionConfirmation) matches(byJwt string) bool {
	claims, ok := unverifiedCredentialClaims(byJwt)
	if !ok || self.NetworkName == "" || self.NetworkId == "" || self.MemberId == "" || claims["network_id"] != self.NetworkId {
		return false
	}
	memberId, ok := claims["member_id"].(string)
	if !ok {
		memberId, _ = claims["user_id"].(string)
	}
	return memberId == self.MemberId
}

// Admission is checked at the transport boundary. A stale prompt cannot
// borrow a replacement sign-in, including one with identical token bytes.
func (self *Api) admitDeletion(target networkRenewalTarget) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !self.networkTargetCurrent(target) {
			return &connect.RequestNotSentError{Err: errors.New("the sign-in changed before deletion")}
		}
		return nil
	}
}

// Older self-account responses are empty. A refusal, a Team action or an
// ambiguous identifier cannot name a personal key. A member sign-in can name
// a different personal network in the answer, never the active Team itself.
func (self *NetworkDeleteResult) checkPersonalNetwork(byJwt string, team bool) {
	if self.DeletedNetworkId == "" {
		return
	}
	id, err := connect.ParseId(self.DeletedNetworkId)
	claims, ok := unverifiedCredentialClaims(byJwt)
	network, _ := claims["network_id"].(string)
	if self.Error != nil || team || err != nil || id == (connect.Id{}) || id.String() != self.DeletedNetworkId ||
		!ok || network == "" || (claims["member_id"] != nil && strings.EqualFold(network, self.DeletedNetworkId)) {
		self.DeletedNetworkId = ""
	}
}

// The network of the sign-in byJwt that this answer says is gone: the Team its
// Owner confirmed, or the person's own network, once the server names it. False
// for a refusal, for an older answer that names none, and where a Team goes on
// without this member.
func (self *NetworkDeleteResult) endedNetwork(byJwt string, confirmation *teamDeletionConfirmation) (connect.Id, bool) {
	networkId, ok := credentialNetworkId(byJwt)
	if !ok || self.Error != nil || confirmation == nil && self.DeletedNetworkId != networkId.String() {
		return connect.Id{}, false
	}
	return networkId, true
}

// The refusal of a sign-in that is too old for a deletion, in the form of the
// server's other refusals: the apps show those words under their own line, and
// nothing of a call that failed. Nil for any other error. ur.io reads the
// refusal itself and asks for the sign-in, so its calls keep the error.
func deletionAsksSignIn(err error) *NetworkDeleteResult {
	var status *connect.HttpStatusError
	if runtime.GOOS == "js" || !errors.As(err, &status) || !sidecarTeamAsksSignIn(status) {
		return nil
	}
	refusal := struct {
		Error string `json:"error"`
	}{}
	if json.Unmarshal(status.Body, &refusal) != nil {
		return nil
	}
	return &NetworkDeleteResult{Error: &ApiError{Code: sidecarTeamCodeSignInAgain, Message: refusal.Error}}
}

// A nil confirmation selects only the legacy self-account endpoint.
func (self *Api) requestDeletion(target networkRenewalTarget, confirmation *teamDeletionConfirmation, callback NetworkDeleteCallback) {
	runAsyncApiRequest[*NetworkDeleteResult](callback, func(callback connect.ApiCallback[*NetworkDeleteResult]) {
		path := "/auth/network-delete"
		var body any
		if confirmation != nil {
			path, body = "/network/team-delete", confirmation
		}
		if target.byJwt == "" || strings.HasPrefix(target.byJwt, apiKeyPrefix) {
			callback.Result(nil, &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST %s", ErrNetworkCredentialRequired, path)})
			return
		}
		if confirmation != nil && !confirmation.matches(target.byJwt) {
			callback.Result(nil, &connect.RequestNotSentError{Err: errors.New("confirm the active Team and membership before deletion")})
			return
		}
		deletion := self.deletionSent(target.byJwt, confirmation)
		operation := connect.NewIdempotentOperation(self.idempotentOperationSettings)
		connect.HttpPostWithRawFunction(
			self.ctx,
			operation.HttpPostRaw(self.getHttpPostRawWithAdmission(self.admitDeletion(target), target.generation)),
			self.apiUrl+path,
			body,
			target.byJwt,
			&NetworkDeleteResult{},
			connect.NewApiCallback(func(result *NetworkDeleteResult, err error) {
				self.deletionAnswered(deletion, result, err)
				if refused := deletionAsksSignIn(err); refused != nil && confirmation == nil {
					result, err = refused, nil
				}
				// A successful answer or named Team refusal belongs only to
				// the login that submitted it. A new login must not act on it.
				if err == nil && !self.networkTargetCurrent(target) {
					callback.Result(nil, errors.New("the sign-in changed during deletion"))
					return
				}
				if err == nil {
					if result == nil {
						callback.Result(nil, errors.New("missing deletion result"))
						return
					}
					result.checkPersonalNetwork(target.byJwt, confirmation != nil)
					if networkId, ok := result.endedNetwork(target.byJwt, confirmation); ok {
						self.noteSelfDeletion(networkId)
					}
					if result.Error == nil {
						self.endKeptPurchases(target.byJwt, confirmation == nil)
					}
				}
				callback.Result(result, err)
			}),
		)
	})
}
