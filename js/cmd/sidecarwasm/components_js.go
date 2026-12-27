//go:build js && wasm && (sidecar_http || sidecar_page)

// The parts each leg adds to the page Worker's opened network, every one registered from its own file's init function,
// so a part joins the main without an edit to main.go (HARN-M13-01). On the sidecar_page leg, ur.io's page Worker's
// (DESIGN §18.10, owner decision 794), that is the compute part (compute_js.go) and, as their tasks land, the connect
// client over C4 (HARN-M13-03's connect_js.go) and the Harness's page host (HARN-M13-04's harness_js.go). On the
// sidecar_http leg, which the extension's Worker keeps, no file registers one, so a network there opens as it did
// before the page leg.
//
// A part's configure adjusts the network's settings before its Sidecar is made, in registration order, its
// configureMember those of a full member device's alone, and an error in either fails the open: a network missing a part
// its leg registers is not opened at all. Its start runs once the
// Worker over the Sidecar is made; a part that does not start is recorded as unavailable in the network's status, with
// no reason text, which could name a path or a value (I-13), and leaves what it serves refusing while the rest of the
// network runs, as the root's compute components do (compute_sidecar.go). The network closes the parts that started
// in reverse order, once each, outside every lock, before its Sidecar ends. A quick burner, memory only, takes no part.
//
// A part may answer some of the page's operations itself, as the Harness's page host answers harness_* (harness_js.go):
// its registration names them, and the Worker hands it each request of one of them before sidecarworker sees it, a
// part that did not start answering unavailable, so its operations never fall through to another's.

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// One started part of an opened network.
type pageComponent interface {
	// Ends the part, once, before the network's Sidecar ends.
	Close()
}

// What a file registers: its part's name, and what the part does to a network.
type pageComponentRegistration struct {
	name string
	// Adjusts the network's settings before its Sidecar is made; nil for none.
	configure func(settings *sidecar.SidecarSettings) error
	// Adjusts a full member device's settings, after configure; nil for none.
	configureMember func(settings *sidecar.SidecarSettings) error
	// Adjusts a quick burner's settings, the one step a burner takes; nil for none, so a part adds nothing to a burner
	// unless it says so here or in startBurner.
	configureBurner func(settings *sidecar.SidecarSettings) error
	// Starts the part on the opened network; nil for a part that only configures.
	start func(network *pageNetwork) (pageComponent, error)
	// Starts the part on an opened quick burner; nil for none.
	startBurner func(network *pageNetwork) (pageComponent, error)
	// Whether op is one of the page's operations the part answers; nil for none.
	operations func(op string) bool
}

// A started part that answers the operations its registration names.
type pageRequestHandler interface {
	// The reply to requestJson, one of the part's operations.
	HandleJson(ctx context.Context, requestJson []byte) []byte
}

// Every registration, in the order the files' init functions made them, their names' sorted order. Written only during
// the package's init, so read without a lock after it.
var pageComponentRegistrations = []*pageComponentRegistration{}

// Registers a part, from an init function in the part's own file. An empty name, a part that neither configures nor
// starts, or a name registered twice is a build error, which panics.
func registerPageComponent(registration *pageComponentRegistration) {
	registered := slices.ContainsFunc(pageComponentRegistrations, func(other *pageComponentRegistration) bool {
		return other.name == registration.name
	})
	idle := registration.configure == nil && registration.configureMember == nil && registration.start == nil
	if registration.name == "" || idle || registered {
		panic(fmt.Sprintf("page component %q registered twice or with nothing to do", registration.name))
	}
	pageComponentRegistrations = append(pageComponentRegistrations, registration)
}

// The states a part's view answers.
const (
	pageComponentStateRunning     = "running"
	pageComponentStateUnavailable = "unavailable"
)

// What one registration came to on one network: its part, or nil where it did not start.
type pageComponentEntry struct {
	name      string
	component pageComponent
	started   bool
}

// A part as the network's status shows it.
type pageComponentView struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// Runs each registration's configure on settings, in order, and on a full member device's its configureMember after it.
// The first error is the open's.
func configurePageComponents(registrations []*pageComponentRegistration, settings *sidecar.SidecarSettings, memberDevice bool) error {
	for _, registration := range registrations {
		steps := []func(settings *sidecar.SidecarSettings) error{registration.configure}
		if memberDevice {
			steps = append(steps, registration.configureMember)
		}
		for _, configure := range steps {
			if configure == nil {
				continue
			}
			if err := configure(settings); err != nil {
				return fmt.Errorf("page component %s: %w", registration.name, err)
			}
		}
	}
	return nil
}

