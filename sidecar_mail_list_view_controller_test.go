//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_list_view_controller_test.go -- the lists of mail (B3, B4, B14
// and B20) over a mailbox of the test's own: what each asks for, a group's
// proof, older and newer mail, what the person changes, and the races between
// them.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A list, an app that follows it, and the mailbox behind it.
type testMailList struct {
	*SidecarMailListViewController
	t      *testing.T
	box    *testMailbox
	desk   *sidecarMailDesk
	app    *sidecarTestApp[SidecarMailListSnapshot]
	holder sidecarTestHolder[SidecarMailRow]
}

func newTestMailList(t *testing.T, ownerCtx context.Context, box *testMailbox) *testMailList {
	settings := defaultSidecarMailListSettings()
	settings.List.PageRowCount = 3
	settings.List.RowLimit = 6
	settings.List.RefreshInterval = 0
	settings.Pages.EmptyPageCount = 2
	return newTestMailListWith(t, ownerCtx, box, settings)
}

func newTestMailListWith(t *testing.T, ownerCtx context.Context, box *testMailbox, settings *sidecarMailListSettings) *testMailList {
	desk := newSidecarMailDesk(ownerCtx, box, defaultSidecarMailDeskSettings())
	return newTestMailListOn(t, ownerCtx, box, desk, settings)
}

func newTestMailListOn(
	t *testing.T,
	ownerCtx context.Context,
	box *testMailbox,
	desk *sidecarMailDesk,
	settings *sidecarMailListSettings,
) *testMailList {
	self := &testMailList{
		SidecarMailListViewController: newSidecarMailListViewController(ownerCtx, box, desk, settings),
		t:                             t,
		box:                           box,
		desk:                          desk,
	}
	self.app = &sidecarTestApp[SidecarMailListSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarMailListSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarMailListSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			days := 0
			for _, day := range snapshot.Days.getAll() {
				days += day.Count
			}
			if days != snapshot.List.Count {
				t.Errorf("the days hold %d rows of %d", days, snapshot.List.Count)
			}
		},
	}
	self.AddListener(self)
	return self
}

func (self *testMailList) MailListChanged() {
	self.app.changed()
}

// Runs calls of the controller and waits until the app has all that came of
// them.
func (self *testMailList) act(calls ...func()) *SidecarMailListSnapshot {
	self.t.Helper()
	for _, call := range calls {
		call()
	}
	sidecarViewSettle()
	return self.now()
}

func (self *testMailList) now() *SidecarMailListSnapshot {
	return self.app.read()
}

// The messages the app holds, by their numbers: the newest has the highest.
func (self *testMailList) numbers() string {
	numbers := []string{}
	for _, row := range self.holder.rows {
		numbers = append(numbers, fmt.Sprint(testMailNumber(row.Key)))
	}
	return strings.Join(numbers, " ")
}

func (self *testMailList) check(what string, numbers string) {
	self.t.Helper()
	if got := self.numbers(); got != numbers {
		self.t.Errorf("%s: the list holds %q, not %q", what, got, numbers)
	}
}

func (self *testMailList) row(n int) *SidecarMailRow {
	for _, row := range self.holder.rows {
		if row.Key == testMailId(n) {
			return row
		}
	}
	return nil
}

func testMailRequestText(requests []sidecarDeskMailRequest) string {
	texts := []string{}
	for _, request := range requests {
		text := request.folder
		if 0 < len(request.addresses) {
			text += " to " + strings.Join(request.addresses, "+")
		}
		if request.category != "" {
			text += " in " + request.category
		}
		if request.cursor != "" {
			text += " on"
		}
		texts = append(texts, fmt.Sprintf("%s %d", text, request.limit))
	}
	return strings.Join(texts, ", ")
}

// A source without the mail tools, as ur.io's page, offers none for any inbox.
func TestMailListOffersNoToolsItHasNot(t *testing.T) {
	for _, noTools := range []bool{false, true} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			box := newTestMailbox(4)
			box.book.noTools = noTools
			list := newTestMailList(t, ownerCtx, box)
			defer list.Close()
			for _, address := range []string{testMailSam, testMailFamily} {
				if now := list.act(list.Start, func() { list.ShowInbox(address) }); now.Address != address || now.CanManage && noTools {
					t.Errorf("without tools %t, %s is %+v", noTools, address, now)
				}
			}
			if now := list.act(func() { list.ShowInbox(testMailSam) }); now.CanManage == noTools {
				t.Errorf("without tools %t, its own inbox offers them: %t", noTools, now.CanManage)
			}
		})
	}
}

