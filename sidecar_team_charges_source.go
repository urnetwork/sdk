//go:build !ios_extension && !sidecar_http && (!js || !sidecar_page)

package sdk

// sidecar_team_charges_source.go -- the two calls of the Team's charges, each
// with the sign-in of the member it was asked for.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/urnetwork/connect"
)

// The refusal's id for a person who may not change the switch, and for one who
// is not of a team.
const (
	sidecarTeamChargesCodeRole   = "team_charges_role"
	sidecarTeamChargesCodeNoTeam = "team_charges_no_team"
)

type sidecarTeamChargesAnswer struct {
	Allowed   *bool `json:"allowed"`
	CanChange bool  `json:"can_change"`
}

// Calls the route as memberId, once a lock another holds lets it: requestBody nil
// reads. It is sent once. status is the server's refusal, nil for none.
func (self *sidecarTeamCoreSource) callCharges(ctx context.Context, memberId string, requestBody []byte) (answer *sidecarTeamChargesAnswer, status *connect.HttpStatusError, err error) {
	if err := self.bound(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, self.team.settings.CallTimeout)
	defer cancel()
	answer = &sidecarTeamChargesAnswer{}
	sent := false
	err = self.steady(ctx, func() error {
		if sent {
			return &sidecarTeamError{code: SidecarTeamErrorChanged}
		}
		_, refusal := self.team.callMemberRoute(ctx, &memberId, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			sent = true
			body, err := api.teamCharges(ctx, session, requestBody)
			errors.As(err, &status)
			return body, err
		}, answer)
		if refusal != nil {
			return sidecarTeamAnswerError(refusal)
		}
		return nil
	})
	if err == nil && answer.Allowed == nil {
		err = &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return answer, status, err
}

// The refusal's own id in a status' body, "" for none.
func sidecarTeamChargesCode(status *connect.HttpStatusError) string {
	refusal := struct {
		Code string `json:"code"`
	}{}
	if status == nil || json.Unmarshal(status.Body, &refusal) != nil {
		return ""
	}
	return refusal.Code
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) charges(ctx context.Context, memberId string) (*sidecarTeamChargesNow, error) {
	answer, status, err := self.callCharges(ctx, memberId, nil)
	switch {
	case status != nil && (status.StatusCode == http.StatusNotFound || sidecarTeamChargesCode(status) == sidecarTeamChargesCodeNoTeam):
		return &sidecarTeamChargesNow{absent: true}, nil
	case err != nil:
		return nil, err
	}
	return &sidecarTeamChargesNow{allowed: *answer.Allowed, canChange: answer.CanChange}, nil
}

// See sidecarTeamOverviewSource.
func (self *sidecarTeamCoreSource) setCharges(ctx context.Context, memberId string, allowed bool) (bool, error) {
	requestBody, err := json.Marshal(map[string]bool{"allowed": allowed})
	if err != nil {
		return false, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	answer, status, err := self.callCharges(ctx, memberId, requestBody)
	switch {
	case sidecarTeamChargesCode(status) == sidecarTeamChargesCodeRole:
		return false, &sidecarTeamError{code: SidecarTeamErrorRole}
	case sidecarTeamChargesCode(status) == sidecarTeamChargesCodeNoTeam:
		return false, &sidecarTeamError{code: SidecarTeamErrorChanged}
	case err != nil:
		return false, sidecarTeamWriteError(err)
	}
	return *answer.Allowed, nil
}
