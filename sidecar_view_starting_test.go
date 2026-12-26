//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_view_starting_test.go -- what a screen shows while the device still starts, over
// a start that the tests move: it loads, reads again the moment the device is further, and
// shows a failure where the start is held up or the device stands. In every leg, since a
// page starts anew with each load.

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A device's start as its core tells it (withSidecarStart).
type testDeviceStart struct {
	stateLock sync.Mutex
	stage     string
	changed   chan struct{}
}

func newTestDeviceStart(stage string) *testDeviceStart {
	return &testDeviceStart{stage: stage, changed: make(chan struct{})}
}

func (self *testDeviceStart) now() (string, chan struct{}) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stage, self.changed
}

// Moves it on, and tells so.
func (self *testDeviceStart) set(stage string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.stage = stage
	close(self.changed)
	self.changed = make(chan struct{})
}

// ctx, for the controllers of this device.
func (self *testDeviceStart) in(ctx context.Context) context.Context {
	return context.WithValue(ctx, sidecarViewCoreStartKey{}, func() *sidecarViewCoreStart {
		begun, changed := self.now()
		return &sidecarViewCoreStart{changed: changed, of: func(error) string {
			if begun == sidecarStartNone {
				return sidecarStartNone
			}
			if now, _ := self.now(); now == sidecarStartWaits {
				return sidecarStartWaits
			}
			return sidecarStartRuns
		}}
	})
}

// Burner's mailbox on a device that starts: the book comes with parts that could not be
// read, as mail that isn't bound answers it.
type testStartingMail struct {
	*testMailHome
	partErr error
}

func (self *testStartingMail) readBook(ctx context.Context) (*sidecarDeskBook, error) {
	book, err := self.testMailHome.readBook(ctx)
	self.lock.Lock()
	defer self.lock.Unlock()
	if err != nil || self.partErr == nil {
		return book, err
	}
	told := sidecarMailPartError(ctx, self.partErr)
	unread := *book
	unread.unavailable = map[string]string{}
	for _, part := range []string{sidecarDeskPartAddresses, sidecarDeskPartGroups, sidecarDeskPartCategories} {
		unread.unavailable[part] = sidecarMailCodeOf(told)
	}
	return &unread, nil
}

// The mail is bound from now on.
func (self *testStartingMail) bind() {
	self.do(func() { self.partErr, self.bookErr, self.statusErr = nil, nil, nil })
}

type testStartingHome struct {
	*SidecarBurnerHomeViewController
	app *sidecarTestApp[SidecarBurnerHomeSnapshot]
	// each failure any snapshot showed
	failures []string
}

func (self *testStartingHome) BurnerHomeChanged() {
	self.app.changed()
}

func newTestStartingHome(t *testing.T, ownerCtx context.Context, box *testStartingMail) *testStartingHome {
	desk := newSidecarMailDesk(ownerCtx, box, defaultSidecarMailDeskSettings())
	self := &testStartingHome{
		SidecarBurnerHomeViewController: newSidecarBurnerHomeViewController(ownerCtx, box, desk, defaultSidecarBurnerHomeSettings()),
	}
	self.app = &sidecarTestApp[SidecarBurnerHomeSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarBurnerHomeSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarBurnerHomeSnapshot) {
			if snapshot.Read.State == SidecarReadFailed {
				self.failures = append(self.failures, "read "+snapshot.Read.ErrorId)
			}
			for _, id := range []string{snapshot.InboxesErrorId, snapshot.GroupsErrorId, snapshot.CategoriesErrorId, snapshot.LoginsErrorId} {
				if id != "" {
					self.failures = append(self.failures, "list "+id)
				}
			}
		},
	}
	self.AddListener(self)
	return self
}

// What the home shows shortly from now, sooner than any of its timers.
func (self *testStartingHome) soon() *SidecarBurnerHomeSnapshot {
	time.Sleep(500 * time.Millisecond)
	synctest.Wait()
	return self.app.read()
}

