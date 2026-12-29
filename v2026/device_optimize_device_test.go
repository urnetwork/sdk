package sdk

// Optimize as a developer uses it, with no view controller: a Device, its
// Optimize and its status listener, on the device itself, over the device rpc,
// and on a hosted device. The window is a real one over in-process providers,
// the downloads are the simulated ones of device_local_speed_second_try_test.go
// and the clock is a bubble's.

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// A connected device with a full window of five providers, its four and the one
// in reserve, one of them slow, and a sixth that can take its place.
type testingOptimizeWindow struct {
	network     *testingFixedIpNetwork
	auth        *testingAuthClientShape
	device      *DeviceLocal
	providerIds []connect.Id
	slow        connect.Id
	spare       connect.Id
	setSlow     func(providerClientId connect.Id)
	speedNet    *testingSpeedNet
}

func newTestingOptimizeWindow(t *testing.T, network *testingFixedIpNetwork, hosted bool, automatic bool) *testingOptimizeWindow {
	t.Helper()
	return newTestingOptimizeWindowWith(t, network, hosted, automatic, func(settings *DeviceLocalSettings) {})
}

func newTestingOptimizeWindowWith(t *testing.T, network *testingFixedIpNetwork, hosted bool, automatic bool, set func(settings *DeviceLocalSettings)) *testingOptimizeWindow {
	t.Helper()
	// the platform offers a window no provider it has
	network.offerOnce = true
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.EnableRpc = false
	settings.HostedIncompatible = hosted
	settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
		return network
	}
	set(settings)
	device, err := newDeviceLocalWithOverridesForPlatform(
		fixture.networkSpace, fixture.initialJwt, "optimize", "test", "0",
		fixture.instanceId, settings, connect.NewId(), false,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Errorf("device close: %v", err)
		}
	})
	device.SetUpgradeMuxSettings(nil)
	device.SetAutomaticOptimize(automatic)

	self := &testingOptimizeWindow{network: network, auth: fixture, device: device}
	exits := []*testingSpeedExitModel{}
	for i := range 6 {
		self.providerIds = append(self.providerIds, network.addProvider())
		testingAnswerDatagrams(network, self.providerIds[i])
		exits = append(exits, &testingSpeedExitModel{roundTrip: 20 * time.Millisecond})
	}
	self.spare = self.providerIds[5]
	speedNet := newTestingSpeedNet(t, 500e6, 5*time.Millisecond, exits...)
	self.speedNet = speedNet
	for i, exit := range speedNet.exits {
		exit.providerClientId = self.providerIds[i]
	}
	self.setSlow = func(providerClientId connect.Id) {
		speedNet.stateLock.Lock()
		defer speedNet.stateLock.Unlock()
		self.slow = providerClientId
		for _, exit := range speedNet.exits {
			exit.bitsPerSecond = 60e6
			if exit.providerClientId == providerClientId {
				exit.bitsPerSecond = 1e6
			}
		}
	}
	self.setSlow(self.providerIds[2])
	device.speedCheck.testingExitsPath = func(path *speedProofExitsPath) {
		path.pin, path.dial, path.now = speedNet.pin, speedNet.dial, speedNet.clock
	}

	windowSize := &WindowSizeSettings{WindowSizeMin: 4, WindowSizeMax: 4, WindowSizeHardMax: 8}
	joined := self.providerIds[:5]
	if settings.LowMemoryProfile {
		// a phone's window takes none beyond its size, so one of its fewest is
		// what may go
		windowSize = &WindowSizeSettings{WindowSizeMin: 2, WindowSizeMax: 2, WindowSizeHardMax: 4}
		joined = self.providerIds[1:3]
	}
	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeQuality, WindowSize: windowSize})
	network.setDiscovered(joined...)
	if err := device.SetConnectLocationChecked(&ConnectLocation{
		ConnectLocationId: &ConnectLocationId{LocationId: NewId()},
		Name:              "optimize-place",
	}); err != nil {
		t.Fatal(err)
	}
	device.SetRouteLocal(false)
	self.waitExits(t, "the window", joined...)
	network.setDiscovered(self.spare)
	return self
}

