//go:build !js

// The VPN component's side of the Community call (device_sidecar_channel_community.go; STORAGE-814 T62; D-SDK-35;
// FS-146): each forwarding role's feed (sidecar.ForwarderCommunity) over the role's forwarding store, whose readers
// its Forwarder is built over on every tier (restart, device_sidecar_forward.go). Where api serves the log they are
// api's, gkm's and evs's own, byte for byte; where api marks it local_store they answer from the pages the sidecar
// role handed, which the Forwarder verifies as it verifies api's. A role's page goes to the feed of its network's
// Forwarder, which takes it or refuses it whole. With them, the conversions both ends of the call use: the component's
// here, and the role's (sidecar_forward_setup.go), which link the sidecar root, as the js leg never does.

package sdk

import (
	"crypto/sha256"
	"errors"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The readers a role's Forwarder is built over (the file's comment).
type deviceForwardReaders struct {
	community  *sidecar.ForwarderCommunity
	projection sidecar.ConfigProjectionReader
	heads      sidecar.ConfigHeadReader
	gkm        sidecar.ForwarderGkm
}

// The feed of role over its forwarding store, anchored at setup's Pending, and the Forwarder's readers over it: api's
// projection on F, the head reader heads, whose replay reads as it does, and gkm on F.
func deviceForwardCommunityReaders(
	role *deviceLocalForwarding,
	setup *bridge.ForwardingHandOff,
	client *sidecar.ForwardingClient,
	heads sidecar.ConfigHeadReader,
	sidecarId sidecar.Id,
	configRepoId sidecar.Id,
	forwarderSettings *sidecar.ForwarderSettings,
	running *atomic.Pointer[sidecar.Forwarder],
	clock sidecar.Clock,
) (*deviceForwardReaders, error) {
	role.stateLock.Lock()
	store := role.forwarderStore
	role.stateLock.Unlock()
	community, err := sidecar.NewForwarderCommunity(&sidecar.ForwarderCommunityArgs{
		NetworkId:    sidecar.Id(role.networkId),
		Pending:      setup.GetPending(),
		ConfigRepoId: configRepoId,
		Store:        store,
		Settings:     role.settings.Community,
		Clock:        clock,
	})
	if err != nil {
		return nil, err
	}
	return &deviceForwardReaders{
		community:  community,
		projection: community.Projection(client),
		heads: community.Heads(heads, &sidecar.ForwardingConfigHeadsArgs{
			NetworkId:    sidecar.Id(role.networkId),
			SidecarId:    sidecarId,
			ConfigRepoId: configRepoId,
			RepoKeyAt: func(generation uint64) *sidecar.EvsRepoKey {
				if forwarder := running.Load(); forwarder != nil {
					return forwarder.RepoKeyAt(generation)
				}
				return nil
			},
			Store:    store,
			Settings: sidecar.DefaultForwardingConfigHeadsSettings(forwarderSettings),
			Clock:    clock,
		}),
		gkm: community.Gkm(client.Gkm()),
	}, nil
}

// The Forwarder running and its feed, nil for none.
func (self *deviceLocalForwarding) currentCommunity() (*sidecar.Forwarder, *sidecar.ForwarderCommunity) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.forwarder, self.community
}

// One Community page for its network's Forwarder (device_sidecar_channel_community.go): taken by the feed, which hints
// the Forwarder to follow it, or refused whole; and where the component stands then.
func (self *deviceLocalForwardingHost) community(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
	if page == nil {
		return nil, errors.New("a Community page names a network")
	}
	role, err := self.role(page.NetworkId, false)
	if err != nil {
		return nil, err
	}
	if role == nil {
		return nil, errDeviceBridgeLegacy
	}
	forwarder, community := role.currentCommunity()
	if forwarder == nil || community == nil {
		return nil, errors.New("no forwarder runs for the network")
	}
	standing, err := community.TakeFor(forwarder, deviceForwardCommunityPageOf(page))
	if err != nil {
		return nil, err
	}
	return deviceRemoteForwardingCommunityStandingOf(standing), nil
}

