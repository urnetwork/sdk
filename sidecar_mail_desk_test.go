//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_desk_test.go -- a mailbox for the tests of Burner's controllers,
// and the desk they share: its text rules, the book, and the changes a person
// makes. No core and no Sidecar is behind it.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	testMailAdmin  = "admin@net.example"
	testMailSam    = "sam@net.example"
	testMailFamily = "family@net.example"
	testMailRepo   = "11111111-1111-1111-1111-111111111111"
	testMailGroup  = "22222222-2222-2222-2222-222222222222"
)

// A mailbox as large as a test says. It answers as the core does: a page is
// newest first from the newest or a cursor, one selection after a bounded scan.
// Safe for concurrent use.
type testMailbox struct {
	lock sync.Mutex

	left bool
	book *sidecarDeskBook
	// the messages, 0 the newest, made as they are asked for; what a test set
	// itself stands in set
	count      int
	timeMillis int64
	mailAt     func(i int) *sidecarDeskMail
	set        map[int]*sidecarDeskMail
	scanCount  int
	unread     *sidecarDeskUnread
	// what has arrived and is not let in yet, newest first
	waiting []*sidecarDeskMail

	// what each call waits for, and answers with
	delay       time.Duration
	bookErr     error
	mailErr     error
	flagErr     error
	flagDelay   time.Duration
	statusDelay time.Duration
	teachFailed int
	unreadable  int
	// a cursor that goes nowhere, for the next pages
	stuck bool

	// the network's mail indexer on a cloud computer
	indexerNotice testIndexerNotice

	bookReads   int
	unreadReads int
	requests    []sidecarDeskMailRequest
	flags       []string

	// what a message holds beside its row, set before it is read; nil for a text
	// alone
	messageOf func(mail *sidecarDeskMail) *sidecarDeskMessage
	// a message as it was sent, by its id, set before it is read; nil for one with
	// no HTML
	sentOf func(id string) (*sidecar.MailSentMessage, error)
	// how long a picture takes, and the pictures read, by their numbers
	pictureDelay time.Duration
	pictureReads []int
	// the messages whose pictures from the web were asked for, what the next load
	// answers ("" a name of its own), and what came of each picture read by its
	// number, how long each takes, and how many were read at once at most
	pictureLoads []string
	pictureLoad  func() (string, error)
	loadedOf     func(number int) (*SidecarMailPictureCopy, error)
	loadedDelay  time.Duration
	loadedReads  []int
	loadedNow    int
	loadedAtOnce int
	// what a file's reading waits for and answers with, and the files read, by their
	// numbers
	fileDelay time.Duration
	fileErr   error
	fileReads []int
	// the messages read, by their numbers
	messageReads []int
	// what the next Unsubscribe comes to, and the messages it was asked for
	unsubscribeState string
	unsubscribeErr   error
	unsubscribes     []int
	// the ctx of each thing the person asked for that may need an approval
	presses []context.Context

	// "Send when approved" as this device keeps it, each choice written, and what
	// a write answers
	choice    sidecarDeskSendChoice
	choiceErr error
	choices   []bool

	listens  map[int]*testMailListen
	listenId int

	// what the status says of the trash, and how often it was asked
	trash      *sidecarDeskTrash
	trashReads int
}

type testMailListen struct {
	book  func()
	inbox func()
}

func testMailBook() *sidecarDeskBook {
	taken := sidecarDeskPreference{inAllInboxes: true, notify: true}
	return &sidecarDeskBook{
		coverage: "indexer",
		addresses: []*sidecarDeskAddress{
			{address: testMailAdmin, kind: sidecarDeskKindAdmin, known: true, mine: true, sidecarDeskPreference: taken},
			{address: testMailSam, kind: sidecarDeskKindId, known: true, mine: true, sidecarDeskPreference: taken},
		},
		groups: []*sidecarDeskGroup{{
			address: testMailFamily, repoId: testMailGroup, known: true, manages: true,
			members: []*sidecarDeskMember{{memberId: "01", me: true}}, sidecarDeskPreference: taken,
		}},
		categories: []*sidecarDeskCategory{{
			label: "otter-52", state: sidecarDeskCategoryLive, currentAddress: "shop@otter-52.net.example",
			sites: []*sidecarDeskSite{{title: "Corner Shop"}},
			history: []*sidecarDeskCategoryAddress{
				{label: "heron-11", address: "shop@heron-11.net.example", state: sidecarDeskCategoryLive},
				{label: "otter-52", address: "shop@otter-52.net.example", state: sidecarDeskCategoryLive, current: true},
			},
		}},
		people: []*sidecarDeskPerson{{memberId: "01", role: "owner", me: true}},
	}
}

