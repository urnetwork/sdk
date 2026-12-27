//go:build !sidecar_page

package sdk

// The parts of the device role (device_sidecar.go). Every device that can run them does, from its first start: an app
// asks for nothing and has no switch (owner decisions 197, 224; D-BRIDGE-13). A network without Sidecar has no posture,
// so its device holds no bridge, hosts nothing and keeps its own route: its packets pass one nil check. Which devices
// run none, for what they are, is deviceBridgeRefusal's.

// What a test leaves out of a device to see what the rest does alone.
type deviceBridgeParts struct {
	// the whole role: no bridge, whatever the network's posture
	bridge bool
	// hosting in the device client's network (sidecar §17.10, D-BRIDGE-5, §18.6's host row): once the VPN component's
	// forwarding is set up there, the hook on the exit NAT takes device's sdk host table and the provider client C16's
	// latch (deviceLocalBridgeOwner.hostingOn). The provider's public role is the same either way
	hosting bool
	// §17.9's egress spec on the device's own route (device_sidecar_egress.go)
	egress bool
}

// Builds the device with the parts named and without the others: a test's alone.
func (self *DeviceLocalSettings) setBridgeReleaseGates(forwarding, hosting, egress bool) {
	self.bridgeWithout = deviceBridgeParts{bridge: !forwarding, hosting: !hosting, egress: !egress}
}
