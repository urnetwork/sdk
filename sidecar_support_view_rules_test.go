//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The rules of the Support tab, ported from Android's SupportPresentationTest,
// and its rows as a windowed list's source.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/urnetwork/connect"
)

func testSupportText(seq int64, text string, atMillis int64) sidecarSupportMessage {
	return sidecarSupportMessage{seq: seq, from: "you", tier: "human", text: text, atMillis: atMillis}
}

func testSupportReply(seq int64, text string, atMillis int64) sidecarSupportMessage {
	return sidecarSupportMessage{seq: seq, from: "support", tier: "human", reply: true, text: text, atMillis: atMillis}
}

// An item whose last activity is its last message.
func testSupportItem(entry string, status string, messages ...sidecarSupportMessage) *sidecarSupportItem {
	item := &sidecarSupportItem{entry: entry, status: status, messages: messages}
	for _, message := range messages {
		item.updatedMillis = max(item.updatedMillis, message.atMillis)
	}
	return item
}

func TestSidecarSupportSender(t *testing.T) {
	for _, test := range []struct {
		message   sidecarSupportMessage
		senderId  string
		agentName string
	}{
		{sidecarSupportMessage{from: "you", tier: "human"}, SidecarSupportSenderYou, ""},
		{sidecarSupportMessage{from: "support", tier: "human", reply: true}, SidecarSupportSenderSupport, ""},
		{sidecarSupportMessage{from: "app", tier: "auto"}, SidecarSupportSenderAutomatic, ""},
		{sidecarSupportMessage{from: "coder", tier: "agent"}, SidecarSupportSenderAgent, "coder"},
		{sidecarSupportMessage{from: "coder", tier: "released"}, SidecarSupportSenderAgentApproved, "coder"},
		// an agent's name never reads as the person or as support
		{sidecarSupportMessage{from: "you", tier: "agent"}, SidecarSupportSenderAgent, "you"},
		{sidecarSupportMessage{from: "you", tier: "released"}, SidecarSupportSenderAgentApproved, "you"},
		{sidecarSupportMessage{from: "support", tier: "agent"}, SidecarSupportSenderAgent, "support"},
		{sidecarSupportMessage{from: "coder", tier: "human"}, SidecarSupportSenderAgent, "coder"},
	} {
		senderId, agentName := sidecarSupportSender(&test.message)
		connect.AssertEqual(t, senderId, test.senderId)
		connect.AssertEqual(t, agentName, test.agentName)
	}
}

func TestSidecarSupportStatus(t *testing.T) {
	settings := defaultSidecarSupportViewSettings()
	for _, test := range []struct {
		status       string
		fixedIn      string
		statusId     string
		fixedVersion string
	}{
		{"received", "", SidecarSupportStatusReceived, ""},
		{"in_progress", "", SidecarSupportStatusInProgress, ""},
		{"wont_fix", "", SidecarSupportStatusNotPlanned, ""},
		{"closed", "", SidecarSupportStatusClosed, ""},
		{"fixed", "next", SidecarSupportStatusFixedNext, ""},
		{"fixed", "2026.12.22+1", SidecarSupportStatusFixedIn, "2026.12.22+1"},
		{"fixed", "", SidecarSupportStatusFixed, ""},
		// a server's date is no version
		{"fixed", "server 2026-12-22", SidecarSupportStatusFixed, ""},
		{"fixed", "1.2.3.4.5.6.7.8.9.10.11.12.13.14.15", SidecarSupportStatusFixed, ""},
		// one this build does not know shows none
		{"triaged", "", "", ""},
	} {
		statusId, fixedVersion := sidecarSupportStatus(test.status, test.fixedIn, settings)
		connect.AssertEqual(t, statusId, test.statusId)
		connect.AssertEqual(t, fixedVersion, test.fixedVersion)
	}
}

func TestSidecarSupportItemRows(t *testing.T) {
	settings := defaultSidecarSupportViewSettings()
	item := testSupportItem("41", "in_progress",
		testSupportText(1, "it stops", 1000),
		testSupportText(2, "again", 2000),
		testSupportReply(3, "thank you", 3000),
		// support moved it, with nothing said
		testSupportReply(4, " ", 4000),
	)
	item.messages[1].bundle = &sidecarSupportBundleFacts{eventCount: 212, byteCount: 4096}
	item.messages[2].unread = true
	rows := sidecarSupportItemRows(item, settings)
	connect.AssertEqual(t, len(rows), 3)
	keys := map[string]bool{}
	for i, row := range rows {
		keys[row.Key] = true
		connect.AssertEqual(t, row.Entry, "41")
		connect.AssertEqual(t, row.CanReply, true)
		connect.AssertEqual(t, row.CanDelete, true)
		// the number and the status are on the last row alone
		connect.AssertEqual(t, row.EndsItem, i == 2)
		if 0 < i {
			connect.AssertEqual(t, 0 < compareSidecarSupportRows(row, rows[i-1]), true)
		}
	}
	connect.AssertEqual(t, len(keys), 3)
	connect.AssertEqual(t, []bool{rows[0].ShowsSender, rows[1].ShowsSender, rows[2].ShowsSender}, []bool{true, false, true})
	connect.AssertEqual(t, rows[1].HasBundle, true)
	connect.AssertEqual(t, rows[1].BundleEventCount, int64(212))
	connect.AssertEqual(t, rows[2].StatusId, SidecarSupportStatusInProgress)
	connect.AssertEqual(t, rows[2].Unread, true)
	connect.AssertEqual(t, rows[0].StatusId, "")
}

