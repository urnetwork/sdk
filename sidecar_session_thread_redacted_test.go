//go:build !ios_extension && !js && !sidecar_http

package sdk

// What an open thread shows once the person redacted a value (sidecar_session_thread_redacted.go). Synthetic values only.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarTestRedactedValue  = "heron-Q7w2mZ4tLk9sVb31"
	sidecarTestRedactedMarker = "[REDACTED:redact:0a1b2c3d]"
)

// The value is redacted: the run's record and the events that are kept have its marker, and no word of a message that is
// being written. Not named redact: a source that embeds the thread would be a sidecarThreadRedactedSource by it, and the view
// would redact the value itself.
func (self *sidecarTestThread) redactValue() {
	self.lock.Lock()
	defer self.lock.Unlock()
	masked := func(text string) string {
		return strings.ReplaceAll(text, sidecarTestRedactedValue, sidecarTestRedactedMarker)
	}
	for runId, nodes := range self.runNodes {
		shown := []*sidecarThreadNode{}
		for _, node := range nodes {
			copied := *node
			copied.item = []byte(masked(string(node.item)))
			shown = append(shown, &copied)
		}
		self.runNodes[runId] = shown
	}
	for i, event := range self.events {
		if self.events[i] = []byte(masked(string(event))); strings.Contains(string(event), `"type":"message_update"`) {
			self.events[i] = []byte(`{"type":"nothing"}`)
		}
	}
	for i, event := range self.standing {
		self.standing[i] = []byte(masked(string(event)))
	}
	for i, text := range self.texts {
		self.texts[i] = masked(text)
	}
	self.shownPart = masked
}

// All that the app holds of the thread.
func (self *sidecarTestThreadApp) held(t *testing.T) string {
	t.Helper()
	held, err := json.Marshal([]any{self.holder.rows, self.holder.texts, self.GetSnapshot()})
	if err != nil {
		t.Fatal(err)
	}
	return string(held)
}

func checkSidecarTestRedacted(t *testing.T, what string, app *sidecarTestThreadApp, thread *sidecarTestThread, count int) {
	t.Helper()
	held := app.held(t)
	if strings.Contains(held, sidecarTestRedactedValue) {
		t.Fatalf("%s: the app holds the value: %s", what, held)
	}
	if shown := strings.Count(held, sidecarTestRedactedMarker); shown < count {
		t.Fatalf("%s: the app shows %d markers, want %d: %s", what, shown, count, held)
	}
	checkSidecarTestLines(t, what, app.messages(), thread.texts)
}

func checkSidecarTestShowsValue(t *testing.T, app *sidecarTestThreadApp, count int) {
	t.Helper()
	if held := app.held(t); strings.Count(held, sidecarTestRedactedValue) < count {
		t.Fatalf("before the redaction the app shows the value less than %d times, so its going proves nothing: %s", count, held)
	}
}

