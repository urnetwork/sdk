//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_search_view_controller_test.go -- Burner's search against a core
// of the test's own: that a page of an old search never shows, that an inbox's
// results are that inbox's alone, that nothing is downloaded or sent to another
// person's device but what the person allowed, and what a search of a large
// mailbox costs.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type testMailSearchRun struct {
	ctx   context.Context
	query sidecarDeskSearchQuery
	page  func(page *sidecarDeskSearchPage)
	mores int
}

type testMailSearch struct {
	*testMailbox
	runs     []*testMailSearchRun
	indexers []*sidecarDeskSearchIndexer
	mode     string
	allowed  []string
	allowErr error
	// how long an answer to the notice is on its way
	allowDelay time.Duration
}

func newTestMailSearch(count int) *testMailSearch {
	return &testMailSearch{testMailbox: newTestMailbox(count), mode: "on"}
}

func (self *testMailSearch) search(ctx context.Context, query *sidecarDeskSearchQuery, page func(page *sidecarDeskSearchPage)) (func(), error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	run := &testMailSearchRun{ctx: ctx, query: *query, page: page}
	self.runs = append(self.runs, run)
	return func() {
		self.do(func() { run.mores += 1 })
	}, nil
}

func (self *testMailSearch) readSearchIndexers(ctx context.Context) ([]*sidecarDeskSearchIndexer, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.indexers, nil
}

func (self *testMailSearch) readSearchMode(ctx context.Context) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.mode, nil
}

func (self *testMailSearch) allowSearch(ctx context.Context, memberId string, allow bool) error {
	var delay time.Duration
	self.do(func() {
		self.allowed = append(self.allowed, fmt.Sprintf("%s %t", memberId, allow))
		delay = self.allowDelay
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	return testMailHeld(self, &self.allowErr)
}

func (self *testMailSearch) start(ctx context.Context) *SidecarMailSearchViewController {
	desk := newSidecarMailDesk(ctx, self, defaultSidecarMailDeskSettings())
	view := newSidecarMailSearchViewController(ctx, self, desk, defaultSidecarMailSearchSettings())
	view.Start()
	time.Sleep(time.Second)
	return view
}

func (self *testMailSearch) last() *testMailSearchRun {
	self.lock.Lock()
	defer self.lock.Unlock()
	if len(self.runs) == 0 {
		return &testMailSearchRun{ctx: context.Background(), page: func(page *sidecarDeskSearchPage) {}}
	}
	return self.runs[len(self.runs)-1]
}

func (self *testMailSearch) runCount() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return len(self.runs)
}

// Types a text and lets it rest.
func testSearchFor(view *SidecarMailSearchViewController, text string) {
	view.SetText(text)
	time.Sleep(time.Second)
}

func (self *testMailSearchRun) deliver(page *sidecarDeskSearchPage) {
	page.hitCount = max(page.hitCount, len(page.hits))
	self.page(page)
	time.Sleep(time.Second)
}

func testHit(repoId string, n int) *sidecarDeskHit {
	return &sidecarDeskHit{repoId: repoId, messageId: testMailId(n), timeMillis: int64(n), title: fmt.Sprintf("Match %d", n), from: "Dana <dana@sender.example>", state: "confirmed"}
}

func testMatchNumbers(snapshot *SidecarMailSearchSnapshot) []int {
	numbers := []int{}
	for _, match := range snapshot.Matches.getAll() {
		numbers = append(numbers, testMailNumber(match.MessageId))
	}
	return numbers
}

// Typing runs one search, on this device alone, and a page of a search before it
// is nobody's.
func TestMailSearchRunsOnceTypingRests(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		view := source.start(ctx)
		for _, text := range []string{"i", "in", "inv", " invoice "} {
			view.SetText(text)
			time.Sleep(100 * time.Millisecond)
		}
		if snapshot := view.GetSnapshot(); !snapshot.Searching || source.runCount() != 0 {
			t.Fatalf("while typing it ran %d searches (%+v)", source.runCount(), snapshot)
		}
		time.Sleep(time.Second)
		first := source.last()
		if source.runCount() != 1 || first.query.text != "invoice" || first.query.older || first.query.allowMetered ||
			!slices.Equal(first.query.repoIds, []string{testMailRepo, testMailGroup}) || first.query.sinceMillis != 0 {
			t.Fatalf("it ran %d searches, the last %+v", source.runCount(), first.query)
		}
		first.deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 3)}})
		if numbers := testMatchNumbers(view.GetSnapshot()); !slices.Equal(numbers, []int{3}) {
			t.Fatalf("it shows %d", numbers)
		}
		// the matches before stay until the new ones come, and no page of the old
		// search does
		view.SetText("invoices")
		time.Sleep(100 * time.Millisecond)
		if numbers := testMatchNumbers(view.GetSnapshot()); !slices.Equal(numbers, []int{3}) || first.ctx.Err() == nil {
			t.Fatalf("while typing on it shows %d, and the old search is %v", numbers, first.ctx.Err())
		}
		first.deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 4)}})
		source.last().deliver(&sidecarDeskSearchPage{done: true})
		if snapshot := view.GetSnapshot(); snapshot.Matches.Len() != 0 || !snapshot.Done || snapshot.Searching || snapshot.Limited {
			t.Fatalf("with no matches it is %+v", snapshot)
		}
		view.SetText("")
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.Searching || snapshot.Done || snapshot.CanSearchOlder || source.runCount() != 2 {
			t.Fatalf("with nothing typed it is %+v", snapshot)
		}
		view.Close()
	})
}

