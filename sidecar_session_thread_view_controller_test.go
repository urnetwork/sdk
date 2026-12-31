//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_view_controller_test.go -- the thread as an app follows it:
// the live end and the record are one text, to the first message, with each entry
// once, however the person scrolls and whatever is missed.

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A thread whose live end holds little, so that a short run passes its bounds.
func smallSidecarThread(settings *sidecarThreadSettings, listSettings *sidecarListSettings) {
	settings.LiveRowLimit = 24
	settings.RecordNodeCount = 7
	listSettings.RowLimit = 40
	listSettings.PageRowCount = 10
}

// Everything the thread's record and its events said, as the app should show it.
func (self *sidecarTestThread) newest(count int) []string {
	return self.texts[max(len(self.texts)-count, 0):]
}

func checkSidecarTestTail(t *testing.T, what string, app *sidecarTestThreadApp, thread *sidecarTestThread) {
	t.Helper()
	lines := app.messages()
	if len(lines) == 0 {
		t.Fatalf("%s: nothing is shown", what)
	}
	checkSidecarTestLines(t, what, lines, thread.newest(len(lines)))
}

func TestSidecarThreadScrollsBackToTheFirstMessage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		// the run goes on from another, before that one's end
		thread.before(sidecarTestThreadOldRun, 90)
		oldNodes := thread.runNodes[sidecarTestThreadOldRun]
		thread.runEnds[sidecarTestThreadRunId] = sidecarThreadRunEnd{runId: sidecarTestThreadOldRun, nodeId: oldNodes[89].nodeId}
		texts := thread.texts
		thread.before(sidecarTestThreadOldRun, 6)
		thread.texts = texts
		thread.before(sidecarTestThreadRunId, 100)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		for i := range 5 {
			thread.exchange(i, i%3)
		}
		app.Start()
		sidecarViewSettle()
		checkSidecarTestTail(t, "the first page", app, thread)
		if snapshot := app.GetSnapshot(); !snapshot.AtNewest || snapshot.Read.State != SidecarReadContent || snapshot.Follow != SidecarThreadLive || !snapshot.Running {
			t.Errorf("the thread is %s at %s", snapshot.Follow, snapshot.Read.State)
		}
		for i := range 40 {
			thread.exchange(5+i, i%3)
			sidecarViewSettle()
			checkSidecarTestTail(t, "as it goes on", app, thread)
		}
		lines, keys := app.scrollBack(t)
		checkSidecarTestLines(t, "the whole thread", lines, thread.texts)
		if app.GetSnapshot().AtNewest {
			t.Error("the first message is not the newest")
		}
		// on again, to the newest: the same rows
		seen := map[string]bool{}
		for app.GetSnapshot().List.HasNewer {
			app.LoadNewer()
			sidecarViewSettle()
			for _, row := range app.holder.rows {
				seen[row.Key] = true
			}
			if snapshot := app.GetSnapshot(); snapshot.List.Newer == SidecarListFailed {
				t.Fatal("the newer rows could not be read")
			}
		}
		checkSidecarTestTail(t, "back at the end", app, thread)
		for _, key := range keys[40:] {
			if !seen[key] {
				t.Fatalf("row %s has another key on the way back", key)
			}
		}
		app.Close()
	})
}

// The text being written comes as it is written, in one row, whose text alone
// crosses: the row crosses as it begins and as it ends.
func TestSidecarThreadWrittenTextIsAppended(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		thread.turn()
		thread.begin()
		text := ""
		var rowCount, byteCount int
		for i := range 200 {
			word := fmt.Sprintf("word %d é ", i)
			text += word
			thread.write(word)
			sidecarViewSettle()
			if shown := app.messages(); !slices.Equal(shown, []string{"answer " + text}) {
				t.Fatalf("after %d words %.200q is shown", i, shown)
			}
			if i == 0 {
				rowCount, byteCount = app.holder.addedRowCount, app.holder.textByteCount
			} else if app.holder.addedRowCount != rowCount {
				t.Fatal("the row crossed again for a word")
			}
		}
		if crossed := app.holder.textByteCount - byteCount; crossed != len(text)-len("word 0 é ") {
			t.Errorf("%d bytes crossed for %d", crossed, len(text))
		}
		thread.finish(text)
		sidecarViewSettle()
		if app.holder.textByteCount-byteCount != len(text)-len("word 0 é ") {
			t.Error("the answer's end brought its text again")
		}
		if row := app.holder.rows[0]; row.Writing || row.Kind != SidecarThreadAnswer {
			t.Error("the answer is still being written")
		}
		app.Close()
	})
}

