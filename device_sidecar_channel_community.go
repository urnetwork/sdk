//go:build !sidecar_page

// The device channel's Community call (STORAGE-814 T62; D-SDK-35; §18.6's community row; FS-146; question
// storage-plan-vpn-community-handoff): on a Community network the log, the config and gkm's statements live in the
// network's local store, which api does not project, so the sidecar role hands its VPN component what the component's
// Forwarder reads, a page at a time, whenever the role runs (sidecar_forward_setup.go):
//
//	community   ForwardingCommunity(page): the log past the component's tip, each base's rows and head, the config
//	            repo's gkm statements and paired snapshot, each field proto bytes the component's
//	            feed checks itself (sidecar.ForwarderCommunity.Take), within its ForwardingCommunityPageByteCount;
//	            the answer is where the component stands, which the role reads its next page from
//
// An optional channel, beside deviceForwardingChannel: a device answers it or not, and the role type-asserts it, so a
// device built before it runs as before, the role's Community pages going nowhere. Over the device RPC the method is
// additive and listed in its method table, so an older extension answers it unknown, which is
// errDeviceForwardingUnreachable, the RPC staying up; DeviceRpcVersion stays 3. Nothing the call carries can widen a
// posture: the feed takes a page only on a network api marked local_store, every entry, statement, answer and head
// it takes is held to the anchor and verified by the Forwarder as api's, gkm's and evs's are. A paired device's
// reach comes signed by that device for this one, and routes nothing unless it checks under the key the log admits the
// device by. No key, state or delegation crosses.
//
// Untagged, as the RPC table is: on js the call refuses (device_sidecar_forward_js.go), and the feed, which needs the
// sidecar root, is device_sidecar_forward_community.go's. Safe for concurrent use.

package sdk

import (
	"errors"

	"github.com/urnetwork/connect"
)

// What the sidecar role asks of the device that runs the VPN component on a Community network, where a device
// answers it (the file's comment). Go only.
type deviceForwardingCommunityChannel interface {
	// One page for networkId's Forwarder, and where the component stands after it.
	forwardingCommunity(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error)
}

var (
	_ deviceForwardingCommunityChannel = (*DeviceLocal)(nil)
	_ deviceForwardingCommunityChannel = (*DeviceRemote)(nil)
)

// ForwardingCommunity's argument on the device RPC: the network and one page, each field proto bytes
// (sidecar.ForwarderCommunityPage). RPC plumbing, named with the DeviceRemote prefix mobileexports keeps out of the
// bindings, as every RPC message type is.
type DeviceRemoteForwardingCommunity struct {
	NetworkId connect.Id
	// The Genesis chain of the log the page is of, by which the component refuses another store's; empty from an app
	// before it.
	GenesisSha256 []byte
	// The Signed Genesis, verbatim, in the first page of a component that holds none.
	SignedGenesis []byte
	// The log's entries, consecutive, and each base's rows among them.
	Entries [][]byte
	Rows    [][]byte
	// A base's head as evs answered the role's read, in frames.
	Heads [][]byte
	// The config repo's Signed GenRotates, GroupForms and DelegationWraps.
	Gkm [][]byte
	// An optional serving-group index for a re-formed group's carried GenRotates.
	GkmGroup []byte
	// The whole paired set, each device with the reach it signed. One empty frame says that none is paired.
	Paired [][]byte
}

// ForwardingCommunity's answer: where the component stands (sidecar.ForwarderCommunityStanding).
type DeviceRemoteForwardingCommunityStanding struct {
	// api marked the network's log local_store, so the component takes pages; or api serves it, so it takes none.
	Community bool
	Hosted    bool
	// The Forwarder's newest stored entry, an encoded bridge.AuthPin, empty for none.
	Tip []byte
	// The bases whose heads the component holds, and the one it wants, each 40 bytes: the config version, then the
	// head's chain value; Wanted empty for none.
	Heads  [][]byte
	Wanted []byte
	// The newest generation of the config's keys the component holds.
	NewestGeneration uint64
	// The most bytes one page may carry.
	PageByteCount int64
}

// The device RPC's ForwardingCommunity (the file's comment). A refusal names no byte of the page.
func (self *DeviceLocalRpc) ForwardingCommunity(args *DeviceRemoteForwardingCommunity, reply **DeviceRemoteForwardingCommunityStanding) error {
	if args == nil {
		return errors.New("a Community page names a network")
	}
	standing, err := self.deviceLocal.forwardingCommunity(args)
	if err != nil {
		return err
	}
	*reply = standing
	return nil
}

// See deviceForwardingCommunityChannel.
func (self *DeviceLocal) forwardingCommunity(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
	host, err := self.forwardingChannelHost("forwardingCommunity")
	if err != nil {
		return nil, err
	}
	return host.community(page)
}

// See deviceForwardingCommunityChannel.
func (self *DeviceRemote) forwardingCommunity(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
	reply, err := deviceRemoteForwardingCall[*DeviceRemoteForwardingCommunityStanding](self, "DeviceLocalRpc.ForwardingCommunity", page)
	if err != nil {
		return nil, err
	}
	if reply == nil {
		return nil, errDeviceForwardingUnreachable
	}
	return reply, nil
}