// Sends a datagram of the one connection the test has open. Returns whether the
// device took it.
func (self *testingOptimizeWindow) send() bool {
	packet := tunnelAddressTestDatagram(netip.MustParseAddr(self.device.TunnelLocalAddress()), "download")
	return self.device.SendPacket(packet, int32(len(packet)))
}

// The provider sends each datagram back.
func testingAnswerDatagrams(network *testingFixedIpNetwork, providerClientId connect.Id) {
	network.stateLock.Lock()
	defer network.stateLock.Unlock()
	client := network.clientIdProviders[providerClientId].client
	client.AddReceiveCallback(func(source connect.TransferPath, frames []*protocol.Frame, peer connect.Peer) {
		for _, frame := range frames {
			if frame.MessageType != protocol.MessageType_IpIpPacketToProvider {
				continue
			}
			message, err := connect.FromFrame(frame)
			if err != nil {
				continue
			}
			ipPath, payload, err := connect.ParseIpPathWithPayload(message.(*protocol.IpPacketToProvider).IpPacket.PacketBytes)
			if err != nil || ipPath.Protocol != connect.IpProtocolUdp {
				continue
			}
			sourceAddress, _ := netip.AddrFromSlice(ipPath.SourceIp)
			destinationAddress, _ := netip.AddrFromSlice(ipPath.DestinationIp)
			answer, err := connect.ToFrame(&protocol.IpPacketFromProvider{IpPacket: &protocol.IpPacket{
				PacketBytes: tunnelAddressTestUdp(
					netip.AddrPortFrom(destinationAddress.Unmap(), uint16(ipPath.DestinationPort)),
					netip.AddrPortFrom(sourceAddress.Unmap(), uint16(ipPath.SourcePort)),
					payload,
				),
			}}, connect.DefaultProtocolVersion)
			if err == nil {
				client.SendWithTimeout(answer, source.SourceId, func(error) {}, -1)
			}
		}
	})
}

// The exit of the provider in the window in use, nil for none. The other window
// may hold the provider too.
func (self *testingOptimizeWindow) exit(t *testing.T, providerClientId connect.Id) *connect.ExitInfo {
	t.Helper()
	multi, ok := self.device.multiClient()
	if !ok {
		t.Fatal("not connected")
	}
	for _, exit := range multi.Exits() {
		if exit.ProviderClientId == providerClientId && exit.WindowType == connect.WindowTypeQuality && !exit.Done {
			return exit
		}
	}
	return nil
}

func (self *testingOptimizeWindow) waitExits(t *testing.T, what string, providerClientIds ...connect.Id) {
	t.Helper()
	for range 60 {
		present := func(providerClientId connect.Id) bool { return self.exit(t, providerClientId) != nil }
		if !slices.ContainsFunc(providerClientIds, func(providerClientId connect.Id) bool { return !present(providerClientId) }) {
			return
		}
		// a device without traffic is held to one exit
		self.send()
		time.Sleep(time.Second)
	}
	multi, _ := self.device.multiClient()
	held := []string{}
	for _, exit := range multi.Exits() {
		held = append(held, fmt.Sprintf("%v/%d", exit.WindowType, slices.Index(self.providerIds, exit.ProviderClientId)))
	}
	t.Fatalf("%s: the providers did not join %v", what, held)
}

// Follows the listener until want, and returns the statuses on the way.
func (self *testingOptimizeStatusListener) follow(t *testing.T, want string) []OptimizeStatus {
	t.Helper()
	statuses := []OptimizeStatus{}
	timeout := time.After(5 * time.Minute)
	for {
		select {
		case status := <-self.statuses:
			statuses = append(statuses, status)
			if status.State == want {
				return statuses
			}
		case <-timeout:
			t.Fatalf("no status %q arrived after %+v", want, statuses)
		}
	}
}

