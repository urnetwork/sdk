package sdk

// transport_connect_refusal_test.go -- the connect window over a real platform
// transport whose front refuses its dials (cellular-1210 §2.7). A transport
// that waits out the platform's refusal, a 429 with Retry-After or a refused
// key exchange, reads refused (connect transport_refusal_hold.go): the window
// reads no stall, and the level the apps draw as "Poor signal" stays 0. A
// transport on a silent link still stalls the window. Before, a 20 s
// Retry-After read as a 20 s connect stall.
//
// Each test runs the transport on a synctest clock against an in-memory front,
// and reads the level as the device's reader does, once a second.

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

// A front's h1 that answers each upgrade request with answer half a second
// after it, as a front at its limit refuses one, or that never answers a dial
// when silent.
type testingRefusalFront struct {
	answer string
	silent bool

	workers sync.WaitGroup
}

func (self *testingRefusalFront) dial(ctx context.Context, _ string, _ string) (net.Conn, error) {
	if self.silent {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	client, peer := net.Pipe()
	self.workers.Add(1)
	go func() {
		defer self.workers.Done()
		defer peer.Close()
		request, err := http.ReadRequest(bufio.NewReader(peer))
		if err != nil {
			return
		}
		request.Body.Close()
		time.Sleep(500 * time.Millisecond)
		peer.Write([]byte(self.answer))
	}()
	return client, nil
}

// A window transport, h1 alone, whose dials reach the front.
func newTestingRefusalTransport(ctx context.Context, front *testingRefusalFront) *connect.PlatformTransport {
	strategySettings := connect.DefaultClientStrategySettings()
	strategySettings.Log = connect.NewNoopLogger()
	strategySettings.ConnectSettings.Log = connect.NewNoopLogger()
	strategySettings.ConnectSettings.DialContextSettings = &connect.DialContextSettings{
		DialContext: front.dial,
	}
	strategy := connect.NewClientStrategy(ctx, strategySettings)
	settings := connect.DefaultPlatformTransportSettings()
	settings.Log = connect.NewNoopLogger()
	// the front speaks WebSocket alone
	settings.EnableH1Plus = false
	return connect.NewPlatformTransportWithTargetMode(
		ctx,
		strategy,
		connect.NewRouteManager(ctx, "refusal test"),
		"ws://platform.test",
		&connect.ClientAuth{ByJwt: "testing", InstanceId: connect.NewId(), AppVersion: "testing"},
		connect.TransportModeH1,
		settings,
	)
}

// A front at its limit, a front that refuses the key exchange, and a silent
// link, each for 40 s: the worst level the window reads.
func TestTransportConnectRefusedTransportRaisesNoStall(t *testing.T) {
	connect.MessagePoolReturn(connect.MessagePoolGet(1))
	for _, c := range []struct {
		name  string
		front *testingRefusalFront
		worst float64
	}{
		{
			name: "429 Retry-After 20 s",
			front: &testingRefusalFront{
				answer: "HTTP/1.1 429 Too Many Requests\r\nRetry-After: 20\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
			},
			worst: 0,
		},
		{
			name: "refused key exchange",
			front: &testingRefusalFront{
				answer: fmt.Sprintf("HTTP/1.1 426 Upgrade Required\r\n%s: %d\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", connect.HeaderCloseCode, connect.KeyExchangeCloseCode),
			},
			worst: 0,
		},
		{
			name:  "silent link",
			front: &testingRefusalFront{silent: true},
			worst: 1,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				connectWindow, delayWindow := testTransportConnectWindows()
				transport := newTestingRefusalTransport(ctx, c.front)
				connectWindow.track(1, transport)

				worst := 0.0
				for range 40 {
					time.Sleep(time.Second)
					worst = max(worst, testTransportConnectLevel(testTransportConnectRead(connectWindow, delayWindow, time.Now())))
				}
				if worst != c.worst {
					t.Errorf("the worst level was %v, want %v (the transport reads %s)", worst, c.worst, transport.State())
				}

				connectWindow.close()
				connectWindow.wait()
				joinCtx, joinCancel := context.WithTimeout(context.Background(), time.Minute)
				defer joinCancel()
				if err := transport.CloseAndWait(joinCtx); err != nil {
					t.Errorf("the transport did not close: %v", err)
				}
				cancel()
				time.Sleep(time.Minute)
				synctest.Wait()
				c.front.workers.Wait()
			})
		})
	}
}