// The value stands in a question, an answer, an output that the person has opened, a card that waits on them and the message
// that is being written. The agent's Sidecar masks what it keeps and says so: the open thread then shows the marker in each
// place, goes on, and is read again once for each redaction.
func TestSidecarThreadDrawsARedactedValuesMarker(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.exchange(0, 1)
		thread.turn()
		thread.say("use " + sidecarTestRedactedValue)
		thread.begin()
		thread.finish("I use "+sidecarTestRedactedValue, "opened")
		thread.call("opened", "it says "+sidecarTestRedactedValue)
		thread.set(func(thread *sidecarTestThread) {
			thread.standing = append(thread.standing, []byte(`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send `+sidecarTestRedactedValue+`"}`))
		})
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		tool := slices.IndexFunc(app.holder.rows, func(row *SidecarThreadRow) bool { return row.Tool != nil && row.Tool.CallId == "opened" })
		if tool < 0 {
			t.Fatalf("the call isn't shown: %q", app.lines())
		}
		app.ReadOutput(app.holder.rows[tool].Key, 0)
		thread.begin()
		thread.write("so " + sidecarTestRedactedValue)
		sidecarViewSettle()
		checkSidecarTestShowsValue(t, app, 6)

		thread.redactValue()
		thread.emit(sidecarTestJsonObject{"type": "redaction", "state": "redacted", "seq": 1000})
		sidecarViewSettle()
		if output := app.GetSnapshot().Output; output == nil || output.State != SidecarReadContent || output.Text != "it says "+sidecarTestRedactedMarker {
			t.Fatalf("the open output reads %+v", output)
		}
		if waiting := app.GetSnapshot().Waiting; waiting.Len() != 1 || !strings.Contains(app.held(t), "send "+sidecarTestRedactedMarker) {
			t.Fatalf("%d cards wait: %s", waiting.Len(), app.held(t))
		}
		thread.finish("so " + sidecarTestRedactedMarker)
		thread.exchange(1, 1)
		sidecarViewSettle()
		checkSidecarTestRedacted(t, "after the redaction", app, thread, 6)
		if openCount := func() (count int) {
			thread.set(func(thread *sidecarTestThread) { count = thread.openCount })
			return
		}(); openCount != 2 {
			t.Errorf("the thread was opened %d times, want once and once again", openCount)
		}
		app.Close()
	})
}

// A run without an agent here, whose events are nobody's: its source counts the redactions.
type sidecarTestRedactedSource struct {
	sidecarTestThreadSource
	lock  sync.Mutex
	count int
	told  chan struct{}
	err   error
}

func (self *sidecarTestRedactedSource) set(count int, err error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.count, self.err = count, err
	close(self.told)
	self.told = make(chan struct{})
}

func (self *sidecarTestRedactedSource) awaitRedacted(ctx context.Context, runId string, count int) (int, error) {
	for {
		self.lock.Lock()
		now, err, told := self.count, self.err, self.told
		self.lock.Unlock()
		if err != nil || now != count {
			return now, err
		}
		select {
		case <-told:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

// The record of a run is read again at a redaction, at once while it is shown, as it is shown again where it was hidden, and
// also where the count could not be read for a while.
func TestSidecarThreadOfARecordDrawsARedactedValuesMarker(t *testing.T) {
	for what, redact := range map[string]func(app *sidecarTestThreadApp, redact func(), source *sidecarTestRedactedSource){
		"shown": func(app *sidecarTestThreadApp, redact func(), source *sidecarTestRedactedSource) {
			redact()
			source.set(1, nil)
		},
		"hidden": func(app *sidecarTestThreadApp, redact func(), source *sidecarTestRedactedSource) {
			app.Stop()
			sidecarViewSettle()
			redact()
			source.set(1, nil)
			sidecarViewSettle()
			app.Start()
		},
		"away": func(app *sidecarTestThreadApp, redact func(), source *sidecarTestRedactedSource) {
			source.set(0, errSidecarTestThreadOffline)
			sidecarViewSettle()
			redact()
			source.set(1, nil)
			sidecarViewSettle()
		},
	} {
		t.Run(what, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				thread := newSidecarTestThread(t)
				thread.before(sidecarTestThreadRunId, 6)
				thread.say("use " + sidecarTestRedactedValue)
				thread.finish("I use "+sidecarTestRedactedValue, "opened")
				thread.result("opened", "it says "+sidecarTestRedactedValue, 0)
				source := &sidecarTestRedactedSource{sidecarTestThreadSource: sidecarTestThreadSource{thread}, told: make(chan struct{})}
				app := newSidecarTestThreadAppOf(t, newSidecarSessionThreadViewController(ownerCtx, source, "", sidecarTestThreadRunId,
					defaultSidecarThreadSettings(), defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), nil))
				app.Start()
				sidecarViewSettle()
				checkSidecarTestShowsValue(t, app, 3)
				redact(app, thread.redactValue, source)
				sidecarViewSettle()
				checkSidecarTestRedacted(t, what, app, thread, 3)
				app.Close()
			})
		})
	}
}

