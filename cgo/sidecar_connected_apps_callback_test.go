package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"unsafe"

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/cgo/abitest"
)

type testConnectedAppsCallbackSub func()

func (self testConnectedAppsCallbackSub) Close() {
	self()
}

// Raw handle release retires a listener while keeping its in-flight capture alive.
func TestSidecarConnectedAppsCallbackReleasesAfterRawClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, allowReturn, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
		resume := sync.OnceFunc(func() { close(allowReturn) })
		var calls, released atomic.Int32
		callback := &sidecarConnectedAppsCallback{
			changed: func() {
				if calls.Add(1) == 1 {
					close(entered)
					<-allowReturn
				}
			},
			release: func() { released.Add(1) },
		}
		handle := newHandle(&sidecarConnectedAppsCallbackSub{
			Sub: testConnectedAppsCallbackSub(callback.ConnectedAppsListenerDetached),
		})
		defer handleRelease(handle)
		defer resume()
		go callback.OnConnectedAppsChanged()
		<-entered
		go func() {
			if !handleRelease(handle) {
				t.Error("the raw subscription did not resolve")
			}
			close(closed)
		}()
		synctest.Wait()
		select {
		case <-closed:
		default:
			t.Fatal("the raw close joined the admitted callback")
		}
		callback.OnConnectedAppsChanged()
		if calls.Load() != 1 || released.Load() != 0 {
			t.Fatalf("held callback saw %d calls and %d releases", calls.Load(), released.Load())
		}
		resume()
		synctest.Wait()
		if released.Load() != 1 {
			t.Errorf("the capture was released %d times", released.Load())
		}
	})
}

// The normal C subscription close can run inside the callback, with raw release following it.
func TestSidecarConnectedAppsCallbackCanCloseItself(t *testing.T) {
	var released int
	callback := &sidecarConnectedAppsCallback{release: func() { released++ }}
	handle := newHandle(&sidecarConnectedAppsCallbackSub{
		Sub: testConnectedAppsCallbackSub(callback.ConnectedAppsListenerDetached),
	})
	defer handleRelease(handle)
	callback.changed = func() {
		socketABICall(urnet_sub_close, handle)
		handleRelease(handle)
		if released != 0 {
			t.Error("the capture was released inside its callback")
		}
	}
	callback.OnConnectedAppsChanged()
	callback.OnConnectedAppsChanged()
	if released != 1 {
		t.Errorf("the capture was released %d times", released)
	}
}

// The dispatcher owns rejected registrations. A real unenrolled local Sidecar
// retires a valid registration without waiting for its callback.
func TestSidecarConnectedAppsCallbackFollowsLocalSidecar(t *testing.T) {
	var refused atomic.Int32
	if handle := addSidecarConnectedAppsListener(0, func() {
		t.Error("an invalid controller invoked its callback")
	}, func() { refused.Add(1) }); handle != 0 || refused.Load() != 1 {
		t.Fatalf("invalid controller returned %d after %d releases", handle, refused.Load())
	}

	// The local Sidecar derives its service hosts from the API's host label.
	space := sdk.NewNetworkSpaceWithUrls(
		t.Context(), "https://api.sdktest.example", "wss://connect.sdktest.example", testingOfflineClientStrategySettings(),
	)
	t.Cleanup(space.Close)
	if err := space.GetApi().CloseAndWait(t.Context()); err != nil {
		t.Fatal(err)
	}
	store := abitest.NewSidecarKeyStore()
	t.Cleanup(store.Free)
	keyStore := testingAbiAdapter(t, &cAdapterSidecarKeyStore{}, store.UserData(), map[string]unsafe.Pointer{
		"cbPutSecret":    store.PutSecretFunction(),
		"cbGetSecret":    store.GetSecretFunction(),
		"cbDeleteSecret": store.DeleteSecretFunction(),
	})
	settings := sdk.DefaultSidecarSettings()
	settings.StateDir = t.TempDir()
	local, err := sdk.NewSidecarLocal(space, keyStore, nil, settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testingSidecarAbiTimeout)
		defer cancel()
		if err := local.CloseAndWait(ctx); err != nil {
			t.Errorf("closing the fixture: %v", err)
		}
	})
	apps := local.ConnectedApps()
	if apps == nil {
		t.Fatal("missing Connected apps controller")
	}
	controllerHandle := newHandle(apps)
	defer handleRelease(controllerHandle)
	nilListener := addSidecarConnectedAppsListener(controllerHandle, nil, func() { refused.Add(1) })
	if !handleRelease(nilListener) || refused.Load() != 2 {
		t.Fatalf("nil listener returned %d with %d total releases", nilListener, refused.Load())
	}

	entered, allowReturn, closed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	released := make(chan struct{})
	resume := sync.OnceFunc(func() { close(allowReturn) })
	var calls, releaseCount atomic.Int32
	sub := addSidecarConnectedAppsListener(controllerHandle, func() {
		if calls.Add(1) == 1 {
			close(entered)
			<-allowReturn
		}
	}, func() {
		if releaseCount.Add(1) == 1 {
			close(released)
		}
	})
	defer handleRelease(sub)
	defer resume()
	if sub == 0 {
		t.Fatal("the local controller returned no subscription")
	}
	ctx, cancel := context.WithTimeout(t.Context(), testingSidecarAbiTimeout)
	defer cancel()
	await := func(ch <-chan struct{}, operation string) {
		t.Helper()
		select {
		case <-ch:
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", operation)
		}
	}
	apps.SetApi(space.GetApi())
	await(entered, "the admitted callback")
	go func() {
		local.Close()
		close(closed)
	}()
	await(closed, "the local Sidecar to close")
	if releaseCount.Load() != 0 {
		t.Fatal("the controller released a capture before its callback returned")
	}
	resume()
	await(released, "native capture retirement")
	socketABICall(urnet_sub_close, sub)
	if !handleRelease(sub) || releaseCount.Load() != 1 || calls.Load() != 1 {
		t.Errorf("the closed controller had %d calls and %d releases", calls.Load(), releaseCount.Load())
	}
	closedListener := addSidecarConnectedAppsListener(controllerHandle, func() {
		t.Error("the closed controller invoked a new callback")
	}, func() { refused.Add(1) })
	if !handleRelease(closedListener) || refused.Load() != 3 {
		t.Errorf("closed controller returned %d with %d total rejected releases", closedListener, refused.Load())
	}
}
