//go:build !sidecar_page

// The device channel's call for the private names (§12.9, §18.6; owner decision 85): the VPN component answers
// <client>.<net>.<root> on the device, from the client names its Forwarder compiles, and its forwarding token may not
// read the network's label at api. So the sidecar role, which knows it, hands the component the zones and the labels
// the network's zone publishes, whenever either changes (sidecar_forward_setup.go):
//
//	names   ForwardingNameZones(networkId, zones, published names): kept in the component's sealed store over a restart
//	        and compiled into its state (device_sidecar_forward_names.go)
//
// An optional channel beside deviceForwardingChannel, as the Community call is: over the device RPC the method is
// additive and listed in its method table, so an older extension answers it unknown, which is
// errDeviceForwardingUnreachable, and DeviceRpcVersion stays 3. It opens nothing: a zone only says under which names the
// addresses are found that the component's own state already allows. No name or zone reaches a log (I-13).
//
// Untagged, as the RPC table is: on js the call refuses. Safe for concurrent use.

package sdk

import (
	"errors"
	"strings"

	"github.com/urnetwork/connect"
)

// The most a hand-over holds, its zones and published names in bytes, so an Apple extension keeps little for it and one
// request carries it.
const deviceForwardNameZonesMaxByteCount = 64 * 1024

// The longest name DNS carries, with no trailing dot.
const deviceForwardNameMaxByteCount = 253

// What the sidecar role hands of the private names to the device that runs the VPN component, where a device answers
// it (the file's comment). Go only.
type deviceForwardingNameZonesChannel interface {
	// The zones for the Forwarder of names' network. An error says that the component did not keep them, so they are
	// handed again.
	forwardingNameZones(names *DeviceRemoteForwardingNameZones) error
}

var (
	_ deviceForwardingNameZonesChannel = (*DeviceLocal)(nil)
	_ deviceForwardingNameZonesChannel = (*DeviceRemote)(nil)
)

// ForwardingNameZones' argument on the device RPC. RPC plumbing, named with the DeviceRemote prefix mobileexports keeps
// out of the bindings, as every RPC message type is.
type DeviceRemoteForwardingNameZones struct {
	NetworkId connect.Id
	// <net>.<root>, and the alias zone where one is chosen.
	Zones []string
	// The labels the network's zone publishes, which no client name shadows.
	PublishedNames []string
	// Whether PublishedNames was read. False leaves the component the ones it holds, since gob carries an empty list and
	// none alike.
	PublishedNamesKnown bool
}

// Why the component refuses the hand-over, nil for a good one: it names a network and one zone or more, each of two
// labels or more, so none stands above every network's, within the bound.
func (self *DeviceRemoteForwardingNameZones) check() error {
	if self == nil || self.NetworkId == (connect.Id{}) || len(self.Zones) == 0 {
		return errors.New("the private names' zones name a network and a zone")
	}
	byteCount := 0
	for _, zone := range self.Zones {
		byteCount += len(zone)
		if first, rest, ok := strings.Cut(strings.TrimSuffix(zone, "."), "."); !ok || first == "" || rest == "" || deviceForwardNameMaxByteCount < len(zone) {
			return errors.New("a zone of the private names is no zone of a network")
		}
	}
	for _, name := range self.PublishedNames {
		byteCount += len(name)
	}
	if deviceForwardNameZonesMaxByteCount < byteCount {
		return errors.New("the private names' zones are past their bound")
	}
	return nil
}

// See deviceForwardingNameZonesChannel.
func (self *DeviceLocal) forwardingNameZones(names *DeviceRemoteForwardingNameZones) error {
	host, err := self.forwardingChannelHost("forwardingNameZones")
	if err != nil {
		return err
	}
	return host.nameZones(names)
}

// The device RPC's ForwardingNameZones (the file's comment).
func (self *DeviceLocalRpc) ForwardingNameZones(names *DeviceRemoteForwardingNameZones, _ RpcVoid) error {
	return self.deviceLocal.forwardingNameZones(names)
}

// See deviceForwardingNameZonesChannel.
func (self *DeviceRemote) forwardingNameZones(names *DeviceRemoteForwardingNameZones) error {
	_, err := deviceRemoteForwardingCall[RpcVoid](self, "DeviceLocalRpc.ForwardingNameZones", names)
	return err
}
