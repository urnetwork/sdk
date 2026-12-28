//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_set_up_view_controller_test.go -- the page that starts the person's
// network, over calls a test answers: that nothing happens before the words were
// written down and the person was there, that no snapshot has a word, that the page
// calls no code on that the log doesn't, and what a second starter is told.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const testSetUpWords = "abandon ability able about above absent absorb abstract absurd abuse access actress"

// Safe for concurrent use.
type testSetUpSource struct {
	stateLock sync.Mutex
	// what was asked, in order
	calls []string

	startId string
	may     bool
	mayErr  error
	// a device that stands in its network, and one whose network's store is its own
	standing string
	// with standing at a code that waits for approval: an older one counts
	counts   bool
	ownStore bool
	startErr error
	// what awaitStarted answers, which waits while it is nil
	started *sidecarSetUpStarted
	// the network's store took no log from this device
	refused bool
	name    string
	code    string
	codeErr error
	// what the log says later of a code that was unknown
	later string
	bound string
	// the code the start was told of
	startWords string
	setUps     sidecarSetUpsAtWork
}

func (self *testSetUpSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testSetUpSource) called() string {
	calls := ""
	self.set(func() { calls, self.calls = strings.Join(self.calls, " "), nil })
	return calls
}

func (self *testSetUpSource) call(name string) {
	self.set(func() { self.calls = append(self.calls, name) })
}

func (self *testSetUpSource) start() string {
	return self.startId
}

func (self *testSetUpSource) opening(ctx context.Context) (opening *sidecarSetUpOpening, err error) {
	self.set(func() {
		opening, err = &sidecarSetUpOpening{code: self.standing, counts: self.standing == SidecarSetUpCodeOn || self.counts, may: self.may, ownStore: self.ownStore}, self.mayErr
	})
	return
}

func (self *testSetUpSource) startNetwork(ctx context.Context, words string) error {
	self.call("start")
	self.set(func() { self.startWords = words })
	return self.startErr
}

func (self *testSetUpSource) awaitStarted(ctx context.Context) (*sidecarSetUpStarted, error) {
	for {
		var started *sidecarSetUpStarted
		refused := false
		self.set(func() { started, refused = self.started, self.refused })
		if refused {
			return nil, errSidecarSetUpRefused
		}
		if started != nil {
			return started, nil
		}
		if err := sidecarViewWait(ctx, time.Second); err != nil {
			return nil, err
		}
	}
}

func (self *testSetUpSource) starterName(ctx context.Context, sidecarId string) (name string, err error) {
	self.set(func() { name = self.name })
	return
}

func (self *testSetUpSource) newWords() ([]string, error) {
	self.call("words")
	return strings.Fields(testSetUpWords), nil
}

func (self *testSetUpSource) bindCode(ctx context.Context, words string) (string, error) {
	self.call("bind")
	self.set(func() { self.bound = words })
	return self.code, self.codeErr
}

func (self *testSetUpSource) atWork() (done func()) {
	return self.setUps.begin()
}

func (self *testSetUpSource) awaitCode(ctx context.Context, words string) (string, error) {
	for {
		later := ""
		self.set(func() { later = self.later })
		if later != "" {
			return later, nil
		}
		if err := sidecarViewWait(ctx, time.Second); err != nil {
			return "", err
		}
	}
}

func (self *testSetUpSource) askLog() {
	self.call("ask")
}

type testSetUpListener func()

func (self testSetUpListener) SetUpChanged() {
	self()
}

type testSetUpView struct {
	*SidecarSetUpViewController
	t      *testing.T
	member *testTeamMember
	// every snapshot the page was told of
	lock      sync.Mutex
	snapshots []string
}

