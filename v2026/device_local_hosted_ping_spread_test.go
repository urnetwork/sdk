// A hosted device's host runs the window transports of many devices, and
// connect pings each transport on the wall-clock ping boundaries unless its
// settings spread the pings (connect PlatformTransportSettings.PingJitter).
// The hosted devices kept that default, so a proxy host sent the pings of all
// its transports in the same instant of every ping interval. Through the real
// device constructor, the settings its window generator gives each window
// transport, and real connect transports that ping synthetic platform peers
// over pipes in a synctest bubble:
//
//   - a hosted device's window transports ping at offsets spread over the
//     whole ping interval;
//   - an app's window transports keep every ping on a wall-clock boundary,
//     where it shares a phone's radio wakeups.
package sdk

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The transports each test runs. Each hosted transport draws its offset
// uniformly over the ping interval, so the spread bounds below fail by chance
// with a probability below 1e-10.
const testingPingSpreadTransportCount = 60

// Reads through the buffered request reader first: it may hold bytes past the
// upgrade request.
type testingPingSpreadPeerConn struct {
	net.Conn
	reader *bufio.Reader
}

func (self *testingPingSpreadPeerConn) Read(b []byte) (int, error) {
	if 0 < self.reader.Buffered() {
		return self.reader.Read(b)
	}
	return self.Conn.Read(b)
}

// The phase of each transport's first ping in the ping interval: how far past
// a wall-clock ping boundary it went out. Each transport is built from
// windowPlatformTransportSettings and connects at the start of a synctest
// bubble to its own synthetic h1+ platform peer, which records when each ping,
// an empty message, arrives. The device's shared owners from outside the
// bubble, its carrier budget, statistics and move decline, are replaced by
// the bubble's own, since no ping reads them.
func testingWindowTransportFirstPingPhases(t *testing.T, device *DeviceLocal) (pingTimeout time.Duration, phases []time.Duration) {
	t.Helper()
	// the message pool is lazy and process wide: prime it outside the bubble
	connect.MessagePoolReturn(connect.MessagePoolGet(1))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var stateLock sync.Mutex
		firstPings := map[int]time.Time{}
		peerErrors := make(chan error, testingPingSpreadTransportCount)
		var peers sync.WaitGroup
		var transports []*connect.PlatformTransport
		var strategies []*connect.ClientStrategy
		var conns []net.Conn

		for i := range testingPingSpreadTransportCount {
			client, peer := net.Pipe()
			conns = append(conns, client, peer)
			peers.Add(1)
			go func() {
				defer peers.Done()
				defer peer.Close()
				reader := bufio.NewReader(peer)
				request, err := http.ReadRequest(reader)
				if err != nil {
					peerErrors <- err
					return
				}
				if upgrade := request.Header.Get("Upgrade"); upgrade != connect.H1FramerProtocol {
					peerErrors <- fmt.Errorf("transport %d asked for the %q upgrade, want h1+", i, upgrade)
					return
				}
				if _, err := fmt.Fprintf(peer, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: %s\r\n\r\n", connect.H1FramerProtocol); err != nil {
					peerErrors <- err
					return
				}
				framed, err := connect.NewFramedMessageConn(&testingPingSpreadPeerConn{Conn: peer, reader: reader}, connect.H1FramerProtocol, 65535, nil)
				if err != nil {
					peerErrors <- err
					return
				}
				for {
					_, message, err := framed.ReadMessage()
					if err != nil {
						return
					}
					if len(message) == 0 {
						func() {
							stateLock.Lock()
							defer stateLock.Unlock()
							if _, ok := firstPings[i]; !ok {
								firstPings[i] = time.Now()
							}
						}()
					}
				}
			}()

			strategySettings := connect.DefaultClientStrategySettings()
			strategySettings.Log = connect.NewNoopLogger()
			strategySettings.EnableNormal = true
			strategySettings.EnableResilient = false
			strategySettings.ParallelBlockSize = 1
			strategySettings.ExpandExtenderProfileCount = 0
			strategySettings.ExtenderConfigs = nil
			strategySettings.DnsTlds = nil
			strategySettings.InternalDohDomains = nil
			strategySettings.MinNextConnectDelay = 0
			strategySettings.MaxNextConnectDelay = 0
			var dialLock sync.Mutex
			dialed := false
			strategySettings.DialContextSettings = &connect.DialContextSettings{
				DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
					first := func() bool {
						dialLock.Lock()
						defer dialLock.Unlock()
						first := !dialed
						dialed = true
						return first
					}()
					if first {
						return client, nil
					}
					<-ctx.Done()
					return nil, ctx.Err()
				},
			}
			strategy := connect.NewClientStrategy(ctx, strategySettings)
			strategies = append(strategies, strategy)

			settings := device.windowPlatformTransportSettings()
			pingTimeout = settings.PingTimeout
			settings.Log = connect.NewNoopLogger()
			settings.PlatformTransportBudget = connect.DefaultPlatformTransportBudget()
			settings.ReceiveStats = nil
			settings.H1ConnectionStats = nil
			settings.MoveDecline = nil
			routes := connect.NewRouteManagerWithLogger(ctx, fmt.Sprintf("ping-spread-%d", i), connect.NewNoopLogger())
			transports = append(transports, connect.NewPlatformTransportWithTargetMode(
				ctx,
				strategy,
				routes,
				"ws://ping-spread.example/endpoint",
				&connect.ClientAuth{ByJwt: "synthetic-test-token", InstanceId: connect.NewId()},
				connect.TransportModeH1,
				settings,
			))
		}

		// every transport pings within two ping intervals of connecting, and
		// none of the peers goes quiet long enough to end it
		time.Sleep(2 * pingTimeout)
		synctest.Wait()

		func() {
			stateLock.Lock()
			defer stateLock.Unlock()
			for i := range testingPingSpreadTransportCount {
				firstPing, ok := firstPings[i]
				if !ok {
					continue
				}
				phases = append(phases, time.Duration(firstPing.UnixNano()%int64(pingTimeout)))
			}
		}()

		cancel()
		for _, conn := range conns {
			conn.Close()
		}
		for _, strategy := range strategies {
			strategy.Close()
		}
		for _, transport := range transports {
			if err := transport.CloseAndWait(context.Background()); err != nil {
				t.Error(err)
			}
		}
		peers.Wait()
		close(peerErrors)
		for err := range peerErrors {
			t.Errorf("synthetic platform peer: %v", err)
		}
	})
	if len(phases) != testingPingSpreadTransportCount {
		t.Fatalf("%d of %d window transports pinged within two ping intervals", len(phases), testingPingSpreadTransportCount)
	}
	return
}

