//go:build !ios_extension && (!js || sidecar_page)

package sdk

// The Support tab's controller over a support that stands in, ported from
// Android's SupportScreenModelTest and SupportPresentationTest.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// A support service with its conversation. Every field is under stateLock.
type testSupportSource struct {
	stateLock sync.Mutex
	changed   sidecarSupportChanged
	// ends its follow
	followed bool

	owner    string
	person   string
	pages    testSupportPages
	pageErr  error
	state    sidecarSupportService
	stateErr error
	reaches  bool
	wakes    int

	text      *SidecarDisclosureText
	textErr   error
	ackErr    error
	openCount int
	ackCount  int

	// each call takes this long
	delay time.Duration
	// answers a message; nil queues it
	answer func(message *sidecarSupportOutgoing) (*sidecarSupportSent, error)
	sent   []*sidecarSupportOutgoing
	files  map[string]int64
	logs   *SidecarSupportBundle
	logErr error

	resent   []string
	resendOf *sidecarSupportSent
	actErr   error
	erased   []string
	progress []sidecarSupportErasureState
	// what was written of the agents' switches
	agentChanges []sidecarSupportAgentsChange
	// how often an erasure was asked for, the act that begins it counted
	looks     int
	readMarks []string
	markErr   error
}

func newTestSupportSource() *testSupportSource {
	return &testSupportSource{
		owner:   "person-a",
		reaches: true,
		state: sidecarSupportService{open: true, reached: true, agents: SidecarSupportAgents{
			Known: true, MayWrite: true,
		}},
		text: &SidecarDisclosureText{
			Version: 1, Id: "support:urnetwork", TextVersion: 1, TextRevision: 1, Locale: "en",
			LabelText: "Not private from support", Summary: "The support team reads what you write.",
			Exposed: NewStringList(), Private: NewStringList(), Asks: true, AsksText: "I understand",
			Acknowledged: true, Covered: true,
		},
		files: map[string]int64{},
	}
}

