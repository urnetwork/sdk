//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

// page_human_input_js.go -- what the agents of this Worker ask the person to type in
// private (T42). The core asks its host, whose requests a controller shows; the key
// origin's own sheet takes the answer, and the browser's passkey lets it go, on a press
// of its own in the page that has a name of its own, so that no other act's button
// confirms it.

import (
	"context"
	"sync/atomic"

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sidecar"
)

// The presence step's name, for which the frame and the page have words
// (loader.js's agentSaves).
const pagePresencePrivateInput = "private_input"

// The part of the page's host that asks. Without inputs it asks nothing, and the core
// refuses what would need it.
type pageHostInputs struct {
	inputs atomic.Pointer[sdk.SidecarPageInputs]
}

// See sidecar.HumanInputProvider.
func (self *pageHostInputs) HumanInputFor(owner *sidecar.Sidecar) *sidecar.HumanInput {
	inputs := self.inputs.Load()
	if inputs == nil {
		return nil
	}
	return inputs.HumanInputFor(owner)
}

// The network's requests, which its host asks with from now on.
func startPageInputs(network *pageNetwork, presence *pageControllerPresence) *sdk.SidecarPageInputs {
	inputs := sdk.NewSidecarPageInputs(network.ctx, func(ctx context.Context) sidecar.SidecarPresenceCheck {
		return presence.Check(ctx, pagePresencePrivateInput, "")
	})
	if network.host != nil {
		network.host.inputs.Store(inputs)
	}
	return inputs
}
