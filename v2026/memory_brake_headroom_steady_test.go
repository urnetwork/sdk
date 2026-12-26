package sdk

// The root's measured headroom cap after the brake's startup window (owner
// 2026-12-19, "measured cap always on", in one-device processes;
// memory_brake_headroom.go). Where the process's Go soft limit is the
// device's own, it caps the root while the process's Go total is near that
// limit, never below the floor, releases as the memory frees, keeps every
// byte the root's owners hold, and wakes the owners that wait on the root
// when it rises. In a process of many devices it lifts when the window ends.

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The iOS 32/32 device's transfer root, its nominal total
// (newDeviceLocalTransferMemoryForPlatform at the packet tunnel's target).
const memoryBrakeHeadroomSteadyTestRootByteCount = 8_039_081

// The brake of a device in a one-device process: the app handed the sdk the
// process's Go soft limit, softLimitByteCount (SetMemoryLimit), so the limit
// is the device's own while it stands (processMemoryLimitOwned).
func memoryBrakeOwnsTheProcessMemoryLimit(brake *memoryBrake, softLimitByteCount ByteCount) {
	brake.processMemoryLimitOwned = func(sampleSoftLimitByteCount ByteCount) bool {
		return 0 < sampleSoftLimitByteCount && sampleSoftLimitByteCount == softLimitByteCount
	}
}

// A brake over a root of rootByteCount with settings, in a one-device process
// whose soft limit, softLimitByteCount, is the device's own, reading the
// test's process memory at that limit and a Go total of half of it, run in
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
	memoryBrakeOwnsTheProcessMemoryLimit(brake, softLimitByteCount)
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
// window shortened, whose process's Go total the test sets, in the packet
// tunnel's one-device process, whose 32-MiB Go soft limit the app handed the
// sdk (SetMemoryLimit; the test records it without resizing the process).
// Past the window, a Go total past the soft limit cuts the device's own root
// to its floor, and a fall well under it grows the root back whole. Before,
// the cap lifted with the window and the root kept its whole total.
func TestDeviceLocalHeadroomCapStaysOnAfterTheStartupWindow(t *testing.T) {
	const mib = memoryBrakeTestMib
	previousAppMemoryLimit := appMemoryLimitByteCount.Swap(32 * mib)
	t.Cleanup(func() { appMemoryLimitByteCount.Store(previousAppMemoryLimit) })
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
// its next sends in, and with nothing in flight one of them passes the cap: a
// small message is counted, never refused, and a sequence that stopped here
// would keep its envelope and start again only with the memory. It is one at a
// time. While it is not acknowledged the others wait for room in the root, and
// its acknowledgement lets one more go. When the Go total falls, the root
// grows back whole and they all go on, delivered and acknowledged, with no
// send ended by an error.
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
		memoryBrakeOwnsTheProcessMemoryLimit(brake, softLimit)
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

		// the next sends find no room in the root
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
		// carries what each side wrote once, or keeps the provider's answers
		carry := func(answers bool) (kept [][]byte) {
			time.Sleep(10 * time.Millisecond)
			synctest.Wait()
			pair.put(pair.peerIn, scratchTransferTakeWires(pair.deviceOut))
			scratchTransferReturnWires(scratchTransferTakeWires(pair.deviceControl))
			scratchTransferReturnWires(scratchTransferTakeWires(pair.peerControl))
			if answers {
				pair.put(pair.deviceIn, scratchTransferTakeWires(pair.peerOut))
			} else {
				kept = scratchTransferTakeWires(pair.peerOut)
			}
			synctest.Wait()
			return kept
		}
		for range 1000 {
			if burstCount <= pair.deviceAckCount.Load()-deviceAcked {
				break
			}
			carry(true)
		}
		if got := pair.peerReceiveCount.Load() - peerReceived; got != burstCount {
			t.Fatalf("under the cap the provider received %d sends, want the burst's %d before any of the %d waiting", got, burstCount, waitingCount)
		}
		if got := pair.deviceAckCount.Load() - deviceAcked; got != burstCount || pair.deviceAckErrorCount.Load() != 0 {
			t.Fatalf("under the cap %d of the burst's %d sends were acknowledged, %d ended with an error",
				got, burstCount, pair.deviceAckErrorCount.Load())
		}
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("the root's total moved to %d under the cap, want its floor %d", got, floor)
		}

		// one of the waiting sends passes the cap, and no other while the
		// provider's acknowledgement of it is on the path, though its resends
		// arrive; then the acknowledgement lets one more go
		for passed := int64(1); passed <= 2; passed++ {
			var answers [][]byte
			for range 200 {
				answers = append(answers, carry(false)...)
				if got := pair.peerReceiveCount.Load() - peerReceived; burstCount+passed < got {
					t.Fatalf("under the cap the provider received %d sends, want the burst's %d and %d of the %d waiting", got, burstCount, passed, waitingCount)
				}
			}
			if got := pair.peerReceiveCount.Load() - peerReceived; got != burstCount+passed {
				t.Fatalf("under the cap the provider received %d sends, want the burst's %d and %d of the %d waiting", got, burstCount, passed, waitingCount)
			}
			if got := root.TotalByteCount(); got != floor {
				t.Fatalf("the root's total moved to %d with a send past the cap, want its floor %d", got, floor)
			}
			pair.put(pair.deviceIn, answers)
			synctest.Wait()
			if got := pair.deviceAckCount.Load() - deviceAcked; got != burstCount+passed {
				t.Fatalf("under the cap %d sends were acknowledged, want %d", got, burstCount+passed)
			}
		}

		// the Go total falls: the root grows back whole, and the sends that
		// wait all go on, without the acknowledgement of the one on its way
		process.goTotalByteCount.Store(softLimit / 2)
		var answers [][]byte
		for range 1000 {
			answers = append(answers, carry(false)...)
		}
		if got := pair.peerReceiveCount.Load() - peerReceived; got != burstCount+waitingCount {
			t.Fatalf("with the root whole the provider received %d sends, want %d", got, burstCount+waitingCount)
		}
		pair.put(pair.deviceIn, answers)
		pair.settle(100*time.Millisecond, 10)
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