func (self *testSupportSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// Changes the conversation, and says so.
func (self *testSupportSource) say(change func()) {
	self.set(change)
	if self.changed.conversation != nil {
		self.changed.conversation()
	}
}

func (self *testSupportSource) wait(ctx context.Context) error {
	delay := time.Duration(0)
	self.set(func() { delay = self.delay })
	if delay <= 0 {
		return ctx.Err()
	}
	return sidecarViewWait(ctx, delay)
}

func (self *testSupportSource) ownerId() string {
	return self.owner
}

func (self *testSupportSource) personId() (personId string) {
	self.set(func() { personId = self.person })
	return
}

func (self *testSupportSource) follow(ctx context.Context, changed sidecarSupportChanged) {
	self.set(func() {
		self.changed = changed
		self.followed = true
	})
	<-ctx.Done()
	self.set(func() { self.followed = false })
}

func (self *testSupportSource) page(ctx context.Context, cursor string, itemCount int, status string) (page *sidecarSupportItemPage, err error) {
	if err := self.wait(ctx); err != nil {
		return nil, err
	}
	self.set(func() {
		if page, err = self.pages.page(ctx, cursor, itemCount, status); self.pageErr != nil {
			page, err = nil, self.pageErr
		}
	})
	return
}

func (self *testSupportSource) counts(ctx context.Context) (counts SidecarSupportCounts, err error) {
	self.set(func() {
		counts.MessageCount = len(self.pages.outbox)
		for _, item := range self.pages.items {
			counts.MessageCount += len(item.messages)
			unreadCount := 0
			for _, message := range item.messages {
				if message.unread {
					unreadCount += 1
				}
			}
			counts.UnreadCount += unreadCount
			counts.sawUnread(sidecarSupportUnreadItem{entry: item.entry, updatedMillis: item.updatedMillis, count: unreadCount})
			if item.status == "received" {
				counts.ReceivedCount += 1
			}
		}
		err = self.pageErr
	})
	return
}

func (self *testSupportSource) service(ctx context.Context) (service sidecarSupportService, err error) {
	self.set(func() { service, err = self.state, self.stateErr })
	return
}

func (self *testSupportSource) wake(ctx context.Context) {
	self.set(func() {
		self.wakes += 1
		self.state.reached = self.reaches
	})
}

func (self *testSupportSource) notice(ctx context.Context) (notice *SidecarDisclosureText, err error) {
	if err := self.wait(ctx); err != nil {
		return nil, err
	}
	self.set(func() {
		if self.textErr != nil {
			err = self.textErr
			return
		}
		read := *self.text
		notice = &read
	})
	return
}

func (self *testSupportSource) openNotice(ctx context.Context, shown *SidecarDisclosureText) error {
	self.set(func() {
		self.openCount += 1
		self.text.Changed = false
	})
	return nil
}

func (self *testSupportSource) ackNotice(ctx context.Context, shown *SidecarDisclosureText) (err error) {
	self.set(func() {
		self.ackCount += 1
		switch {
		case self.ackErr != nil:
			err = self.ackErr
		case shown.TextVersion != self.text.TextVersion || shown.Locale != self.text.Locale:
			err = &sidecarReadError{id: sidecarDisclosureChangedId}
		default:
			self.text.Acknowledged = true
		}
	})
	return
}

func (self *testSupportSource) checkFile(ctx context.Context, root string, files []SidecarSupportFile, file SidecarSupportFile) (checked SidecarSupportFile, err error) {
	if err := self.wait(ctx); err != nil {
		return file, err
	}
	checked = file
	self.set(func() {
		var ok bool
		if checked.ByteCount, ok = self.files[root+"/"+file.Path]; !ok {
			err = &sidecarReadError{id: SidecarSupportRefusedFile}
		}
	})
	return
}

func (self *testSupportSource) bundle(ctx context.Context, entry string) (bundle *SidecarSupportBundle, err error) {
	if err := self.wait(ctx); err != nil {
		return nil, err
	}
	self.set(func() { bundle, err = self.logs, self.logErr })
	return
}

func (self *testSupportSource) send(ctx context.Context, message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
	if err := self.wait(ctx); err != nil {
		return nil, err
	}
	var answer func(message *sidecarSupportOutgoing) (*sidecarSupportSent, error)
	self.set(func() {
		self.sent = append(self.sent, message)
		if answer = self.answer; answer == nil {
			self.queueWithLock(message)
		}
	})
	if answer != nil {
		return answer(message)
	}
	return &sidecarSupportSent{secretFileIndex: -1}, nil
}

func (self *testSupportSource) queueWithLock(message *sidecarSupportOutgoing) {
	ref := "ref-" + strconv.Itoa(len(self.pages.outbox)+1)
	self.pages.outbox = append(self.pages.outbox, &sidecarSupportOutboxMessage{
		clientRef: ref, entry: message.entry, stateId: SidecarSupportOutboxSending,
		createdMillis: time.Now().UnixMilli(), text: message.text,
	})
}

func (self *testSupportSource) resend(ctx context.Context, clientRef string) (sent *sidecarSupportSent, err error) {
	self.set(func() {
		self.resent = append(self.resent, clientRef)
		if sent, err = self.resendOf, self.actErr; sent == nil {
			sent = &sidecarSupportSent{}
		}
	})
	return
}

func (self *testSupportSource) discard(ctx context.Context, clientRef string) (err error) {
	self.set(func() {
		if err = self.actErr; err != nil {
			return
		}
		outbox := []*sidecarSupportOutboxMessage{}
		for _, message := range self.pages.outbox {
			if message.clientRef != clientRef {
				outbox = append(outbox, message)
			}
		}
		self.pages.outbox = outbox
	})
	return
}

func (self *testSupportSource) delete(ctx context.Context, entry string) (err error) {
	if err := self.wait(ctx); err != nil {
		return err
	}
	self.set(func() {
		if err = self.actErr; err != nil {
			return
		}
		items := []*sidecarSupportItem{}
		for _, item := range self.pages.items {
			if item.entry != entry {
				items = append(items, item)
			}
		}
		self.pages.items = items
	})
	return
}

func (self *testSupportSource) eraseRecord(ctx context.Context, entry string) (state *sidecarSupportErasureState, err error) {
	self.set(func() { self.erased = append(self.erased, entry) })
	return self.erasure(ctx, "erasure-1")
}

func (self *testSupportSource) erasure(ctx context.Context, erasureId string) (state *sidecarSupportErasureState, err error) {
	self.set(func() {
		self.looks += 1
		if len(self.progress) == 0 {
			err = errors.New("no answer")
			return
		}
		now := self.progress[0]
		now.erasureId = "erasure-1"
		if 1 < len(self.progress) {
			self.progress = self.progress[1:]
		}
		state = &now
	})
	return
}

func (self *testSupportSource) markRead(ctx context.Context, entry string, seq int64) (err error) {
	self.set(func() {
		if err = self.markErr; err != nil {
			return
		}
		self.readMarks = append(self.readMarks, fmt.Sprintf("%s:%d", entry, seq))
		for i, item := range self.pages.items {
			if item.entry != entry {
				continue
			}
			read := *item
			read.messages = append([]sidecarSupportMessage{}, item.messages...)
			for j := range read.messages {
				if read.messages[j].seq <= seq {
					read.messages[j].unread = false
				}
			}
			self.pages.items = append(append([]*sidecarSupportItem{}, self.pages.items[:i]...), append([]*sidecarSupportItem{&read}, self.pages.items[i+1:]...)...)
		}
	})
	return
}

func (self *testSupportSource) setAgents(ctx context.Context, change sidecarSupportAgentsChange) (err error) {
	self.set(func() {
		self.agentChanges = append(self.agentChanges, change)
		if err = self.actErr; err != nil {
			return
		}
		if change.mayWrite != nil {
			self.state.agents.MayWrite = *change.mayWrite
		}
		if change.mayAttach != nil {
			self.state.agents.MayAttach = *change.mayAttach
		}
	})
	return
}

// The tab with an app that follows it.
type testSupport struct {
	*SidecarSupportViewController
	t      *testing.T
	source *testSupportSource
	member *testShownMember
	app    *sidecarTestApp[SidecarSupportSnapshot]
	holder sidecarTestHolder[SidecarSupportRow]
}

func newTestSupport(t *testing.T, ownerCtx context.Context, source *testSupportSource, settings *sidecarSupportViewSettings) *testSupport {
	member := &testShownMember{}
	self := &testSupport{
		SidecarSupportViewController: newSidecarSupportViewController(ownerCtx, member, source, settings),
		t:                            t,
		source:                       source,
		member:                       member,
	}
	self.app = &sidecarTestApp[SidecarSupportSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarSupportSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarSupportSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(self)
	return self
}

// See SidecarSupportViewListener.
func (self *testSupport) SupportChanged() {
	self.app.changed()
}

// The tab as the app has it, once everything that is out has answered.
func (self *testSupport) settled() *SidecarSupportSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

// The row with key as the app has it, nil for none.
func (self *testSupport) held(key string) *SidecarSupportRow {
	self.settled()
	for _, row := range self.holder.rows {
		if row.Key == key {
			return row
		}
	}
	return nil
}

func (self *testSupport) write(text string) {
	self.SetDraft(text)
	self.Send()
}

// Runs test over a tab that is shown and has read what source has.
func testSupportShown(t *testing.T, source *testSupportSource, test func(t *testing.T, tab *testSupport)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		tab := newTestSupport(t, ownerCtx, source, defaultSidecarSupportViewSettings())
		tab.Start()
		tab.settled()
		test(t, tab)
		tab.app.checkGiven()
	})
}

func testSupportConversation() *testSupportSource {
	source := newTestSupportSource()
	unread := testSupportReply(3, "we are on it", 3000)
	unread.unread = true
	source.pages.items = []*sidecarSupportItem{
		testSupportItem("41", "in_progress", testSupportText(1, "it stops", 1000), testSupportText(2, "again", 2000), unread),
		testSupportItem("40", "fixed", testSupportText(1, "a crash", 500)),
	}
	return source
}

func TestSidecarSupportViewReadsOnlyWhileShown(t *testing.T) {
	source := testSupportConversation()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		tab := newTestSupport(t, ownerCtx, source, defaultSidecarSupportViewSettings())
		connect.AssertEqual(t, tab.settled().Read.State, SidecarReadLoading)
		connect.AssertEqual(t, source.pages.readCount, 0)

		tab.Start()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, testSupportRowKeys(tab.holder.rows), []string{"message:40:1", "message:41:1", "message:41:2", "message:41:3"})
		connect.AssertEqual(t, source.followed, true)
		connect.AssertEqual(t, source.wakes, 1)

		tab.Stop()
		sidecarViewSettle()
		connect.AssertEqual(t, source.followed, false)
		readCount := source.pages.readCount
		source.say(func() {
			source.pages.items = append([]*sidecarSupportItem{testSupportItem("42", "received", testSupportText(1, "new", 9000))}, source.pages.items...)
		})
		connect.AssertEqual(t, tab.held("message:42:1") == nil, true)
		connect.AssertEqual(t, source.pages.readCount, readCount)

		// shown again it reads again, and keeps what it had until then
		tab.Start()
		connect.AssertEqual(t, tab.held("message:42:1") != nil, true)
	})
}

