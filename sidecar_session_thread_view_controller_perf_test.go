//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_view_controller_perf_test.go -- what a thread costs with
// 50,000 entries behind it. A word costs the word, the first page a page, and an
// open thread its bounds, whatever the length.

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	sidecarTestThreadShort = 100
	sidecarTestThreadLong  = 50000
)

// A run with count entries behind it, and a turn that began.
func newSidecarTestLongThread(t *testing.T, count int) *sidecarTestThread {
	thread := newSidecarTestThread(t)
	thread.before(sidecarTestThreadRunId, count)
	thread.texts = nil
	return thread
}

// The first page of a run of 50,000 entries reads a page of its record.
func TestSidecarThreadFirstPageCost(t *testing.T) {
	for _, count := range []int{sidecarTestThreadShort, sidecarTestThreadLong} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			thread := newSidecarTestLongThread(t, count)
			app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
			app.app.keepNone = false
			app.Start()
			sidecarViewSettle()
			if rows := len(app.holder.rows); rows != 50 || 2 < thread.pageCount || 128 < thread.nodeCount {
				t.Errorf("%d rows of %d entries took %d pages with %d entries", rows, count, thread.pageCount, thread.nodeCount)
			}
			first, _ := app.app.lastSnapshot()
			cost := sidecarBindingCostOf(t, first)
			t.Logf("the first page of %d entries: %d entries read, %s", count, thread.nodeCount, cost)
			if 40*1024 < cost.jsonByteCount {
				t.Errorf("%d B for 50 rows", cost.jsonByteCount)
			}
			app.Close()
		})
	}
}

// A word of an answer costs the same with 100 entries behind it and with 50,000,
// and with much of the answer written, and crosses as that word.
func TestSidecarThreadDeltaCost(t *testing.T) {
	const word = "twelve more bytes "
	cost := func(count int, writtenByteCount int) (cost sidecarUpdateCost) {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			thread := newSidecarTestLongThread(t, count)
			app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
			app.Start()
			// the live end is as full as it gets
			for i := range 60 {
				thread.exchange(i, 1)
			}
			thread.turn()
			thread.begin()
			if 0 < writtenByteCount {
				thread.write(strings.Repeat(strings.Repeat("a line of the answer ", 4)+"\n", writtenByteCount/85))
			}
			thread.write("The answer: ")
			sidecarViewSettle()
			delta := string(thread.json(sidecarTestDelta(0, "text_delta", word)))
			// the source's own list grows before the measure
			thread.set(func(thread *sidecarTestThread) { thread.events = slices.Grow(thread.events, 1000) })
			// what crosses is counted and not kept: the app here joins its texts as strings, which copies all of a
			// row's for each word, and its bill is not the thread's
			rowCount, byteCount, crossed := 0, 0, 0
			app.app.apply = func(snapshot *SidecarThreadSnapshot) {
				rowCount += len(snapshot.Rows.getAll())
				for _, edit := range snapshot.Texts.getAll() {
					if !edit.Append {
						t.Errorf("a text crosses whole again, %d bytes", len(edit.Text))
					}
					byteCount += len(edit.Text)
				}
			}
			cost = measureSidecarUpdate(t, func(i int) {
				thread.emit(delta)
				sidecarViewSettle()
				crossed += len(word)
			})
			if byteCount != crossed || rowCount != 0 {
				t.Errorf("%d bytes and %d rows crossed for %d bytes", byteCount, rowCount, crossed)
			}
			app.Close()
		})
		return cost
	}
	short := cost(sidecarTestThreadShort, 0)
	// the same word at one size costs between 6.5 and 8.2 KB from one run to the next, which is no growth with the size
	short.byteCount += 2048
	checkSidecarUpdateCost(t, "a word with 5,000 entries", short, cost(5000, 0))
	checkSidecarUpdateCost(t, "a word with 50,000 entries", short, cost(sidecarTestThreadLong, 0))
	checkSidecarUpdateCost(t, "a word after 1 MiB of the answer", short, cost(sidecarTestThreadShort, 1024*1024))
}

// The heap in use once all that can go has gone.
func sidecarTestHeapByteCount() int64 {
	runtime.GC()
	runtime.GC()
	stats := runtime.MemStats{}
	runtime.ReadMemStats(&stats)
	return int64(stats.HeapAlloc)
}