// Words come faster than the app is told: it is told a few times, and has all.
func TestSidecarThreadFastTextIsToldTogether(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		thread.turn()
		thread.begin()
		sidecarViewSettle()
		calls := app.app.calls()
		text := strings.Builder{}
		for i := range 1000 {
			word := fmt.Sprintf("%d,", i)
			text.WriteString(word)
			thread.write(word)
			time.Sleep(time.Millisecond)
		}
		sidecarViewSettle()
		checkSidecarTestLines(t, "the text", app.messages(), []string{"answer " + text.String()})
		if now := app.app.calls() - calls; 65 < now || now < 30 {
			t.Errorf("%d calls for a second of text", now)
		}
		app.Close()
	})
}

// While the person reads older text, nothing that comes moves it, and GoToNewest
// shows what came.
func TestSidecarThreadHoldsStillWhileThePersonReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 300)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		sidecarViewSettle()
		app.SetAtNewest(false)
		for range 6 {
			app.LoadOlder()
			sidecarViewSettle()
		}
		lines := app.lines()
		for i := range 60 {
			thread.exchange(i, 1)
			sidecarViewSettle()
		}
		if !slices.Equal(app.lines(), lines) {
			t.Fatal("the rows moved under the person")
		}
		if snapshot := app.GetSnapshot(); snapshot.AtNewest || !snapshot.List.HasNewer || !snapshot.Running {
			t.Error("the thread does not say that there is more")
		}
		app.GoToNewest()
		sidecarViewSettle()
		checkSidecarTestTail(t, "the newest", app, thread)
		if last := app.messages(); last[len(last)-1] != thread.texts[len(thread.texts)-1] || !app.GetSnapshot().AtNewest {
			t.Errorf("%q is the last", last[len(last)-1])
		}
		app.Close()
	})
}

// Events that the agent's Sidecar holds no longer are read from the record: the
// text has no hole, and nothing twice.
func TestSidecarThreadMissedEventsAreReadFromTheRecord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 30)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		for i := range 4 {
			thread.exchange(i, 1)
		}
		sidecarViewSettle()
		opens := thread.openCount
		for i := range 5 {
			// the events up to the last turn are gone before the thread reads one
			thread.set(func(thread *sidecarTestThread) { thread.goneCount = 1 << 30 })
			for j := range 6 {
				thread.exchange(10*i+j+4, 2)
			}
			thread.set(func(thread *sidecarTestThread) { thread.goneCount = int(thread.start.after) })
			sidecarViewSettle()
			checkSidecarTestTail(t, "after a gap", app, thread)
		}
		if thread.openCount == opens {
			t.Error("no event was missed")
		}
		lines, _ := app.scrollBack(t)
		checkSidecarTestLines(t, "the whole thread", lines, thread.texts)
		app.Close()
	})
}

