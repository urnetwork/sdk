//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

// Lost keys over ur daemon (sidecar_keys_lost_daemon.go), from the hold an app has while a Sidecar need not be attached: each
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

// A hold whose daemon has lost the network's keys. answer answers the acts. memberId is whose the network is, "" for the
// person signed in here.
func newTestingKeysLostDaemon(t *testing.T, memberId string, answer func(method string) (any, error)) *testingSidecarDaemon {
	t.Helper()
	api := testingSidecarDaemonApi(t)
	networkId, ok := credentialNetworkId(api.GetByJwt())
	if !ok {
		t.Fatal("the test's sign-in names no network")
	}
	func() {
		// the account's sign-in, of the same person: the pages are theirs
		api.mutex.Lock()
		defer api.mutex.Unlock()
		api.networkByJwt = credentialTestNetworkJwt(t, networkId.String())
	}()
	test := newTestingSidecarDaemon(t, api, nil)
	t.Cleanup(test.close)
	reason := SidecarDaemonReasonOtherSignIn
	if memberId == "" {
		reason = SidecarDaemonReasonKeystoreLost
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
		case sidecar.DaemonMethodKeychainRecover, sidecar.DaemonMethodKeychainStartOver, sidecar.DaemonMethodKeychainTakeBack:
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
	test.untilReason(reason, "")
	return test
}

func (self *testingSidecarDaemon) keysLostCalls() []testRemoteDaemonRequest {
	calls := []testRemoteDaemonRequest{}
	for _, request := range self.daemon.seen() {
		switch request.Method {
		case sidecar.DaemonMethodKeychainRecover, sidecar.DaemonMethodKeychainStartOver, sidecar.DaemonMethodKeychainTakeBack:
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
		{name: "too many codes", words: words, err: sidecar.ErrSidecarPassLimited, code: SidecarCodeRecoveryTooMany, calls: 1},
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

// A start over is taken back while no Sidecar is attached and while the new device's is: the snapshot says what brings the
// old device back, the secret crosses once, and the old device's Sidecar is the next one handed out.
func TestSidecarDaemonTakesAStartOverBack(t *testing.T) {
	code, pass := testSidecarRecoveryInput(t, false), []byte("a synthetic pass")
	oldId := sidecar.NewId()
	for _, check := range []struct {
		name  string
		login bool
		// what the daemon says of the kept device
		kept sidecar.DaemonKeptDevice
		act  func(hold *SidecarDaemon, callback SidecarResultCallback)
		sent []byte
	}{
		{name: "by the code, before a pairing", kept: sidecar.DaemonKeptDevice{CodeOpens: true}, sent: code,
			act: func(hold *SidecarDaemon, callback SidecarResultCallback) {
				hold.TakeBackStartOverWithCode(code, callback)
			}},
		{name: "by the pass, after one", login: true, kept: sidecar.DaemonKeptDevice{PassOpens: true}, sent: pass,
			act: func(hold *SidecarDaemon, callback SidecarResultCallback) {
				hold.TakeBackStartOverWithPass(pass, callback)
			}},
		{name: "by the person's yes", login: true, kept: sidecar.DaemonKeptDevice{Opens: true, SetAside: true},
			act: func(hold *SidecarDaemon, callback SidecarResultCallback) {
				hold.TakeBackStartOverTo(oldId.String(), callback)
			}},
	} {
		t.Run(check.name, func(t *testing.T) {
			var test *testingSidecarDaemon
			test = newTestingKeysLostDaemon(t, "", func(method string) (any, error) {
				// under the daemon's lock
				daemon := test.daemon
				daemon.sidecarId, daemon.state, daemon.reason, daemon.generation, daemon.keptDevices = oldId, "online", "", 1, nil
				return &sidecar.DaemonKeychainTakeBackReply{NetworkId: daemon.networkId, SidecarId: oldId, State: "online"}, nil
			})
			// nothing is kept yet, so nothing is asked
			result := testKeysLostResult(t, func(callback SidecarResultCallback) { check.act(test.hold, callback) })
			if result.Ok || result.Code != SidecarCodeTakeBackNothingKept || len(test.keysLostCalls()) != 0 {
				t.Fatalf("with nothing kept: %+v after %d calls", result, len(test.keysLostCalls()))
			}
			func() {
				test.daemon.stateLock.Lock()
				defer test.daemon.stateLock.Unlock()
				check.kept.SidecarId, check.kept.RetainedAtMillis = oldId, 1
				test.daemon.keptDevices = []sidecar.DaemonKeptDevice{check.kept}
			}()
			if check.login {
				test.daemon.set("online", "", 1)
				test.untilState(SidecarDaemonStateReady)
			} else {
				test.daemon.set("unenrolled", "", 0)
				test.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
			}
			before := test.until("what is kept", func(snapshot *SidecarDaemonSnapshot) bool {
				return snapshot.TakeBackCode || snapshot.TakeBackPass || snapshot.TakeBackOpens
			})
			if before.TakeBackCode != check.kept.CodeOpens || before.TakeBackPass != check.kept.PassOpens || before.TakeBackOpens != check.kept.Opens {
				t.Fatalf("the snapshot %+v", before)
			}
			if owner := test.hold.GetSidecar(); (owner != nil) != check.login {
				t.Fatalf("attached: %t", owner != nil)
			} else if owner != nil {
				list := owner.GetKeptDevices()
				if list.Len() != 1 || *list.Get(0) != (SidecarKeptDevice{
					SidecarId: oldId.String(), RetainedAtMillis: 1, CodeOpens: check.kept.CodeOpens, PassOpens: check.kept.PassOpens,
					Opens: check.kept.Opens, SetAside: check.kept.SetAside,
				}) {
					t.Errorf("the attached Sidecar says %d are kept", list.Len())
				}
			}
			result = testKeysLostResult(t, func(callback SidecarResultCallback) { check.act(test.hold, callback) })
			if !result.Ok || result.Value != oldId.String() || result.Code != "" {
				t.Fatalf("answered %+v", result)
			}
			after := test.until("the old device", func(snapshot *SidecarDaemonSnapshot) bool {
				return snapshot.State == SidecarDaemonStateReady && snapshot.Generation == before.Generation+1
			})
			if after.TakeBackCode || after.TakeBackPass || after.TakeBackOpens || after.Busy != "" {
				t.Errorf("the snapshot after %+v", after)
			}
			if sidecarId := test.hold.GetSidecar().GetSidecarId(); sidecarId == nil || sidecarId.String() != oldId.String() {
				t.Errorf("attached to %v", sidecarId)
			}
			sent := base64.StdEncoding.EncodeToString(check.sent)
			if check.sent == nil {
				sent = `"old_sidecar_id":"` + oldId.String() + `"`
			}
			for _, request := range test.daemon.seen() {
				if holds := strings.Contains(string(request.Params), sent); holds != (request.Method == sidecar.DaemonMethodKeychainTakeBack) {
					t.Errorf("%s holds the secret: %t", request.Method, holds)
				}
			}
			if calls := test.keysLostCalls(); len(calls) != 1 {
				t.Errorf("%d calls", len(calls))
			}
		})
	}
}

// The snapshot says why nothing can come back, and to nobody but the person whose ur it is.
func TestSidecarDaemonSaysWhyNothingComesBack(t *testing.T) {
	for _, check := range []struct {
		state   string
		member  string
		refusal string
	}{
		{},
		{state: sidecar.SidecarTakeBackShared, refusal: SidecarCodeTakeBackShared},
		{state: sidecar.SidecarTakeBackMachines, refusal: SidecarCodeTakeBackMachines},
		{state: sidecar.SidecarTakeBackAdmitted, refusal: SidecarCodeTakeBackAdmitted},
		{state: sidecar.SidecarTakeBackUnchecked, refusal: SidecarCodeTakeBackUnchecked},
		{state: "a newer daemon's", refusal: SidecarCodeTakeBackUnchecked},
		{state: sidecar.SidecarTakeBackShared, member: sidecar.NewId().String()},
	} {
		t.Run(check.state+check.member, func(t *testing.T) {
			test := newTestingKeysLostDaemon(t, check.member, func(method string) (any, error) { return nil, nil })
			func() {
				test.daemon.stateLock.Lock()
				defer test.daemon.stateLock.Unlock()
				test.daemon.keptDevices = []sidecar.DaemonKeptDevice{{SidecarId: sidecar.NewId(), CodeOpens: true}}
				test.daemon.takeBackState = check.state
			}()
			seen := len(test.daemon.seen())
			test.eventually("two looks more", func() bool { return seen+4 < len(test.daemon.seen()) })
			snapshot := test.until("what is kept", func(snapshot *SidecarDaemonSnapshot) bool {
				return snapshot.TakeBackCode == (check.member == "")
			})
			if snapshot.TakeBackRefusal != check.refusal {
				t.Errorf("the snapshot says %q, not %q", snapshot.TakeBackRefusal, check.refusal)
			}
		})
	}
}

func TestSidecarDaemonRefusesToTakeAStartOverBack(t *testing.T) {
	for _, check := range []struct {
		name   string
		member string
		words  []byte
		pass   []byte
		err    error
		code   string
		calls  int
	}{
		{name: "another member's ur", member: sidecar.NewId().String(), pass: []byte("synthetic"), code: SidecarErrorOtherMember},
		{name: "an ur without the call", pass: []byte("synthetic"), code: SidecarErrorUnsupported, calls: 1},
		{name: "no words", words: []byte{}, code: SidecarCodeRecoveryWords},
		{name: "a mistyped code", words: testSidecarRecoveryInput(t, true), code: SidecarCodeRecoveryChecksum},
		{name: "another pass", pass: []byte("synthetic"), err: sidecar.ErrSidecarPassRefused, code: SidecarCodeTakeBackWrongPass, calls: 1},
		{name: "let in", pass: []byte("synthetic"), err: sidecar.ErrSidecarStartOverAdmitted, code: SidecarCodeTakeBackAdmitted, calls: 1},
		{name: "not checked", pass: []byte("synthetic"), err: sidecar.ErrSidecarStartOverUnchecked, code: SidecarCodeTakeBackUnchecked, calls: 1},
		{name: "used by others", pass: []byte("synthetic"), err: sidecar.ErrSidecarStartOverShared, code: SidecarCodeTakeBackShared, calls: 1},
		{name: "named alone", pass: []byte("synthetic"), err: sidecar.ErrSidecarStartOverNeedsSecret, code: SidecarCodeTakeBackNeedsSecret, calls: 1},
	} {
		t.Run(check.name, func(t *testing.T) {
			test := newTestingKeysLostDaemon(t, check.member, func(method string) (any, error) { return nil, check.err })
			func() {
				test.daemon.stateLock.Lock()
				defer test.daemon.stateLock.Unlock()
				test.daemon.keptDevices = []sidecar.DaemonKeptDevice{{SidecarId: sidecar.NewId(), CodeOpens: true, PassOpens: true}}
			}()
			// what another person's ur keeps is not told
			theirs := check.member != ""
			if theirs {
				seen := len(test.daemon.seen())
				test.eventually("two looks more", func() bool { return seen+4 < len(test.daemon.seen()) })
			}
			before := test.until("what is kept", func(snapshot *SidecarDaemonSnapshot) bool {
				return snapshot.TakeBackCode == !theirs && snapshot.TakeBackPass == !theirs
			})
			result := testKeysLostResult(t, func(callback SidecarResultCallback) {
				if check.words != nil {
					test.hold.TakeBackStartOverWithCode(check.words, callback)
				} else {
					test.hold.TakeBackStartOverWithPass(check.pass, callback)
				}
			})
			if result.Ok || result.Code != check.code || result.Message != "" {
				t.Errorf("answered %+v, want %q", result, check.code)
			}
			if calls := test.keysLostCalls(); len(calls) != check.calls {
				t.Errorf("%d calls, want %d", len(calls), check.calls)
			}
			if after := test.hold.GetSnapshot(); after.Generation != before.Generation {
				t.Error("another Sidecar was handed out")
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