func TestSidecarSupportItemWithNothingToReadShowsItsNumber(t *testing.T) {
	item := &sidecarSupportItem{entry: "7", status: "closed", updatedMillis: 5}
	rows := sidecarSupportItemRows(item, defaultSidecarSupportViewSettings())
	connect.AssertEqual(t, len(rows), 1)
	connect.AssertEqual(t, rows[0].KindId, SidecarSupportRowItem)
	connect.AssertEqual(t, rows[0].EndsItem, true)
	connect.AssertEqual(t, rows[0].StatusId, SidecarSupportStatusClosed)
}

func TestSidecarSupportOutboxRow(t *testing.T) {
	for _, test := range []struct {
		stateId    string
		holdId     string
		canResend  bool
		canDiscard bool
	}{
		{SidecarSupportOutboxSending, "", false, false},
		{SidecarSupportOutboxApproval, "", false, false},
		{SidecarSupportOutboxNotSent, "", true, true},
		// what this device will not send as it stands is written anew
		{SidecarSupportOutboxNotSent, "new_draft_required", false, true},
	} {
		row := sidecarSupportOutboxRow(&sidecarSupportOutboxMessage{
			clientRef: "ref", entry: "41", stateId: test.stateId, holdId: test.holdId, createdMillis: 9, text: "hello",
		})
		connect.AssertEqual(t, row.OutboxId, test.stateId)
		connect.AssertEqual(t, row.Entry, "41")
		connect.AssertEqual(t, row.CanResend, test.canResend)
		connect.AssertEqual(t, row.CanDiscard, test.canDiscard)
		// nothing of support's can be done with what it does not hold
		connect.AssertEqual(t, row.CanReply, false)
		connect.AssertEqual(t, row.CanDelete, false)
		connect.AssertEqual(t, row.EndsItem, false)
	}
}

func TestSidecarSupportRefusal(t *testing.T) {
	for _, code := range []string{
		"support_off", "support_paused", "rate_limited", "support_queue_full", "too_long", "hidden_text",
		"file_refused", "not_found", "no_host", "release_off",
	} {
		refusalId, detail := sidecarSupportRefusal(code, "the core's line")
		connect.AssertEqual(t, refusalId, code)
		connect.AssertEqual(t, detail, "")
	}
	refusalId, detail := sidecarSupportRefusal("some_new_one", "the core's line")
	connect.AssertEqual(t, refusalId, SidecarSupportRefusedOther)
	connect.AssertEqual(t, detail, "the core's line")
}

// Pages of items as the core gives them: newest first, the outbox with the
// first page, and a cursor to the next.
type testSupportPages struct {
	// newest first
	items     []*sidecarSupportItem
	outbox    []*sidecarSupportOutboxMessage
	readCount int
	// cursors of an earlier reading, which it takes no more
	refusesCursors bool
}

func (self *testSupportPages) page(ctx context.Context, cursor string, itemCount int, status string) (*sidecarSupportItemPage, error) {
	self.readCount += 1
	start := 0
	if cursor != "" {
		if self.refusesCursors {
			self.refusesCursors = false
			return nil, &sidecarReadError{id: sidecarSupportCursorRefused}
		}
		var err error
		if start, err = strconv.Atoi(cursor); err != nil {
			return nil, err
		}
	}
	page := &sidecarSupportItemPage{}
	if cursor == "" {
		page.outbox = self.outbox
	}
	for i := start; i < len(self.items); i += 1 {
		if status != "" && self.items[i].status != status {
			continue
		}
		if len(page.items) == itemCount {
			page.cursor = strconv.Itoa(i)
			break
		}
		page.items = append(page.items, self.items[i])
	}
	return page, nil
}

func testSupportPagesOf(itemCount int, messageCount int) *testSupportPages {
	pages := &testSupportPages{}
	for i := itemCount - 1; 0 <= i; i -= 1 {
		messages := []sidecarSupportMessage{}
		for j := range messageCount {
			messages = append(messages, testSupportText(int64(j+1), fmt.Sprintf("message %d of %d", j, i), int64(1000*(i+1)+j)))
		}
		status := "received"
		if i%10 == 0 {
			status = "fixed"
		}
		pages.items = append(pages.items, testSupportItem(strconv.Itoa(1000+i), status, messages...))
	}
	return pages
}

func testSupportRowKeys(rows []*SidecarSupportRow) []string {
	keys := []string{}
	for _, row := range rows {
		keys = append(keys, row.Key)
	}
	return keys
}

