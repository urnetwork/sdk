//go:build js && wasm && sidecar_page

// The network's sockets in ur.io's page Worker (sidecar DESIGN.md D-SOCK-18; owner decisions 1150 and 1440), which a person
// with a browser alone needs for their mail: it arrives on smtp/25/mx while the page is open, and goes out by ur/smtpedge.
// A Community page finds and reaches the store that another device of its network holds on them too (evs/store), and so does
// a quick burner, whose member's mailbox may be in one: on a network whose store is URnetwork's a burner has none. The core
// holds a page to those three names (SidecarSocketSettings.Names), and the service answers a page's origin on the routes
// behind them alone. A page with no member operations has none.

package main

import (
	"context"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const pageSocketsPartName = "sockets"

func init() {
	registerPageComponent(&pageComponentRegistration{
		name: pageSocketsPartName, start: startPageSockets, startBurner: startPageSockets,
	})
}

type pageSockets struct {
	cancel context.CancelFunc
	// closed once the part's work ended
	done chan struct{}
}

// Adds the core's component once the page's Sidecar has a network, which a page that opens for the first time has only
// later.
func startPageSockets(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.local == nil || (!network.memberDevice && !network.ephemeral) {
		return nil, errPageView
	}
	ctx, cancel := context.WithCancel(network.ctx)
	self := &pageSockets{cancel: cancel, done: make(chan struct{})}
	// an event only wakes the wait, since its goroutine must not block; capacity one, so events coalesce
	wake := make(chan struct{}, 1)
	removeEvents := network.local.AddEventCallback(func(event sidecar.SidecarEvent) {
		select {
		case wake <- struct{}{}:
		default:
		}
	})
	go connect.HandleError(func() {
		defer close(self.done)
		defer removeEvents()
		for network.local.Identity() == nil || network.ephemeral && network.local.StorageMode() == sidecar.StorageModeHosted {
			select {
			case <-ctx.Done():
				return
			case <-wake:
			}
		}
		component, err := network.local.NewSocketComponent(ctx)
		if err != nil {
			return
		}
		defer component.Close()
		remove, err := network.local.AddComponent(component)
		if err != nil {
			return
		}
		defer remove()
		<-ctx.Done()
	})
	return self, nil
}

// Takes the component off the Sidecar, and waits until it has ended.
func (self *pageSockets) Close() {
	self.cancel()
	<-self.done
}
