//go:build js && wasm && sidecar_page

// ur.io's page Worker's connect client (DESIGN §18.8's carrier row, DESIGN-COMPUTE §7.5, D-HARN-15; owner decision 794;
// HARN-M13-03). It registers one part of the page Worker, in two steps:
//
//	configure  before the network's Sidecar is made, puts C4's browser WebSocket under every connection and the
//	           browser's fetch under api (sidecar.ApplyPageConnect). The Sidecar's client generation, its egress windows
//	           and its overlay windows then all reach the platform over that WebSocket, each with its own token
//	start      once the network is open, adds the Sidecar's page connect parts (sidecar.NewPageConnect): HeadCheck, and
//	           the dial to a remote harness's overlay address, whose links this file builds
//
// A link is the bridge's dedicated link (device.BridgeDedicatedLink) to one device: a fixed window of one window client,
// each contract held to the device's identity binding. Its local NAT dials nothing, so no packet leaves any other way.
// The page Worker's own bridge never runs: it routes nothing and serves no one.

package main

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

// The part's name in the network's status.
const pageConnectPartName = "connect"

var (
	// A link's local NAT answers every dial with this: nothing leaves from the page's own stack.
	errPageOverlayNoLocalRoute = errors.New("an overlay link takes no route from the page's own stack")
	// A link the rules do not hold whole, or one to another network's host.
	errPageOverlayLink = errors.New("an overlay link the page does not build")
)

// Registers the part, which every opened network on this leg then takes.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name:      pageConnectPartName,
		configure: configurePageConnect,
		start:     startPageConnect,
	})
}

// The tunables of the page Worker's connect part, each its own package's defaults.
type pageConnectSettings struct {
	carrier *connect.WebSocketCarrierSettings
	parts   *sidecar.PageConnectSettings
	// The overlay links': a phone's, since a page holds few links in a small heap.
	bridge *device.BridgeSettings
}

// Each package's own defaults, fresh each call.
func defaultPageConnectSettings() *pageConnectSettings {
	return &pageConnectSettings{
		carrier: connect.DefaultWebSocketCarrierSettings(),
		parts:   sidecar.DefaultPageConnectSettings(),
		bridge:  device.MobileBridgeSettings(),
	}
}

// Puts the browser's WebSocket under every connection of the network, and its fetch under api.
func configurePageConnect(settings *sidecar.SidecarSettings) error {
	return sidecar.ApplyPageConnect(
		settings,
		connect.NewBrowserWebSocketCarrier(defaultPageConnectSettings().carrier),
		pageFetchTransport{},
	)
}

// The network's connect parts.
type pageConnect struct {
	network *pageNetwork
	parts   *sidecar.PageConnect
	remove  func()
	cancel  context.CancelFunc
}

