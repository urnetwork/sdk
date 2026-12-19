package sdk

// The root's measured headroom cap after the brake's startup window (owner
// 2026-12-19, "measured cap always on"; memory_brake_headroom.go): it caps the
// root while the process's Go total is near its soft limit, never below the
// floor, releases as the memory frees, keeps every byte the root's owners
// hold, and wakes the owners that wait on the root when it rises.

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// The iOS 32/32 device's transfer root, its nominal total
// (newDeviceLocalTransferMemoryForPlatform at the packet tunnel's target).
const memoryBrakeHeadroomSteadyTestRootByteCount = 8_039_081

// A brake over a root of rootByteCount with settings, reading the test's
// process memory at softLimitByteCount and a Go total of half of it, run in
// the caller's bubble past its startup window. The root is whole then.
func memoryBrakeHeadroomSteadyTestBrake(
	t *testing.T,
	settings *memoryBrakeSettings,
	rootByteCount ByteCount,
	softLimitByteCount ByteCount,
) (*memoryBrake, *connect.TransferMemoryBudget, *memoryBrakeTestProcess) {
	t.Helper()
	root := connect.NewTransferMemoryBudget(rootByteCount)
	brake, process, _ := memoryBrakeStartupTestBrake(root, settings)
	process.softLimitByteCount.Store(softLimitByteCount)
	process.goTotalByteCount.Store(softLimitByteCount / 2)
	memoryBrakeTestRun(t, brake)
	time.Sleep(settings.StartupDuration + time.Second)
	synctest.Wait()
	if report := brake.report(); report.Startup || root.TotalByteCount() != rootByteCount {
		t.Fatalf("past the window with the Go total at half the soft limit, the root's total is %d of %d and the report %+v",
			root.TotalByteCount(), rootByteCount, report)
	}
	return brake, root, process
}

// The phones of 2026-12-19: past the startup window, a Go total above the
// 32-MiB soft limit, about 16.5 MiB of it live heap that followed the root's
// charge, sat at 34-37 MiB for minutes, while the root could still fill to
// its whole 7.67 MiB and only the steady brake's 42-MiB footprint threshold
// stood behind it. For the iOS tunnel's brake at its 32-MiB soft limit, and
// Android's, which has no steady brake, at 64: past the window, at a Go total
// past the soft limit the root's total shrinks to its floor, half, and no
// lower; at a Go total that leaves room between the floor and the whole it
// follows that room, in the cap's steps; and when the Go total falls well
// under the soft limit it grows back whole. The brake does not engage: the
// cap is not the brake. Before, the cap lifted when the window ended, and the
// root kept its whole total at every Go total.
func TestMemoryBrakeHeadroomCapsTheRootAfterItsStartupWindow(t *testing.T) {
	const mib = memoryBrakeTestMib
	for _, c := range []struct {
		name               string
		settings           *memoryBrakeSettings
		softLimitByteCount ByteCount
		rootByteCount      ByteCount
	}{
		{name: "ios", settings: memoryBrakeTestIosSettings(), softLimitByteCount: 32 * mib,
			rootByteCount: memoryBrakeHeadroomSteadyTestRootByteCount},
		{name: "android", settings: defaultDeviceLocalSettingsWithMemoryTargetForPlatform(64*mib, "android").memoryBrake,
			softLimitByteCount: 64 * mib, rootByteCount: 16 * mib},
	} {
		synctest.Test(t, func(t *testing.T) {
			settings := c.settings
			brake, root, process := memoryBrakeHeadroomSteadyTestBrake(t, settings, c.rootByteCount, c.softLimitByteCount)
			nominal := c.rootByteCount
			line := c.softLimitByteCount - memoryBrakeShareByteCount(c.softLimitByteCount, settings.HeadroomMarginFraction)
			floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)
			step := memoryBrakeShareByteCount(nominal, settings.HeadroomRootStepFraction)
			// a Go total for a sample, and the root's total after it
			sample := func(what string, goTotal ByteCount, want ByteCount) {
				t.Helper()
				process.goTotalByteCount.Store(goTotal)
				time.Sleep(settings.SampleInterval)
				synctest.Wait()
				if got := root.TotalByteCount(); got != want {
					t.Fatalf("%s, %s: past the window, at a Go total of %.2f MiB under a %.0f-MiB soft limit, the root's total is %d, want %d (whole %d, floor %d)",
						c.name, what, float64(goTotal)/mib, float64(c.softLimitByteCount)/mib, got, want, nominal, floor)
				}
			}

			sample("past the soft limit", c.softLimitByteCount+mib, floor)
			sample("far past the soft limit", 2*c.softLimitByteCount, floor)
			room := nominal * 5 / 8
			between := room / step * step
			if between <= floor || nominal <= between {
				t.Fatalf("%s: the room %d is not between the floor %d and the whole %d", c.name, between, floor, nominal)
			}
			sample("room between the floor and the whole", line-room, between)
			sample("past the soft limit again", c.softLimitByteCount, floor)
			sample("well under the soft limit", c.softLimitByteCount/2, nominal)

			if state, engageCount := brake.snapshot(); state != memoryBrakeReleased || engageCount != 0 {
				t.Fatalf("%s: the cap engaged the brake: %s after %d engages", c.name, state, engageCount)
			}
			if report := brake.report(); report.Startup || report.HeadroomRootByteCount != 0 || report.HeadroomMinRootByteCount != floor {
				t.Fatalf("%s: the brake reports %+v", c.name, report)
			}
		})
	}
}