// Runs each registration's configureBurner on a quick burner's settings, in order. The first error is the open's.
func configurePageBurnerComponents(registrations []*pageComponentRegistration, settings *sidecar.SidecarSettings) error {
	for _, registration := range registrations {
		if registration.configureBurner == nil {
			continue
		}
		if err := registration.configureBurner(settings); err != nil {
			return fmt.Errorf("page component %s: %w", registration.name, err)
		}
	}
	return nil
}

// What start makes on network: nil for a part that refuses, or panics, which leaves the others and their network running.
func startPageComponent(start func(network *pageNetwork) (pageComponent, error), network *pageNetwork) pageComponent {
	var started pageComponent
	connect.HandleError(func() {
		if component, err := start(network); err == nil {
			started = component
		}
	})
	return started
}

// Starts each part a quick burner takes, in order; one that does not start is recorded and the rest start regardless.
func startPageBurnerComponents(registrations []*pageComponentRegistration, network *pageNetwork) []*pageComponentEntry {
	entries := []*pageComponentEntry{}
	for _, registration := range registrations {
		if registration.startBurner == nil {
			continue
		}
		entry := &pageComponentEntry{name: registration.name}
		if component := startPageComponent(registration.startBurner, network); component != nil {
			entry.component, entry.started = component, true
		}
		entries = append(entries, entry)
	}
	return entries
}

// Starts each registration's part on network, in order; one that does not start is recorded and the rest start
// regardless.
func startPageComponents(registrations []*pageComponentRegistration, network *pageNetwork) []*pageComponentEntry {
	entries := []*pageComponentEntry{}
	for _, registration := range registrations {
		entry := &pageComponentEntry{name: registration.name}
		if registration.start == nil {
			entry.started = true
		} else if component := startPageComponent(registration.start, network); component != nil {
			entry.component = component
			entry.started = true
		}
		entries = append(entries, entry)
	}
	return entries
}

// Closes the parts that started, in reverse order. One that panics as it closes keeps neither the parts before it nor the
// network's Sidecar, which closes after them, from ending.
func closePageComponents(entries []*pageComponentEntry) {
	for index := len(entries) - 1; 0 <= index; index -= 1 {
		if entry := entries[index]; entry.component != nil {
			connect.HandleError(entry.component.Close)
		}
	}
}

// The parts' views, in registration order; nil for none.
func pageComponentViews(entries []*pageComponentEntry) []*pageComponentView {
	if len(entries) == 0 {
		return nil
	}
	views := []*pageComponentView{}
	for _, entry := range entries {
		state := pageComponentStateUnavailable
		if entry.started {
			state = pageComponentStateRunning
		}
		views = append(views, &pageComponentView{Name: entry.name, State: state})
	}
	return views
}

// The reply to requestJson where its operation is one a registration names: the started part's, or unavailable where
// the part did not start. False where no registration names it, which leaves the request to the Worker.
func handlePageComponentRequest(ctx context.Context, entries []*pageComponentEntry, registrations []*pageComponentRegistration, requestJson []byte) ([]byte, bool) {
	request := &struct {
		Id        string `json:"id"`
		Operation string `json:"op"`
	}{}
	if json.Unmarshal(requestJson, request) != nil || request.Operation == "" {
		return nil, false
	}
	for index, registration := range registrations {
		if registration.operations == nil || !registration.operations(request.Operation) {
			continue
		}
		if index < len(entries) && entries[index].name == registration.name {
			if handler, ok := entries[index].component.(pageRequestHandler); ok {
				return handler.HandleJson(ctx, requestJson), true
			}
		}
		id := request.Id
		if !pageRequestIdReadable(id) {
			id = ""
		}
		refusal, err := json.Marshal(&sidecarworker.Reply{Id: id, Code: sidecarworker.CodeUnavailable})
		if err != nil {
			return nil, false
		}
		return refusal, true
	}
	return nil, false
}

// Whether a reply may repeat id: 1 to the Worker's RequestIdMaxByteCount of [A-Za-z0-9_-], as sidecarworker reads it.
func pageRequestIdReadable(id string) bool {
	if id == "" || sidecarworker.DefaultWorkerSettings().RequestIdMaxByteCount < len(id) {
		return false
	}
	for _, c := range []byte(id) {
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