func TestMailListAsksForWhatItShows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(4)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		if now := list.act(list.Start); now.Place != SidecarMailListNone || len(box.takeRequests()) != 0 {
			t.Errorf("a list of nothing shows %+v", now)
		}

		asks := func(what string, asked string, call func()) *SidecarMailListSnapshot {
			t.Helper()
			box.takeRequests()
			now := list.act(call)
			if got := testMailRequestText(box.takeRequests()); got != asked {
				t.Errorf("%s asks for %q", what, got)
			}
			return now
		}
		now := asks("All inboxes", "inbox 3", list.ShowAllInboxes)
		list.check("All inboxes", "4 3 2")
		if now.Name != "" || now.Unread.Count != 5 || !now.List.HasOlder {
			t.Errorf("All inboxes is %+v", now)
		}
		chips := []string{}
		for _, chip := range now.Chips.getAll() {
			chips = append(chips, chip.Name)
		}
		if got := strings.Join(chips, " "); got != "sam@ admin@ family@" {
			t.Errorf("it can be narrowed to %s", got)
		}
		if list.row(4).InboxName != "sam@" {
			t.Errorf("a message is tagged %q", list.row(4).InboxName)
		}

		now = asks("a chip", "inbox to family@net.example 3", func() { list.Narrow(testMailFamily) })
		if now.Chip != testMailFamily || now.Address != "" || now.Read.State != SidecarReadEmpty {
			t.Errorf("a chip shows %+v", now)
		}
		asks("an address that is no chip", "", func() { list.Narrow("other@net.example") })
		asks("no chip", "inbox 3", func() { list.Narrow("") })

		now = asks("an inbox", "inbox to sam@net.example 3", func() { list.ShowInbox(testMailSam) })
		if now.Name != "sam@" || now.InboxKind != SidecarMailInboxMain || now.Unread.Count != 5 || !now.CanManage || now.Chips.Len() != 0 {
			t.Errorf("an inbox is %+v", now)
		}
		if list.row(4).InboxName != "" {
			t.Errorf("a message of one inbox is tagged %q", list.row(4).InboxName)
		}
		now = asks("a folder", "archive to sam@net.example 3", func() { list.ShowFolder(SidecarMailFolderArchive) })
		if now.Unread != nil {
			t.Error("the Inbox folder's count shows over another")
		}
		asks("a folder nobody knows", "", func() { list.ShowFolder("drafts") })

		now = asks("a category", "inbox in otter-52 3", func() { list.ShowCategory("otter-52") })
		if now.Name != "Corner Shop" || now.Unread.Count != 2 || now.CanManage {
			t.Errorf("a category is %+v", now)
		}
		if now = list.act(func() { list.ShowCategory("heron-11") }); now.Category != "otter-52" || now.Unread.Count != 2 {
			t.Errorf("a category by an earlier label is %+v", now)
		}
		asks("the same list again", "", func() { list.ShowCategory("heron-11") })
		// each address it has had, the current one first (B14)
		chips = []string{}
		for _, chip := range now.Chips.getAll() {
			chips = append(chips, chip.Name)
		}
		if got := strings.Join(chips, " "); got != "otter-52 heron-11" || now.Chip != "" || now.Address != "" {
			t.Errorf("a category is narrowed to %q, by %q", got, now.Chip)
		}
		now = asks("an earlier address of it", "inbox to shop@heron-11.net.example 3", func() { list.Narrow("shop@heron-11.net.example") })
		if now.Chip != "shop@heron-11.net.example" || now.Category != "otter-52" || now.Unread != nil {
			t.Errorf("an earlier address of a category is %+v", now)
		}
		asks("an address that is not its", "", func() { list.Narrow(testMailSam) })
		// by the label it was opened with, which is any of them
		asks("all of them", "inbox in heron-11 3", func() { list.Narrow("") })
		list.app.checkGiven()
	})
}

func TestMailListReadsOnlyWhatChangedSinceItShowed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(4)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.ShowAllInboxes()
		if list.act(); len(box.takeRequests()) != 0 || testMailHeld(box, &box.bookReads) != 0 {
			t.Error("a hidden list was read")
		}
		if list.act(list.Start); len(box.takeRequests()) != 1 || testMailHeld(box, &box.bookReads) != 1 {
			t.Error("a list that shows is read once")
		}

		// the desk is held by another screen, so what changes is heard meanwhile
		other := list.desk.follow(func() {})
		defer other.Close()
		if list.act(list.Stop, list.Start); len(box.takeRequests()) != 0 {
			t.Error("a list that did not change was read again")
		}
		list.act(list.Stop)
		box.do(func() { box.count = 5; box.timeMillis += 1000 })
		box.tell(false)
		if list.act(); len(box.takeRequests()) != 0 {
			t.Error("a hidden list was read")
		}
		list.act(list.Start)
		list.check("a list that changed while it was hidden", "5 4 3 2 1")

		// with no screen at all nothing is heard, so it is read again
		other.Close()
		list.act(list.Stop)
		listenCount := 0
		box.do(func() { listenCount = len(box.listens) })
		if listenCount != 0 {
			t.Error("the mail is still listened to")
		}
		box.takeRequests()
		if list.act(list.Start); len(box.takeRequests()) != 1 {
			t.Error("a list shown after nothing was heard is read once")
		}

		// a burst is one read out and one after it
		box.takeRequests()
		box.do(func() { box.delay = time.Second })
		for range 1000 {
			box.tell(false)
		}
		if list.act(); 2 < len(box.takeRequests()) {
			t.Error("a burst of changes was read one by one")
		}
	})
}

