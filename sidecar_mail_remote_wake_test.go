//go:build !ios_extension && !js && !ios && !android

// The inbox's Wake (sidecar_mail_remote_wake.go) on read backends a test sets: on a paired device it asks the receiver
// once and answers the inbox's state, telling the listeners only when the receiver's mailbox moved; the place's and
// the receiver's refusals reach the app with their codes and nothing read; a backend with no paired ask, as the remote
// one's daemon, answers the state alone; a closed mail answers MAIL_UNAVAILABLE. The core's ask itself is the sidecar
// repo's mail_remote_wake_route_test.go's.

package sdk

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A read backend whose core asks the paired receiver at a wake, as the local one's does: what each ask answers, and how
// many were made.
type testMailWakeBackend struct {
	*testMailReadBackend
	wakeLock  sync.Mutex
	wakeRead  *sidecar.MailRemoteWakeRead
	wakeErr   error
	wakeCount int
}

// Counts the request even when the receiver refuses it.
func (self *testMailWakeBackend) wakeRemote(ctx context.Context) (*sidecar.MailRemoteWakeRead, error) {
	self.wakeLock.Lock()
	defer self.wakeLock.Unlock()
	self.wakeCount += 1
	if self.wakeErr != nil {
		return nil, self.wakeErr
	}
	copied := *self.wakeRead
	return &copied, nil
}

// Sets what the next asks answer.
func (self *testMailWakeBackend) setWake(read *sidecar.MailRemoteWakeRead, err error) {
	self.wakeLock.Lock()
	defer self.wakeLock.Unlock()
	self.wakeRead, self.wakeErr = read, err
}

// The number of completed requests.
func (self *testMailWakeBackend) wakes() int {
	self.wakeLock.Lock()
	defer self.wakeLock.Unlock()
	return self.wakeCount
}

var _ sidecarMailWakeBackend = (*testMailWakeBackend)(nil)

// One Wake's answer.
func testMailInboxWake(t *testing.T, inbox *SidecarMailInbox) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	inbox.Wake(callback)
	select {
	case result := <-results:
		return result
	case <-time.After(testSidecarTimeout):
		t.Fatal("the wake did not answer")
		return nil
	}
}

// The state a wake answered in its Value.
func testMailInboxWakeState(t *testing.T, result *SidecarResult) *sidecarMailInboxState {
	t.Helper()
	if !result.Ok || result.Code != "" {
		t.Fatalf("the wake answered %+v", result)
	}
	state := &sidecarMailInboxState{}
	if err := json.Unmarshal([]byte(result.Value), state); err != nil {
		t.Fatalf("%s: %v", result.Value, err)
	}
	return state
}

// Each wake asks once and a changed revision tells the view to refresh.
func TestMailInboxWakeAsksThePairedReceiverOnce(t *testing.T) {
	backend := &testMailWakeBackend{testMailReadBackend: newTestMailReadBackend(), wakeRead: &sidecar.MailRemoteWakeRead{Remote: true, Moved: true}}
	mail := newTestSidecarMail(t, backend)
	listener := newTestMailInboxListener()
	sub := mail.Inbox().AddListener(listener)
	defer sub.Close()

	// the receiver's mailbox moved: the state is read after the ask, and the listeners hear of it
	state := testMailInboxWakeState(t, testMailInboxWake(t, mail.Inbox()))
	if state.Inboxes != 5 || state.NewestId != testMailInboxMessage(1).Id || len(state.Unavailable) != 0 || backend.wakes() != 1 {
		t.Fatalf("a moved wake: %+v, %d asks", state, backend.wakes())
	}
	listener.await(t)

	// nothing moved: the state alone, no listener told
	backend.setWake(&sidecar.MailRemoteWakeRead{Remote: true}, nil)
	testMailInboxWakeState(t, testMailInboxWake(t, mail.Inbox()))
	if backend.wakes() != 2 || listener.told() {
		t.Fatalf("an unmoved wake: %d asks, told %v", backend.wakes(), listener.told())
	}

	// the place's and the receiver's refusals, nothing read after them
	for _, refusal := range []struct {
		err  error
		code string
	}{
		{err: &sidecar.MailOnReceiverError{}, code: sidecarMailCodeOnReceiver},
		{err: &sidecar.EvsHolderOfflineError{Err: sidecar.ErrEvsHolderOffline}, code: sidecarMailCodeHolderOffline},
		{err: sidecar.ErrMailUnbound, code: sidecarMailCodeUnavailable},
	} {
		backend.setWake(nil, refusal.err)
		backend.setRead(func() { backend.unreadRead = 0 })
		result := testMailInboxWake(t, mail.Inbox())
		read := 0
		backend.setRead(func() { read = backend.unreadRead })
		if result.Ok || result.Code != refusal.code || result.Value != "" || read != 0 {
			t.Fatalf("%v: %+v, %d reads", refusal.err, result, read)
		}
	}
}

// A backend without a change poll can still report a fresh count.
func TestMailInboxWakeWithNoPairedAskReadsTheState(t *testing.T) {
	backend := newTestMailReadBackend()
	mail := newTestSidecarMail(t, backend)
	state := testMailInboxWakeState(t, testMailInboxWake(t, mail.Inbox()))
	if state.Inboxes != 5 || len(state.Burners) != 1 {
		t.Fatalf("the state %+v", state)
	}
	// a count the backend refuses is named, as State names it
	backend.setRead(func() { backend.readErr = sidecar.ErrMailNoMailbox })
	state = testMailInboxWakeState(t, testMailInboxWake(t, mail.Inbox()))
	if len(state.Unavailable) != 1 || state.Unavailable[0].Code != sidecarMailCodeNoMailbox {
		t.Fatalf("a refused count %+v", state)
	}
	mail.close()
	if result := testMailInboxWake(t, mail.Inbox()); result.Ok || result.Code != sidecarMailCodeUnavailable {
		t.Fatalf("a closed mail: %+v", result)
	}
}

