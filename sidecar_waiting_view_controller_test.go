//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_waiting_view_controller_test.go -- the page of a device that waits to be let in, over a core a test answers
// for: what it says of who can let the device in, when a code can be entered, and that no code is ever told or kept.

import (
	"context"
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Safe for concurrent use.
type testWaitingSource struct {
	stateLock sync.Mutex
	calls     []string
	now       sidecarWaitingRead
	changed   func()
	// what each entry answers, the last one again
	answers []testWaitingAnswer
	// the words of the last entry, which the controller clears
	secret *sidecarTeamSecret
	// each read of the log waits for one
	log chan error
}

type testWaitingAnswer struct {
	recovery *sidecar.SidecarRecovery
	err      error
}

func (self *testWaitingSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testWaitingSource) called() string {
	calls := ""
	self.set(func() { calls, self.calls = strings.Join(self.calls, " "), nil })
	return calls
}

// The core stands here now, and says so.
func (self *testWaitingSource) says(waiting sidecar.SidecarWaiting) {
	var changed func()
	self.set(func() { self.now.waiting, changed = waiting, self.changed })
	if changed != nil {
		changed()
	}
}

func (self *testWaitingSource) read() (*sidecarWaitingRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	read := self.now
	return &read, nil
}

func (self *testWaitingSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
	context.AfterFunc(ctx, func() { self.set(func() { self.changed = nil }) })
}

func (self *testWaitingSource) askLog() {
	self.set(func() { self.calls = append(self.calls, "ask") })
}

func (self *testWaitingSource) readLog(ctx context.Context) error {
	var held chan error
	self.set(func() { self.calls, held = append(self.calls, "read"), self.log })
	select {
	case err := <-held:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (self *testWaitingSource) postAgain(ctx context.Context) {
	self.set(func() { self.calls = append(self.calls, "post") })
}

func (self *testWaitingSource) enterCode(ctx context.Context, words *sidecarTeamSecret) (*sidecar.SidecarRecovery, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls, self.secret = append(self.calls, "code:"+words.text()), words
	answer := self.answers[0]
	if 1 < len(self.answers) {
		self.answers = self.answers[1:]
	}
	return answer.recovery, answer.err
}

type testWaitingListener func()

func (self testWaitingListener) WaitingChanged() {
	self()
}

type testWaitingView struct {
	*SidecarWaitingViewController
	t *testing.T
	// every snapshot the page was told of
	lock      sync.Mutex
	snapshots []string
}

func openTestWaitingView(t *testing.T, ownerCtx context.Context, source *testWaitingSource) *testWaitingView {
	t.Helper()
	settings := defaultSidecarWaitingSettings()
	// one ask at the start is told apart from the next
	settings.AskInterval = time.Hour
	self := &testWaitingView{t: t}
	self.SidecarWaitingViewController = newSidecarWaitingViewController(ownerCtx, source, &testTeamMember{}, settings)
	self.AddListener(testWaitingListener(func() {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.snapshots = append(self.snapshots, sidecarTestJson(t, self.GetSnapshot()))
	}))
	self.Start()
	return self
}

// "state who code error" of the page now, and "code?" where one can be entered.
func (self *testWaitingView) shown() string {
	sidecarViewSettle()
	snapshot := self.GetSnapshot()
	words := []string{snapshot.StateId, snapshot.ById, snapshot.CodeId, snapshot.ErrorId}
	if snapshot.CanEnterCode {
		words = append(words, "code?")
	}
	return strings.Join(strings.Fields(strings.Join(words, " ")), " ")
}

func testWaitingBy(by sidecar.SidecarAdmitter, code bool, wait time.Duration) sidecar.SidecarWaiting {
	return sidecar.SidecarWaiting{State: sidecar.SidecarWaitWaiting, Admission: &sidecar.SidecarStartOverAdmission{By: by, Code: code, CodeWait: wait}}
}

const testWaitingNumber = "123456789012345678901234567890123456789012345678901234567890"

func TestSidecarWaitingSaysWhoLetsTheDeviceIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testWaitingSource{now: sidecarWaitingRead{safetyNumber: testWaitingNumber, sidecarId: "this-device"}}
		view := openTestWaitingView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "reading")
		connect.AssertEqual(t, view.GetSnapshot().SafetyNumber, "")
		connect.AssertEqual(t, source.called(), "ask")

		for _, test := range []struct {
			waiting sidecar.SidecarWaiting
			shown   string
			number  bool
		}{
			{waiting: testWaitingBy(sidecar.SidecarAdmitterDevice, false, 0), shown: "waiting device", number: true},
			{waiting: testWaitingBy(sidecar.SidecarAdmitterDevice, true, 72*time.Hour), shown: "waiting device code?", number: true},
			{waiting: testWaitingBy(sidecar.SidecarAdmitterAdmin, false, 0), shown: "waiting admin", number: true},
			{waiting: testWaitingBy(sidecar.SidecarAdmitterCode, true, 0), shown: "waiting code code?", number: true},
			{waiting: testWaitingBy(sidecar.SidecarAdmitterNobody, false, 0), shown: "waiting nobody", number: true},
			{waiting: testWaitingBy(sidecar.SidecarAdmitterUnknown, false, 0), shown: "waiting", number: true},
			// api shows less for a while: the page keeps what it knew
			{waiting: sidecar.SidecarWaiting{}, shown: "waiting", number: true},
			{waiting: sidecar.SidecarWaiting{State: sidecar.SidecarWaitNoFirstDevice}, shown: "no_first_device"},
			{waiting: sidecar.SidecarWaiting{State: sidecar.SidecarWaitAdmitted}, shown: "let_in"},
			{waiting: sidecar.SidecarWaiting{State: sidecar.SidecarWaitRevoked}, shown: "removed"},
			{
				waiting: sidecar.SidecarWaiting{
					State: sidecar.SidecarWaitRevoked, Recovery: &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Ended: sidecar.SidecarRecoveryRemoved},
				},
				shown: "removed removed",
			},
		} {
			source.says(test.waiting)
			connect.AssertEqual(t, view.shown(), test.shown)
			connect.AssertEqual(t, view.GetSnapshot().SafetyNumber == sidecarSafetyNumberLines(testWaitingNumber), test.number)
			connect.AssertEqual(t, view.GetSnapshot().UrCommand == "ur approve device this-device", test.number)
		}
		view.Close()
	})
}