func TestMailListSaysWhyItCannotShow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(4)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		box.do(func() { box.mailErr = &sidecarReadError{id: SidecarMailErrorNoMail} })
		now := list.act(list.ShowAllInboxes, list.Start)
		if now.Read.State != SidecarReadFailed || now.Read.ErrorId != SidecarMailErrorNoMail || !now.Read.CanRetry {
			t.Errorf("mail that has not started is %+v", now.Read)
		}
		box.do(func() { box.mailErr = nil })
		list.act(list.Refresh)
		list.check("a retry", "4 3 2")

		// a failed refresh takes nothing away, and is old
		box.do(func() { box.mailErr = &sidecarReadError{id: "EVS_HOLDER_OFFLINE", offline: true} })
		box.tell(false)
		now = list.act()
		list.check("a failed refresh", "4 3 2")
		if now.Read.State != SidecarReadContent || now.Read.Stale != SidecarStaleOffline || now.Read.UpdatedAtMillis == 0 {
			t.Errorf("a list whose receiver is away is %+v", now.Read)
		}
		box.do(func() { box.mailErr = nil })
		if now = list.act(list.Stop, list.Start); now.Read.Stale != SidecarStaleNone {
			t.Errorf("a list shown again after a failure is %+v", now.Read)
		}

		// mail that is another device's is not this one's to keep showing
		box.do(func() {
			box.mailErr = &sidecarReadError{state: SidecarReadUnavailable, id: "MAIL_ON_RECEIVER"}
			book := *box.book
			book.place = &sidecarDeskPlace{mode: "elsewhere", receiver: "sam-laptop", offers: []string{"pair"}}
			box.book = &book
		})
		box.tell(true)
		box.tell(false)
		now = list.act()
		if now.Read.State != SidecarReadUnavailable || now.List.Count != 0 {
			t.Errorf("mail on another device is %+v with %d rows", now.Read, now.List.Count)
		}
		if now.Receiver == nil || now.Receiver.Name != "sam-laptop" || !now.Receiver.CanPair || now.Receiver.CanStoreIndexer {
			t.Errorf("its receiver is %+v", now.Receiver)
		}
		box.do(func() { box.mailErr = nil })
		list.act(list.Refresh)
		list.check("mail that is here again", "4 3 2")

		box.do(func() { box.unreadable = 1 })
		if now = list.act(list.Refresh); !now.Unreadable {
			t.Error("mail this device cannot read goes unsaid")
		}
	})
}

func TestMailListGoesBackAndForth(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(20)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		list.check("the newest", "20 19 18")
		list.act(list.LoadOlder)
		list.check("one page back", "20 19 18 17 16 15")
		now := list.act(list.LoadOlder)
		list.check("two pages back", "17 16 15 14 13 12")
		if !now.List.HasNewer || !now.List.HasOlder {
			t.Errorf("the window is %+v", now.List)
		}
		list.act(list.LoadOlder, list.LoadOlder)
		for range 6 {
			now = list.act(list.LoadOlder)
		}
		list.check("the oldest", "6 5 4 3 2 1")
		if now.List.HasOlder {
			t.Error("there is more past the oldest")
		}
		list.act(list.LoadNewer)
		list.check("a page forward", "9 8 7 6 5 4")

		// what comes meanwhile takes nothing the person reads
		list.SetAtNewest(false)
		box.do(func() { box.count = 21; box.timeMillis += 1000 })
		box.change(21-7, func(mail *sidecarDeskMail) { mail.seen = true })
		box.tell(false)
		list.act()
		list.check("new mail while reading back", "9 8 7 6 5 4")
		if list.row(7).Unread || !list.row(8).Unread {
			t.Error("a message read elsewhere still shows as unread")
		}
		for range 6 {
			now = list.act(list.LoadNewer)
		}
		list.check("the newest again", "21 20 19 18 17 16")
		if now.List.HasNewer {
			t.Error("there is more before the newest")
		}
		list.act(list.LoadOlder, func() { sidecarViewSettle() }, list.LoadOlder, func() { sidecarViewSettle() }, list.GoToNewest)
		list.check("straight to the newest", "21 20 19")
		list.app.checkGiven()
	})
}

// A walk through the whole of a mailbox and back meets every message once, in
// order, with more places read from than are remembered.
func TestMailListWalksTheWholeMailbox(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		const count = 500
		box := newTestMailbox(count)
		settings := defaultSidecarMailListSettings()
		settings.List.PageRowCount = 5
		settings.List.RowLimit = 12
		settings.Pages.MarkCount = 16
		list := newTestMailListWith(t, ownerCtx, box, settings)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		walk := func(load func(), more func(window *SidecarListWindow) bool) {
			t.Helper()
			seen := map[int]bool{}
			for step := 0; ; step += 1 {
				rows := list.holder.rows
				for i, row := range rows {
					n := testMailNumber(row.Key)
					seen[n] = true
					if 0 < i && testMailNumber(rows[i-1].Key) != n+1 {
						t.Fatalf("after %d steps %d follows %d", step, n, testMailNumber(rows[i-1].Key))
					}
				}
				if !more(list.now().List) {
					break
				}
				if count < step {
					t.Fatal("the walk has no end")
				}
				list.act(load)
			}
			if len(seen) != count {
				t.Errorf("the walk met %d messages of %d", len(seen), count)
			}
		}
		walk(list.LoadOlder, func(window *SidecarListWindow) bool { return window.HasOlder })
		walk(list.LoadNewer, func(window *SidecarListWindow) bool { return window.HasNewer })
	})
}

func TestMailListLooksThroughOtherMailABit(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		// one message in 10 is the family's, and a page looks at 4 of them
		box := newTestMailbox(100)
		mailAt := box.mailAt
		box.scanCount = 4
		box.mailAt = func(i int) *sidecarDeskMail {
			mail := mailAt(i)
			if i%10 == 9 {
				mail.address = testMailFamily
			}
			return mail
		}
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		now := list.act(func() { list.ShowInbox(testMailFamily) }, list.Start)
		if !now.Paused || now.List.Count != 0 || now.Read.State == SidecarReadEmpty || len(box.takeRequests()) != 2 {
			t.Errorf("after two pages of other mail the list is %+v", now)
		}
		list.act(list.LoadOlder)
		if len(box.takeRequests()) != 0 {
			t.Error("it looked on by itself")
		}
		now = list.act(list.LookFurther)
		list.check("looking further", "91")
		if now.Paused {
			t.Error("it found some and still asks")
		}
		// from where the look before stopped, and not from the newest
		if got := testMailRequestText(box.takeRequests()); got != "inbox to family@net.example on 3" {
			t.Errorf("it looked at %s", got)
		}
		for list.numbers() != "91 81 71" {
			if now = list.act(list.LoadOlder); now.Paused {
				list.act(list.LookFurther)
			}
		}
		// mail that comes to other inboxes takes nothing away that was found far
		// back
		box.tell(false)
		list.act()
		list.check("read again", "91 81 71")

		// a cursor that goes nowhere is not followed for ever
		box.do(func() { box.stuck = true })
		box.takeRequests()
		if now = list.act(list.LoadOlder); !now.Paused || 2 < len(box.takeRequests()) {
			t.Errorf("a cursor that goes nowhere leaves %+v", now)
		}
	})
}

