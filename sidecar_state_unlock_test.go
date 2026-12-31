//go:build sidecar_testhooks && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// An unlock's answer and the state that is read at it: a phone opened with no network said "locked" though its unlock had
// succeeded (START-1), and the app shows that as keys that can't be opened.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// Holds the core's run loop where it has read the identity from an opened keychain and has not left Locked yet.
type testHeldIdentityComponent struct {
	reached  chan struct{}
	released chan struct{}
}

func (self *testHeldIdentityComponent) Name() string {
	return "held-identity"
}

func (self *testHeldIdentityComponent) Attach(env *sidecar.SidecarEnv) error {
	return nil
}

func (self *testHeldIdentityComponent) Close() {}

func (self *testHeldIdentityComponent) Identified() {
	close(self.reached)
	<-self.released
}

// An unlock, as an app asks for it and as the app host does, answers once the state it brought can be read.
func TestAnUnlockAnswersOnceTheStateHasLeftLocked(t *testing.T) {
	type answer struct {
		result *SidecarResult
		err    error
		// as the answer came
		state string
	}
	for _, c := range []struct {
		name   string
		unlock func(local *Sidecar, answer func(*SidecarResult, error))
		value  string
	}{
		{name: "an app", value: "offline", unlock: func(local *Sidecar, answer func(*SidecarResult, error)) {
			local.Unlock("", connect.NewApiCallback[*SidecarResult](answer))
		}},
		{name: "the app host", unlock: func(local *Sidecar, answer func(*SidecarResult, error)) {
			(&sidecarAppLocal{owner: local}).unlock(answer)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
			defer cancel()
			reach := func(what string, reached <-chan struct{}) {
				t.Helper()
				select {
				case <-reached:
				case <-ctx.Done():
					t.Fatalf("never reached: %s", what)
				}
			}
			world := newTestSidecarWorld(t)
			world.close(t, world.enrolled(t, nil))

			// opened again with no network, while the phone's key store is still locked
			world.keyStore.setMode(testKeyStoreLocked)
			local := world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
				adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
					settings.ApiUrl, settings.PlatformUrl = "https://127.0.0.1:1", "wss://127.0.0.1:1"
				},
				hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
			})
			held := &testHeldIdentityComponent{reached: make(chan struct{}), released: make(chan struct{})}
			var once sync.Once
			release := func() { once.Do(func() { close(held.released) }) }
			// before the close, which waits for the run loop
			t.Cleanup(release)
			if _, err := local.Core().AddComponent(held); err != nil {
				t.Fatal(err)
			}

			waits := make(chan struct{}, 1)
			sidecar.SetTestHooks(&sidecar.TestHooks{Barrier: func(name string, key string) {
				if name == "sidecar.await_unlocked.wait" {
					select {
					case waits <- struct{}{}:
					default:
					}
				}
			}})
			t.Cleanup(func() { sidecar.SetTestHooks(nil) })

			world.keyStore.setMode(testKeyStoreWorking)
			answers := make(chan answer, 1)
			c.unlock(local, func(result *SidecarResult, err error) {
				answers <- answer{result: result, err: err, state: local.GetState()}
			})
			reach("the identity of the opened keychain", held.reached)
			if state := local.GetState(); state != "locked" || local.Core().Identity() == nil {
				t.Fatalf("the run loop is not held between the identity and the state: %s", state)
			}
			select {
			case got := <-answers:
				t.Fatalf("the unlock answered %+v, %v while the app says %q", got.result, got.err, got.state)
			case <-waits:
			case <-ctx.Done():
				t.Fatal("the unlock neither answers nor waits")
			}
			release()
			select {
			case got := <-answers:
				if got.err != nil || got.result == nil || !got.result.Ok || got.result.Value != c.value || got.state != "offline" {
					t.Fatalf("the unlock answered %+v, %v while the app says %q", got.result, got.err, got.state)
				}
			case <-time.After(testSidecarTimeout):
				t.Fatal("the unlock never answered")
			}
		})
	}
}