func openTestSetUpView(t *testing.T, ownerCtx context.Context, source *testSetUpSource) *testSetUpView {
	t.Helper()
	self := &testSetUpView{t: t, member: &testTeamMember{}}
	self.SidecarSetUpViewController = newSidecarSetUpViewController(ownerCtx, source, self.member)
	self.AddListener(testSetUpListener(func() {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.snapshots = append(self.snapshots, sidecarTestJson(t, self.GetSnapshot()))
	}))
	self.Start()
	return self
}

// "step code error" of the page now.
func (self *testSetUpView) shown() string {
	sidecarViewSettle()
	snapshot := self.GetSnapshot()
	return strings.Join(strings.Fields(snapshot.StateId+" "+snapshot.CodeId+" "+snapshot.ErrorId), " ")
}

func (self *testSetUpView) words() string {
	words := self.Words()
	all := []string{}
	for i := range words.Len() {
		all = append(all, words.Get(i))
	}
	return strings.Join(all, " ")
}

func (self *testSetUpView) requireNoWordTold() {
	self.t.Helper()
	self.lock.Lock()
	defer self.lock.Unlock()
	for _, word := range strings.Fields(testSetUpWords) {
		if slices.ContainsFunc(self.snapshots, func(snapshot string) bool {
			return strings.Contains(snapshot, "\""+word) || strings.Contains(snapshot, word+" ")
		}) {
			self.t.Fatalf("a snapshot has the word %q", word)
		}
	}
}

func TestSidecarSetUpStartsOnceTheWordsAreWrittenDown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true, code: SidecarSetUpCodeOn}
		view := openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "intro")
		connect.AssertEqual(t, source.called(), "")
		view.WroteDown()
		view.Later()
		connect.AssertEqual(t, view.shown(), "intro")
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "words")
		connect.AssertEqual(t, view.words(), testSetUpWords)
		connect.AssertEqual(t, source.called(), "words")
		// the device's lock was closed: nothing changed
		view.NotConfirmed()
		connect.AssertEqual(t, view.shown(), "words presence")
		connect.AssertEqual(t, view.words(), testSetUpWords)
		connect.AssertEqual(t, source.called(), "")
		connect.AssertEqual(t, source.setUps.some(), false)
		view.WroteDown()
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "working")
		connect.AssertEqual(t, view.words(), "")
		connect.AssertEqual(t, source.called(), "start")
		// no code is called on while the log doesn't stand
		connect.AssertEqual(t, view.GetSnapshot().CodeId, "")
		source.set(func() { source.started = &sidecarSetUpStarted{starterId: "a-sidecar"} })
		connect.AssertEqual(t, view.shown(), "done on")
		connect.AssertEqual(t, source.called(), "bind")
		connect.AssertEqual(t, source.bound, testSetUpWords)
		connect.AssertEqual(t, view.words(), "")
		view.requireNoWordTold()
		// until its page closes, which would show other words if it opened anew
		connect.AssertEqual(t, source.setUps.some(), true)
		view.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, source.setUps.some(), false)
	})
}

