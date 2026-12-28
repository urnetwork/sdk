//go:build js && wasm && sidecar_page

// The person's own provider keys (DESIGN-THIRD-PASS §56.11) and their SSH keys for git hosts (§57, DESIGN-UI.md D-UI-60) in
// the member Worker: this browser gets its copy of a key from another of the person's devices, and a run here may use it. No
// operation and no reply has a key.
package main

import (
	"github.com/urnetwork/sidecar"
)

// The keys' hold in the member Worker.
type pageHeldKeys struct {
	detaches []func()
}

// Ends the hold, also where a Worker is left open after a sign-out. A second call does nothing.
func (self *pageHeldKeys) SignedOut() {
	for _, detach := range self.detaches {
		detach()
	}
}

func (self *pageHeldKeys) Close() {
	self.SignedOut()
}

// The core checks at each use that this is the member's own device, admitted and in good standing.
func init() {
	registerPageComponent(&pageComponentRegistration{
		name: "keys",
		start: func(network *pageNetwork) (pageComponent, error) {
			if !network.memberDevice || network.ephemeral {
				return nil, sidecar.ErrDeviceSealRefused
			}
			held := &pageHeldKeys{}
			for _, install := range []func() (func(), error){network.local.InstallPageProviderKeys, network.local.InstallPageGitHostKeys} {
				detach, err := install()
				if err != nil {
					held.Close()
					return nil, err
				}
				held.detaches = append(held.detaches, detach)
			}
			return held, nil
		},
	})
}
