//go:build sidecar_testhooks && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The moment between an opened keychain and the state it brings, in which the core still says that it is locked: a phone
// opened with no network said "locked" though its unlock had succeeded (START-1), which the app shows as keys that can't be
// opened, and a push that woke the app then told nobody of what waited.

import (
	"context"
	"encoding/json"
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

// Runs begun in the first read of its core that the host makes.
type testFirstReadRole struct {
	*testAppLocalRole
	first sync.Once
	begun func()
}

func (self *testFirstReadRole) core() sidecarAppCore {
	self.first.Do(self.begun)
	return self.testAppLocalRole.core()
}

// A push wakes the closed app, whose Sidecar opens by the phone's key store: the wake goes on though the host reads the core
// before the run loop has left Locked.
func TestAWakeIsNotEndedAsLockedWhileTheKeychainIsRead(t *testing.T) {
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
	enrolled := world.enrolled(t, nil)
	var enrollment sidecar.SidecarEnrollment
	if err := json.Unmarshal([]byte(enrolled.GetEnrollment()), &enrollment); err != nil {
		t.Fatal(err)
	}
	networkId := enrolled.Core().NetworkId()
	world.close(t, enrolled)
	device := &testAppDevice{networkId: networkId.String(), memberId: enrollment.MemberId, clientId: enrollment.ParentClientId}

	// opened before the key store answers, so that the run loop is held from the first pass over an open keychain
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
	if _, err := local.Core().AddComponent(held); err != nil {
		t.Fatal(err)
	}
	world.keyStore.setMode(testKeyStoreWorking)
	if err := local.Core().Unlock(nil); err != nil {
		t.Fatal(err)
	}
	reach("the identity of the opened keychain", held.reached)
	if status := local.Core().Status(); status.State != sidecar.SidecarStateLocked || local.Core().Identity() == nil {
		t.Fatalf("the run loop is not held between the identity and the state: %+v", status)
	}

	phone := newSidecarAppPhone(&SidecarAppHostSettings{StateRoot: t.TempDir()}, nil, nil)
	phone.setEnrolledUnder(sidecar.SidecarInstanceForMember(testAppId(device.networkId), testAppId(device.memberId)), device.clientId)
	platform := &testAppLocalPlatform{testAppPlatform: &testAppPlatform{phone: phone}}
	host := &testAppHost{SidecarAppHost: newSidecarAppHost(DefaultSidecarAppHostSettings(), platform), t: t, platform: platform.testAppPlatform}
	var session *sidecarAppSession
	begun := make(chan struct{})
	platform.openLocal = func(instance string, kindId string) (sidecarAppRole, error) {
		return &testFirstReadRole{testAppLocalRole: &testAppLocalRole{sidecarAppLocal: &sidecarAppLocal{owner: local}}, begun: func() {
			host.stateLock.Lock()
			defer host.stateLock.Unlock()
			session = host.session
			close(begun)
		}}, nil
	}
	// before the closes, which wait for the run loop
	t.Cleanup(func() {
		release()
		host.Close()
	})
	host.setShell(&testAppShell{open: true})
	host.SetDevice(device)
	host.SetUserUnlocked(true)
	host.SetNotificationsAllowed(testAppAllowed(true, true))

	// longer than the test: it ends by nothing but what the host reads
	results := make(chan *SidecarWakeResult, 1)
	wake := host.Wake(SidecarWakeClassEvs, "7", (2 * testSidecarTimeout).Milliseconds(), testAppWakeCallback(results))
	requireGoesOn := func(stateId string) {
		t.Helper()
		host.stateLock.Lock()
		defer host.stateLock.Unlock()
		if len(host.wakeAsks) != 1 || host.wakeAsks[0].endId != "" {
			for _, ask := range host.wakeAsks {
				t.Errorf("the wake ended as %q", ask.endId)
			}
			t.Fatal("the wake ended before what waits was read")
		}
		if session.core == nil || session.core.stateId != stateId {
			t.Fatalf("the host has read %+v of the core, not %q", session.core, stateId)
		}
	}
	reach("the host's first read", begun)
	// the read under way has been taken once its lock is free
	session.readLock.Lock()
	session.readLock.Unlock()
	requireGoesOn(SidecarAppHostLocked)

	release()
	awaitTestSidecarState(t, local, sidecar.SidecarStateOffline, "")
	host.SidecarAppHost.read(session, nil)
	requireGoesOn(SidecarAppHostOffline)
	wake.Close()
	select {
	case result := <-results:
		connect.AssertEqual(t, result.EndId, SidecarWakeEndStopped)
	case <-ctx.Done():
		t.Fatal("the stopped wake never answered")
	}
}
