//go:build js && wasm && sidecar_page

// Receives the network's mail in ur.io's page Worker while its page is open, once a person chose this browser for it
// (sidecar DESIGN.md §15.5, D-SOCK-18; owner decision 1150). The core's mail runs the receiver, whose key is in this
// Worker's key store. This part starts the mail with the network, so that a page left open on another screen receives
// too. In a browser nobody chose, the mail starts at its first use, as the page's views start it (member_views_js.go).

package main

import (
	"context"

	"github.com/urnetwork/sidecar"
)

const pageMailPartName = "mail"

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageMailPartName, start: startPageMail})
}

type pageMail struct {
	cancel context.CancelFunc
}

// Tries at each of the Sidecar's events, since the choice reads only once the network's store is open.
func startPageMail(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.ctx == nil || network.local == nil || network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	ctx, cancel := context.WithCancel(network.ctx)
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
			if pageMailStarted(network.local) {
				return
			}
		}
	}()
	return &pageMail{cancel: cancel}, nil
}

// Whether the mail of a browser that was chosen runs now.
func pageMailStarted(local *sidecar.Sidecar) bool {
	client, err := local.Mail()
	if err != nil || !client.EnabledHere() {
		return false
	}
	_, err = local.StartMail()
	return err == nil
}

func (self *pageMail) Close() {
	self.cancel()
}