// An inbox's results are those that landed there. What cannot be placed is not
// shown, and is not said not to be.
func TestMailSearchOfOneInbox(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		source.change(1, func(mail *sidecarDeskMail) { mail.address = testMailAdmin })
		source.change(2, func(mail *sidecarDeskMail) {
			mail.address, mail.categoryLabel = "shop@heron-11.net.example", "otter-52"
		})
		view := source.start(ctx)
		view.SetScope(testMailSam, "", "")
		testSearchFor(view, "invoice")
		run := source.last()
		if !slices.Equal(run.query.repoIds, []string{testMailRepo}) {
			t.Fatalf("it searches %q", run.query.repoIds)
		}
		page := func() *sidecarDeskSearchPage {
			// 10 is sam's, 9 admin's, 8 the category's, 99 is not among the newest mail
			return &sidecarDeskSearchPage{hits: []*sidecarDeskHit{
				testHit(testMailRepo, 10), testHit(testMailRepo, 9), testHit(testMailRepo, 8), testHit("33333333-3333-3333-3333-333333333333", 7),
			}, done: true}
		}
		run.deliver(page())
		if snapshot := view.GetSnapshot(); !slices.Equal(testMatchNumbers(snapshot), []int{10}) || snapshot.Limited || snapshot.Matches.Get(0).InboxName != "" {
			t.Fatalf("it shows %d (%+v)", testMatchNumbers(snapshot), snapshot)
		}
		view.SetScope("", "", "otter-52")
		time.Sleep(time.Second)
		more := page()
		more.hits = append(more.hits, testHit(testMailRepo, 99))
		source.last().deliver(more)
		if snapshot := view.GetSnapshot(); !slices.Equal(testMatchNumbers(snapshot), []int{8}) || !snapshot.Limited || snapshot.ScopeName != "Corner Shop" {
			t.Fatalf("in the category it shows %d of %q, limited %t", testMatchNumbers(snapshot), snapshot.ScopeName, snapshot.Limited)
		}
		view.Close()
	})
}

// A group is searched by its repo alone, before any mail is placed, and only
// while it is this person's.
func TestMailSearchOfAGroup(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		source.delay = 0
		view := source.start(ctx)
		view.SetScope(testMailFamily, testMailGroup, "")
		testSearchFor(view, "invoice")
		run := source.last()
		run.deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailGroup, 900), testHit(testMailRepo, 3)}, done: true})
		if snapshot := view.GetSnapshot(); !slices.Equal(run.query.repoIds, []string{testMailGroup}) || !slices.Equal(testMatchNumbers(snapshot), []int{900}) || snapshot.Limited {
			t.Fatalf("the group shows %d (%+v)", testMatchNumbers(snapshot), snapshot)
		}
		// another group has the address now
		source.do(func() {
			book := *source.book
			group := *book.groups[0]
			group.repoId = testMailRepo
			book.groups = []*sidecarDeskGroup{&group}
			source.book = &book
		})
		source.tell(true)
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); !snapshot.GroupUnavailable || snapshot.Matches.Len() != 0 || snapshot.Searching || source.runCount() != 1 {
			t.Fatalf("a group in its place shows %d after %d searches (%+v)", testMatchNumbers(snapshot), source.runCount(), snapshot)
		}
		view.Close()
	})
}

