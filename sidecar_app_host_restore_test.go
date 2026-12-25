//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// While a restore from an export has begun, every page that needs the Sidecar leads to its own page, whatever else the host
// would say of an open one: the wait of a device that asks to be let in, and "Set up" before a network's first device.
func TestSidecarAppHostLeadsToARestoreThatBegan(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		core := newTestAppCore(testAppMemberId, "offline", "")
		core.parentClientId, core.start = testAppClientId, SidecarNetworkStartAbsent
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "set_up")
		for _, waiting := range []bool{false, true} {
			for _, stateId := range []string{"offline", "online"} {
				for _, restore := range []string{SidecarWaitingRestore, SidecarWaitingRestoreWords} {
					core.stateId, core.waiting, core.restore = stateId, waiting, restore
					role.saysAll(core)
					connect.AssertEqual(t, host.state(), "waiting "+restore)
				}
			}
		}
		if snapshot := host.GetSnapshot(); snapshot.Runs || snapshot.Shows || host.app() == nil {
			t.Fatalf("a restore that began shows %+v", *snapshot)
		}
		core.stateId, core.waiting, core.restore, core.start = "online", false, "", ""
		role.saysAll(core)
		connect.AssertEqual(t, host.state(), "online")
	})
}

// The watch says what the person has to do, looks again as the wait's days pass with no word from the core, and says nothing
// after its close.
func TestSidecarAppRestoreWatch(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testStorageRestoreSource{value: sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady}}
		var changeCount atomic.Int64
		watch := newSidecarAppRestoreWatchOf(ownerCtx, source, func() { changeCount.Add(1) })
		connect.AssertEqual(t, (*sidecarAppRestoreWatch)(nil).waitId(), "")
		watch.start()
		says := func(value sidecarStorageRestoreReading, isTold bool, want string, wantCount int64) {
			t.Helper()
			source.set(func() { source.value = value })
			if isTold {
				source.changed()
			}
			sidecarViewSettle()
			connect.AssertEqual(t, watch.waitId(), want)
			connect.AssertEqual(t, changeCount.Load(), wantCount)
		}
		admitsAt := time.Now().Add(72 * time.Hour)
		waiting := sidecarStorageRestoreReading{stateId: SidecarStorageRestoreWaiting, admitsAt: admitsAt, lapsesAt: admitsAt.Add(4 * 24 * time.Hour)}
		says(sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady}, true, "", 0)
		says(sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, actId: SidecarStorageRestoreActCheck}, true, "", 0)
		says(sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, actId: SidecarStorageRestoreActRestore}, true, SidecarWaitingRestore, 1)
		says(sidecarStorageRestoreReading{stateId: SidecarStorageRestoreStopped}, true, SidecarWaitingRestoreWords, 2)
		says(sidecarStorageRestoreReading{stateId: SidecarStorageRestoreUnfiled}, true, SidecarWaitingRestoreWords, 2)
		says(waiting, true, SidecarWaitingRestore, 3)

		// nobody tells of the day it is let in
		time.Sleep(71 * time.Hour)
		source.set(func() { source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreAdmitted} })
		time.Sleep(11 * time.Minute)
		connect.AssertEqual(t, watch.waitId(), SidecarWaitingRestoreWords)
		connect.AssertEqual(t, changeCount.Load(), int64(4))
		says(sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone}, true, "", 5)

		watch.close()
		says(waiting, true, "", 5)
	})
}
