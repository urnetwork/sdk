package sdk

// UpdateNetworkSpace is what each app calls at launch to refresh its bundled
// space, on the thread that starts the app. Play Android vitals (28 days to
// 12-01) had the Android main thread inside NetworkSpaceManager.updateNetworkSpace
// in Application.onCreate when the system declared it not responding. The
// space the update replaces joins its network workers and its local-state
// writes as it closes, so that close is the manager's work, not the caller's:
// the caller gets the replacement as soon as it is published, and the
// manager's own Close still joins every replaced space before it returns.

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func TestNetworkSpaceManagerUpdateReturnsBeforeTheReplacedSpaceCloses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	closeEntered := make(chan struct{})
	closeRelease := make(chan struct{})
	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			close(closeRelease)
		})
	}
	t.Cleanup(release)

	settings := connect.DefaultClientStrategySettings()
	settings.EnableResilient = false
	settings.ConnectSettings.DialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			connection, err := (&net.Dialer{}).DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return &networkSpaceBlockingCloseConn{
				Conn:         connection,
				closeEntered: closeEntered,
				closeRelease: closeRelease,
			}, nil
		},
	}
	previous := NewNetworkSpaceWithUrls(
		context.Background(),
		server.URL,
		"ws://unused.invalid",
		settings,
	)
	key := NetworkSpaceKey{HostName: "replaced.test", EnvName: "test"}
	previous.key = key
	previous.values.ApiUrl = server.URL
	previous.values.PlatformUrl = "ws://unused.invalid"
	request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	// a pooled connection, which the replaced space's close releases at the barrier
	if _, err := previous.clientStrategy.HttpParallel(request); err != nil {
		t.Fatal(err)
	}

	manager := NewNetworkSpaceManagerNoStorage()
	manager.stateLock.Lock()
	manager.networkSpaces[key] = previous
	manager.stateLock.Unlock()

	updateResult := make(chan *NetworkSpace, 1)
	go func() {
		updateResult <- manager.UpdateNetworkSpaceValues(&key, &NetworkSpaceValues{
			ApiUrl:      server.URL,
			PlatformUrl: "ws://unused.invalid",
		})
	}()
	select {
	case <-closeEntered:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the replaced space never started to close")
	}

	// the replaced space's close is held at the barrier: the update has returned
	select {
	case replacement := <-updateResult:
		if replacement == nil || replacement == previous {
			t.Fatalf("update returned %p, previous %p", replacement, previous)
		}
		if current := manager.GetNetworkSpace(&key); current != replacement {
			t.Fatalf("manager holds %p, want the replacement %p", current, replacement)
		}
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("UpdateNetworkSpaceValues waited for the replaced space to close")
	}
	// nothing new starts in the replaced space once the update returns
	if previous.ctx.Err() == nil {
		t.Fatal("the replaced space was still running when the update returned")
	}

	// the manager's own close joins the replaced space
	managerClosed := make(chan struct{})
	go func() {
		defer close(managerClosed)
		manager.Close()
	}()
	select {
	case <-managerClosed:
		t.Fatal("the manager closed before the space it replaced")
	default:
	}
	release()
	select {
	case <-managerClosed:
	case <-time.After(hotGetterTestGuardTimeout):
		t.Fatal("the manager never closed")
	}
}
