//go:build !ios_extension && !js

package sdk

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The steps come one after another, at the time a step asked for or when notified, and
// none after the end.
func TestViewSteps(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	monitor := connect.NewMonitor()
	started, ended := make(chan int), make(chan struct{})
	steps := 0
	go func() {
		defer close(ended)
		runViewSteps(ctx, monitor, time.Now, func() time.Time {
			steps += 1
			started <- steps
			switch steps {
			case 1:
				// due already, so the next comes at once
				return time.Now().Add(-time.Hour)
			case 2:
				return time.Now().Add(time.Millisecond)
			}
			// nothing until it's notified
			return time.Time{}
		})
	}()
	for want := 1; want <= 3; want += 1 {
		if step := <-started; step != want {
			t.Fatalf("step %d, want %d", step, want)
		}
	}
	// a notification during a step, or right after, isn't lost
	monitor.NotifyAll()
	if step := <-started; step != 4 {
		t.Fatalf("step %d", step)
	}
	cancel()
	<-ended
}

// A listener gets the newest state once, however many changes came meanwhile.
func TestViewPublishesTheNewest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	monitor := connect.NewMonitor()
	var version uint64
	delivered := []uint64{}
	take := func() (uint64, uint64) { return version, version }
	version = 1
	runViewPublish(ctx, monitor, take, func(snapshot uint64) {
		delivered = append(delivered, snapshot)
		if len(delivered) == 1 {
			// three changes while this one is delivered
			version = 4
			monitor.NotifyAll()
			return
		}
		cancel()
	})
	if len(delivered) != 2 || delivered[0] != 1 || delivered[1] != 4 {
		t.Fatalf("delivered %v", delivered)
	}
}

// Both controllers as an app makes them: on its network space, with its session, and
// closed with its device.
func TestTop200AndConvertViewControllersOnADevice(t *testing.T) {
	asked := make(chan string, 100)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case asked <- r.URL.Path:
		default:
		}
		if r.URL.Path != "/sn/fleet/claim" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"binding_open":false,"current_epoch":7}`)
	}))
	defer server.Close()
	space, localState := testingLogoutCauseSpace(t, server.URL)
	instanceId := NewId()
	networkJwt, clientJwt := testingLogoutCauseLogin(t, localState, instanceId)
	space.GetApi().SetByJwt(networkJwt)
	clientId, err := connect.ParseId(credentialTestClientId)
	if err != nil {
		t.Fatal(err)
	}
	device := testingLogoutCauseDeviceLocal(t, space, clientJwt, instanceId, clientId)

	changed := connect.NewMonitor()
	await := func(name string, reached func() bool) {
		t.Helper()
		deadline := time.After(30 * time.Second)
		for {
			notify := changed.NotifyChannel()
			if reached() {
				return
			}
			select {
			case <-notify:
			case <-deadline:
				t.Fatal(name)
			}
		}
	}

	claim := NewSnFleetClaimViewController(device, &testingFleetClaimStore{})
	defer claim.Close()
	claim.AddListener(testingFleetViewListener(func(*SnFleetClaimSnapshot) { changed.NotifyAll() }))
	claim.SetScreenVisible(true)
	await("the claim never read its state", func() bool {
		snapshot := claim.GetSnapshot()
		return snapshot.Screen == SnFleetClaimScreenClosed && snapshot.CurrentEpoch == 7
	})
	found := false
	for !found {
		select {
		case path := <-asked:
			found = path == "/sn/fleet/claim"
		default:
			t.Fatal("the claim's state came from nowhere")
		}
	}

	convert := NewBittensorConvertViewController(device, newTestingLocalKeyStore(&testingLocalKeyLog{}))
	defer convert.Close()
	convert.AddListener(testingConvertListener(func(*BittensorConvertSnapshot) { changed.NotifyAll() }))
	await("the convert screen never opened", func() bool {
		return convert.GetSnapshot().Screen == BittensorConvertScreenNoKey
	})

	// one the app closed itself, and two that close with the device
	closed := NewBittensorConvertViewControllerForNetworkSpace(space, nil)
	closed.Close()
	device.Close()
	for name, ctx := range map[string]context.Context{"the claim": claim.ctx, "the conversion": convert.ctx, "its own": closed.ctx} {
		if ctx.Err() == nil {
			t.Errorf("%s goes on without its device", name)
		}
	}
	// closing again is fine
	claim.Close()
	convert.Close()
}
