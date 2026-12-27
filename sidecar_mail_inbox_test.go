//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A mail backend with the reads, as a test sets it: what each read answers, what each was asked, and a hint a test
// raises.
type testMailReadBackend struct {
	*testMailBackend
	readLock sync.Mutex
	page     *sidecar.MailInboxPage
	message  *sidecar.MailInboxRead
	counts   *sidecar.MailInboxUnread
	statusOf *sidecarMailStatus
	readErr  error
	flagErr  error
	requests []*sidecarMailListRequest
	reads    []sidecar.MailMessageRef
	// each head read, and whether as withheld
	heads      []bool
	flagRefs   [][]sidecar.MailMessageRef
	flagged    []*sidecar.MailInboxFlags
	unreadRead int
	found      *sidecar.MailSearchPage
	searches   []*sidecarMailSearchRequest
	sends      *sidecar.MailSendPage
	sendAsks   []*sidecarMailSendsRequest
	hint       *testMailHint
}

// A hint a test raises, as the core's IDLE hint rises: a revision and a channel that closes at the next.
type testMailHint struct {
	stateLock sync.Mutex
	revision  uint64
	changed   chan struct{}
}

func newTestMailHint() *testMailHint {
	return &testMailHint{changed: make(chan struct{})}
}

func (self *testMailHint) get() (uint64, <-chan struct{}) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.revision, self.changed
}

func (self *testMailHint) raise() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.revision += 1
	close(self.changed)
	self.changed = make(chan struct{})
}

func newTestMailReadBackend() *testMailReadBackend {
	fresh := true
	return &testMailReadBackend{
		testMailBackend: newTestMailBookBackend(),
		page:            &sidecar.MailInboxPage{Messages: []*sidecar.MailInboxMessage{testMailInboxMessage(1)}},
		counts: &sidecar.MailInboxUnread{
			Fresh:     &fresh,
			Addresses: []*sidecar.MailInboxUnreadAddress{{Address: "sam@net.example", Kind: "id", Unread: 5}},
			Burners:   []*sidecar.MailInboxUnreadBurner{{Label: "otter-4821", Unread: 2}},
			Inboxes:   5, Complete: true, NewestId: testMailInboxMessage(1).Id, NewestTimeMillis: 1794312000010,
		},
		statusOf: &sidecarMailStatus{Enabled: true, Receiving: true, Prompt: sidecar.MailIndexerPrompt, MailIndexerKnown: true},
	}
}

// A message of November 2026 as a list names it.
func testMailInboxMessage(n byte) *sidecar.MailInboxMessage {
	return &sidecar.MailInboxMessage{
		Id: sidecar.MailMessageRef{Month: 202611, Id: sidecar.Id{0x4d, n}}.String(), RepoId: sidecar.Id{0x0b}, Address: "sam@net.example",
		AddressKind: "id", TimeMillis: 1794312000010, From: "Dana <dana@sender.example>", Subject: "Saturday plans", Labels: []string{},
		Trust: string(sidecar.MailTrustUntrusted), TlsLabel: "validated", Code: "482913",
	}
}

func (self *testMailReadBackend) listMessages(ctx context.Context, request *sidecarMailListRequest) (*sidecar.MailInboxPage, error) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	self.requests = append(self.requests, request)
	return self.page, self.readErr
}

func (self *testMailReadBackend) readMessage(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailInboxRead, error) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	self.reads = append(self.reads, ref)
	return self.message, self.readErr
}

func (self *testMailReadBackend) readMessageHead(ctx context.Context, ref sidecar.MailMessageRef, withholdSignIn bool) (*sidecar.MailInboxMessage, error) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	self.heads = append(self.heads, withholdSignIn)
	if self.readErr != nil || self.message == nil {
		return nil, self.readErr
	}
	return &self.message.MailInboxMessage, nil
}

func (self *testMailReadBackend) unread(ctx context.Context) (*sidecar.MailInboxUnread, error) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	self.unreadRead += 1
	if self.readErr != nil {
		return nil, self.readErr
	}
	copied := *self.counts
	return &copied, nil
}

// It has no HTML and no picture.
func (self *testMailReadBackend) readSent(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailSentMessage, error) {
	return &sidecar.MailSentMessage{}, nil
}

func (self *testMailReadBackend) readSentPicture(ctx context.Context, ref sidecar.MailMessageRef, number int) (*sidecar.MailSentImage, error) {
	return nil, sidecar.ErrMailSentPicture
}