// A page stands in for the one before, More adds to it, and what the core no
// longer vouches for goes.
func TestMailSearchPages(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		view := source.start(ctx)
		testSearchFor(view, "invoice")
		run := source.last()
		pageOf := func(first int, count int) *sidecarDeskSearchPage {
			page := &sidecarDeskSearchPage{}
			for i := range count {
				page.hits = append(page.hits, testHit(testMailRepo, first+i))
			}
			return page
		}
		run.deliver(pageOf(1000, 3))
		run.deliver(pageOf(2000, 50))
		snapshot := view.GetSnapshot()
		if snapshot.Matches.Len() != 50 || !snapshot.CanLoadMore || snapshot.Searching {
			t.Fatalf("a full page shows %d (%+v)", snapshot.Matches.Len(), snapshot)
		}
		for i := range 10 {
			view.LoadMore()
			view.LoadMore()
			time.Sleep(time.Second)
			if testMailHeld(source, &run.mores) != i+1 {
				t.Fatalf("it asked for more %d times, not %d", testMailHeld(source, &run.mores), i+1)
			}
			run.deliver(pageOf(3000+1000*i, 50))
		}
		if snapshot := view.GetSnapshot(); snapshot.Matches.Len() != 500 || snapshot.List.TotalCount != 500 || testMatchNumbers(snapshot)[499] != 12049 {
			t.Fatalf("after eleven pages it holds %d, the last %d", snapshot.Matches.Len(), testMatchNumbers(snapshot)[499])
		}
		run.deliver(&sidecarDeskSearchPage{code: "SEARCH_EXPIRED", done: true})
		if snapshot := view.GetSnapshot(); snapshot.Matches.Len() != 0 || snapshot.ErrorId != "SEARCH_EXPIRED" {
			t.Fatalf("expired it shows %d (%+v)", snapshot.Matches.Len(), snapshot)
		}
		view.Refresh()
		time.Sleep(time.Second)
		if source.runCount() != 2 {
			t.Fatalf("retried it ran %d searches", source.runCount())
		}
		view.Close()
	})
}

// Older mail, and each download, only as the person allowed it.
func TestMailSearchAsksBeforeItDownloads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		view := source.start(ctx)
		view.SetTime(SidecarMailSearchMonth)
		testSearchFor(view, "invoice")
		source.last().deliver(&sidecarDeskSearchPage{done: true})
		since := time.Now().Add(-30 * 24 * time.Hour).UnixMilli()
		if query := source.last().query; query.older || query.sinceMillis < since-5000 || since < query.sinceMillis {
			t.Fatalf("of a month it asks %+v", query)
		}
		view.SearchOlder()
		time.Sleep(time.Second)
		run := source.last()
		if !run.query.older || run.query.allowMetered {
			t.Fatalf("older mail is asked as %+v", run.query)
		}
		metered := func(byteCount int64) *sidecarDeskSearchPage {
			return &sidecarDeskSearchPage{waiting: "metered", fetchByteCount: byteCount}
		}
		run.deliver(metered(30_000_000))
		first := view.GetSnapshot().Download
		run.deliver(metered(40_000_000))
		second := view.GetSnapshot().Download
		// what was allowed is not what waits now
		view.AllowDownload(first.Number, first.ByteCount)
		view.AllowDownload(first.Number+1, second.ByteCount)
		time.Sleep(time.Second)
		if source.runCount() != 2 {
			t.Fatal("a download that does not show was allowed")
		}
		view.AllowDownload(second.Number, second.ByteCount)
		time.Sleep(time.Second)
		if query := source.last().query; source.runCount() != 3 || !query.allowMetered || !query.older {
			t.Fatalf("allowed it asks %+v", query)
		}
		// another text begins with recent mail and allows nothing
		testSearchFor(view, "receipt")
		if query := source.last().query; query.allowMetered || query.older {
			t.Fatalf("another text asks %+v", query)
		}
		view.Close()
	})
}

