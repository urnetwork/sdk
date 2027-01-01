package sdk

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Holds every call without an answer, as a network that carries nothing does.
// `answer` answers the calls so far. Safe for concurrent use.
type heldEventSender struct {
	stateLock sync.Mutex
	eventIds  [][]string
	callbacks []func(*ClientEventsSendResult, error)
}

func (self *heldEventSender) send(events []*ClientEvent, callback func(*ClientEventsSendResult, error)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	ids := []string{}
	for _, event := range events {
		ids = append(ids, event.eventId)
	}
	self.eventIds = append(self.eventIds, ids)
	self.callbacks = append(self.callbacks, callback)
}

func (self *heldEventSender) answer() {
	self.stateLock.Lock()
	callbacks := self.callbacks
	self.callbacks = nil
	self.stateLock.Unlock()
	for _, callback := range callbacks {
		callback(&ClientEventsSendResult{}, nil)
	}
}

func (self *heldEventSender) calls() [][]string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.eventIds)
}

func heldEventQueue(sender *heldEventSender, statePath string) *ClientEventQueue {
	return newClientEventQueue(
		context.Background(),
		sender.send,
		func() bool { return true },
		nil,
		statePath,
		EventPlatformAndroid,
		"1",
		"en",
		time.Hour,
	)
}

// A host drains the queue on its ui thread as it signs out, with a bound. A
// call that gets no answer holds it no longer than that, and the answer that
// comes later still removes the events, which are not sent twice.
func TestClientEventQueueFlushAndWaitKeepsToItsBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sender := &heldEventSender{}
		q := heldEventQueue(sender, "")
		q.Add(NewConnectFirstEvent())

		start := time.Now()
		q.FlushAndWait(1500)
		connect.AssertEqual(t, 1500*time.Millisecond, time.Since(start))
		connect.AssertEqual(t, 1, q.PendingCount())

		// the call is still on its way: another drain waits for it, and sends
		// nothing again
		start = time.Now()
		q.FlushAndWait(500)
		connect.AssertEqual(t, true, time.Since(start) <= 550*time.Millisecond)
		connect.AssertEqual(t, 1, len(sender.calls()))

		sender.answer()
		synctest.Wait()
		connect.AssertEqual(t, 0, q.PendingCount())
		q.Close()
		connect.AssertEqual(t, 1, len(sender.calls()))
	})
}

// A host closes the queue on its ui thread as it signs out, exits or changes
// its network space. A call that gets no answer holds it for the close's bound
// at most. The events stay on disk with no failed call counted, however often
// that happens, and the next queue sends them under the same ids.
func TestClientEventQueueCloseKeepsToItsBound(t *testing.T) {
	const closeBound = 2 * time.Second
	statePath := filepath.Join(t.TempDir(), clientEventQueueFile)
	synctest.Test(t, func(t *testing.T) {
		sender := &heldEventSender{}
		q := heldEventQueue(sender, statePath)
		q.Add(NewConnectFirstEvent())
		closeCount := ClientEventMaxAttempts + 1
		for range closeCount {
			start := time.Now()
			q.Close()
			connect.AssertEqual(t, closeBound, time.Since(start))
			q = heldEventQueue(sender, statePath)
			connect.AssertEqual(t, 1, q.PendingCount())
			connect.AssertEqual(t, 0, q.pending[0].Attempts)
		}

		calls := sender.calls()
		connect.AssertEqual(t, closeCount, len(calls))
		for _, eventIds := range calls {
			if !slices.Equal(eventIds, calls[0]) {
				t.Fatalf("a later queue sent the event as %q, first sent as %q", eventIds, calls[0])
			}
		}
		q.Close()
	})
}
