//go:build js && wasm && sidecar_page

// The page's approval gate waits for the browser's admission (approvals_js.go). test/sidecarwasm_boot.test.ts runs it.

package main

import (
	"context"
	"errors"
	"slices"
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
	status, err := worker.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), MemberId: testMemberId.String(), Urls: testPageServiceUrls(), MemberDevice: true})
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

// A join retires the replica the gate reads: the gate comes off, and the next one stands over the replica the join opened,
// once there is one. The network's end takes that off too.
func TestPageApprovalGateFollowsAJoin(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	wake, moved := make(chan struct{}, 1), make(chan struct{})
	first, second := make(chan struct{}), make(chan struct{})
	said := []string{}
	step := make(chan struct{})
	tries := 0
	var firstCtx context.Context
	install := func(ctx context.Context) (func(), <-chan struct{}, error) {
		tries += 1
		if firstCtx != nil && firstCtx.Err() == nil {
			t.Error("the gate over the replica the join retired still polls")
		}
		switch tries {
		case 1:
			// not admitted yet: the next event tries again
			wake <- struct{}{}
			return nil, nil, sidecar.ErrSidecarNoIdentity
		case 2:
			said = append(said, "first")
			firstCtx = ctx
			if ctx.Err() != nil {
				t.Error("a gate stands with its ctx over")
			}
			close(first)
			return func() { said = append(said, "first off") }, first, nil
		case 3:
			// the join has not opened its replica yet
			close(moved)
			return nil, nil, sidecar.ErrStorageStoreUnreachable
		}
		said = append(said, "second")
		close(step)
		return func() { said = append(said, "second off") }, second, nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runPageApprovalGate(ctx, wake, func() <-chan struct{} { return moved }, install)
	}()
	<-step
	cancel()
	<-done
	if tries != 4 || !slices.Equal(said, []string{"first", "first off", "second", "second off"}) {
		t.Fatalf("%d installs: %v", tries, said)
	}
}

// The page keeps a live replica with its approvals, and lets go of both once the core retired it.
func TestPageLetsGoOfARetiredReplica(t *testing.T) {
	replica, approvals := &sidecar.MemberReplica{}, &sidecar.PageApprovalChannel{}
	network := &pageNetwork{replica: replica, approvals: approvals}
	take := func(retired <-chan struct{}) *sidecar.PageApprovalChannel {
		network.replicaLock.Lock()
		defer network.replicaLock.Unlock()
		return network.takeRetiredWithLock(retired)
	}
	retired := make(chan struct{})
	if closing := take(retired); closing != nil || network.replica != replica || network.approvals != approvals {
		t.Fatal("the page let go of a live replica")
	}
	close(retired)
	if closing := take(retired); closing != approvals || network.replica != nil || network.approvals != nil {
		t.Fatal("the page keeps a retired replica")
	}
}