func (self *testMailReadBackend) loadSentPictures(ctx context.Context, ref sidecar.MailMessageRef) (sidecar.Id, error) {
	return sidecar.Id{}, sidecar.ErrMailSentPicturesOff
}

func (self *testMailReadBackend) readLoadedPicture(ctx context.Context, ref sidecar.MailMessageRef, load sidecar.Id, number int) (*sidecar.MailSentImage, error) {
	return nil, sidecar.ErrMailSentPicture
}

func (self *testMailReadBackend) readSentFile(ctx context.Context, ref sidecar.MailMessageRef, number int, out io.Writer) error {
	return sidecar.ErrMailClientInvalid
}

func (self *testMailReadBackend) searchMessages(ctx context.Context, request *sidecarMailSearchRequest) (*sidecar.MailSearchPage, error) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	self.searches = append(self.searches, request)
	return self.found, self.readErr
}

func (self *testMailReadBackend) listSends(ctx context.Context, request *sidecarMailSendsRequest) (*sidecar.MailSendPage, error) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	self.sendAsks = append(self.sendAsks, request)
	return self.sends, self.readErr
}

func (self *testMailReadBackend) setFlags(ctx context.Context, refs []sidecar.MailMessageRef, flags *sidecar.MailInboxFlags) (*sidecar.MailInboxFlagsResult, error) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	if self.flagErr != nil {
		return nil, self.flagErr
	}
	self.flagRefs = append(self.flagRefs, refs)
	copied := *flags
	self.flagged = append(self.flagged, &copied)
	return &sidecar.MailInboxFlagsResult{Taught: len(refs)}, nil
}

func (self *testMailReadBackend) status(ctx context.Context) (*sidecarMailStatus, error) {
	return self.statusOf, nil
}

func (self *testMailReadBackend) hints() (uint64, <-chan struct{}) {
	if self.hint == nil {
		return 0, nil
	}
	return self.hint.get()
}

// Sets what the reads answer.
func (self *testMailReadBackend) setRead(change func()) {
	self.readLock.Lock()
	defer self.readLock.Unlock()
	change()
}

var _ sidecarMailReadBackend = (*testMailReadBackend)(nil)

// Takes each OnInboxChanged, in order, never blocking the inbox.
type testMailInboxListener struct {
	changes chan struct{}
}

func newTestMailInboxListener() *testMailInboxListener {
	return &testMailInboxListener{changes: make(chan struct{}, 16)}
}

func (self *testMailInboxListener) OnInboxChanged() {
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

// Waits for the next change.
func (self *testMailInboxListener) await(t *testing.T) {
	t.Helper()
	select {
	case <-self.changes:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the inbox told no change")
	}
}

// Whether a change was told and not yet taken.
func (self *testMailInboxListener) told() bool {
	select {
	case <-self.changes:
		return true
	default:
		return false
	}
}

// Any of the inbox's answers, decoded: a read's or an action's, and a page's.
type testMailInboxDecoded struct {
	sidecarMailInboxAnswer
	Messages   []*sidecar.MailInboxMessage `json:"messages"`
	NextCursor string                      `json:"next_cursor"`
	Unreadable int                         `json:"unreadable"`
	Waiting    []*sidecar.MailInboxMessage `json:"waiting"`
	// what a page says of more
	WaitingMore bool `json:"waiting_more"`
}

// What decodes one answer in t, taking a call's two results as they come.
func testMailInboxAnswerer(t *testing.T) func(answerJson string, err error) *testMailInboxDecoded {
	return func(answerJson string, err error) *testMailInboxDecoded {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		answer := &testMailInboxDecoded{}
		if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
			t.Fatalf("%s: %v", answerJson, err)
		}
		return answer
	}
}

