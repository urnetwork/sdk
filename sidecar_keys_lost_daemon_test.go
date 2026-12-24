//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

// Lost keys over ur daemon (sidecar_keys_lost_daemon.go), from the hold an app has while no Sidecar is attached: each
// refusal in the code a phone gives it, nothing sent for another member or to an older ur, the words there once and only
// where they are a code, and the snapshot after it. The daemon's own half is sidecar's daemon_keys_lost_test.go.

import (
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A hold whose daemon has lost the network's keys. answer answers the two acts.
func newTestingKeysLostDaemon(t *testing.T, memberId string, answer func(method string) (any, error)) *testingSidecarDaemon {
	t.Helper()
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	t.Cleanup(test.close)
	if memberId == "" {
		id, ok := credentialMemberId(test.api.GetByJwt())
		if !ok {
			t.Fatal("the test's sign-in names nobody")
		}
		memberId = sidecar.Id(id).String()
	}
	test.daemon.set("unenrolled", "keystore_lost", 1)
	test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodEnrollment:
			return &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion, Enrolled: true, MemberId: memberId}, nil, true
		case sidecar.DaemonMethodKeychainRecover, sidecar.DaemonMethodKeychainStartOver:
			reply, err := answer(request.Method)
			if err != nil {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: err.Error()}, true
			}
			return reply, nil, reply != nil
		}
		return nil, nil, false
	}
	test.daemon.start()
	test.hold.start()
	test.untilReason(SidecarDaemonReasonKeystoreLost, "")
	return test
}

func (self *testingSidecarDaemon) keysLostCalls() []testRemoteDaemonRequest {
	calls := []testRemoteDaemonRequest{}
	for _, request := range self.daemon.seen() {
		if request.Method == sidecar.DaemonMethodKeychainRecover || request.Method == sidecar.DaemonMethodKeychainStartOver {
			calls = append(calls, request)
		}
	}
	return calls
}

func testKeysLostResult(t *testing.T, act func(callback SidecarResultCallback)) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	act(callback)
	select {
	case result := <-results:
		return result
	case <-time.After(testSidecarTimeout):
		t.Fatal("no answer")
		return nil
	}
}

func TestSidecarDaemonOpensLostKeysByCode(t *testing.T) {
	words := testSidecarRecoveryInput(t, false)
	for _, check := range []struct {
		name   string
		member string
		words  []byte
		reply  any
		err    error
		code   string
		calls  int
	}{
		{name: "opened", words: words, reply: &sidecar.DaemonKeychainRecoverReply{State: "offline"}, calls: 1},
		{name: "no code", words: []byte("not a recovery entry"), code: SidecarCodeRecoveryWords},
		{name: "a mistyped code", words: testSidecarRecoveryInput(t, true), code: SidecarCodeRecoveryChecksum},
		{name: "another member's ur", member: sidecar.NewId().String(), words: words, code: SidecarErrorOtherMember},
		{name: "an ur without the call", words: words, code: SidecarErrorUnsupported, calls: 1},
		{name: "another code", words: words, err: sidecar.ErrRecoveryCopyKey, code: SidecarCodeRecoveryUnlockWrongCode, calls: 1},
		{name: "several networks", words: words, err: sidecar.ErrSidecarRecoveryUnlockSeveral, code: SidecarCodeRecoveryUnlockSeveralNetworks, calls: 1},
		{name: "nothing lost", words: words, err: sidecar.ErrSidecarRecoveryUnlockUnavailable, code: SidecarCodeRecoveryUnlockUnavailable, calls: 1},
		{name: "a locked keychain", words: words, err: sidecar.ErrSidecarStoreLocked, code: SidecarCodeRecoveryUnlockStoreLocked, calls: 1},
		{name: "something else", words: words, err: errors.New("a synthetic failure"), code: SidecarCodeRecoveryUnlockFailed, calls: 1},
	} {
		t.Run(check.name, func(t *testing.T) {
			test := newTestingKeysLostDaemon(t, check.member, func(method string) (any, error) { return check.reply, check.err })
			input := append([]byte(nil), check.words...)
			result := testKeysLostResult(t, func(callback SidecarResultCallback) {
				test.hold.UnlockWithRecoveryCode(input, callback)
				clear(input)
			})
			if result.Ok != (check.code == "") || result.Code != check.code || result.Message != "" || result.Ok && result.Value != "offline" {
				t.Errorf("answered %+v, want %q", result, check.code)
			}
			calls := test.keysLostCalls()
			if len(calls) != check.calls {
				t.Fatalf("%d calls, want %d", len(calls), check.calls)
			}
			sent := base64.StdEncoding.EncodeToString(check.words)
			for _, request := range test.daemon.seen() {
				if holds := strings.Contains(string(request.Params), sent); holds != (request.Method == sidecar.DaemonMethodKeychainRecover) {
					t.Errorf("%s holds the words: %t", request.Method, holds)
				}
			}
		})
	}
}