// The person redacts words that stand in the thread's older text and in its events: both are drawn again without them, and the talk
// goes on.
func TestSidecarThreadDrawsAgainWhatIsRedacted(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.say("the old gate opens to velvet")
		thread.start.leafItemId, thread.start.after = thread.leafId, uint64(len(thread.events))
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		thread.say("the new gate opens to velvet")
		sidecarViewSettle()
		if shown := strings.Join(app.messages(), "\n"); strings.Count(shown, "velvet") != 2 {
			t.Fatalf("before the redaction: %s", shown)
		}
		thread.set(func(thread *sidecarTestThread) {
			mask := func(text []byte) []byte { return bytes.ReplaceAll(text, []byte("velvet"), []byte("[redacted]")) }
			for i, event := range thread.events {
				thread.events[i] = mask(event)
			}
			for i, node := range thread.runNodes[sidecarTestThreadRunId] {
				masked := *node
				masked.item = mask(node.item)
				thread.runNodes[sidecarTestThreadRunId][i] = &masked
			}
		})
		thread.emit(sidecarTestJsonObject{"type": "redaction", "state": "redacted", "seq": 1000})
		sidecarViewSettle()
		checkSidecarTestLines(t, "after it", app.messages(), []string{"user the old gate opens to [redacted]", "user the new gate opens to [redacted]"})
		opens := thread.openCount
		thread.say("thanks")
		sidecarViewSettle()
		checkSidecarTestLines(t, "later", app.messages(), []string{"user the old gate opens to [redacted]", "user the new gate opens to [redacted]", "user thanks"})
		if thread.openCount != opens {
			t.Error("the thread was drawn once more for a redaction that it had")
		}
		app.Close()
	})
}

// The person reads older text as events are missed: it stays, and they can read on
// from it to the newest.
func TestSidecarThreadReadsOnAfterMissedEvents(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		for i := range 30 {
			thread.exchange(i, 1)
			sidecarViewSettle()
		}
		app.SetAtNewest(false)
		for range 4 {
			app.LoadOlder()
			sidecarViewSettle()
		}
		held := app.messages()
		keys := []string{}
		for _, row := range app.holder.rows {
			if row.Status == nil {
				keys = append(keys, row.Key)
			}
		}
		thread.set(func(thread *sidecarTestThread) { thread.goneCount = 1 << 30 })
		for i := range 10 {
			thread.exchange(30+i, 1)
		}
		thread.set(func(thread *sidecarTestThread) { thread.goneCount = int(thread.start.after) })
		sidecarViewSettle()
		// the lines of cost among them went, so that there is room for more after them
		if shown := app.messages(); len(shown) < len(held) || !slices.Equal(shown[:len(held)], held) {
			t.Fatalf("the rows changed from %q to %q", held, shown)
		}
		for i, key := range keys {
			if at := slices.IndexFunc(app.holder.rows, func(row *SidecarThreadRow) bool { return row.Key == key }); at < 0 {
				t.Fatalf("row %d has another key", i)
			}
		}
		at := slices.Index(thread.texts, held[0])
		read := slices.Clone(held)
		for app.GetSnapshot().List.HasNewer {
			app.LoadNewer()
			sidecarViewSettle()
			if app.GetSnapshot().List.Newer == SidecarListFailed {
				t.Fatal("the newer rows could not be read")
			}
			for _, line := range app.messages() {
				if !slices.Contains(read, line) {
					read = append(read, line)
				}
			}
		}
		checkSidecarTestLines(t, "read on", read, thread.texts[at:])
		app.Close()
	})
}

// A thread that is hidden holds nothing at the agent's Sidecar and reads nothing.
// Shown again it goes on where it was.
func TestSidecarThreadHiddenHoldsNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 12)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		thread.exchange(0, 1)
		sidecarViewSettle()
		shown := app.lines()
		if thread.heldCount != 1 {
			t.Fatalf("%d holds while it is shown", thread.heldCount)
		}
		app.Stop()
		sidecarViewSettle()
		pages := thread.pageCount
		if thread.heldCount != 0 {
			t.Fatalf("%d holds while it is hidden", thread.heldCount)
		}
		thread.exchange(1, 1)
		sidecarViewSettle()
		if !slices.Equal(app.lines(), shown) || thread.pageCount != pages {
			t.Error("a hidden thread went on")
		}
		app.Start()
		sidecarViewSettle()
		checkSidecarTestTail(t, "shown again", app, thread)
		if thread.heldCount != 1 {
			t.Errorf("%d holds once it is shown again", thread.heldCount)
		}
		app.Close()
		sidecarViewSettle()
		if thread.heldCount != 0 {
			t.Error("a closed thread holds the agent's events")
		}
	})
}