// The cap holds only while the memory does. It is a function of each sample,
// so it neither latches nor ratchets down: after an hour of the bubble's time
// at the soft limit, the root is whole one sample after the Go total falls
// well under it; and through 100 cycles of a Go total past the soft limit for
// 10 s, a fall through the room between the floor and the whole in the cap's
// steps and a rise back the same way, the root's total after each sample is
// that sample's room, up as well as down, and whole when the Go total falls
// well under the soft limit. The brake reads the Go total at 4 Hz throughout.
func TestMemoryBrakeHeadroomCapReleasesAsTheMemoryFrees(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const softLimit = 32 * mib
		const nominal = memoryBrakeHeadroomSteadyTestRootByteCount
		settings := memoryBrakeTestIosSettings()
		brake, root, process := memoryBrakeHeadroomSteadyTestBrake(t, settings, nominal, softLimit)
		line := softLimit - memoryBrakeShareByteCount(softLimit, settings.HeadroomMarginFraction)
		floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)
		step := memoryBrakeShareByteCount(nominal, settings.HeadroomRootStepFraction)
		sample := func(what string, goTotal ByteCount, want ByteCount) {
			t.Helper()
			process.goTotalByteCount.Store(goTotal)
			time.Sleep(settings.SampleInterval)
			synctest.Wait()
			if got := root.TotalByteCount(); got != want {
				t.Fatalf("%s: at a Go total of %.3f MiB the root's total is %d, want %d (whole %d, floor %d)",
					what, float64(goTotal)/mib, got, want, nominal, floor)
			}
		}

		// an hour at the soft limit, then a fall
		process.goTotalByteCount.Store(softLimit)
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("an hour at the soft limit left the root at %d, want its floor %d", got, floor)
		}
		sample("one sample after an hour at the soft limit", softLimit/2, nominal)

		// the steps between the floor and the whole: a room of k steps
		lowStep := floor/step + 1
		highStep := nominal / step
		if highStep <= lowStep {
			t.Fatalf("no step between the floor %d and the whole %d", floor, nominal)
		}
		reads := process.readCount.Load()
		elapsed := time.Duration(0)
		for cycle := range 100 {
			process.goTotalByteCount.Store(softLimit + mib)
			time.Sleep(10 * time.Second)
			synctest.Wait()
			elapsed += 10 * time.Second
			if got := root.TotalByteCount(); got != floor {
				t.Fatalf("cycle %d: past the soft limit the root's total is %d, want its floor %d", cycle, got, floor)
			}
			for k := lowStep; k <= highStep; k += 1 {
				sample("rising through the steps", line-k*step, min(nominal, k*step))
				elapsed += settings.SampleInterval
			}
			for k := highStep; lowStep <= k; k -= 1 {
				sample("falling through the steps", line-k*step, min(nominal, k*step))
				elapsed += settings.SampleInterval
			}
			sample("well under the soft limit", softLimit/2, nominal)
			elapsed += settings.SampleInterval
		}
		if got, want := process.readCount.Load()-reads, int64(elapsed/settings.SampleInterval); got != want {
			t.Fatalf("the brake read the Go total %d times in %s, want %d (4 Hz)", got, elapsed, want)
		}
		if state, engageCount := brake.snapshot(); state != memoryBrakeReleased || engageCount != 0 {
			t.Fatalf("the cap engaged the brake: %s after %d engages", state, engageCount)
		}
		if report := brake.report(); report.HeadroomRootByteCount != 0 || report.HeadroomMinRootByteCount != floor {
			t.Fatalf("the brake reports %+v", report)
		}
	})
}