// A daemon read already in flight stays with its original selection, and a stale reply cannot update the inbox.
func TestMailInboxWakePinsTheDaemonSelection(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	next := sidecar.Id{2}
	daemon.set("online", "", 2)
	daemon.statusExtra = map[string]any{"networks": testMailSettingsNetworks(daemon.networkId, next)}
	called := make(chan testRemoteDaemonRequest, 2)
	release := make(chan struct{})
	ctx := t.Context()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailUnread:
			called <- request
			select {
			case <-release:
			case <-ctx.Done():
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "test ended"}, true
			}
			return &sidecar.MailInboxUnread{Inboxes: 3}, nil, true
		case sidecarControlMethodMailPlace:
			called <- request
			return &sidecar.MailPlace{Kind: sidecar.MailPlaceLocal, Online: true}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if err := backend.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	inbox := remote.GetMail().Inbox()
	callback, results := testSidecarResultCallback()
	inbox.Wake(callback)
	select {
	case request := <-called:
		var params sidecarControlMailParams
		if json.Unmarshal(request.Params, &params) != nil || params.Network != daemon.networkId.String() || request.Method != sidecarControlMethodMailUnread {
			t.Fatalf("unexpected request: %+v", request)
		}
	case result := <-results:
		t.Fatalf("no read: %+v", result)
	case <-time.After(testSidecarTimeout):
		t.Fatal("the wake did not reach the daemon")
	}
	backend.applyStatusAt(&sidecarControlStatus{State: "online", Generation: 2, Networks: testMailSettingsNetworks(next, daemon.networkId)},
		true, false, backend.revision())
	close(release)
	select {
	case result := <-results:
		if result.Ok || result.Value != "" || result.Code != sidecarMailCodeUnavailable {
			t.Fatalf("stale daemon reply: %+v", result)
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("the wake did not finish")
	}
	if inbox.stateSha256 != [32]byte{} {
		t.Fatal("a stale reply became the last inbox snapshot")
	}
}

// The paired receiver can go away between the successful poll and the unread count. An ordinary
// read may answer from cache then, but the app cannot use those counts to announce new mail.
type testMailWakeOfflineBackend struct {
	*testMailWakeBackend
}

// The cached count was the last one this reader could obtain.
func (self *testMailWakeOfflineBackend) mailPlace(context.Context) (*sidecar.MailPlace, error) {
	return &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Online: false}, nil
}

// An offline place after the read prevents publication even when the earlier poll succeeded.
func TestMailInboxWakeRejectsCachedCountsAfterThePoll(t *testing.T) {
	backend := &testMailWakeOfflineBackend{testMailWakeBackend: &testMailWakeBackend{
		testMailReadBackend: newTestMailReadBackend(),
		wakeRead:            &sidecar.MailRemoteWakeRead{Remote: true, Moved: true},
	}}
	inbox := newTestSidecarMail(t, backend).Inbox()
	result := testMailInboxWake(t, inbox)
	if result.Ok || result.Code != sidecarMailCodeHolderOffline || result.Value != "" ||
		backend.unreadRead != 1 || inbox.stateSha256 != [32]byte{} || backend.wakes() != 1 {
		t.Fatalf("offline wake: %+v, %d reads", result, backend.unreadRead)
	}
}

// A different call can restore the daemon's online state after this read fell back to the
// sealed cache. A wake needs a positive freshness answer from its own read.
func TestMailInboxWakeChecksEachDaemonCountAfterReconnect(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 2)
	daemon.statusExtra = map[string]any{"networks": testMailSettingsNetworks(daemon.networkId, sidecar.Id{2})}
	counts := make(chan map[string]any, 5)
	counts <- map[string]any{"inboxes": 1, "fresh": false}
	counts <- map[string]any{"inboxes": 2}
	counts <- map[string]any{"inboxes": 3, "fresh": true}
	counts <- map[string]any{"inboxes": 4}
	counts <- map[string]any{"inboxes": 5, "fresh": false}
	close(counts)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailUnread:
			return <-counts, nil, true
		case sidecarControlMethodMailPlace:
			return &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Online: true}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if err := backend.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	inbox := remote.GetMail().Inbox()
	for _, code := range []string{sidecarMailCodeHolderOffline, sidecarMailCodeUnavailable} {
		result := testMailInboxWake(t, inbox)
		if result.Ok || result.Code != code || result.Value != "" || inbox.stateSha256 != [32]byte{} {
			t.Errorf("want %s without a snapshot, got %+v", code, result)
		}
	}
	result := testMailInboxWake(t, inbox)
	if state := testMailInboxWakeState(t, result); state.Inboxes != 3 {
		t.Fatalf("fresh counts: %+v", state)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(result.Value), &fields) != nil || fields["fresh"] != nil {
		t.Fatalf("unexpected app state: %s", result.Value)
	}
	// Ordinary reads still allow both older daemons and the sealed cache.
	for _, want := range []int{4, 5} {
		ordinary, err := inbox.State()
		var state sidecarMailInboxState
		var keys map[string]json.RawMessage
		if err != nil || json.Unmarshal([]byte(ordinary), &state) != nil || state.Inboxes != want ||
			json.Unmarshal([]byte(ordinary), &keys) != nil || keys["fresh"] != nil {
			t.Fatalf("ordinary state: %s, %v", ordinary, err)
		}
	}
}