// An agent that ended leaves the thread it showed, with nothing that waits, and a
// thread opened on it later is its record.
func TestSidecarThreadEndedAgentKeepsItsThread(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 12)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		thread.exchange(0, 1)
		thread.emit(`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send it"}`)
		sidecarViewSettle()
		if app.GetSnapshot().Waiting.Len() != 1 {
			t.Fatal("the approval does not wait")
		}
		thread.set(func(thread *sidecarTestThread) { thread.closed, thread.noAgent = true, true })
		thread.emit(`{"type":"agent_settled"}`)
		sidecarViewSettle()
		snapshot := app.GetSnapshot()
		if !snapshot.Closed || snapshot.Running || snapshot.Waiting.Len() != 0 {
			t.Errorf("closed %t, running %t, %d wait", snapshot.Closed, snapshot.Running, snapshot.Waiting.Len())
		}
		checkSidecarTestLines(t, "the thread", app.messages(), thread.texts)
		if lines := app.lines(SidecarThreadLine, SidecarThreadApproval); !slices.Equal(lines, []string{"approval p1 cancelled", "line ended"}) {
			t.Errorf("%q", lines)
		}
		app.Close()

		later := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		later.Start()
		sidecarViewSettle()
		checkSidecarTestLines(t, "its record", later.messages(), thread.texts)
		if follow := later.GetSnapshot().Follow; follow != SidecarThreadRecorded {
			t.Errorf("the thread is %s", follow)
		}
		later.Close()
	})
}

// A daemon that cannot page a record shows what came since the thread opened, and
// says that there is more it cannot show.
func TestSidecarThreadOlderDaemonSaysWhatItCannotShow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.noRecord = true
		thread.before(sidecarTestThreadRunId, 12)
		thread.texts = nil
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		for i := range 30 {
			thread.exchange(i, 1)
			sidecarViewSettle()
			checkSidecarTestTail(t, "the live end", app, thread)
		}
		app.LoadOlder()
		sidecarViewSettle()
		if snapshot := app.GetSnapshot(); !snapshot.OlderUnavailable || snapshot.List.HasOlder {
			t.Errorf("older text is unavailable %t, and there is more %t", snapshot.OlderUnavailable, snapshot.List.HasOlder)
		}
		app.Close()
	})
}

// Another member signed in: nothing of the thread is left.
func TestSidecarThreadOfAnotherMemberIsForgotten(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		member := &sidecarTestMember{}
		view := newSidecarSessionThreadViewController(ownerCtx, sidecarTestThreadSource{thread}, sidecarTestThreadAgentId, "",
			defaultSidecarThreadSettings(), defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), member)
		view.Start()
		thread.exchange(0, 1)
		sidecarViewSettle()
		if view.GetSnapshot().Rows.Len() == 0 {
			t.Fatal("nothing is shown")
		}
		member.gone.Store(true)
		thread.exchange(1, 1)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Rows.Len() != 0 || snapshot.Texts.Len() != 0 || snapshot.Waiting.Len() != 0 ||
			snapshot.Running || snapshot.RunNanoUsd != 0 || snapshot.Read.State != SidecarReadNotAllowed {
			t.Errorf("%d rows are left, %s", snapshot.Rows.Len(), snapshot.Read.State)
		}
		view.Close()
	})
}

// What waits is there however long ago it was asked, also in a thread that opens
// later, since the agent's Sidecar tells it again.
func TestSidecarThreadWaitingIsShownToAThreadThatOpensLater(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		asked := `{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send it","tainted":true}`
		thread.standing = [][]byte{[]byte(asked), []byte(`{"type":"usage","model":"m","chargeNanoUsd":5,"runNanoUsd":700}`)}
		thread.exchange(0, 1)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		waiting := app.GetSnapshot().Waiting
		if waiting.Len() != 1 || waiting.Get(0).Approval.ApprovalId != "p1" || !waiting.Get(0).Untrusted {
			t.Fatalf("%d wait", waiting.Len())
		}
		thread.emit(`{"type":"approval_resolved","approvalId":"p1","state":"approved"}`)
		sidecarViewSettle()
		if app.GetSnapshot().Waiting.Len() != 0 || !slices.Equal(app.lines(SidecarThreadApproval), []string{"approval p1 approved"}) {
			t.Error("the answered approval is not in its place")
		}
		app.Close()
	})
}