// In the iOS packet tunnel's one-device process, whose 32-MiB soft limit is
// the device's own, the brake after its startup window is the steady one with
// the headroom cap beside it: it samples the host's footprint at 4 Hz and the
// Go total with it, for the cap only; a Go total past the soft limit engages
// nothing, but the cap keeps the root at its floor; and the footprint
// thresholds are the iOS 42 and 38 MiB, a footprint at 42 halving the root.
// In a process whose limit is not the device's the cap lifts with the window
// (TestMemoryBrakeAfterItsStartupWindowIsTheSteadyBrake).
func TestMemoryBrakeHeadroomCapStaysBesideTheSteadyBrakeAfterItsStartupWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const rootByteCount = 8 * mib
		root := connect.NewTransferMemoryBudget(rootByteCount)
		settings := memoryBrakeTestIosSettings()
		brake, process, source := memoryBrakeStartupTestBrake(root, settings)
		memoryBrakeOwnsTheProcessMemoryLimit(brake, 32*mib)
		process.softLimitByteCount.Store(32 * mib)
		// 1 MiB of room below the line and its margin: the cap is the floor
		process.goTotalByteCount.Store(29 * mib)
		source.byteCount.Store(31 * mib)
		memoryBrakeTestRun(t, brake)

		time.Sleep(time.Second)
		synctest.Wait()
		floor := memoryBrakeShareByteCount(rootByteCount, settings.HeadroomRootFloorFraction)
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("in the window the root's total is %d, want its floor %d", got, floor)
		}

		time.Sleep(settings.StartupDuration)
		synctest.Wait()
		report := brake.report()
		if report.Startup || report.HeadroomRootByteCount != floor || report.HeadroomMinRootByteCount != floor ||
			root.TotalByteCount() != floor {
			t.Fatalf("after the window the root is %d and the report %+v, want the cap at the floor %d", root.TotalByteCount(), report, floor)
		}

		process.goTotalByteCount.Store(40 * mib)
		source.byteCount.Store(41 * mib)
		processReads, footprintReads := process.readCount.Load(), source.readCount.Load()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := source.readCount.Load() - footprintReads; got != 40 {
			t.Fatalf("after the window the brake read the footprint %d times in 10 s, want 40 (4 Hz)", got)
		}
		if got := process.readCount.Load() - processReads; got != 40 {
			t.Fatalf("after the window the brake read the Go total %d times in 10 s, want 40 (4 Hz, for the cap)", got)
		}
		if state, engageCount := brake.snapshot(); state != memoryBrakeReleased || engageCount != 0 || root.TotalByteCount() != floor {
			t.Fatalf("a Go total past the soft limit after the window left the brake %s after %d engages, root %d, want released with the root at its cap %d",
				state, engageCount, root.TotalByteCount(), floor)
		}

		source.byteCount.Store(42 * mib)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		if state, engageCount := brake.snapshot(); state != memoryBrakeEngaged || engageCount != 1 || root.TotalByteCount() != rootByteCount/2 {
			t.Fatalf("a 42-MiB footprint after the window left the brake %s after %d engages, root %d", state, engageCount, root.TotalByteCount())
		}
		if report := brake.report(); report.EngageByteCount != 42*mib || report.ReleaseByteCount != 38*mib ||
			report.Events[0].Startup {
			t.Fatalf("after the window the brake reports %+v", report)
		}
	})
}

