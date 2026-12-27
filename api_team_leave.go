//go:build !ios_extension && !sidecar_http && !sidecar_page

package sdk

// api_team_leave.go -- a person leaves a Team by themselves: POST
// /network/member-leave ends their own membership and nobody else's
// (sidecar_team_leave_view_controller.go has the screen's part). It names the
// Team, its name and the membership as they were confirmed, and goes with the
// sign-in that confirmed them, never with another one that replaced it.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/urnetwork/connect"
)

type apiTeamLeaveResult struct {
	Left          bool                   `json:"left"`
	SignatureOwed bool                   `json:"signature_owed"`
	Error         *sidecarTeamRouteError `json:"error"`
}

// Sent once: a leaving whose answer was lost is looked up, never sent again.
func (self *Api) teamLeave(confirmation *teamDeletionConfirmation, callback connect.ApiCallback[*apiTeamLeaveResult]) {
	target := self.captureNetworkTarget()
	runAsyncApiRequest[*apiTeamLeaveResult](callback, func(callback connect.ApiCallback[*apiTeamLeaveResult]) {
		if target.byJwt == "" || strings.HasPrefix(target.byJwt, apiKeyPrefix) {
			callback.Result(nil, &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST /network/member-leave", ErrNetworkCredentialRequired)})
			return
		}
		if !confirmation.matches(target.byJwt) {
			callback.Result(nil, &connect.RequestNotSentError{Err: errors.New("confirm the active Team and membership before leaving it")})
			return
		}
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRawWithAdmission(self.admitDeletion(target), target.generation),
			self.apiUrl+"/network/member-leave",
			confirmation,
			target.byJwt,
			&apiTeamLeaveResult{},
			connect.NewApiCallback(func(result *apiTeamLeaveResult, err error) {
				// the answer is the sign-in's that asked
				if err == nil && !self.networkTargetCurrent(target) {
					result, err = nil, errors.New("the sign-in changed while leaving")
				}
				callback.Result(result, err)
			}),
		)
	})
}

// Why a leaving was refused, or that nobody knows whether it was done.
func sidecarTeamLeaveError(result *apiTeamLeaveResult, err error) error {
	var notSent *connect.RequestNotSentError
	var status *connect.HttpStatusError
	switch {
	case errors.As(err, &notSent):
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case errors.As(err, &status) && sidecarTeamAsksSignIn(status):
		return &sidecarTeamError{code: SidecarTeamErrorSignInAgain}
	case errors.As(err, &status) && (status.StatusCode < http.StatusInternalServerError || status.StatusCode == http.StatusServiceUnavailable):
		// a refusal, before anything was done
		refusal, _ := sidecarTeamStatusError(status)
		return refusal
	case err != nil || result == nil:
		return &sidecarTeamError{code: SidecarTeamErrorUnknown}
	case result.Error != nil && result.Error.Code != "":
		return &sidecarTeamError{code: result.Error.Code, message: result.Error.Message}
	case result.Error != nil:
		return &sidecarTeamError{code: sidecarTeamCodeRefused, message: result.Error.Message}
	case !result.Left:
		return &sidecarTeamError{code: SidecarTeamErrorUnknown}
	}
	return nil
}

// See sidecarTeamLeaveSource. It waits for the server's answer whatever ends
// meanwhile, since the sign-in must end with the membership.
func (self *sidecarTeamCoreSource) leaveTeam(ctx context.Context, target sidecarTeamTarget) error {
	answered := make(chan error, 1)
	self.api.teamLeave(&teamDeletionConfirmation{
		NetworkId:   target.networkId,
		NetworkName: target.networkName,
		MemberId:    target.memberId,
	}, connect.NewApiCallback(func(result *apiTeamLeaveResult, err error) {
		answered <- sidecarTeamLeaveError(result, err)
	}))
	return <-answered
}

// See sidecarTeamLeaveSource.
func (self *sidecarTeamCoreSource) holdSignIn() (release func()) {
	return self.api.holdRejectedSignIn()
}

// See sidecarTeamLeaveSource.
func (self *sidecarTeamCoreSource) teamLeft(target sidecarTeamTarget) {
	// as it was before the server's word on it, which is held
	self.api.leftTeam(self.api.captureNetworkTarget().byJwt, target.networkId, target.networkName)
}

// See sidecarTeamLeaveSource. A membership that ended takes its sign-in with it,
// so when the server refuses the one that left, the person left. No sign-in, and
// one of another network or person, can't say: a sign-out is no leaving. The
// server is asked with that sign-in alone, and not through the Team's reads,
// which need this device's place in the network: the leaving ends that as well.
func (self *sidecarTeamCoreSource) stillIn(ctx context.Context, target sidecarTeamTarget) (bool, error) {
	leaver := &teamDeletionConfirmation{NetworkId: target.networkId, NetworkName: target.networkName, MemberId: target.memberId}
	unknown := &sidecarTeamError{code: SidecarTeamErrorUnknown}
	session := self.api.captureTeamMemberSession()
	if !leaver.matches(session.target.byJwt) {
		return false, unknown
	}
	ctx, cancel := context.WithTimeout(ctx, self.team.settings.CallTimeout)
	defer cancel()
	result := &teamReadNetworks{}
	_, refusal := self.team.callCapturedRoute(ctx, session, nil, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
		return api.teamNetworksFor(ctx, session)
	}, result)
	switch {
	case refusal != nil && refusal.Code == sidecarTeamCodeSignedOut:
		return false, nil
	case refusal != nil || !result.whole():
		return false, unknown
	}
	for _, network := range result.Networks {
		if network.NetworkId.String() == target.networkId {
			return true, nil
		}
	}
	if result.More || !self.api.networkTargetCurrent(session.target) {
		// the Team may be among those that were not listed, or the sign-in was
		// replaced meanwhile
		return false, unknown
	}
	return false, nil
}