func TestMailListOlderMailFails(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(20)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		box.do(func() { box.mailErr = &sidecarReadError{id: "MAIL_UNAVAILABLE"} })
		now := list.act(list.LoadOlder)
		if now.List.Older != SidecarListFailed || now.Read.State != SidecarReadContent {
			t.Errorf("older mail that failed leaves %+v and %+v", now.List, now.Read)
		}
		box.do(func() { box.mailErr = nil })
		list.act(list.LoadOlder)
		list.check("tried again", "20 19 18 17 16 15")
	})
}

func TestMailListDropsTheAnswersOfAnotherList(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(8)
		box.change(0, func(mail *sidecarDeskMail) { mail.archived = true })
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		list.check("the inbox", "7 6 5")
		box.do(func() { box.delay = time.Second })
		list.LoadOlder()
		synctest.Wait()
		list.ShowFolder(SidecarMailFolderArchive)
		synctest.Wait()
		if now := list.now(); now.List.Count != 0 || now.Read.State != SidecarReadLoading {
			t.Errorf("the archive opens with %+v and %+v", now.List, now.Read)
		}
		list.act()
		list.check("the archive", "8")
	})
}

func TestMailListShowsAChangeAtOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(20)
		box.flagDelay = 10 * time.Second
		box.delay = time.Second
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		moment := func() *SidecarMailListSnapshot {
			time.Sleep(100 * time.Millisecond)
			synctest.Wait()
			return list.now()
		}

		list.Change(SidecarMailChangeArchive, testMailId(19))
		if now := moment(); now.Notice != nil {
			t.Error("a change under way already says it is done")
		}
		list.check("archived", "20 18")
		// a read that began before, or while it is under way, never brings it back
		box.tell(false)
		time.Sleep(3 * time.Second)
		list.now()
		list.check("read while it is under way", "20 18 17 16")
		time.Sleep(6500 * time.Millisecond)
		box.tell(false)
		now := list.act()
		list.check("done", "20 18 17 16 15 14")
		if now.Notice == nil || now.Notice.State != SidecarMailNoticeDone || now.Notice.Change != SidecarMailChangeArchive || !now.Notice.CanUndo {
			t.Fatalf("the notice is %+v", now.Notice)
		}
		number := now.Notice.Number
		list.Undo(number + 1)
		if list.act(); len(testMailHeld(box, &box.flags)) != 1 {
			t.Error("a notice that does not show took something back")
		}
		now = list.act(func() { list.Undo(number) }, func() { list.Undo(number) })
		list.check("taken back", "20 19 18 17 16 15")
		if got := strings.Join(testMailHeld(box, &box.flags), ", "); got != "19 archive=true, 19 archive=false" || now.Notice != nil {
			t.Errorf("asked %s, with the notice %+v", got, now.Notice)
		}

		// read and flagged stay where they are, and say nothing
		list.Change(SidecarMailChangeRead, testMailId(20))
		moment()
		if list.row(20).Unread {
			t.Error("a message read still shows as unread")
		}
		if now = list.act(); now.Notice != nil {
			t.Errorf("reading says %+v", now.Notice)
		}
		if list.act(func() { list.Change(SidecarMailChangeTrash, "nothing") }); len(testMailHeld(box, &box.flags)) != 3 {
			t.Error("a message the list does not hold was changed")
		}
		list.app.checkGiven()
	})
}

func TestMailListBringsBackWhatWasRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(20)
		box.flagDelay = 10 * time.Second
		box.flagErr = &sidecarMailRefusal{code: "MAIL_REFUSED"}
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		list.Change(SidecarMailChangeTrash, testMailId(19))
		list.Change(SidecarMailChangeFlag, testMailId(20))
		time.Sleep(time.Second)
		synctest.Wait()
		list.now()
		list.check("in the trash", "20 18")
		if !list.row(20).Flagged {
			t.Error("a flag does not show")
		}
		now := list.act()
		list.check("refused", "20 19 18 17 16 15")
		if list.row(20).Flagged {
			t.Error("a flag that was refused shows")
		}
		if now.Notice == nil || now.Notice.State != SidecarMailNoticeFailed || now.Notice.ErrorId != "MAIL_REFUSED" || now.Notice.CanUndo {
			t.Errorf("the notice is %+v", now.Notice)
		}
		now = list.act(func() { list.DismissNotice(now.Notice.Number - 1) })
		if now.Notice == nil {
			t.Error("dismissing an earlier notice took this one")
		}
		if now = list.act(func() { list.DismissNotice(now.Notice.Number) }); now.Notice != nil {
			t.Error("a notice that was seen stays")
		}
		// marking a message read is the app's own doing, and fails without a word
		if now = list.act(func() { list.Change(SidecarMailChangeRead, testMailId(18)) }); now.Notice != nil || !list.row(18).Unread {
			t.Errorf("a read that was refused says %+v", now.Notice)
		}
		// one that waits for an approval did not happen, and is not refused
		box.do(func() { box.flagErr = &sidecarMailRefusal{approvalId: "a"} })
		now = list.act(func() { list.Change(SidecarMailChangeTrash, testMailId(19)) })
		if now.Notice == nil || now.Notice.State != SidecarMailNoticeWaiting || now.Notice.ErrorId != "" || list.row(19) == nil {
			t.Errorf("one that waits says %+v", now.Notice)
		}
	})
}