// The call's page as the feed takes it.
func deviceForwardCommunityPageOf(page *DeviceRemoteForwardingCommunity) *sidecar.ForwarderCommunityPage {
	return &sidecar.ForwarderCommunityPage{
		GenesisSha256: page.GenesisSha256,
		SignedGenesis: page.SignedGenesis,
		Entries:       page.Entries,
		Rows:          page.Rows,
		Heads:         page.Heads,
		Gkm:           page.Gkm,
		GkmGroup:      page.GkmGroup,
		Paired:        page.Paired,
	}
}

// The role's page as the call carries it, for networkId.
func deviceRemoteForwardingCommunityOf(networkId connect.Id, page *sidecar.ForwarderCommunityPage) *DeviceRemoteForwardingCommunity {
	return &DeviceRemoteForwardingCommunity{
		NetworkId:     networkId,
		GenesisSha256: page.GenesisSha256,
		SignedGenesis: page.SignedGenesis,
		Entries:       page.Entries,
		Rows:          page.Rows,
		Heads:         page.Heads,
		Gkm:           page.Gkm,
		GkmGroup:      page.GkmGroup,
		Paired:        page.Paired,
	}
}

// The feed's standing as the call carries it.
func deviceRemoteForwardingCommunityStandingOf(standing *sidecar.ForwarderCommunityStanding) *DeviceRemoteForwardingCommunityStanding {
	carried := &DeviceRemoteForwardingCommunityStanding{
		Community:        standing.Community,
		Hosted:           standing.Hosted,
		NewestGeneration: standing.NewestGeneration,
		PageByteCount:    standing.PageByteCount,
	}
	if standing.Tip != nil {
		if tip, err := (proto.MarshalOptions{Deterministic: true}).Marshal(standing.Tip); err == nil {
			carried.Tip = tip
		}
	}
	for _, head := range standing.Heads {
		carried.Heads = append(carried.Heads, head.Bytes())
	}
	if standing.Wanted != nil {
		carried.Wanted = standing.Wanted.Bytes()
	}
	return carried
}

// The standing the call carried, as the role reads its next page from it; one that does not decode is refused.
func deviceForwardCommunityStandingOf(carried *DeviceRemoteForwardingCommunityStanding) (*sidecar.ForwarderCommunityStanding, error) {
	if carried == nil || carried.Community && carried.Hosted || carried.PageByteCount <= 0 {
		return nil, errors.New("the component answered an invalid Community standing")
	}
	if !carried.Community && (len(carried.Tip) != 0 || len(carried.Heads) != 0 || len(carried.Wanted) != 0 || carried.NewestGeneration != 0) {
		return nil, errors.New("a component outside Community returned store data")
	}
	standing := &sidecar.ForwarderCommunityStanding{
		Community:        carried.Community,
		Hosted:           carried.Hosted,
		NewestGeneration: carried.NewestGeneration,
		PageByteCount:    carried.PageByteCount,
	}
	if 0 < len(carried.Tip) {
		tip := &bridge.AuthPin{}
		if err := proto.Unmarshal(carried.Tip, tip); err != nil || tip.GetVersion() == 0 || len(tip.GetChain()) != sha256.Size {
			return nil, errors.New("the component's tip does not decode")
		}
		standing.Tip = tip
	}
	held := make(map[sidecar.ForwarderCommunityBase]bool)
	for _, head := range carried.Heads {
		base, err := sidecar.ParseForwarderCommunityBase(head)
		if err != nil || base.Version == 0 {
			return nil, errors.New("a head the component holds does not decode")
		}
		if held[base] {
			return nil, errors.New("the component listed a head twice")
		}
		held[base] = true
		standing.Heads = append(standing.Heads, base)
	}
	if 0 < len(carried.Wanted) {
		base, err := sidecar.ParseForwarderCommunityBase(carried.Wanted)
		if err != nil || base.Version == 0 {
			return nil, errors.New("the head the component wants does not decode")
		}
		if held[base] {
			return nil, errors.New("the component requested a head it already holds")
		}
		standing.Wanted = &base
	}
	return standing, nil
}