// A press that changed nothing goes back to the words that were written down, and to the start after "Later".
func TestSidecarSetUpARefusedPressChangesNothing(t *testing.T) {
	for _, test := range []struct {
		name  string
		later bool
		err   func(source *testSetUpSource)
		shown string
		calls string
		limit string
	}{
		{name: "no connection", err: func(source *testSetUpSource) { source.startErr = errors.New("no route") }, shown: "words offline", calls: "words start"},
		{name: "refused", err: func(source *testSetUpSource) {
			source.startErr = sidecarSetUpAppFailure(&sidecarChildMintRefusal{code: "client_limit_exceeded"})
		},
			shown: "words failed", calls: "words start"},
		{name: "refused at the network's devices", err: func(source *testSetUpSource) {
			source.startErr = sidecarSetUpAppFailure(&sidecarChildMintRefusal{code: "client_limit_exceeded", limit: &sidecar.QuotaRefusal{LimitKey: sidecar.QuotaLimitKeyConcurrentClients, Limit: 2000, Used: 2000}})
		},
			shown: "words failed", calls: "words start", limit: "limit_fact_devices 2000 of 2000"},
		{name: "another sign-in needed", err: func(source *testSetUpSource) { source.startErr = sidecarSetUpAppFailure(ErrNetworkCredentialRequired) }, shown: "words sign_in", calls: "words start"},
		{name: "later, no connection", later: true, err: func(source *testSetUpSource) { source.startErr = errors.New("no route") },
			shown: "intro offline", calls: "words start"},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := &testSetUpSource{may: true}
				test.err(source)
				view := openTestSetUpView(t, ownerCtx, source)
				view.shown()
				view.SetUp()
				if test.later {
					view.Later()
				} else {
					view.WroteDown()
				}
				connect.AssertEqual(t, view.shown(), test.shown)
				connect.AssertEqual(t, source.called(), test.calls)
				limit := ""
				if shown := view.GetSnapshot().Limit; shown != nil {
					limit = fmt.Sprintf("%s %d of %d", shown.FactKey, shown.Used, shown.Limit)
				}
				connect.AssertEqual(t, limit, test.limit)
				words := testSetUpWords
				if test.later {
					words = ""
				}
				connect.AssertEqual(t, view.words(), words)
				view.Close()
			})
		})
	}
}

// The store takes no log from this device: the page doesn't wait for one for ever. It asks again who may start it.
func TestSidecarSetUpOfARefusedLogEnds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true, code: SidecarSetUpCodeOn}
		view := openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.SetUp()
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "working")
		source.set(func() { source.refused = true })
		connect.AssertEqual(t, view.shown(), "intro failed")
		connect.AssertEqual(t, source.called(), "words start")
		// this person isn't an Owner any more
		source.set(func() { source.may = false })
		view.SetUp()
		view.Later()
		connect.AssertEqual(t, view.shown(), "owner_first")
		connect.AssertEqual(t, view.words(), "")
		view.Close()
	})
}

// "Later" sets up without a code, and says that there is none. CreateCode shows new words and binds them alone.
func TestSidecarSetUpLaterThenACode(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true, started: &sidecarSetUpStarted{starterId: "a-sidecar"}, code: SidecarSetUpCodeOn}
		view := openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.SetUp()
		view.Later()
		connect.AssertEqual(t, view.shown(), "done none")
		connect.AssertEqual(t, source.called(), "words start")
		view.CreateCode()
		connect.AssertEqual(t, view.shown(), "words")
		connect.AssertEqual(t, view.GetSnapshot().CodeOnly, true)
		view.Later()
		connect.AssertEqual(t, view.shown(), "done none")
		connect.AssertEqual(t, source.called(), "words")
		view.CreateCode()
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "done on")
		connect.AssertEqual(t, source.called(), "words bind")
		view.Close()
	})
}

// On the free plan "Set up" shows no words and is the act itself. A code brings such a store back only with an export of
// it, so it is offered afterwards where the host takes one, and elsewhere only on its own page later.
func TestSidecarSetUpOfItsOwnStoreShowsNoWords(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true, ownStore: true, startErr: errors.New("no route"), code: SidecarSetUpCodeOn}
		view := openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "intro")
		connect.AssertEqual(t, view.GetSnapshot().OwnStore, true)
		view.NotConfirmed()
		connect.AssertEqual(t, view.shown(), "intro presence")
		connect.AssertEqual(t, source.called(), "")
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "intro offline")
		connect.AssertEqual(t, source.called(), "start")
		source.set(func() { source.startErr = nil })
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "working")
		source.set(func() { source.started = &sidecarSetUpStarted{starterId: "a-sidecar", ownStore: true} })
		connect.AssertEqual(t, view.shown(), "done none")
		connect.AssertEqual(t, view.GetSnapshot().OwnStore, true)
		connect.AssertEqual(t, source.called(), "start")
		connect.AssertEqual(t, view.GetSnapshot().CanCreateCode, false)
		view.CreateCode()
		connect.AssertEqual(t, view.shown(), "done none")
		connect.AssertEqual(t, source.called(), "")
		view.Close()

		source = &testSetUpSource{may: true, ownStore: true, code: SidecarSetUpCodeOn, started: &sidecarSetUpStarted{starterId: "a-sidecar", ownStore: true, restores: true}}
		view = openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "intro")
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "done none")
		connect.AssertEqual(t, view.GetSnapshot().CanCreateCode, true)
		view.CreateCode()
		connect.AssertEqual(t, view.shown(), "words")
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "done on")
		connect.AssertEqual(t, source.called(), "start words bind")
		view.Close()

		source = &testSetUpSource{standing: SidecarSetUpCodeNone, ownStore: true}
		view = openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "words")
		view.Later()
		connect.AssertEqual(t, view.shown(), "done none")
		connect.AssertEqual(t, view.GetSnapshot().CanCreateCode, true)
		view.Close()
	})
}