func TestMailListSpam(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(5)
		box.teachFailed = 1
		box.change(1, func(mail *sidecarDeskMail) {
			mail.spam, mail.spamReason, mail.spamScore = true, SidecarMailSpamFilter, 973
		})
		box.change(2, func(mail *sidecarDeskMail) { mail.spam, mail.spamReason = true, SidecarMailSpamSenderCheck })
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(func() { list.ShowInbox(testMailSam) }, func() { list.ShowFolder(SidecarMailFolderSpam) }, list.Start)
		list.check("spam", "4 3")
		if row := list.row(4); row.SpamReason != SidecarMailSpamFilter || row.SpamPercent != 97 || !row.CanNotSpam {
			t.Errorf("the filter's is %+v", row)
		}
		if row := list.row(3); row.SpamReason != SidecarMailSpamSenderCheck || row.SpamPercent != -1 {
			t.Errorf("the sender check's is %+v", row)
		}
		now := list.act(func() { list.Change(SidecarMailChangeNotSpam, testMailId(4)) })
		list.check("not spam", "3")
		if now.Notice == nil || !now.Notice.NotLearned || !now.Notice.CanUndo {
			t.Errorf("a verdict the filter could not learn says %+v", now.Notice)
		}
		list.act(func() { list.ShowFolder(SidecarMailFolderInbox) })
		if row := list.row(4); row == nil || row.SpamReason != "" || row.CanNotSpam {
			t.Errorf("in the inbox it is %+v", row)
		}
	})
}

// A message the person called spam is not asked about again, and has a way back
// (B20).
func TestMailListSpamByThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(func() { list.ShowInbox(testMailSam) }, list.Start)
		list.act(func() { list.Change(SidecarMailChangeSpam, testMailId(2)) })
		list.act(func() { list.ShowFolder(SidecarMailFolderSpam) })
		list.check("spam", "2")
		if row := list.row(2); row.SpamReason != SidecarMailSpamVerdict || row.CanNotSpam {
			t.Errorf("the person's own is %+v", row)
		}
		now := list.act(func() { list.Change(SidecarMailChangeToInbox, testMailId(2)) })
		list.check("in the inbox again", "")
		if flags := testMailHeld(box, &box.flags); !strings.Contains(flags[len(flags)-1], sidecarDeskVerdictNotSpam) || now.Notice == nil || !now.Notice.CanUndo {
			t.Errorf("it went back with %q, %+v", flags, now.Notice)
		}
		list.act(func() { list.Undo(now.Notice.Number) })
		list.check("taken back", "2")
	})
}

// Only the exception stands on a row: the message says the others (B3).
func TestMailListNamesTheOpportunistic(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		box.change(1, func(mail *sidecarDeskMail) { mail.tlsLabel = "opportunistic" })
		box.change(2, func(mail *sidecarDeskMail) { mail.tlsLabel = "member" })
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(func() { list.ShowInbox(testMailSam) }, list.Start)
		for n, label := range map[int]string{3: "", 2: SidecarMailLabelOpportunistic, 1: ""} {
			if row := list.row(n); row.Label != label {
				t.Errorf("message %d is labeled %q", n, row.Label)
			}
		}
	})
}

// A group's list belongs to one repo: read after the book said so, dropped when
// it is hidden or another group takes the address.
func TestMailListOfAGroup(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(12)
		mailAt := box.mailAt
		box.mailAt = func(i int) *sidecarDeskMail {
			mail := mailAt(i)
			mail.address = testMailFamily
			mail.repoId = testMailGroup
			if i%2 == 1 {
				// from the group that had the address before
				mail.repoId = "33333333-3333-3333-3333-333333333333"
			}
			return mail
		}
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		showsGroup := func() { list.ShowGroup("Family@net.example", strings.ToUpper(testMailGroup)) }
		now := list.act(showsGroup, list.Start)
		list.check("a group", "12 10")
		if now.InboxKind != SidecarMailInboxGroup || now.Name != "Family@" || !now.CanManage || now.Unread != nil && now.Unread.Count != 0 {
			t.Errorf("a group is %+v", now)
		}

		// nothing is read before the book holds the group
		box.takeRequests()
		box.do(func() { box.delay = time.Second })
		list.Stop()
		synctest.Wait()
		if now := list.now(); now.List.Count != 0 {
			t.Error("a hidden group's mail is still there")
		}
		list.Start()
		time.Sleep(500 * time.Millisecond)
		synctest.Wait()
		if len(box.takeRequests()) != 0 {
			t.Error("mail was asked for before the book")
		}
		list.act()
		// whether the mail's first news came before its first page or after it: this
		// reads the page and one more either way
		list.act(list.Refresh)
		list.check("a group shown again", "12 10 8")

		// another group at the address
		box.do(func() {
			book := *box.book
			group := *book.groups[0]
			group.repoId = "33333333-3333-3333-3333-333333333333"
			book.groups = []*sidecarDeskGroup{&group}
			box.book = &book
		})
		box.tell(true)
		now = list.act()
		if now.Read.State != SidecarReadUnavailable || now.Read.ErrorId != SidecarMailErrorGroup || now.List.Count != 0 || now.CanManage {
			t.Errorf("a group that was replaced is %+v with %d rows", now.Read, now.List.Count)
		}
		// and back
		box.do(func() { box.book = testMailBook() })
		box.tell(true)
		list.act()
		list.check("the group again", "12 10")

		// a group is never read by its address alone
		box.takeRequests()
		now = list.act(func() { list.ShowGroup(testMailFamily, "") })
		if now.Read.State != SidecarReadUnavailable || len(box.takeRequests()) != 0 {
			t.Errorf("a group with no repo is %+v", now.Read)
		}
		// a book that could not read its groups says nothing of this one
		box.do(func() {
			book := *box.book
			book.unavailable = map[string]string{sidecarDeskPartGroups: "MAIL_UNAVAILABLE"}
			box.book = &book
		})
		now = list.act(showsGroup)
		if now.Read.State != SidecarReadFailed || now.Read.ErrorId != "MAIL_UNAVAILABLE" || !now.Read.CanRetry {
			t.Errorf("a group whose book failed is %+v", now.Read)
		}
	})
}

