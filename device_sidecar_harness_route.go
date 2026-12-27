//go:build !sidecar_page

// A current VPN can only restrict the enrolled app's direct Harness
// dial. This private read-only RPC takes no packet, command, address,
// delegation or key and never opens a connection (QD-2103).
package sdk

import (
	"errors"

	"github.com/urnetwork/connect"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// No authenticated private channel, live tunnel or exact route.
var errDeviceHarnessRoute = errors.New("no current device harness route")

// The only selection is a peer in the sender's network and its role.
// Unknown roles and unsupported receivers cannot supply a route.
//
//gomobile:noexport
type DeviceHarnessRouteArgs struct {
	NetworkId       connect.Id
	TargetSidecarId connect.Id
	Role            string
}

// Requires the sender's current primary bridge and the same choice in
// the effective send table, including collisions with other roles.
func deviceHarnessPrimary(route *deviceLocalSendRoute, primary deviceBridge, witness sidecardevice.BridgeSshRoute) bool {
	if route == nil || primary == nil || !witness.Address.IsValid() {
		return false
	}
	if route.bridge == primary {
		return true
	}
	router, ok := route.bridge.(*deviceBridgeRouter)
	if !ok || router == nil || router.primary != primary {
		return false
	}
	table := router.table.Load()
	if table == nil || len(table.prefixes) != len(table.targets) {
		return false
	}
	for i, prefix := range table.prefixes {
		if prefix.Contains(witness.Address.Addr()) {
			return table.targets[i] == primary
		}
	}
	return false
}

// The same lookup serves a local app and a remote app on the private
// device channel. A hosted device or a secondary role has no witness.
func (self *DeviceLocal) harnessRoute(args *DeviceHarnessRouteArgs) (sidecardevice.BridgeSshRoute, error) {
	var route sidecardevice.BridgeSshRoute
	if self == nil || self.ctx == nil || self.ctx.Err() != nil || self.settings == nil || self.settings.HostedIncompatible ||
		args == nil || args.Role != "device" && args.Role != "enclave" || self.bridgeOwner == nil || !self.GetTunnelStarted() {
		return route, errDeviceHarnessRoute
	}
	err := self.bridgeOwner.withListed(func(listed deviceBridgeListed) error {
		primary, ok := listed.(*sidecardevice.Bridge)
		if !ok || self.bridgeOwner.networkId != args.NetworkId {
			return errDeviceHarnessRoute
		}
		send := self.sendRoute.Load()
		current, ok := primary.AppSshRoute(args.NetworkId, args.TargetSidecarId, args.Role == "enclave")
		if !ok || !deviceHarnessPrimary(send, primary, current) || send != self.sendRoute.Load() {
			return errDeviceHarnessRoute
		}
		route = current
		return nil
	})
	if err != nil || !self.GetTunnelStarted() || self.ctx.Err() != nil {
		return sidecardevice.BridgeSshRoute{}, errDeviceHarnessRoute
	}
	return route, nil
}

// The RPC adds no general socket. A disconnected caller receives
// neither a stale witness nor permission to retry on another service.
func (self *DeviceLocalRpc) HarnessRoute(args *DeviceHarnessRouteArgs, reply *sidecardevice.BridgeSshRoute) error {
	if self == nil || self.ctx == nil || self.ctx.Err() != nil || reply == nil {
		return errDeviceHarnessRoute
	}
	current, err := self.deviceLocal.harnessRoute(args)
	if err != nil || self.ctx.Err() != nil {
		return errDeviceHarnessRoute
	}
	*reply = current
	return nil
}
