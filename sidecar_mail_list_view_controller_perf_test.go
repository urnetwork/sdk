//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_list_view_controller_perf_test.go -- what a list of mail costs
// over a mailbox of 100,000 messages to 20 inboxes: the reads it makes, what a
// change crosses, and what it keeps.

import (
	"context"
	"fmt"
	"testing"
	"time"
)

const (
	testMailPerfCount      = 100000
	testMailPerfInboxCount = 20
)

// A mailbox of count messages, spread over 20 inboxes, one in 2000 a group's.
func newTestMailPerfBox(count int) *testMailbox {
	box := newTestMailbox(count)
	mailAt := box.mailAt
	addresses := []string{}
	for i := range testMailPerfInboxCount {
		address := fmt.Sprintf("sam%d@net.example", i)
		addresses = append(addresses, address)
		box.book.addresses = append(box.book.addresses, &sidecarDeskAddress{
			address: address, kind: sidecarDeskKindId, known: true, mine: true,
			sidecarDeskPreference: sidecarDeskPreference{inAllInboxes: true, notify: true},
		})
		box.unread.addresses[address] = 1
	}
	box.mailAt = func(i int) *sidecarDeskMail {
		mail := mailAt(i)
		if i%2000 == 1000 {
			mail.address = testMailFamily
			mail.repoId = testMailGroup
		} else {
			mail.address = addresses[i%len(addresses)]
		}
		return mail
	}
	return box
}

func newTestMailPerfList(t *testing.T, ownerCtx context.Context, box *testMailbox) *testMailList {
	return newTestMailListWith(t, ownerCtx, box, defaultSidecarMailListSettings())
}

// The first snapshot with mail takes one page, whatever the mailbox holds.
func TestMailListOpensWithOnePage(t *testing.T) {
	for _, count := range []int{100, testMailPerfCount} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailPerfBox(count)
			list := newTestMailPerfList(t, ownerCtx, box)
			defer list.Close()
			now := list.act(list.ShowAllInboxes, list.Start)
			if now.List.Count != 50 || !now.List.HasOlder {
				t.Errorf("it opens with %+v", now.List)
			}
			if got := testMailRequestText(box.takeRequests()); got != "inbox 50" || testMailHeld(box, &box.bookReads) != 1 || testMailHeld(box, &box.unreadReads) != 1 {
				t.Errorf("of %d messages it asks for %s, the book %d times and the counts %d times", count, got, testMailHeld(box, &box.bookReads), testMailHeld(box, &box.unreadReads))
			}
			// the page, the book and the counts may each be told of
			if calls := list.app.calls(); 5 < calls {
				t.Errorf("opening told the app %d times", calls)
			}
		})
	}
}

// A message changed elsewhere costs the same with 1,000 messages and 100,000: one
// read of the window that shows, and one row crossing.
func TestMailListChangeCostsNoMoreInALargeMailbox(t *testing.T) {
	cost := func(count int) sidecarUpdateCost {
		var cost sidecarUpdateCost
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailPerfBox(count)
			list := newTestMailPerfList(t, ownerCtx, box)
			defer list.Close()
			list.act(list.ShowAllInboxes, list.Start)
			for range 4 {
				// each read holds a page more, up to a window
				box.tell(false)
				list.act()
			}
			list.app.keepNone = true
			box.takeRequests()
			rowCount := list.holder.addedRowCount
			updateCount := 0
			cost = measureSidecarUpdate(t, func(i int) {
				updateCount += 1
				box.change(3, func(mail *sidecarDeskMail) { mail.seen = !mail.seen })
				box.tell(false)
				sidecarViewSettle()
			})
			if requests := box.takeRequests(); len(requests) != updateCount {
				t.Errorf("%d changes took %d reads", updateCount, len(requests))
			}
			if crossed := list.holder.addedRowCount - rowCount; crossed != updateCount {
				t.Errorf("%d changes of a row crossed %d rows", updateCount, crossed)
			}
			if list.holder.resetCount != 1 {
				t.Errorf("the whole list crossed %d times", list.holder.resetCount)
			}
		})
		return cost
	}
	checkSidecarUpdateCost(t, "a message changed elsewhere", cost(1000), cost(testMailPerfCount))
}

// Mail that comes in a flood is read out a few times and told of a few times.
func TestMailListCoalescesAFlood(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailPerfBox(testMailPerfCount)
		list := newTestMailPerfList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		box.takeRequests()
		calls := list.app.calls()
		// 10,000 messages in two seconds
		for range 200 {
			for range 50 {
				box.do(func() { box.count += 1; box.timeMillis += 1000 })
				box.tell(false)
			}
			time.Sleep(10 * time.Millisecond)
		}
		list.act()
		if got := testMailNumber(list.holder.rows[0].Key); got != testMailPerfCount+10000 {
			t.Errorf("the newest is %d", got)
		}
		// a refresh in 250 ms, each read of up to a window
		if reads := len(box.takeRequests()); 12 < reads {
			t.Errorf("the flood took %d reads", reads)
		}
		if told := list.app.calls() - calls; 30 < told {
			t.Errorf("the flood told the app %d times", told)
		}
	})
}

// Going back through 20,000 messages holds a window of them, and its places.
func TestMailListHoldsAWindowOfTheMailbox(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailPerfBox(testMailPerfCount)
		list := newTestMailPerfList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		list.app.keepNone = true
		box.takeRequests()
		const pageCount = 400
		for range pageCount {
			list.act(list.LoadOlder)
			if 200 < len(list.holder.rows) {
				t.Fatalf("it holds %d rows", len(list.holder.rows))
			}
		}
		if reads := len(box.takeRequests()); reads != pageCount {
			t.Errorf("%d pages took %d reads", pageCount, reads)
		}
		if first := testMailNumber(list.holder.rows[0].Key); testMailPerfCount-pageCount*50+list.settings.List.RowLimit < first {
			t.Errorf("after %d pages the window begins at %d", pageCount, first)
		}
		list.pages.stateLock.Lock()
		markCount := len(list.pages.marks)
		list.pages.stateLock.Unlock()
		if list.settings.Pages.MarkCount < markCount {
			t.Errorf("%d places are remembered", markCount)
		}
		// a page forward again reads few pages, wherever the person is
		list.act(list.LoadNewer)
		if reads := len(box.takeRequests()); 6 < reads {
			t.Errorf("a page forward took %d reads", reads)
		}
	})
}

// A group's 50 messages of 100,000 come a bounded look at a time.
func TestMailListLooksForAFewAmongMany(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailPerfBox(testMailPerfCount)
		list := newTestMailPerfList(t, ownerCtx, box)
		defer list.Close()
		now := list.act(func() { list.ShowGroup(testMailFamily, testMailGroup) }, list.Start)
		looks := len(box.takeRequests())
		if looks != 1 || now.List.Count == 0 {
			t.Errorf("it opens after %d looks with %d messages", looks, now.List.Count)
		}
		for now.List.HasOlder {
			if now.Paused {
				t.Fatal("it asks whether to look further with mail in every look")
			}
			now = list.act(list.LoadOlder)
			if asked := len(box.takeRequests()); list.settings.Pages.EmptyPageCount < asked {
				t.Fatalf("one page took %d looks", asked)
			}
			looks += 1
			if testMailPerfCount/box.scanCount+2 < looks {
				t.Fatalf("the whole mailbox took %d looks", looks)
			}
		}
		if now.List.Count != testMailPerfCount/2000 {
			t.Errorf("it found %d messages", now.List.Count)
		}
	})
}
