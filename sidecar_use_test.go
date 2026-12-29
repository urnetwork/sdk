//go:build !ios_extension && !js && !sidecar_http && !ios && !android

package sdk

// sidecar_use_test.go -- the idle lock over the real core, with a short idle time.

import (
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An enrolled Sidecar whose keychain rests after a few seconds, and its key store.
func newTestRestingSidecar(t *testing.T) (*Sidecar, *testSidecarWorld) {
	t.Helper()
	world := newTestSidecarWorld(t)
	local := world.enrolled(t, func(settings *sidecar.SidecarSettings) {
		// long enough that no step of a slow machine is taken for no use
		settings.KeychainSettings.AutoLockTimeout = 3 * time.Second
	})
	awaitTestSidecarStatus(t, local, func(status sidecar.SidecarStatus) bool { return status.IdleLocked })
	return local, world
}

func testAppRoleAnswer(t *testing.T, ask func(answer func(*SidecarResult, error))) *SidecarResult {
	t.Helper()
	answers := make(chan *SidecarResult, 1)
	ask(func(result *SidecarResult, err error) {
		if err != nil {
			t.Error(err)
		}
		answers <- result
	})
	select {
	case result := <-answers:
		return result
	case <-time.After(testSidecarTimeout):
		t.Fatal("no answer")
		return nil
	}
}

// Nobody used it for a while: what a page shows stays its person's, and the next request opens it by itself.
func TestTheNextRequestOpensAKeychainThatRests(t *testing.T) {
	local, _ := newTestRestingSidecar(t)
	if state := local.GetState(); state != "locked" {
		t.Fatalf("the state is %s", state)
	}
	if _, enrolled := sidecarViewEnrollmentOf(local); !enrolled {
		t.Fatal("an open page would have gone blank")
	}
	if core := (&sidecarAppLocal{owner: local}).core(); core.stateId != "locked" || !core.idle {
		t.Fatalf("the app host reads %+v", core)
	}
	user := sidecarViewUserOf(local.ctx)
	if user == nil {
		t.Fatal("a view of this Sidecar has no keychain to use")
	}
	user.use(t.Context(), false)
	awaitTestSidecarStateMoved(t, local, sidecar.SidecarStateLocked)
	// and so does a touch, the next time
	awaitTestSidecarStatus(t, local, func(status sidecar.SidecarStatus) bool { return status.IdleLocked })
	if result := testAppRoleAnswer(t, (&sidecarAppLocal{owner: local}).use); !result.Ok {
		t.Fatalf("a touch: %+v", result)
	}
	awaitTestSidecarStateMoved(t, local, sidecar.SidecarStateLocked)
}

// The phone is really locked: the keychain stays shut and says so, and opens once the key store answers.
func TestAKeychainThatRestsStaysShutWhileTheKeyStoreIsLocked(t *testing.T) {
	local, world := newTestRestingSidecar(t)
	world.keyStore.setMode(testKeyStoreLocked)
	if result := testAppRoleAnswer(t, (&sidecarAppLocal{owner: local}).use); result.Ok || result.Code != sidecarAppCodeLocked {
		t.Fatalf("a touch: %+v", result)
	}
	if result := testAppRoleAnswer(t, (&sidecarAppLocal{owner: local}).unlock); result.Ok || result.Code != sidecarAppCodeLocked {
		t.Fatalf("a retry: %+v", result)
	}
	if state := local.GetState(); state != "locked" {
		t.Fatalf("the state is %s", state)
	}
	world.keyStore.setMode(testKeyStoreWorking)
	if result := testAppRoleAnswer(t, (&sidecarAppLocal{owner: local}).unlock); !result.Ok {
		t.Fatalf("a retry once the phone is unlocked: %+v", result)
	}
	awaitTestSidecarStateMoved(t, local, sidecar.SidecarStateLocked)
}