// A start over names the old device, and the app is offered the pairing that finishes it.
func TestSidecarDaemonStartsOverAsANewDevice(t *testing.T) {
	oldId := sidecar.NewId()
	var stateLock sync.Mutex
	var test *testingSidecarDaemon
	test = newTestingKeysLostDaemon(t, "", func(method string) (any, error) {
		stateLock.Lock()
		defer stateLock.Unlock()
		return &sidecar.DaemonKeychainStartOverReply{NetworkId: test.daemon.networkId, OldSidecarId: oldId}, nil
	})
	result := testKeysLostResult(t, func(callback SidecarResultCallback) { test.hold.StartOverAsNewDevice(callback) })
	if !result.Ok || result.Value != oldId.String() || len(test.keysLostCalls()) != 1 {
		t.Fatalf("answered %+v after %d calls", result, len(test.keysLostCalls()))
	}
	test.daemon.set("unenrolled", "", 0)
	test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)

	for _, check := range []struct {
		name   string
		member string
		reply  any
		err    error
		code   string
	}{
		{name: "another member's ur", member: sidecar.NewId().String(), code: SidecarErrorOtherMember},
		{name: "an ur without the call", code: SidecarErrorUnsupported},
		{name: "nothing lost", err: sidecar.ErrSidecarStartOverNothingLost, code: SidecarCodeStartOverNothingLost},
		{name: "the whole keychain lost", err: sidecar.ErrSidecarKeystoreLost, code: SidecarCodeStartOverInstanceLost},
	} {
		t.Run(check.name, func(t *testing.T) {
			test := newTestingKeysLostDaemon(t, check.member, func(method string) (any, error) { return check.reply, check.err })
			result := testKeysLostResult(t, func(callback SidecarResultCallback) { test.hold.StartOverAsNewDevice(callback) })
			if result.Ok || result.Code != check.code {
				t.Errorf("answered %+v, want %q", result, check.code)
			}
		})
	}
}

// One act at a time, which the snapshot names while it runs.
func TestSidecarDaemonRunsOneKeysLostActAtATime(t *testing.T) {
	asked, answer := make(chan struct{}, 1), make(chan struct{})
	test := newTestingKeysLostDaemon(t, "", func(method string) (any, error) {
		asked <- struct{}{}
		<-answer
		return nil, sidecar.ErrRecoveryCopyKey
	})
	callback, results := testSidecarResultCallback()
	test.hold.UnlockWithRecoveryCode(testSidecarRecoveryInput(t, false), callback)
	select {
	case <-asked:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the code did not reach ur")
	}
	if busy := test.hold.GetSnapshot().Busy; busy != SidecarDaemonBusyRecover {
		t.Errorf("busy with %q", busy)
	}
	second := testKeysLostResult(t, func(callback SidecarResultCallback) { test.hold.StartOverAsNewDevice(callback) })
	if second.Ok || second.Code != SidecarCodeStartOverNotReady {
		t.Errorf("a start over beside it: %+v", second)
	}
	close(answer)
	select {
	case first := <-results:
		if first.Code != SidecarCodeRecoveryUnlockWrongCode {
			t.Errorf("the first: %+v", first)
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("no answer")
	}
	test.until("the end", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Busy == "" })
	if calls := test.keysLostCalls(); len(calls) != 1 {
		t.Errorf("%d calls", len(calls))
	}
}

// Nobody signed in, or no ur: nothing is sent, and the answer is still an answer.
func TestSidecarDaemonKeysLostWithNoDaemon(t *testing.T) {
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), &SidecarDaemonSettings{NoStart: true})
	defer test.close()
	test.hold.start()
	result := testKeysLostResult(t, func(callback SidecarResultCallback) {
		test.hold.UnlockWithRecoveryCode(testSidecarRecoveryInput(t, false), callback)
	})
	if result.Ok || result.Code != SidecarCodeRecoveryNotReady {
		t.Errorf("with no ur: %+v", result)
	}
}