// An app reads the text of what waits once, however many words come while it does.
func TestSidecarThreadWaitingRowIsReadAgainOnlyWhenItChanged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.exchange(0, 1)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		thread.emit(
			`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send it"}`,
			`{"type":"approval_pending","approvalId":"p2","kind":"send","text":"send the other"}`,
		)
		sidecarViewSettle()
		waiting := app.GetSnapshot().Waiting
		if waiting.Len() != 2 {
			t.Fatalf("%d wait", waiting.Len())
		}
		first, second := waiting.Get(0), waiting.Get(1)
		if first.Version == 0 || second.Version == 0 {
			t.Errorf("versions %d and %d", first.Version, second.Version)
		}

		version := app.GetSnapshot().Version
		thread.turn()
		thread.begin()
		thread.write("it goes on")
		sidecarViewSettle()
		snapshot := app.GetSnapshotSince(version)
		waiting = snapshot.Waiting
		if snapshot.Version == version || waiting.Len() != 2 || waiting.Get(0).Version != first.Version || waiting.Get(1).Version != second.Version {
			t.Errorf("a word changed what waits, from version %d to %d", version, snapshot.Version)
		}

		thread.emit(`{"type":"call_parked","parked":{"parked":"x","run":"r","call":"c1","tool":"send_mail","approval":"p1","waiting_on":"a person"}}`)
		sidecarViewSettle()
		waiting = app.GetSnapshot().Waiting
		if row := waiting.Get(0); row.Key != first.Key || !row.Approval.Parked || row.Version <= second.Version {
			t.Errorf("the parked approval is %+v at version %d", *row.Approval, row.Version)
		}
		if waiting.Get(1).Version != second.Version {
			t.Error("the other approval changed")
		}
		app.Close()
	})
}

// Texts kept in parts read as others do, and a tool's output by its end, with the
// whole of it a range at a time.
func TestSidecarThreadLongTextsAreReadByParts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		output := strings.Builder{}
		for i := 0; output.Len() < 300*1024; i += 1 {
			fmt.Fprintf(&output, "line %d é\n", i)
		}
		answer := strings.Repeat("a long answer é ", 5000)
		message := sidecarTestJsonObject{"role": "assistant", "content": []sidecarTestJsonObject{sidecarTestTextBlock(answer),
			{"type": "toolCall", "id": "c1", "name": "bash", "arguments": sidecarTestJsonObject{"command": "go test"}}}}
		thread.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(message), 8*1024)
		thread.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(sidecarTestJsonObject{"role": "toolResult", "toolCallId": "c1", "toolName": "bash",
			"content": []sidecarTestJsonObject{sidecarTestTextBlock("begins\n"), sidecarTestTextBlock(output.String())}}), 8*1024)
		thread.noAgent = true
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		shown := strings.Builder{}
		var tool *SidecarThreadRow
		for _, row := range app.holder.rows {
			if row.Kind == SidecarThreadAnswer {
				shown.WriteString(app.holder.texts[row.Key])
			} else {
				tool = row
			}
		}
		if shown.String() != answer || tool == nil || !tool.Tool.CanReadOutput || tool.Tool.OutputByteCount != int64(output.Len()+7) || tool.Tool.OmittedLineCount != -1 {
			t.Fatalf("%d bytes of %d are shown", shown.Len(), len(answer))
		}
		if tail := app.holder.texts[tool.Key]; !strings.HasSuffix(output.String(), tail+"\n") || strings.Count(tail, "\n") != 199 {
			t.Errorf("%.40q is the end of the output", tail)
		}
		whole := strings.Builder{}
		for offset := int64(0); ; {
			app.ReadOutput(tool.Key, offset)
			sidecarViewSettle()
			read := app.GetSnapshot().Output
			if read.State != SidecarReadContent || read.NextOffset <= offset || read.Key != tool.Key || read.Offset != offset {
				t.Fatalf("%+v", *read)
			}
			whole.WriteString(read.Text)
			if offset = read.NextOffset; offset == read.ByteCount {
				break
			}
		}
		if whole.String() != "begins\n"+output.String() {
			t.Errorf("the ranges make %d bytes", whole.Len())
		}
		app.CloseOutput()
		app.ReadOutput("no such row", 0)
		sidecarViewSettle()
		if read := app.GetSnapshot().Output; read.State != SidecarReadFailed || read.Gone != SidecarThreadGoneAway {
			t.Errorf("%+v", *read)
		}
		app.CloseOutput()
		sidecarViewSettle()
		if app.GetSnapshot().Output != nil {
			t.Error("the output is held once it is closed")
		}
		app.Close()
	})
}