// What a developer does with any device. The run ends with the slow provider
// replaced.
func (self *testingOptimizeWindow) optimize(t *testing.T, device Device) {
	t.Helper()
	listener := &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)}
	sub := device.AddOptimizeStatusChangeListener(listener)
	defer sub.Close()
	if device.GetAutomaticOptimize() {
		t.Fatal("the switch is on")
	}
	for range 60 {
		if device.GetOptimizeStatus().CanTap {
			break
		}
		time.Sleep(time.Second)
	}
	if status := device.GetOptimizeStatus(); !status.Supported || status.State != OptimizeStateReady || !status.CanTap {
		t.Fatalf("before the run %+v", status)
	}

	device.Optimize()
	statuses := listener.follow(t, OptimizeStateDone)
	if done := statuses[len(statuses)-1]; done.Result != OptimizeResultRemoved || done.RemovedCount != 1 || done.Automatic {
		t.Fatalf("ended with %+v of %+v", done, statuses)
	}
	progress := 0.0
	for _, status := range statuses[:len(statuses)-1] {
		if status.State == OptimizeStateRunning {
			if status.Progress < progress || status.Automatic {
				t.Fatalf("on the way %+v after %f", status, progress)
			}
			progress = status.Progress
		}
	}
	if progress < 0.5 {
		t.Fatalf("the progress told ended at %f", progress)
	}
	if self.exit(t, self.slow) != nil {
		t.Fatal("the slow provider is still connected")
	}
	self.waitExits(t, "after the run", slices.DeleteFunc(slices.Clone(self.providerIds), func(providerClientId connect.Id) bool {
		return providerClientId == self.slow
	})...)
	listener.follow(t, OptimizeStateReady)
}

func TestOptimizeWithoutAViewController(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, false, false)
		window.optimize(t, window.device)
	})
}

// A remote of the device over in-memory streams.
func testingOptimizeRemote(t *testing.T, window *testingOptimizeWindow, hosted bool, browser bool) *DeviceRemote {
	t.Helper()
	device := window.device
	dialer := newTestingPipeDeviceRpcDialer(t, func(serverConn net.Conn, serverReverseConn net.Conn) func() {
		settings := newDeviceLocalRpcSettings(device)
		settings.DisableHostedIncompatible = hosted
		server := newDeviceLocalRpc(context.Background(), serverConn, serverReverseConn, device, settings)
		return func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := server.CloseAndWait(ctx); err != nil {
				t.Error("the device rpc did not join")
			}
		}
	})
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	settings.DisableHostedIncompatible = hosted
	settings.BrowserStateOnly = browser
	app := testingAuthClientShapeSpace(t)
	deviceRemote, err := newDeviceRemoteWithOverrides(app.networkSpace, window.auth.initialJwt, window.auth.instanceId, settings, connect.NewId(), dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := deviceRemote.CloseAndWait(ctx); err != nil {
			t.Errorf("remote close: %v", err)
		}
	})
	return deviceRemote
}

// The same over the device rpc, to a device process of the app's own, to a
// hosted device, and to one from a browser, whose calls have a way of their
// own. The remote's switch reaches the device with its first sync.
func TestOptimizeWithoutAViewControllerOverTheDeviceRpc(t *testing.T) {
	for _, c := range []struct{ hosted, browser bool }{
		{}, {hosted: true}, {hosted: true, browser: true},
	} {
		testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
			window := newTestingOptimizeWindow(t, network, c.hosted, true)
			deviceRemote := testingOptimizeRemote(t, window, c.hosted, c.browser)
			deviceRemote.SetAutomaticOptimize(false)
			if !deviceRemote.waitForSync(time.Minute) {
				t.Fatal("the remote did not sync")
			}
			synctest.Wait()
			if window.device.GetAutomaticOptimize() {
				t.Fatalf("%+v: the switch did not reach the device", c)
			}
			window.optimize(t, deviceRemote)

			// the device process ends: nothing shows, and nothing can be asked
			listener := &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)}
			sub := deviceRemote.AddOptimizeStatusChangeListener(listener)
			defer sub.Close()
			deviceRemote.CloseAndWait(context.Background())
			listener.follow(t, OptimizeStateHidden)
			if status := deviceRemote.GetOptimizeStatus(); status.State != OptimizeStateHidden || status.CanTap {
				t.Fatalf("%+v: without a device %+v", c, status)
			}
		})
	}
}

