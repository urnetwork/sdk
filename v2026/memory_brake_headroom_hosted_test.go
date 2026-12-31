package sdk

// The root's measured headroom cap in a process of many devices (owner
// 2026-12-19: the always-on cap only in one-device processes;
// memory_brake_headroom.go).

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// The hosted proxies: one process runs thousands of low-memory devices under
// a Go soft limit its host sets itself (server proxy/host_go_memory_limit.go,
// runtime/debug.SetMemoryLimit), never handed to the sdk, and its processes
// sit near that limit. Four devices built as the proxy builds them
// (DefaultLowMemoryDeviceLocalSettings, NewPlatformDeviceLocal), their
// windows shortened, in a process whose Go total the test holds at 97% of a
// 6500-MiB limit throughout. In each device's startup window the cap holds
// its root at its floor; when the window ends each root is whole again,
// though the process stays at 97% of its limit, and each device's brake
// takes no further sample: its goroutine has ended, as before the cap stayed
// on. Where the cap stayed on in every process, every hosted root stayed at
// its floor and every brake sampled for good.
func TestDeviceLocalInAProcessOfManyDevicesCapsItsRootOnlyInItsStartupWindow(t *testing.T) {
	const mib = memoryBrakeTestMib
	const deviceCount = 4
	const softLimit = 6500 * mib
	process := &memoryBrakeTestProcess{}
	process.softLimitByteCount.Store(softLimit)
	process.goTotalByteCount.Store(softLimit * 97 / 100)

	type hostedDevice struct {
		device *DeviceLocal
		// no later than the start of the device's window, and its end
		windowEnd   time.Time
		sampleCount atomic.Int64
		rootTotal   atomic.Int64
		// the root's lowest total in the device's window
		windowMinRootTotal atomic.Int64
	}
	devices := make([]*hostedDevice, deviceCount)
	for i := range devices {
		hosted := &hostedDevice{}
		hosted.windowMinRootTotal.Store(-1)
		devices[i] = hosted
		fixture := testingAuthClientShapeSpace(t)
		settings := DefaultLowMemoryDeviceLocalSettings()
		settings.HostedIncompatible = true
		settings.DisableLogging = true
		// the window's length is not what this test is about; a brake that
		// went on sampling after it would do so every 20 ms
		settings.memoryBrake.StartupDuration = time.Second
		settings.memoryBrake.SampleInterval = 20 * time.Millisecond
		settings.testingProcessMemory = process.read
		settings.testingMemoryBrakeSampled = func(sample memoryBrakeSample, rootTotalByteCount ByteCount) {
			hosted.rootTotal.Store(rootTotalByteCount)
			hosted.sampleCount.Add(1)
			if time.Now().Before(hosted.windowEnd) {
				if low := hosted.windowMinRootTotal.Load(); low < 0 || rootTotalByteCount < low {
					hosted.windowMinRootTotal.Store(rootTotalByteCount)
				}
			}
		}
		hosted.windowEnd = time.Now().Add(settings.memoryBrake.StartupDuration)
		device, err := NewPlatformDeviceLocal(
			nil, fixture.networkSpace, fixture.initialJwt, "hosted-proxy-device", "test", "0", NewId(), settings,
		)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := device.CloseAndWait(ctx); err != nil {
				t.Error(err)
			}
		})
		if device.memoryBrake == nil || device.transferMemory == nil {
			t.Fatal("the hosted device built no memory brake over its transfer root")
		}
		hosted.device = device
	}

	waitFor := func(what string, done func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !done() {
			if deadline.Before(time.Now()) {
				for i, hosted := range devices {
					t.Logf("device %d: root %d of %d, lowest in its window %d, %d samples, report %+v",
						i, hosted.rootTotal.Load(), hosted.device.memoryBrake.rootByteCount,
						hosted.windowMinRootTotal.Load(), hosted.sampleCount.Load(), hosted.device.memoryBrake.report())
				}
				t.Fatalf("in a process of %d devices at 97%% of its %d-MiB soft limit: %s", deviceCount, softLimit/mib, what)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}

	for i, hosted := range devices {
		brake := hosted.device.memoryBrake
		nominal := brake.rootByteCount
		floor := memoryBrakeShareByteCount(nominal, hosted.device.settings.memoryBrake.HeadroomRootFloorFraction)
		waitFor("a device's window ends", func() bool { return time.Now().After(hosted.windowEnd) })
		waitFor("each device's root is whole after its window", func() bool {
			return !brake.report().Startup && hosted.rootTotal.Load() == nominal
		})
		if low := hosted.windowMinRootTotal.Load(); low != floor {
			t.Fatalf("device %d: in its window its root's lowest total was %d, want its floor %d (whole %d)", i, low, floor, nominal)
		}
		if got := hosted.device.transferMemory.root.TotalByteCount(); got != nominal {
			t.Fatalf("device %d: after its window its root's total is %d, want it whole at %d", i, got, nominal)
		}
	}

	// fifty of a sampling brake's intervals, with the process still at 97% of
	// its limit
	sampleCounts := make([]int64, deviceCount)
	for i, hosted := range devices {
		sampleCounts[i] = hosted.sampleCount.Load()
	}
	time.Sleep(time.Second)
	for i, hosted := range devices {
		if got := hosted.sampleCount.Load() - sampleCounts[i]; got != 0 {
			t.Fatalf("device %d: its brake took %d samples in the second after its window, want none: its goroutine goes on (root %d of %d)",
				i, got, hosted.rootTotal.Load(), hosted.device.memoryBrake.rootByteCount)
		}
		if got := hosted.device.transferMemory.root.TotalByteCount(); got != hosted.device.memoryBrake.rootByteCount {
			t.Fatalf("device %d: a second after its window its root's total is %d, want it whole at %d",
				i, got, hosted.device.memoryBrake.rootByteCount)
		}
	}
	for i, hosted := range devices {
		if state, engageCount := hosted.device.memoryBrake.snapshot(); state != memoryBrakeReleased || engageCount != 0 {
			t.Fatalf("device %d: the cap engaged the brake: %s after %d engages", i, state, engageCount)
		}
	}
}