// A device that is set up and has no code opens at the words of one. On a new one NotConfirmed says nothing
// before the words.
func TestSidecarSetUpOfADeviceThatStands(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{standing: SidecarSetUpCodeNone, started: &sidecarSetUpStarted{starterId: "a-sidecar"}, code: SidecarSetUpCodeOn}
		view := openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "words")
		connect.AssertEqual(t, view.GetSnapshot().CodeOnly, true)
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "done on")
		connect.AssertEqual(t, source.called(), "words bind")
		view.Close()

		source = &testSetUpSource{may: true}
		view = openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.NotConfirmed()
		connect.AssertEqual(t, view.shown(), "intro")
		view.Close()
	})
}

// The code that counts goes on counting until a new one does, and the page says so while the new one's words are shown.
func TestSidecarSetUpReplacesACodeOnceTheNewOneCounts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{standing: SidecarSetUpCodeOn, started: &sidecarSetUpStarted{starterId: "a-sidecar"}, code: SidecarSetUpCodeOff}
		view := openTestSetUpView(t, ownerCtx, source)
		require := func(shown string, replaces bool, canCreateCode bool) {
			t.Helper()
			connect.AssertEqual(t, view.shown(), shown)
			connect.AssertEqual(t, view.GetSnapshot().Replaces, replaces)
			connect.AssertEqual(t, view.GetSnapshot().CanCreateCode, canCreateCode)
		}
		require("done on", false, true)
		connect.AssertEqual(t, view.GetSnapshot().CodeOnly, true)
		view.CreateCode()
		require("words", true, false)
		view.Later()
		require("done on", false, true)
		view.CreateCode()
		view.WroteDown()
		require("done off", true, true)
		source.set(func() { source.code = SidecarSetUpCodeApproval })
		view.CreateCode()
		view.WroteDown()
		require("done approval", true, false)
		view.Close()

		source.set(func() { source.code = SidecarSetUpCodeUnknown })
		view = openTestSetUpView(t, ownerCtx, source)
		require("done on", false, true)
		view.CreateCode()
		view.WroteDown()
		require("done unknown", true, false)
		source.set(func() { source.later = SidecarSetUpCodeOn })
		require("done on", false, false)
		view.Close()
	})
}

// A code that an admin still has to approve is none that counts: the page opens at that, says whether an older one counts
// until then, and makes another only on the person's word.
func TestSidecarSetUpOpensAtACodeThatWaits(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for _, counts := range []bool{false, true} {
			source := &testSetUpSource{standing: SidecarSetUpCodeApproval, counts: counts, started: &sidecarSetUpStarted{starterId: "a-sidecar"}, code: SidecarSetUpCodeApproval}
			view := openTestSetUpView(t, ownerCtx, source)
			require := func(shown string, canCreateCode bool) {
				t.Helper()
				connect.AssertEqual(t, view.shown(), shown)
				connect.AssertEqual(t, view.GetSnapshot().Replaces, counts)
				connect.AssertEqual(t, view.GetSnapshot().CanCreateCode, canCreateCode)
			}
			require("done approval", true)
			view.CreateCode()
			require("words", false)
			// nothing was made, so the older one still waits
			view.Later()
			require("done approval", true)
			view.CreateCode()
			view.WroteDown()
			// the page says that this one waits, and offers no third
			require("done approval", false)
			view.Close()
		}
	})
}