// A repo found later is not among those that were allowed.
func TestMailSearchAllowsNoMoreThanWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		// the newest message is the group's, and alone on the first page
		source.change(0, func(mail *sidecarDeskMail) {
			mail.repoId, mail.addressKind, mail.address = testMailGroup, "group", testMailFamily
		})
		source.do(func() {
			source.scanCount = 1
			source.delay = 5 * time.Second
		})
		view := source.start(ctx)
		view.SetText("invoice")
		time.Sleep(10 * time.Second)
		if repoIds := source.last().query.repoIds; !slices.Equal(repoIds, []string{testMailGroup}) {
			t.Fatalf("at first it searches %q", repoIds)
		}
		view.SearchOlder()
		time.Sleep(10 * time.Millisecond)
		source.last().page(&sidecarDeskSearchPage{waiting: "metered", fetchByteCount: 30_000_000})
		time.Sleep(10 * time.Millisecond)
		download := view.GetSnapshot().Download
		view.AllowDownload(download.Number, download.ByteCount)
		time.Sleep(10 * time.Millisecond)
		if query := source.last().query; !query.allowMetered || !slices.Equal(query.repoIds, []string{testMailGroup}) {
			t.Fatalf("allowed it asks %+v", query)
		}
		time.Sleep(time.Minute)
		if query := source.last().query; query.allowMetered || !query.older || !slices.Equal(query.repoIds, []string{testMailRepo, testMailGroup}) {
			t.Fatalf("with the person's own mail found it asks %+v", query)
		}
		view.Close()
	})
}

// Another person's device is asked only by an answer to the notice that names
// it, its member and the one inbox it would search.
func TestMailSearchNotice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		view := source.start(ctx)
		testSearchFor(view, "invoice")
		view.SearchOlder()
		time.Sleep(time.Second)
		run := source.last()
		noticeOf := func(name string, member string) *sidecarDeskSearchPage {
			return &sidecarDeskSearchPage{remote: "notice", remoteBy: &sidecarDeskSearchIndexer{sidecarId: "9", name: name, memberId: "02", member: member}}
		}
		run.deliver(noticeOf("", "Ana"))
		notice := view.GetSnapshot().Notice
		if notice == nil || notice.CanAllow {
			t.Fatalf("a device with no name is %+v", notice)
		}
		view.AnswerNotice(notice.Number, true)
		view.AnswerNotice(notice.Number+1, false)
		time.Sleep(time.Second)
		if len(testMailHeld(source, &source.allowed)) != 0 {
			t.Fatalf("it answered %q", testMailHeld(source, &source.allowed))
		}
		run.deliver(noticeOf("nas", "Ana"))
		notice = view.GetSnapshot().Notice
		if !notice.CanAllow || notice.Device != "nas" || notice.Member != "Ana" || notice.Inbox != testMailFamily {
			t.Fatalf("the notice is %+v", notice)
		}
		// pressed twice while it is on its way it is answered once
		source.do(func() {
			source.allowErr, source.allowDelay = &sidecarMailRefusal{code: "SEARCH_REFUSED"}, 100*time.Millisecond
		})
		view.AnswerNotice(notice.Number, true)
		view.AnswerNotice(notice.Number, true)
		time.Sleep(time.Second)
		if task := view.GetSnapshot().Notice.Task; task.State != SidecarMailTaskRefused || len(testMailHeld(source, &source.allowed)) != 1 || source.runCount() != 2 {
			t.Fatalf("refused it is %+v after %q", task, testMailHeld(source, &source.allowed))
		}
		source.do(func() { source.allowErr = nil })
		view.AnswerNotice(notice.Number, false)
		time.Sleep(time.Second)
		if !slices.Equal(testMailHeld(source, &source.allowed), []string{"02 true", "02 false"}) || source.runCount() != 3 || !source.last().query.older {
			t.Fatalf("answered %q it ran %d searches", testMailHeld(source, &source.allowed), source.runCount())
		}
		view.Close()
	})
}

