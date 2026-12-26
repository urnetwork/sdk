//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !windows

package sdk

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const testingSidecarDaemonPass = "synthetic pass of the test"

// A hold over a daemon whose keychain is locked, with extra in its status, and whose unlock answers what refuse says.
// Neither has begun.
func newTestingLockedDaemon(t *testing.T, extra map[string]any, refuse func(params *sidecarControlUnlockParams) *sidecar.DaemonRpcError) *testingSidecarDaemon {
	t.Helper()
	test := newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)
	daemon := test.daemon
	daemon.set("locked", "", 1)
	daemon.statusExtra = extra
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodUnlock {
			return testingEmptyEvents(request)
		}
		params := &sidecarControlUnlockParams{}
		if err := json.Unmarshal(request.Params, params); err != nil {
			t.Error(err)
		}
		if refusal := refuse(params); refusal != nil {
			return nil, refusal, true
		}
		daemon.state, daemon.statusExtra = "offline", nil
		return map[string]any{}, nil, true
	}
	return test
}

func (self *testingSidecarDaemon) begin() {
	self.daemon.start()
	self.hold.start()
}

func testingKeyStoreWait(extra map[string]any) string {
	wait, _ := extra["key_store_wait"].(string)
	return wait
}

func testingUnlockRefusal(err error) *sidecar.DaemonRpcError {
	return &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: err.Error() + ": of the test"}
}

// What each refusal says on the page. A pass that the key store's failure asks for is no error: the page asks for it.
func TestSidecarDaemonUnlockRefused(t *testing.T) {
	for _, c := range []struct {
		name       string
		pass       string
		refusal    error
		extra      map[string]any
		errorId    string
		passNeeded bool
		retryAfter int64
	}{
		{"a wrong pass", testingSidecarDaemonPass, sidecar.ErrSidecarPassRefused, map[string]any{"pass_opens": true}, SidecarDaemonErrorWrongPass, true, 0},
		{"too many", testingSidecarDaemonPass, sidecar.ErrSidecarPassLimited, map[string]any{"pass_opens": true, "pass_retry_after_ms": 89_200},
			SidecarDaemonErrorTooManyTries, true, 90},
		{"the key store can't, and a pass is set", "", sidecar.ErrSidecarStoreLocked, map[string]any{"pass_opens": true}, "", true, 0},
		{"the person closed the dialog", "", sidecar.ErrSidecarStoreLocked, map[string]any{"key_store_wait": "closed"}, SidecarDaemonErrorStillLocked, false, 0},
		{"the key store is out of reach", "", sidecar.ErrSidecarStoreLocked, map[string]any{"key_store_wait": "unreached"}, "", false, 0},
		{"under a harness", "", sidecar.ErrDaemonUnlockRefused, nil, SidecarDaemonErrorUnlockRefused, false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			asked := make(chan sidecarControlUnlockParams, 1)
			test := newTestingLockedDaemon(t, nil, func(params *sidecarControlUnlockParams) *sidecar.DaemonRpcError {
				asked <- *params
				return testingUnlockRefusal(c.refusal)
			})
			defer test.close()
			test.begin()
			test.untilReason(SidecarDaemonReasonLocked, SidecarDaemonActionUnlock)
			func() {
				test.daemon.stateLock.Lock()
				defer test.daemon.stateLock.Unlock()
				test.daemon.statusExtra = c.extra
			}()
			test.hold.Unlock(c.pass)
			if params := <-asked; string(params.Pass) != c.pass || params.Dialog != (c.pass == "") {
				t.Fatalf("the daemon was asked with a pass of %d bytes, the dialog %t", len(params.Pass), params.Dialog)
			}
			snapshot := test.until("the refusal", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Busy == "" })
			if snapshot.Reason != SidecarDaemonReasonLocked || snapshot.Action != SidecarDaemonActionUnlock || snapshot.ActionError != c.errorId ||
				snapshot.PassNeeded != c.passNeeded || snapshot.KeyStoreWait != testingKeyStoreWait(c.extra) || snapshot.KeyStore != "keychain" || snapshot.RetryAfterSeconds != c.retryAfter {
				t.Fatalf("after the refusal: %+v", snapshot)
			}
			encoded, err := json.Marshal(snapshot)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), testingSidecarDaemonPass) {
				t.Fatalf("the snapshot holds the pass: %s", encoded)
			}
		})
	}
}