func TestSidecarSupportViewReadsMarkNothing(t *testing.T) {
	testSupportShown(t, testSupportConversation(), func(t *testing.T, tab *testSupport) {
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Counts.UnreadCount, 1)
		connect.AssertEqual(t, len(tab.source.readMarks), 0)

		tab.MarkSeen("message:41:3")
		tab.MarkSeen("message:41:3")
		tab.MarkSeen("message:41:1")
		connect.AssertEqual(t, tab.held("message:41:3").Unread, false)
		connect.AssertEqual(t, tab.settled().Counts.UnreadCount, 0)
		connect.AssertEqual(t, tab.source.readMarks, []string{"41:3"})
	})
}

// A conversation of itemCount items of messageCount messages each, with an unread reply at the end of each of unreadEntries.
func testSupportUnread(itemCount int, messageCount int, unreadEntries ...string) *testSupportSource {
	source := newTestSupportSource()
	source.pages = *testSupportPagesOf(itemCount, messageCount)
	for _, item := range source.pages.items {
		if slices.Contains(unreadEntries, item.entry) {
			last := &item.messages[len(item.messages)-1]
			*last = testSupportReply(last.seq, "an answer", last.atMillis)
			last.unread = true
		}
	}
	return source
}

// The app scrolled so that the row with key stands on screen, with rowCount rows after it.
func (self *testSupport) scrollTo(key string, rowCount int) {
	self.settled()
	rows := self.holder.rows
	at := sidecarRowIndex(rows, key)
	connect.AssertEqual(self.t, 0 <= at, true)
	self.SetVisible(key, rows[min(at+rowCount, len(rows)-1)].Key)
}

// The app followed the link: the row it is sent to is held, and it stands at the top of the screen.
func (self *testSupport) followUnread() string {
	version := self.settled().ScrollVersion
	self.ShowUnread()
	snapshot := self.settled()
	connect.AssertEqual(self.t, snapshot.ScrollVersion, version+1)
	self.scrollTo(snapshot.ScrollKey, 5)
	return snapshot.ScrollKey
}

// With several items the link leads to the oldest unread reply, far above what is shown, then to the next, and is gone with the
// last one.
func TestSidecarSupportViewLeadsToEachUnreadReply(t *testing.T) {
	testSupportShown(t, testSupportUnread(120, 3, "1003", "1006", "1110"), func(t *testing.T, tab *testSupport) {
		tab.scrollTo("message:1119:1", 2)
		connect.AssertEqual(t, tab.settled().Unread, &SidecarSupportUnread{Entry: "1003", DirectionId: SidecarSupportUnreadUp})
		connect.AssertEqual(t, tab.held("message:1003:3") == nil, true)

		connect.AssertEqual(t, tab.followUnread(), "message:1003:3")
		// it is on screen, and the next has the link once this one is read
		connect.AssertEqual(t, tab.settled().Unread == nil, true)
		connect.AssertEqual(t, tab.settled().List.HasOlder, true)
		tab.MarkSeen("message:1003:3")
		connect.AssertEqual(t, tab.settled().Unread, &SidecarSupportUnread{Entry: "1006", DirectionId: SidecarSupportUnreadDown})

		connect.AssertEqual(t, tab.followUnread(), "message:1006:3")
		tab.MarkSeen("message:1006:3")
		connect.AssertEqual(t, tab.settled().Unread, &SidecarSupportUnread{Entry: "1110", DirectionId: SidecarSupportUnreadDown})

		connect.AssertEqual(t, tab.followUnread(), "message:1110:3")
		tab.MarkSeen("message:1110:3")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Unread == nil, true)
		connect.AssertEqual(t, snapshot.Counts.UnreadCount, 0)

		// with nothing to lead to it does nothing
		tab.ShowUnread()
		connect.AssertEqual(t, tab.settled().ScrollVersion, snapshot.ScrollVersion)
	})
}

// The link points the way the reply stands, a scroll that changes nothing tells the app nothing, and a part of the conversation
// has no link.
func TestSidecarSupportViewUnreadPointsUpAndDown(t *testing.T) {
	testSupportShown(t, testSupportUnread(10, 3, "1005"), func(t *testing.T, tab *testSupport) {
		// the app has not said yet what is on screen
		connect.AssertEqual(t, tab.settled().Unread == nil, true)

		tab.scrollTo("message:1008:1", 3)
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Unread, &SidecarSupportUnread{Entry: "1005", DirectionId: SidecarSupportUnreadUp})
		tab.scrollTo("message:1007:1", 3)
		connect.AssertEqual(t, tab.settled().Version, snapshot.Version)
		tab.scrollTo("message:1005:2", 3)
		connect.AssertEqual(t, tab.settled().Unread == nil, true)
		tab.scrollTo("message:1002:1", 3)
		connect.AssertEqual(t, tab.settled().Unread, &SidecarSupportUnread{Entry: "1005", DirectionId: SidecarSupportUnreadDown})

		tab.SetFilter(SidecarSupportStatusReceived)
		connect.AssertEqual(t, tab.settled().Unread == nil, true)
		tab.SetFilter("")
		tab.settled()
		tab.scrollTo("message:1009:1", 2)
		connect.AssertEqual(t, tab.settled().Unread.DirectionId, SidecarSupportUnreadUp)
	})
}

// In an item longer than a page the window opens at the reply, not at the item's first message.
func TestSidecarSupportViewLeadsIntoALongItem(t *testing.T) {
	source := testSupportUnread(40, 3)
	messages := []sidecarSupportMessage{}
	for i := range 160 {
		messages = append(messages, testSupportText(int64(i+1), "still", int64(1+i)))
	}
	messages[139] = testSupportReply(140, "an answer", 140)
	messages[139].unread = true
	item := testSupportItem("999", "received", messages...)
	source.pages.items = append(source.pages.items, item)
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.scrollTo("message:1039:1", 2)
		connect.AssertEqual(t, tab.followUnread(), "message:999:140")
		connect.AssertEqual(t, tab.holder.rows[0].Key, "message:999:140")

		// what stands before it is read as the person comes near
		tab.LoadOlder()
		connect.AssertEqual(t, tab.held("message:999:139") != nil, true)
	})
}

// The item went while the link stood: the page shows what came after it, the link goes, and nothing scrolls.
func TestSidecarSupportViewUnreadThatIsGone(t *testing.T) {
	source := testSupportUnread(120, 3, "1003")
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.scrollTo("message:1119:1", 2)
		source.set(func() {
			source.pages.items = slices.DeleteFunc(slices.Clone(source.pages.items), func(item *sidecarSupportItem) bool { return item.entry == "1003" })
		})
		version := tab.settled().ScrollVersion
		tab.ShowUnread()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.ScrollVersion, version)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Unread == nil, true)
		connect.AssertEqual(t, tab.holder.rows[0].Key, "message:1004:1")
	})
}

