//go:build !ios_extension && !js && !ios && !android

package sdk

// A start over taken back on a local Sidecar (sidecar_start_over_back.go) end to end: a phone whose key store was lost starts
// over, and the pass its keychain had brings the old device back in the next Sidecar on the same state directory. Refusals
// change no file. The act on ur daemon is sidecar_keys_lost_daemon_test.go's, and the core's own rules, an admitted new
// device among them, are sidecar's identity_start_over_back_test.go's.

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

func (self *testStartOverWorld) takeBack(t *testing.T, act func(callback SidecarResultCallback)) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	act(callback)
	return self.await(t, results, "the take back")
}

// A phone whose keychain had a pass, and whose whole key store is lost.
func (self *testStartOverWorld) losePass(t *testing.T, pass string) (*Sidecar, string) {
	t.Helper()
	first := self.openPhone(t)
	awaitTestSidecarState(t, first, sidecar.SidecarStateUnenrolled, "")
	oldSidecarId := self.enroll(t, first)
	if err := first.instance.ChangePass(nil, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	self.close(t, first)
	self.keyStore.lose()
	local := self.openPhone(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, sidecar.SidecarReasonKeystoreLost)
	return local, oldSidecarId
}

func TestSidecarTakesAStartOverBack(t *testing.T) {
	const pass = "a synthetic pass"
	world := newTestStartOverWorld(t)
	local, oldSidecarId := world.losePass(t, pass)
	byPass := func(local *Sidecar, pass string) *SidecarResult {
		return world.takeBack(t, func(callback SidecarResultCallback) {
			typed := []byte(pass)
			local.TakeBackStartOverWithPass(typed, callback)
			clear(typed)
		})
	}
	requireRefused := func(result *SidecarResult, code string) {
		t.Helper()
		if result.Ok || result.Code != code || result.Value != "" || result.Message != "" {
			t.Fatalf("answered %+v, not %s", result, code)
		}
	}
	requireRefused(byPass(local, pass), SidecarCodeTakeBackNothingKept)
	if list := local.GetKeptDevices(); list.Len() != 0 {
		t.Fatalf("%d kept before the start over", list.Len())
	}
	if result := world.startOver(t, local); !result.Ok || result.Value != oldSidecarId {
		t.Fatalf("the start over: %+v", result)
	}
	if list := local.GetKeptDevices(); list.Len() != 1 || list.Get(0).SidecarId != oldSidecarId || !list.Get(0).PassOpens || list.Get(0).CodeOpens ||
		list.Get(0).RetainedAtMillis <= 0 {
		t.Fatalf("%d kept", list.Len())
	}
	requireRefused(byPass(local, ""), SidecarCodeTakeBackWrongPass)
	requireRefused(world.takeBack(t, func(callback SidecarResultCallback) { local.TakeBackStartOverWithCode(nil, callback) }), SidecarCodeRecoveryWords)
	requireRefused(world.takeBack(t, func(callback SidecarResultCallback) {
		local.TakeBackStartOverWithCode(testSidecarRecoveryInput(t, false), callback)
	}), SidecarCodeRecoveryUnlockNoCopy)
	requireRefused(byPass(local, "another pass"), SidecarCodeTakeBackWrongPass)
	// its keys were lost, so naming it isn't enough
	for sidecarId, code := range map[string]string{
		oldSidecarId: SidecarCodeTakeBackNeedsSecret, sidecar.NewId().String(): SidecarCodeTakeBackNothingKept, "no id": SidecarCodeTakeBackNothingKept,
	} {
		requireRefused(world.takeBack(t, func(callback SidecarResultCallback) { local.TakeBackStartOverTo(sidecarId, callback) }), code)
	}
	world.signIn(t, sidecar.NewId().String())
	requireRefused(byPass(local, pass), SidecarErrorOtherMember)
	world.signIn(t, credentialTestUserId)
	world.requireWaiting(t, local, oldSidecarId)

	ended := make(chan struct{}, 1)
	sub := local.AddEventListener(&sidecarAppEvents{changed: func() {
		if local.Core().Closed() {
			select {
			case ended <- struct{}{}:
			default:
			}
		}
	}})
	defer sub.Close()
	if result := byPass(local, pass); !result.Ok || result.Value != oldSidecarId || result.Code != "" {
		t.Fatalf("answered %+v", result)
	}
	// what the app's host hears
	select {
	case <-ended:
	case <-world.ctx.Done():
		t.Fatal("no listener heard that the core ended")
	}
	requireRefused(byPass(local, pass), SidecarCodeStartOverNotReady)
	world.close(t, local)
	requireRefused(byPass(local, pass), SidecarCodeStartOverNotReady)

	back := world.openPhone(t)
	awaitTestSidecarStateMoved(t, back, sidecar.SidecarStateUnenrolled)
	awaitTestSidecarStateMoved(t, back, sidecar.SidecarStateLocked)
	if sidecarId := back.GetSidecarId(); sidecarId == nil || sidecarId.String() != oldSidecarId {
		t.Fatalf("after it the phone is %v, not %s", sidecarId, oldSidecarId)
	}
	if list := back.GetKeptDevices(); list.Len() != 0 {
		t.Fatalf("%d kept after it", list.Len())
	}
}

// With its new device in place a phone that can't read the network's log can't tell whether that one was let in.
func TestSidecarTakesNoStartOverBackUnchecked(t *testing.T) {
	const pass = "a synthetic pass"
	world := newTestStartOverWorld(t)
	local, oldSidecarId := world.losePass(t, pass)
	if result := world.startOver(t, local); !result.Ok {
		t.Fatalf("the start over: %+v", result)
	}
	world.requireNewDevice(t, local, oldSidecarId)
	newSidecarId := local.GetSidecarId().String()
	result := world.takeBack(t, func(callback SidecarResultCallback) { local.TakeBackStartOverWithPass([]byte(pass), callback) })
	if result.Ok || result.Code != SidecarCodeTakeBackUnchecked {
		t.Fatalf("answered %+v", result)
	}
	if sidecarId := local.GetSidecarId(); sidecarId == nil || sidecarId.String() != newSidecarId || local.Core().Closed() {
		t.Fatalf("the phone is %v, not its new device %s", sidecarId, newSidecarId)
	}
}

// Each refusal of the core has its code, a wrapped one and a daemon's included.
func TestSidecarTakeBackCodes(t *testing.T) {
	for _, test := range []struct {
		err  error
		code string
	}{
		{sidecar.ErrSidecarStartOverNothingKept, SidecarCodeTakeBackNothingKept},
		{sidecar.ErrSidecarStartOverAdmitted, SidecarCodeTakeBackAdmitted},
		{sidecar.ErrSidecarRevoked, SidecarCodeTakeBackAdmitted},
		{sidecar.ErrSidecarStartOverUnchecked, SidecarCodeTakeBackUnchecked},
		{sidecar.ErrSidecarStartOverShared, SidecarCodeTakeBackShared},
		{sidecar.ErrSidecarStartOverNeedsSecret, SidecarCodeTakeBackNeedsSecret},
		{sidecar.ErrSidecarStartOverMachines, SidecarCodeTakeBackMachines},
		{sidecar.ErrSidecarStartOverRevoked, SidecarCodeTakeBackRevoked},
		{sidecar.ErrSidecarPassRefused, SidecarCodeTakeBackWrongPass},
		{sidecar.ErrSidecarStartOverNoPass, SidecarCodeTakeBackNoPass},
		{sidecar.ErrSidecarPassLimited, SidecarCodeRecoveryTooMany},
		{sidecar.ErrRecoveryCodeWords, SidecarCodeRecoveryWords},
		{sidecar.ErrRecoveryCodeChecksum, SidecarCodeRecoveryChecksum},
		{sidecar.ErrRecoveryCopyKey, SidecarCodeRecoveryUnlockWrongCode},
		{sidecar.ErrRecoveryCopyAbsent, SidecarCodeRecoveryUnlockNoCopy},
		{sidecar.ErrSidecarRestored, SidecarCodeRecoveryUnlockRestored},
		{sidecar.ErrSidecarKeystoreLost, SidecarCodeRecoveryUnlockKeychainLost},
		{sidecar.ErrSidecarOtherMember, SidecarErrorOtherMember},
		{sidecar.ErrSidecarStoreLocked, SidecarCodeStartOverLocked},
		{sidecar.ErrSidecarStoreFailed, SidecarCodeStartOverStoreFailed},
		{sidecar.ErrSidecarActMode, SidecarCodeStartOverRefused},
		{sidecar.ErrDaemonMethodPersonOnly, SidecarCodeStartOverRefused},
		{sidecar.ErrSidecarClosed, SidecarCodeStartOverNotReady},
		{sidecar.ErrSidecarNoIdentity, SidecarCodeStartOverNotReady},
		{context.DeadlineExceeded, SidecarCodeStartOverRetry},
		{errors.New("the api did not answer"), SidecarCodeStartOverRetry},
		{nil, SidecarCodeStartOverRetry},
	} {
		if code := sidecarTakeBackCode(test.err); code != test.code {
			t.Errorf("%v has the code %s, not %s", test.err, code, test.code)
		}
		if test.err == nil || test.code == SidecarCodeStartOverRetry {
			continue
		}
		if code := sidecarTakeBackCode(fmt.Errorf("taking it back: %w", test.err)); code != test.code {
			t.Errorf("%v, wrapped, has the code %s, not %s", test.err, code, test.code)
		}
		overDaemon := sidecarKeysLostDaemonErr(&sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: test.err.Error()})
		if code := sidecarTakeBackCode(overDaemon); code != test.code {
			t.Errorf("%v, over the daemon, has the code %s, not %s", test.err, code, test.code)
		}
	}
}
