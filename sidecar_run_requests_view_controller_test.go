//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a run waits for as a test says it, counting what is asked. Safe for concurrent use.
type testRunRequestsSource struct {
	stateLock sync.Mutex
	calls     []string
	now       sidecarRunRequestsRead
	err       error
	answerErr error
	textErr   error
	text      *SidecarDisclosureText
	waits     map[string]bool
	devices   map[string]string
	readDelay time.Duration
	sendDelay time.Duration
	watching  *sidecarRunRequestsWatch
}

func (self *testRunRequestsSource) set(change func(source *testRunRequestsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testRunRequestsSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testRunRequestsSource) called(ctx context.Context, call string, delay func() time.Duration) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, call)
	wait := delay()
	self.stateLock.Unlock()
	if 0 < wait {
		return sidecarViewWait(ctx, wait)
	}
	return nil
}

func (self *testRunRequestsSource) read(ctx context.Context, agentId string) (*sidecarRunRequestsRead, error) {
	// what a slow read answers is from when it began
	var read sidecarRunRequestsRead
	var readErr error
	err := self.called(ctx, "read "+agentId, func() time.Duration {
		read, readErr = self.now, self.err
		return self.readDelay
	})
	if err != nil {
		return nil, err
	}
	return &read, readErr
}

func (self *testRunRequestsSource) sent(ctx context.Context, call string) error {
	if err := self.called(ctx, call, func() time.Duration { return self.sendDelay }); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.answerErr
}

func (self *testRunRequestsSource) answer(ctx context.Context, id string, answer *sidecarRunRequestAnswer) error {
	said := []string{}
	if answer.option != nil {
		said = append(said, "option "+*answer.option)
	}
	if answer.confirmed != nil {
		said = append(said, fmt.Sprint("confirmed ", *answer.confirmed))
	}
	if answer.text != nil {
		said = append(said, "text "+*answer.text)
	}
	if answer.canceled {
		said = append(said, "canceled")
	}
	for _, setting := range answer.settings {
		said = append(said, setting.Name+" "+string(setting.Value))
	}
	return self.sent(ctx, id+" "+strings.Join(said, " and "))
}

func (self *testRunRequestsSource) disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "text "+id)
	return self.text, self.textErr
}

func (self *testRunRequestsSource) acknowledge(ctx context.Context, shown *SidecarDisclosureText) error {
	return self.sent(ctx, fmt.Sprintf("acknowledge %s %d.%d %s", shown.Id, shown.TextVersion, shown.TextRevision, shown.Locale))
}

func (self *testRunRequestsSource) alwaysWaits(ctx context.Context) (map[string]bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "waits")
	if self.waits == nil {
		return nil, errors.New("no plans")
	}
	return self.waits, nil
}

func (self *testRunRequestsSource) setAlwaysWait(ctx context.Context, plan string, wait bool) error {
	return self.sent(ctx, fmt.Sprint("always wait ", plan, " ", wait))
}

func (self *testRunRequestsSource) deviceNames(ctx context.Context) map[string]string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "devices")
	return self.devices
}

func (self *testRunRequestsSource) watch(agentId string, watch *sidecarRunRequestsWatch) Sub {
	self.set(func(source *testRunRequestsSource) { source.watching = watch })
	return newSub(func() {
		self.set(func(source *testRunRequestsSource) { source.watching = nil })
	})
}

func (self *testRunRequestsSource) tell(tell func(watch *sidecarRunRequestsWatch)) {
	self.stateLock.Lock()
	watch := self.watching
	self.stateLock.Unlock()
	if watch != nil {
		tell(watch)
	}
}

func testRunRequest(id string, kind string, options ...string) *sidecarRunRequestAsked {
	request := &sidecarRunRequestAsked{id: id, kind: kind, title: "Title", message: "Message"}
	for _, option := range options {
		request.options = append(request.options, &SidecarRunRequestOption{Option: option})
	}
	return request
}