// Which device is away is said of those that would be asked, and of the one that
// was.
func TestMailSearchIndexerAway(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		source.indexers = []*sidecarDeskSearchIndexer{
			{sidecarId: "1", name: "nas", own: true, state: "online"}, {sidecarId: "2", name: "attic", own: true, state: "unreachable"},
		}
		view := source.start(ctx)
		testSearchFor(view, "invoice")
		if snapshot := view.GetSnapshot(); snapshot.IndexerOffline {
			t.Fatalf("one that answers is away: %q", snapshot.IndexerOfflineName)
		}
		view.SearchOlder()
		time.Sleep(time.Second)
		source.last().deliver(&sidecarDeskSearchPage{remote: "fallback", fallback: "offline", remoteBy: source.indexers[1], done: true})
		if snapshot := view.GetSnapshot(); !snapshot.IndexerOffline || snapshot.IndexerOfflineName != "attic" || snapshot.Remote != "fallback" {
			t.Fatalf("the one asked is %+v", snapshot)
		}
		view.SetText("")
		source.do(func() {
			source.indexers = []*sidecarDeskSearchIndexer{source.indexers[1], {sidecarId: "3", name: "ana-laptop", state: "online", allowed: false}}
		})
		time.Sleep(2 * time.Minute)
		if snapshot := view.GetSnapshot(); !snapshot.IndexerOffline || snapshot.IndexerOfflineName != "attic" {
			t.Fatalf("with one that may not be asked it is %+v", snapshot)
		}
		source.do(func() { source.mode = "off" })
		time.Sleep(2 * time.Minute)
		if view.GetSnapshot().IndexerOffline {
			t.Fatal("none is to be asked, and one is away")
		}
		view.Close()
	})
}

// A paired device's search is the receiver's, all of its mail where no landing
// was read, and it says when the receiver is away and only what was kept was
// searched (Q-UI-82).
func TestMailSearchPaired(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		place := func(online bool) {
			source.do(func() {
				book := *source.book
				book.place = &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "sam-laptop", receiverOnline: online}
				source.book = &book
			})
		}
		place(true)
		// no indexer of the person's has a say in it
		source.indexers = []*sidecarDeskSearchIndexer{{sidecarId: "2", name: "attic", own: true, state: "unreachable"}}
		view := source.start(ctx)
		testSearchFor(view, "invoice")
		if query := source.last().query; source.runCount() != 1 || !query.paired || !slices.Equal(query.repoIds, []string{testMailRepo, testMailGroup}) {
			t.Fatalf("it asked %d times, at last %+v", source.runCount(), query)
		}
		source.last().deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 1)}, limited: true, done: true})
		snapshot := view.GetSnapshot()
		if snapshot.IndexerOffline || !snapshot.Limited || !snapshot.CanSearchOlder || !slices.Equal(testMatchNumbers(snapshot), []int{1}) {
			t.Fatalf("the receiver's answer is %+v", snapshot)
		}
		view.SearchOlder()
		time.Sleep(time.Second)
		if query := source.last().query; source.runCount() != 2 || !query.paired || !query.older {
			t.Fatalf("older mail was asked %+v", query)
		}
		// away before the book knew it
		source.last().deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 2)}, limited: true, kept: true, done: true})
		if snapshot := view.GetSnapshot(); !snapshot.IndexerOffline || snapshot.IndexerOfflineName != "sam-laptop" || !slices.Equal(testMatchNumbers(snapshot), []int{2}) {
			t.Fatalf("with the receiver away it is %+v", snapshot)
		}
		view.Close()
	})
}