// Burner after a set-up, an unlock or a reload: mail is not bound yet, which is no failure,
// whether the book or its parts or the status can't be read. The lists come the moment the
// mail is bound.
func TestBurnerHomeLoadsUntilTheMailIsBound(t *testing.T) {
	for name, unbind := range map[string]func(box *testStartingMail){
		"the lists": func(box *testStartingMail) { box.partErr = sidecar.ErrMailUnbound },
		"the book": func(box *testStartingMail) {
			box.bookErr, box.statusErr = sidecar.ErrMailUnbound, sidecar.ErrMailUnbound
		},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			start := newTestDeviceStart(sidecarStartRuns)
			box := &testStartingMail{testMailHome: newTestMailHome(4)}
			unbind(box)
			home := newTestStartingHome(t, start.in(ownerCtx), box)
			defer home.Close()
			home.Start()
			for range 40 {
				if now := home.soon(); now.Read.State != SidecarReadLoading {
					t.Fatalf("%s: while the device starts the home reads %+v", name, now.Read)
				}
			}
			box.bind()
			start.set(sidecarStartNone)
			if now := home.soon(); now.Read.State != SidecarReadContent || now.Body != SidecarBurnerHomeMail || now.InboxCount == 0 {
				t.Errorf("%s: with its mail bound the home reads %+v, body %s, %d inboxes", name, now.Read, now.Body, now.InboxCount)
			}
			if len(home.failures) != 0 {
				t.Errorf("%s: the home showed %q", name, home.failures)
			}
		})
	}
}

// A device whose start is held up shows so at once, with Retry, and is read again by itself
// the moment it stands.
func TestBurnerHomeShowsAStartThatIsHeldUp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		start := newTestDeviceStart(sidecarStartWaits)
		box := &testStartingMail{testMailHome: newTestMailHome(4)}
		box.bookErr = sidecar.ErrMailUnbound
		home := newTestStartingHome(t, start.in(ownerCtx), box)
		defer home.Close()
		home.Start()
		if now := home.soon(); now.Read.State != SidecarReadFailed || !now.Read.CanRetry {
			t.Fatalf("a device that can't start reads %+v", now.Read)
		}
		box.bind()
		start.set(sidecarStartNone)
		if now := home.soon(); now.Read.State != SidecarReadContent {
			t.Errorf("once it stands the home reads %+v", now.Read)
		}
	})
}

// On a device that stands a failure is one at once, a list's too.
func TestBurnerHomeShowsARealFailure(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		ownerCtx = newTestDeviceStart(sidecarStartNone).in(ownerCtx)
		gone := errors.New("the disk is gone")
		lists := &testStartingMail{testMailHome: newTestMailHome(4), partErr: gone}
		home := newTestStartingHome(t, ownerCtx, lists)
		defer home.Close()
		home.Start()
		if now := home.soon(); now.InboxesErrorId == "" || now.GroupsErrorId == "" || now.CategoriesErrorId == "" {
			t.Errorf("lists that can't be read show %q", home.failures)
		}
		book := &testStartingMail{testMailHome: newTestMailHome(4)}
		book.bookErr = gone
		other := newTestStartingHome(t, ownerCtx, book)
		defer other.Close()
		other.Start()
		if now := other.soon(); now.Read.State != SidecarReadFailed || !now.Read.CanRetry {
			t.Errorf("a book that can't be read is %+v", now.Read)
		}
	})
}