// Adds the Sidecar's page connect parts, and opens the network's member replica once the Sidecar has an identity, so
// HeadCheck and the overlay have the network's config without waiting for the page to read something.
func startPageConnect(network *pageNetwork) (pageComponent, error) {
	settings := defaultPageConnectSettings()
	parts, remove, err := sidecar.NewPageConnect(&sidecar.PageConnectArgs{
		Sidecar:      network.local,
		OverlayLinks: &pageOverlayLinks{settings: settings.bridge},
		Settings:     settings.parts,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(network.ctx)
	self := &pageConnect{network: network, parts: parts, remove: remove, cancel: cancel}
	// an event only wakes the loop, since its goroutine must not block; capacity one, so events coalesce
	wake := make(chan struct{}, 1)
	wake <- struct{}{}
	removeEvents := network.local.AddEventCallback(func(event sidecar.SidecarEvent) {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	go func() {
		defer removeEvents()
		for {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
			self.openReplica()
		}
	}()
	return self, nil
}

// Opens the network's member replica once the Sidecar has an identity. Before that it does nothing, and the event that
// brings one asks again; after, it finds the same replica, whose own state says whether it stands.
func (self *pageConnect) openReplica() {
	if self.network.local.Identity() != nil {
		self.network.standingReplica()
	}
}

// Takes the connect parts off the Sidecar, which ends them.
func (self *pageConnect) Close() {
	self.cancel()
	self.remove()
}

// Builds overlay links over the bridge's dedicated link (the file's comment).
type pageOverlayLinks struct {
	settings *device.BridgeSettings
}

var _ sidecar.PageOverlayLinks = (*pageOverlayLinks)(nil)

// See sidecar.PageOverlayLinks.
func (self *pageOverlayLinks) OpenLink(ctx context.Context, args *sidecar.PageOverlayLinkArgs, receive connect.ReceivePacketFunction) (sidecar.SidecarEgressLink, error) {
	target, ok := device.BridgeComputeExitTarget(args.Link)
	if !ok {
		return nil, fmt.Errorf("%w: ids or keys of another size, or a share's", errPageOverlayLink)
	}
	settings := *self.settings
	settings.LinkSign = func(ctx context.Context, delegation *bridge.WindowDelegation) ([]byte, error) {
		request, err := pageDelegationRequest(delegation)
		if err != nil {
			return nil, err
		}
		return args.Sign(request)
	}
	settings.LinkTargetKey = func(ctx context.Context, targetSidecarId connect.Id, targetClientId connect.Id) ([]byte, error) {
		return args.Binding(ctx, sidecar.Id(targetClientId))
	}
	linkCtx, cancel := context.WithCancel(ctx)
	host := &pageOverlayHost{settings: &settings, newGenerator: args.NewGenerator, receive: receive}
	dedicated, err := device.NewBridgeDedicatedLink(linkCtx, host, &settings, args.NetworkId.Bytes(), args.SidecarId.Bytes(), target)
	if err != nil {
		cancel()
		return nil, err
	}
	return &pageOverlayLink{
		source:    connect.SourceId(connect.Id(args.ClientId)),
		target:    target,
		dedicated: dedicated,
		cancel:    cancel,
		changed:   make(chan struct{}),
	}, nil
}

// What the link asks to have signed, from the body it would sign.
func pageDelegationRequest(delegation *bridge.WindowDelegation) (*sidecar.BridgeDelegationRequest, error) {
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
type pageOverlayHost struct {
	settings     *device.BridgeSettings
	newGenerator func(ctx context.Context, targetClientId connect.Id, settings *connect.ApiMultiClientGeneratorSettings) connect.MultiClientGenerator
	receive      connect.ReceivePacketFunction
}

var _ device.BridgeHost = (*pageOverlayHost)(nil)

// See device.BridgeHost: a link of this network alone, never a share's.
func (self *pageOverlayHost) NewBridgeLink(ctx context.Context, target connect.Id, subject connect.Id, shareAliases []netip.Prefix,
	sign func(windowClientId connect.Id, windowClientPublicKey []byte, notAfter time.Time) ([]byte, error),
) (connect.UserNatClient, error) {
	if shareAliases != nil || self.newGenerator == nil {
		return nil, fmt.Errorf("%w: a share's link, or no generation to mint under", errPageOverlayLink)
	}
	multiClientSettings := device.BridgeLinkMultiClientSettings(self.settings)
	if err := device.CheckBridgeLinkMultiClientSettings(multiClientSettings, self.settings.LinkAllowDirect); err != nil {
		return nil, err
	}
	multiClientSettings.LocalDialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			return nil, errPageOverlayNoLocalRoute
		},
	}
	generator := self.newGenerator(ctx, target, device.BridgeLinkApiMultiClientGeneratorSettings(nil))
	return connect.NewRemoteUserNatMultiClient(ctx, device.NewBridgeLinkGenerator(ctx, generator, sign), self.receive,
		connectprotocol.ProvideMode_Network, multiClientSettings), nil
}

// One overlay link to one device.
type pageOverlayLink struct {
	source    connect.TransferPath
	target    device.BridgeLinkTarget
	dedicated *device.BridgeDedicatedLink
	cancel    context.CancelFunc
	// never closes: a link reaches one device for its life
	changed   chan struct{}
	closeOnce sync.Once
}

var _ sidecar.SidecarEgressLink = (*pageOverlayLink)(nil)

// See sidecar.SidecarEgressLink: the page's own client.
func (self *pageOverlayLink) Source() connect.TransferPath {
	return self.source
}

// See sidecar.SidecarEgressLink: a same-network link's mode.
func (self *pageOverlayLink) ProvideMode() connectprotocol.ProvideMode {
	return connectprotocol.ProvideMode_Network
}

// See sidecar.SidecarEgressLink: refused, the packet still the caller's, while the link builds or has ended. The
// window's TCP sends it again.
func (self *pageOverlayLink) SendPacket(source connect.TransferPath, provideMode connectprotocol.ProvideMode, packet []byte, timeout time.Duration) bool {
	client := self.dedicated.Client()
	if client == nil {
		return false
	}
	return client.SendPacket(source, provideMode, packet, timeout)
}

// See sidecar.SidecarEgressLink: the device's client, known from the start, and no country.
func (self *pageOverlayLink) Exit() (sidecar.Id, string, bool, <-chan struct{}) {
	return sidecar.Id(self.target.ClientId), "", true, self.changed
}

// See sidecar.SidecarEgressLink: the dedicated link, joined.
func (self *pageOverlayLink) Close() {
	self.closeOnce.Do(func() {
		self.cancel()
		self.dedicated.Close()
	})
}
