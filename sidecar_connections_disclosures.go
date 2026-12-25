//go:build !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Returns a JSON array of permitted service choices on this device. Each row has id, name and features as in
// Services, policy_version for the common signed policy, and a disclosure with id, version, revision, locale, summary,
// exposed and private. The locale is the actual tag of the verified plain text, including any fallback.
// A verified empty catalogue returns []. Browsing records no disclosure act.
func (self *SidecarConnections) ServicesWithDisclosures(locale string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if remote := self.remote(); remote != nil {
			return readRemoteSidecarConnections[*sidecar.ConnectionServiceWithDisclosure](self.ctx(), remote, sidecar.DaemonMethodConnectionsDisclosures,
				&sidecar.DaemonConnectionDisclosuresParams{Network: sidecarSupportNetwork(remote), Locale: locale})
		}
		if self.args == nil || self.args.local == nil {
			return "", ErrSidecarComputeNotBuilt
		}
		return readSidecarConnectionMetadata(self, func(ctx context.Context) ([]*sidecar.ConnectionServiceWithDisclosure, error) {
			return self.args.local.ConnectionServicesWithDisclosures(ctx, locale)
		})
	})
}
