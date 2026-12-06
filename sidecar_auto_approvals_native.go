//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Settings returns the stored mode and the current personal disclosure status as JSON on the native local backend.
func (self *SidecarAutoApprovals) Settings() (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, err := self.localCore()
		if err != nil {
			return "", err
		}
		settings, err := local.SafetyApprovalSettings(self.ctx)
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

// SetSettings saves the mode the person selected in the app's UI. The input is an object with a single field, mode.
func (self *SidecarAutoApprovals) SetSettings(settingsJson string) error {
	return traceWithError(func() error {
		local, err := self.localCore()
		if err != nil {
			return err
		}
		return local.SetSafetyApprovalSettings(self.ctx, &sidecar.MemberHarnessConfigUpdateArgs{
			Origin: sidecar.SidecarActConfirmed,
		}, settingsJson)
	})
}

// Gets the local core while the SDK wrapper's operation context is available.
func (self *SidecarAutoApprovals) localCore() (*sidecar.Sidecar, error) {
	if self.ctx != nil && self.ctx.Err() != nil {
		return nil, sidecar.ErrSidecarClosed
	}
	if self.args == nil || self.args.local == nil {
		return nil, ErrSidecarComputeNotBuilt
	}
	return self.args.local, nil
}