func testRunRequestOfLimit(id string) *sidecarRunRequestAsked {
	request := testRunRequest(id, SidecarRunRequestSelect, "wait", "local", "paid")
	request.purpose, request.plan, request.resetMillis = SidecarRunPurposePlanLimit, "chatgpt", 5000
	return request
}

func testRunRequestOfDisclosure(id string) *sidecarRunRequestAsked {
	return &sidecarRunRequestAsked{id: id, kind: SidecarRunRequestDisclosure, disclosureId: "search", disclosureVersion: 3}
}

func testRunDisclosureText() *SidecarDisclosureText {
	return &SidecarDisclosureText{Version: 1, Id: "search", TextVersion: 3, TextRevision: 2, Locale: "en", Summary: "Summary"}
}

type testRunRequestsListener struct {
	changed func()
}

func (self *testRunRequestsListener) RunRequestsChanged() {
	self.changed()
}

type testRunRequestsScreen struct {
	*SidecarRunRequestsViewController
	t      *testing.T
	source *testRunRequestsSource
	member *testSessionsMember
	app    *sidecarTestApp[SidecarRunRequestsSnapshot]
}

func newTestRunRequests(t *testing.T, ownerCtx context.Context) *testRunRequestsScreen {
	source := &testRunRequestsSource{now: sidecarRunRequestsRead{runId: "run", waiting: []*sidecarRunRequestAsked{}}, text: testRunDisclosureText()}
	member := &testSessionsMember{}
	self := &testRunRequestsScreen{
		SidecarRunRequestsViewController: newSidecarRunRequestsViewController(ownerCtx, source, member, defaultSidecarViewSettings()),
		t:                                t,
		source:                           source,
		member:                           member,
	}
	self.app = &sidecarTestApp[SidecarRunRequestsSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarRunRequestsSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarRunRequestsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testRunRequestsListener{changed: self.app.changed})
	self.app.read()
	return self
}

func openTestRunRequests(t *testing.T, ownerCtx context.Context, waiting ...*sidecarRunRequestAsked) *testRunRequestsScreen {
	self := newTestRunRequests(t, ownerCtx)
	self.source.set(func(source *testRunRequestsSource) {
		source.now.waiting = append(source.now.waiting, waiting...)
	})
	self.SetAgent("one")
	self.Start()
	sidecarViewSettle()
	return self
}

// Fails unless the source was asked calls and the requests are shown, "<id>[ sending][ <failed>]" each.
func (self *testRunRequestsScreen) shows(calls string, requests string) *SidecarRunRequestsSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	snapshot, _ := self.app.lastSnapshot()
	shown := []string{}
	for _, request := range snapshot.Requests.getAll() {
		text := request.Key
		if request.Sending {
			text += " sending"
		}
		if request.FailedReason != "" {
			text += " " + request.FailedReason
		}
		shown = append(shown, text)
	}
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	if text := strings.Join(shown, ", "); text != requests {
		self.t.Fatalf("it shows %q, not %q", text, requests)
	}
	return snapshot
}

// Nothing is sent but an option that is offered, and that once.
func TestSidecarRunRequestsSendAnOfferedOptionOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunRequests(t, ownerCtx, testRunRequest("a", SidecarRunRequestSelect, "x", "y"))
		snapshot := screen.shows("read one", "a")
		if request := snapshot.Requests.Get(0); !request.Untrusted || !request.CanAnswer || !request.CanCancel || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("it is %+v", *request)
		}
		screen.source.set(func(source *testRunRequestsSource) { source.sendDelay = time.Second })
		screen.Choose("a", "z")
		screen.Choose("b", "x")
		screen.Confirm("a", true)
		screen.SendText("a")
		screen.Choose("a", "y")
		screen.Choose("a", "x")
		screen.Cancel("a")
		time.Sleep(time.Second / 2)
		if request := screen.app.read().Requests.Get(0); !request.Sending || request.CanAnswer || request.CanCancel {
			t.Fatalf("while it is sent it is %+v", *request)
		}
		snapshot = screen.shows("a option y", "")
		if snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("with none left it is %q", snapshot.Read.State)
		}
		// one that was answered does not come back with an older word of it
		screen.source.tell(func(watch *sidecarRunRequestsWatch) {
			watch.asked(testRunRequest("a", SidecarRunRequestSelect, "x", "y"))
			watch.changed()
		})
		screen.shows("read one", "")
	})
}

