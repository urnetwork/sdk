//go:build js && wasm && sidecar_page

// ur.io's disclosures in the page Worker (DESIGN-COMPUTE §2.8, §7.6; owner decision 794): the part that puts the root's
// disclosures page host (sidecar's page_disclosures.go) over the network's Sidecar, so Bot's disclosure card shows the
// whole signed text and the person acknowledges exactly that text here, a full member device, as in the apps. A run
// waiting on the acknowledgment goes on by itself; a ui_response still only declines (harness_js.go).
//
// Each read and each act waits on programsAuthorized: a page opened as one of the member's devices, standing in its
// config, reading the member's own vault under its consent. It registers from this file, so main.go names none of it.

package main

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The part's name in the network's status.
const pageDisclosuresComponentName = "disclosures"

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:       pageDisclosuresComponentName,
		start:      startPageDisclosures,
		operations: sidecar.DisclosurePageOperation,
	})
}

// The network's disclosures page host.
type pageDisclosures struct {
	host *sidecar.DisclosurePageHost
}

var _ pageRequestHandler = (*pageDisclosures)(nil)

// The page host over the network's Sidecar, behind the network's authorization.
func startPageDisclosures(network *pageNetwork) (pageComponent, error) {
	args := network.local.DisclosurePageHostArgs()
	args.Authorized = network.programsAuthorized
	host, err := sidecar.NewDisclosurePageHost(args)
	if err != nil {
		return nil, err
	}
	return &pageDisclosures{host: host}, nil
}

// The page host's reply.
func (self *pageDisclosures) HandleJson(ctx context.Context, requestJson []byte) []byte {
	return self.host.HandleJson(ctx, requestJson)
}

// Closes the page host at sign-out, as the network's credentials are withdrawn.
func (self *pageDisclosures) SignedOut() {
	self.Close()
}

// Closes the page host.
func (self *pageDisclosures) Close() {
	self.host.Close()
}
