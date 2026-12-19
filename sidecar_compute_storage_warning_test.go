//go:build !ios_extension && !js

// Verify the public app read over the daemon wire, including a change of
// billing permissions while a response is in flight.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Fixed clock, no purchase or migration methods installed. Sales may be
// closed while the migration wizard remains available.
func TestSidecarComputeStorageWarningChoices(t *testing.T) {
	clock := &testComputeListenerClock{}
	for _, test := range []struct {
		state  sidecar.ComputeAccountState
		delay  time.Duration
		mayBuy bool
		sales  bool
		days   int64
	}{
		{state: sidecar.ComputeAccountStateSuspended, delay: 14 * 24 * time.Hour, mayBuy: true, sales: true, days: 14},
		{state: sidecar.ComputeAccountStateSuspended, delay: 6*24*time.Hour + time.Second, mayBuy: true, days: 7},
		{state: sidecar.ComputeAccountStateSuspended, delay: time.Minute, mayBuy: true, sales: true, days: 1},
		{state: sidecar.ComputeAccountStateActive, delay: time.Hour, mayBuy: true, sales: true},
		{state: sidecar.ComputeAccountStateSuspended, delay: time.Hour, sales: true},
		{state: sidecar.ComputeAccountStateSuspended, mayBuy: true, sales: true},
		{state: sidecar.ComputeAccountStateSuspended, delay: -time.Hour, mayBuy: true, sales: true},
	} {
		balance := testComputeBalance(test.mayBuy, test.sales)
		deadline := clock.Now().Add(test.delay)
		balance.State = test.state
		balance.StorageDeleteTime = &deadline
		daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: balance})
		compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
		compute.clock = clock
		answer, err := compute.Balance()
		if err != nil {
			t.Fatal(err)
		}
		var read struct {
			Warning  *sidecarComputeStorageWarning `json:"storage_warning"`
			Deadline *time.Time                    `json:"storage_delete_time"`
		}
		if err := json.Unmarshal([]byte(answer), &read); err != nil {
			t.Fatal(err)
		}
		if test.days == 0 {
			if read.Warning != nil || read.Deadline != nil {
				t.Errorf("case %+v showed %s", test, answer)
			}
		} else if warning := read.Warning; warning == nil || warning.DeleteTimeMs != deadline.UnixMilli() ||
			warning.DaysLeft != test.days || !warning.MoveToIslands || warning.AddCredit != test.sales {
			t.Errorf("case %+v got warning %+v", test, warning)
		}
		if calls := daemon.taken(); len(calls) != 1 || calls[0].method != sidecarControlMethodComputeBalance || calls[0].confirmed {
			t.Errorf("unexpected call from balance read: %+v", calls)
		}
	}
}

// Run a newer read just after the old reply arrives and before it is used.
type testStorageWarningDaemon struct {
	*testComputeDaemon
	afterRead func()
	replaced  bool
	offline   bool
}

// A different daemon generation invalidates a reply to the old one.
func (self *testStorageWarningDaemon) generation() int64 {
	if self.replaced {
		return 2
	}
	return 1
}

// Offline views must clear the alert, even with the last reply on hand.
func (self *testStorageWarningDaemon) state() (string, string) {
	if self.offline {
		return sidecarRemoteStateOffline, ""
	}
	return self.testComputeDaemon.state()
}

// The callback may issue another call through this same backend.
func (self *testStorageWarningDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	err := self.testComputeDaemon.call(ctx, method, params, confirmed, result)
	if after := self.afterRead; after != nil {
		self.afterRead = nil
		after()
	}
	return err
}

// A newer read with the role withdrawn wins even if the account version
// stayed the same and the person still has permission to buy credits.
func TestSidecarComputeStorageWarningRoleChanged(t *testing.T) {
	clock := &testComputeListenerClock{}
	deadline := clock.Now().Add(time.Hour)
	balance := testComputeBalance(true, true)
	balance.State = sidecar.ComputeAccountStateSuspended
	balance.StorageDeleteTime = &deadline
	daemon := &testStorageWarningDaemon{testComputeDaemon: newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: balance})}
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	compute.clock = clock
	check := func() {
		t.Helper()
		answer, err := compute.Balance()
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(answer), &fields); err != nil || fields["storage_warning"] != nil || fields["storage_delete_time"] != nil {
			t.Fatalf("stale alert %s, %v", answer, err)
		}
	}
	daemon.afterRead = func() {
		balance.StorageDeleteTime = nil
		check()
	}
	check()
	if len(daemon.taken()) != 2 {
		t.Fatal("the two reads did not overlap")
	}
}

// A replacement and the intervening offline state cannot show another
// device's warning. A late older daemon-style reply cannot inject one.
func TestSidecarComputeStorageWarningIdentityChanged(t *testing.T) {
	clock := &testComputeListenerClock{}
	deadline := clock.Now().Add(time.Hour)
	balance := testComputeBalance(true, true)
	balance.State = sidecar.ComputeAccountStateSuspended
	balance.StorageDeleteTime = &deadline
	replies := map[string]any{sidecarControlMethodComputeBalance: balance}
	daemon := &testStorageWarningDaemon{testComputeDaemon: newTestComputeDaemon(replies)}
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	compute.clock = clock
	daemon.afterRead = func() { daemon.replaced = true }
	if answer, err := compute.Balance(); answer != "" || !errors.Is(err, errSidecarComputeNoCore) {
		t.Fatalf("read across identity replacement returned %s, %v", answer, err)
	}
	check := func() {
		t.Helper()
		answer, err := compute.Balance()
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(answer), &fields); err != nil || fields["storage_warning"] != nil || fields["storage_delete_time"] != nil {
			t.Fatalf("stale alert %s, %v", answer, err)
		}
	}
	daemon.offline = true
	check()
	daemon.offline = false
	replies[sidecarControlMethodComputeBalance] = map[string]any{
		"state": sidecar.ComputeAccountStateSuspended, "may_buy": true, "storage_delete_time_ms": deadline.UnixMilli(),
		"storage_warning": map[string]any{"days_left": 1, "add_credit": true},
	}
	check()
}