func TestSidecarSupportViewAMarkThatFailedIsMadeAgain(t *testing.T) {
	source := testSupportConversation()
	source.markErr = errors.New("busy")
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.MarkSeen("message:41:3")
		connect.AssertEqual(t, tab.held("message:41:3").Unread, true)
		source.set(func() { source.markErr = nil })
		tab.MarkSeen("message:41:3")
		connect.AssertEqual(t, tab.held("message:41:3").Unread, false)
	})
}

func TestSidecarSupportViewDropsEverythingOnceThePersonLeft(t *testing.T) {
	testSupportShown(t, testSupportConversation(), func(t *testing.T, tab *testSupport) {
		tab.SetDraft("half a message")
		connect.AssertEqual(t, tab.settled().CanSend, true)
		tab.member.left.Store(true)
		// asked before anything else saw that the person left
		connect.AssertEqual(t, tab.Save(), "")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.ComposerId, SidecarSupportComposerHidden)
		connect.AssertEqual(t, len(tab.holder.rows), 0)
		connect.AssertEqual(t, tab.Save(), "")
		// and nothing typed after that is kept
		tab.SetDraft("typed too late")
		connect.AssertEqual(t, tab.typedNow(), "")
		connect.AssertEqual(t, tab.settled().CanSend, false)
		tab.write("mine")
		tab.settled()
		connect.AssertEqual(t, len(tab.source.sent), 0)
	})
}

func TestSidecarSupportViewServiceStates(t *testing.T) {
	for _, test := range []struct {
		name       string
		written    bool
		pageErr    error
		service    sidecarSupportService
		serviceErr error
		reaches    bool
		readState  string
		errorId    string
		bannerId   string
		composerId string
		closedId   string
	}{
		{
			name: "open with nothing written", reaches: true, service: sidecarSupportService{open: true},
			readState: SidecarReadEmpty, composerId: SidecarSupportComposerOpen,
		},
		{
			// never an empty conversation where there was no support
			name: "the release has it off", service: sidecarSupportService{reasonId: SidecarSupportClosedRelease},
			readState: SidecarReadUnavailable, errorId: SidecarSupportClosedRelease, composerId: SidecarSupportComposerHidden,
		},
		{
			// a core with no support refuses the read as well
			name: "there is no support to read", pageErr: errors.New("no answer"), service: sidecarSupportService{reasonId: SidecarSupportClosedNoHost},
			readState: SidecarReadUnavailable, errorId: SidecarSupportClosedNoHost, composerId: SidecarSupportComposerHidden,
		},
		{
			name: "a read that failed", pageErr: errors.New("no answer"), service: sidecarSupportService{open: true}, reaches: true,
			readState: SidecarReadFailed, composerId: SidecarSupportComposerHidden,
		},
		{
			name: "the network has it off, with messages", written: true, service: sidecarSupportService{reasonId: SidecarSupportClosedByNetwork},
			readState: SidecarReadContent, composerId: SidecarSupportComposerClosed, closedId: SidecarSupportClosedByNetwork,
		},
		{
			// it answered once, so it is open, and a message waits here
			name: "out of reach", written: true, service: sidecarSupportService{open: true},
			readState: SidecarReadContent, bannerId: SidecarSupportBannerUnreached, composerId: SidecarSupportComposerOpen,
		},
		{
			// a person who never agreed to support's notice: nobody was asked, so nobody was out of reach
			name: "open and not asked yet", service: sidecarSupportService{open: true, unasked: true},
			readState: SidecarReadEmpty, composerId: SidecarSupportComposerOpen,
		},
		{
			name: "offline", written: true, service: sidecarSupportService{open: true, offline: true},
			readState: SidecarReadContent, bannerId: SidecarSupportBannerOffline, composerId: SidecarSupportComposerOpen,
		},
		{
			name: "offline with nothing written", service: sidecarSupportService{open: true, offline: true},
			readState: SidecarReadEmpty, bannerId: SidecarSupportBannerOffline, composerId: SidecarSupportComposerOpen,
		},
		{
			name: "the state cannot be read", serviceErr: errors.New("no answer"),
			readState: SidecarReadFailed, composerId: SidecarSupportComposerHidden,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := newTestSupportSource()
			if test.written {
				source = testSupportConversation()
			}
			source.state, source.stateErr, source.reaches, source.pageErr = test.service, test.serviceErr, test.reaches, test.pageErr
			testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
				snapshot := tab.settled()
				connect.AssertEqual(t, snapshot.Read.State, test.readState)
				connect.AssertEqual(t, snapshot.Read.ErrorId, test.errorId)
				connect.AssertEqual(t, snapshot.BannerId, test.bannerId)
				connect.AssertEqual(t, snapshot.ComposerId, test.composerId)
				connect.AssertEqual(t, snapshot.ClosedReasonId, test.closedId)
			})
		})
	}
}

func TestSidecarSupportViewRetryAsksTheServiceAgain(t *testing.T) {
	source := newTestSupportSource()
	source.state = sidecarSupportService{reasonId: SidecarSupportClosedPaused}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadUnavailable)
		connect.AssertEqual(t, snapshot.Read.CanRetry, true)
		source.set(func() { source.state = sidecarSupportService{open: true} })
		tab.Refresh()
		connect.AssertEqual(t, tab.settled().Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, source.wakes, 2)
	})
}

func TestSidecarSupportViewAFailedRefreshKeepsWhatWasRead(t *testing.T) {
	source := testSupportConversation()
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		source.say(func() { source.pageErr = errors.New("no answer") })
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Read.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, len(tab.holder.rows), 4)
		source.set(func() { source.pageErr = nil })
		tab.Refresh()
		connect.AssertEqual(t, tab.settled().Read.Stale, SidecarStaleNone)
	})
}

// The whole notice comes before the first message, and after each new version.
func TestSidecarSupportViewAsksForTheNoticeFirst(t *testing.T) {
	source := newTestSupportSource()
	source.text.Acknowledged = false
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.ComposerId, SidecarSupportComposerAsksFirst)
		connect.AssertEqual(t, snapshot.Notice.Summary, "The support team reads what you write.")
		tab.write("hello")
		connect.AssertEqual(t, tab.settled().CanSend, false)
		connect.AssertEqual(t, len(source.sent), 0)

		// Not now acknowledges nothing
		tab.CloseNotice()
		connect.AssertEqual(t, tab.settled().ComposerId, SidecarSupportComposerAsksFirst)
		connect.AssertEqual(t, source.ackCount, 0)

		tab.AcknowledgeNotice(1, 1, "en")
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.ComposerId, SidecarSupportComposerOpen)
		connect.AssertEqual(t, snapshot.CanSend, true)
		connect.AssertEqual(t, source.ackCount, 1)

		source.set(func() {
			text := *source.text
			text.TextVersion = 2
			text.Acknowledged = false
			text.Changed = true
			source.text = &text
		})
		source.changed.notice()
		connect.AssertEqual(t, tab.settled().ComposerId, SidecarSupportComposerAsksFirst)
	})
}