// A browser's tap returns before the device process answers, and one that is
// never answered ends with its remote.
func TestOptimizeTapFromABrowserEndsWithItsRemote(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, true, false)
		deviceRemote := testingOptimizeRemote(t, window, true, true)
		if !deviceRemote.waitForSync(time.Minute) {
			t.Fatal("the remote did not sync")
		}
		clientConn, serverConn := net.Pipe()
		defer serverConn.Close()
		tapped := make(chan struct{})
		go func() {
			if _, err := serverConn.Read(make([]byte, 1)); err == nil {
				close(tapped)
			}
			_, _ = io.Copy(io.Discard, serverConn)
		}()
		func() {
			deviceRemote.stateLock.Lock()
			defer deviceRemote.stateLock.Unlock()
			// the remote's own service, to a process that never answers
			service := *deviceRemote.browserService
			service.client = newDeviceRpcClient(clientConn)
			service.closeClient = clientConn.Close
			deviceRemote.browserService = &service
		}()

		start := time.Now()
		deviceRemote.Optimize()
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("the tap waited %s", elapsed)
		}
		select {
		case <-tapped:
		case <-time.After(time.Minute):
			t.Fatal("the tap was not sent")
		}
		// at once, not when the call times out
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := deviceRemote.CloseAndWait(ctx); err != nil {
			t.Fatalf("the tap outlives its remote: %v", err)
		}

		// a closed remote starts none
		deviceRemote.Optimize()
		deviceRemote.backgroundWorkers.Wait()
	})
}

// Listeners come and go and taps arrive all at once on a hosted device, where
// each may start the goroutine and its end may be the last. It rests in the
// end, and still follows the next listener.
func TestOptimizeStartsAndRestsAmongListenersAndTaps(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, true, false)
		device := window.device
		var wait sync.WaitGroup
		for i := range 8 {
			wait.Add(1)
			go func() {
				defer wait.Done()
				for j := range 40 {
					switch (i + j) % 4 {
					case 0:
						device.Optimize()
					case 1:
						if status := device.GetOptimizeStatus(); !status.Supported {
							t.Error("the status is no longer supported")
						}
					default:
						sub := device.AddOptimizeStatusChangeListener(&testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)})
						time.Sleep(time.Duration(i*j%7) * 30 * time.Millisecond)
						sub.Close()
					}
					time.Sleep(time.Duration((i+3*j)%5) * 25 * time.Millisecond)
				}
			}()
		}
		wait.Wait()
		// at most two runs are left: the one that runs, and a tap after it
		for range 5 * 60 {
			if !window.optimizeRuns() {
				break
			}
			time.Sleep(time.Second)
		}
		if window.optimizeRuns() {
			t.Fatal("it does not rest")
		}
		sub := device.AddOptimizeStatusChangeListener(&testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)})
		if !window.optimizeRuns() {
			t.Fatal("it does not follow a new listener")
		}
		sub.Close()
		time.Sleep(time.Second)
		if window.optimizeRuns() {
			t.Fatal("it does not rest after the last listener")
		}
	})
}

// A footprint the test sets.
type testingOptimizeFootprint struct {
	byteCount atomic.Int64
	// adds to it, nil for nothing
	more atomic.Pointer[func() int64]
}

func (self *testingOptimizeFootprint) PhysicalFootprintByteCount() int64 {
	if more := self.more.Load(); more != nil {
		return self.byteCount.Load() + (*more)()
	}
	return self.byteCount.Load()
}