// A request that looks unanswered: the person has the log read once more, and the page shows what it says then.
func TestSidecarWaitingLooksAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		unanswered := testWaitingBy(sidecar.SidecarAdmitterDevice, true, 72*time.Hour)
		unanswered.Recovery = &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Proposal: true, Ended: sidecar.SidecarRecoveryExpired}
		source := &testWaitingSource{now: sidecarWaitingRead{waiting: testWaitingBy(sidecar.SidecarAdmitterDevice, true, 72*time.Hour)}, log: make(chan error)}
		view := openTestWaitingView(t, ownerCtx, source)
		looks := func(can bool, looking bool) {
			t.Helper()
			sidecarViewSettle()
			connect.AssertEqual(t, view.GetSnapshot().CanLookAgain, can)
			connect.AssertEqual(t, view.GetSnapshot().Looking, looking)
		}
		looks(false, false)
		view.LookAgain()
		looks(false, false)
		connect.AssertEqual(t, source.called(), "ask")

		source.says(unanswered)
		connect.AssertEqual(t, view.shown(), "waiting device expired code?")
		view.LookAgain()
		view.LookAgain()
		looks(true, true)
		connect.AssertEqual(t, source.called(), "read")
		source.log <- errors.New("synthetic: no answer")
		connect.AssertEqual(t, view.shown(), "waiting device expired unread code?")
		looks(true, false)

		// the page goes behind while it looks
		view.LookAgain()
		looks(true, true)
		connect.AssertEqual(t, view.shown(), "waiting device expired code?")
		view.Stop()
		looks(true, false)
		view.Start()
		sidecarViewSettle()
		source.called()

		// the log has more now: the device is in
		view.LookAgain()
		sidecarViewSettle()
		source.set(func() { source.now.waiting = sidecar.SidecarWaiting{State: sidecar.SidecarWaitAdmitted} })
		source.log <- nil
		connect.AssertEqual(t, view.shown(), "let_in")
		looks(false, false)

		// a second request that the network refuses leaves the first one's end, with the refusal beside it
		source.answers = []testWaitingAnswer{{err: sidecar.ErrSidecarRecoveryRefused}}
		source.says(unanswered)
		sidecarViewSettle()
		view.EnterCode([]byte("synthetic words"))
		connect.AssertEqual(t, view.shown(), "waiting device expired refused code?")
		view.Close()
	})
}