// A cap below what the root holds evicts nothing. Past the window a transfer
// in flight holds three quarters of the root when the Go total passes the
// soft limit: the root's total drops to its floor, below what it holds, but
// the transfer keeps every byte it holds for a minute at the soft limit, the
// root releases none of them, and only growth above the cap is refused. As
// the transfer delivers and releases, it goes on inside the cap.
func TestMemoryBrakeHeadroomCapKeepsWhatTheRootHolds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const softLimit = 32 * mib
		const nominal = memoryBrakeHeadroomSteadyTestRootByteCount
		const packetByteCount = 16 * 1024
		settings := memoryBrakeTestIosSettings()
		brake, root, process := memoryBrakeHeadroomSteadyTestBrake(t, settings, nominal, softLimit)
		transfer := connect.NewTransferMemoryBudgetWithParent(nominal, root)
		floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)

		const inFlight = nominal * 3 / 4
		if !transfer.TryReserve(inFlight) {
			t.Fatal("the transfer in flight could not reserve three quarters of the whole root")
		}
		reservedBefore, releasedBefore := root.Counts()
		process.goTotalByteCount.Store(softLimit + mib)
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("past the soft limit the root's total is %d, want its floor %d", got, floor)
		}
		reserved, released := root.Counts()
		if root.UsedByteCount() != inFlight || transfer.UsedByteCount() != inFlight ||
			reserved != reservedBefore || released != releasedBefore {
			t.Fatalf("a minute under the cap the transfer holds %d of %d (root %d), reserved %d->%d, released %d->%d",
				transfer.UsedByteCount(), ByteCount(inFlight), root.UsedByteCount(), reservedBefore, reserved, releasedBefore, released)
		}
		if transfer.TryReserve(1) {
			t.Fatal("the cut root admitted growth above its total")
		}

		// the transfer delivers two thirds of what it holds and goes on with
		// its next packets, inside the cap
		transfer.Release(nominal / 2)
		admitted := ByteCount(0)
		for transfer.TryReserve(packetByteCount) {
			admitted += packetByteCount
		}
		if used := root.UsedByteCount(); floor < used || used <= floor-packetByteCount || admitted <= 0 {
			t.Fatalf("inside the cap the transfer admitted %d and the root holds %d, want it filled to its floor %d", admitted, used, floor)
		}
		reserved, released = root.Counts()
		if reserved-released != root.UsedByteCount() {
			t.Fatalf("the root's counts are %d reserved and %d released, for %d held", reserved, released, root.UsedByteCount())
		}
		if state, _ := brake.snapshot(); state != memoryBrakeReleased {
			t.Fatalf("the cap engaged the brake: %s", state)
		}
	})
}

// An owner that waits for room in the root (connect's admission waiters, here
// one on TransferMemoryBudget.CapacityNotify, as the window clients' receive
// delivery and the local nat wait) is woken when the cap rises. Past the
// window, at the soft limit, the root is cut to its floor and full; a sender
// waits on it for a minute and is not admitted. When the Go total falls well
// under the soft limit, the next sample grows the root back whole and the
// sender is admitted at once.
func TestMemoryBrakeHeadroomCapWakesASenderWaitingOnTheRoot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const softLimit = 32 * mib
		const nominal = memoryBrakeHeadroomSteadyTestRootByteCount
		const packetByteCount = 64 * 1024
		settings := memoryBrakeTestIosSettings()
		_, root, process := memoryBrakeHeadroomSteadyTestBrake(t, settings, nominal, softLimit)
		held := connect.NewTransferMemoryBudgetWithParent(nominal, root)
		sender := connect.NewTransferMemoryBudgetWithParent(nominal, root)
		floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)

		process.goTotalByteCount.Store(softLimit)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("at the soft limit the root's total is %d, want its floor %d", got, floor)
		}
		if !held.TryReserve(floor) {
			t.Fatal("the root's other owners could not fill its floor")
		}

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var admittedTime atomic.Pointer[time.Time]
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				// armed before the attempt, so no change between is lost
				notify := sender.CapacityNotify()
				if sender.TryReserve(packetByteCount) {
					now := time.Now()
					admittedTime.Store(&now)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-notify:
				}
			}
		}()
		time.Sleep(time.Minute)
		synctest.Wait()
		if admittedTime.Load() != nil {
			t.Fatal("the sender was admitted into a full root at its floor")
		}

		process.goTotalByteCount.Store(softLimit / 2)
		fell := time.Now()
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatalf("the sender still waits one sample after the Go total fell: the root's total is %d of %d", root.TotalByteCount(), nominal)
		}
		admitted := admittedTime.Load()
		if admitted == nil || root.TotalByteCount() != nominal || settings.SampleInterval < admitted.Sub(fell) {
			t.Fatalf("the sender was not admitted within a sample of the cap's rise (root %d of %d)", root.TotalByteCount(), nominal)
		}
		sender.Release(packetByteCount)
		held.Release(floor)
	})
}