// A read that fails while the device starts is made again each second where nothing tells
// earlier, as with a daemon, and ends with the page. One that was asked for meanwhile takes
// its place.
func TestSidecarViewReadsAgainWhileTheDeviceStarts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		start := newTestDeviceStart(sidecarStartRuns)
		var reader *sidecarReader[sidecarTestState, int]
		view := newSidecarTestView(start.in(ownerCtx), sidecarViewHooks[sidecarTestState]{start: func() { reader.ask(false) }})
		reads, failing := 0, true
		reader = &sidecarReader[sidecarTestState, int]{
			view:   view,
			readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
			read: func(ctx context.Context) (int, error) {
				reads += 1
				if failing {
					return 0, sidecar.ErrMailUnbound
				}
				return reads, nil
			},
			set: func(state *sidecarTestState, answer int) bool {
				state.count = answer
				return false
			},
		}
		stateOf := func() string {
			synctest.Wait()
			return view.current().read.snapshot().State
		}
		view.Start()
		time.Sleep(4*time.Second + time.Millisecond)
		if state := stateOf(); state != SidecarReadLoading || reads != 5 {
			t.Fatalf("after 4 s it is %s, read %d times", state, reads)
		}
		start.set(sidecarStartRuns)
		if state := stateOf(); state != SidecarReadLoading || reads != 6 {
			t.Fatalf("as the start got on it is %s, read %d times", state, reads)
		}
		// the person asks too, and there is one read out, not two
		view.do(func() { reader.ask(true) })
		time.Sleep(3 * time.Second)
		if state := stateOf(); state != SidecarReadLoading || reads != 10 {
			t.Fatalf("after a Retry it is %s, read %d times", state, reads)
		}
		// held up, it says so, and is tried now and then
		start.set(sidecarStartWaits)
		if state := stateOf(); state != SidecarReadFailed || reads != 11 {
			t.Fatalf("held up it is %s, read %d times", state, reads)
		}
		time.Sleep(sidecarViewStartWaitsInterval)
		if state := stateOf(); state != SidecarReadFailed || reads != 12 {
			t.Fatalf("held up for a while it is %s, read %d times", state, reads)
		}
		failing = false
		start.set(sidecarStartNone)
		if state := stateOf(); state != SidecarReadContent || view.current().count != 13 {
			t.Fatalf("once it stands it is %s, read %d times", state, reads)
		}
		// a device that stands reads no more by itself
		sidecarViewSettle()
		if reads != 13 {
			t.Errorf("read %d times on a device that stands", reads)
		}

		// a page that closes leaves no read behind
		start.set(sidecarStartRuns)
		failing = true
		view.do(func() { reader.ask(true) })
		synctest.Wait()
		view.Close()
		synctest.Wait()
		last := reads
		sidecarViewSettle()
		if reads != last {
			t.Errorf("read %d times after its close", reads-last)
		}
	})
}

// What a person asked to see at that moment, as a password, is read once, and never shown by
// itself later. What a screen asks for once is held while the device starts, and is its own
// to ask again where the start is held up.
func TestSidecarViewReadsWhatThePersonAskedToSeeOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		start := newTestDeviceStart(sidecarStartRuns)
		view := newSidecarTestView(start.in(ownerCtx), sidecarViewHooks[sidecarTestState]{})
		defer view.Close()
		var once, held sidecarViewAsks
		onceReads, onceEnds, heldReads, heldEnds := 0, 0, 0, 0
		view.do(func() {
			sidecarViewAskOnce(view, &once, func(ctx context.Context) (int, error) {
				onceReads += 1
				return 0, sidecar.ErrRecordVaultNotReady
			}, func(int, error) { onceEnds += 1 })
			sidecarViewAsk(view, &held, func(ctx context.Context) (int, error) {
				heldReads += 1
				return 0, sidecar.ErrRecordVaultNotReady
			}, func(int, error) { heldEnds += 1 })
		})
		time.Sleep(2*time.Second + time.Millisecond)
		synctest.Wait()
		if onceReads != 1 || onceEnds != 1 || heldReads != 3 || heldEnds != 0 {
			t.Fatalf("while the device starts: read %d and %d times, told %d and %d times", onceReads, heldReads, onceEnds, heldEnds)
		}
		start.set(sidecarStartWaits)
		sidecarViewSettle()
		start.set(sidecarStartNone)
		sidecarViewSettle()
		if onceReads != 1 || onceEnds != 1 || heldReads != 4 || heldEnds != 1 {
			t.Fatalf("once it stands: read %d and %d times, told %d and %d times", onceReads, heldReads, onceEnds, heldEnds)
		}
	})
}