// It searches again once the receiver is back, and all of the mail where this
// device could not read where it lands.
func TestMailSearchPairedAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		place := func(online bool) {
			source.do(func() {
				book := *source.book
				book.place = &sidecarDeskPlace{mode: sidecarDeskPlacePaired, receiver: "sam-laptop", receiverOnline: online}
				source.book = &book
			})
		}
		place(false)
		source.do(func() { source.mailErr = errors.New("away") })
		view := source.start(ctx)
		testSearchFor(view, "invoice")
		query := source.last().query
		if source.runCount() != 1 || !query.paired || len(query.repoIds) != 0 {
			t.Fatalf("it asked %d times, at last %+v", source.runCount(), query)
		}
		if snapshot := view.GetSnapshot(); !snapshot.IndexerOffline || snapshot.IndexerOfflineName != "sam-laptop" {
			t.Fatalf("with the receiver away it is %+v", snapshot)
		}
		source.last().deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 3)}, limited: true, kept: true, done: true})
		if numbers := testMatchNumbers(view.GetSnapshot()); !slices.Equal(numbers, []int{3}) {
			t.Fatalf("a match of a repo it did not name is left out: %v", numbers)
		}
		place(true)
		source.do(func() { source.mailErr = nil })
		source.tell(true)
		time.Sleep(time.Minute)
		if query := source.last().query; source.runCount() < 2 || !slices.Contains(query.repoIds, testMailRepo) || view.GetSnapshot().IndexerOffline {
			t.Fatalf("with the receiver back it asked %d times, at last %+v", source.runCount(), query)
		}
		view.Close()
	})
}

// What another device read and found no match in is no match.
func TestMailSearchUnmatched(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		view := source.start(ctx)
		testSearchFor(view, "invoice")
		ruledOut, other, near := testHit(testMailRepo, 3), testHit(testMailRepo, 4), testHit(testMailRepo, 5)
		ruledOut.state, ruledOut.by = "unmatched", "nas"
		other.state, other.by = "unmatched", "nas"
		near.state, near.correction = "near", "invoices"
		later := testHit(testMailRepo, 6)
		later.state = "of a later version"
		source.last().deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{ruledOut, other, near, later}, done: true})
		snapshot := view.GetSnapshot()
		if !slices.Equal(testMatchNumbers(snapshot), []int{5, 6}) || !slices.Equal(snapshot.UnmatchedBy.getAll(), []string{"nas"}) ||
			snapshot.Matches.Get(0).Correction != "invoices" || snapshot.Matches.Get(1).State != "" {
			t.Fatalf("it shows %d, not matched by %q", testMatchNumbers(snapshot), snapshot.UnmatchedBy.getAll())
		}
		view.Close()
	})
}

// The way back from a message is to the same matches. Clear forgets them, and so
// does another member.
func TestMailSearchIsKeptWhileHidden(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		view := source.start(ctx)
		testSearchFor(view, "invoice")
		source.last().deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 3)}, done: true})
		view.Stop()
		time.Sleep(time.Minute)
		view.Start()
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.Text != "invoice" || !slices.Equal(testMatchNumbers(snapshot), []int{3}) || source.runCount() != 1 {
			t.Fatalf("back it shows %d of %q after %d searches", testMatchNumbers(snapshot), snapshot.Text, source.runCount())
		}
		// one that was under way goes on
		testSearchFor(view, "receipt")
		view.Stop()
		time.Sleep(time.Second)
		if source.last().ctx.Err() == nil {
			t.Fatal("a search goes on while hidden")
		}
		view.Start()
		time.Sleep(time.Second)
		if source.runCount() != 3 || source.last().query.text != "receipt" {
			t.Fatalf("back it ran %d searches", source.runCount())
		}
		source.last().deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 4)}})
		view.Clear()
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.Text != "" || snapshot.Matches.Len() != 0 || source.last().ctx.Err() == nil {
			t.Fatalf("cleared it is %+v", snapshot)
		}
		testSearchFor(view, "receipt")
		run := source.last()
		source.do(func() { source.left = true })
		run.deliver(&sidecarDeskSearchPage{hits: []*sidecarDeskHit{testHit(testMailRepo, 4)}})
		if snapshot := view.GetSnapshot(); snapshot.Text != "" || snapshot.Matches.Len() != 0 || snapshot.Read.State != SidecarReadNotAllowed || run.ctx.Err() == nil {
			t.Fatalf("after the member left it is %+v", snapshot)
		}
		view.do(func() {
			if view.active != nil || view.book != nil || view.scopesBook != nil || len(view.landings.at) != 0 || view.indexers != nil {
				t.Error("it holds what it found for the member who left")
			}
		})
		time.Sleep(time.Second)
		view.Close()
	})
}