// A window on a phone's packet tunnel, whose brake engages at 42 MiB and
// releases at 38, with the footprint that set gives it, 47 MiB so far.
func newTestingPhoneWindow(t *testing.T, network *testingFixedIpNetwork) (window *testingOptimizeWindow, footprint *testingOptimizeFootprint, set func(byteCount int64)) {
	t.Helper()
	const mib = 1024 * 1024
	window = newTestingOptimizeWindowWith(t, network, false, false, func(settings *DeviceLocalSettings) {
		settings.LowMemoryProfile = true
		settings.MemoryTargetByteCount = 64 * mib
		settings.memoryBrake.EngageByteCount = 42 * mib
		settings.memoryBrake.ReleaseByteCount = 38 * mib
	})
	if !window.device.steadyMemoryBrake() {
		t.Fatal("the device has no memory brake")
	}
	footprint = &testingOptimizeFootprint{}
	set = func(byteCount int64) {
		footprint.byteCount.Store(byteCount)
		time.Sleep(time.Second)
	}
	set(47 * mib)
	window.device.SetPhysicalFootprintSource(footprint)
	time.Sleep(time.Second)
	return window, footprint, set
}

// A phone's packet tunnel beside its memory limit: with the brake engaged a tap
// runs to its end, with small downloads; at the mark nothing starts; and a run
// that never gets memory fails and leaves the connection as it is.
func TestOptimizeTapBesideTheMemoryLimit(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		const mib = 1024 * 1024
		window, _, set := newTestingPhoneWindow(t, network)
		device, speedNet := window.device, window.speedNet
		tap := func() {
			t.Helper()
			for range 60 {
				if device.GetOptimizeStatus().CanTap {
					break
				}
				time.Sleep(time.Second)
			}
			device.Optimize()
			time.Sleep(time.Second)
			if status := device.GetOptimizeStatus(); status.State != OptimizeStateRunning || status.Automatic {
				t.Fatalf("a tap shows %+v", status)
			}
		}
		end := func() *OptimizeStatus {
			t.Helper()
			for range 4 * 130 {
				if status := device.GetOptimizeStatus(); status.State == OptimizeStateDone {
					return status
				}
				time.Sleep(250 * time.Millisecond)
			}
			t.Fatalf("the run does not end: %+v", device.GetOptimizeStatus())
			return nil
		}

		tap()
		if status := end(); status.Result != OptimizeResultFailed {
			t.Fatalf("with no memory %+v", status)
		}
		if len(speedNet.asked()) != 0 || window.exit(t, window.slow) == nil {
			t.Fatal("a run without memory tested or removed something")
		}

		tap()
		time.Sleep(30 * time.Second)
		if status := device.GetOptimizeStatus(); status.State != OptimizeStateRunning || len(speedNet.asked()) != 0 {
			t.Fatalf("at the mark %+v, %d downloads", status, len(speedNet.asked()))
		}
		set(44 * mib)
		if status := end(); status.Result != OptimizeResultRemoved || status.RemovedCount != 1 {
			t.Fatalf("with the brake engaged %+v", status)
		}
		if window.exit(t, window.slow) != nil {
			t.Fatal("the slow provider is still connected")
		}
		for _, byteCount := range speedNet.asked() {
			if byteCount != optimizeAutomaticExitByteCount {
				t.Fatalf("a download of %d bytes beside the limit", byteCount)
			}
		}
	})
}

// Whether Optimize has a goroutine and a listener on the device.
func (self *testingOptimizeWindow) optimizeRuns() bool {
	synctest.Wait()
	optimize := self.device.optimize.made()
	if optimize == nil {
		return false
	}
	optimize.runLock.Lock()
	defer optimize.runLock.Unlock()
	return optimize.running || slices.ContainsFunc(self.device.windowStatusChangeListeners.Get(), func(listener WindowStatusChangeListener) bool {
		return listener == WindowStatusChangeListener(optimize)
	})
}