// A code is on only once the log says so.
func TestSidecarSetUpSaysWhatTheLogSaysOfTheCode(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true, started: &sidecarSetUpStarted{starterId: "a-sidecar"}, code: SidecarSetUpCodeOff, codeErr: sidecar.ErrSidecarActPresence}
		view := openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.SetUp()
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "done off presence")
		connect.AssertEqual(t, view.words(), "")

		source.set(func() { source.code, source.codeErr = SidecarSetUpCodeUnknown, nil })
		view.CreateCode()
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "done unknown")
		connect.AssertEqual(t, view.words(), testSetUpWords)
		// the page is hidden and comes back meanwhile
		view.Stop()
		view.Start()
		connect.AssertEqual(t, view.shown(), "done unknown")
		source.set(func() { source.later = SidecarSetUpCodeOn })
		connect.AssertEqual(t, view.shown(), "done on")
		connect.AssertEqual(t, view.words(), "")
		view.requireNoWordTold()
		view.Close()
	})
}

// The second starter hears which device was first, by the server's name for it, and its code binds nothing.
func TestSidecarSetUpNamesTheDeviceThatWasFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true, started: &sidecarSetUpStarted{other: true, starterId: "their-sidecar"}}
		view := openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.SetUp()
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "other_first")
		connect.AssertEqual(t, source.called(), "words start")
		connect.AssertEqual(t, view.GetSnapshot().StarterName, "")
		connect.AssertEqual(t, view.GetSnapshot().StarterSidecarId, "their-sidecar")
		connect.AssertEqual(t, view.words(), "")
		source.set(func() { source.name = "Kitchen tablet" })
		view.shown()
		connect.AssertEqual(t, view.GetSnapshot().StarterName, "Kitchen tablet")
		view.Close()
	})
}

// A network that was started between the page's read and the press is another's, not a failed press.
func TestSidecarSetUpAStartedNetworkIsNoFailure(t *testing.T) {
	for _, err := range []error{sidecar.ErrSidecarNetworkStarted, sidecar.ErrSidecarBindingPending} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testSetUpSource{may: true, startErr: err, started: &sidecarSetUpStarted{other: true, starterId: "their-sidecar"}}
			view := openTestSetUpView(t, ownerCtx, source)
			view.shown()
			view.SetUp()
			view.WroteDown()
			connect.AssertEqual(t, view.shown(), "other_first")
			view.Close()
		})
	}
}

func TestSidecarSetUpAsksWhoMayFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{mayErr: errors.New("no route")}
		view := openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "reading")
		connect.AssertEqual(t, view.GetSnapshot().Offline, true)
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "reading")
		source.set(func() { source.mayErr = nil })
		connect.AssertEqual(t, view.shown(), "owner_first")
		connect.AssertEqual(t, view.GetSnapshot().Offline, false)
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "owner_first")
		connect.AssertEqual(t, source.called(), "")
		view.Close()

		source = &testSetUpSource{mayErr: sidecarSetUpAppFailure(ErrNetworkCredentialRequired)}
		view = openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "intro sign_in")
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "intro sign_in")
		connect.AssertEqual(t, source.called(), "")
		view.Close()
	})
}