// With nowhere to search nothing is asked, since the core would search it all.
func TestMailSearchOfNoRepoIsNotAsked(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		source.mailErr = &sidecarReadError{id: "MAIL_UNAVAILABLE"}
		view := source.start(ctx)
		view.SetScope(testMailSam, "", "")
		testSearchFor(view, "invoice")
		if snapshot := view.GetSnapshot(); source.runCount() != 0 || snapshot.Searching || !snapshot.Read.CanRetry || !snapshot.Limited {
			t.Fatalf("with no mail read it ran %d searches (%+v, %+v)", source.runCount(), snapshot, snapshot.Read)
		}
		source.do(func() { source.mailErr = nil })
		view.Refresh()
		time.Sleep(time.Second)
		if source.runCount() != 1 || view.GetSnapshot().Read.State != SidecarReadContent {
			t.Fatalf("retried it ran %d searches", source.runCount())
		}
		// someone else's address
		view.SetScope("ana@net.example", "", "")
		time.Sleep(time.Second)
		if source.runCount() != 1 {
			t.Fatal("another person's inbox is searched")
		}
		view.Close()
	})
}

func TestMailSearchCategories(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(10)
		view := source.start(ctx)
		testSearchFor(view, "corner")
		snapshot := view.GetSnapshot()
		if snapshot.Categories.Len() != 1 || snapshot.Categories.Get(0).Category != "otter-52" || snapshot.Scopes.Len() != 4 {
			t.Fatalf("the categories are %+v, the places %+v", snapshot.Categories.getAll(), snapshot.Scopes.getAll())
		}
		view.SetScope(testMailSam, "", "")
		time.Sleep(time.Second)
		if snapshot := view.GetSnapshot(); snapshot.Categories.Len() != 0 {
			t.Fatal("in one inbox a category is offered")
		}
		view.Close()
	})
}

// What a search of 100,000 messages costs: a bounded look at where mail landed,
// once, one search for a word however it was typed, and only the new matches of
// each page to the app.
func TestMailSearchCostOfALargeMailbox(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		source := newTestMailSearch(100_000)
		view := source.start(ctx)
		settings := defaultSidecarMailSearchSettings()
		word := "polygenelubricants"
		for i := range word {
			view.SetText(word[:i+1])
			time.Sleep(50 * time.Millisecond)
		}
		time.Sleep(time.Second)
		requests := source.takeRequests()
		if settings.LandingPageMaxCount < len(requests) || slices.ContainsFunc(requests, func(request sidecarDeskMailRequest) bool {
			return settings.LandingPageCount < request.limit
		}) {
			t.Errorf("it read %d pages of mail", len(requests))
		}
		if source.runCount() != 1 {
			t.Errorf("a word ran %d searches", source.runCount())
		}
		run := source.last()
		version := int64(0)
		for i := range 10 {
			page := &sidecarDeskSearchPage{}
			for j := range settings.PageCount {
				page.hits = append(page.hits, testHit(testMailRepo, 100_000-i*settings.PageCount-j))
			}
			run.deliver(page)
			snapshot := view.GetSnapshotSince(version)
			version = snapshot.Version
			if settings.PageCount < snapshot.Matches.Len() {
				t.Errorf("page %d gives the app %d matches", i, snapshot.Matches.Len())
			}
			// the same page once more changes nothing
			run.deliver(page)
			if again := view.GetSnapshotSince(version); again.Version != version {
				t.Errorf("page %d said twice is a change", i)
			}
			view.LoadMore()
			time.Sleep(time.Second)
			version = view.GetSnapshotSince(version).Version
		}
		// a new text looks at no mail again
		testSearchFor(view, strings.ToUpper(word))
		if requests := source.takeRequests(); len(requests) != 0 {
			t.Errorf("another word read %d pages of mail", len(requests))
		}
		view.Close()
	})
}
