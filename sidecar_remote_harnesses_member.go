//go:build !ios_extension && !sidecar_http && !js

// The native remote harness list for the member the app expects (HARN-M14-09's list, AN-18; DESIGN-UI T2), over the
// core's signed roster (the root's harness_remote_list.go):
//
//	ListForMember(expectedMemberId)
//	                  {"harnesses": [{"id", "name", "kind", "state", "reach"}], "not_built": [...]}: the member's other
//	                  devices with a live SSH key, from one verified config, in sidecar id order. id is the
//	                  device:<sidecar id> that Attach and Manage take; name is untrusted display text from the signed
//	                  config, empty while its names are unverified; state is "unknown", since no probe is built
//	                  (QD-1416); reach is "unknown", since no own-device ssh rule is built (CACL-M14-02), so an app
//	                  offers no attach. not_built names what no row carries yet: enclaves (ENC-M14-28), probe, reach
//	                  and agents. {"refusal": {"code": "refused"}} when this Sidecar's verified enrollment is not the
//	                  expected member's, or changed during the read. A malformed member id is an error, and so is a
//	                  remote backend (ErrSidecarComputeNotBuilt), with nothing sent to the daemon.
//
// A read waits at most the settings' ReadTimeout for a keychain write in flight. After the Sidecar's Close a list
// answers sidecar.ErrSidecarClosed, and one in flight at Close publishes nothing.

package sdk

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The refusal code of a list the expected member does not own.
const sidecarRemoteHarnessesCodeRefused = "refused"

// The parts of §15.3's list that no row carries yet, in every answer.
var sidecarRemoteHarnessesNotBuilt = []string{"enclaves", "probe", "reach", "agents"}

// A malformed expected member id.
var errSidecarRemoteHarnessesRequest = errors.New("remote harnesses: the expected member id is malformed")

// A Sidecar with neither a native core nor a daemon.
var errSidecarRemoteHarnessesNoCore = errors.New("remote harnesses: this sidecar has no core")

// ListForMember's answer.
type sidecarRemoteHarnessesList struct {
	Harnesses []*sidecar.RemoteHarnessView `json:"harnesses"`
	NotBuilt  []string                     `json:"not_built"`
}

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
			return "", ErrSidecarComputeNotBuilt
		default:
			return "", errSidecarRemoteHarnessesNoCore
		}
		if self.isClosed() {
			return "", sidecar.ErrSidecarClosed
		}
		ctx, cancel := context.WithTimeout(self.ctx(), self.settings.ReadTimeout)
		defer cancel()
		views, err := self.args.local.RemoteHarnessesForMember(ctx, memberId)
		if self.isClosed() {
			return "", sidecar.ErrSidecarClosed
		}
		var answer any
		switch {
		case err == nil:
			answer = &sidecarRemoteHarnessesList{Harnesses: views, NotBuilt: sidecarRemoteHarnessesNotBuilt}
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