// A page that was read before the book came, and lands after it, is named from
// the book.
func TestMailListNamesAPageFromTheBookThereIsAsItLands(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(4)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		if name := list.row(3).InboxName; name != "sam@" {
			t.Fatalf("a row is tagged %q", name)
		}
		list.act(func() {
			list.do(func() {
				desk := list.pages.desk
				list.pages.desk = func() *sidecarMailDeskState {
					early := *desk()
					early.book = nil
					return &early
				}
			})
		})
		box.takeRequests()
		box.change(1, func(mail *sidecarDeskMail) { mail.subject = "Another" })
		box.tell(false)
		list.act()
		if row := list.row(3); len(box.takeRequests()) == 0 || row.Subject != "Another" || row.InboxName != "sam@" {
			t.Errorf("a page read before the book is tagged %q, with the subject %q", row.InboxName, row.Subject)
		}
	})
}

func TestMailListFollowsTheBook(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(4)
		// the list is there before the book
		box.do(func() { box.delay = 0 })
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start, func() { list.Narrow(testMailFamily) })
		before := list.act(func() { list.Narrow("") })
		untouched := list.row(3)

		// an inbox is called something else: the rows say so, with nothing read
		box.takeRequests()
		rename := func(change func(book *sidecarDeskBook)) {
			book := testMailBook()
			change(book)
			box.do(func() { box.book = book })
			box.tell(true)
		}
		rename(func(book *sidecarDeskBook) { book.addresses[1].displayName = "Sam" })
		now := list.act()
		if requests := box.takeRequests(); len(requests) != 0 || list.row(3).InboxName != "Sam" || untouched.InboxName != "sam@" || now.Version <= before.Version {
			t.Errorf("the rows are tagged %q, and were %q, version %d after %d, with %d reads", list.row(3).InboxName, untouched.InboxName,
				now.Version, before.Version, len(requests))
		}
		rename(func(book *sidecarDeskBook) { book.groups[0].inAllInboxes = false })
		if now = list.act(); now.Chips.Len() != 2 {
			t.Errorf("an inbox All inboxes leaves out is one of %d chips", now.Chips.Len())
		}
		rename(func(book *sidecarDeskBook) {})
		list.act(func() { list.Narrow(testMailFamily) })
		rename(func(book *sidecarDeskBook) { book.groups = nil })
		if now = list.act(); now.Chip != "" {
			t.Errorf("an address that is gone narrows the list to %q", now.Chip)
		}
		list.check("every inbox again", "4 3 2")
		// whose the addresses are is not known without the people
		rename(func(book *sidecarDeskBook) {
			book.unavailable = map[string]string{sidecarDeskPartPeople: "MAIL_UNAVAILABLE"}
		})
		if now = list.act(); now.Chips.Len() != 0 || now.CanManage {
			t.Errorf("without the people there are %d chips", now.Chips.Len())
		}
	})
}

func TestMailListGroupsByDay(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		time.Sleep(12 * time.Hour)
		box := newTestMailbox(3)
		day := int64(24 * time.Hour / time.Millisecond)
		box.change(1, func(mail *sidecarDeskMail) { mail.timeMillis -= day })
		box.change(2, func(mail *sidecarDeskMail) { mail.timeMillis -= 40 * day })
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		days := func(snapshot *SidecarMailListSnapshot) string {
			texts := []string{}
			for _, day := range snapshot.Days.getAll() {
				texts = append(texts, fmt.Sprintf("%s %d", day.Day, day.Count))
			}
			return strings.Join(texts, ", ")
		}
		now := list.act(func() { list.SetTimeZone("UTC", 0) }, list.ShowAllInboxes, list.Start)
		if got := days(now); got != "today 1, yesterday 1, 1999-11 1" {
			t.Errorf("the days are %s", got)
		}
		// in Auckland it is the 2nd by now
		if got := days(list.act(func() { list.SetTimeZone("Pacific/Auckland", 13*3600) })); got != "today 1, yesterday 1, 1999-11 1" {
			t.Errorf("the days in Auckland are %s", got)
		}
		list.act(func() { list.SetTimeZone("UTC", 0) })
		calls := list.app.calls()
		box.takeRequests()
		time.Sleep(12 * time.Hour)
		synctest.Wait()
		if got := days(list.now()); got != "yesterday 1, week 1, 1999-11 1" {
			t.Errorf("after midnight the days are %s", got)
		}
		if list.app.calls() != calls+1 || len(box.takeRequests()) != 0 {
			t.Errorf("a midnight took %d calls", list.app.calls()-calls)
		}
	})
}

func TestMailListGivesNothingOfAnotherMember(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(4)
		box.flagDelay = time.Second
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		list.Change(SidecarMailChangeTrash, testMailId(3))
		box.do(func() { box.left = true })
		now := list.act(list.Refresh)
		if now.List.Count != 0 || now.Read.State != SidecarReadNotAllowed || now.Chips.Len() != 0 || now.Notice != nil || now.Unread != nil {
			t.Errorf("another member is shown %+v", now)
		}
		if list.desk.current().book != nil || len(list.desk.current().changes) != 0 {
			t.Error("the desk still holds the member's book")
		}
	})
}

