//go:build js && wasm && sidecar_page

// A page registers its own service binding before consent. Neither an
// unopened device nor a second host can acquire service authority.
package main

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The public worker bridge carries no direct credential operation.
func TestPageLegServiceHostNeedsEnrollment(t *testing.T) {
	worker := testPageWorker(t)
	status := testOpenNetwork(t, worker, sidecar.NewId())
	registered := false
	for _, component := range status.Components {
		if component.Name == "services" {
			registered = component.State == pageComponentStateRunning
		}
	}
	if !registered {
		t.Fatal("the service host did not start")
	}
	local := worker.current().local
	if detach, err := local.InstallPageServices(); err == nil || detach != nil {
		t.Fatal("duplicate service host")
	}
	store, err := local.ConnectionStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(t.Context()); err == nil {
		t.Fatal("an unenrolled network listed service credentials")
	}
}