// The link to another device brings nothing of it again: what it brought is masked here, and the thread shows it so.
func TestSidecarLinkThreadDrawsARedactedValuesMarker(t *testing.T) {
	for _, harnessId := range []string{sidecarTestLinkDevice, sidecarTestLinkEnclave} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			host := newSidecarTestLinkHost(t, harnessId)
			host.shown = func(event *sidecar.HarnessEvent) *sidecar.HarnessEvent {
				encoded, err := event.Json()
				if err != nil {
					t.Error(err)
					return nil
				}
				shown := &sidecar.HarnessEvent{}
				if err := json.Unmarshal([]byte(strings.ReplaceAll(string(encoded), sidecarTestRedactedValue, sidecarTestRedactedMarker)), shown); err != nil {
					t.Error(err)
					return nil
				}
				return shown
			}
			thread := host.thread
			thread.exchange(0, 1)
			thread.turn()
			thread.say("use " + sidecarTestRedactedValue)
			thread.begin()
			thread.finish("I use "+sidecarTestRedactedValue, "opened")
			thread.call("opened", "it says "+sidecarTestRedactedValue)
			app, _ := host.app(t, ownerCtx, nil)
			app.Start()
			sidecarTestPass(time.Second)
			checkSidecarTestShowsValue(t, app, 3)

			thread.redactValue()
			host.set(func(host *sidecarTestLinkHost) { host.redactedCount += 1 })
			sidecarTestPass(time.Minute)
			checkSidecarTestRedacted(t, harnessId, app, thread, 3)
			thread.exchange(1, 1)
			sidecarTestPass(time.Minute)
			checkSidecarTestRedacted(t, harnessId+", later", app, thread, 3)
			host.set(func(host *sidecarTestLinkHost) {
				if host.openCount != 1 {
					t.Errorf("%s: the session was opened %d times", harnessId, host.openCount)
				}
			})
			app.Close()
		})
	}
}

// A range with a marker in it stands for as many bytes as the value had: a long message is whole, and an output is read on
// from where its range ended.
func TestSidecarThreadReadsOnAfterARedactedRange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		// a value in each range alone, as the fake source masks a range by itself
		line := "0123456789 " + sidecarTestRedactedValue + " 9876543210\n"
		text := strings.Repeat(line, 40)
		thread.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(sidecarTestUserMessage(text)), 100)
		thread.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(sidecarTestJsonObject{"role": "assistant",
			"content": []sidecarTestJsonObject{{"type": "toolCall", "id": "opened", "name": "bash", "arguments": sidecarTestJsonObject{"command": "ls"}}}}), 0)
		thread.result("opened", text, 100)
		thread.noAgent = true
		thread.redactValue()
		want := strings.ReplaceAll(text, sidecarTestRedactedValue, sidecarTestRedactedMarker)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, func(settings *sidecarThreadSettings, _ *sidecarListSettings) {
			settings.OutputByteCount = 3 * len(line)
		})
		app.Start()
		sidecarViewSettle()
		tool := slices.IndexFunc(app.holder.rows, func(row *SidecarThreadRow) bool { return row.Tool != nil })
		if said := strings.Join(app.lines(SidecarThreadUser), ""); said != "user "+want || tool < 0 {
			t.Fatalf("the message reads %q", said)
		}
		whole, rangeCount := strings.Builder{}, 0
		for offset := int64(0); ; rangeCount++ {
			app.ReadOutput(app.holder.rows[tool].Key, offset)
			sidecarViewSettle()
			read := app.GetSnapshot().Output
			if read.State != SidecarReadContent || read.NextOffset != min(offset+int64(3*len(line)), int64(len(text))) {
				t.Fatalf("the range at %d: %+v", offset, *read)
			}
			whole.WriteString(read.Text)
			if offset = read.NextOffset; offset == read.ByteCount {
				break
			}
		}
		if whole.String() != want {
			t.Errorf("%d ranges make %q", rangeCount, whole.String())
		}
		app.Close()
	})
}