func TestSidecarRunRequestsConfirmTypeAndCancel(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunRequests(t, ownerCtx, testRunRequest("a", SidecarRunRequestConfirm), testRunRequest("b", SidecarRunRequestInput),
			testRunRequest("c", SidecarRunRequestSelect, "x"), testRunRequest("d", SidecarRunRequestConnect))
		snapshot := screen.shows("read one", "a, b, c, d")
		if input, connection := snapshot.Requests.Get(1), snapshot.Requests.Get(3); input.CanAnswer || connection.CanAnswer || !connection.CanCancel {
			t.Fatalf("an empty input %+v or a connection %+v can be answered, or the connection not declined", *input, *connection)
		}
		screen.Confirm("a", false)
		screen.shows("a confirmed false", "b, c, d")
		screen.SetText("b", "  ")
		screen.SendText("b")
		screen.SetText("b", " words ")
		screen.source.tell(func(watch *sidecarRunRequestsWatch) { watch.changed() })
		if input := screen.shows("read one", "b, c, d").Requests.Get(0); input.Text != " words " || !input.CanAnswer {
			t.Fatalf("a read changed what was typed: %+v", *input)
		}
		// what was typed can be a code, and does not stay on a screen that was left
		screen.Stop()
		screen.Start()
		if input := screen.shows("read one", "b, c, d").Requests.Get(0); input.Text != "" || input.CanAnswer {
			t.Fatalf("what was typed stayed: %+v", *input)
		}
		screen.SetText("b", " words ")
		screen.SendText("b")
		screen.Cancel("c")
		screen.Cancel("d")
		screen.shows("b text  words , c canceled, d canceled", "")
	})
}

// A request that could not be answered stays, is answered again only by the person, and goes once it waits no more.
func TestSidecarRunRequestsAFailedAnswerIsNotRepeated(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunRequests(t, ownerCtx, testRunRequest("a", SidecarRunRequestSelect, "x"))
		screen.shows("read one", "a")
		screen.source.set(func(source *testRunRequestsSource) { source.answerErr = &sidecarReadError{offline: true} })
		screen.Choose("a", "x")
		if request := screen.shows("a option x, read one", "a offline").Requests.Get(0); !request.CanAnswer {
			t.Fatal("it cannot be answered again")
		}
		screen.Stop()
		screen.Start()
		screen.shows("read one", "a offline")
		screen.source.set(func(source *testRunRequestsSource) {
			source.answerErr = errors.New("it was answered on another device")
			source.now.waiting = nil
			source.now.waiting = []*sidecarRunRequestAsked{}
		})
		screen.Choose("a", "x")
		screen.shows("a option x, read one", "")
	})
}