// Text that is with evs alone is fetched as the person gets to it, and says so
// when it cannot be. The first page is shown before.
func TestSidecarThreadTextNotHereIsFetched(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 90)
		for i, node := range thread.runNodes[sidecarTestThreadRunId] {
			if i < 60 || i == 87 {
				thread.awayEntryIds[node.entryId] = true
			}
		}
		thread.offline = true
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		sidecarViewSettle()
		// each ask that fails reads what is held and a page more, to the list's limit, so there can be several
		if gone := app.lines(SidecarThreadGone); !slices.Equal(slices.Compact(slices.Clone(gone)), []string{"gone <away>"}) || !app.GetSnapshot().Incomplete {
			t.Fatalf("offline: %q", gone)
		}
		if thread.onlineCount == 0 {
			t.Error("the network was not asked for what is missing")
		}
		thread.set(func(thread *sidecarTestThread) { thread.offline = false })
		app.Refresh()
		sidecarViewSettle()
		if gone := app.lines(SidecarThreadGone); len(gone) != 0 || app.GetSnapshot().Incomplete {
			t.Fatalf("online: %q", gone)
		}
		lines, _ := app.scrollBack(t)
		checkSidecarTestLines(t, "the whole thread", lines, thread.texts)
		app.Close()
	})
}

// A run that another device recorded a moment ago, opened before this device read the
// vault again: the core has no page of it here, and the network is asked for it at
// once. Without the network the read failed, and Retry asks the network too.
func TestSidecarThreadOfARunNotHeardOfYetIsFetched(t *testing.T) {
	for what, offline := range map[string]bool{"online": false, "offline": true} {
		t.Run(what, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				thread := newSidecarTestThread(t)
				thread.before(sidecarTestThreadRunId, 30)
				thread.unheard, thread.offline = true, offline
				settings, listSettings := defaultSidecarThreadSettings(), defaultSidecarThreadListSettings()
				smallSidecarThread(settings, listSettings)
				app := newSidecarTestThreadAppOf(t, newSidecarSessionThreadViewController(ownerCtx, sidecarTestThreadSource{thread}, "",
					sidecarTestThreadRunId, settings, defaultSidecarViewSettings(), listSettings, nil))
				app.Start()
				sidecarViewSettle()
				if offline {
					if read := app.GetSnapshot().Read; read.State != SidecarReadFailed || read.Stale != SidecarStaleOffline || !read.CanRetry {
						t.Fatalf("without the network the thread reads %+v", *read)
					}
					thread.set(func(thread *sidecarTestThread) { thread.offline = false })
					app.Refresh()
					sidecarViewSettle()
				}
				if snapshot := app.GetSnapshot(); snapshot.Read.State != SidecarReadContent || snapshot.Follow != SidecarThreadRecorded || snapshot.Incomplete {
					t.Fatalf("the thread reads %+v, %s, incomplete %t", *snapshot.Read, snapshot.Follow, snapshot.Incomplete)
				}
				checkSidecarTestTail(t, "the newest page", app, thread)
				lines, _ := app.scrollBack(t)
				checkSidecarTestLines(t, "the whole record", lines, thread.texts)
				app.Close()
			})
		})
	}
}

