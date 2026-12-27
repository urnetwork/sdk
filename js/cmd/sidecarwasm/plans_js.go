//go:build js && wasm && sidecar_page

// Personal plans on ur.io (§30.12). Only the full Worker owns a host.
// Automatic and selected routes use its C4 client generation.
package main

import (
	"context"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// The network's private plan host. It has no page event or token port.
type pagePlans struct {
	*sidecar.PlanPageHost
	cancel context.CancelFunc
}

// Register only in the full page build. A legacy network on that build
// answers unavailable, as does a burner.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name:       "plans",
		start:      startPagePlans,
		operations: sidecar.PlanPageOperation,
	})
}

// Give the dedicated exit the same lifetime as the enrolled Worker.
func startPagePlans(network *pageNetwork) (pageComponent, error) {
	if !network.memberDevice || network.ephemeral {
		return nil, sidecar.ErrDeviceSealRefused
	}
	ctx, cancel := context.WithCancel(network.ctx)
	if err := sidecar.InstallAppModelExits(ctx, network.local, sidecardevice.AppLinkBridgeSettings()); err != nil {
		cancel()
		return nil, err
	}
	host, err := sidecar.NewPlanPageHost(network.local)
	if err != nil {
		cancel()
		return nil, err
	}
	return &pagePlans{PlanPageHost: host, cancel: cancel}, nil
}

// The same cancellation applies when a Worker is left open after logout.
func (self *pagePlans) SignedOut() {
	self.Close()
}

// Stop sign-in and withdraw the named exit.
func (self *pagePlans) Close() {
	self.PlanPageHost.Close()
	self.cancel()
}
