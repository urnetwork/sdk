//go:build !ios_extension && !js && !sidecar_http

package main

import (
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/sdk"
)

type testHarnessWorkCallbackSub func()

func (self testHarnessWorkCallbackSub) Close() {
	self()
}

func TestSidecarHarnessWorkNativeCallbackFollowsClose(t *testing.T) {
	for _, raw := range []bool{false, true} {
		name := "explicit"
		if raw {
			name = "raw"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const snapshot = `{"revision":1,"work":{"goal":"Fixture only"}}`
				entered := make(chan string, 1)
				resume, stop := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(resume) })
				stopped := sync.OnceFunc(func() { close(stop) })
				var releases int
				sub, err := registerSidecarHarnessWorkCallback(
					func(listener sdk.SidecarHarnessWorkListener) (sdk.Sub, error) {
						observer := listener.(*sidecarHarnessWorkCallback)
						go func() {
							listener.OnWorkState(snapshot)
							<-stop
							observer.HarnessWorkListenerDetached()
						}()
						return testHarnessWorkCallbackSub(stopped), nil
					},
					func(state string) {
						entered <- state
						<-resume
					},
					func() { releases++ },
				)
				if err != nil || sub == 0 {
					t.Fatalf("registration returned %d and %v", sub, err)
				}
				defer handleRelease(sub)
				defer unblock()
				if state := <-entered; state != snapshot {
					t.Fatal("the listener received different Work JSON")
				}
				closed := make(chan struct{})
				go func() {
					if raw {
						if !socketABICall(urnet_release, sub)[0].Bool() {
							t.Error("raw release could not resolve the Work subscription")
						}
					} else {
						socketABICall(urnet_sub_close, sub)
					}
					close(closed)
				}()
				synctest.Wait()
				select {
				case <-closed:
				default:
					t.Fatal("closing the subscription joined its callback")
				}
				select {
				case <-stop:
				default:
					t.Fatal("closing the subscription did not stop the worker")
				}
				if releases != 0 {
					t.Fatal("the capture was released before callback return")
				}
				unblock()
				synctest.Wait()
				if !raw && !socketABICall(urnet_release, sub)[0].Bool() {
					t.Fatal("explicit close removed the raw handle")
				}
				if socketABICall(urnet_release, sub)[0].Bool() || releases != 1 {
					t.Fatalf("the retired subscription saw %d capture releases", releases)
				}
			})
		})
	}
}

func TestSidecarHarnessWorkNativeCallbackCanReleaseItself(t *testing.T) {
	var releases, closes int
	var listener *sidecarHarnessWorkCallback
	var handle uint64
	handle, err := registerSidecarHarnessWorkCallback(
		func(value sdk.SidecarHarnessWorkListener) (sdk.Sub, error) {
			listener = value.(*sidecarHarnessWorkCallback)
			return testHarnessWorkCallbackSub(sync.OnceFunc(func() { closes++ })), nil
		},
		func(string) {
			socketABICall(urnet_sub_close, handle)
			if !socketABICall(urnet_release, handle)[0].Bool() {
				t.Error("a callback could not release its own raw handle")
			}
			if closes != 1 || releases != 0 {
				t.Errorf("inside its callback the subscription saw %d closes and %d releases", closes, releases)
			}
		},
		func() { releases++ },
	)
	if err != nil || handle == 0 {
		t.Fatalf("registration returned %d and %v", handle, err)
	}
	defer handleRelease(handle)
	listener.OnWorkState(`{"revision":0,"work":null}`)
	listener.HarnessWorkListenerDetached()
	listener.HarnessWorkListenerDetached()
	if closes != 1 || releases != 1 {
		t.Fatalf("the retired subscription saw %d closes and %d releases", closes, releases)
	}
}

func TestSidecarHarnessWorkNativeCallbackReleasesRefusedRegistrations(t *testing.T) {
	var releases int
	release := func() { releases++ }
	onState := func(string) { t.Error("a refused registration invoked its listener") }
	handleCountBefore := handleCount()
	if sub, err := addSidecarHarnessWorkListener(0, onState, release); sub != 0 || err != nil || releases != 1 {
		t.Fatalf("a zero Work handle returned %d and %v after %d releases", sub, err, releases)
	}

	refused := errors.New("fixture refused the Work subscription")
	sub, err := registerSidecarHarnessWorkCallback(
		func(listener sdk.SidecarHarnessWorkListener) (sdk.Sub, error) {
			if listener == nil {
				t.Error("a provided callback did not reach registration")
			}
			return nil, refused
		},
		onState, release,
	)
	if sub != 0 || !errors.Is(err, refused) || releases != 2 {
		t.Fatalf("refused registration returned %d and %v after %d releases", sub, err, releases)
	}
	sub, err = registerSidecarHarnessWorkCallback(
		func(listener sdk.SidecarHarnessWorkListener) (sdk.Sub, error) {
			if listener != nil {
				t.Error("an empty callback reached the SDK as a listener")
			}
			return nil, refused
		},
		nil, release,
	)
	if sub != 0 || !errors.Is(err, refused) || releases != 3 || handleCount() != handleCountBefore {
		t.Fatalf("empty listener returned %d and %v after %d releases", sub, err, releases)
	}
}