// A mailbox of count messages to sam@, a second apart, the newest now.
func newTestMailbox(count int) *testMailbox {
	self := &testMailbox{
		book:       testMailBook(),
		count:      count,
		timeMillis: time.Now().UnixMilli(),
		set:        map[int]*sidecarDeskMail{},
		scanCount:  4096,
		unread: &sidecarDeskUnread{
			addresses: map[string]int{testMailSam: 5}, categories: map[string]int{"otter-52": 2}, inboxes: 5, complete: true,
		},
		choice:  sidecarDeskSendChoice{offered: true},
		listens: map[int]*testMailListen{},
	}
	self.mailAt = func(i int) *sidecarDeskMail {
		return &sidecarDeskMail{
			id:         testMailId(self.count - i),
			repoId:     testMailRepo,
			address:    testMailSam,
			timeMillis: self.timeMillis - int64(i)*1000,
			from:       "Dana <dana@sender.example>",
			subject:    "Subject",
			tlsLabel:   "validated",
		}
	}
	return self
}

// The id of the n-th message that came, 1 the oldest.
func testMailId(n int) string {
	return fmt.Sprintf("200001/00000000-0000-0000-0000-%012d", n)
}

func testMailNumber(id string) int {
	n := 0
	fmt.Sscanf(id[strings.LastIndex(id, "-")+1:], "%d", &n)
	return n
}

func (self *testMailbox) do(change func()) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change()
}

// What a double's field holds now, read under its lock: a call that comes later
// may still write it, however long the test waited.
func testMailHeld[T any](double interface{ do(change func()) }, field *T) T {
	var held T
	double.do(func() { held = *field })
	return held
}

// Tells those that listen that the inbox changed, or the book.
func (self *testMailbox) tell(book bool) {
	listens := []*testMailListen{}
	self.do(func() {
		for _, listen := range self.listens {
			listens = append(listens, listen)
		}
	})
	for _, listen := range listens {
		if book {
			listen.book()
		} else {
			listen.inbox()
		}
	}
}

func (self *testMailbox) mailWithLock(i int) *sidecarDeskMail {
	if mail, ok := self.set[i]; ok {
		return mail
	}
	return self.mailAt(i)
}

// Changes the message at a place of the mailbox, as another device would.
func (self *testMailbox) change(i int, change func(mail *sidecarDeskMail)) {
	self.do(func() {
		mail := *self.mailWithLock(i)
		change(&mail)
		self.set[i] = &mail
	})
}

func (self *testMailbox) current() bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	return !self.left
}

func (self *testMailbox) listen(book func(), inbox func()) Sub {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.listenId += 1
	id := self.listenId
	self.listens[id] = &testMailListen{book: book, inbox: inbox}
	return newSub(func() {
		self.do(func() {
			delete(self.listens, id)
		})
	})
}

func (self *testMailbox) readSendWhenApproved(ctx context.Context) (*sidecarDeskSendChoice, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	choice := self.choice
	return &choice, nil
}

func (self *testMailbox) setSendWhenApproved(ctx context.Context, on bool) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.choices = append(self.choices, on)
	if self.choiceErr == nil {
		self.choice.on = on
	}
	return self.choiceErr
}

