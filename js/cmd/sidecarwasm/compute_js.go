//go:build js && wasm && sidecar_page

// ur.io's page Worker's compute (DESIGN-COMPUTE §7.5, D-HARN-15; HARN-M13-01): on the sidecar_page leg the root's
// compute components construct with the network's Sidecar, as on the apps' leg (compute_sidecar.go), and this part
// opens the Sidecar's Harness, whose component then joins the Sidecar as an app's bot tab adds it at first use. The page
// host that carries the page's prompts to the Harness and its events back is HARN-M13-04's (harness_js.go), and the
// in-memory workspace a local agent needs there is too: until both land the Harness starts no agent on this leg
// (harness_workspace_js.go's refusal), so nothing here runs a model call or a tool.

package main

import (
	"github.com/urnetwork/sidecar"
)

// The part's name in the network's status.
const pageComputeComponentName = "compute"

func init() {
	registerPageComponent(&pageComponentRegistration{name: pageComputeComponentName, start: startPageCompute})
}

// The network's Harness, which the root's compute component owns and closes with the Sidecar.
type pageCompute struct {
	harness *sidecar.Harness
}

// Opens the network's Harness, its component added to the Sidecar; the Sidecar's refusal where its compute component
// did not construct.
func startPageCompute(network *pageNetwork) (pageComponent, error) {
	harness, err := network.local.Harness()
	if err != nil {
		return nil, err
	}
	return &pageCompute{harness: harness}, nil
}

// Nothing to end: the Sidecar's compute component closes the Harness as the Sidecar ends.
func (self *pageCompute) Close() {
}