func TestSidecarWaitingAsksTheLogWhileItIsShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testWaitingSource{}
		view := openTestWaitingView(t, ownerCtx, source)
		view.shown()
		connect.AssertEqual(t, source.called(), "ask")
		time.Sleep(time.Hour)
		view.shown()
		connect.AssertEqual(t, source.called(), "ask")
		view.SetOffline(true)
		view.shown()
		connect.AssertEqual(t, view.GetSnapshot().Offline, true)
		connect.AssertEqual(t, source.called(), "")
		view.SetOffline(false)
		view.shown()
		connect.AssertEqual(t, source.called(), "ask")
		view.Stop()
		time.Sleep(3 * time.Hour)
		connect.AssertEqual(t, source.called(), "")
		view.Close()
	})
}

const testWaitingWords = "abandon ability able about above absent absorb abstract absurd abuse access accident"

// A code of an owner's counts after the window. It is entered once more then, and the page says when.
func TestSidecarWaitingACodeWaitsOutItsWindow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		filed := &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Proposal: true}
		source := &testWaitingSource{answers: []testWaitingAnswer{{recovery: filed}}}
		waiting := testWaitingBy(sidecar.SidecarAdmitterDevice, true, 72*time.Hour)
		source.says(waiting)
		view := openTestWaitingView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "waiting device code?")
		connect.AssertEqual(t, view.GetSnapshot().CodeWaitHours, 72)
		source.called()
		words := []byte(testWaitingWords)
		view.EnterCode(words)
		clear(words)
		view.EnterCode([]byte("a second press"))
		waiting.Recovery = filed
		source.says(waiting)
		connect.AssertEqual(t, view.shown(), "waiting device sent")
		connect.AssertEqual(t, source.called(), "code:"+testWaitingWords)

		at := time.UnixMilli(1_800_000_000_000)
		ends := at.Add(4 * 24 * time.Hour)
		for _, test := range []struct {
			recovery    sidecar.SidecarRecovery
			activator   sidecar.SidecarWaitActivator
			shown       string
			atMillis    int64
			untilMillis int64
		}{
			{recovery: sidecar.SidecarRecovery{ActivatesAfter: at}, shown: "waiting device sent"},
			{recovery: sidecar.SidecarRecovery{ActivatesAfter: at}, activator: sidecar.SidecarWaitActivatorServer, shown: "waiting device counts", atMillis: at.UnixMilli()},
			{
				recovery: sidecar.SidecarRecovery{ActivatesAfter: at}, activator: sidecar.SidecarWaitActivatorHolder, shown: "waiting device counts_by_holder",
				atMillis: at.UnixMilli(), untilMillis: ends.Add(-24 * time.Hour).UnixMilli(),
			},
			{recovery: sidecar.SidecarRecovery{ProposalKind: bridge.ProposalKind_PROPOSAL_KIND_RECOVERY_SCOPED}, shown: "waiting device admin"},
			// the code alone isn't enough, or no longer, and then an admin signed
			{
				recovery:  sidecar.SidecarRecovery{ActivatesAfter: at, NeedsSignature: true},
				activator: sidecar.SidecarWaitActivatorServer, shown: "waiting device signature",
			},
			{recovery: sidecar.SidecarRecovery{ActivatesAfter: at}, activator: sidecar.SidecarWaitActivatorServer, shown: "waiting device counts", atMillis: at.UnixMilli()},
			{recovery: sidecar.SidecarRecovery{Ended: sidecar.SidecarRecoveryVetoed}, shown: "waiting device stopped code?"},
			{recovery: sidecar.SidecarRecovery{Ended: sidecar.SidecarRecoveryVoided}, shown: "waiting device ended code?"},
			{recovery: sidecar.SidecarRecovery{Ended: sidecar.SidecarRecoveryExpired}, shown: "waiting device expired code?"},
		} {
			test.recovery.Phase, test.recovery.Proposal = sidecar.SidecarRecoveryPending, true
			waiting.Recovery, waiting.Activator, waiting.RequestEnds = &test.recovery, test.activator, ends
			source.says(waiting)
			connect.AssertEqual(t, view.shown(), test.shown)
			connect.AssertEqual(t, view.GetSnapshot().CodeAtMillis, test.atMillis)
			connect.AssertEqual(t, view.GetSnapshot().CodeUntilMillis, test.untilMillis)
		}

		// what the network asks of a next code says nothing of the one that waits
		needed := testWaitingBy(sidecar.SidecarAdmitterAdmin, false, 72*time.Hour)
		needed.Admission.CodeNeeded, needed.Activator = true, sidecar.SidecarWaitActivatorServer
		needed.Recovery = &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Proposal: true, ActivatesAfter: at}
		source.says(needed)
		connect.AssertEqual(t, view.shown(), "waiting admin counts")
		needed.Recovery = &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Proposal: true}
		source.says(needed)
		connect.AssertEqual(t, view.shown(), "waiting admin sent")

		admitted := &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryAdmitted, Proposal: true}
		source.says(sidecar.SidecarWaiting{State: sidecar.SidecarWaitAdmitted, Recovery: admitted})
		connect.AssertEqual(t, view.shown(), "let_in again code?")
		source.set(func() {
			source.answers = []testWaitingAnswer{{recovery: admitted}, {recovery: &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryAnchored}}}
		})
		view.EnterCode([]byte(testWaitingWords))
		source.set(func() { source.now.waiting = sidecar.SidecarWaiting{State: sidecar.SidecarWaitAdmitted} })
		connect.AssertEqual(t, view.shown(), "let_in")
		// the device's keys came a moment later, and the one entry was enough
		connect.AssertEqual(t, source.called(), "code:"+testWaitingWords+" code:"+testWaitingWords)
		view.requireNoWordTold()
		view.Close()
	})
}