// An open thread that was read from its end to its first message and back, while
// the run goes on with long answers, holds its bounds. The app's own copy of the
// rows and the texts counts too.
func TestSidecarThreadHoldsItsBounds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestLongThread(t, sidecarTestThreadLong)
		before := sidecarTestHeapByteCount()
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		check := func(what string) {
			t.Helper()
			window := app.current().window.rows
			textByteCount := 0
			for _, row := range window {
				textByteCount += row.text.byteCount
			}
			rowCount, liveByteCount, noteCount := app.live.held()
			settings := defaultSidecarThreadSettings()
			if 200 < len(window) || 3*1024*1024/2 < textByteCount || settings.LiveRowLimit < rowCount || settings.LiveTextByteLimit < liveByteCount ||
				settings.NoteLimit < noteCount || settings.EntryLimit < len(app.live.itemPlaces) {
				t.Fatalf("%s: %d rows with %d B in the window, %d with %d B at the live end, %d notes",
					what, len(window), textByteCount, rowCount, liveByteCount, noteCount)
			}
		}
		pages := 0
		for app.GetSnapshot().List.HasOlder {
			app.LoadOlder()
			sidecarViewSettle()
			if pages += 1; pages%100 == 0 {
				check("scrolling back")
			}
		}
		if first := app.lines()[0]; first != "user old question 0" {
			t.Fatalf("%q is the first message", first)
		}
		check("at the first message")
		back := sidecarTestHeapByteCount()
		app.GoToNewest()
		// 40 MiB of answers
		eventByteCount := int64(0)
		for i := range 640 {
			thread.turn()
			thread.begin()
			thread.finish(strings.Repeat(fmt.Sprintf("answer %d is long. ", i), 64*1024/19))
			sidecarViewSettle()
			if i%40 == 0 {
				check("as it goes on")
			}
		}
		check("at the end")
		// what the source holds is not the thread's
		thread.set(func(thread *sidecarTestThread) {
			for _, node := range thread.runNodes[sidecarTestThreadRunId][sidecarTestThreadLong:] {
				eventByteCount += int64(cap(node.item))
				node.item = nil
			}
			clear(thread.events)
			thread.texts = nil
		})
		end := sidecarTestHeapByteCount()
		t.Logf("%d pages back, %d KiB held at the first message and %d KiB after %d KiB of answers",
			pages, (back-before)/1024, (end-before)/1024, eventByteCount/1024)
		// the core's log of one turn is 4 MiB of the 8
		if limit := int64(4 * 1024 * 1024); limit < back-before || limit < end-before {
			t.Errorf("an open thread holds %d B, and %d B after long answers", back-before, end-before)
		}
		runtime.KeepAlive(thread)
		app.Close()
	})
}

// A page with a 10 MiB output reads its end.
func TestSidecarThreadLongOutputCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 2)
		output := strings.Repeat("a line of the output\n", 10*1024*1024/21)
		thread.recordIn(sidecarTestThreadRunId, sidecarTestMessageEntry(sidecarTestJsonObject{"role": "toolResult", "toolCallId": "call1", "toolName": "read",
			"content": []sidecarTestJsonObject{sidecarTestTextBlock(output)}}), 8*1024)
		thread.noAgent = true
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		if len(app.holder.rows) != 3 || 128*1024 < thread.partByteCount {
			t.Errorf("%d rows took %d B of the output", len(app.holder.rows), thread.partByteCount)
		}
		// before the read, which counts on another goroutine
		read := thread.partByteCount
		app.ReadOutput(app.holder.rows[2].Key, 5*1024*1024)
		sidecarViewSettle()
		if output := app.GetSnapshot().Output; output.State != SidecarReadContent || 64*1024 < thread.partByteCount-read {
			t.Errorf("a range is %s and took %d B", output.State, thread.partByteCount-read)
		}
		app.Close()
	})
}

// A run that streams for a minute tells the app no more than it can draw, and a
// thread at which nothing happens asks and tells nothing.
func TestSidecarThreadCallsOfAStream(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestLongThread(t, sidecarTestThreadShort)
		app := newSidecarTestThreadApp(t, ownerCtx, thread, nil)
		app.Start()
		sidecarViewSettle()
		calls, reads := app.app.calls(), thread.pageCount
		time.Sleep(time.Hour)
		synctest.Wait()
		if app.app.calls() != calls || thread.pageCount != reads {
			t.Errorf("a quiet hour took %d calls and %d reads", app.app.calls()-calls, thread.pageCount-reads)
		}
		thread.turn()
		thread.begin()
		for range 30 * 60 {
			// the core's 30 events a second
			time.Sleep(time.Second / 30)
			thread.write("more of the answer ")
		}
		sidecarViewSettle()
		if now := app.app.calls() - calls; 30*60+5 < now || thread.pageCount != reads {
			t.Errorf("a minute of text took %d calls and %d reads", now, thread.pageCount-reads)
		}
		app.Close()
	})
}

func BenchmarkSidecarThreadDelta(b *testing.B) {
	for _, writtenByteCount := range []int{0, 1024 * 1024} {
		b.Run(fmt.Sprintf("%dB", writtenByteCount), func(b *testing.B) {
			live := newSidecarThreadLive(defaultSidecarThreadSettings())
			live.begin(&sidecarThreadStart{runId: sidecarTestThreadRunId})
			event := func(text string) []*sidecarThreadEvent {
				return []*sidecarThreadEvent{{Type: sidecarThreadEventMessageUpdate, AssistantMessageEvent: &sidecarThreadDelta{Type: "text_delta", Delta: text}}}
			}
			live.apply(event(strings.Repeat("a line of the answer\n", writtenByteCount/21)))
			word := event("a word ")
			b.ReportAllocs()
			for b.Loop() {
				live.apply(word)
			}
		})
	}
}