// Texts that could not be fetched as the thread was opened, as on a device that has only just started, come by
// themselves once the network answers. It is asked more and more rarely until then, and not at all once it did.
func TestSidecarThreadTextNotHereIsFetchedAgainByItself(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 6)
		for _, node := range thread.runNodes[sidecarTestThreadRunId] {
			thread.awayEntryIds[node.entryId] = true
		}
		thread.offline = true
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		onlineCount := func() (count int) {
			thread.set(func(thread *sidecarTestThread) { count = thread.onlineCount })
			return
		}
		app.Start()
		sidecarViewSettle()
		if gone := app.lines(SidecarThreadGone); len(gone) == 0 || !app.GetSnapshot().Incomplete {
			t.Fatalf("offline: %q", gone)
		}
		asked := onlineCount()
		time.Sleep(10 * time.Minute)
		if more, limit := onlineCount()-asked, int(10*time.Minute/sidecarViewAgainIntervalMax)+1; more == 0 || limit < more {
			t.Errorf("the network was asked %d times in 10 minutes offline, not 1 to %d", more, limit)
		}
		// nothing asks while the thread is not shown
		app.Stop()
		sidecarViewSettle()
		asked = onlineCount()
		time.Sleep(10 * time.Minute)
		if more := onlineCount() - asked; more != 0 {
			t.Errorf("a thread that is not shown asked the network %d times", more)
		}
		app.Start()
		sidecarViewSettle()

		thread.set(func(thread *sidecarTestThread) { thread.offline = false })
		sidecarViewSettle()
		if gone := app.lines(SidecarThreadGone); len(gone) != 0 || app.GetSnapshot().Incomplete {
			t.Fatalf("online: %q", gone)
		}
		asked = onlineCount()
		time.Sleep(10 * time.Minute)
		if more := onlineCount() - asked; more != 0 {
			t.Errorf("a thread that has all its texts asked the network %d times more", more)
		}
		app.Close()
	})
}

// A source that cannot be reached leaves what is shown, is asked again more and
// more rarely, and the thread goes on when it answers.
func TestSidecarThreadGoesOnAfterTheSourceWasAway(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		thread.exchange(0, 1)
		app.Start()
		sidecarViewSettle()
		shown := app.lines()
		thread.set(func(thread *sidecarTestThread) { thread.err = errSidecarTestThreadOffline })
		thread.exchange(1, 1)
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if !slices.Equal(app.lines(), shown) || app.GetSnapshot().Follow != SidecarThreadReconnecting {
			t.Errorf("while it is away the thread is %s", app.GetSnapshot().Follow)
		}
		if 80 < thread.openCount {
			t.Errorf("it was asked %d times in ten minutes", thread.openCount)
		}
		thread.set(func(thread *sidecarTestThread) { thread.err = nil })
		sidecarViewSettle()
		checkSidecarTestLines(t, "once it is back", app.messages(), thread.texts)
		if app.GetSnapshot().Follow != SidecarThreadLive {
			t.Errorf("the thread is %s", app.GetSnapshot().Follow)
		}
		app.Close()
	})
}

// Whatever the person does while the run goes on, what is shown is a stretch of the
// text with nothing left out: the app's checks see each snapshot.
func TestSidecarThreadScrollingWhileTheRunGoesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 60)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, smallSidecarThread)
		app.Start()
		sidecarViewSettle()
		for i := range 300 {
			switch {
			case i%50 == 49:
				app.GoToNewest()
			case i%7 < 4:
				app.LoadOlder()
			default:
				app.LoadNewer()
			}
			if i%3 == 0 {
				thread.exchange(i, i%4)
			}
			// what is told by now is shown whole
			time.Sleep(time.Duration(50+i%5) * time.Millisecond)
			synctest.Wait()
			lines := app.messages()
			at := slices.Index(thread.texts, lines[0])
			if at < 0 || len(thread.texts) < at+len(lines) {
				t.Fatalf("step %d: %q begins what is shown", i, lines[0])
			}
			checkSidecarTestLines(t, fmt.Sprintf("step %d", i), lines, thread.texts[at:at+len(lines)])
		}
		app.GoToNewest()
		sidecarViewSettle()
		lines, _ := app.scrollBack(t)
		checkSidecarTestLines(t, "the whole thread", lines, thread.texts)
		app.Close()
	})
}

