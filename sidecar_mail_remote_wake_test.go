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
		{&sidecar.MailOnReceiverError{}, sidecarMailCodeOnReceiver},
		{&sidecar.EvsHolderOfflineError{Err: sidecar.ErrEvsHolderOffline}, sidecarMailCodeHolderOffline},
		{sidecar.ErrMailUnbound, sidecarMailCodeUnavailable},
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
