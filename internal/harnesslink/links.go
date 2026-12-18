//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// The enrolled app and the Worker each originate a direct, sidecar-held
// overlay link. A VPN, browser or host cannot provide an alternative dial.
package harnesslink

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	connectprotocol "github.com/urnetwork/connect/protocol"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

var (
	// A link's local NAT answers every dial with this: nothing leaves from the local stack.
	errNoLocalRoute = errors.New("an overlay link takes no route from the local stack")
	// A link the rules do not hold whole, or one to another network's host.
	ErrLink = errors.New("an overlay link this host does not build")
)

// Builds overlay links over the bridge's dedicated link.
type Links struct {
	Settings *device.BridgeSettings
}

var _ sidecar.PageOverlayLinks = (*Links)(nil)

// See sidecar.PageOverlayLinks.
func (self *Links) OpenLink(ctx context.Context, args *sidecar.PageOverlayLinkArgs, receive connect.ReceivePacketFunction) (sidecar.SidecarEgressLink, error) {
	target, ok := device.BridgeComputeExitTarget(args.Link)
	if !ok {
		return nil, fmt.Errorf("%w: ids or keys of another size, or a share's", ErrLink)
	}
	settings := *self.Settings
	settings.LinkSign = func(ctx context.Context, delegation *bridge.WindowDelegation) ([]byte, error) {
		request, err := DelegationRequest(delegation)
		if err != nil {
			return nil, err
		}
		return args.Sign(request)
	}
	settings.LinkTargetKey = func(ctx context.Context, targetSidecarId connect.Id, targetClientId connect.Id) ([]byte, error) {
		return args.Binding(ctx, sidecar.Id(targetClientId))
	}
	linkCtx, cancel := context.WithCancel(ctx)
	host := &Host{Settings: &settings, newGenerator: args.NewGenerator, Receive: receive}
	dedicated, err := device.NewBridgeDedicatedLink(linkCtx, host, &settings, args.NetworkId.Bytes(), args.SidecarId.Bytes(), target)
	if err != nil {
		cancel()
		return nil, err
	}
	return &link{
		source:    connect.SourceId(connect.Id(args.ClientId)),
		target:    target,
		dedicated: dedicated,
		cancel:    cancel,
		changed:   make(chan struct{}),
	}, nil
}

// What the link asks to have signed, from the body it would sign.
func DelegationRequest(delegation *bridge.WindowDelegation) (*sidecar.BridgeDelegationRequest, error) {
	ids := []sidecar.Id{}
	for _, idBytes := range [][]byte{delegation.GetNetworkId(), delegation.GetSubjectSidecarId(), delegation.GetWindowClientId(), delegation.GetTargetSidecarId()} {
		id, err := sidecar.IdFromBytes(idBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: a delegation's id", sidecar.ErrBridgeDelegationRefused)
		}
		ids = append(ids, id)
	}
	if 0 < len(delegation.GetShareId()) {
		return nil, fmt.Errorf("%w: a share's delegation", sidecar.ErrBridgeDelegationRefused)
	}
	return &sidecar.BridgeDelegationRequest{
		NetworkId:             ids[0],
		SubjectSidecarId:      ids[1],
		WindowClientId:        ids[2],
		WindowClientPublicKey: delegation.GetWindowClientPublicKey(),
		TargetSidecarId:       ids[3],
		NotAfter:              time.UnixMilli(delegation.GetNotAfterMs()),
	}, nil
}

// The dedicated link's host: a fixed window of one window client to the target, in ProvideMode_Network, its replies to
// the window's stack.
type Host struct {
	Settings     *device.BridgeSettings
	newGenerator func(ctx context.Context, targetClientId connect.Id, settings *connect.ApiMultiClientGeneratorSettings) connect.MultiClientGenerator
	Receive      connect.ReceivePacketFunction
}

var _ device.BridgeHost = (*Host)(nil)

// See device.BridgeHost: a link of this network alone, never a share's.
func (self *Host) NewBridgeLink(ctx context.Context, target connect.Id, subject connect.Id, shareAliases []netip.Prefix,
	sign func(windowClientId connect.Id, windowClientPublicKey []byte, notAfter time.Time) ([]byte, error),
) (connect.UserNatClient, error) {
	if shareAliases != nil || self.newGenerator == nil {
		return nil, fmt.Errorf("%w: a share's link, or no generation to mint under", ErrLink)
	}
	multiClientSettings := device.BridgeLinkMultiClientSettings(self.Settings)
	if err := device.CheckBridgeLinkMultiClientSettings(multiClientSettings, self.Settings.LinkAllowDirect); err != nil {
		return nil, err
	}
	multiClientSettings.LocalDialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			return nil, errNoLocalRoute
		},
	}
	generator := self.newGenerator(ctx, target, device.BridgeLinkApiMultiClientGeneratorSettings(nil))
	return connect.NewRemoteUserNatMultiClient(ctx, device.NewBridgeLinkGenerator(ctx, generator, sign), self.Receive,
		connectprotocol.ProvideMode_Network, multiClientSettings), nil
}

// One overlay link to one device.
type link struct {
	source    connect.TransferPath
	target    device.BridgeLinkTarget
	dedicated *device.BridgeDedicatedLink
	cancel    context.CancelFunc
	// never closes: a link reaches one device for its life
	changed   chan struct{}
	closeOnce sync.Once
}

var _ sidecar.SidecarEgressLink = (*link)(nil)

// See sidecar.SidecarEgressLink: the enrolled sender's own client.
func (self *link) Source() connect.TransferPath {
	return self.source
}

// See sidecar.SidecarEgressLink: a same-network link's mode.
func (self *link) ProvideMode() connectprotocol.ProvideMode {
	return connectprotocol.ProvideMode_Network
}

// See sidecar.SidecarEgressLink: refused, the packet still the caller's, while the link builds or has ended. The
// window's TCP sends it again.
func (self *link) SendPacket(source connect.TransferPath, provideMode connectprotocol.ProvideMode, packet []byte, timeout time.Duration) bool {
	client := self.dedicated.Client()
	if client == nil {
		return false
	}
	return client.SendPacket(source, provideMode, packet, timeout)
}

// See sidecar.SidecarEgressLink: the device's client, known from the start, and no country.
func (self *link) Exit() (sidecar.Id, string, bool, <-chan struct{}) {
	return sidecar.Id(self.target.ClientId), "", true, self.changed
}

// See sidecar.SidecarEgressLink: the dedicated link, joined.
func (self *link) Close() {
	self.closeOnce.Do(func() {
		self.cancel()
		self.dedicated.Close()
	})
}