// Its code let the device in, and another device removed it before the code was entered again. No words help on it any more,
// so the page takes none.
func TestSidecarWaitingADeviceThatWasLetInAndRemoved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testWaitingSource{answers: []testWaitingAnswer{{err: sidecar.ErrSidecarRevoked}}}
		source.says(sidecar.SidecarWaiting{
			State: sidecar.SidecarWaitAdmitted, Recovery: &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryAdmitted, Proposal: true},
		})
		view := openTestWaitingView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "let_in again code?")
		source.called()
		// the page hasn't heard of it yet
		source.set(func() {
			source.now.waiting = sidecar.SidecarWaiting{
				State:    sidecar.SidecarWaitRevoked,
				Recovery: &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Proposal: true, Ended: sidecar.SidecarRecoveryRemoved},
			}
		})
		view.EnterCode([]byte(testWaitingWords))
		connect.AssertEqual(t, view.shown(), "removed removed")
		connect.AssertEqual(t, source.called(), "code:"+testWaitingWords)
		view.EnterCode([]byte(testWaitingWords))
		connect.AssertEqual(t, view.shown(), "removed removed")
		connect.AssertEqual(t, source.called(), "")
		view.requireNoWordTold()
		view.Close()
	})
}

func (self *testWaitingView) requireNoWordTold() {
	self.t.Helper()
	self.lock.Lock()
	defer self.lock.Unlock()
	for _, word := range strings.Fields(testWaitingWords) {
		if slices.ContainsFunc(self.snapshots, func(snapshot string) bool { return strings.Contains(snapshot, word+" ") }) {
			self.t.Fatalf("a snapshot has the word %q", word)
		}
	}
}

func TestSidecarWaitingSaysWhyACodeChangedNothing(t *testing.T) {
	for _, test := range []struct {
		err      error
		shown    string
		position int
	}{
		{err: sidecar.ErrRecoveryCodeWords, shown: "words"},
		{err: &sidecar.RecoveryCodeWordError{Position: 4}, shown: "words", position: 4},
		{err: sidecar.ErrRecoveryCodeChecksum, shown: "checksum"},
		{err: sidecar.ErrSidecarRecoveryNoBinding, shown: "not_active"},
		{err: sidecar.ErrSidecarRecoveryUnbound, shown: "not_active"},
		{err: sidecar.ErrSidecarRecoveryOtherCode, shown: "other_code"},
		{err: sidecar.ErrSidecarRecoveryRefused, shown: "refused"},
		{err: sidecar.ErrSidecarActNoAuthority, shown: "failed"},
		{err: errors.New("no route"), shown: "offline"},
		// another device was faster
		{err: sidecar.ErrSidecarRecoveryAdmitted, shown: ""},
		{err: sidecar.ErrSidecarRevoked, shown: ""},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testWaitingSource{answers: []testWaitingAnswer{{err: test.err}}}
			source.says(testWaitingBy(sidecar.SidecarAdmitterCode, true, 0))
			view := openTestWaitingView(t, ownerCtx, source)
			view.shown()
			source.called()
			view.EnterCode([]byte(testWaitingWords))
			connect.AssertEqual(t, view.shown(), strings.Join(strings.Fields("waiting code "+test.shown+" code?"), " "))
			connect.AssertEqual(t, view.GetSnapshot().CodeWordPosition, test.position)
			// a typing mistake stays to be corrected
			connect.AssertEqual(t, view.GetSnapshot().CodesUsed == 0, test.shown == "words" || test.shown == "checksum")
			connect.AssertEqual(t, source.called(), "code:"+testWaitingWords)
			view.Close()
		})
	}
}