// The acknowledgment is of the text that was on the sheet, and of no other.
func TestSidecarSupportViewANoticeThatMovedOnIsReadAgain(t *testing.T) {
	source := newTestSupportSource()
	source.text.Acknowledged = false
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		moveOn := func() {
			source.set(func() {
				text := *source.text
				text.TextVersion += 1
				text.Summary = "Changed."
				source.text = &text
			})
		}
		// at the core
		moveOn()
		tab.AcknowledgeNotice(1, 1, "en")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarSupportNoticeErrorChanged)
		connect.AssertEqual(t, snapshot.Notice.Summary, "Changed.")
		connect.AssertEqual(t, snapshot.NoticeBusy, false)
		connect.AssertEqual(t, snapshot.ComposerId, SidecarSupportComposerAsksFirst)
		// and here already
		ackCount := source.ackCount
		tab.AcknowledgeNotice(1, 1, "en")
		connect.AssertEqual(t, tab.settled().NoticeErrorId, SidecarSupportNoticeErrorChanged)
		connect.AssertEqual(t, source.ackCount, ackCount)

		source.set(func() { source.ackErr = errors.New("no answer") })
		tab.AcknowledgeNotice(2, 1, "en")
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarSupportNoticeErrorFailed)
		connect.AssertEqual(t, snapshot.ComposerId, SidecarSupportComposerAsksFirst)
	})
}

func TestSidecarSupportViewWithoutTheNoticeNothingIsWritten(t *testing.T) {
	source := testSupportConversation()
	source.textErr = errors.New("no answer")
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		connect.AssertEqual(t, tab.settled().ComposerId, SidecarSupportComposerNoNotice)
		tab.write("hello")
		tab.settled()
		connect.AssertEqual(t, len(source.sent), 0)
		source.set(func() { source.textErr = nil })
		tab.Refresh()
		connect.AssertEqual(t, tab.settled().ComposerId, SidecarSupportComposerOpen)
	})
}

func TestSidecarSupportViewANoticeMarkedChangedIsReadOnceItWasOpened(t *testing.T) {
	source := newTestSupportSource()
	source.text.Changed = true
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		connect.AssertEqual(t, tab.settled().Notice.Changed, true)
		tab.OpenedNotice(1, 1, "en")
		connect.AssertEqual(t, tab.settled().Notice.Changed, false)
		tab.OpenedNotice(1, 1, "en")
		tab.settled()
		connect.AssertEqual(t, source.openCount, 1)
		// reading it is no acknowledgment
		connect.AssertEqual(t, source.ackCount, 0)
	})
}

func TestSidecarSupportViewSends(t *testing.T) {
	source := testSupportConversation()
	source.delay = time.Second
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.write("  ")
		tab.settled()
		connect.AssertEqual(t, len(source.sent), 0)

		tab.SetDraft("it works now")
		tab.ReplyTo("41")
		tab.Send()
		tab.Send()
		synctest.Wait()
		snapshot := tab.app.read()
		connect.AssertEqual(t, snapshot.Sending, true)
		connect.AssertEqual(t, snapshot.CanSend, false)
		// the field holds still
		tab.SetDraft("typed meanwhile")

		snapshot = tab.settled()
		connect.AssertEqual(t, len(source.sent), 1)
		connect.AssertEqual(t, source.sent[0].text, "it works now")
		connect.AssertEqual(t, source.sent[0].entry, "41")
		connect.AssertEqual(t, snapshot.Sending, false)
		connect.AssertEqual(t, snapshot.Draft, "")
		connect.AssertEqual(t, snapshot.DraftVersion, int64(1))
		connect.AssertEqual(t, snapshot.ReplyEntry, "")
		row := tab.held("outbox:ref-1")
		connect.AssertEqual(t, row.OutboxId, SidecarSupportOutboxSending)
		connect.AssertEqual(t, row.Entry, "41")
		// the newest is last
		connect.AssertEqual(t, tab.holder.rows[len(tab.holder.rows)-1].Key, "outbox:ref-1")
	})
}

func TestSidecarSupportViewARefusalKeepsTheDraft(t *testing.T) {
	source := newTestSupportSource()
	source.answer = func(message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
		return &sidecarSupportSent{refusal: "rate_limited", retryAfter: time.Minute, secretFileIndex: -1}, nil
	}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.write("hello")
		synctest.Wait()
		sentAt := time.Now()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.RefusalId, SidecarSupportRefusedRate)
		connect.AssertEqual(t, snapshot.RetryAtMillis, sentAt.Add(time.Minute).UnixMilli())
		connect.AssertEqual(t, snapshot.CanSend, true)
		connect.AssertEqual(t, snapshot.DraftVersion, int64(0))
		// editing takes the line away
		tab.SetDraft("hello again")
		connect.AssertEqual(t, tab.settled().RefusalId, SidecarSupportRefusedNone)
	})
}

// A secret the scan found is sent only as the very message it read, and only on
// the person's word.
func TestSidecarSupportViewASecretIsSentOnlyOnTheWord(t *testing.T) {
	source := newTestSupportSource()
	source.answer = func(message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
		if message.secretConfirmed {
			return &sidecarSupportSent{secretFileIndex: -1}, nil
		}
		return &sidecarSupportSent{refusal: "secret_warned", secretClass: "api_key", secretFileIndex: -1}, nil
	}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.write("key=synthetic")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.AsksSecret, true)
		connect.AssertEqual(t, snapshot.SecretClassId, "api_key")
		connect.AssertEqual(t, snapshot.RefusalId, SidecarSupportRefusedNone)

		tab.KeepEditing()
		connect.AssertEqual(t, tab.settled().AsksSecret, false)
		tab.SendAnyway()
		tab.settled()
		connect.AssertEqual(t, len(source.sent), 1)

		tab.Send()
		tab.settled()
		tab.SendAnyway()
		tab.SendAnyway()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.AsksSecret, false)
		connect.AssertEqual(t, snapshot.DraftVersion, int64(1))
		connect.AssertEqual(t, len(source.sent), 3)
		connect.AssertEqual(t, source.sent[1].secretConfirmed, false)
		connect.AssertEqual(t, source.sent[2].secretConfirmed, true)
		connect.AssertEqual(t, source.sent[2].text, source.sent[1].text)
	})
}

