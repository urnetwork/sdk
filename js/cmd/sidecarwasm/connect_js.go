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

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/harnesslink"
)

// The part's name in the network's status.
const pageConnectPartName = "connect"

// Registers the part, which every opened network on this leg then takes.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name:      pageConnectPartName,
		configure: configurePageConnect,
		// a quick burner reads its mailbox on a client generation of its own, and takes no overlay. The core's follower
		// attaches its head witness itself, as it does for any device with no page connect parts (I-16)
		configureBurner: configurePageConnect,
		start:           startPageConnect,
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
		bridge:  device.AppLinkBridgeSettings(),
	}
}

// Puts the browser's WebSocket under every connection of the network, and its fetch under api.
func configurePageConnect(settings *sidecar.SidecarSettings) error {
	return sidecar.ApplyPageConnect(
		settings,
		connect.NewBrowserWebSocketCarrier(defaultPageConnectSettings().carrier),
		newPageFetchTransport(defaultPageFetchSettings()),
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
		OverlayLinks: &harnesslink.Links{Settings: settings.bridge},
		Settings:     settings.parts,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(network.ctx)
	// a calendar or a service under a private name of the network: the browser runs no bridge, so the core opens a link
	// to the running device that the name is of
	removeNames, err := network.local.InstallAppServiceOverlay(ctx, &harnesslink.Links{Settings: settings.bridge})
	if err != nil {
		cancel()
		remove()
		return nil, err
	}
	self := &pageConnect{network: network, parts: parts, remove: func() {
		removeNames()
		remove()
	}, cancel: cancel}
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
			// a panic ends this opening alone, and the next event asks again
			connect.HandleError(self.openReplica)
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
