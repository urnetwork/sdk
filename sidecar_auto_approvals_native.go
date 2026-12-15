//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The daemon's approval settings methods a remote-mode app calls (DESIGN-COMPUTE §27.10; DESIGN §5.8): the read, and
// the switch's Confirm method, which the app calls only once the person confirmed in its UI.
const (
	sidecarControlMethodApprovalsSettings = "approvals.settings"
	sidecarControlMethodApprovalsHistory  = "approvals.history"
	sidecarControlMethodApprovalsMode     = "approvals.mode"
)

// approvals.settings' params: the paired network.
type sidecarControlApprovalsParams struct {
	Network string `json:"network,omitempty"`
}

// approvals.mode's params: the paired network and the switch.
type sidecarControlApprovalsModeParams struct {
	Network string `json:"network,omitempty"`
	Mode    string `json:"mode"`
}

// Settings returns the stored mode and the current personal disclosure status as JSON, beside the network's say,
// today's count and approvals:auto's summary line where they read (SafetyApprovalOverview): the local core's read on a
// native backend, the daemon's approvals.settings as it wrote it in remote mode.
func (self *SidecarAutoApprovals) Settings() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			if err := remote.call(self.ctx, sidecarControlMethodApprovalsSettings,
				&sidecarControlApprovalsParams{Network: sidecarSupportNetwork(remote)}, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		settings, err := local.SafetyApprovalOverview(self.ctx)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(settings)
		if self.ctx.Err() != nil {
			return "", sidecar.ErrSidecarClosed
		}
		return string(data), err
	})
}

// History returns the plain history of automatic decisions as JSON (DESIGN-COMPUTE §27.9; QD-1676; SAFE-M13-11): each
// decision as "approved automatically by this device's check", naming the device and the model, never the person, with
// what the record holds of what the check read, newest first. The local core reads the member's vault; in remote mode
// the daemon's approvals.history answers as it wrote it.
func (self *SidecarAutoApprovals) History() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			if err := remote.call(self.ctx, sidecarControlMethodApprovalsHistory,
				&sidecarControlApprovalsParams{Network: sidecarSupportNetwork(remote)}, false, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		history, err := local.SafetyAutoHistory(self.ctx, &sidecar.SafetyHistoryArgs{})
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(history)
		if self.ctx.Err() != nil {
			return "", sidecar.ErrSidecarClosed
		}
		return string(data), err
	})
}

// SetSettings saves the mode the person selected in the app's UI. The input is an object with a single field, mode. In
// remote mode the switch goes to the daemon's approvals.mode as a confirmed call, after the same strict parse the local
// write makes, so nothing malformed is sent.
func (self *SidecarAutoApprovals) SetSettings(settingsJson string) error {
	return traceWithError(func() error {
		local, remote, err := self.backend()
		if err != nil {
			return err
		}
		if remote != nil {
			mode, err := sidecar.SafetyApprovalModeOf(settingsJson)
			if err != nil {
				return err
			}
			var result json.RawMessage
			return remote.call(self.ctx, sidecarControlMethodApprovalsMode,
				&sidecarControlApprovalsModeParams{Network: sidecarSupportNetwork(remote), Mode: mode}, true, &result)
		}
		return local.SetSafetyApprovalSettings(self.ctx, &sidecar.MemberHarnessConfigUpdateArgs{
			Origin: sidecar.SidecarActConfirmed,
		}, settingsJson)
	})
}

// The local core, else the daemon in remote mode, while the SDK wrapper's operation context is available.
func (self *SidecarAutoApprovals) backend() (*sidecar.Sidecar, sidecarBackend, error) {
	if self.ctx != nil && self.ctx.Err() != nil {
		return nil, nil, sidecar.ErrSidecarClosed
	}
	switch {
	case self.args == nil:
	case self.args.local != nil:
		return self.args.local, nil, nil
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, ErrSidecarComputeNotBuilt
}
