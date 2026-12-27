//go:build js && wasm && sidecar_page

// ur.io's Harness in the page Worker (DESIGN-COMPUTE §7.5, D-HARN-15; HARN-M13-04): the part that puts the root's page
// host (sidecar's harness_page_host.go) over the network's Harness, so the bot tab on ur.io's pages runs the apps'
// Harness here, a full member device, on the local profile with its file tools over the browser's in-memory workspace
// (sidecar's harness_workspace_js.go, 64 MiB).
//
//   - Requests: the page's harness_* operations (harness_agent, harness_agents, harness_prompt, harness_respond_ui,
//     harness_close) reach the page host before sidecarworker sees them (components_js.go). They came through the key
//     origin's frame, which takes a message only from ur.io's page at its exact origin and checks its shape
//     (mmm's sidecar.ur.io/v1/loader.js), so each is the person's act in the page: the page host gives every prompt
//     the person's origin, never one a message names.
//   - Events: every agent's events go to the page as JSON through the Worker's event function, which worker.js sets
//     on its scope before it runs this program (pageHarnessEventFunctionName), and which passes each to the frame and
//     on to the page at its exact origin, and to the network's other tabs. Where none is set, as in a Worker that
//     relays, nothing is posted.
//   - Approvals a run raises reach the page as approval_pending events; the page decides them through the page
//     Worker's approval channel (CACL-M13-02), as an approval-capable app does.
//   - harness_continue continues one of the person's runs, another device's or a run this page left, through the
//     Sidecar's continuer (SessionContinue) over its record, so a web chat and a desktop's take each other up
//     (§24.7, CTXH-M13-02).
//
// It registers from this file, so main.go names no Harness. On close, the page host stops posting and each running
// agent stops at its next item boundary; the Sidecar's compute component closes the Harness after.

package main

import (
	"context"
	"syscall/js"

	"github.com/urnetwork/sidecar"
)

// The part's name in the network's status.
const pageHarnessComponentName = "harness"

// The global function worker.js sets for the Harness's events: it takes one event message's JSON.
const pageHarnessEventFunctionName = "urnetworkSidecarHarnessEvent"

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:       pageHarnessComponentName,
		start:      startPageHarness,
		operations: sidecar.HarnessPageOperation,
	})
}

// The network's Harness behind its page host.
type pageHarness struct {
	host *sidecar.HarnessPageHost
	// the network's one remote control, which the host closes; nil for none
	remote sidecar.HarnessPageRemote
}

var _ pageRequestHandler = (*pageHarness)(nil)

// The page host over the network's Harness, posting to the Worker's event function; the Sidecar's refusal where its
// compute component did not construct.
func startPageHarness(network *pageNetwork) (pageComponent, error) {
	harness, err := network.local.Harness()
	if err != nil {
		return nil, err
	}
	return newPageHarnessWithRoster(&sidecar.HarnessPageHostArgs{
		Harness: harness, Continue: network.local.SessionContinue, Port: pageHarnessEventPort{},
		// what a lost tab of this browser left unsent is part of the run the next one goes on with
		File: func(ctx context.Context) error {
			record, err := network.local.Record()
			if err != nil {
				return err
			}
			return record.Flush(ctx)
		},
		Remote:     network.local.NewPageHarnessRemote(),
		RemoteList: network.local.RemoteHarnessList, WatchRemote: network.local.WatchRemoteHarnesses,
		Picker: network.local.InferTaskPicker, SetPick: network.local.SetInferTaskPick,
	})
}

// The page host over harness, posting to port, continuing runs through continues where it is not nil.
func newPageHarness(harness *sidecar.Harness, continues func() (*sidecar.SessionContinue, error), port sidecar.HarnessPagePort) (*pageHarness, error) {
	return newPageHarnessWithRoster(&sidecar.HarnessPageHostArgs{Harness: harness, Port: port, Continue: continues})
}

// The network owns the roster reader. No page-supplied identity or
// session opener can replace it.
func newPageHarnessWithRoster(args *sidecar.HarnessPageHostArgs) (*pageHarness, error) {
	host, err := sidecar.NewHarnessPageHost(args)
	if err != nil {
		if args != nil && args.Remote != nil {
			args.Remote.Close()
		}
		return nil, err
	}
	return &pageHarness{host: host, remote: args.Remote}, nil
}

// The remote control of network's Harness, which the threads of its other harnesses are opened by too; nil where the
// Harness did not start.
func pageHarnessRemoteOf(network *pageNetwork) sidecar.HarnessPageRemote {
	for _, entry := range network.components {
		if harness, ok := entry.component.(*pageHarness); ok {
			return harness.remote
		}
	}
	return nil
}

// The page host's reply.
func (self *pageHarness) HandleJson(ctx context.Context, requestJson []byte) []byte {
	return self.host.HandleJson(ctx, requestJson)
}

// Closes the page host; the Sidecar's compute component closes the Harness.
func (self *pageHarness) Close() {
	self.host.Close()
}

// The Worker's event function, read at each post, so a Worker that sets it later is heard from then on.
type pageHarnessEventPort struct{}

// Passes message's JSON to the event function, where worker.js set one.
func (self pageHarnessEventPort) Post(message []byte) {
	post := js.Global().Get(pageHarnessEventFunctionName)
	if post.Type() != js.TypeFunction {
		return
	}
	post.Invoke(string(message))
}
