//go:build !ios_extension && !js

// The SDK uses the core's name for each app network's instance (AN-31).

package sdk

import "github.com/urnetwork/sidecar"

// The stable instance name for a network. A nil network id has no instance name.
func SidecarInstanceForNetwork(networkId *Id) string {
	name, _ := traceWithReturn(func() string {
		if networkId == nil {
			return ""
		}
		return sidecar.SidecarInstanceForNetwork(sidecar.Id(networkId.id))
	})
	return name
}