// What a daemon's refusal says of its start is what counts, also where a source makes another
// error of it, and an answer that no start changes stays one.
func TestSidecarViewTellsAStartFromAnAnswer(t *testing.T) {
	refusal := func(start string) error {
		return &sidecarControlError{Code: sidecarControlCodeFailedPrecondition, Message: "mail: not bound", Start: start}
	}
	for _, vector := range []struct {
		errs []error
		want string
	}{
		{[]error{nil}, sidecarStartNone},
		{[]error{refusal(sidecarStartNone)}, sidecarStartNone},
		{[]error{refusal(sidecarStartRuns)}, sidecarStartRuns},
		{[]error{refusal(sidecarStartWaits)}, sidecarStartWaits},
		{[]error{refusal(sidecarStartWaits), refusal(sidecarStartRuns)}, sidecarStartRuns},
		{[]error{refusal(sidecarStartRuns), errors.New("another part")}, sidecarStartRuns},
	} {
		remote := newSidecarViewStart(t.Context())
		for _, err := range vector.errs {
			remote.note(err)
		}
		connect.AssertEqual(t, vector.want, remote.state())
	}

	ctx := newTestDeviceStart(sidecarStartRuns).in(t.Context())
	for _, err := range []error{
		&connect.HttpStatusError{StatusCode: 403}, &sidecarReadError{state: SidecarReadLocked},
		&sidecarReadError{offline: true},
	} {
		local := newSidecarViewStart(ctx)
		local.note(err)
		if local.state() != sidecarStartNone {
			t.Errorf("%v is told as %q", err, local.state())
		}
	}
}

// What a screen listens to and can't yet is listened to once the device started, and read
// then, since what came before was not heard.
func TestSidecarListensOnceTheDeviceStarted(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		told := []string{}
		listening := func(start *testDeviceStart, name string) Sub {
			return sidecarListenStarted(start.in(ownerCtx), func() (Sub, error) {
				if now, _ := start.now(); now != sidecarStartNone {
					return nil, sidecar.ErrAgentsUnavailable
				}
				told = append(told, name+" listens")
				return newSub(func() { told = append(told, name+" ends") }), nil
			}, func() { told = append(told, name+" changed") })
		}
		require := func(step string, want ...string) {
			t.Helper()
			synctest.Wait()
			if !slices.Equal(told, want) {
				t.Fatalf("%s: %q", step, told)
			}
			told = []string{}
		}
		listening(newTestDeviceStart(sidecarStartNone), "standing").Close()
		require("a device that stands", "standing listens", "standing ends")

		start := newTestDeviceStart(sidecarStartWaits)
		sub := listening(start, "late")
		start.set(sidecarStartRuns)
		require("a device that starts")
		start.set(sidecarStartNone)
		require("once it stands", "late listens", "late changed")
		sub.Close()
		require("closed", "late ends")

		start = newTestDeviceStart(sidecarStartRuns)
		sub = listening(start, "gone")
		sub.Close()
		start.set(sidecarStartNone)
		sidecarViewSettle()
		require("closed before it stood")
	})
}

// The agents of a device that starts, which tell nothing until it stands.
type testStartingFeed struct {
	sidecarAgentsFeedSource
	start *testDeviceStart
	began int
}

func (self *testStartingFeed) follow(ctx context.Context, began func(), heard func(message sidecarFeedMessage), changed func()) error {
	if now, _ := self.start.now(); now != sidecarStartNone {
		return sidecar.ErrAgentsUnavailable
	}
	self.began += 1
	began()
	<-ctx.Done()
	return ctx.Err()
}

func (self *testStartingFeed) agents(ctx context.Context) (*sidecarFeedAgents, error) {
	return &sidecarFeedAgents{personName: "me"}, nil
}

func (self *testStartingFeed) threads(ctx context.Context) ([]sidecarFeedThread, error) {
	return nil, nil
}

type testStartingMember struct{}

func (self testStartingMember) current() bool {
	return true
}

// The feed of the agents says that it stopped telling only where it told before.
func TestAgentsFeedIsNotCalledEndedWhileTheDeviceStarts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		start := newTestDeviceStart(sidecarStartRuns)
		source := &testStartingFeed{start: start}
		feed := newSidecarAgentsFeedViewController(start.in(ownerCtx), source, testStartingMember{}, defaultSidecarAgentsFeedSettings())
		defer feed.Close()
		feed.Start()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if feed.GetSnapshot().LiveEnded {
			t.Error("a feed that never began has ended")
		}
		start.set(sidecarStartNone)
		synctest.Wait()
		if source.began != 1 {
			t.Errorf("began %d times once the device stands", source.began)
		}
	})
}
