package sdk

import (
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Records every window status the listeners are told and holds the goroutine
// that tells them, once, at the first status that shows the window formed on
// one exit, until the test releases it, as a listener slow to return holds it.
// The window's events meanwhile wait for that goroutine and reach the device as
// one. Held while the window is still forming, the status it was told last
// would differ from the formed one anyway.
type testingHeldWindowListener struct {
	release chan struct{}

	stateLock sync.Mutex
	statuses  []WindowStatus
	// how many statuses were told up to the one held at, 0 before
	heldCount int
}

func (self *testingHeldWindowListener) WindowStatusChanged(windowStatus *WindowStatus) {
	hold := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.statuses = append(self.statuses, *windowStatus)
		if self.heldCount == 0 &&
			windowStatus.ProviderStateAdded == 1 &&
			windowStatus.ProviderStateInEvaluation == 0 &&
			windowStatus.MinSatisfied {
			self.heldCount = len(self.statuses)
			hold = true
		}
	}()
	if hold {
		<-self.release
	}
}

// The status the goroutine is held at.
func (self *testingHeldWindowListener) held() (windowStatus WindowStatus, ok bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.heldCount == 0 {
		return WindowStatus{}, false
	}
	return self.statuses[self.heldCount-1], true
}

func (self *testingHeldWindowListener) toldSinceHeld() []WindowStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.heldCount == 0 {
		return nil
	}
	return slices.Clone(self.statuses[self.heldCount:])
}

// What a reader of the window heard while its exit was replaced.
type testingWindowStatusReading struct {
	// the reader's read while the window held no exit found a route
	routableWhileEmpty bool
	// the statuses the listeners were told after the replacement
	told []WindowStatus
}

// Connects under Fixed IP with an exit as the backup and holds the goroutine
// that tells the listeners once the window has formed on the fixed exit. The
// fixed exit dies and the window forms on the backup as it was on the fixed
// exit while the goroutine is held, so the device handles the removal and the
// backup as one event, which finds the window as the listeners were told last.
// A reader that reads reads the window while it is empty.
//
// The window lost every exit, so it counts as a new one (FormGeneration), which
// alone makes its status another one. What the listeners were told last takes
// the new count, unless the reader's read cleared it, so the status is back as
// they were told it and only the gate decides.
func testingWindowStatusReplaceHeld(t *testing.T, read bool) (reading testingWindowStatusReading) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		// the window forms only once the connect has returned, and stays
		// empty while it asks for the fixed exit and then the backup by name
		network.answerDelay = 2 * time.Second
		fixedExit := network.addProvider()
		backup := network.addProvider()
		network.setDiscovered(fixedExit)
		device := newTestingFixedIpDevice(t, network)
		if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(backup)); err != nil {
			t.Fatal(err)
		}
		held := &testingHeldWindowListener{release: make(chan struct{})}
		heldSub := device.device.AddWindowStatusChangeListener(held)
		t.Cleanup(heldSub.Close)
		release := sync.OnceFunc(func() {
			close(held.release)
		})
		// before the device closes, which waits for that goroutine
		t.Cleanup(release)

		// polled, since the listeners are held from the fixed exit on
		waitExits := func(what string, bound time.Duration, want ...connect.Id) {
			t.Helper()
			start := time.Now()
			for !slices.Equal(device.connectedClientIds(), want) {
				if bound < time.Since(start) {
					t.Fatalf("%s: not within %s; the window reaches %v", what, bound, device.connectedClientIds())
				}
				time.Sleep(100 * time.Millisecond)
			}
		}
		device.applyProfile(testingFixedIpWindowType, true)
		device.connect(t)
		waitExits("the fixed exit", time.Minute, fixedExit)
		start := time.Now()
		for {
			if _, ok := held.held(); ok {
				break
			}
			if time.Minute < time.Since(start) {
				t.Fatalf("the window did not form on the fixed exit within %s: %+v", time.Minute, *device.device.readWindowStatus())
			}
			time.Sleep(100 * time.Millisecond)
		}
		heldStatus, _ := held.held()

		network.killProvider(fixedExit)
		waitExits("the fixed exit's removal", testingFixedIpDeadExitBound())
		if read {
			// the hotspot proxy's route wait, the iOS extension's readiness,
			// the Android tile
			reading.routableWhileEmpty = 0 < device.device.GetWindowStatus().ProviderStateAdded
		}
		waitExits("the backup", testingFixedIpReplaceBound(), backup)
		start = time.Now()
		for {
			status := *device.device.readWindowStatus()
			formGeneration := status.FormGeneration
			status.FormGeneration = heldStatus.FormGeneration
			if status == heldStatus && formGeneration != heldStatus.FormGeneration {
				heldStatus.FormGeneration = formGeneration
				break
			}
			if testingFixedIpReplaceBound() < time.Since(start) {
				t.Fatalf("the window on the backup is not a new one as the listeners were told last: %+v, told %+v", *device.device.readWindowStatus(), heldStatus)
			}
			time.Sleep(100 * time.Millisecond)
		}
		func() {
			device.device.windowStatusLock.Lock()
			defer device.device.windowStatusLock.Unlock()
			if device.device.lastWindowStatus != nil {
				device.device.lastWindowStatus = &heldStatus
			}
		}()

		release()
		synctest.Wait()
		reading.told = held.toldSinceHeld()
	})
	return
}

// The root cause of a waiter that slept through its route's return. The window
// lost its exit and dialed the backup while the goroutine that tells the
// listeners was busy. A reader (the hotspot proxy's route wait, the iOS
// extension's readiness, the Android tile) read the status meanwhile, found no
// provider and waited for a change. The event that followed found the window
// with one provider again, the status the listeners were told last, so it was
// not sent, and the reader waited for as long as nothing else changed. A status
// that differs from what a reader was answered is now sent.
func TestWindowStatusReaderHearsTheReturnOfTheStatusBeforeIt(t *testing.T) {
	reading := testingWindowStatusReplaceHeld(t, true)
	if reading.routableWhileEmpty {
		t.Fatal("the reader found a route in an empty window")
	}
	if len(reading.told) == 0 || reading.told[len(reading.told)-1].ProviderStateAdded == 0 {
		t.Fatalf("a reader that found no route was never told of its return; the window has held the backup since (told %+v)", reading.told)
	}
}

// The status the listeners were told last is still not sent again when nobody
// read another in between: the gate keeps identical snapshots off the
// listeners, and off the rpc boundary on a remote device.
func TestWindowStatusUnreadReturnIsNotSentAgain(t *testing.T) {
	reading := testingWindowStatusReplaceHeld(t, false)
	if 0 < len(reading.told) {
		t.Fatalf("a status equal to the last sent was sent again, with no reader in between: %+v", reading.told)
	}
}