// A pass that was cut goes on without another act, and its lost words are not called on.
func TestSidecarSetUpGoesOnAfterACut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{startId: SidecarNetworkStartAsked, may: true}
		view := openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "working")
		view.SetOffline(true)
		connect.AssertEqual(t, view.shown(), "working")
		connect.AssertEqual(t, view.GetSnapshot().Offline, true)
		view.SetOffline(false)
		source.set(func() { source.started = &sidecarSetUpStarted{starterId: "a-sidecar"} })
		connect.AssertEqual(t, view.shown(), "done none")
		connect.AssertEqual(t, source.called(), "ask")
		view.Close()
	})
}

// Leaving clears the words, and so does another sign-in.
func TestSidecarSetUpClearsTheWordsAsThePageGoes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true}
		view := openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.SetUp()
		view.shown()
		words := view.current().words
		view.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, words.text(), "")

		view = openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.SetUp()
		view.shown()
		words = view.current().words
		view.member.leave()
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "reading")
		connect.AssertEqual(t, words.text(), "")
		connect.AssertEqual(t, view.words(), "")
		connect.AssertEqual(t, strings.Contains(source.called(), "start"), false)
		view.Close()
	})
}

// A page that closes over a start under way clears its words too, and the start goes on with its own to the code.
func TestSidecarSetUpClosedWhileItWorksClearsTheWords(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{may: true, code: SidecarSetUpCodeOn}
		view := openTestSetUpView(t, ownerCtx, source)
		view.shown()
		view.SetUp()
		view.shown()
		words := view.current().words
		view.WroteDown()
		connect.AssertEqual(t, view.shown(), "working")
		view.Close()
		sidecarViewSettle()
		connect.AssertEqual(t, words.text(), "")
		source.set(func() { source.started = &sidecarSetUpStarted{starterId: "a-sidecar"} })
		sidecarViewSettle()
		connect.AssertEqual(t, source.called(), "words start bind")
		connect.AssertEqual(t, source.bound, testSetUpWords)
	})
}

// A device's core that stands in for one over ur.
type testSetUpCore struct {
	starterId string
	keySha256 []byte
	// what a code that is bound is in the log as
	binds []byte
	waits bool
	// a SidecarNetworkStart* value
	start string
}

func (self *testSetUpCore) recoveryKeyWaits() bool {
	return self.waits
}

func (self *testSetUpCore) recoveryKeyMadeMs() int64 {
	return 0
}

func (self *testSetUpCore) recoveryKey() ([]byte, bool) {
	return self.keySha256, true
}

func (self *testSetUpCore) startStore() (sidecar.StorageMode, bool) {
	return sidecar.StorageModeHosted, true
}

func (self *testSetUpCore) starter() (string, bool) {
	return self.starterId, false
}

func (self *testSetUpCore) startRefused() bool {
	return false
}

func (self *testSetUpCore) networkStart() string {
	return self.start
}

func (self *testSetUpCore) bindRecoveryCode(ctx context.Context, code *sidecar.RecoveryCode, check sidecar.SidecarPresenceCheck) (*sidecar.RecoveryRotation, error) {
	self.keySha256 = self.binds
	return &sidecar.RecoveryRotation{}, nil
}

func (self *testSetUpCore) askLog() {}

// One whose log and store a test says.
type testSetUpOpeningCore struct {
	testSetUpCore
	known bool
	mode  sidecar.StorageMode
	open  bool
}

func (self *testSetUpOpeningCore) recoveryKey() ([]byte, bool) {
	return self.keySha256, self.known
}

func (self *testSetUpOpeningCore) startStore() (sidecar.StorageMode, bool) {
	return self.mode, self.open
}

type testSetUpHost struct {
	sidecarSetUpHost
}

func (self *testSetUpHost) mayStart(ctx context.Context) (bool, error) {
	return true, nil
}

func (self *testSetUpHost) presenceCheck() sidecar.SidecarPresenceCheck {
	return nil
}

func (self *testSetUpHost) restoresExport() bool {
	return false
}