// The device's brake keeps its cap past the window: an iOS 32/32 device, its
// window shortened, whose process's Go total the test sets. Past the window,
// a Go total past the soft limit cuts the device's own root to its floor, and
// a fall well under it grows the root back whole. Before, the cap lifted
// with the window and the root kept its whole total.
func TestDeviceLocalHeadroomCapStaysOnAfterTheStartupWindow(t *testing.T) {
	const mib = memoryBrakeTestMib
	process := &memoryBrakeTestProcess{}
	process.softLimitByteCount.Store(32 * mib)
	process.goTotalByteCount.Store(16 * mib)
	var rootTotal, sampleCount atomic.Int64
	sampled := make(chan struct{}, 1)
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(32*mib, "ios")
	settings.HostedIncompatible = true
	settings.AllowProvider = false
	settings.DisableLogging = true
	// the window's length is not what this test is about
	settings.memoryBrake.StartupDuration = 200 * time.Millisecond
	settings.testingProcessMemory = process.read
	settings.testingMemoryBrakeSampled = func(sample memoryBrakeSample, rootTotalByteCount ByteCount) {
		rootTotal.Store(rootTotalByteCount)
		sampleCount.Add(1)
		select {
		case sampled <- struct{}{}:
		default:
		}
	}
	constructed := time.Now()
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	if device.memoryBrake == nil || device.transferMemory == nil {
		t.Fatal("the device built no memory brake over its transfer root")
	}
	brake := device.memoryBrake
	nominal := brake.rootByteCount
	floor := memoryBrakeShareByteCount(nominal, device.settings.memoryBrake.HeadroomRootFloorFraction)
	waitFor := func(what string, done func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !done() {
			select {
			case <-sampled:
			case <-deadline:
				t.Fatalf("%s: the root's total is %d (whole %d, floor %d), the report %+v",
					what, rootTotal.Load(), nominal, floor, brake.report())
			}
		}
	}

	// a sample after the window's end
	windowEnd := constructed.Add(device.settings.memoryBrake.StartupDuration)
	waitFor("the window ends", func() bool { return time.Now().After(windowEnd) })
	afterWindow := sampleCount.Load() + 1
	waitFor("well under the soft limit past the window", func() bool {
		return afterWindow < sampleCount.Load() && !brake.report().Startup && rootTotal.Load() == nominal
	})
	process.goTotalByteCount.Store(33 * mib)
	waitFor("past the soft limit past the window", func() bool { return rootTotal.Load() == floor })
	if got := device.transferMemory.root.TotalByteCount(); got != floor {
		t.Fatalf("the device's root's total is %d, want its floor %d", got, floor)
	}
	process.goTotalByteCount.Store(16 * mib)
	waitFor("well under the soft limit again", func() bool { return rootTotal.Load() == nominal })
	if state, engageCount := brake.snapshot(); state != memoryBrakeReleased || engageCount != 0 {
		t.Fatalf("the cap engaged the brake: %s after %d engages", state, engageCount)
	}
}