// What the run asks shows as it is asked, though the read that began before does not know it, and goes when it is
// answered elsewhere.
func TestSidecarRunRequestsFollowTheRun(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := newTestRunRequests(t, ownerCtx)
		screen.source.set(func(source *testRunRequestsSource) { source.readDelay = time.Second })
		if snapshot := screen.app.read(); snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("with no agent it is %q", snapshot.Read.State)
		}
		screen.SetAgent("one")
		screen.Start()
		time.Sleep(time.Second / 2)
		if snapshot := screen.app.read(); snapshot.Read.State != SidecarReadLoading {
			t.Fatalf("while it is read it is %q", snapshot.Read.State)
		}
		a := testRunRequest("a", SidecarRunRequestConfirm)
		screen.source.set(func(source *testRunRequestsSource) { source.now.waiting = []*sidecarRunRequestAsked{a} })
		screen.source.tell(func(watch *sidecarRunRequestsWatch) {
			watch.asked(a)
			watch.changed()
		})
		time.Sleep(time.Second / 4)
		if snapshot := screen.app.read(); snapshot.Requests.Len() != 1 {
			t.Fatal("it waits for the read to show what was asked")
		}
		screen.shows("read one, read one", "a")
		screen.source.tell(func(watch *sidecarRunRequestsWatch) { watch.closed("a") })
		screen.shows("", "")
		// a source that has no list says so with nil, and what was told stands
		screen.source.set(func(source *testRunRequestsSource) { source.now.waiting = nil })
		screen.source.tell(func(watch *sidecarRunRequestsWatch) {
			watch.asked(testRunRequest("b", SidecarRunRequestConfirm))
			watch.changed()
		})
		screen.shows("read one", "b")
		// until it is another run
		screen.source.set(func(source *testRunRequestsSource) { source.now.runId = "next" })
		screen.source.tell(func(watch *sidecarRunRequestsWatch) { watch.changed() })
		screen.shows("read one", "")
		screen.SetAgent("two")
		screen.shows("read two", "")
	})
}

// A disclosure is acknowledged as it was shown, at the version the run waits for, and as nothing else.
func TestSidecarRunRequestsAcknowledgeTheTextShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunRequests(t, ownerCtx, testRunRequestOfDisclosure("a"))
		request := screen.shows("read one, text search", "a").Requests.Get(0)
		if request.Disclosure == nil || request.Disclosure.Summary != "Summary" || !request.CanAnswer || request.DisclosureRead.State != SidecarReadContent {
			t.Fatalf("it is %+v", *request)
		}
		screen.Choose("a", "Not now")
		screen.Confirm("a", true)
		screen.SendText("a")
		screen.Acknowledge("a", 3, 1, "en")
		screen.shows("", "a changed")
		screen.source.set(func(source *testRunRequestsSource) { source.answerErr = errSidecarRunRequestChanged })
		screen.Acknowledge("a", 3, 2, "en")
		// the text is read again, and shown before it can be acknowledged again
		screen.shows("acknowledge search 3.2 en, read one, text search", "a changed")
		screen.source.set(func(source *testRunRequestsSource) { source.answerErr = nil })
		screen.Acknowledge("a", 3, 2, "en")
		screen.shows("acknowledge search 3.2 en", "")
	})
}

func TestSidecarRunRequestsNoTextNoAcknowledgment(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := newTestRunRequests(t, ownerCtx)
		screen.source.set(func(source *testRunRequestsSource) {
			source.now.waiting = []*sidecarRunRequestAsked{testRunRequestOfDisclosure("a")}
			source.textErr = errors.New("no policy")
		})
		screen.SetAgent("one")
		screen.Start()
		request := screen.shows("read one, text search", "a").Requests.Get(0)
		if request.CanAnswer || !request.CanCancel || request.DisclosureRead.State != SidecarReadFailed {
			t.Fatalf("with no text it is %+v", *request)
		}
		screen.Acknowledge("a", 3, 2, "en")
		screen.shows("", "a")
		// another version than the run waits for
		screen.source.set(func(source *testRunRequestsSource) {
			source.textErr = nil
			source.text.TextVersion = 4
		})
		screen.Retry()
		if request := screen.shows("read one, text search", "a").Requests.Get(0); request.CanAnswer || request.Disclosure != nil {
			t.Fatalf("with another version it is %+v", *request)
		}
		screen.Cancel("a")
		screen.shows("a canceled", "")
	})
}