func TestMailListNeighbors(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(4)
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		list.act(list.ShowAllInboxes, list.Start)
		for _, vector := range []struct {
			key   string
			older bool
			next  string
		}{
			{testMailId(4), true, testMailId(3)}, {testMailId(4), false, ""}, {testMailId(3), false, testMailId(4)},
			{testMailId(2), true, ""}, {"nothing", true, ""},
		} {
			if next := list.NeighborKey(vector.key, vector.older); next != vector.next {
				t.Errorf("beside %s, older %t, is %q", vector.key, vector.older, next)
			}
		}
	})
}

// The changes are asked one at a time in the order made, one of a kind at a
// time, and outlive the screen they were made on.
func TestMailDeskSendsChangesInOrder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(20)
		box.flagDelay = time.Second
		list := newTestMailList(t, ownerCtx, box)
		list.act(list.ShowAllInboxes, list.Start)
		list.Change(SidecarMailChangeFlag, testMailId(20))
		list.Change(SidecarMailChangeFlag, testMailId(20))
		list.Change(SidecarMailChangeArchive, testMailId(19))
		list.Change(SidecarMailChangeUnflag, testMailId(20))
		synctest.Wait()
		list.Close()
		if len(testMailHeld(box, &box.flags)) != 1 {
			t.Errorf("%d changes were asked at once", len(testMailHeld(box, &box.flags)))
		}
		sidecarViewSettle()
		if got := strings.Join(testMailHeld(box, &box.flags), ", "); got != "20 flagged=true, 19 archive=true, 20 flagged=false" {
			t.Errorf("asked %s", got)
		}
		// the next screen is told of what became of it
		next := newTestMailListOn(t, ownerCtx, box, list.desk, list.settings)
		defer next.Close()
		if now := next.act(next.ShowAllInboxes, next.Start); now.Notice == nil || now.Notice.Change != SidecarMailChangeArchive {
			t.Errorf("the next screen is told %+v", now.Notice)
		}
		next.check("the next screen", "20 18 17 16 15 14")
		// what ended is not remembered for ever
		for range 100 {
			list.desk.flag(SidecarMailChangeFlag, box.mailAt(0))
			sidecarViewSettle()
		}
		if count := len(list.desk.current().changes); list.desk.settings.EndedChangeCount < count {
			t.Errorf("%d changes are remembered", count)
		}
		if !slices.IsSortedFunc(list.desk.current().changes, func(a *sidecarMailChange, b *sidecarMailChange) int {
			return int(a.number - b.number)
		}) {
			t.Error("the changes are out of order")
		}
	})
}

// Mail kept from an earlier read is dated once: by the read's own line where that
// has a date, else by the receiver's.
func TestMailReceiverIsDatedOnce(t *testing.T) {
	place := &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "sam-laptop", offlineSinceMillis: 5}
	for _, c := range []struct {
		read *SidecarReadState
		want int64
	}{
		{nil, 5},
		{&SidecarReadState{Stale: SidecarStaleNone, UpdatedAtMillis: 3}, 5},
		{&SidecarReadState{Stale: SidecarStaleOffline}, 5},
		{&SidecarReadState{Stale: SidecarStaleOffline, UpdatedAtMillis: 3}, 0},
	} {
		if receiver := place.receiverOf(c.read); receiver.OfflineSinceMillis != c.want || receiver.Online || receiver.Name != "sam-laptop" {
			t.Errorf("beside %+v: %+v", c.read, receiver)
		}
	}
}

// What Trash was asked shows in no list opened meanwhile, though the desk was not heard yet and nothing was read.
func TestMailListTellsATrashInNoOtherFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		box := newTestMailbox(3)
		box.trash = &sidecarDeskTrash{left: SidecarMailTrashClock, sinceMillis: 1_800_000_000_000}
		box.delay, box.statusDelay = time.Hour, 5*time.Minute
		list := newTestMailList(t, ctx, box)
		defer list.Close()
		list.ShowInbox(testMailSam)
		list.ShowFolder(SidecarMailFolderTrash)
		list.act(list.Start)
		if reads := testMailHeld(box, &box.trashReads); reads != 0 {
			t.Fatalf("the trash answered %d times at once", reads)
		}
		list.act(func() { list.ShowFolder(SidecarMailFolderArchive) })
		time.Sleep(10 * time.Minute)
		if snapshot := list.act(); snapshot.Folder != SidecarMailFolderArchive || snapshot.Trash != nil {
			t.Fatalf("%s says %+v of the trash", snapshot.Folder, snapshot.Trash)
		}
		// what was asked in Trash has answered, too late, and here nothing asks again as the mail changes
		asked := testMailHeld(box, &box.trashReads)
		box.tell(false)
		time.Sleep(10 * time.Minute)
		if snapshot := list.act(); asked == 0 || snapshot.Trash != nil || testMailHeld(box, &box.trashReads) != asked {
			t.Fatalf("%s says %+v of the trash, asked %d times and then %d", snapshot.Folder, snapshot.Trash, asked, testMailHeld(box, &box.trashReads))
		}
	})
}