// The right pass opens the daemon, and its sidecar is attached with no further press. What a pass needed is gone then.
func TestSidecarDaemonUnlockWithAPass(t *testing.T) {
	test := newTestingLockedDaemon(t, map[string]any{"pass_opens": true}, func(params *sidecarControlUnlockParams) *sidecar.DaemonRpcError {
		if string(params.Pass) != testingSidecarDaemonPass {
			return testingUnlockRefusal(sidecar.ErrSidecarPassRefused)
		}
		return nil
	})
	defer test.close()
	test.begin()
	test.until("a pass is needed", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.PassNeeded })
	test.hold.Unlock(testingSidecarDaemonPass)
	if snapshot := test.untilState(SidecarDaemonStateReady); snapshot.PassNeeded || snapshot.KeyStore != "" || snapshot.ActionError != "" {
		t.Fatalf("opened: %+v", snapshot)
	}
}

// The key store's own dialog: the page says that it waits, a second press starts nothing, and the looks go on. Closing the
// app's hold ends the session, which takes the dialog away.
func TestSidecarDaemonUnlockDialog(t *testing.T) {
	for _, closes := range []bool{false, true} {
		answered, ended := make(chan struct{}), make(chan error, 1)
		var askedCount atomic.Int32
		test := newTestingLockedDaemon(t, nil, func(params *sidecarControlUnlockParams) *sidecar.DaemonRpcError { return nil })
		test.daemon.beforeAnswer = func(request testRemoteDaemonRequest, conn net.Conn) {
			if request.Method != sidecarControlMethodUnlock {
				return
			}
			askedCount.Add(1)
			io.WriteString(conn, `{"jsonrpc":"2.0","method":"unlock.dialog"}`+"\n")
			if closes {
				_, err := conn.Read(make([]byte, 1))
				ended <- err
				return
			}
			<-answered
		}
		test.begin()
		test.untilReason(SidecarDaemonReasonLocked, SidecarDaemonActionUnlock)
		test.hold.Unlock("")
		test.until("the dialog", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Busy == SidecarDaemonActionUnlockDialog })
		if closes {
			test.close()
			if err := <-ended; err == nil {
				t.Fatal("the session of a closed hold went on")
			}
			continue
		}
		test.hold.Unlock("")
		_, before := test.daemon.loudAndQuiet(sidecarControlMethodStatus)
		test.eventually("looks beside the dialog", func() bool {
			_, quiet := test.daemon.loudAndQuiet(sidecarControlMethodStatus)
			return before+2 <= quiet
		})
		if count := askedCount.Load(); count != 1 {
			t.Fatalf("%d requests to unlock", count)
		}
		close(answered)
		test.untilState(SidecarDaemonStateReady)
		test.close()
	}
}

// What Busy said each time the snapshot changed.
type testingSidecarDaemonBusy struct {
	hold *SidecarDaemon

	stateLock sync.Mutex
	shown     []string
}

func (self *testingSidecarDaemonBusy) OnSidecarDaemonChanged() {
	busy := self.hold.GetSnapshot().Busy
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.shown = append(self.shown, busy)
}