// A process holds many hosted devices. One that nobody asked holds nothing of
// Optimize but since when its window is full, which tells the first listener's
// run how late it comes.
func TestOptimizeIsMadeForTheFirstWhoNeedsIt(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, true, true)
		time.Sleep(30 * time.Second)
		if !window.device.GetWindowStatus().Filled {
			t.Fatal("the window is not full")
		}
		window.device.SetAutomaticOptimize(false)
		window.device.SetAutomaticOptimize(true)
		if window.device.optimize.made() != nil {
			t.Fatal("a device that nobody asked has an Optimize")
		}
		times := window.device.optimize.timesOf(toOptimizeWindow(window.device.GetWindowStatus()))
		if times.filledTime.IsZero() || time.Since(times.filledTime) < 10*time.Second {
			t.Fatalf("it noted %+v", times)
		}

		listener := &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)}
		sub := window.device.AddOptimizeStatusChangeListener(listener)
		defer sub.Close()
		statuses := listener.follow(t, OptimizeStateDone)
		if done := statuses[len(statuses)-1]; !done.Automatic || done.Result != OptimizeResultRemoved {
			t.Fatalf("the first listener's run ended with %+v of %+v", done, statuses)
		}
	})
}

// Status reads, listeners and taps are all the first at the same moment. They
// get the same Optimize, with one goroutine and one run.
func TestOptimizeIsMadeOnceForAllWhoComeFirst(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, true, false)
		device := window.device
		const count = 4
		listeners := [count]*testingOptimizeStatusListener{}
		subs := [count]Sub{}
		made := [3 * count]*deviceOptimize{}
		start := make(chan struct{})
		var wait sync.WaitGroup
		for i := range made {
			wait.Add(1)
			go func() {
				defer wait.Done()
				<-start
				switch i % 3 {
				case 0:
					device.GetOptimizeStatus()
				case 1:
					listeners[i/3] = &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)}
					subs[i/3] = device.AddOptimizeStatusChangeListener(listeners[i/3])
				case 2:
					device.Optimize()
				}
				made[i] = device.optimize.made()
			}()
		}
		synctest.Wait()
		if device.optimize.made() != nil {
			t.Fatal("somebody came before the first")
		}
		close(start)
		wait.Wait()
		for i, optimize := range made {
			if optimize == nil || optimize != made[0] {
				t.Fatalf("caller %d has %p, the first %p", i, optimize, made[0])
			}
		}
		synctest.Wait()
		// each goroutine listens to the window
		loopCount := 0
		for _, listener := range device.windowStatusChangeListeners.Get() {
			if _, ok := listener.(*deviceOptimize); ok {
				loopCount += 1
			}
		}
		if loopCount != 1 {
			t.Fatalf("%d goroutines", loopCount)
		}

		for i, listener := range listeners {
			statuses := listener.follow(t, OptimizeStateDone)
			if done := statuses[len(statuses)-1]; done.Result != OptimizeResultRemoved || done.RemovedCount != 1 {
				t.Fatalf("listener %d heard %+v", i, statuses)
			}
			subs[i].Close()
		}
		time.Sleep(10 * time.Second)
		if window.optimizeRuns() {
			t.Fatal("it does not rest")
		}
	})
}

// On a hosted device that nobody follows nothing of Optimize runs. Its status
// is right all the same, and a tap starts a run.
func TestOptimizeRestsOnAHostedDevice(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, true, true)
		device := window.device
		requireRest := func(what string) {
			t.Helper()
			if window.optimizeRuns() {
				t.Fatalf("%s it does not rest", what)
			}
			if status := device.GetOptimizeStatus(); !status.Supported || status.State != OptimizeStateReady || !status.CanTap {
				t.Fatalf("%s the status is %+v", what, status)
			}
			if window.optimizeRuns() {
				t.Fatalf("%s reading the status started it", what)
			}
		}
		requireRest("with nobody there")
		time.Sleep(2 * time.Minute)
		if !device.GetWindowStatus().Filled {
			t.Fatal("the window is not full")
		}
		requireRest("later")

		// who comes this late gets no run by itself
		listener := &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)}
		sub := device.AddOptimizeStatusChangeListener(listener)
		if !window.optimizeRuns() {
			t.Fatal("nothing follows the window for the listener")
		}
		time.Sleep(time.Minute)
		sub.Close()
		for 0 < len(listener.statuses) {
			if status := <-listener.statuses; status.State != OptimizeStateReady {
				t.Fatalf("a run by itself: %+v", status)
			}
		}
		time.Sleep(time.Second)
		requireRest("after the listener")

		device.Optimize()
		status := device.GetOptimizeStatus()
		for range 4 * 180 {
			if status = device.GetOptimizeStatus(); status.State == OptimizeStateDone {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if status.Result != OptimizeResultRemoved || status.RemovedCount != 1 || status.Automatic {
			t.Fatalf("a tap with no listener ended as %+v", status)
		}
		time.Sleep(10 * time.Second)
		requireRest("after the run")
	})
}