func TestSidecarSupportViewAMessageRefusedForWantOfTheNoticeShowsIt(t *testing.T) {
	source := newTestSupportSource()
	source.answer = func(message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
		source.set(func() {
			text := *source.text
			text.TextVersion = 2
			text.Acknowledged = false
			source.text = &text
		})
		return &sidecarSupportSent{refusal: "disclosure_required", detail: "the core's line", secretFileIndex: -1}, nil
	}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.write("hello")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.NoticeWaits, true)
		connect.AssertEqual(t, snapshot.ComposerId, SidecarSupportComposerAsksFirst)
		connect.AssertEqual(t, snapshot.DraftVersion, int64(0))
		tab.AcknowledgeNotice(2, 1, "en")
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.NoticeWaits, false)
		connect.AssertEqual(t, snapshot.CanSend, true)
		// nothing went by itself
		connect.AssertEqual(t, len(source.sent), 1)

		// a core that asks for a notice that reads as acknowledged says why itself
		source.set(func() {
			source.answer = func(message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
				return &sidecarSupportSent{refusal: "disclosure_required", detail: "the core's line", secretFileIndex: -1}, nil
			}
		})
		tab.Send()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.NoticeWaits, false)
		connect.AssertEqual(t, snapshot.RefusalId, SidecarSupportRefusedOther)
		connect.AssertEqual(t, snapshot.RefusalDetail, "the core's line")
	})
}

// A message whose answer was lost is looked for, never sent again by itself.
func TestSidecarSupportViewALostAnswer(t *testing.T) {
	for _, went := range []bool{true, false} {
		t.Run(fmt.Sprintf("went %t", went), func(t *testing.T) {
			source := testSupportConversation()
			source.answer = func(message *sidecarSupportOutgoing) (*sidecarSupportSent, error) {
				if went {
					source.set(func() { source.queueWithLock(message) })
				}
				return nil, errors.New("the answer was lost")
			}
			testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
				// an earlier message of the same words is not this one
				tab.write("a crash")
				snapshot := tab.settled()
				connect.AssertEqual(t, len(source.sent), 1)
				connect.AssertEqual(t, snapshot.Sending, false)
				if went {
					connect.AssertEqual(t, snapshot.DraftVersion, int64(1))
					connect.AssertEqual(t, snapshot.RefusalId, SidecarSupportRefusedNone)
				} else {
					connect.AssertEqual(t, snapshot.DraftVersion, int64(0))
					connect.AssertEqual(t, snapshot.RefusalId, SidecarSupportRefusedUnknown)
				}
			})
		})
	}
}

func TestSidecarSupportViewAnAnswerAfterABackgroundStillSettlesTheMessage(t *testing.T) {
	source := newTestSupportSource()
	source.delay = 10 * time.Second
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.write("hello")
		synctest.Wait()
		tab.Stop()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Sending, false)
		connect.AssertEqual(t, snapshot.DraftVersion, int64(1))
		tab.Start()
		tab.settled()
		connect.AssertEqual(t, len(source.sent), 1)
	})
}

func TestSidecarSupportViewSavesAndRestoresTheDraft(t *testing.T) {
	source := testSupportConversation()
	source.delay = 10 * time.Second
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		open := func() *testSupport {
			tab := newTestSupport(t, ownerCtx, source, defaultSidecarSupportViewSettings())
			tab.Start()
			return tab
		}
		first := open()
		connect.AssertEqual(t, first.Save(), "")
		first.settled()
		first.SetDraft("half")
		first.ReplyTo("41")
		first.settled()
		half := first.Save()
		first.Send()
		synctest.Wait()
		sending := first.Save()
		first.Close()

		second := open()
		second.Restore(half)
		snapshot := second.settled()
		connect.AssertEqual(t, snapshot.Draft, "half")
		connect.AssertEqual(t, snapshot.ReplyEntry, "41")
		connect.AssertEqual(t, snapshot.CanSend, true)
		// what is typed is not written over
		second.Restore(half)
		connect.AssertEqual(t, second.settled().DraftVersion, int64(1))
		second.Close()

		// it was on its way, and went
		third := open()
		third.Restore(sending)
		synctest.Wait()
		connect.AssertEqual(t, third.app.read().Sending, true)
		snapshot = third.settled()
		connect.AssertEqual(t, snapshot.Sending, false)
		connect.AssertEqual(t, snapshot.Draft, "")
		connect.AssertEqual(t, len(source.sent), 1)
		third.Close()

		// another person's is not taken, nor what is not a draft
		source.owner = "person-b"
		fourth := open()
		fourth.Restore(half)
		fourth.Restore("{")
		fourth.Restore("")
		connect.AssertEqual(t, fourth.settled().DraftVersion, int64(0))
		connect.AssertEqual(t, fourth.Save(), "")
		fourth.Close()
		sidecarViewSettle()
	})
}

func TestSidecarSupportViewAttaches(t *testing.T) {
	source := newTestSupportSource()
	source.files = map[string]int64{"/root/a": 100, "/root/b": 200, "/root/c": 300, "/root/d": 400}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.SetFileRoot("/root")
		// nothing is taken with the sheet closed
		tab.AddFile("a.png", "a")
		connect.AssertEqual(t, tab.settled().Selection.Files.Len(), 0)

		tab.OpenAttach()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.AttachOpen, true)
		connect.AssertEqual(t, snapshot.Selection.CheckedCount, 0)
		connect.AssertEqual(t, snapshot.Selection.BundleChecked, false)
		tab.AddFile("a.png", "a")
		tab.AddFile("b.png", "b")
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.Selection.Files.Len(), 2)
		connect.AssertEqual(t, snapshot.Selection.Files.Get(1).ByteCount, int64(200))
		connect.AssertEqual(t, snapshot.Selection.FilesChecked, true)
		connect.AssertEqual(t, snapshot.Selection.CheckedCount, 1)
		// the sheet closed with no Add leaves nothing
		tab.CloseAttach()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.Attached.Files.Len(), 0)
		connect.AssertEqual(t, snapshot.Selection.Files.Len(), 0)

		tab.OpenAttach()
		tab.AddFile("a.png", "a")
		tab.SetBundleChecked(true)
		tab.settled()
		tab.Attach()
		connect.AssertEqual(t, tab.settled().Attached.CheckedCount, 2)
		tab.write("look")
		snapshot = tab.settled()
		connect.AssertEqual(t, source.sent[0].logs, true)
		connect.AssertEqual(t, source.sent[0].fileRoot, "/root")
		connect.AssertEqual(t, len(source.sent[0].files), 1)
		// the next message starts with none
		connect.AssertEqual(t, snapshot.Attached.CheckedCount, 0)
		tab.write("and more")
		tab.settled()
		connect.AssertEqual(t, len(source.sent[1].files), 0)
		connect.AssertEqual(t, source.sent[1].logs, false)
	})
}