// The cap on a real window client: the iOS 32/32 device's window client and
// its provider (memory_bound_scratch_transfer_helpers_test.go) in a bubble,
// with the brake over the device's transfer root, past its window. The device
// sends a burst its provider has not yet received or acknowledged; then the
// root's other owners hold it to its floor and the Go total reaches the soft
// limit, so the cap cuts the root below what it holds. The burst the device
// admitted is all delivered and acknowledged under the cap: nothing admitted
// is dropped, and the burst's resends go out under the cap. The device takes
// its next sends in, but they wait for room in the root before they are
// written, and none of them reaches the provider while the cap holds; when
// the Go total falls, the root grows back whole and they all go on, delivered
// and acknowledged, with no send ended by an error.
func TestMemoryBrakeHeadroomCapKeepsAWindowClientsDataAndWakesItsSends(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const softLimit = 32 * mib
		const burstCount = 32
		const waitingCount = 16
		settings := memoryBrakeTestIosSettings()
		pair := newScratchTransferPair(t)
		root := pair.memory.root
		nominal := root.TotalByteCount()
		brake, process, _ := memoryBrakeStartupTestBrake(root, settings)
		process.softLimitByteCount.Store(softLimit)
		process.goTotalByteCount.Store(softLimit / 2)
		memoryBrakeTestRun(t, brake)
		pair.establish()
		time.Sleep(settings.StartupDuration + time.Second)
		pair.exchange()
		if report := brake.report(); report.Startup || root.TotalByteCount() != nominal {
			t.Fatalf("past the window the root's total is %d of %d and the report %+v", root.TotalByteCount(), nominal, report)
		}
		floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)
		peerReceived, deviceAcked := pair.peerReceiveCount.Load(), pair.deviceAckCount.Load()

		// the burst: admitted and written, its wires held on the path
		for i := range burstCount {
			frame := pair.deviceFrame()
			if !pair.deviceSend(frame, true, time.Second) {
				connect.MessagePoolReturn(frame.MessageBytes)
				t.Fatalf("send %d of the burst refused", i)
			}
			synctest.Wait()
		}
		held := scratchTransferTakeWires(pair.deviceOut)
		burstUsed := root.UsedByteCount()

		// the root's other owners hold its floor, so the cap leaves no room
		// beside them even once the burst drains, and the Go total reaches the
		// soft limit
		others := connect.NewTransferMemoryBudgetWithParent(nominal, root)
		if !others.TryReserve(floor) {
			t.Fatalf("the root's other owners could not hold %d of it beside the burst's %d", floor, burstUsed)
		}
		defer others.Release(floor)
		process.goTotalByteCount.Store(softLimit)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		used := root.UsedByteCount()
		if got := root.TotalByteCount(); got != floor || used <= got {
			t.Fatalf("at the soft limit the root's total is %d holding %d, want its floor %d below what it holds", got, used, floor)
		}

		// the next sends wait for room in the root
		var sentCount, refusedCount atomic.Int64
		sendsDone := make(chan struct{})
		go func() {
			defer close(sendsDone)
			for range waitingCount {
				frame := pair.deviceFrame()
				if pair.deviceSend(frame, true, time.Hour) {
					sentCount.Add(1)
				} else {
					connect.MessagePoolReturn(frame.MessageBytes)
					refusedCount.Add(1)
				}
			}
		}()

		// the burst reaches the provider and is acknowledged, under the cap
		pair.put(pair.peerIn, held)
		for range 100 {
			pair.settle(100*time.Millisecond, 1)
		}
		if got := pair.peerReceiveCount.Load() - peerReceived; got != burstCount {
			t.Fatalf("under the cap the provider received %d sends, want the burst's %d and none of the %d waiting", got, burstCount, waitingCount)
		}
		if got := pair.deviceAckCount.Load() - deviceAcked; got != burstCount || pair.deviceAckErrorCount.Load() != 0 {
			t.Fatalf("under the cap %d of the burst's %d sends were acknowledged, %d ended with an error",
				got, burstCount, pair.deviceAckErrorCount.Load())
		}
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("the root's total moved to %d under the cap, want its floor %d", got, floor)
		}

		// the Go total falls: the root grows back whole, and the sends go on
		process.goTotalByteCount.Store(softLimit / 2)
		for range 100 {
			pair.settle(100*time.Millisecond, 1)
			if burstCount+waitingCount <= pair.deviceAckCount.Load()-deviceAcked {
				break
			}
		}
		if got := root.TotalByteCount(); got != nominal {
			t.Fatalf("well under the soft limit the root's total is %d, want it whole at %d", got, nominal)
		}
		<-sendsDone
		if sentCount.Load() != waitingCount || refusedCount.Load() != 0 {
			t.Fatalf("of the %d waiting sends %d were admitted and %d refused", waitingCount, sentCount.Load(), refusedCount.Load())
		}
		if got := pair.peerReceiveCount.Load() - peerReceived; got != burstCount+waitingCount {
			t.Fatalf("the provider received %d sends, want %d", got, burstCount+waitingCount)
		}
		if got := pair.deviceAckCount.Load() - deviceAcked; got != burstCount+waitingCount || pair.deviceAckErrorCount.Load() != 0 {
			t.Fatalf("%d of %d sends were acknowledged, %d ended with an error", got, burstCount+waitingCount, pair.deviceAckErrorCount.Load())
		}
	})
}