func (self *testMailbox) readBook(ctx context.Context) (*sidecarDeskBook, error) {
	var delay time.Duration
	self.do(func() {
		self.bookReads += 1
		delay = self.delay
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.book, self.bookErr
}

func (self *testMailbox) readStatus(ctx context.Context) (*sidecarDeskStatus, error) {
	time.Sleep(testMailHeld(self, &self.statusDelay))
	self.lock.Lock()
	defer self.lock.Unlock()
	self.trashReads += 1
	if self.mailErr != nil {
		return nil, self.mailErr
	}
	return &sidecarDeskStatus{enabled: true, indexer: SidecarMailIndexerStanding, trash: self.trash}, nil
}

func (self *testMailbox) readUnread(ctx context.Context) (*sidecarDeskUnread, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.unreadReads += 1
	return self.unread, self.mailErr
}

func (self *testMailbox) readMail(ctx context.Context, request *sidecarDeskMailRequest) (*sidecarDeskMailPage, error) {
	// read, and then on its way for the delay
	page, delay, err := func() (*sidecarDeskMailPage, time.Duration, error) {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.requests = append(self.requests, *request)
		if self.mailErr != nil {
			return nil, self.delay, self.mailErr
		}
		return self.pageWithLock(request), self.delay, nil
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return page, err
}

func (self *testMailbox) pageWithLock(request *sidecarDeskMailRequest) *sidecarDeskMailPage {
	page := &sidecarDeskMailPage{unreadableCount: self.unreadable}
	if request.cursor == "" {
		// as the core names it: beside the newest page, a page of it at most
		count := min(len(self.waiting), request.limit)
		page.waiting, page.waitingMore = self.waiting[:count], count < len(self.waiting)
	}
	i := 0
	if after, ok := sidecarMailMarkOfCursor(request.cursor); ok {
		// the first message past the place: a second apart, so near its time's
		i = max(int((self.timeMillis-after.timeMillis)/1000)-1, 0)
		for i < self.count && self.mailWithLock(i).mark().compare(after) <= 0 {
			i += 1
		}
	}
	if self.stuck && request.cursor != "" {
		page.cursor = request.cursor
		return page
	}
	for scanned := 0; i < self.count; i += 1 {
		mail := self.mailWithLock(i)
		scanned += 1
		if self.selects(request, mail) {
			page.mails = append(page.mails, mail)
		}
		if request.limit <= len(page.mails) || self.scanCount <= scanned {
			if i+1 < self.count {
				page.cursor = mail.mark().cursor()
			}
			break
		}
	}
	return page
}

func (self *testMailbox) selects(request *sidecarDeskMailRequest, mail *sidecarDeskMail) bool {
	switch {
	case !mail.inFolder(request.folder):
		return false
	case 0 < len(request.addresses):
		return slices.ContainsFunc(request.addresses, func(address string) bool {
			return strings.EqualFold(address, mail.address)
		})
	case request.category != "":
		return mail.category() == request.category
	}
	return mail.category() == "" || request.folder == sidecarDeskFolderAll
}

func (self *testMailbox) setFlags(ctx context.Context, id string, flags *sidecarDeskFlags) (int, error) {
	var delay time.Duration
	self.do(func() {
		self.flags = append(self.flags, fmt.Sprintf("%d %s", testMailNumber(id), testMailFlagsText(flags)))
		delay = self.flagDelay
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return 0, err
	}
	teachFailed, err := func() (int, error) {
		self.lock.Lock()
		defer self.lock.Unlock()
		if self.flagErr != nil {
			return 0, self.flagErr
		}
		i := self.count - testMailNumber(id)
		self.set[i] = self.mailWithLock(i).applied(flags)
		return self.teachFailed, nil
	}()
	if err == nil {
		self.tell(false)
	}
	return teachFailed, err
}

func (self *testMailbox) readMessage(ctx context.Context, id string) (*sidecarDeskMessage, error) {
	message, delay, err := func() (*sidecarDeskMessage, time.Duration, error) {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.messageReads = append(self.messageReads, testMailNumber(id))
		if self.mailErr != nil {
			return nil, self.delay, self.mailErr
		}
		i := self.count - testMailNumber(id)
		if i < 0 || self.count <= i {
			return nil, self.delay, nil
		}
		mail := self.mailWithLock(i)
		if self.messageOf != nil {
			return self.messageOf(mail), self.delay, nil
		}
		return &sidecarDeskMessage{mail: mail, text: "Still on?", labelStatement: "Validated: a test", replyFrom: mail.address}, self.delay, nil
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return message, err
}

func (self *testMailbox) readSent(ctx context.Context, id string) (*sidecarDeskSent, error) {
	sentOf, delay := func() (func(id string) (*sidecar.MailSentMessage, error), time.Duration) {
		self.lock.Lock()
		defer self.lock.Unlock()
		return self.sentOf, self.delay
	}()
	if err := sidecarViewWait(ctx, delay); err != nil || sentOf == nil {
		return nil, err
	}
	message, err := sentOf(id)
	return sidecarDeskSentOf(message), err
}

func (self *testMailbox) readSentPicture(ctx context.Context, id string, number int) (*SidecarMailPictureCopy, error) {
	var delay time.Duration
	self.do(func() {
		self.pictureReads = append(self.pictureReads, number)
		delay = self.pictureDelay
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return nil, err
	}
	return &SidecarMailPictureCopy{Number: number, Type: "image/png", Width: 2, Height: 1, Data: []byte{1, 2, 3}}, nil
}

func (self *testMailbox) loadPictures(ctx context.Context, id string) (string, error) {
	var load func() (string, error)
	self.do(func() {
		self.pictureLoads = append(self.pictureLoads, id)
		load = self.pictureLoad
	})
	if load != nil {
		return load()
	}
	return "load of " + id, nil
}

func (self *testMailbox) readLoadedPicture(ctx context.Context, id string, load string, number int) (*SidecarMailPictureCopy, error) {
	if load != "load of "+id {
		return nil, errors.New("another message's load")
	}
	var loadedOf func(number int) (*SidecarMailPictureCopy, error)
	var delay time.Duration
	self.do(func() {
		self.loadedReads = append(self.loadedReads, number)
		self.loadedNow += 1
		self.loadedAtOnce = max(self.loadedAtOnce, self.loadedNow)
		loadedOf, delay = self.loadedOf, self.loadedDelay
	})
	err := sidecarViewWait(ctx, delay)
	self.do(func() { self.loadedNow -= 1 })
	if err != nil {
		return nil, err
	}
	if loadedOf != nil {
		return loadedOf(number)
	}
	return &SidecarMailPictureCopy{Number: number, Type: "image/jpeg", Width: 3, Height: 2, Data: []byte{byte(number)}}, nil
}

// A file's bytes are its message's id and its number.
func (self *testMailbox) readSentFile(ctx context.Context, id string, number int, out io.Writer) error {
	var delay time.Duration
	var fileErr error
	self.do(func() {
		self.fileReads = append(self.fileReads, number)
		delay, fileErr = self.fileDelay, self.fileErr
	})
	if _, err := fmt.Fprintf(out, "%s %d", id, number); err != nil {
		return err
	}
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	return fileErr
}

func (self *testMailbox) unsubscribe(ctx context.Context, id string) (string, error) {
	var delay time.Duration
	self.do(func() {
		self.presses = append(self.presses, ctx)
		self.unsubscribes = append(self.unsubscribes, testMailNumber(id))
		delay = self.flagDelay
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return "", err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.unsubscribeState, self.unsubscribeErr
}

func testMailFlagsText(flags *sidecarDeskFlags) string {
	parts := []string{}
	add := func(name string, value *bool) {
		if value != nil {
			parts = append(parts, fmt.Sprintf("%s=%t", name, *value))
		}
	}
	add("seen", flags.seen)
	add("flagged", flags.flagged)
	add("trash", flags.trash)
	add("archive", flags.archive)
	if flags.verdict != "" {
		parts = append(parts, "verdict="+flags.verdict)
	}
	return strings.Join(parts, " ")
}

// What was asked since the last call of it.
func (self *testMailbox) takeRequests() []sidecarDeskMailRequest {
	self.lock.Lock()
	defer self.lock.Unlock()
	requests := self.requests
	self.requests = nil
	return requests
}

// The person's choice "Send when approved": off until they make it, one for all of
// Burner's screens on this device, and as the device keeps it.
func TestMailDeskSendWhenApproved(t *testing.T) {
	open := func(ctx context.Context, box *testMailbox) (*sidecarMailDesk, Sub) {
		desk := newSidecarMailDesk(ctx, box, defaultSidecarMailDeskSettings())
		sub := desk.follow(func() {})
		sidecarViewSettle()
		return desk, sub
	}
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailbox(1)
		desk, sub := open(ctx, box)
		if choice := desk.current().choice; !choice.offered || choice.on || desk.current().finishesOnApproval() {
			t.Fatalf("before anybody chose it is %+v", choice)
		}
		// it counts at once, and is written once for each choice, in order
		if desk.setSendWhenApproved(true); !desk.current().finishesOnApproval() {
			t.Error("a choice did not count at once")
		}
		desk.setSendWhenApproved(true)
		if desk.setSendWhenApproved(false); desk.current().finishesOnApproval() {
			t.Error("a choice taken back counted on")
		}
		desk.setSendWhenApproved(true)
		if sidecarViewSettle(); !slices.Equal(testMailHeld(box, &box.choices), []bool{true, false, true}) || !testMailHeld(box, &box.choice).on {
			t.Errorf("the device was told %v", testMailHeld(box, &box.choices))
		}
		// one that the device could not keep shows as it was
		box.do(func() { box.choiceErr = errors.New("full") })
		desk.setSendWhenApproved(false)
		if sidecarViewSettle(); !desk.current().finishesOnApproval() {
			t.Error("a choice that was not kept shows as made")
		}
		box.do(func() { box.choiceErr = nil })
		desk.setSendWhenApproved(false)
		desk.setSendWhenApproved(true)
		if sidecarViewSettle(); !desk.current().finishesOnApproval() || !testMailHeld(box, &box.choice).on {
			t.Error("a choice made again was not kept")
		}
		// a later visit has it, and another member nothing of it
		sub.Close()
		desk.Close()
		if desk, sub = open(ctx, box); !desk.current().finishesOnApproval() {
			t.Error("a later visit lost the choice")
		}
		defer desk.Close()
		defer sub.Close()
		box.do(func() {
			box.left = true
			box.choices = nil
		})
		desk.setSendWhenApproved(false)
		if sidecarViewSettle(); len(testMailHeld(box, &box.choices)) != 0 || desk.current().finishesOnApproval() {
			t.Error("another member has the choice, or changed it")
		}
	})
	// a device that cannot finish what a person approves
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		box := newTestMailbox(1)
		box.choice = sidecarDeskSendChoice{}
		desk, sub := open(ctx, box)
		defer desk.Close()
		defer sub.Close()
		desk.setSendWhenApproved(true)
		if sidecarViewSettle(); desk.current().finishesOnApproval() || desk.current().choice.offered || len(testMailHeld(box, &box.choices)) != 0 {
			t.Errorf("a device that cannot do it has %+v", desk.current().choice)
		}
	})
}

func TestMailSender(t *testing.T) {
	for _, vector := range []struct {
		from    string
		name    string
		address string
		initial string
	}{
		{`Dana <dana@sender.example>`, "Dana", "dana@sender.example", "D"},
		{`"Dana Ortiz" <dana@sender.example>`, "Dana Ortiz", "dana@sender.example", "D"},
		{`dana@sender.example`, "", "dana@sender.example", "D"},
		{`<dana@sender.example>`, "", "dana@sender.example", "D"},
		// a name that is an address is the sender's claim: the true one is beside it
		{`bank@bank.example <x@sender.example>`, "bank@bank.example", "x@sender.example", "B"},
		{`"" <dana@sender.example>`, "", "dana@sender.example", "D"},
		{`Dana <dana`, "", "Dana <dana", "D"},
		{`(3rd) <a@b.example>`, "(3rd)", "a@b.example", "3"},
		{"\u202eDana <dana@sender.example>", "Dana", "dana@sender.example", "D"},
		{`émile <e@b.example>`, "émile", "e@b.example", "É"},
		{`...`, "", "...", ""},
		{``, "", "", ""},
	} {
		sender := sidecarDeskSenderOf(vector.from)
		if sender.name != vector.name || sender.address != vector.address || sender.initial != vector.initial {
			t.Errorf("%q is from %q, %q with %q", vector.from, sender.name, sender.address, sender.initial)
		}
		if sender.color < 0 || sidecarMailSenderColorCount <= sender.color {
			t.Errorf("%q has color %d", vector.from, sender.color)
		}
	}
	// the hash the other apps have drawn since the first: one that is negative in
	// 32 bits, and one of a sender in capitals
	if color := sidecarDeskSenderOf("polygenelubricants").color; color != 0 {
		t.Errorf("the least hash has color %d", color)
	}
	if sidecarDeskSenderOf("a <DANA@sender.example>").color != sidecarDeskSenderOf("dana@sender.example").color {
		t.Error("one sender has two colors")
	}
	if color := sidecarDeskSenderOf("ab").color; color != (31*'a'+'b')%8 {
		t.Errorf("ab has color %d", color)
	}
}

func TestMailText(t *testing.T) {
	for _, vector := range [][2]string{
		{"\u202elive.example\u202c", "live.example"},
		{"a\nb\tc", "a b c"},
		{"\u2066a\u2069 ", "a"},
		// the plain direction marks that Arabic and Hebrew need stay
		{"\u200fשלום", "\u200fשלום"},
	} {
		if line := sidecarMailLine(vector[0]); line != vector[1] {
			t.Errorf("%q reads %q", vector[0], line)
		}
	}
	if text := sidecarMailText("one\n\u2066two\u2069"); text != "one\ntwo" {
		t.Errorf("text reads %q", text)
	}
	for _, vector := range [][2]string{
		{"123456", "123 456"}, {"1234567", "123 4567"}, {"12345678", "1234 5678"}, {"1234", "1234"}, {"AB12CD", "AB12CD"},
		{"123456789", "123456789"}, {"", ""},
	} {
		if text := sidecarMailCodeText(vector[0]); text != vector[1] {
			t.Errorf("the code %q reads %q", vector[0], text)
		}
	}
	for _, vector := range []struct {
		reason  string
		score   int
		percent int
	}{
		{SidecarMailSpamFilter, 973, 97}, {SidecarMailSpamFilter, 999, 99}, {SidecarMailSpamFilter, 1000, 100},
		{SidecarMailSpamFilter, 5000, 100}, {SidecarMailSpamFilter, 0, -1}, {SidecarMailSpamVerdict, 900, -1},
	} {
		if percent := (&sidecarDeskMail{spamReason: vector.reason, spamScore: vector.score}).spamPercent(); percent != vector.percent {
			t.Errorf("%s at %d is %d percent sure", vector.reason, vector.score, percent)
		}
	}
	for _, vector := range []struct {
		count    int
		complete bool
		shown    string
	}{
		{0, true, "0"}, {4, true, "4"}, {4, false, "4+"}, {0, false, ""}, {999, true, "999"}, {1000, true, "999+"},
	} {
		shown := ""
		if count := sidecarMailCountOf(vector.count, vector.complete); count != nil {
			shown = fmt.Sprint(count.Count)
			if count.More {
				shown += "+"
			}
		}
		if shown != vector.shown {
			t.Errorf("%d, complete %t, shows %q", vector.count, vector.complete, shown)
		}
	}
}

func TestMailBookNamesInboxes(t *testing.T) {
	book := testMailBook()
	for _, vector := range [][2]string{
		{testMailSam, "sam@"}, {"sam@team.net.example", "sam@team.net.example"}, {"SAM@NET.EXAMPLE", "SAM@"},
	} {
		if name := book.inboxName(vector[0]); name != vector[1] {
			t.Errorf("%s is called %q", vector[0], name)
		}
	}
	var none *sidecarDeskBook
	if name := none.inboxName(testMailSam); name != testMailSam {
		t.Errorf("before the book it is called %q", name)
	}
	book.addresses[1].displayName = "Sam at home"
	if name := book.inboxName(testMailSam); name != "Sam at home" {
		t.Errorf("the person's name for it reads %q", name)
	}
	for _, vector := range [][2]string{
		{"https://www.corner.example:8443/a?b#c", "corner.example"}, {"http://user@corner.example", "corner.example"}, {"corner.example/x", "corner.example"},
	} {
		if name := (&sidecarDeskSite{urls: []string{vector[0]}}).name(); name != vector[1] {
			t.Errorf("%s is called %q", vector[0], name)
		}
	}
	if category := book.category("heron-11"); category == nil || category.label != "otter-52" {
		t.Errorf("an earlier label is of %+v", category)
	}
}

func TestMailBookListsInboxes(t *testing.T) {
	kinds := func(book *sidecarDeskBook, unread *sidecarDeskUnread) string {
		text := []string{}
		for _, inbox := range book.inboxes(unread) {
			text = append(text, inbox.kind+" "+inbox.address)
		}
		return strings.Join(text, ", ")
	}
	book := testMailBook()
	if got := kinds(book, nil); got != "main sam@net.example, admin admin@net.example" {
		t.Errorf("the inboxes are %s", got)
	}
	// admin@ is an Owner's and an Admin's in a team, and nobody else's
	book.addresses[0].mine = false
	if got := kinds(book, nil); got != "main sam@net.example, admin admin@net.example" {
		t.Errorf("an owner's inboxes are %s", got)
	}
	book.people[0].role = "member"
	if got := kinds(book, nil); got != "main sam@net.example" {
		t.Errorf("a member's inboxes are %s", got)
	}
	// with two of their own none is called the main one, and an agent's shows
	// while it holds unread mail
	book.addresses = append(book.addresses,
		&sidecarDeskAddress{address: "sam2@net.example", kind: sidecarDeskKindId, mine: true},
		&sidecarDeskAddress{address: "bot@net.example", kind: sidecarDeskKindAgent, mine: true},
		&sidecarDeskAddress{address: "idle@net.example", kind: sidecarDeskKindAgent, mine: true},
	)
	unread := &sidecarDeskUnread{addresses: map[string]int{"bot@net.example": 1}, complete: true}
	if got := kinds(book, unread); got != "own sam@net.example, own sam2@net.example, agent bot@net.example" {
		t.Errorf("the inboxes are %s", got)
	}
}

// The folder rule of the core (mailFolderHolds), as TestMailFolders there has it.
func TestMailFolderRule(t *testing.T) {
	folders := []string{SidecarMailFolderInbox, SidecarMailFolderSent, SidecarMailFolderSpam, SidecarMailFolderArchive, SidecarMailFolderTrash}
	for _, vector := range []struct {
		mail sidecarDeskMail
		in   string
	}{
		{sidecarDeskMail{}, "inbox"},
		{sidecarDeskMail{sent: true}, "sent"},
		{sidecarDeskMail{spam: true}, "spam"},
		{sidecarDeskMail{archived: true}, "archive"},
		{sidecarDeskMail{sent: true, archived: true}, "sent archive"},
		{sidecarDeskMail{spam: true, archived: true}, "spam"},
		{sidecarDeskMail{trash: true, spam: true, archived: true, sent: true}, "trash"},
	} {
		in := []string{}
		for _, folder := range folders {
			if vector.mail.inFolder(folder) {
				in = append(in, folder)
			}
		}
		if got := strings.Join(in, " "); got != vector.in {
			t.Errorf("%+v is in %q, not %q", vector.mail, got, vector.in)
		}
	}
}

func TestMailChangesAreTakenBack(t *testing.T) {
	mail := &sidecarDeskMail{seen: true, archived: true}
	for _, vector := range []struct {
		change string
		undo   string
	}{
		{SidecarMailChangeTrash, "trash=false"}, {SidecarMailChangeToInbox, "archive=true"}, {SidecarMailChangeUnread, "seen=true"},
		{SidecarMailChangeFlag, "flagged=false"}, {SidecarMailChangeSpam, "verdict=none"},
	} {
		flags := sidecarDeskFlagsOf(vector.change)
		undo := mail.undo(flags)
		if got := testMailFlagsText(undo); got != vector.undo {
			t.Errorf("%s is taken back by %q", vector.change, got)
		}
		if vector.change != SidecarMailChangeSpam {
			if back := mail.applied(flags).applied(undo); *back != *mail {
				t.Errorf("%s taken back leaves %+v", vector.change, back)
			}
		}
	}
	// a verdict taken back leaves the message where it is: only the filter knows
	spam := mail.applied(sidecarDeskFlagsOf(SidecarMailChangeSpam))
	if back := spam.applied(&sidecarDeskFlags{verdict: sidecarDeskVerdictNone}); !back.spam || back.verdict != "" {
		t.Errorf("a verdict taken back leaves %+v", back)
	}
	if sidecarDeskFlagsOf("burn") != nil {
		t.Error("there is a change nobody knows")
	}
}
