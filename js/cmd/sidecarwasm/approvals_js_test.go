//go:build js && wasm && sidecar_page

// The page's approval gate waits for the browser's admission (approvals_js.go). test/sidecarwasm_boot.test.ts runs it.

package main

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A network opened without member operations, and a quick burner, start no gate. A member's page waits with none until
// the browser is admitted, and its sign-out and close end that wait.
func TestPageApprovalGateWaitsForAdmission(t *testing.T) {
	for _, network := range []*pageNetwork{{}, {memberDevice: true, ephemeral: true}} {
		if _, err := startPageApprovals(network); !errors.Is(err, sidecar.ErrSidecarApprovalNotEligible) {
			t.Fatalf("a page of no member device started a gate: %v", err)
		}
	}
	worker := testPageWorker(t)
	status, err := worker.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), Urls: testPageServiceUrls(), MemberDevice: true})
	if err != nil {
		t.Fatal(err)
	}
	running := false
	for _, component := range status.Components {
		running = running || component.Name == pageApprovalsComponentName && component.State == pageComponentStateRunning
	}
	if !running {
		t.Fatalf("the network's parts: %+v", status.Components)
	}
	network := worker.current()
	if _, err := network.local.ApprovalGate(); err == nil {
		t.Fatal("a gate stands before the browser is admitted")
	}
	network.signedOut()
	if err := worker.close(t.Context()); err != nil {
		t.Fatalf("close: %v", err)
	}
}