// Trash says why its device does not empty it, since when and how many messages are left, and whose device it is. No
// other folder says it or asks for it, a failed read leaves what it said, and once the trash is emptied it is over.
func TestMailListTellsATrashThatIsNotEmptied(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		box := newTestMailbox(3)
		box.trash = &sidecarDeskTrash{left: SidecarMailTrashClock, sinceMillis: 1_800_000_000_000, unerasedCount: 2}
		list := newTestMailList(t, ctx, box)
		defer list.Close()
		if snapshot := list.act(list.Start, func() { list.ShowInbox(testMailSam) }); snapshot.Trash != nil || testMailHeld(box, &box.trashReads) != 0 {
			t.Fatalf("the Inbox says %+v of the trash, after %d reads", snapshot.Trash, testMailHeld(box, &box.trashReads))
		}
		want := SidecarMailTrash{State: SidecarMailTrashClock, SinceMillis: 1_800_000_000_000, UnerasedCount: 2}
		snapshot := list.act(func() { list.ShowFolder(SidecarMailFolderTrash) })
		if snapshot.Trash == nil || *snapshot.Trash != want {
			t.Fatalf("Trash says %+v", snapshot.Trash)
		}
		box.do(func() { box.mailErr = errors.New("offline") })
		if snapshot = list.act(list.Refresh); snapshot.Trash == nil || *snapshot.Trash != want {
			t.Fatalf("after a read that failed, Trash says %+v", snapshot.Trash)
		}
		box.do(func() {
			box.mailErr = nil
			book := *box.book
			book.place = &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "Desk"}
			box.book = &book
		})
		box.tell(true)
		want.Elsewhere, want.DeviceName = true, "Desk"
		if snapshot = list.act(list.Refresh); snapshot.Trash == nil || *snapshot.Trash != want {
			t.Fatalf("on another device's mail, Trash says %+v", snapshot.Trash)
		}
		if snapshot = list.act(func() { list.ShowFolder(SidecarMailFolderArchive) }); snapshot.Trash != nil {
			t.Fatalf("Archive says %+v of the trash", snapshot.Trash)
		}
		box.do(func() { box.trash = nil })
		if snapshot = list.act(func() { list.ShowFolder(SidecarMailFolderTrash) }); snapshot.Trash != nil {
			t.Fatalf("an emptied Trash says %+v", snapshot.Trash)
		}
	})
}

// Mail that arrived while a plan that ended is in its grace shows above the
// list, by who sent it and what about. It is no row: it does not open, takes no
// change, and says nothing of its text. Once let in it is a row like any other.
func TestMailListShowsTheMailThatWaits(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(3)
		mailAt := box.mailAt
		waits := func(n int) *sidecarDeskMail {
			mail := *mailAt(0)
			mail.id, mail.timeMillis = testMailId(n), box.timeMillis+int64(n)*1000
			mail.from, mail.subject = "Dana <dana@sender.example>", "Saturday plans"
			mail.snippet, mail.code = "the text of it", "482913"
			mail.attachmentCount = 1
			return &mail
		}
		box.waiting = []*sidecarDeskMail{waits(5), waits(4)}
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		waiting := func(snapshot *SidecarMailListSnapshot) string {
			numbers := []string{}
			for _, row := range snapshot.Waiting.getAll() {
				if row.SenderName != "Dana" || row.Subject != "Saturday plans" || row.TimeMillis == 0 || row.AttachmentCount != 1 {
					t.Errorf("a message that waits is %+v", row)
				}
				if row.Snippet != "" || row.Code != "" || row.CodeText != "" || row.CanNotSpam {
					t.Errorf("a message that waits says %+v", row)
				}
				numbers = append(numbers, fmt.Sprint(testMailNumber(row.Key)))
			}
			return strings.Join(numbers, " ")
		}
		now := list.act(list.ShowAllInboxes, list.Start)
		list.check("beside the mail that waits", "3 2 1")
		if got := waiting(now); got != "5 4" || now.WaitingMore {
			t.Errorf("%q waits, more %t", got, now.WaitingMore)
		}

		// it is beside no other message, and no change reaches the mailbox
		if list.NeighborKey(testMailId(3), false) != "" || list.NeighborKey(testMailId(4), true) != "" {
			t.Error("the mail that waits is beside the list's")
		}
		list.act(func() { list.Change(SidecarMailChangeTrash, testMailId(4)) })
		box.do(func() {
			if len(box.flags) != 0 {
				t.Errorf("the mailbox was asked for %q", box.flags)
			}
		})

		// more than a page waits: a list that is read again asks for the rows it holds and a page more, six here
		box.do(func() {
			box.waiting = []*sidecarDeskMail{waits(10), waits(9), waits(8), waits(7), waits(6), waits(5), waits(4)}
		})
		if now = list.act(list.Refresh); waiting(now) != "10 9 8 7 6 5" || !now.WaitingMore {
			t.Errorf("of seven %q wait, more %t", waiting(now), now.WaitingMore)
		}

		// let in
		box.do(func() {
			box.waiting = nil
			box.count, box.timeMillis = 5, box.timeMillis+5000
		})
		if now = list.act(list.Refresh); waiting(now) != "" || now.WaitingMore {
			t.Errorf("%q still waits, more %t", waiting(now), now.WaitingMore)
		}
	})
}

// A group's list names what waits for this very group.
func TestMailListOfAGroupNamesItsOwnWaitingMail(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		box := newTestMailbox(0)
		for n, repoId := range []string{testMailGroup, "33333333-3333-3333-3333-333333333333", ""} {
			box.waiting = append(box.waiting, &sidecarDeskMail{
				id: testMailId(9 - n), repoId: repoId, address: testMailFamily, timeMillis: box.timeMillis - int64(n)*1000,
			})
		}
		list := newTestMailList(t, ownerCtx, box)
		defer list.Close()
		now := list.act(func() { list.ShowGroup(testMailFamily, testMailGroup) }, list.Start)
		if now.Waiting.Len() != 1 || now.Waiting.Get(0).Key != testMailId(9) {
			t.Errorf("%d wait for the group", now.Waiting.Len())
		}
	})
}
