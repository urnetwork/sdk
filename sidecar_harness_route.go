//go:build !ios_extension && !sidecar_http && !js

// The enrolled app keeps SSH and link signing in its own process.
// Its VPN supplies a read-only, revocable restriction (QD-2103).
package sdk

import (
	"context"
	"crypto/ed25519"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// One selected service instance. A browser service, disconnection or
// generation change cannot silently supply a witness for this caller.
func (self *DeviceRemote) harnessRouteReader() func(*DeviceHarnessRouteArgs) (sidecardevice.BridgeSshRoute, error) {
	self.stateLock.Lock()
	service, generation := self.service, self.deviceGeneration
	self.stateLock.Unlock()
	live := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return service != nil && service.ctx != nil && service.ctx.Err() == nil && self.ctx != nil && self.ctx.Err() == nil &&
			self.remoteConnected && self.service == service && self.hasDeviceGeneration && self.deviceGeneration == generation
	}
	return func(args *DeviceHarnessRouteArgs) (sidecardevice.BridgeSshRoute, error) {
		var route sidecardevice.BridgeSshRoute
		if !live() || service.Call("DeviceLocalRpc.HarnessRoute", args, &route) != nil || !live() {
			return sidecardevice.BridgeSshRoute{}, errDeviceHarnessRoute
		}
		return route, nil
	}
}

// Observers only invalidate a previous result. They never grant reach.
type appHarnessObserver struct {
	changed func()
	lost    func()
}

// Recompile before using a changed route.
func (self *appHarnessObserver) BridgeStatusChanged(_ *BridgeStatus) { self.changed() }

// A tunnel restart requires a fresh admission.
func (self *appHarnessObserver) TunnelChanged(started bool) {
	if !started {
		self.lost()
		return
	}
	self.changed()
}

// Never transfer a channel to another VPN connection.
func (self *appHarnessObserver) RemoteChanged(connected bool) {
	if !connected {
		self.lost()
		return
	}
	self.changed()
}

// Recreated devices have independent lifetimes.
func (self *appHarnessObserver) DeviceRecreated() { self.lost() }

// Observe the exact local or remote device behind the app binding.
func watchAppHarness(device sidecarListenersDevice, changed, lost func()) func() {
	listener := &appHarnessObserver{changed: changed, lost: lost}
	subs := []Sub{device.AddBridgeStatusChangeListener(listener), device.AddTunnelChangeListener(listener)}
	if remote, ok := device.(*DeviceRemote); ok {
		subs = append(subs, remote.AddRemoteChangeListener(listener), remote.AddDeviceRecreatedListener(listener))
	}
	return func() {
		for _, sub := range subs {
			sub.Close()
		}
	}
}

// Bind only the peer and role requested by the enrolled roster. This
// operation cannot set an address, transport, dialer or source identity.
func readAppHarnessRoute(ctx context.Context, device sidecarListenersDevice, network, target sidecar.Id) (*sidecar.AppSshRoute, error) {
	return readAppHarnessRole(ctx, device, network, target, false)
}

// Keep the selected role fixed across every request to the private device.
func readAppHarnessRole(ctx context.Context, device sidecarListenersDevice, network, target sidecar.Id, agents bool) (*sidecar.AppSshRoute, error) {
	var read func(*DeviceHarnessRouteArgs) (sidecardevice.BridgeSshRoute, error)
	switch selected := device.(type) {
	case *DeviceLocal:
		read = selected.harnessRoute
	case *DeviceRemote:
		read = selected.harnessRouteReader()
	default:
		return nil, errDeviceHarnessRoute
	}
	args := &DeviceHarnessRouteArgs{NetworkId: connect.Id(network), TargetSidecarId: connect.Id(target), Role: "device"}
	if agents {
		args.Role = "enclave"
	}
	if ctx.Err() != nil || network == (sidecar.Id{}) || target == (sidecar.Id{}) {
		return nil, errDeviceHarnessRoute
	}
	route, err := read(args)
	if err != nil || ctx.Err() != nil || route.Agents != agents {
		return nil, errDeviceHarnessRoute
	}
	current := func() bool {
		if ctx.Err() != nil {
			return false
		}
		latest, err := read(args)
		return err == nil && latest == route && ctx.Err() == nil
	}
	watch := func(changed, lost func()) func() { return watchAppHarness(device, changed, lost) }
	if agents {
		link, err := route.PrivateLink(connect.Id(target))
		if err != nil {
			return nil, err
		}
		return &sidecar.AppSshRoute{
			Agents: true, Sender: sidecar.Id(route.Sender), Address: route.Address,
			Link: link, Current: current, Watch: watch,
		}, nil
	}
	peer := route.Target
	if route.Sender == (connect.Id{}) || route.Sender == peer.SidecarId ||
		route.Member == (connect.Id{}) || peer.SidecarId != args.TargetSidecarId || peer.ClientId == (connect.Id{}) ||
		peer.ShareId != (connect.Id{}) || peer.TargetNetworkId != (connect.Id{}) ||
		!route.Address.Addr().Is4() || !route.Address.Addr().IsGlobalUnicast() || route.Address.Port() != sidecardevice.BridgeDeviceSshPort {
		return nil, errDeviceHarnessRoute
	}
	link := &bridge.BridgeRuleLink{
		TargetSidecarId: peer.SidecarId[:], TargetMemberId: route.Member[:], TargetClientId: peer.ClientId[:], TargetIdentityKeySha256: peer.IdentityKeySha256[:],
	}
	if peer.HostClientPublicKey != ([ed25519.PublicKeySize]byte{}) {
		link.TargetClientPublicKey = peer.HostClientPublicKey[:]
	}
	return &sidecar.AppSshRoute{
		Sender: sidecar.Id(route.Sender), Address: route.Address, Link: link,
		Current: current, Watch: watch,
	}, nil
}

// Only the app binding of the local enrolled sidecar originates SSH.
// Paired desktops retain the daemon's native roster.
func bindAppHarnessRoster(ctx context.Context, local *sidecar.Sidecar, device sidecarListenersDevice) func() {
	links := &sidecar.AppOverlayLinks{Bridge: sidecardevice.AppLinkBridgeSettings()}
	unbind, err := local.InstallAppSshRoster(ctx, links, func(network, target sidecar.Id, agents bool) (*sidecar.AppSshRoute, error) {
		return readAppHarnessRole(ctx, device, network, target, agents)
	}, func(changed func()) func() { return watchAppHarness(device, changed, changed) })
	if err != nil {
		return func() {}
	}
	return unbind
}