// Somebody follows a hosted device whose window has just formed: it gets its
// run by itself.
func TestOptimizeRunsByItselfOnAFollowedHostedDevice(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, true, true)
		listener := &testingOptimizeStatusListener{statuses: make(chan OptimizeStatus, 1024)}
		sub := window.device.AddOptimizeStatusChangeListener(listener)
		defer sub.Close()
		statuses := listener.follow(t, OptimizeStateDone)
		if done := statuses[len(statuses)-1]; done.Result != OptimizeResultRemoved || done.RemovedCount != 1 || !done.Automatic {
			t.Fatalf("ended with %+v of %+v", done, statuses)
		}
	})
}

// The person opens a call or a download over the slowest provider. The run
// that starts by itself leaves it alone: the provider counts as removed and
// takes nothing new, and stays while the connection carries data.
func TestOptimizeByItselfCutsNoConnection(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		window := newTestingOptimizeWindow(t, network, false, false)
		answers := make(chan struct{}, 1024)
		receiveSub := window.device.AddReceivePacket(testingOptimizeReceivePacket(func() { answers <- struct{}{} }))
		defer receiveSub.Close()
		exchange := func() {
			t.Helper()
			if !window.send() {
				t.Fatal("the device did not take the packet")
			}
			select {
			case <-answers:
			case <-time.After(5 * time.Second):
				t.Fatal("no answer over the connection")
			}
		}
		exchange()
		slow := testingOptimizeExitOfConnection(t, window)
		window.device.SetAutomaticOptimize(true)

		var end OptimizeStatus
		for range 5 * 120 {
			exchange()
			time.Sleep(200 * time.Millisecond)
			if end = *window.device.GetOptimizeStatus(); end.State == OptimizeStateDone {
				break
			}
		}
		if end.Result != OptimizeResultRemoved || end.RemovedCount != 1 || !end.Automatic {
			t.Fatalf("after two minutes %+v", end)
		}
		for i := range 120 {
			exchange()
			time.Sleep(time.Second)
			if exit := window.exit(t, slow); exit == nil || !exit.Retiring || exit.FlowCount != 1 {
				t.Fatalf("after %d s the exit is %+v", i, exit)
			}
		}
		window.waitExits(t, "beside the connection", window.spare)

		// the person can still remove it at once
		window.device.RemoveConnectedProvider(newId(slow))
		time.Sleep(time.Second)
		if window.exit(t, slow) != nil {
			t.Fatal("the removed provider stayed")
		}
	})
}

// The provider the open connection is on, made the slow one before the first
// test.
func testingOptimizeExitOfConnection(t *testing.T, window *testingOptimizeWindow) connect.Id {
	t.Helper()
	multi, _ := window.device.multiClient()
	for _, exit := range multi.Exits() {
		if 0 < exit.FlowCount {
			window.setSlow(exit.ProviderClientId)
			return exit.ProviderClientId
		}
	}
	t.Fatal("the connection is on no exit")
	return connect.Id{}
}

type testingOptimizeReceivePacket func()

func (self testingOptimizeReceivePacket) ReceivePacket(ipVersion int, ipProtocol int, packet []byte) {
	self()
}
