//go:build js && wasm && sidecar_page

// ur.io's private input in the page Worker (DESIGN-COMPUTE §37.15; QD-2000): the part that gives the network's Sidecar
// the page's own HumanInputProvider (sidecar's page_human_input.go), so a call of the page's Harness that needs a
// human-only input asks the person here, in the key origin's frame.
//
//   - Provider: the Sidecar asks its SidecarHost, this Worker's pageHost, which answers with the network's part once it
//     started, and nil before, after sign-out and on a quick burner, where every such call is refused as unavailable.
//   - Requests: the frame's own human_input_* operations (mmm's sidecar.ur.io/v1/loader.js), which it refuses from a
//     page and never relays from another tab, reach the part before sidecarworker sees them (components_js.go).
//   - Events: a changed view goes to the frame through the Worker's event function as a message of kind human_input,
//     which worker.js keeps from every page and from the network's other tabs.
//   - Presence: each answer is confirmed by a ceremony of the page's approval channel (member_replica.go), so
//     presence_answer and presence_cancel answer it as they answer a decision's.

package main

import (
	"context"
	"sync"

	"github.com/urnetwork/sidecar"
)

// The part's name in the network's status.
const pageHumanInputComponentName = "human_input"

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:       pageHumanInputComponentName,
		start:      startPageHumanInput,
		operations: sidecar.PageHumanInputOperation,
	})
}

// The parts of the network its SidecarHost answers for on this leg. Safe for concurrent use.
type pageHostParts struct {
	stateLock sync.Mutex
	human     *sidecar.PageHumanInput
}

// Makes human the host's private input, nil for none.
func (self *pageHostParts) setHuman(human *sidecar.PageHumanInput) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.human = human
}

var _ sidecar.HumanInputProvider = (*pageHost)(nil)

// The network's private input for owner, nil until the part started.
func (self *pageHost) HumanInputFor(owner *sidecar.Sidecar) *sidecar.HumanInput {
	self.parts.stateLock.Lock()
	human := self.parts.human
	self.parts.stateLock.Unlock()
	return human.HumanInputFor(owner)
}

// The network's private input.
type pageHumanInput struct {
	host *pageHost
	page *sidecar.PageHumanInput
}

var _ pageRequestHandler = (*pageHumanInput)(nil)

// Starts private input on a network opened as one of the member's devices, whose approval channel confirms it.
func startPageHumanInput(network *pageNetwork) (pageComponent, error) {
	if !network.memberDevice || network.ephemeral || network.host == nil {
		return nil, sidecar.ErrHumanInputUnavailable
	}
	page, err := sidecar.NewPageHumanInput(&sidecar.PageHumanInputArgs{Approvals: network.pageApprovals, Port: pageHarnessEventPort{}})
	if err != nil {
		return nil, err
	}
	network.host.parts.setHuman(page)
	return &pageHumanInput{host: network.host, page: page}, nil
}

// The part's reply to the frame.
func (self *pageHumanInput) HandleJson(ctx context.Context, requestJson []byte) []byte {
	return self.page.HandleJson(ctx, requestJson)
}

// Withdrawn at sign-out, as the network's credentials are.
func (self *pageHumanInput) SignedOut() {
	self.Close()
}

// Ends every dialog and takes the part off the host.
func (self *pageHumanInput) Close() {
	self.host.parts.setHuman(nil)
	self.page.Close()
}