// What the server shows isn't the network the code was made in: nothing can be entered any more.
func TestSidecarWaitingOfAnotherNetworkEnds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testWaitingSource{}
		source.says(sidecar.SidecarWaiting{State: sidecar.SidecarWaitAdmitted, Recovery: &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryStopped}})
		view := openTestWaitingView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "let_in other_network")
		view.EnterCode([]byte(testWaitingWords))
		connect.AssertEqual(t, view.shown(), "let_in other_network")
		connect.AssertEqual(t, source.called(), "ask")
		view.Close()
	})
}

// The key origin's frame hands over what was typed as text, and has its answer at once where that is no code.
func TestSidecarWaitingTakesTheWordsAsText(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		code, err := sidecar.NewRecoveryCode(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		words, err := code.Words()
		if err != nil {
			t.Fatal(err)
		}
		typed := strings.Join(words, " ")
		source := &testWaitingSource{answers: []testWaitingAnswer{{recovery: &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Proposal: true}}}}
		source.says(testWaitingBy(sidecar.SidecarAdmitterDevice, true, 72*time.Hour))
		view := openTestWaitingView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "waiting device code?")
		source.called()
		for _, none := range []string{"", "synthetic words", strings.Join(words[:11], " ")} {
			connect.AssertEqual(t, view.enterWords(none), false)
		}
		connect.AssertEqual(t, view.shown(), "waiting device code?")
		connect.AssertEqual(t, source.called(), "")
		connect.AssertEqual(t, view.enterWords(typed), true)
		view.shown()
		connect.AssertEqual(t, source.called(), "code:"+typed)
		view.Close()
	})
}

// The words stay in memory for the one try alone, and not that long where the page closes first.
func TestSidecarWaitingClearsTheCodeWithThePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		// taken, and this device's keys never come
		source := &testWaitingSource{answers: []testWaitingAnswer{{recovery: &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryAdmitted}}}}
		source.says(testWaitingBy(sidecar.SidecarAdmitterCode, true, 0))
		held := func() string {
			words := ""
			source.set(func() { words = source.secret.text() })
			return words
		}
		for _, end := range []struct {
			name string
			end  func(view *testWaitingView)
		}{
			{name: "the minute", end: func(view *testWaitingView) { time.Sleep(time.Minute) }},
			{name: "the page", end: func(view *testWaitingView) { view.Close() }},
		} {
			view := openTestWaitingView(t, ownerCtx, source)
			synctest.Wait()
			view.EnterCode([]byte(testWaitingWords))
			time.Sleep(10 * time.Second)
			connect.AssertEqual(t, held(), testWaitingWords)
			end.end(view)
			synctest.Wait()
			connect.AssertEqual(t, held(), "")
			source.called()
			time.Sleep(time.Hour / 2)
			if calls := source.called(); strings.Contains(calls, "code:") {
				t.Errorf("after %s ended the try went on: %d calls", end.name, len(strings.Fields(calls)))
			}
			view.Close()
		}
	})
}

// A request that was signed, and whose post was lost, goes out again without the code.
func TestSidecarWaitingPostsALostRequestAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testWaitingSource{}
		waiting := testWaitingBy(sidecar.SidecarAdmitterDevice, true, 72*time.Hour)
		waiting.Recovery = &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending}
		source.says(waiting)
		view := openTestWaitingView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "waiting device sent")
		source.called()
		time.Sleep(time.Hour)
		connect.AssertEqual(t, source.called(), "ask post")
		waiting.Recovery = &sidecar.SidecarRecovery{Phase: sidecar.SidecarRecoveryPending, Ended: sidecar.SidecarRecoveryGone}
		source.says(waiting)
		connect.AssertEqual(t, view.shown(), "waiting device ended code?")
		source.called()
		time.Sleep(time.Hour)
		connect.AssertEqual(t, source.called(), "ask")
		view.Close()
	})
}
