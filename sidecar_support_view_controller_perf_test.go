//go:build !ios_extension && (!js || sidecar_page)

package sdk

// What the Support tab costs with a long conversation: 5,000 messages in 400
// items. Counts are asserted, time is not.

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Items of support's, of about 12 messages each.
func testSupportLongConversation(messageCount int) *testSupportSource {
	source := newTestSupportSource()
	source.pages = *testSupportPagesOf(messageCount*2/25, 12)
	for i := range min(messageCount%25, 12) {
		source.pages.items[0].messages = append(source.pages.items[0].messages, testSupportText(int64(13+i), "more", source.pages.items[0].updatedMillis))
	}
	return source
}

// The first rows come with one page of the core's, whatever is behind them, and
// opening makes a handful of the app's reads.
func TestSidecarSupportViewPerfOpens(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testSupportLongConversation(5000)
		tab := newTestSupport(t, ownerCtx, source, defaultSidecarSupportViewSettings())
		// it draws before anything is read
		connect.AssertEqual(t, tab.app.read().Read.State, SidecarReadLoading)
		tab.Start()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, source.pages.readCount, 1)
		connect.AssertEqual(t, len(tab.holder.rows), defaultSidecarListSettings().PageRowCount)
		if 6 < tab.app.calls() {
			t.Errorf("opening told the app %d times", tab.app.calls())
		}
		_, byteCount := tab.app.lastSnapshot()
		t.Logf("opening: %d calls, %d rows, the last snapshot %d B", tab.app.calls(), tab.holder.addedRowCount, byteCount)
	})
}

// A burst of 1,000 changes is a few reads of the source and a few of the app's,
// and the last change shows.
func TestSidecarSupportViewPerfBurst(t *testing.T) {
	source := testSupportLongConversation(5000)
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		testWindowGrown(func() int { return len(tab.holder.rows) }, func() {
			source.say(func() {})
			tab.settled()
		})
		readCount, callCount, rowCount := source.pages.readCount, tab.app.calls(), tab.holder.addedRowCount
		first := source.pages.items[0]
		for i := range 1000 {
			source.say(func() {
				item := *first
				item.messages = append(append([]sidecarSupportMessage{}, first.messages...),
					testSupportReply(100, fmt.Sprintf("reply %d", i), first.updatedMillis+int64(i)))
				source.pages.items[0] = &item
			})
			// one a millisecond, as a wake that brings many
			time.Sleep(time.Millisecond)
		}
		connect.AssertEqual(t, tab.held("message:"+first.entry+":100").Text, "reply 999")
		readCount, callCount, rowCount = source.pages.readCount-readCount, tab.app.calls()-callCount, tab.holder.addedRowCount-rowCount
		t.Logf("1,000 changes: %d reads of the source, %d of the app's, %d rows given", readCount, callCount, rowCount)
		if 12 < readCount {
			t.Errorf("1,000 changes were %d reads of the source", readCount)
		}
		if 20 < callCount {
			t.Errorf("1,000 changes told the app %d times", callCount)
		}
		if 40 < rowCount {
			t.Errorf("one row that changed was given as %d", rowCount)
		}
	})
}

// Typing gives the app no row, and costs the same whatever the conversation is.
func TestSidecarSupportViewPerfTyping(t *testing.T) {
	costs := []sidecarUpdateCost{}
	for _, messageCount := range []int{700, 5000} {
		testSupportShown(t, testSupportLongConversation(messageCount), func(t *testing.T, tab *testSupport) {
			tab.app.keepNone = true
			rowCount, callCount := tab.holder.addedRowCount, tab.app.calls()
			costs = append(costs, measureSidecarUpdate(t, func(i int) {
				text := ""
				if i%2 == 0 {
					text = "a word"
				}
				tab.SetDraft(text)
				sidecarViewSettle()
			}))
			connect.AssertEqual(t, tab.app.calls()-callCount, 240)
			connect.AssertEqual(t, tab.holder.addedRowCount, rowCount)
		})
	}
	checkSidecarUpdateCost(t, "a letter", costs[0], costs[1])
	// a letter that changes nothing the app draws is no call
	testSupportShown(t, testSupportLongConversation(700), func(t *testing.T, tab *testSupport) {
		tab.SetDraft("a")
		sidecarViewSettle()
		callCount := tab.app.calls()
		for i := range 100 {
			tab.SetDraft(fmt.Sprintf("a word %d", i))
		}
		sidecarViewSettle()
		connect.AssertEqual(t, tab.app.calls(), callCount)
	})
}

// Reading back to the first message holds a window, and costs a bounded number
// of the core's pages at each step.
func TestSidecarSupportViewPerfScroll(t *testing.T) {
	source := testSupportLongConversation(5000)
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		total := tab.settled().Counts.MessageCount
		steps := 0
		for tab.app.read().List.HasOlder {
			readCount := source.pages.readCount
			tab.SetAtNewest(false)
			tab.LoadOlder()
			tab.LoadOlder()
			sidecarViewSettle()
			if pages := source.pages.readCount - readCount; 3 < pages {
				t.Fatalf("a page of rows took %d of the core's", pages)
			}
			if limit := defaultSidecarListSettings().RowLimit; limit < len(tab.holder.rows) {
				t.Fatalf("the window has %d rows", len(tab.holder.rows))
			}
			if steps += 1; total < steps {
				t.Fatal("it does not end")
			}
		}
		connect.AssertEqual(t, tab.holder.rows[0].Key, "message:1000:1")
		t.Logf("%d messages: %d steps, %d reads of the source", total, steps, source.pages.readCount)

		// a change while the person reads there reads that place, not everything
		readCount := source.pages.readCount
		source.say(func() {})
		sidecarViewSettle()
		if pages := source.pages.readCount - readCount; 4 < pages {
			t.Errorf("a change far from it took %d of the core's pages", pages)
		}

		tab.ShowNewest()
		tab.settled()
		connect.AssertEqual(t, tab.holder.rows[len(tab.holder.rows)-1].Entry, source.pages.items[0].entry)
	})
}

// Close ends its goroutines (the bubble fails otherwise) and its calls.
func TestSidecarSupportViewPerfClose(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := testSupportLongConversation(500)
		source.delay = time.Hour
		tab := newTestSupport(t, ownerCtx, source, defaultSidecarSupportViewSettings())
		tab.Start()
		synctest.Wait()
		tab.Close()
		synctest.Wait()
		callCount := tab.app.calls()
		tab.Refresh()
		tab.SetDraft("after")
		sidecarViewSettle()
		connect.AssertEqual(t, tab.app.calls(), callCount)
		connect.AssertEqual(t, source.followed, false)
	})
}
