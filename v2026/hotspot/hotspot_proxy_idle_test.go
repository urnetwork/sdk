package hotspot

// A proxy's teardown runs when its context ends, and a device's proxy detaches
// itself after it, with no goroutine parked on either for the proxy's life
// (the 2026-12-16 idle goroutine inventory: the proxy's run and the device
// proxy's remover, 2 on every device).

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The frames a parked goroutine's stack starts with before its own code.
var hotspotIdleSkippedFramePrefixes = []string{
	"runtime.",
	"internal/",
	"sync.",
	"time.",
	"context.",
	"github.com/urnetwork/connect/v2026.HandleError",
}

// The goroutines of the process that wait in a function whose name starts
// with any of the prefixes: the first frame of a goroutine's stack outside the
// runtime and the standard library's synchronization. Inside a synctest
// bubble, only the bubble's goroutines count.
func hotspotIdleGoroutinesWaitingIn(prefixes ...string) int {
	stacks := ""
	for byteCount := 1024 * 1024; ; byteCount *= 2 {
		stackBytes := make([]byte, byteCount)
		writtenByteCount := runtime.Stack(stackBytes, true)
		if writtenByteCount < len(stackBytes) {
			stacks = string(stackBytes[:writtenByteCount])
			break
		}
	}
	callerStack := make([]byte, 4096)
	callerHeader, _, _ := strings.Cut(string(callerStack[:runtime.Stack(callerStack, false)]), "\n")
	bubbleTag := ""
	if _, tag, ok := strings.Cut(callerHeader, ", synctest bubble "); ok {
		bubbleTag = ", synctest bubble " + tag
	}
	goroutineCount := 0
	for _, goroutine := range strings.Split(stacks, "\n\n") {
		lines := strings.Split(goroutine, "\n")
		if bubbleTag != "" && !strings.HasSuffix(lines[0], bubbleTag) {
			continue
		}
		waitFrame := ""
		for _, line := range lines[1:] {
			if line == "" || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "created by ") {
				continue
			}
			skipped := false
			for _, prefix := range hotspotIdleSkippedFramePrefixes {
				if strings.HasPrefix(line, prefix) {
					skipped = true
					break
				}
			}
			if !skipped {
				waitFrame = line
				break
			}
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(waitFrame, prefix) {
				goroutineCount += 1
				break
			}
		}
	}
	return goroutineCount
}

// A live proxy parks no goroutine on its context, and the end of its context
// still closes it: Close returns once its teardown ran.
func TestHotspotProxyParksNoGoroutineOnItsContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings := defaultHotspotProxySettings()
		settings.listen = (&testListenRecorder{source: testHotspotSource}).listen
		settings.httpProxySettings.StatsLogInterval = 0
		settings.socksProxySettings.StatsLogInterval = 0
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		hotspotProxy := newHotspotProxy(ctx, settings, notConnectedDial, nil, &memoryHotspotProxyStore{}, connect.NewNoopLogger())
		synctest.Wait()
		if count := hotspotIdleGoroutinesWaitingIn("github.com/urnetwork/sdk/v2026/hotspot.(*HotspotProxy).run"); count != 0 {
			t.Errorf("%d goroutines parked in the proxy's run, want none", count)
		}
		cancel()
		synctest.Wait()
		select {
		case <-hotspotProxy.runDone:
		default:
			t.Fatal("the end of the proxy's context did not run its teardown")
		}
		closed := func() bool {
			hotspotProxy.stateLock.Lock()
			defer hotspotProxy.stateLock.Unlock()
			return hotspotProxy.closed
		}()
		if !closed {
			t.Fatal("the proxy reads open after its context ended")
		}
		hotspotProxy.Close()
	})
}

// A device's proxy parks no goroutine to detach it, and still detaches from
// its device once it closes.
func TestDeviceHotspotProxyDetachesWithoutAWaiter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	networkSpace := sdk.NewNetworkSpaceWithUrls(
		ctx,
		"https://api.hotspot.example",
		"wss://platform.hotspot.example",
		strategySettings,
	)
	defer networkSpace.Close()
	deviceSettings := sdk.DefaultDeviceLocalSettings()
	deviceSettings.AllowProvider = false
	deviceSettings.DisableLogging = true
	device, err := sdk.NewDeviceLocal(networkSpace, testClientJwt(t), "test", "test", "test", sdk.NewId(), deviceSettings)
	if err != nil {
		t.Fatal(err)
	}
	defer device.Close()

	settings := defaultHotspotProxySettings()
	settings.listen = (&testListenRecorder{source: testHotspotSource}).listen
	settings.httpProxySettings.StatsLogInterval = 0
	settings.socksProxySettings.StatsLogInterval = 0
	hotspotProxy := newDeviceHotspotProxy(device, settings)
	if !device.GetHotspotProxyStatus().Available {
		t.Fatal("the proxy did not attach to its device")
	}
	if count := hotspotIdleGoroutinesWaitingIn(
		"github.com/urnetwork/sdk/v2026/hotspot.newDeviceHotspotProxy",
		"github.com/urnetwork/sdk/v2026/hotspot.(*HotspotProxy).run",
	); count != 0 {
		t.Errorf("%d goroutines parked on the device's proxy, want none", count)
	}

	hotspotProxy.Close()
	deadline := time.Now().Add(10 * time.Second)
	for device.GetHotspotProxyStatus().Available {
		if deadline.Before(time.Now()) {
			t.Fatal("the closed proxy stayed attached to its device")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
