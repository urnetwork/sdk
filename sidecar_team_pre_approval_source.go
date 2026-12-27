//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_pre_approval_source.go -- whether a key can let devices in, asked of the
// Sidecar that would sign it: this app's own or the computer's.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// A Team's core that signs what lets a key's devices in.
type sidecarTeamLetsInCore interface {
	// see sidecarTeamAddSource.letsInReason
	letsInReason(ctx context.Context) string
}

// See sidecarTeamAddSource.
func (self *sidecarTeamCoreSource) letsInReason(ctx context.Context) string {
	core, err := self.accessCore()
	if err != nil {
		return sidecarTeamErrorOf(err).code
	}
	signs, ok := core.(sidecarTeamLetsInCore)
	if !ok {
		return SidecarViewNotBuilt
	}
	return signs.letsInReason(ctx)
}

// No other device joins storage that is on this device alone.
func (self *sidecarTeamLocalCore) letsInReason(ctx context.Context) string {
	if self.local.StorageMode() == sidecar.StorageModeIsland {
		return SidecarTeamKeyNoStorage
	}
	return ""
}