// The page doesn't read for ever: where the plan is never known, or the device's own store never opens, a look ends and the
// page says that it waits. In a network that stands, nothing has to open.
func TestSidecarSetUpLooksEndWithoutAStore(t *testing.T) {
	key := []byte{1}
	for _, test := range []struct {
		name  string
		core  func(passed time.Duration) *testSetUpOpeningCore
		want  sidecarSetUpOpening
		err   error
		after time.Duration
	}{
		{name: "its own store opens", core: func(passed time.Duration) *testSetUpOpeningCore {
			return &testSetUpOpeningCore{mode: sidecar.StorageModeIsland, open: 5*time.Second <= passed}
		}, want: sidecarSetUpOpening{may: true, ownStore: true}, after: 5 * time.Second},
		{name: "its own store never opens", core: func(passed time.Duration) *testSetUpOpeningCore {
			return &testSetUpOpeningCore{mode: sidecar.StorageModeIsland}
		}, err: context.DeadlineExceeded, after: sidecarSetUpStoreWait},
		{name: "the plan is never known", core: func(passed time.Duration) *testSetUpOpeningCore {
			return &testSetUpOpeningCore{}
		}, err: context.DeadlineExceeded, after: sidecarSetUpStoreWait},
		{name: "a restored store", core: func(passed time.Duration) *testSetUpOpeningCore {
			return &testSetUpOpeningCore{known: true, mode: sidecar.StorageModeIsland}
		}, want: sidecarSetUpOpening{code: SidecarSetUpCodeNone, ownStore: true}},
		{name: "its log comes meanwhile", core: func(passed time.Duration) *testSetUpOpeningCore {
			return &testSetUpOpeningCore{
				testSetUpCore: testSetUpCore{keySha256: key}, known: 5*time.Second <= passed, mode: sidecar.StorageModeIsland,
			}
		}, want: sidecarSetUpOpening{may: true, code: SidecarSetUpCodeOn, counts: true, ownStore: true}, after: 5 * time.Second},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			begun := time.Now()
			source := &sidecarSetUpCoreSource{
				sidecarSetUpHost: &testSetUpHost{}, pollInterval: time.Second, bindTimeout: sidecarSetUpBindWait,
				core: func(ctx context.Context) (sidecarSetUpCore, error) { return test.core(time.Since(begun)), nil },
			}
			opening, err := source.opening(ownerCtx)
			if passed := time.Since(begun); !errors.Is(err, test.err) || passed != test.after {
				t.Fatalf("%s: %v after %s", test.name, err, passed)
			}
			if test.err == nil {
				connect.AssertEqual(t, *opening, test.want)
			} else if failure := sidecarSetUpFailureOf(err); failure != SidecarSetUpErrorOffline {
				t.Fatalf("%s: the page says %q", test.name, failure)
			}
		})
	}
}

// A code is bound on the client that stays: while the device goes back from the one that started the network, the binding waits.
func TestSidecarSetUpBindsAfterTheWayBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		keySha256, err := sidecarSetUpKeySha256(testSetUpWords)
		if err != nil {
			t.Fatal(err)
		}
		begun, core := time.Now(), &testSetUpCore{starterId: "a-sidecar", binds: keySha256}
		source := &sidecarSetUpCoreSource{
			sidecarSetUpHost: &testSetUpHost{}, pollInterval: time.Second, bindTimeout: sidecarSetUpBindWait,
			core: func(ctx context.Context) (sidecarSetUpCore, error) {
				core.start = ""
				if time.Since(begun) < 5*time.Second {
					core.start = SidecarNetworkStartReturn
				}
				return core, nil
			},
		}
		code, err := source.bindCode(ownerCtx, testSetUpWords)
		if passed := time.Since(begun); code != SidecarSetUpCodeOn || err != nil || passed != 5*time.Second {
			t.Fatalf("the code is %q after %s: %v", code, passed, err)
		}
	})
}