// A platform without a steady brake (every one but iOS), in a one-device
// process whose 64-MiB soft limit the app handed the sdk, has the startup
// window and, after it, the headroom cap. A brake the window engaged releases
// after it, with the steady hysteresis, on samples no line holds. The cap
// keeps the root at its floor while the Go total stays past the soft limit,
// and grows it back whole when the Go total falls. The brake samples for the
// cap at 4 Hz while the process's soft limit is the device's own; once the
// limit is another, which the app did not hand the sdk, the cap lifts, the
// brake's goroutine ends and reads nothing more, as in a process whose limit
// was never the device's (TestMemoryBrakeWithoutASteadyBrakeReleasesAndEndsAfterItsStartupWindow).
func TestMemoryBrakeHeadroomCapWithoutASteadyBrakeSamplesWhileTheProcessLimitIsTheDevicesOwn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const mib = memoryBrakeTestMib
		const rootByteCount = 16 * mib
		root := connect.NewTransferMemoryBudget(rootByteCount)
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(64*mib, "android").memoryBrake
		if settings.enabled() || !settings.startupEnabled() || !settings.headroomEnabled() {
			t.Fatalf("android's brake settings %+v, want the startup window and the headroom cap only", *settings)
		}
		brake := newMemoryBrake(settings, connect.NewNoopLogger(), root, nil)
		process := &memoryBrakeTestProcess{}
		brake.processMemory = process.read
		memoryBrakeOwnsTheProcessMemoryLimit(brake, 64*mib)
		process.softLimitByteCount.Store(64 * mib)
		process.goTotalByteCount.Store(65 * mib)

		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			brake.run(ctx)
		}()
		t.Cleanup(func() {
			cancel()
			<-done
		})

		time.Sleep(time.Second)
		synctest.Wait()
		engage, ok := memoryBrakeTestFirstEngage(t, brake)
		if !ok || !engage.Startup || engage.FootprintByteCount != 65*mib || rootByteCount/2 < root.TotalByteCount() {
			t.Fatalf("with no host footprint a Go total past the soft limit did not engage on it: %+v, root %d", engage, root.TotalByteCount())
		}

		// past the window, the release hold and the restore steps
		time.Sleep(settings.StartupDuration + settings.ReleaseHold + time.Duration(settings.RestoreStepCount)*settings.RestoreStepInterval)
		synctest.Wait()
		floor := memoryBrakeShareByteCount(rootByteCount, settings.HeadroomRootFloorFraction)
		if state, _ := brake.snapshot(); state != memoryBrakeReleased || root.TotalByteCount() != floor {
			t.Fatalf("after the window the brake is %s with the root at %d, want released with the root at its cap %d", state, root.TotalByteCount(), floor)
		}
		reads := process.readCount.Load()
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := process.readCount.Load() - reads; got != 40 {
			t.Fatalf("after the window the brake read the Go total %d times in 10 s, want 40 (4 Hz, for the cap)", got)
		}

		process.goTotalByteCount.Store(32 * mib)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		if got := root.TotalByteCount(); got != rootByteCount {
			t.Fatalf("well under the soft limit the root's total is %d, want it whole at %d", got, rootByteCount)
		}

		// at the soft limit the cap holds the root at its floor again; then
		// the process's soft limit is one the app did not hand the sdk: the
		// cap lifts, and nothing is left to watch
		process.goTotalByteCount.Store(64 * mib)
		time.Sleep(settings.SampleInterval)
		synctest.Wait()
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("at the soft limit again the root's total is %d, want its floor %d", got, floor)
		}
		process.softLimitByteCount.Store(96 * mib)
		time.Sleep(2 * settings.SampleInterval)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("the brake's goroutine did not end once its window was over, it had released and the process's soft limit was no longer the device's own")
		}
		if state, _ := brake.snapshot(); state != memoryBrakeReleased || root.TotalByteCount() != rootByteCount {
			t.Fatalf("the ended brake is %s with the root at %d, want released and %d", state, root.TotalByteCount(), rootByteCount)
		}
		reads = process.readCount.Load()
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := process.readCount.Load(); got != reads {
			t.Fatalf("the ended brake read the Go total %d more times", got-reads)
		}
	})
}