// What a web search in the transcript names is read once, stays with another agent, and is tried again at Retry.
func TestSidecarRunRequestsReadTheDisclosureThatARowNames(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunRequests(t, ownerCtx)
		screen.shows("read one", "")
		screen.source.set(func(source *testRunRequestsSource) { source.textErr = errors.New("no policy") })
		screen.ReadDisclosure("search")
		screen.ReadDisclosure("search")
		screen.ReadDisclosure("")
		if snapshot := screen.shows("text search", ""); snapshot.Disclosures.Len() != 0 {
			t.Fatal("a disclosure that could not be read is shown")
		}
		screen.source.set(func(source *testRunRequestsSource) { source.textErr = nil })
		screen.Retry()
		if snapshot := screen.shows("read one, text search", ""); snapshot.Disclosures.Len() != 1 || snapshot.Disclosures.Get(0).Summary == "" {
			t.Fatal("the disclosure is not shown")
		}
		screen.SetAgent("two")
		screen.ReadDisclosure("search")
		if snapshot := screen.shows("read two", ""); snapshot.Disclosures.Len() != 1 {
			t.Fatal("the disclosure is gone with the agent")
		}
	})
}

// The standing answer at a plan's limit is the person's own act, and is not the answer for this run.
func TestSidecarRunRequestsAlwaysWait(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := newTestRunRequests(t, ownerCtx)
		screen.source.set(func(source *testRunRequestsSource) {
			source.now.waiting = []*sidecarRunRequestAsked{testRunRequestOfLimit("a")}
			source.waits = map[string]bool{"chatgpt": false}
			source.answerErr = errors.New("refused")
		})
		screen.SetAgent("one")
		screen.Start()
		limit := screen.shows("read one, waits", "a").Requests.Get(0)
		if limit.Plan != "chatgpt" || limit.ResetMillis != 5000 || limit.Untrusted || !limit.CanAlwaysWait || limit.AlwaysWait {
			t.Fatalf("it is %+v", *limit)
		}
		screen.SetAlwaysWait("grok", true)
		screen.SetAlwaysWait("chatgpt", false)
		screen.SetAlwaysWait("chatgpt", true)
		if limit = screen.shows("always wait chatgpt true", "a").Requests.Get(0); limit.AlwaysWait || !limit.AlwaysWaitFailed || !limit.CanAlwaysWait {
			t.Fatalf("refused, it is %+v", *limit)
		}
		screen.source.set(func(source *testRunRequestsSource) { source.answerErr = nil })
		screen.SetAlwaysWait("chatgpt", true)
		if limit = screen.shows("always wait chatgpt true", "a").Requests.Get(0); !limit.AlwaysWait || limit.AlwaysWaitFailed {
			t.Fatalf("set, it is %+v", *limit)
		}
	})
}

func TestSidecarRunRequestsNothingAfterTheMemberLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunRequests(t, ownerCtx, testRunRequest("a", SidecarRunRequestConfirm))
		screen.shows("read one", "a")
		screen.member.leave()
		screen.Confirm("a", true)
		sidecarViewSettle()
		if snapshot := screen.GetSnapshot(); snapshot.Requests.Len() != 0 || snapshot.Read.State != SidecarReadNotAllowed {
			t.Fatalf("it is %+v", *snapshot)
		}
		if calls := screen.source.take(); calls != "" {
			t.Fatalf("the source was asked %q", calls)
		}
	})
}

// A busy run costs a read at a time however much it tells.
func TestSidecarRunRequestsABusyRunIsReadOnceAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestRunRequests(t, ownerCtx, testRunRequest("a", SidecarRunRequestConfirm))
		screen.shows("read one", "a")
		screen.source.set(func(source *testRunRequestsSource) { source.readDelay = time.Second })
		calls := screen.app.calls()
		for range 1000 {
			screen.source.tell(func(watch *sidecarRunRequestsWatch) { watch.changed() })
		}
		screen.shows("read one, read one", "a")
		if told := screen.app.calls() - calls; 2 < told {
			t.Fatalf("the listener was called %d times", told)
		}
	})
}