// The plan changed after the press to one whose store is this device's own: the ask counts for nothing, and the wait ends
// for the page to say what that store means. One that finds no log before its ask is known goes on.
func TestSidecarSetUpEndsWithAnAskThatCountsNoMore(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		begun, core := time.Now(), &testSetUpCore{}
		source := &sidecarSetUpCoreSource{
			sidecarSetUpHost: &testSetUpHost{}, pollInterval: time.Second,
			core: func(ctx context.Context) (sidecarSetUpCore, error) {
				switch passed := time.Since(begun); {
				case passed < 2*time.Second, 9*time.Second <= passed:
					core.start = SidecarNetworkStartAbsent
				default:
					core.start = SidecarNetworkStartAsked
				}
				return core, nil
			},
		}
		_, err := source.awaitStarted(ownerCtx)
		if passed := time.Since(begun); !errors.Is(err, errSidecarSetUpRefused) || passed != 9*time.Second {
			t.Fatalf("ended after %s: %v", passed, err)
		}
	})
}

// The page sends the person to sign in again. Back from there it reads anew, and they set up.
func TestSidecarSetUpAfterANewSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSetUpSource{mayErr: &sidecarSetUpFailure{id: SidecarSetUpErrorSignIn, err: errors.New("synthetic")}}
		view := openTestSetUpView(t, ownerCtx, source)
		connect.AssertEqual(t, view.shown(), "intro sign_in")
		view.SetUp()
		view.Stop()
		connect.AssertEqual(t, view.shown(), "intro sign_in")
		view.Start()
		connect.AssertEqual(t, view.shown(), "intro sign_in")
		view.Stop()
		source.set(func() { source.may, source.mayErr = true, nil })
		view.Start()
		connect.AssertEqual(t, view.shown(), "intro")
		view.SetUp()
		connect.AssertEqual(t, view.shown(), "words")
		view.Close()
	})
}

// A core that doesn't answer for a while, as ur does while it begins again, ends no wait of a start that was asked for:
// the log and the code come all the same. The page's own Sidecar, once closed, ends each.
func TestSidecarSetUpWaitsThroughACoreThatDoesNotAnswer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		keySha256, err := sidecarSetUpKeySha256(testSetUpWords)
		if err != nil {
			t.Fatal(err)
		}
		core := &testSetUpCore{starterId: "a-sidecar", binds: keySha256}
		failure, failureCount := errSidecarRemoteOffline, 0
		source := &sidecarSetUpCoreSource{
			sidecarSetUpHost: &testSetUpHost{}, pollInterval: time.Second, bindTimeout: 2 * sidecarSetUpBindWait,
			core: func(ctx context.Context) (sidecarSetUpCore, error) {
				if 0 < failureCount {
					failureCount -= 1
					return nil, failure
				}
				return core, nil
			},
		}
		failureCount = 5
		if started, err := source.awaitStarted(ownerCtx); err != nil || started.starterId != "a-sidecar" {
			t.Fatalf("started as %+v, %v", started, err)
		}
		failureCount = 5
		if code, err := source.bindCode(ownerCtx, testSetUpWords); err != nil || code != SidecarSetUpCodeOn {
			t.Fatalf("the code is %q, %v", code, err)
		}
		failureCount = 5
		if code, err := source.awaitCode(ownerCtx, testSetUpWords); err != nil || code != SidecarSetUpCodeOn {
			t.Fatalf("the log says %q of the code, %v", code, err)
		}

		// one that never answers: no code is called on
		failureCount = 1 << 30
		if code, err := source.bindCode(ownerCtx, testSetUpWords); err != nil || code != SidecarSetUpCodeOff {
			t.Fatalf("the code is %q, %v", code, err)
		}
		failure = errSidecarRemoteClosed
		begun := time.Now()
		if _, err := source.awaitStarted(ownerCtx); !errors.Is(err, errSidecarRemoteClosed) || time.Since(begun) != 0 {
			t.Fatalf("closed: %v after %s", err, time.Since(begun))
		}
	})
}