// A device with the hosted proxy's settings: the low-memory profile at its
// 32-MiB target, hosted, and no provider.
func testingHostedPingSpreadDevice(t *testing.T) *DeviceLocal {
	t.Helper()
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.MemoryTargetByteCount = 32 * 1024 * 1024
	settings.HostedIncompatible = true
	settings.AllowProvider = false
	settings.DisableLogging = true
	return newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), settings, false)
}

// Root cause: the hosted devices' window transports kept connect's default
// ping jitter of zero, so every transport of a proxy host pinged on the same
// wall-clock boundary. Each now pings at its own offset, spread over the whole
// ping interval.
func TestHostedDeviceWindowTransportsSpreadTheirPings(t *testing.T) {
	device := testingHostedPingSpreadDevice(t)
	for i := range 2 {
		settings := device.windowPlatformTransportSettings()
		if settings.PingTimeout <= 0 || settings.PingJitter != settings.PingTimeout {
			t.Errorf("hosted window transport %d: ping jitter %s, want its %s ping interval", i, settings.PingJitter, settings.PingTimeout)
		}
	}

	pingTimeout, phases := testingWindowTransportFirstPingPhases(t, device)
	// a fiftieth of the interval holds a fiftieth of the pings on average
	const slotCount = 50
	slotPingCounts := map[int]int{}
	minPhase := pingTimeout
	maxPhase := time.Duration(0)
	for _, phase := range phases {
		slotPingCounts[int(phase*slotCount/pingTimeout)] += 1
		minPhase = min(minPhase, phase)
		maxPhase = max(maxPhase, phase)
	}
	for slot, pingCount := range slotPingCounts {
		if len(phases) < 4*pingCount {
			t.Fatalf("%d of %d hosted window transports pinged in the %s at %s past the wall-clock ping boundary, want at most a quarter", pingCount, len(phases), pingTimeout/slotCount, time.Duration(slot)*pingTimeout/slotCount)
		}
	}
	if maxPhase-minPhase < pingTimeout/2 {
		t.Fatalf("the hosted window transports pinged within %s of the %s ping interval, want more than half of it", maxPhase-minPhase, pingTimeout)
	}
}

// An app's window transports keep every ping on a wall-clock boundary, where
// it shares a phone's radio wakeups.
func TestAppDeviceWindowTransportsPingOnTheWallClockBoundary(t *testing.T) {
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.MemoryTargetByteCount = 32 * 1024 * 1024
	settings.DisableLogging = true
	device := newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), settings, true)
	if jitter := device.windowPlatformTransportSettings().PingJitter; jitter != 0 {
		t.Fatalf("app window transport ping jitter %s, want none", jitter)
	}

	_, phases := testingWindowTransportFirstPingPhases(t, device)
	for i, phase := range phases {
		if phase != 0 {
			t.Fatalf("app window transport %d pinged %s past the wall-clock ping boundary, want on it", i, phase)
		}
	}
}

// Root cause: the exits of a hosted device's windows kept connect's default
// ping jitter of zero, so every idle exit of every proxy host pinged its
// provider on the same wall-clock boundary. Each now pings at its own offset,
// spread over the whole rest between its pings (connect
// TestJitteredExitsSpreadTheirPings).
func TestHostedDeviceWindowExitsSpreadTheirPings(t *testing.T) {
	hosted := DefaultLowMemoryDeviceLocalSettings()
	hosted.HostedIncompatible = true
	settings := connect.DefaultMultiClientSettings()
	applyDeviceLocalWindowClientSettings(settings, hosted)
	if settings.CPingRestTimeout <= 0 || settings.CPingJitter != settings.CPingRestTimeout {
		t.Fatalf("hosted window exits: ping jitter %s, want their %s rest", settings.CPingJitter, settings.CPingRestTimeout)
	}
	if want := connect.DefaultMultiClientSettings().CPingRestTimeout; settings.CPingRestTimeout != want {
		t.Fatalf("hosted window exits rest %s between pings, want connect's %s", settings.CPingRestTimeout, want)
	}
}

// The platforms whose apps build DeviceLocal windows. Declared here because
// this file is built for ios too; app_window_exit_timers_test.go, which reads
// it as well, is not.
var appWindowExitTimersTestPlatforms = []string{"ios", "android", "darwin", "windows", "linux"}

// The exits of an app's windows keep every ping on a wall-clock boundary, where
// it shares a phone's radio wakeups.
func TestAppDeviceWindowExitsPingOnTheWallClockBoundary(t *testing.T) {
	for _, platform := range appWindowExitTimersTestPlatforms {
		settings := connect.DefaultMultiClientSettings()
		applyDeviceLocalWindowClientSettings(settings, defaultDeviceLocalSettingsForPlatform(platform))
		if settings.CPingJitter != 0 {
			t.Errorf("%s window exits: ping jitter %s, want none", platform, settings.CPingJitter)
		}
	}
}