// The dialog that the first person's press brought is not told to the next person, who reads only that the computer is
// busy, and no error of it when it ends. A press whose person signed out before it began sends nothing.
func TestSidecarDaemonUnlockOfAnotherPerson(t *testing.T) {
	first, next := newTestingSidecarMember(), newTestingSidecarMember()
	var askedCount atomic.Int32
	asked, signedIn := make(chan struct{}, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(signedIn) })
	test := newTestingLockedDaemon(t, nil, func(params *sidecarControlUnlockParams) *sidecar.DaemonRpcError {
		return testingUnlockRefusal(sidecar.ErrSidecarPassRefused)
	})
	defer test.close()
	defer release()
	test.daemon.memberId = first.id()
	test.signIn(first)
	test.daemon.beforeAnswer = func(request testRemoteDaemonRequest, conn net.Conn) {
		if request.Method != sidecarControlMethodUnlock {
			return
		}
		askedCount.Add(1)
		asked <- struct{}{}
		<-signedIn
		io.WriteString(conn, `{"jsonrpc":"2.0","method":"unlock.dialog"}`+"\n")
	}
	busy := &testingSidecarDaemonBusy{hold: test.hold}
	test.hold.AddListener(busy)
	test.begin()
	test.untilReason(SidecarDaemonReasonLocked, SidecarDaemonActionUnlock)
	test.hold.Unlock("")
	<-asked
	test.signIn(next)
	test.until("the next person's page", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Busy == SidecarDaemonBusyOther })
	release()
	snapshot := test.until("the end of the unlock", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Busy == "" })
	if snapshot.ActionError != "" {
		t.Fatalf("the next person reads what became of it: %+v", snapshot)
	}
	func() {
		busy.stateLock.Lock()
		defer busy.stateLock.Unlock()
		if slices.Contains(busy.shown, SidecarDaemonActionUnlockDialog) {
			t.Fatalf("the next person was told of the dialog: %v", busy.shown)
		}
	}()

	person, _ := sidecarPersonOf(testingSidecarPersonToken(t, connect.Id(test.daemon.networkId), NewId(), first))
	if errorId := test.hold.unlock(t.Context(), person, testingSidecarDaemonPass); errorId == "" || askedCount.Load() != 1 {
		t.Fatalf("a press of another person's: %q, asked %d times", errorId, askedCount.Load())
	}
}

// A daemon whose keychain the idle time closes, and which a use opens where its key store answers.
type testingIdleLockDaemon struct {
	*testingSidecarDaemon

	// under the daemon's stateLock: what the next events call answers, and whether the key store opens the keychain
	events []map[string]any
	opens  bool
	pass   bool
}

func newTestingIdleLockDaemon(t *testing.T) *testingIdleLockDaemon {
	t.Helper()
	test := &testingIdleLockDaemon{testingSidecarDaemon: newTestingSidecarDaemon(t, testingSidecarDaemonApi(t), nil)}
	daemon := test.daemon
	daemon.set("online", "", 1)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecarControlMethodEvents {
			events := test.events
			test.events = nil
			return map[string]any{"cursor": "1", "events": append([]map[string]any{}, events...)}, nil, true
		}
		if request.Method == sidecarControlMethodUnlock {
			params := &sidecarControlUnlockParams{}
			if err := json.Unmarshal(request.Params, params); err != nil {
				t.Error(err)
			}
			if test.pass && string(params.Pass) != testingSidecarDaemonPass {
				test.showLockWithLock(map[string]any{"pass_opens": true})
				return nil, testingUnlockRefusal(sidecar.ErrSidecarStoreLocked), true
			}
			test.openWithLock()
			return map[string]any{}, nil, true
		}
		if !request.UrQuiet && test.opens && daemon.state == "locked" {
			test.openWithLock()
		}
		if request.Method == "mail.status" && daemon.state == "locked" {
			return nil, testingUnlockRefusal(sidecar.ErrSidecarStoreLocked), true
		}
		return map[string]any{}, nil, request.Method == "mail.status"
	}
	return test
}

func (self *testingIdleLockDaemon) tellWithLock(state string, idleLocked bool) {
	self.daemon.state = state
	self.events = append(self.events, map[string]any{
		"kind": sidecarControlEventKindState, "network_id": self.daemon.networkId, "origin_sidecar_id": self.daemon.sidecarId, "generation": 1,
		"state": state, "idle_locked": idleLocked,
	})
}

func (self *testingIdleLockDaemon) openWithLock() {
	self.daemon.statusExtra = nil
	self.tellWithLock("online", false)
}

// What status says while the idle time has it locked, with extra of the key store.
func (self *testingIdleLockDaemon) showLockWithLock(extra map[string]any) {
	self.daemon.statusExtra = map[string]any{"networks": []map[string]any{{
		"network_id": self.daemon.networkId, "sidecar_id": self.daemon.sidecarId, "state": "locked", "generation": 1, "idle_locked": true,
	}}}
	for name, value := range extra {
		self.daemon.statusExtra[name] = value
	}
}

