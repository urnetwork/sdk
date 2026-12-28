//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The line of the network's storage in an enclave over a cloud that stands in: what it says and offers in each state,
// the person's yes, a refusal, and the sign-in that a start wants first.

import (
	"context"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

type testStorageEnclaveSource struct {
	testCloudSource
	told sidecarStorageEnclaveReading
	// what the storage's own reading becomes once the person said yes, and what the yes answers
	after     *sidecarStorageEnclaveReading
	unlockErr error
	unlocks   chan error
}

func (self *testStorageEnclaveSource) storageEnclave(ctx context.Context) (reading *sidecarStorageEnclaveReading, err error) {
	self.set(func() {
		told := self.told
		reading = &told
	})
	return
}

func (self *testStorageEnclaveSource) holderLost(ctx context.Context, key string) error {
	self.call("lost %s", key)
	self.set(func() {
		self.told.errorId, self.told.otherHolder = "", SidecarStorageOtherHolder{}
	})
	return nil
}

func (self *testStorageEnclaveSource) unlockStorageEnclave(ctx context.Context, key string) error {
	self.call("unlock %s", key)
	if self.unlocks != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-self.unlocks:
			return err
		}
	}
	self.set(func() {
		if self.unlockErr == nil && self.after != nil {
			self.told = *self.after
		}
	})
	return self.unlockErr
}

type testStorageEnclavePage struct {
	*SidecarStorageEnclaveViewController
	source *testStorageEnclaveSource
}

func (self *testStorageEnclavePage) settled() *SidecarStorageEnclaveSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

// The page on told, whose cloud's sign-in waits for the test.
func testStorageEnclaveShown(t *testing.T, told sidecarStorageEnclaveReading, test func(t *testing.T, page *testStorageEnclavePage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testStorageEnclavePage{source: &testStorageEnclaveSource{testCloudSource: testCloudSource{person: make(chan error)}, told: told}}
		page.SidecarStorageEnclaveViewController = newSidecarStorageEnclaveViewController(ownerCtx, &testShownMember{}, page.source, defaultSidecarViewSettings())
		page.Start()
		test(t, page)
	})
}

func testStorageEnclaveLocked() sidecarStorageEnclaveReading {
	return sidecarStorageEnclaveReading{held: true, locked: true, opens: true, cloudId: SidecarCloudGoogle, key: "s1"}
}

// What each reading is called, and whether the page offers its button.
func TestStorageEnclaveStates(t *testing.T) {
	for _, one := range []struct {
		change    func(reading *sidecarStorageEnclaveReading)
		stateId   string
		canUnlock bool
	}{
		{func(reading *sidecarStorageEnclaveReading) {}, SidecarStorageEnclaveLocked, true},
		{func(reading *sidecarStorageEnclaveReading) { reading.held = false }, SidecarStorageEnclaveNone, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.opens = false }, SidecarStorageEnclaveLockedElsewhere, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.running = true }, SidecarStorageEnclaveOpening, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.pending = "unlock" }, SidecarStorageEnclaveReady, true},
		{func(reading *sidecarStorageEnclaveReading) { reading.key = "" }, SidecarStorageEnclaveLocked, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.locked = false }, SidecarStorageEnclaveNone, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.locked, reading.silent = false, true }, SidecarStorageEnclaveSilent, true},
		{func(reading *sidecarStorageEnclaveReading) {
			reading.locked, reading.silent, reading.opens = false, true, false
		}, SidecarStorageEnclaveLockedElsewhere, false},
		{func(reading *sidecarStorageEnclaveReading) {
			reading.locked, reading.endsAtMillis = false, 1_900_000_000_000
		}, SidecarStorageEnclaveNone, false},
		{func(reading *sidecarStorageEnclaveReading) {
			reading.locked, reading.renews, reading.endsSoon = false, true, true
		}, SidecarStorageEnclaveEnding, true},
		{func(reading *sidecarStorageEnclaveReading) {
			reading.locked, reading.endsSoon = false, true
		}, SidecarStorageEnclaveMoveOut, false},
		{func(reading *sidecarStorageEnclaveReading) {
			// a colleague's device, which can't move it
			reading.locked, reading.endsSoon, reading.opens = false, true, false
		}, SidecarStorageEnclaveNone, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.endsSoon, reading.ended = true, true }, SidecarStorageEnclaveEnded, false},
	} {
		state := &sidecarStorageEnclaveViewState{reading: testStorageEnclaveLocked()}
		one.change(&state.reading)
		shown := sidecarStorageEnclaveSnapshotOf(state, 1)
		if shown.StateId != one.stateId || shown.CanUnlock != one.canUnlock {
			t.Errorf("%+v is %q, its button %t", state.reading, shown.StateId, shown.CanUnlock)
		}
		if shown.StateId == SidecarStorageEnclaveNone && (shown.CloudId != "" || shown.MachineKey != "") {
			t.Errorf("a line that says nothing names %+v", shown)
		}
	}
	state := &sidecarStorageEnclaveViewState{reading: testStorageEnclaveLocked(), unlocking: true}
	if shown := sidecarStorageEnclaveSnapshotOf(state, 1); shown.CanUnlock || !shown.IsUnlocking {
		t.Errorf("a second press while the first runs: %+v", shown)
	}
}

