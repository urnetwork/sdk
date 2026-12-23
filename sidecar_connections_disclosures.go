//go:build !ios_extension && !js

package sdk

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// Returns a JSON array of the service choices permitted on the device whose core answers. Each row has id, name and
// features as in Services, policy_version for the common signed policy, and a disclosure with id, version, revision,
// locale, summary, exposed and private. The locale is the actual tag of the verified plain text, including any
// fallback. A verified empty catalogue returns []. Browsing records no disclosure act.
func (self *SidecarConnections) ServicesWithDisclosures(locale string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		local, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		return readSidecarConnectionMetadata(self, func(ctx context.Context) ([]*sidecar.ConnectionServiceWithDisclosure, error) {
			if remote != nil {
				return sidecarConnectionsRemoteRead[*sidecar.ConnectionServiceWithDisclosure](ctx, remote, sidecar.DaemonMethodConnectionsServicesShown,
					&sidecar.DaemonConnectionServicesShownParams{Network: sidecarSupportNetwork(remote), Locale: locale})
			}
			return local.ConnectionServicesWithDisclosures(ctx, locale)
		})
	})
}
