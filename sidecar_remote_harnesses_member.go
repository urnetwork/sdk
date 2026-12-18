//go:build !ios_extension && !sidecar_http && !js

// T2's list contains only the selected member's signed roster, observed
// agents and eligible enclaves. A missing observer stays in not_built.
// Changing accounts or losing the signed head refuses the whole list.
package sdk

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The refusal code of a list the expected member does not own.
const sidecarRemoteHarnessesCodeRefused = "refused"

// A malformed expected member id.
var errSidecarRemoteHarnessesRequest = errors.New("remote harnesses: the expected member id is malformed")

// A Sidecar with neither a native core nor a daemon.
var errSidecarRemoteHarnessesNoCore = errors.New("remote harnesses: this sidecar has no core")

// ListForMember's refusal.
type sidecarRemoteHarnessesRefusalReply struct {
	Refusal *sidecarRemoteHarnessesRefusal `json:"refusal"`
}

// Why a list was refused.
type sidecarRemoteHarnessesRefusal struct {
	Code string `json:"code"`
}

// The expected member's remote harnesses on the native backend, as JSON (see the file header).
func (self *SidecarRemoteHarnesses) ListForMember(expectedMemberId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		memberId, err := sidecar.ParseId(expectedMemberId)
		if err != nil || memberId == (sidecar.Id{}) {
			return "", errSidecarRemoteHarnessesRequest
		}
		switch {
		case self.args.local != nil:
		case self.args.remote != nil:
			return self.pairedList(expectedMemberId)
		default:
			return "", errSidecarRemoteHarnessesNoCore
		}
		if self.isClosed() {
			return "", sidecar.ErrSidecarClosed
		}
		ctx, cancel := context.WithTimeout(self.ctx(), self.settings.ReadTimeout)
		defer cancel()
		views, err := self.args.local.RemoteHarnessListForMember(ctx, memberId)
		if self.isClosed() {
			return "", sidecar.ErrSidecarClosed
		}
		var answer any
		switch {
		case err == nil:
			answer = views
		case errors.Is(err, sidecar.ErrMemberTeamScopeRefused):
			answer = &sidecarRemoteHarnessesRefusalReply{
				Refusal: &sidecarRemoteHarnessesRefusal{Code: sidecarRemoteHarnessesCodeRefused},
			}
		default:
			return "", err
		}
		data, err := json.Marshal(answer)
		if err != nil {
			return "", err
		}
		return string(data), nil
	})
}
