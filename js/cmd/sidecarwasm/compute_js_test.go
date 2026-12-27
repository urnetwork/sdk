//go:build js && wasm && sidecar_page

// The page Worker on the sidecar_page leg, ur.io's from M13a (HARN-M13-01; DESIGN §18.10, owner decision 794), in Node
// under test/sidecarwasm_harness.mjs with the fake IndexedDB: the leg registers its compute part, an opened network
// starts it and reports it running, the network's Sidecar holds the Harness the root's compute component made, and
// closing the network ends the part before the Sidecar. test/sidecarwasm_boot.test.ts builds and runs them.

package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The leg this file builds for, and its compute part among the parts its files registered.
func TestPageLegRegistersItsComputePart(t *testing.T) {
	if pageLegName != "sidecar_page" {
		t.Fatalf("built for %s", pageLegName)
	}
	names := []string{}
	for _, registration := range pageComponentRegistrations {
		names = append(names, registration.name)
	}
	if !slices.Contains(names, pageComputeComponentName) {
		t.Fatalf("the page leg's parts are %v, without %s", names, pageComputeComponentName)
	}
}

// An unenrolled network opens on this leg with its compute part running, the Sidecar's Harness the part opened, and
// the Harness's component on the Sidecar, which closing the network ends with it.
func TestPageLegWorkerOpensWithItsCompute(t *testing.T) {
	worker := testPageWorker(t)
	networkId := sidecar.NewId()
	status := testOpenNetwork(t, worker, networkId)
	running := false
	for _, view := range status.Components {
		if view.Name == pageComputeComponentName {
			running = view.State == pageComponentStateRunning
		}
	}
	if !running {
		t.Fatalf("the network's parts: %+v", status.Components)
	}
	network := worker.current()
	harness, err := network.local.Harness()
	if err != nil {
		t.Fatalf("the Sidecar's Harness: %v", err)
	}
	var part *pageCompute
	for _, entry := range network.components {
		if compute, ok := entry.component.(*pageCompute); ok {
			part = compute
		}
	}
	if part == nil || part.harness != harness {
		t.Fatalf("the compute part holds %v, not the Sidecar's Harness", part)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := worker.close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := network.local.Harness(); err == nil {
		t.Fatal("the Harness answered after its network closed")
	}
}

// A part that does not start is reported unavailable with no reason text, the rest of the network running; one that does
// not configure fails the open, which opens nothing.
func TestPagePartsFailClosed(t *testing.T) {
	closed := 0
	runs := &pageComponentRegistration{name: "runs", start: func(network *pageNetwork) (pageComponent, error) {
		return &testPagePart{closed: &closed}, nil
	}}
	refusingStart := &pageComponentRegistration{name: "refuses", start: func(network *pageNetwork) (pageComponent, error) {
		return nil, sidecar.ErrSidecarClosed
	}}
	entries := startPageComponents([]*pageComponentRegistration{runs, refusingStart}, &pageNetwork{})
	views := pageComponentViews(entries)
	if len(views) != 2 || views[0].State != pageComponentStateRunning || views[1].Name != "refuses" ||
		views[1].State != pageComponentStateUnavailable {
		t.Fatalf("the views: %+v", views)
	}
	closePageComponents(entries)
	if closed != 1 {
		t.Fatalf("closing closed %d parts, not the one that started", closed)
	}
	refusingConfigure := &pageComponentRegistration{name: "misconfigures", configure: func(settings *sidecar.SidecarSettings) error {
		return sidecar.ErrSidecarClosed
	}}
	if err := configurePageComponents([]*pageComponentRegistration{refusingConfigure}, sidecar.DefaultSidecarSettings(), false); err == nil {
		t.Fatal("a part that does not configure let the open go on")
	}
}

// A part that panics as it starts reads unavailable, like one that refuses, and one that panics as it closes ends alone:
// the parts beside it start and close, on a network and on a quick burner.
func TestPagePartsOutliveAPanic(t *testing.T) {
	closed := 0
	starts := func(part pageComponent) func(network *pageNetwork) (pageComponent, error) {
		return func(network *pageNetwork) (pageComponent, error) {
			if part == nil {
				panic(errors.New("a synthetic panic"))
			}
			return part, nil
		}
	}
	registrations := []*pageComponentRegistration{}
	for _, row := range []struct {
		name string
		part pageComponent
	}{{name: "before", part: &testPagePart{closed: &closed}}, {name: "panics"}, {name: "after", part: &testPagePart{closed: &closed}}, {name: "closes badly", part: &testPanickingPagePart{}}} {
		registrations = append(registrations, &pageComponentRegistration{name: row.name, start: starts(row.part), startBurner: starts(row.part)})
	}
	want := []string{pageComponentStateRunning, pageComponentStateUnavailable, pageComponentStateRunning, pageComponentStateRunning}
	for what, start := range map[string]func(registrations []*pageComponentRegistration, network *pageNetwork) []*pageComponentEntry{
		"network": startPageComponents, "burner": startPageBurnerComponents,
	} {
		closed = 0
		entries := start(registrations, &pageNetwork{})
		states := []string{}
		for _, view := range pageComponentViews(entries) {
			states = append(states, view.State)
		}
		if !slices.Equal(states, want) {
			t.Fatalf("on a %s the parts are %v", what, states)
		}
		closePageComponents(entries)
		if closed != 2 {
			t.Fatalf("on a %s closing closed %d parts of the two beside the one that panics", what, closed)
		}
	}
}

// A part whose own work panics after its start ends that work alone: the program goes on, and the part still closes. Each
// part's work runs at the first yield, so what it reads is taken away before it reads it.
func TestPagePartsOutliveAPanicInTheirWork(t *testing.T) {
	testFakeOpfs(t)
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, sidecar.NewId())
	for _, part := range []struct {
		name  string
		start func(network *pageNetwork) (pageComponent, error)
		done  func(component pageComponent) <-chan struct{}
	}{
		{name: "approvals", start: startPageApprovals, done: func(component pageComponent) <-chan struct{} { return component.(*pageApprovals).done }},
		{name: "sockets", start: startPageSockets, done: func(component pageComponent) <-chan struct{} { return component.(*pageSockets).done }},
	} {
		network := &pageNetwork{networkId: sidecar.NewId(), ctx: t.Context(), local: worker.current().local, memberDevice: true}
		component, err := part.start(network)
		if err != nil {
			t.Fatalf("%s: %v", part.name, err)
		}
		network.local = nil
		// before the close, whose cancel ends work that never began
		<-part.done(component)
		component.Close()
	}

	network := &pageNetwork{networkId: sidecar.NewId(), ctx: t.Context(), local: worker.current().local, memberDevice: true}
	component, err := startPageStorageActs(network)
	if err != nil {
		t.Fatal(err)
	}
	staged := false
	component.(*pageStorageActs).staging = func() (*opfsRoot, error) {
		staged = true
		panic(errors.New("a synthetic panic"))
	}
	for step := 0; !staged; step += 1 {
		if step == 1000 {
			t.Fatal("the storage acts never looked for what a killed export staged")
		}
		if err := yieldToEventLoop(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	component.Close()
}

// A part that panics as it closes.
type testPanickingPagePart struct{}

func (self *testPanickingPagePart) Close() {
	panic(errors.New("a synthetic panic"))
}

// A part that counts its close.
type testPagePart struct {
	closed *int
}

func (self *testPagePart) Close() {
	*self.closed += 1
}