// State carries the core's counts, its burners' by label and All inboxes' total; a count the backend refuses is named
// in unavailable with its code; the inbox is made once.
func TestMailInboxStateCarriesTheCounts(t *testing.T) {
	backend := newTestMailReadBackend()
	mail := newTestSidecarMail(t, backend)
	if mail.Inbox() != mail.Inbox() {
		t.Error("Inbox is not made once")
	}
	stateJson, err := mail.Inbox().State()
	if err != nil {
		t.Fatal(err)
	}
	state := &sidecarMailInboxState{}
	if err := json.Unmarshal([]byte(stateJson), state); err != nil {
		t.Fatal(err)
	}
	if len(state.Addresses) != 1 || state.Addresses[0].Unread != 5 || state.Addresses[0].Kind != "id" || len(state.Burners) != 1 ||
		state.Burners[0].Label != "otter-4821" || state.Inboxes != 5 || !state.Complete || state.NewestId == "" || len(state.Unavailable) != 0 {
		t.Errorf("the state %s", stateJson)
	}
	backend.setRead(func() { backend.readErr = sidecar.ErrMailNoMailbox })
	refusedJson, err := mail.Inbox().State()
	if err != nil {
		t.Fatal(err)
	}
	refused := &sidecarMailInboxState{}
	if err := json.Unmarshal([]byte(refusedJson), refused); err != nil {
		t.Fatal(err)
	}
	if len(refused.Unavailable) != 1 || refused.Unavailable[0].Code != sidecarMailCodeNoMailbox || refused.Unavailable[0].Part != "unread" ||
		refused.Addresses == nil || refused.Burners == nil {
		t.Errorf("a refused count %s", refusedJson)
	}
}

// List hands the backend the request's folder, selection, cursor and limit, one inbox's Archive folder among them
// (QD-1477); a folder, cursor or selection out of shape answers MAIL_INVALID before the backend, and a request that
// does not parse is the call's error.
func TestMailInboxListTakesItsRequest(t *testing.T) {
	backend := newTestMailReadBackend()
	mail := newTestSidecarMail(t, backend)
	cursor := sidecar.MailListCursorText(&sidecar.MailListCursor{Time: 1794312000010, Id: sidecar.Id{0x4d, 1}})
	answer := testMailInboxAnswerer(t)(mail.Inbox().List(`{"folder":"spam","burner_labels":["otter-4821"],"cursor":"` + cursor + `","limit":20}`))
	if !answer.Ok || len(answer.Messages) != 1 || answer.Messages[0].Code != "482913" || answer.Messages[0].TlsLabel != "validated" {
		t.Fatalf("the page %+v", answer)
	}
	request := backend.requests[0]
	if request.Folder != "spam" || len(request.BurnerLabels) != 1 || request.Cursor != cursor || request.Limit != 20 || request.Inboxes {
		t.Errorf("the backend was asked %+v", request)
	}
	// one inbox's Archive folder (B4; QD-1477)
	if archive := testMailInboxAnswerer(t)(mail.Inbox().List(`{"folder":"archive","addresses":["sam@net.example"]}`)); !archive.Ok || len(archive.Messages) != 1 {
		t.Fatalf("the archive %+v", archive)
	}
	if request := backend.requests[1]; request.Folder != "archive" || len(request.Addresses) != 1 || request.Label != "" {
		t.Errorf("the backend was asked %+v for the archive", request)
	}
	for _, requestJson := range []string{
		`{"folder":"archived"}`, `{"folder":"archive","label":"receipts"}`, `{"folder":"label"}`, `{"cursor":"not a cursor"}`, `{"limit":-1}`,
		`{"inboxes":true,"addresses":["sam@net.example"]}`,
	} {
		refused := testMailInboxAnswerer(t)(mail.Inbox().List(requestJson))
		if refused.Ok || refused.Code != sidecarMailCodeInvalid {
			t.Errorf("%s answered %+v", requestJson, refused)
		}
	}
	if _, err := mail.Inbox().List(`{"shadow":true}`); err == nil {
		t.Error("a request with a field it does not know answered")
	}
	if len(backend.requests) != 2 {
		t.Errorf("a refused list reached the backend: %d", len(backend.requests))
	}
	// an empty page answers an empty list, never null
	backend.setRead(func() { backend.page = &sidecar.MailInboxPage{} })
	if empty, err := mail.Inbox().List(`{}`); err != nil || !strings.Contains(empty, `"ok":true`) || !strings.Contains(empty, `"messages":[]`) {
		t.Errorf("an empty page %s, %v", empty, err)
	}
}

