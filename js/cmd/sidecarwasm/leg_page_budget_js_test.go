//go:build js && wasm && sidecar_page && sidecar_testhooks

// The person's spending limits over the tabs of ur.io (sidecar DESIGN-COMPUTE §16.4): the ledger is a file of the person's database,
// which one tab at a time opens (its Web Lock, ur.io's worker.js). A tab that dies between a hold and its payment leaves
// the hold to the tab after it, and a hold whose write died with its tab was never one, so nothing was paid on it.
// test/sidecarwasm_ledger.test.ts runs these.

package main

import (
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The ledger of name's database, as the tab that opens it reads it, and the budgets of agentId's calls from deviceId.
// The tab is never closed: a killed one says no goodbye. The network is enrolled in the first tab, as in the
// product before anything asks for its ledger; in a later one its keychain is there already.
func testOpenTabLedger(t *testing.T, name string, networkId sidecar.Id, deviceId sidecar.Id, agentId sidecar.Id) (*sidecar.BudgetLedger, []*sidecar.ComputeBudget) {
	t.Helper()
	_, instance := testOpenPageInstance(t, name)
	if err := sidecar.EnrollTestNetwork(instance, networkId); err != nil {
		t.Fatal(err)
	}
	store, err := instance.Store(&networkId).Directory("budgets", "budgets")
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := sidecar.NewBudgetLedger(&sidecar.BudgetLedgerArgs{Store: store, Clock: sidecar.RealClock{}})
	if err != nil {
		t.Fatal(err)
	}
	return ledger, sidecar.ComputeBudgetsFor(
		&sidecar.ComputeBudgetCall{SidecarId: deviceId, MemberId: deviceId, AgentId: &agentId}, nil, sidecar.RealClock{}.Now(),
	)
}

func TestKilledTabKeepsItsHold(t *testing.T) {
	testFakeIndexedDb(t)
	name := testDatabaseNamePrefix(t)
	networkId, deviceId, agentId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	killed, budgets := testOpenTabLedger(t, name, networkId, deviceId, agentId)
	whole := killed.Room(budgets[0])
	price := whole/2 + 1
	paying := sidecar.NewId()
	if err := killed.Hold(paying, budgets, price); err != nil {
		t.Fatal(err)
	}

	next, budgets := testOpenTabLedger(t, name, networkId, deviceId, agentId)
	if room := next.Room(budgets[0]); room != whole-price {
		t.Fatalf("the next tab has %d of %d, with %d held", room, whole, price)
	}
	if err := next.Hold(sidecar.NewId(), budgets, price); !errors.Is(err, sidecar.ErrBudgetExceeded) {
		t.Errorf("past the limit with the killed tab's payment: %v", err)
	}
	// the payment did go out: what it took is what the limit counts
	if err := next.Settle(paying, price); err != nil {
		t.Fatal(err)
	}
	last, budgets := testOpenTabLedger(t, name, networkId, deviceId, agentId)
	if room := last.Room(budgets[0]); room != whole-price {
		t.Errorf("settled, %d of %d", room, whole)
	}
	if err := last.Hold(sidecar.NewId(), budgets, whole-price); err != nil {
		t.Errorf("the rest of the limit: %v", err)
	}
}

func TestHoldThatDiedWithItsTabIsNotPaid(t *testing.T) {
	control := testFakeIndexedDb(t)
	name := testDatabaseNamePrefix(t)
	networkId, deviceId, agentId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	killed, budgets := testOpenTabLedger(t, name, networkId, deviceId, agentId)
	whole := killed.Room(budgets[0])
	control.Set("abortNextCommit", true)
	if err := killed.Hold(sidecar.NewId(), budgets, whole); err == nil {
		t.Fatal("a hold that wasn't written lets its payment go")
	}
	next, budgets := testOpenTabLedger(t, name, networkId, deviceId, agentId)
	if err := next.Hold(sidecar.NewId(), budgets, whole); err != nil {
		t.Errorf("the next tab's own hold: %v", err)
	}
	if err := next.Hold(sidecar.NewId(), budgets, 1); !errors.Is(err, sidecar.ErrBudgetExceeded) {
		t.Errorf("past the limit: %v", err)
	}
}
