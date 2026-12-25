//go:build js && wasm && sidecar_page

// The person's own provider keys in the member Worker (DESIGN-THIRD-PASS §56.11): this browser gets its copy of a key
// from another of the person's devices, and a run here may use it. No operation and no reply has a key.
package main

import (
	"github.com/urnetwork/sidecar"
)

// The keys' hold in the member Worker.
type pageProviderKeys struct {
	detach func()
}

// Ends the hold, also where a Worker is left open after a sign-out. A second call does nothing.
func (self *pageProviderKeys) SignedOut() {
	self.detach()
}

func (self *pageProviderKeys) Close() {
	self.detach()
}

// The core checks at each use that this is the member's own device, admitted and in good standing.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name: "keys",
		start: func(network *pageNetwork) (pageComponent, error) {
			if !network.memberDevice || network.ephemeral {
				return nil, sidecar.ErrDeviceSealRefused
			}
			detach, err := network.local.InstallPageProviderKeys()
			if err != nil {
				return nil, err
			}
			return &pageProviderKeys{detach: detach}, nil
		},
	})
}