func TestSidecarSupportViewFilesAreCheckedAndBounded(t *testing.T) {
	source := newTestSupportSource()
	source.files = map[string]int64{"/root/a": 100, "/root/b": 200, "/root/c": 300, "/root/d": 400}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.SetFileRoot("/root")
		tab.OpenAttach()
		tab.AddFile("a.png", "a")
		tab.AddFile("no.png", "no")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.SelectionErrorId, SidecarSupportFileErrorRefused)
		connect.AssertEqual(t, snapshot.SelectionErrorName, "no.png")
		connect.AssertEqual(t, snapshot.Selection.Files.Len(), 1)

		for _, name := range []string{"b", "c", "d"} {
			tab.AddFile(name+".png", name)
		}
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.SelectionErrorId, SidecarSupportFileErrorLimit)
		connect.AssertEqual(t, snapshot.Selection.Files.Len(), snapshot.FileMaxCount)

		for snapshot.Selection.Files.Len() != 0 {
			tab.RemoveFile(snapshot.Selection.Files.Get(0).Key)
			snapshot = tab.settled()
		}
		connect.AssertEqual(t, snapshot.Selection.FilesChecked, false)
		tab.SetFilesChecked(true)
		connect.AssertEqual(t, tab.settled().Selection.FilesChecked, false)

		// one checked for a sheet that closed is dropped
		source.set(func() { source.delay = time.Second })
		tab.AddFile("a.png", "a")
		synctest.Wait()
		connect.AssertEqual(t, tab.app.read().SelectionBusy, true)
		tab.CloseAttach()
		tab.OpenAttach()
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.SelectionBusy, false)
		connect.AssertEqual(t, snapshot.Selection.Files.Len(), 0)
	})
}

func TestSidecarSupportViewTheBundleIsPreviewed(t *testing.T) {
	source := testSupportConversation()
	source.logs = &SidecarSupportBundle{EventCount: 2, Text: "version: 1\nfirst\nsecond"}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		connect.AssertEqual(t, tab.settled().Bundle == nil, true)
		tab.OpenAttach()
		tab.ReadBundle()
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Bundle.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.Bundle.Text, source.logs.Text)
		// previewing checks nothing
		connect.AssertEqual(t, snapshot.Selection.BundleChecked, false)
		// hidden while it is made, it is made again once the page is back
		tab.ReadBundle()
		tab.Stop()
		tab.settled()
		tab.Start()
		connect.AssertEqual(t, tab.settled().Bundle.Text, source.logs.Text)
		tab.CloseBundle()
		connect.AssertEqual(t, tab.settled().Bundle == nil, true)

		source.set(func() { source.logErr = errors.New("no answer") })
		tab.ReadBundle()
		connect.AssertEqual(t, tab.settled().Bundle.Read.State, SidecarReadFailed)

		// the bundle of another message is another one: it is checked again
		tab.SetBundleChecked(true)
		tab.Attach()
		connect.AssertEqual(t, tab.settled().Attached.BundleChecked, true)
		tab.ReplyTo("41")
		connect.AssertEqual(t, tab.settled().Attached.BundleChecked, false)
	})
}

func TestSidecarSupportViewRepliesOnlyToWhatSupportHolds(t *testing.T) {
	source := testSupportConversation()
	source.pages.outbox = []*sidecarSupportOutboxMessage{{clientRef: "a", entry: "39", stateId: SidecarSupportOutboxNotSent, text: "waits"}}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.ReplyTo("39")
		connect.AssertEqual(t, tab.settled().ReplyEntry, "")
		tab.Delete("39")
		tab.settled()
		connect.AssertEqual(t, len(source.pages.items), 2)
		tab.ReplyTo("40")
		connect.AssertEqual(t, tab.settled().ReplyEntry, "40")
		tab.ClearReply()
		connect.AssertEqual(t, tab.settled().ReplyEntry, "")
	})
}

func TestSidecarSupportViewDeletesThenOffersToErase(t *testing.T) {
	source := testSupportConversation()
	source.progress = []sidecarSupportErasureState{
		{stateId: SidecarSupportErasureRuns, entryCount: 4, teamKeepsRow: true},
		{stateId: SidecarSupportErasureRuns, entryCount: 4, erasedCount: 2, teamKeepsRow: true},
		{stateId: SidecarSupportErasureDone, entryCount: 4, erasedCount: 4, teamKeepsRow: true},
	}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		// nothing is offered before a delete
		tab.EraseRecord("41")
		connect.AssertEqual(t, tab.settled().Erasure.StateId, SidecarSupportErasureNone)

		tab.ReplyTo("41")
		tab.Delete("41")
		tab.Delete("41")
		snapshot := tab.settled()
		connect.AssertEqual(t, testSupportRowKeys(tab.holder.rows), []string{"message:40:1"})
		connect.AssertEqual(t, snapshot.ReplyEntry, "")
		connect.AssertEqual(t, snapshot.BusyIds.Len(), 0)
		connect.AssertEqual(t, snapshot.Erasure.StateId, SidecarSupportErasureOffered)
		connect.AssertEqual(t, snapshot.Erasure.Entry, "41")
		connect.AssertEqual(t, len(source.erased), 0)

		tab.EraseRecord("41")
		tab.EraseRecord("41")
		synctest.Wait()
		connect.AssertEqual(t, tab.app.read().Erasure.StateId, SidecarSupportErasureRuns)
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.Erasure.StateId, SidecarSupportErasureDone)
		connect.AssertEqual(t, snapshot.Erasure.ErasedCount, int64(4))
		connect.AssertEqual(t, snapshot.Erasure.TeamKeepsRow, true)
		connect.AssertEqual(t, source.erased, []string{"41"})
		tab.CloseErasure()
		connect.AssertEqual(t, tab.settled().Erasure.StateId, SidecarSupportErasureNone)
	})
}

// A page that is away looks at no erasure, though what came of the person's yes
// still counts, and once it shows again it looks on, one look at a time.
func TestSidecarSupportViewAHiddenPageLooksAtNoErasure(t *testing.T) {
	source := testSupportConversation()
	source.progress = []sidecarSupportErasureState{
		{stateId: SidecarSupportErasureRuns, entryCount: 4},
		{stateId: SidecarSupportErasureDone, entryCount: 4, erasedCount: 4},
	}
	looks := func() (count int) {
		source.set(func() { count = source.looks })
		return
	}
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.Delete("41")
		tab.settled()
		tab.EraseRecord("41")
		tab.Stop()
		sidecarViewSettle()
		connect.AssertEqual(t, source.erased, []string{"41"})
		erasure := tab.GetSnapshot().Erasure
		connect.AssertEqual(t, erasure.StateId, SidecarSupportErasureRuns)
		connect.AssertEqual(t, erasure.EntryCount, int64(4))
		connect.AssertEqual(t, looks(), 1)

		tab.Start()
		tab.Refresh()
		connect.AssertEqual(t, tab.settled().Erasure.StateId, SidecarSupportErasureDone)
		connect.AssertEqual(t, looks(), 2)
	})
}