// Where nothing renews the storage's computer, its last day is said beside every state in which the storage is still to be
// moved out, and only to a device that can move it.
func TestStorageEnclaveSaysTheLastDayBesideEveryState(t *testing.T) {
	const endsAtMillis = int64(1_900_000_000_000)
	for _, one := range []struct {
		change func(reading *sidecarStorageEnclaveReading)
		also   bool
	}{
		{func(reading *sidecarStorageEnclaveReading) {}, true},
		{func(reading *sidecarStorageEnclaveReading) { reading.running = true }, true},
		{func(reading *sidecarStorageEnclaveReading) { reading.pending = "unlock" }, true},
		{func(reading *sidecarStorageEnclaveReading) { reading.locked, reading.silent = false, true }, true},
		{func(reading *sidecarStorageEnclaveReading) { reading.locked = false }, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.opens = false }, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.renews = true }, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.endsSoon = false }, false},
		{func(reading *sidecarStorageEnclaveReading) { reading.ended = true }, false},
	} {
		state := &sidecarStorageEnclaveViewState{reading: testStorageEnclaveLocked()}
		state.reading.endsSoon, state.reading.endsAtMillis = true, endsAtMillis
		one.change(&state.reading)
		if shown := sidecarStorageEnclaveSnapshotOf(state, 1); shown.AlsoMoveOut != one.also || shown.EndsAtMillis != endsAtMillis {
			t.Errorf("%+v: %+v", state.reading, shown)
		}
	}
}

// The person's yes: one press at a time, the start shown while it runs, the last step's button, and nothing once the
// storage serves.
func TestStorageEnclaveUnlocks(t *testing.T) {
	testStorageEnclaveShown(t, testStorageEnclaveLocked(), func(t *testing.T, page *testStorageEnclavePage) {
		if shown := page.settled(); shown.StateId != SidecarStorageEnclaveLocked || !shown.CanUnlock || shown.MachineKey != "s1" || shown.CloudId != SidecarCloudGoogle {
			t.Fatalf("a locked storage: %+v", shown)
		}
		page.source.set(func() { page.source.unlocks = make(chan error) })
		page.Unlock()
		page.Unlock()
		if shown := page.settled(); !shown.IsUnlocking || shown.CanUnlock {
			t.Fatalf("while the press runs: %+v", shown)
		}
		page.source.set(func() { page.source.told.running = true })
		page.source.unlocks <- nil
		if shown := page.settled(); shown.StateId != SidecarStorageEnclaveOpening || shown.IsUnlocking || shown.CanUnlock {
			t.Fatalf("while the computer starts: %+v", shown)
		}
		connect.AssertEqual(t, []string{"unlock s1"}, page.source.called("unlock"))

		page.source.set(func() {
			page.source.unlocks = nil
			page.source.told.running, page.source.told.pending = false, "unlock"
			page.source.after = &sidecarStorageEnclaveReading{held: true, opens: true, cloudId: SidecarCloudGoogle, key: "s1"}
		})
		if shown := page.settled(); shown.StateId != SidecarStorageEnclaveReady || !shown.CanUnlock {
			t.Fatalf("once it proved itself: %+v", shown)
		}
		page.Unlock()
		if shown := page.settled(); shown.StateId != SidecarStorageEnclaveNone || shown.CanUnlock || shown.ErrorId != "" {
			t.Fatalf("once the storage is open: %+v", shown)
		}
	})
}

// A press that is refused says why until the next one.
func TestStorageEnclaveSaysWhyItStaysLocked(t *testing.T) {
	testStorageEnclaveShown(t, testStorageEnclaveLocked(), func(t *testing.T, page *testStorageEnclavePage) {
		page.source.set(func() {
			page.source.unlockErr = &sidecarCloudRefusal{id: SidecarStorageEnclaveErrorOlder, text: "older than this device's"}
		})
		page.settled()
		page.Unlock()
		if shown := page.settled(); shown.ErrorId != SidecarStorageEnclaveErrorOlder || !shown.CanUnlock || shown.NeedsSignIn {
			t.Fatalf("an older disk: %+v", shown)
		}
		page.source.set(func() { page.source.unlockErr = nil })
		page.Unlock()
		if shown := page.settled(); shown.ErrorId != "" {
			t.Fatalf("the next press still says %q", shown.ErrorId)
		}
	})
}

// A device without the cloud's sign-in is asked for that in Unlock's place, may leave it, and has Unlock back after it.
func TestStorageEnclaveSignsInFirst(t *testing.T) {
	told := testStorageEnclaveLocked()
	told.errorId = SidecarCloudErrorSignIn
	testStorageEnclaveShown(t, told, func(t *testing.T, page *testStorageEnclavePage) {
		page.source.set(func() { page.source.pageOpens = func() bool { return true } })
		if shown := page.settled(); !shown.NeedsSignIn || shown.CanUnlock {
			t.Fatalf("before the sign-in: %+v", shown)
		}
		page.Unlock()
		page.SignIn()
		if shown := page.settled(); shown.SignInPageId == SidecarSignInPageNone {
			t.Fatalf("the sign-in's page: %+v", shown)
		}
		page.CancelSignIn()
		if shown := page.settled(); shown.SignInPageId != SidecarSignInPageNone || !shown.NeedsSignIn {
			t.Fatalf("a sign-in that was left: %+v", shown)
		}
		page.SignIn()
		page.settled()
		page.source.person <- nil
		if shown := page.settled(); shown.NeedsSignIn || !shown.CanUnlock || shown.ErrorId != "" {
			t.Fatalf("after the sign-in: %+v", shown)
		}
		if calls := page.source.called("unlock", "sign in", "left"); !slices.Equal(calls, []string{"sign in to s1", "left", "sign in to s1"}) {
			t.Fatalf("asked for %q", calls)
		}
	})
}
