//go:build js && wasm && sidecar_page

// The network's sockets in ur.io's page Worker (sidecar DESIGN.md D-SOCK-18; owner decisions 1150 and 1440), which a person
// with a browser alone needs for their mail: it arrives on smtp/25/mx while the page is open, and goes out by ur/smtpedge.
// A Community page reaches its network's store on them too (evs/store). The core holds a page to those three names
// (SidecarSocketSettings.Names), and the service answers a page's origin on the routes behind them alone.

package main

import (
	"context"
)

const pageSocketsPartName = "sockets"

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageSocketsPartName, start: startPageSockets})
}

// The part's component is the Sidecar's own, which ends it with itself.
type pageSockets struct{}

func (pageSockets) Close() {}

// Adds the core's component once the page's Sidecar has a network, which a page that opens for the first time has only
// later. A Sidecar that closes first ends the wait.
func startPageSockets(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.local == nil {
		return nil, errPageView
	}
	go func() {
		component, err := network.local.NewSocketComponent(context.Background())
		if err != nil {
			return
		}
		if _, err := network.local.AddComponent(component); err != nil {
			component.Close()
		}
	}()
	return pageSockets{}, nil
}