// The person confirms for the item they were asked about, though another's
// delete ends meanwhile.
func TestSidecarSupportViewErasesOnlyTheItemItOffered(t *testing.T) {
	source := testSupportConversation()
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.Delete("41")
		connect.AssertEqual(t, tab.settled().Erasure.Entry, "41")
		tab.Delete("40")
		tab.EraseRecord("41")
		connect.AssertEqual(t, tab.settled().Erasure.Entry, "40")
		tab.EraseRecord("41")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Erasure.StateId, SidecarSupportErasureOffered)
		connect.AssertEqual(t, source.erased, []string{"41"})
	})
}

func TestSidecarSupportViewAFailedActKeepsTheItem(t *testing.T) {
	source := testSupportConversation()
	source.pages.outbox = []*sidecarSupportOutboxMessage{
		{clientRef: "a", stateId: SidecarSupportOutboxNotSent, createdMillis: 1, text: "waits"},
		{clientRef: "b", stateId: SidecarSupportOutboxSending, createdMillis: 2, text: "goes"},
	}
	source.actErr = errors.New("no answer")
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.Delete("41")
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.FailedActId, SidecarSupportActDelete)
		connect.AssertEqual(t, snapshot.FailedId, "41")
		connect.AssertEqual(t, snapshot.Erasure.StateId, SidecarSupportErasureNone)
		connect.AssertEqual(t, len(tab.holder.rows), 6)

		tab.Discard("a")
		connect.AssertEqual(t, tab.settled().FailedActId, SidecarSupportActDiscard)
		source.set(func() { source.actErr = nil })
		source.set(func() { source.resendOf = &sidecarSupportSent{refusal: "not_found"} })
		tab.Resend("a")
		connect.AssertEqual(t, tab.settled().FailedActId, SidecarSupportActResend)
		source.set(func() { source.resendOf = nil })
		tab.Resend("a")
		connect.AssertEqual(t, tab.settled().FailedActId, SidecarSupportActNone)

		// what is on its way is neither sent again nor taken off
		tab.Resend("b")
		tab.Discard("b")
		tab.settled()
		connect.AssertEqual(t, source.resent, []string{"a", "a"})
		connect.AssertEqual(t, len(source.pages.outbox), 2)
		tab.Discard("a")
		connect.AssertEqual(t, tab.held("outbox:a") == nil, true)
	})
}

func TestSidecarSupportViewAgents(t *testing.T) {
	source := newTestSupportSource()
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		tab.SetAgents(true, true)
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.Agents.MayAttach, true)
		connect.AssertEqual(t, snapshot.Agents.Busy, false)
		source.set(func() { source.actErr = errors.New("no answer") })
		tab.SetAgents(false, false)
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.Agents.MayWrite, true)
		connect.AssertEqual(t, snapshot.FailedActId, SidecarSupportActAgents)
	})
}

// A switch that the person didn't move isn't written: what is shown of it may be older than what they set elsewhere.
func TestSidecarSupportViewWritesTheMovedSwitchAlone(t *testing.T) {
	source := newTestSupportSource()
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		shown := tab.settled().Agents
		tab.SetAgents(shown.MayWrite, shown.MayAttach)
		tab.settled()
		connect.AssertEqual(t, len(source.agentChanges), 0)
		// the other one changed on another device, which this page hasn't read yet
		source.set(func() { source.state.agents.MayWrite = !shown.MayWrite })
		tab.SetAgents(shown.MayWrite, !shown.MayAttach)
		snapshot := tab.settled()
		connect.AssertEqual(t, len(source.agentChanges), 1)
		connect.AssertEqual(t, source.agentChanges[0].mayWrite == nil, true)
		connect.AssertEqual(t, *source.agentChanges[0].mayAttach, !shown.MayAttach)
		connect.AssertEqual(t, snapshot.Agents.MayWrite, !shown.MayWrite)
		connect.AssertEqual(t, snapshot.Agents.MayAttach, !shown.MayAttach)
	})
}

func TestSidecarSupportViewFiltersAndSearches(t *testing.T) {
	source := newTestSupportSource()
	source.pages = *testSupportPagesOf(40, 3)
	testSupportShown(t, source, func(t *testing.T, tab *testSupport) {
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.ShowsDays, true)
		connect.AssertEqual(t, snapshot.ShowsFilters, true)
		connect.AssertEqual(t, snapshot.List.TotalCount, 120)
		connect.AssertEqual(t, snapshot.List.HasOlder, true)

		tab.SetFilter(SidecarSupportStatusFixed)
		snapshot = tab.settled()
		connect.AssertEqual(t, len(tab.holder.rows), 12)
		connect.AssertEqual(t, snapshot.FilterStatusId, SidecarSupportStatusFixed)
		// all that is shown of it, not all there is
		connect.AssertEqual(t, snapshot.List.TotalCount, 12)
		tab.SetFilter("not a status")
		connect.AssertEqual(t, tab.settled().FilterStatusId, SidecarSupportStatusFixed)
		tab.SetFilter("")
		tab.settled()

		// a word is read once it is typed, not at each letter
		readCount := source.pages.readCount
		for _, query := range []string{"m", "me", "message 2 of 39"} {
			tab.Search(query)
		}
		snapshot = tab.settled()
		connect.AssertEqual(t, testSupportRowKeys(tab.holder.rows), []string{"message:1039:3"})
		connect.AssertEqual(t, source.pages.readCount-readCount, 2)
		connect.AssertEqual(t, snapshot.Query, "message 2 of 39")

		// hidden before the word was read, it shows what the word finds once it is back
		tab.Search("")
		tab.settled()
		tab.Search("message 2 of 38")
		synctest.Wait()
		tab.Stop()
		tab.settled()
		tab.Start()
		tab.settled()
		connect.AssertEqual(t, testSupportRowKeys(tab.holder.rows), []string{"message:1038:3"})

		// nothing found is an empty answer, not an empty conversation
		tab.Search("nothing says this")
		snapshot = tab.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, snapshot.ShowsFilters, true)
		tab.Search("")
		connect.AssertEqual(t, len(tab.held("message:1039:3").Text) != 0, true)
	})
}

func TestSidecarSupportViewAFewMessagesShowNoDaysAndNoFilters(t *testing.T) {
	testSupportShown(t, testSupportConversation(), func(t *testing.T, tab *testSupport) {
		snapshot := tab.settled()
		connect.AssertEqual(t, snapshot.ShowsDays, false)
		connect.AssertEqual(t, snapshot.ShowsFilters, false)
		connect.AssertEqual(t, snapshot.List.TotalCount, 4)
	})
}