// Reads every row toward older ones, then back toward newer ones, a page at a
// time: each is read once, in order, at a bounded number of the core's pages.
func TestSidecarSupportRowsPageBothWays(t *testing.T) {
	pages := testSupportPagesOf(70, 3)
	pages.outbox = []*sidecarSupportOutboxMessage{
		{clientRef: "b", stateId: SidecarSupportOutboxSending, createdMillis: 20, text: "second"},
		{clientRef: "a", stateId: SidecarSupportOutboxNotSent, createdMillis: 10, text: "first"},
	}
	settings := defaultSidecarSupportViewSettings()
	source := &sidecarSupportRowSource{items: pages, settings: settings}

	read := func(older bool, from *SidecarSupportRow) []*SidecarSupportRow {
		rows := []*SidecarSupportRow{}
		for {
			readCount := pages.readCount
			page, err := source.readPage(t.Context(), &sidecarPageRequest[SidecarSupportRow]{from: from, older: older, rowCount: 50})
			connect.AssertEqual(t, err, nil)
			if 4 < pages.readCount-readCount {
				t.Errorf("one page of rows took %d of the core's", pages.readCount-readCount)
			}
			if !older {
				// a page has the row nearest the one asked from first or last as the list
				// takes it: put it in one order here
				slices.SortFunc(page.rows, compareSidecarSupportRows)
			}
			rows = append(rows, page.rows...)
			if !page.more {
				return rows
			}
			from = page.rows[len(page.rows)-1]
		}
	}

	older := read(true, nil)
	connect.AssertEqual(t, len(older), 212)
	connect.AssertEqual(t, testSupportRowKeys(older[:3]), []string{"outbox:b", "outbox:a", "message:1069:3"})
	connect.AssertEqual(t, older[211].Key, "message:1000:1")

	newer := read(false, older[211])
	slices.Reverse(older)
	connect.AssertEqual(t, testSupportRowKeys(newer), testSupportRowKeys(older[1:]))

	// the oldest rows again, for a person who reads there
	readCount := pages.readCount
	page, err := source.readPage(t.Context(), &sidecarPageRequest[SidecarSupportRow]{inclusive: true, rowCount: 50})
	connect.AssertEqual(t, err, nil)
	slices.SortFunc(page.rows, compareSidecarSupportRows)
	connect.AssertEqual(t, testSupportRowKeys(page.rows), testSupportRowKeys(older[:50]))
	connect.AssertEqual(t, page.more, true)
	connect.AssertEqual(t, pages.readCount-readCount <= 3, true)
}

func TestSidecarSupportRowsFilterAndSearch(t *testing.T) {
	pages := testSupportPagesOf(70, 3)
	pages.outbox = []*sidecarSupportOutboxMessage{{clientRef: "a", stateId: SidecarSupportOutboxNotSent, text: "message waits"}}
	source := &sidecarSupportRowSource{items: pages, settings: defaultSidecarSupportViewSettings()}
	read := func(filter sidecarSupportFilter) []*SidecarSupportRow {
		source.setFilter(filter)
		page, err := source.readPage(t.Context(), &sidecarPageRequest[SidecarSupportRow]{older: true, rowCount: 50})
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, page.more, false)
		return page.rows
	}

	// a status is an item's, which what waits here has none of
	fixed := read(sidecarSupportFilter{status: "fixed"})
	connect.AssertEqual(t, len(fixed), 21)
	connect.AssertEqual(t, testSupportRowKeys(read(sidecarSupportFilter{query: "MESSAGE 1 of 5"})), []string{
		"message:1059:2", "message:1058:2", "message:1057:2", "message:1056:2", "message:1055:2",
		"message:1054:2", "message:1053:2", "message:1052:2", "message:1051:2", "message:1050:2", "message:1005:2",
	})
	connect.AssertEqual(t, testSupportRowKeys(read(sidecarSupportFilter{query: "#1042"})), []string{"message:1042:3", "message:1042:2", "message:1042:1"})
	connect.AssertEqual(t, testSupportRowKeys(read(sidecarSupportFilter{query: "waits"})), []string{"outbox:a"})
	connect.AssertEqual(t, len(read(sidecarSupportFilter{status: "fixed", query: "#1041"})), 0)
}

// A cursor of an earlier reading is refused: the pages are read again from the
// first, and the rows are the same.
func TestSidecarSupportRowsAfterARefusedCursor(t *testing.T) {
	pages := testSupportPagesOf(70, 3)
	source := &sidecarSupportRowSource{items: pages, settings: defaultSidecarSupportViewSettings()}
	read := func(from *SidecarSupportRow) *sidecarPage[SidecarSupportRow] {
		page, err := source.readPage(t.Context(), &sidecarPageRequest[SidecarSupportRow]{from: from, older: true, rowCount: 90})
		connect.AssertEqual(t, err, nil)
		return page
	}
	first := read(nil)
	second := read(first.rows[89])
	pages.refusesCursors = true
	again := read(first.rows[89])
	connect.AssertEqual(t, pages.refusesCursors, false)
	connect.AssertEqual(t, testSupportRowKeys(again.rows), testSupportRowKeys(second.rows))
}
