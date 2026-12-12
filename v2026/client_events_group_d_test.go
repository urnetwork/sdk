package sdk

// The server stores a client event once by the id it carries (POST
// /client/events event_id), and writes a landing click's events once by the
// click's id (POST /onboarding/click click_id). The queue sends a batch again
// when its answer was lost, after a restart too and joined by new events, and
// an app retries a click, so every send of an event, and of a click, must carry
// the id its first send did. These build against the sdk before the ids, where
// they fail: no send carried one.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The event ids each send of a queue carried, as the wire json names them.
type groupDTestEventSends struct {
	stateLock sync.Mutex
	sends     [][]string
	// how many of the next sends get no answer
	loseCount int
}

func groupDTestWireEventId(t *testing.T, event *ClientEvent) string {
	t.Helper()
	b, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		EventId string `json:"event_id"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		t.Fatal(err)
	}
	return wire.EventId
}

func (self *groupDTestEventSends) sender(t *testing.T) clientEventSender {
	return func(events []*ClientEvent, callback func(*ClientEventsSendResult, error)) {
		eventIds := make([]string, len(events))
		for i, event := range events {
			eventIds[i] = groupDTestWireEventId(t, event)
		}
		lost := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.sends = append(self.sends, eventIds)
			if 0 < self.loseCount {
				self.loseCount -= 1
				return true
			}
			return false
		}()
		if lost {
			callback(nil, errors.New("synthetic lost answer"))
			return
		}
		callback(&ClientEventsSendResult{Accepted: len(events)}, nil)
	}
}

func (self *groupDTestEventSends) sent() [][]string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.sends)
}

func groupDTestQueue(ctx context.Context, sends clientEventSender, statePath string) *ClientEventQueue {
	return newClientEventQueue(ctx, sends, func() bool { return true }, nil, statePath, EventPlatformAndroid, "2026.12.10", "en", time.Hour)
}

// A batch whose answer was lost is sent again after the app restarts, joined
// by an event added meanwhile: the events of the first send carry the ids they
// were first sent with, and the new event an id of its own.
func TestClientEventQueueResendCarriesEachEventsId(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), clientEventQueueFile)
	sends := &groupDTestEventSends{loseCount: 1}
	ctx, cancel := context.WithCancel(context.Background())
	q := groupDTestQueue(ctx, sends.sender(t), statePath)
	q.Add(NewOnboardingStepShownEvent("welcome", 0, 100))
	q.Add(NewOnboardingStepShownEvent("permissions", 1, 200))
	// sent, and its answer lost
	q.flushOnce()
	q.Add(NewOnboardingStepShownEvent("done", 2, 300))
	// the app is killed; it starts again and reads the pending events
	cancel()
	<-q.done
	restarted := groupDTestQueue(context.Background(), sends.sender(t), statePath)
	defer restarted.Close()
	restarted.flushOnce()

	sent := sends.sent()
	if len(sent) != 2 || len(sent[0]) != 2 || len(sent[1]) != 3 {
		t.Fatalf("sends %v, want the batch of two and then the three", sent)
	}
	first, again := sent[0], sent[1]
	if first[0] == "" || first[1] == "" || first[0] == first[1] {
		t.Fatalf("the first send carried event ids %q, want one of its own for each event", first)
	}
	if again[0] != first[0] || again[1] != first[1] {
		t.Fatalf("the resend carried %q for the events first sent as %q", again[:2], first)
	}
	if again[2] == "" || slices.Contains(first, again[2]) {
		t.Fatalf("the event added after the first send carried %q", again[2])
	}
}

// The events an older sdk saved carry no id: the queue names each when it
// reads them and keeps the names on disk before any send, so an app killed
// during that send sends them again under the same ids.
func TestClientEventQueueNamesTheEventsAnOlderSdkSaved(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), clientEventQueueFile)
	older := `[{"event":{"name":"onboarding.step.shown","at":"2026-12-10T10:00:00Z","platform":"android","props":{"step":"welcome","index":0,"elapsed_ms":100}},"attempts":1},` +
		`{"event":{"name":"onboarding.step.shown","at":"2026-12-10T10:00:01Z","platform":"android","props":{"step":"permissions","index":1,"elapsed_ms":200}},"attempts":1}]`
	if err := os.WriteFile(statePath, []byte(older), 0600); err != nil {
		t.Fatal(err)
	}
	savedEventIds := func() []string {
		data, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		var pending []*queuedClientEvent
		if err := json.Unmarshal(data, &pending); err != nil {
			t.Fatal(err)
		}
		eventIds := []string{}
		for _, q := range pending {
			eventIds = append(eventIds, groupDTestWireEventId(t, q.Event))
		}
		return eventIds
	}

	sends := &groupDTestEventSends{}
	ctx, cancel := context.WithCancel(context.Background())
	q := groupDTestQueue(ctx, sends.sender(t), statePath)
	// read, and not sent yet: the app is killed here
	saved := savedEventIds()
	cancel()
	<-q.done
	if len(saved) != 2 || saved[0] == "" || saved[1] == "" || saved[0] == saved[1] {
		t.Fatalf("the queue kept event ids %q on disk for the events an older sdk saved", saved)
	}
	restarted := groupDTestQueue(context.Background(), sends.sender(t), statePath)
	defer restarted.Close()
	restarted.flushOnce()
	if sent := sends.sent(); len(sent) != 1 || !slices.Equal(sent[0], saved) {
		t.Fatalf("sends %v, want the saved events under their ids %q", sent, saved)
	}
}

// A click whose request got no answer is retried with the same args: it
// carries the click's id again, and the next click an id of its own.
func TestOnboardingClickRetryCarriesItsClickId(t *testing.T) {
	var stateLock sync.Mutex
	clickIds := []string{}
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/onboarding/click" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var click struct {
			ClickId string `json:"click_id"`
		}
		json.Unmarshal(body, &click)
		clickCount := func() int {
			stateLock.Lock()
			defer stateLock.Unlock()
			clickIds = append(clickIds, click.ClickId)
			return len(clickIds)
		}()
		if clickCount == 1 {
			http.Error(w, "synthetic failure", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"step":"connect","destination":"onboarding/connect"}`)
	}))
	click := func(args *OnboardingClickArgs) error {
		callback, results := connect.NewBlockingApiCallback[*OnboardingClickResult](context.Background())
		api.OnboardingClick(args, callback)
		return awaitApiResult(t, results, "the click never answered").Error
	}
	args := &OnboardingClickArgs{Token: "synthetic-token"}

	if err := click(args); err == nil {
		t.Fatal("the failed click answered")
	}
	if err := click(args); err != nil {
		t.Fatalf("the click's retry failed: %v", err)
	}
	if err := click(&OnboardingClickArgs{Token: "synthetic-token"}); err != nil {
		t.Fatalf("the next click failed: %v", err)
	}

	stateLock.Lock()
	defer stateLock.Unlock()
	if len(clickIds) != 3 || clickIds[0] == "" || clickIds[1] != clickIds[0] || clickIds[2] == "" || clickIds[2] == clickIds[0] {
		t.Fatalf("click ids %q, want the retry to repeat the first click's id and the next click to carry its own", clickIds)
	}
}