// Read answers the message with its text, label statement, code and reply address; an id out of shape, or a message
// the core does not hold, answers MAIL_INVALID; a read tells no listener.
func TestMailInboxReadAnswersTheMessage(t *testing.T) {
	backend := newTestMailReadBackend()
	backend.message = &sidecar.MailInboxRead{
		MailInboxMessage: *testMailInboxMessage(1), Text: "Still on for the market?", TlsStatement: "Validated: a synthetic statement",
		ReplyFrom: "sam@net.example", Headers: []*sidecar.MailInboxHeader{{Name: "Subject", Value: "Saturday plans"}},
	}
	mail := newTestSidecarMail(t, backend)
	listener := newTestMailInboxListener()
	sub := mail.Inbox().AddListener(listener)
	defer sub.Close()
	answer := testMailInboxAnswerer(t)(mail.Inbox().Read(testMailInboxMessage(1).Id))
	if !answer.Ok || answer.Read == nil || answer.Read.Text != "Still on for the market?" || answer.Read.ReplyFrom != "sam@net.example" ||
		answer.Read.Code != "482913" || answer.Read.TlsStatement == "" || len(answer.Read.Headers) != 1 {
		t.Fatalf("the read %+v", answer)
	}
	if len(backend.reads) != 1 || backend.reads[0].String() != testMailInboxMessage(1).Id {
		t.Errorf("the backend read %v", backend.reads)
	}
	if len(answer.Links) != 0 {
		t.Errorf("a text with no address has %d links", len(answer.Links))
	}
	backend.setRead(func() {
		backend.message.Text = "Ring me \U0001F600 https://b\u00fccher.example/list or https://bank.example@other.example/"
	})
	linked := testMailInboxAnswerer(t)(mail.Inbox().Read(testMailInboxMessage(1).Id))
	if len(linked.Links) != 1 || linked.Links[0].Host != "xn--bcher-kva.example" || linked.Links[0].Url != "https://b\u00fccher.example/list" ||
		linked.Links[0].Start != 11 || linked.Links[0].End != 38 {
		t.Errorf("the links of a text with two addresses: %+v", linked.Links)
	}
	if refused := testMailInboxAnswerer(t)(mail.Inbox().Read("202611")); refused.Ok || refused.Code != sidecarMailCodeInvalid {
		t.Errorf("an id out of shape %+v", refused)
	}
	backend.setRead(func() { backend.readErr = sidecar.ErrMailViewEntryAbsent })
	if absent := testMailInboxAnswerer(t)(mail.Inbox().Read(testMailInboxMessage(2).Id)); absent.Ok || absent.Code != sidecarMailCodeInvalid {
		t.Errorf("a message the core does not hold %+v", absent)
	}
	if listener.told() {
		t.Error("a read told a change")
	}
}

// Flag hands the backend each message and exactly what changes, answers what it taught, and tells the listeners; a
// refusal tells none, and ids out of shape reach nothing; the archive label goes as set and as cleared (QD-1477).
func TestMailInboxFlagChangesAndTells(t *testing.T) {
	backend := newTestMailReadBackend()
	mail := newTestSidecarMail(t, backend)
	mail.settings.InboxRefreshInterval = 0
	listener := newTestMailInboxListener()
	sub := mail.Inbox().AddListener(listener)
	defer sub.Close()
	first, second := testMailInboxMessage(1).Id, testMailInboxMessage(2).Id
	answer := testMailInboxAnswerer(t)(mail.Inbox().Flag(`{"ids":["` + first + `","` + second + `"],"verdict":"not_spam","seen":true}`))
	if !answer.Ok || answer.Taught != 2 {
		t.Fatalf("the flag %+v", answer)
	}
	listener.await(t)
	flags, refs := backend.flagged[0], backend.flagRefs[0]
	if flags.Verdict != sidecar.MailInboxVerdictNotSpam || flags.Seen == nil || !*flags.Seen || flags.Trash != nil || flags.Flagged != nil ||
		len(refs) != 2 || refs[0].String() != first || refs[1].String() != second {
		t.Errorf("the backend took %+v of %v", flags, refs)
	}
	backend.setRead(func() { backend.flagErr = sidecar.ErrMailViewEntryAbsent })
	if refused := testMailInboxAnswerer(t)(mail.Inbox().Flag(`{"ids":["` + first + `"],"trash":true}`)); refused.Ok || refused.Code != sidecarMailCodeInvalid {
		t.Errorf("a refused flag %+v", refused)
	}
	for _, requestJson := range []string{`{"ids":["202611"],"seen":true}`, `{"ids":[],"seen":true}`} {
		if refused := testMailInboxAnswerer(t)(mail.Inbox().Flag(requestJson)); refused.Ok || refused.Code != sidecarMailCodeInvalid {
			t.Errorf("%s answered %+v", requestJson, refused)
		}
	}
	if _, err := mail.Inbox().Flag(`{"ids":["` + first + `"],"archived":true}`); err == nil {
		t.Error("a flag with a field it does not know answered")
	}
	if len(backend.flagged) != 1 || listener.told() {
		t.Errorf("a refusal reached the backend %d times or told a change", len(backend.flagged))
	}
	// the archive label: B12's Archive button, then its undo (QD-1477)
	backend.setRead(func() { backend.flagErr = nil })
	for _, c := range []struct {
		requestJson string
		archive     bool
	}{
		{requestJson: `{"ids":["` + first + `"],"archive":true}`, archive: true},
		{requestJson: `{"ids":["` + first + `"],"archive":false}`, archive: false},
	} {
		if answer := testMailInboxAnswerer(t)(mail.Inbox().Flag(c.requestJson)); !answer.Ok {
			t.Fatalf("%s answered %+v", c.requestJson, answer)
		}
		listener.await(t)
		change, refs := backend.flagged[len(backend.flagged)-1], backend.flagRefs[len(backend.flagRefs)-1]
		if change.Archive == nil || *change.Archive != c.archive || change.Trash != nil || change.Seen != nil || change.Verdict != "" ||
			len(refs) != 1 || refs[0].String() != first {
			t.Errorf("%s reached the backend as %+v of %v", c.requestJson, change, refs)
		}
	}
}