// A thread that opens after the run still says that the person refused a call: the record holds the call's result and not
// the approval. What came from outside cannot say it.
func TestSidecarThreadRecordedRefusalIsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		const refusal = "the outward action was refused: approval 0197aaaa-0000-4000-8000-000000000001 is denied"
		calls := []sidecarTestJsonObject{}
		for _, callId := range []string{"c1", "c2"} {
			calls = append(calls, sidecarTestJsonObject{"type": "toolCall", "id": callId, "name": "send_mail", "arguments": sidecarTestJsonObject{"name": "Sam"}})
		}
		thread.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(sidecarTestJsonObject{"role": "assistant", "content": calls}), 0)
		for i, output := range []string{refusal, "sent"} {
			thread.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(sidecarTestJsonObject{"role": "toolResult", "toolCallId": fmt.Sprintf("c%d", i+1),
				"toolName": "send_mail", "isError": i == 0, "content": []sidecarTestJsonObject{sidecarTestTextBlock(output)}}), 0)
		}
		thread.noAgent = true
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		outcomes := map[string]string{}
		for _, row := range app.holder.rows {
			if row.Tool != nil {
				outcomes[row.Tool.CallId] = row.Tool.State + " " + row.Tool.ParkedOutcome
			}
		}
		if len(outcomes) != 2 || outcomes["c1"] != SidecarThreadToolFailed+" denied" || outcomes["c2"] != SidecarThreadToolDone+" " {
			t.Errorf("the calls are %v", outcomes)
		}
		app.Close()
	})
}

// A session of another device that can't be followed here, as any on ur.io, is shown
// from the member's vault to its first message. It says that it is a record, and
// offers nothing to tell the agent.
func TestSidecarThreadOfAnotherDeviceIsItsRecord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 200)
		settings, listSettings := defaultSidecarThreadSettings(), defaultSidecarThreadListSettings()
		smallSidecarThread(settings, listSettings)
		app := newSidecarTestThreadAppOf(t, newSidecarSessionThreadViewController(ownerCtx, sidecarTestThreadSource{thread}, "",
			sidecarTestThreadRunId, settings, defaultSidecarViewSettings(), listSettings, nil))
		if can := *app.GetSnapshot().Can; can != (SidecarThreadCan{}) {
			t.Errorf("before it opens it can %+v", can)
		}
		app.Start()
		sidecarViewSettle()
		checkSidecarTestTail(t, "the newest page", app, thread)
		snapshot := app.GetSnapshot()
		if snapshot.Follow != SidecarThreadRecorded || *snapshot.Can != (SidecarThreadCan{}) || snapshot.Running || snapshot.Waiting.Len() != 0 ||
			snapshot.RunId != sidecarTestThreadRunId || snapshot.LinkErrorId != "" || snapshot.Read.State != SidecarReadContent {
			t.Errorf("%s of %s can %+v, running %t, %q, %s", snapshot.Follow, snapshot.RunId, *snapshot.Can, snapshot.Running, snapshot.LinkErrorId, snapshot.Read.State)
		}
		lines, _ := app.scrollBack(t)
		checkSidecarTestLines(t, "the whole record", lines, thread.texts)
		if thread.heldCount != 0 {
			t.Error("an agent's events are held for a record")
		}
		app.Close()
	})
}

// A row names the entries that the record keeps of it, which is what erases it: a message is one, and a tool's row is
// the answer that called it with what the tool gave back.
func TestSidecarThreadRowsNameTheirEntries(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 3)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		entryIds := []string{}
		for _, node := range thread.runNodes[sidecarTestThreadRunId] {
			entryIds = append(entryIds, node.entryId)
		}
		want := map[string]string{
			SidecarThreadUser:   entryIds[0],
			SidecarThreadAnswer: entryIds[1],
			SidecarThreadTool:   entryIds[1] + "," + entryIds[2],
		}
		seen := 0
		for _, row := range app.holder.rows {
			if entry, ok := want[row.Kind]; ok {
				seen += 1
				if row.EntryIds != entry || row.RunId != sidecarTestThreadRunId {
					t.Errorf("the %s row names %q of %s, not %q", row.Kind, row.EntryIds, row.RunId, entry)
				}
			}
		}
		if seen != len(want) {
			t.Errorf("%d rows of %d", seen, len(want))
		}
		app.Close()
	})
}
