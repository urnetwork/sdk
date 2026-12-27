package sdk

// A device built and closed over and over in one process, as the iOS packet
// tunnel's process rebuilds its device on a restart of the tunnel and the
// hosted proxies rebuild theirs: once each close has joined (CloseAndWait),
// the goroutines and the live heap return to where they were, whatever the
// number of devices. In a fresh process (runIsolatedLoadTest), so no other
// test's goroutines or garbage count.
//
// The measures are the goroutine count and the live heap after two forced
// collections, taken right after a device's join, with no wait: the join is
// the barrier. A few process-wide owners take their place on the first
// devices (the message pools, the network space's api connections, lazily
// built tables), so the baseline is taken after a warm-up, and the bound is
// the growth between two later points 32 devices apart. The margins stand for
// what is still unwinding from the last device at the instant of the read and
// for allocator noise (measured at 20 to 30 KiB over hundreds of devices); a
// leak of one goroutine, or 16 KiB, a device passes them.

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Goroutines that may still be leaving after the last device's join, and the
// heap that collector timing and the last device's unwinding move.
const (
	memoryBoundLifecycleGoroutineMargin = 8
	memoryBoundLifecycleHeapMargin      = 512 * 1024
)

// Devices on the iOS policy (the brake, the dial ledger and the pin store
// included), each providing (its provider client, nat and platform transport
// up, dialing a platform that refuses), built and joined 4 times to warm the
// process, then 8 and 32 more: the goroutines and the live heap after the 32
// are within the margins of what they were after the 8. One live device runs
// far more goroutines than the margin, so a device left behind whole fails at
// once.
func TestMemoryBoundDeviceLocalBuildAndCloseReturnsToBaseline(t *testing.T) {
	if runIsolatedLoadTest(t) {
		return
	}
	fixture := testingAuthClientShapeSpace(t)
	measure := func() (goroutines int, heapByteCount uint64) {
		runtime.GC()
		runtime.GC()
		var stats runtime.MemStats
		runtime.ReadMemStats(&stats)
		return runtime.NumGoroutine(), stats.HeapAlloc
	}
	built := 0
	liveGoroutines, liveHeapByteCount := 0, uint64(0)
	build := func() {
		t.Helper()
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(28*1024*1024, "android", true)
		settings.DisableLogging = true
		device, err := newDeviceLocalWithOverridesForPlatform(
			fixture.networkSpace, fixture.initialJwt, "memory-bound-lifecycle", "test", "0",
			fixture.instanceId, settings, connect.NewId(), true,
		)
		if err != nil {
			t.Fatal(err)
		}
		device.SetProvideMode(ProvideModePublic)
		if !device.GetProvideEnabled() {
			t.Fatalf("device %d is not providing", built)
		}
		if built == 0 {
			liveGoroutines, liveHeapByteCount = measure()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Fatalf("device %d did not join: %v", built, err)
		}
		built += 1
	}
	for range 4 {
		build()
	}
	for range 8 {
		build()
	}
	goroutines, heapByteCount := measure()
	for range 32 {
		build()
	}
	goroutinesAfter, heapByteCountAfter := measure()
	t.Logf("after %d devices: %d goroutines and %d heap bytes; 32 devices before: %d and %d; with the first device live: %d and %d",
		built, goroutinesAfter, heapByteCountAfter, goroutines, heapByteCount, liveGoroutines, liveHeapByteCount)
	// the measures see a device: one live is past the margins
	if liveGoroutines <= goroutines+memoryBoundLifecycleGoroutineMargin {
		t.Fatalf("a live device ran %d goroutines beside %d after the joins, within the margin of %d",
			liveGoroutines, goroutines, memoryBoundLifecycleGoroutineMargin)
	}
	if goroutines+memoryBoundLifecycleGoroutineMargin < goroutinesAfter {
		t.Errorf("32 devices built and joined left %d more goroutines, past the margin of %d",
			goroutinesAfter-goroutines, memoryBoundLifecycleGoroutineMargin)
	}
	if heapByteCount+memoryBoundLifecycleHeapMargin < heapByteCountAfter {
		t.Errorf("32 devices built and joined left %d more heap bytes, past the margin of %d",
			heapByteCountAfter-heapByteCount, memoryBoundLifecycleHeapMargin)
	}
}