// The local core's hint tells the listeners at once; a refresh tells only a state that moved; the last listener's
// removal ends the refresh.
func TestMailInboxTellsHintsAndOnlyMovedRefreshes(t *testing.T) {
	backend := newTestMailReadBackend()
	backend.hint = newTestMailHint()
	mail := newTestSidecarMail(t, backend)
	inbox := mail.Inbox()
	waits := make(chan chan time.Time, 4)
	inbox.after = func(d time.Duration) <-chan time.Time {
		fire := make(chan time.Time, 1)
		waits <- fire
		return fire
	}
	if _, err := inbox.State(); err != nil {
		t.Fatal(err)
	}
	listener := newTestMailInboxListener()
	sub := inbox.AddListener(listener)
	nextWait := func() chan time.Time {
		t.Helper()
		select {
		case fire := <-waits:
			return fire
		case <-time.After(testSidecarTimeout):
			t.Fatal("the refresh never waited")
		}
		return nil
	}

	// a hint: a new message the core wrote
	nextWait()
	backend.hint.raise()
	listener.await(t)

	// a refresh whose state is the one answered tells nothing
	before := func() int {
		backend.readLock.Lock()
		defer backend.readLock.Unlock()
		return backend.unreadRead
	}()
	nextWait() <- time.Now()
	fire := nextWait()
	if after := func() int {
		backend.readLock.Lock()
		defer backend.readLock.Unlock()
		return backend.unreadRead
	}(); after != before+1 || listener.told() {
		t.Fatalf("a refresh read %d times and told %v", after-before, listener.told())
	}
	// another device's flag moved a count
	backend.setRead(func() { backend.counts.Inboxes = 4; backend.counts.Addresses[0].Unread = 4 })
	fire <- time.Now()
	listener.await(t)
	sub.Close()
}

// Status answers mail's status with §15.6's prompt while no indexer stands; a mail with no read backend answers
// every read and action MAIL_UNAVAILABLE.
func TestMailInboxStatusAndNoReadBackend(t *testing.T) {
	mail := newTestSidecarMail(t, newTestMailReadBackend())
	status := testMailInboxAnswerer(t)(mail.Inbox().Status())
	if !status.Ok || status.Status == nil || !status.Status.Enabled || !status.Status.Receiving || status.Status.Prompt != sidecar.MailIndexerPrompt {
		t.Errorf("the status %+v", status)
	}
	plain := newTestSidecarMail(t, newTestMailBookBackend())
	for name, answer := range map[string]func() (string, error){
		"list": func() (string, error) { return plain.Inbox().List(`{}`) },
		"read": func() (string, error) { return plain.Inbox().Read(testMailInboxMessage(1).Id) },
		"flag": func() (string, error) {
			return plain.Inbox().Flag(`{"ids":["` + testMailInboxMessage(1).Id + `"],"seen":true}`)
		},
		"status": plain.Inbox().Status,
	} {
		if refused := testMailInboxAnswerer(t)(answer()); refused.Ok || refused.Code != sidecarMailCodeUnavailable {
			t.Errorf("%s with no read backend %+v", name, refused)
		}
	}
	stateJson, err := plain.Inbox().State()
	if err != nil || !strings.Contains(stateJson, sidecarMailCodeUnavailable) {
		t.Errorf("the state with no read backend %s, %v", stateJson, err)
	}
}