func (self *testingIdleLockDaemon) lockIdle(opens bool, extra map[string]any) {
	self.t.Helper()
	func() {
		self.daemon.stateLock.Lock()
		defer self.daemon.stateLock.Unlock()
		self.opens = opens
		self.showLockWithLock(extra)
		self.tellWithLock("locked", true)
	}()
	self.untilIdle(sidecarRemoteIdleLocked)
}

func (self *testingIdleLockDaemon) backend() *sidecarRemoteBackend {
	self.t.Helper()
	_, remote := self.hold.GetSidecar().backends()
	return remote.(*sidecarRemoteBackend)
}

func (self *testingIdleLockDaemon) untilIdle(want sidecarRemoteIdle) {
	self.t.Helper()
	backend := self.backend()
	self.eventually("idle "+string(want), func() bool { return backend.idleNow() == want })
}

func (self *testingIdleLockDaemon) use(ctx context.Context) error {
	return self.backend().call(ctx, "mail.status", nil, false, &map[string]any{})
}

// The ten idle minutes show nothing, and neither does a read of the app's own nor a use that opens the keychain. One that
// doesn't open it has the snapshot name the unlock, with the Sidecar and all its pages where they were, until it is open.
func TestSidecarDaemonAnIdleLockThatStaysShut(t *testing.T) {
	for _, needsPass := range []bool{false, true} {
		test := newTestingIdleLockDaemon(t)
		test.pass = needsPass
		test.begin()
		test.untilState(SidecarDaemonStateReady)
		// no snapshot changes when its events begin to answer
		test.eventually("its events answer", test.backend().eventsCarry)
		shown := test.hold.GetSnapshot()
		held := test.hold.GetSidecar()
		stays := func(what string) *SidecarDaemonSnapshot {
			t.Helper()
			snapshot := test.hold.GetSnapshot()
			if snapshot.State != SidecarDaemonStateReady || test.hold.GetSidecar() != held || snapshot.Generation != shown.Generation {
				t.Fatalf("%s: the page's Sidecar went: %+v", what, snapshot)
			}
			return snapshot
		}

		test.lockIdle(true, nil)
		if err := test.use(sidecarQuiet(t.Context())); err == nil {
			t.Fatal("the app's own read opened the keychain")
		}
		if snapshot := stays("a read of its own"); snapshot.Reason != "" || snapshot.Action != "" || test.backend().idleShutNow() != nil {
			t.Fatalf("a read of the app's own asked the person: %+v", snapshot)
		}
		if err := test.use(t.Context()); err != nil {
			t.Fatal(err)
		}
		test.untilIdle(sidecarRemoteIdleNone)
		if snapshot := stays("a use that opened it"); snapshot.Reason != "" || snapshot.Action != "" {
			t.Fatalf("a use that opened it asked the person: %+v", snapshot)
		}

		wait := map[string]any{"key_store_wait": SidecarDaemonKeyStoreWaitClosed}
		if needsPass {
			wait = nil
		}
		test.lockIdle(false, wait)
		if snapshot := stays("the idle time"); snapshot.Reason != "" {
			t.Fatalf("the idle time alone asked the person: %+v", snapshot)
		}
		if err := test.use(t.Context()); err == nil {
			t.Fatal("a closed key store opened")
		}
		snapshot := test.until("shut", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Reason == SidecarDaemonReasonLocked })
		if snapshot.Action != SidecarDaemonActionUnlock || snapshot.KeyStoreWait != testingKeyStoreWait(wait) || snapshot.PassNeeded {
			t.Fatalf("shut: %+v", snapshot)
		}
		stays("shut")

		test.hold.Unlock("")
		if needsPass {
			test.until("the pass is asked for", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.PassNeeded && snapshot.Busy == "" })
			stays("the pass is asked for")
			test.hold.Unlock(testingSidecarDaemonPass)
		}
		snapshot = test.until("open", func(snapshot *SidecarDaemonSnapshot) bool { return snapshot.Busy == "" && snapshot.Reason == "" })
		if snapshot.Action != "" || snapshot.KeyStoreWait != "" || snapshot.PassNeeded || snapshot.ActionError != "" {
			t.Fatalf("open: %+v", snapshot)
		}
		stays("open")
		test.untilIdle(sidecarRemoteIdleNone)
		test.close()
	}
}
