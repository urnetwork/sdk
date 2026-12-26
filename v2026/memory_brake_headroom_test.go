package sdk

import (
	"runtime"
	"runtime/debug"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// One sample of a device's brake and the root's total after it.
type memoryBrakeHeadroomTestSample struct {
	sample             memoryBrakeSample
	rootTotalByteCount ByteCount
}

// An iOS 32/32 device (applyIosDeviceLocalSettings) whose brake reports each
// sample to sampled, and reads the process's memory from processMemory when
// it is set.
func memoryBrakeHeadroomTestDevice(
	t *testing.T,
	sampled func(memoryBrakeSample, ByteCount),
	processMemory func() (ByteCount, ByteCount),
) *DeviceLocal {
	t.Helper()
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(32*memoryBrakeTestMib, "ios")
	settings.HostedIncompatible = true
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.testingMemoryBrakeSampled = sampled
	settings.testingProcessMemory = processMemory
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	if device.memoryBrake == nil || device.transferMemory == nil {
		t.Fatal("the device built no memory brake over its transfer root")
	}
	return device
}

// The window clients' queues of a device: receive, Pack handoff and resend,
// the root's children that the held flows fill.
func memoryBrakeHeadroomTestQueues(device *DeviceLocal) []*connect.TransferMemoryBudget {
	client := device.settings.ClientSettings
	return []*connect.TransferMemoryBudget{
		client.ReceiveBufferSettings.ReceiveQueueBudget,
		client.ReceiveBufferSettings.PackQueueBudget,
		client.SendBufferSettings.ResendQueueBudget,
	}
}

// The phone's start (owner 2026-12-17): when the tunnel started, about 26
// MiB of the process's Go total was memory no ledger charges, 27.7 to 29.3
// MiB of it against a 32-MiB soft limit, and when the window connected the
// held flows filled the 7.67-MiB transfer root on top of it, past the soft
// limit to the kill. Here a real iOS 32/32 device's process holds 16 MiB of
// live ballast and has a Go soft limit 4.5 MiB above its Go total
// (runtime/metrics), then the held flows come in: the window clients'
// receive, Pack and resend queues reserve from the device's root as far as
// it admits, each admitted byte held in live memory as their packets are. In
// the startup window the root's admissible total is the measured headroom,
// the root's charge plus the soft limit less its margin and the Go total, and
// at least half the root: here the half, 3.83 MiB. The flows fill only that,
// and the Go total stays within 0.5 MiB (the stated allowance) of the soft
// limit, at most the half's 3.83 MiB less the 4.5 MiB of room above it.
// Before, the root admitted its whole 7.67 MiB whatever the process held,
// and the flows took the Go total about 3 MiB past the soft limit.
func TestDeviceLocalStartupHeldFlowsStayUnderTheSoftLimit(t *testing.T) {
	const mib = memoryBrakeTestMib
	const allowance = mib / 2
	var softLimit atomic.Int64
	samples := make(chan memoryBrakeHeadroomTestSample, 1)
	device := memoryBrakeHeadroomTestDevice(t, func(sample memoryBrakeSample, rootTotalByteCount ByteCount) {
		if limit := softLimit.Load(); 0 < limit && sample.softLimitByteCount == limit {
			select {
			case samples <- memoryBrakeHeadroomTestSample{sample: sample, rootTotalByteCount: rootTotalByteCount}:
			default:
			}
		}
	}, nil)
	settings := device.settings.memoryBrake
	root := device.transferMemory.root
	nominal := root.TotalByteCount()

	// the untracked baseline: 16 MiB of live heap, the soft limit 4.5 MiB
	// above the Go total with it
	ballast := make([][]byte, 0, 256)
	for range 256 {
		chunk := make([]byte, 64*1024)
		for i := 0; i < len(chunk); i += 4096 {
			chunk[i] = 1
		}
		ballast = append(ballast, chunk)
	}
	debug.FreeOSMemory()
	base := ByteCount(runtimeTotalByteCount())
	limit := base + 4*mib + mib/2
	previous := debug.SetMemoryLimit(int64(limit))
	t.Cleanup(func() {
		debug.SetMemoryLimit(previous)
		runtime.GC()
	})
	softLimit.Store(limit)

	var first memoryBrakeHeadroomTestSample
	select {
	case first = <-samples:
	case <-time.After(10 * time.Second):
		t.Fatal("the brake took no sample under the soft limit")
	}
	margin := ByteCount(float64(limit) * settings.HeadroomMarginFraction)
	floor := memoryBrakeShareByteCount(nominal, settings.HeadroomRootFloorFraction)
	step := memoryBrakeShareByteCount(nominal, settings.HeadroomRootStepFraction)
	headroom := max(floor, root.UsedByteCount()+limit-margin-first.sample.goTotalByteCount+step)
	if headroom < first.rootTotalByteCount {
		t.Errorf("at a Go total of %.2f MiB under a %.2f-MiB soft limit the root admits %.2f MiB, want at most the headroom %.2f MiB",
			float64(first.sample.goTotalByteCount)/mib, float64(limit)/mib,
			float64(first.rootTotalByteCount)/mib, float64(headroom)/mib)
	}

	// the window connects and the held flows come in
	const chunkByteCount = 16 * 1024
	held := make([][]byte, 0, nominal/chunkByteCount+1)
	reserved := map[*connect.TransferMemoryBudget]ByteCount{}
	t.Cleanup(func() {
		for budget, byteCount := range reserved {
			budget.Release(byteCount)
		}
	})
	for _, budget := range memoryBrakeHeadroomTestQueues(device) {
		for budget.TryReserve(chunkByteCount) {
			reserved[budget] += chunkByteCount
			packet := make([]byte, chunkByteCount)
			for i := 0; i < len(packet); i += 4096 {
				packet[i] = 1
			}
			held = append(held, packet)
		}
	}
	goTotal := ByteCount(runtimeTotalByteCount())
	filled := ByteCount(len(held)) * chunkByteCount
	t.Logf("with ballast %.2f MiB, soft limit %.2f MiB, first sample: Go total %.2f MiB, root %.2f of %.2f MiB; held flows %.2f MiB, Go total %.2f MiB",
		float64(base)/mib, float64(limit)/mib, float64(first.sample.goTotalByteCount)/mib,
		float64(first.rootTotalByteCount)/mib, float64(nominal)/mib, float64(filled)/mib, float64(goTotal)/mib)
	if limit+allowance < goTotal {
		t.Fatalf("the held flows took the Go total to %.2f MiB, %.2f MiB past the %.2f-MiB soft limit (allowance %.2f MiB): the root admitted %.2f MiB",
			float64(goTotal)/mib, float64(goTotal-limit)/mib, float64(limit)/mib, float64(allowance)/mib, float64(filled)/mib)
	}
	runtime.KeepAlive(ballast)
	runtime.KeepAlive(held)
}

// The headroom's cut, however deep, moves only the root's live total, and
// never below its floor: the root keeps its nominal total, which the exact
// head of a held sequence and the run above it reserve up to (connect
// TransferMemoryBudget, TestReceiveRootCutAdmitsHeldSequenceHead and
// TestReceiveRootCutAdmitsTheRunOfAnInOrderGap), every child keeps its
// ceiling but the resend budget, which follows the root's live limit in
// proportion (owner 2026-12-19: the resend budget follows the measured cap),
// the head partition keeps its place below RX, the dial ledger and the
// carriers theirs. The floor is real admission, so the flows keep moving
// while the process has no room, and when room comes back the root grows
// back to its whole total, and the resend budget with it.
func TestDeviceLocalStartupHeadroomCutsOnlyTheRootsLiveTotal(t *testing.T) {
	const mib = memoryBrakeTestMib
	process := &memoryBrakeTestProcess{}
	process.softLimitByteCount.Store(32 * mib)
	// room for the whole root, until the test has read its budgets: the brake
	// samples from the device's construction on
	process.goTotalByteCount.Store(20 * mib)
	var rootTotal atomic.Int64
	sampled := make(chan struct{}, 1)
	device := memoryBrakeHeadroomTestDevice(t, func(sample memoryBrakeSample, rootTotalByteCount ByteCount) {
		rootTotal.Store(rootTotalByteCount)
		select {
		case sampled <- struct{}{}:
		default:
		}
	}, process.read)
	memory := device.transferMemory
	root := memory.root
	queues := memoryBrakeHeadroomTestQueues(device)
	receive := device.settings.ClientSettings.ReceiveBufferSettings
	waitFor := func(what string, want ByteCount) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for rootTotal.Load() != want {
			select {
			case <-sampled:
			case <-deadline:
				t.Fatalf("%s: the root's total is %d, want %d", what, rootTotal.Load(), want)
			}
		}
	}

	nominal := device.memoryBrake.rootByteCount
	children := []*connect.TransferMemoryBudget{memory.client, memory.provider, memory.nat, memory.peerKeyPins,
		memory.headRecovery, queues[0], queues[1]}
	resend := queues[2]
	resendTotal := resend.TotalByteCount()
	childTotals := make([]ByteCount, len(children))
	for index, child := range children {
		childTotals[index] = child.TotalByteCount()
	}
	dialTotal := memory.dialBudget().TotalByteCount()
	carrierTotal := device.platformTransportBudget.Stats().TotalByteCount

	// below the Go total line, above the soft limit less its 2-MiB margin:
	// no room for the root, and nothing engages the brake
	process.goTotalByteCount.Store(31*mib + mib/2)
	floor := memoryBrakeShareByteCount(nominal, device.settings.memoryBrake.HeadroomRootFloorFraction)
	waitFor("no room under the soft limit", floor)
	for range 4 {
		<-sampled
		if got := root.TotalByteCount(); got != floor {
			t.Fatalf("the cut root's total is %d, want its floor %d", got, floor)
		}
	}
	if state, _ := device.memoryBrake.snapshot(); state != memoryBrakeReleased {
		t.Fatalf("the headroom's cut engaged the brake (%s)", state)
	}
	for index, child := range children {
		if got := child.TotalByteCount(); got != childTotals[index] {
			t.Fatalf("the cut changed child %d's ceiling from %d to %d", index, childTotals[index], got)
		}
	}
	if got, want := resend.TotalByteCount(), resendTotal*floor/nominal; got != want {
		t.Fatalf("at the root's floor the resend budget is %d of %d, want %d", got, resendTotal, want)
	}
	if receive.ReceiveHeadRecoveryBudget != memory.headRecovery || memory.headRecovery.Parent() != receive.ReceiveQueueBudget.Parent() ||
		receive.ReceiveQueueBudget.TotalByteCount() < memory.headRecovery.TotalByteCount() {
		t.Fatal("the cut moved the head partition out of its place below RX")
	}
	if memory.dialBudget().TotalByteCount() != dialTotal || device.platformTransportBudget.Stats().TotalByteCount != carrierTotal {
		t.Fatal("the cut changed the dial ledger or the carriers' budget")
	}

	// the floor admits: the flows keep moving inside it
	rx := queues[0]
	admit := floor - root.UsedByteCount()
	if admit <= 0 || !rx.TryReserve(admit) {
		t.Fatalf("the cut root did not admit its floor: %d of %d used", root.UsedByteCount(), floor)
	}
	if rx.TryReserve(1) {
		rx.Release(1)
		rx.Release(admit)
		t.Fatal("the cut root admitted past its floor")
	}
	rx.Release(admit)

	// room comes back: the root grows back whole
	process.goTotalByteCount.Store(20 * mib)
	waitFor("room under the soft limit again", nominal)
	if got := resend.TotalByteCount(); got != resendTotal {
		t.Fatalf("with the root whole again the resend budget is %d, want %d", got, resendTotal)
	}
	if report := device.memoryBrake.report(); !report.Startup || report.HeadroomRootByteCount != 0 ||
		report.HeadroomMinRootByteCount != floor || report.SoftLimitByteCount != 32*mib {
		t.Fatalf("the brake reports %+v", report)
	}
}
