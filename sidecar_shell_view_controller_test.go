//go:build !ios_extension && !sidecar_page

package sdk

// The shell's controller over a source and a Sidecar that stand in, ported from Android's SidecarAppGateTest with the
// gate, and the badges, areas and bar it adds. Time is the test's own (synctest).

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/urnetwork/connect"
)

// See sidecar_views_test.go: this one is of no page Worker's.
var _ ViewController = (*SidecarShellViewController)(nil)

// A sign-in and the server's answers for it, each given when the test says so.
type testShellSource struct {
	asks chan *testShellAsk

	stateLock sync.Mutex
	id        int64
	// the account of each sign-in, itself where none is named, and the one whose yes is kept
	accounts map[int64]int64
	kept     int64
}

// One read of the availability that is out.
type testShellAsk struct {
	signInId int64
	answer   chan testShellAnswer
}

type testShellAnswer struct {
	available bool
	err       error
}

func newTestShellSource(signInId int64) *testShellSource {
	return &testShellSource{asks: make(chan *testShellAsk, 16), id: signInId}
}

func (self *testShellSource) signInId() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.id
}

func (self *testShellSource) signIn(signInId int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.id = signInId
}

func (self *testShellSource) available(ctx context.Context, signInId int64) (bool, error) {
	ask := &testShellAsk{signInId: signInId, answer: make(chan testShellAnswer, 1)}
	self.asks <- ask
	select {
	case answer := <-ask.answer:
		return answer.available, answer.err
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (self *testShellSource) account(signInId int64) int64 {
	if account, ok := self.accounts[signInId]; ok {
		return account
	}
	return signInId
}

func (self *testShellSource) remembered(signInId int64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.kept != 0 && self.kept == self.account(signInId)
}

func (self *testShellSource) remember(signInId int64, available bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.kept = 0
	if available {
		self.kept = self.account(signInId)
	}
}

// The read that is out, answered.
func (self *testShellSource) answer(t *testing.T, available bool, err error) {
	t.Helper()
	synctest.Wait()
	select {
	case ask := <-self.asks:
		ask.answer <- testShellAnswer{available: available, err: err}
	default:
		t.Fatal("the availability was not asked for")
	}
	synctest.Wait()
}

// None is out.
func (self *testShellSource) quiet(t *testing.T) {
	t.Helper()
	synctest.Wait()
	select {
	case <-self.asks:
		t.Fatal("the availability was asked for")
	default:
	}
}

// Runs test over a controller that has not started, and closes it.
func testShell(t *testing.T, signInId int64, test func(t *testing.T, vc *SidecarShellViewController, source *testShellSource)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		source := newTestShellSource(signInId)
		vc := newSidecarShellViewController(ctx, source, defaultSidecarShellSettings())
		defer func() {
			vc.Close()
			synctest.Wait()
		}()
		test(t, vc, source)
	})
}

func testShellOpens(t *testing.T, vc *SidecarShellViewController, open bool) {
	t.Helper()
	synctest.Wait()
	connect.AssertEqual(t, vc.GetSnapshot().Open, open)
	connect.AssertEqual(t, vc.IsOpen(), open)
}

func TestSidecarShellClosedAtFirst(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		testShellOpens(t, vc, false)
		vc.SetBuild(true, false)
		vc.Start()
		testShellOpens(t, vc, false)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Tabs.Len(), 4)
		connect.AssertEqual(t, snapshot.Titled, false)
		connect.AssertEqual(t, snapshot.AccountRows.Len(), 0)
		connect.AssertEqual(t, snapshot.SettingsRows.Len(), 0)
		connect.AssertEqual(t, snapshot.Bar.KindId, "none")
	})
}

func TestSidecarShellAvailabilityOpensForItsSignInAlone(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.Start()
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)
		connect.AssertEqual(t, vc.GetSnapshot().Tabs.Len(), 5)

		// asked for again, the tabs stay while the answer is out
		vc.RefreshAvailability()
		testShellOpens(t, vc, true)
		source.answer(t, false, nil)
		testShellOpens(t, vc, false)
		vc.RefreshAvailability()
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)

		// another sign-in, on the same network or not, starts closed: the host sees it at once
		source.signIn(2)
		connect.AssertEqual(t, vc.IsOpen(), false)
		vc.RefreshAvailability()
		testShellOpens(t, vc, false)
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)

		// signed out: closed, and nothing is asked
		source.signIn(0)
		vc.RefreshAvailability()
		testShellOpens(t, vc, false)
		source.quiet(t)
	})
}

func TestSidecarShellDropsAnAnswerForAnEarlierSignIn(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.Start()
		synctest.Wait()
		source.signIn(0)
		source.answer(t, true, nil)
		testShellOpens(t, vc, false)

		// replaced while the read was out, and asked for again: the first answer is dropped
		source.signIn(2)
		vc.RefreshAvailability()
		synctest.Wait()
		source.signIn(3)
		vc.RefreshAvailability()
		source.answer(t, true, nil)
		testShellOpens(t, vc, false)
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)
	})
}

// An app says each sign-in, device and foreground it hears of, which come together as it starts.
func TestSidecarShellAsksOnceAtATime(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.Start()
		for range 4 {
			vc.RefreshAvailability()
		}
		source.answer(t, true, nil)
		source.quiet(t)
		testShellOpens(t, vc, true)
		vc.RefreshAvailability()
		source.answer(t, true, nil)
		source.quiet(t)
	})
}

var errTestShellRead = errors.New("read failed")

// The tabs stay while the server can't be reached; only an answer of no hides them.
func TestSidecarShellAFailedReadKeepsTheLastAnswer(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.Start()
		source.answer(t, false, errTestShellRead)
		testShellOpens(t, vc, false)
		vc.RefreshAvailability()
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)
		vc.RefreshAvailability()
		source.answer(t, false, errTestShellRead)
		testShellOpens(t, vc, true)
		vc.RefreshAvailability()
		source.answer(t, false, nil)
		testShellOpens(t, vc, false)
		vc.RefreshAvailability()
		source.answer(t, false, errTestShellRead)
		testShellOpens(t, vc, false)
	})
}

// After a yes the app starts open, offline too, from the first snapshot.
func TestSidecarShellRemembersTheLastYes(t *testing.T) {
	restarted := func(t *testing.T, signInId int64, kept int64, test func(vc *SidecarShellViewController, source *testShellSource)) {
		t.Helper()
		synctest.Test(t, func(t *testing.T) {
			source := newTestShellSource(signInId)
			source.accounts = map[int64]int64{1: 7, 2: 7, 3: 8}
			source.kept = kept
			vc := newSidecarShellViewController(t.Context(), source, defaultSidecarShellSettings())
			defer func() {
				vc.Close()
				synctest.Wait()
			}()
			test(vc, source)
		})
	}

	restarted(t, 1, 7, func(vc *SidecarShellViewController, source *testShellSource) {
		connect.AssertEqual(t, vc.GetSnapshot().Open, true)
		vc.SetBuild(false, false)
		vc.Start()
		source.answer(t, false, errTestShellRead)
		testShellOpens(t, vc, true)
		connect.AssertEqual(t, vc.GetSnapshot().Tabs.Len(), 5)

		// a no hides them at once, and is what the next start goes by
		vc.RefreshAvailability()
		source.answer(t, false, nil)
		testShellOpens(t, vc, false)
		connect.AssertEqual(t, source.remembered(1), false)

		vc.RefreshAvailability()
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)
		connect.AssertEqual(t, source.remembered(1), true)

		// another account starts closed, and its no is its own
		source.signIn(3)
		vc.RefreshAvailability()
		source.answer(t, false, errTestShellRead)
		testShellOpens(t, vc, false)

		// signed out: closed, with nothing asked
		source.signIn(0)
		vc.RefreshAvailability()
		testShellOpens(t, vc, false)
		source.quiet(t)
	})
	// a credential that is restored after the shell opened
	restarted(t, 0, 7, func(vc *SidecarShellViewController, source *testShellSource) {
		vc.Start()
		testShellOpens(t, vc, false)
		source.signIn(2)
		vc.RefreshAvailability()
		testShellOpens(t, vc, true)
		source.answer(t, false, errTestShellRead)
		testShellOpens(t, vc, true)
	})
	// nothing is kept, or another account's
	for _, kept := range []int64{0, 8} {
		restarted(t, 1, kept, func(vc *SidecarShellViewController, source *testShellSource) {
			vc.Start()
			source.answer(t, false, errTestShellRead)
			testShellOpens(t, vc, false)
		})
	}
	// a test channel remembers its member until the app reads that the account is none
	restarted(t, 1, 7, func(vc *SidecarShellViewController, source *testShellSource) {
		vc.SetBuild(false, true)
		vc.Start()
		source.answer(t, false, errTestShellRead)
		testShellOpens(t, vc, true)
		vc.SetBeta(SidecarShellBetaNone, 1)
		testShellOpens(t, vc, false)
		connect.AssertEqual(t, source.remembered(1), false)
	})
}

// A link to one of the sidecar's screens waits for the answer of its sign-in, not for a yes.
func TestSidecarShellSettles(t *testing.T) {
	settles := func(t *testing.T, vc *SidecarShellViewController, settled bool) {
		t.Helper()
		synctest.Wait()
		connect.AssertEqual(t, vc.IsSettled(), settled)
	}
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		heard := 0
		defer vc.listen(func() { heard += 1 }).Close()
		vc.Start()
		settles(t, vc, false)
		// a no and a failed read settle it as well, and the page hears of it though the shell stays closed
		source.answer(t, false, errTestShellRead)
		settles(t, vc, true)
		connect.AssertEqual(t, heard, 1)
		testShellOpens(t, vc, false)
		vc.RefreshAvailability()
		settles(t, vc, true)
		source.answer(t, true, nil)
		settles(t, vc, true)

		// the next sign-in's answer is its own, and one that was remembered is there at once
		source.signIn(2)
		// at once, before the controller is told
		connect.AssertEqual(t, vc.IsSettled(), false)
		vc.RefreshAvailability()
		settles(t, vc, false)
		source.answer(t, false, nil)
		settles(t, vc, true)
		source.remember(3, true)
		source.signIn(3)
		vc.RefreshAvailability()
		settles(t, vc, true)
		testShellOpens(t, vc, true)
		source.answer(t, true, nil)

		// signed out, no sign-in is there to be answered for
		source.signIn(0)
		connect.AssertEqual(t, vc.IsSettled(), false)
		vc.RefreshAvailability()
		settles(t, vc, false)
	})
	// a test channel does not ask for an account that is no member
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.SetBuild(false, true)
		vc.Start()
		settles(t, vc, false)
		vc.SetBeta(SidecarShellBetaOffered, 1)
		settles(t, vc, true)
		source.quiet(t)
	})
}

func TestSidecarShellDeveloperSwitch(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		// a release build ignores the kept position
		vc.SetDeveloperShell(true)
		testShellOpens(t, vc, false)
		vc.SetBuild(true, false)
		testShellOpens(t, vc, true)
		// the network's answer and the switch are independent
		source.answer(t, false, nil)
		testShellOpens(t, vc, true)
		vc.RefreshAvailability()
		source.answer(t, true, nil)
		vc.SetDeveloperShell(false)
		testShellOpens(t, vc, true)
		vc.SetDeveloperShell(true)
		// the switch opens the shell signed out, whose screens say to sign in
		source.signIn(0)
		vc.RefreshAvailability()
		testShellOpens(t, vc, true)
		vc.SetDeveloperShell(false)
		testShellOpens(t, vc, false)
	})
}

func TestSidecarShellEarlyAccess(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.SetBuild(true, true)
		vc.SetDeveloperShell(true)
		vc.Start()
		vc.RefreshAvailability()
		// the switch opens nothing in a test channel, and the availability is not asked for before an admission
		source.quiet(t)
		testShellOpens(t, vc, false)

		signInId := vc.GetSignInId()
		vc.SetBeta(SidecarShellBetaOffered, signInId)
		testShellOpens(t, vc, false)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.Titled, true)
		connect.AssertEqual(t, snapshot.Tabs.Get(1).ScreenId, SidecarShellScreenBurnerExplainer)
		connect.AssertEqual(t, snapshot.AccountRows.Len(), 1)

		// a member still waits for the server, and Burner and Bot explain
		vc.SetBeta(SidecarShellBetaMember, signInId)
		testShellOpens(t, vc, false)
		connect.AssertEqual(t, vc.GetSnapshot().Tabs.Get(1).ScreenId, SidecarShellScreenBurnerExplainer)
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)

		// each read of the admission asks the server again, and the tabs stay while that is out
		vc.SetBeta(SidecarShellBetaMember, signInId)
		testShellOpens(t, vc, true)
		source.answer(t, false, nil)
		testShellOpens(t, vc, false)
		connect.AssertEqual(t, vc.GetSnapshot().Tabs.Get(1).ScreenId, SidecarShellScreenBurnerExplainer)
		vc.RefreshAvailability()
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)

		// an admission read for the sign-in before opens nothing for the next
		source.signIn(2)
		connect.AssertEqual(t, vc.IsOpen(), false)
		vc.SetBeta(SidecarShellBetaMember, signInId)
		vc.RefreshAvailability()
		source.quiet(t)
		testShellOpens(t, vc, false)
		vc.SetBeta(SidecarShellBetaMember, vc.GetSignInId())
		source.answer(t, true, nil)
		testShellOpens(t, vc, true)

		// one who left, and is admitted again, is asked for again
		vc.SetBeta(SidecarShellBetaNone, vc.GetSignInId())
		testShellOpens(t, vc, false)
		vc.SetBeta(SidecarShellBetaMember, vc.GetSignInId())
		testShellOpens(t, vc, false)
		source.answer(t, false, errors.New("no answer"))
		testShellOpens(t, vc, false)
		// signed out names no one
		source.signIn(0)
		vc.SetBeta(SidecarShellBetaMember, 0)
		testShellOpens(t, vc, false)
	})
}

func TestSidecarShellAnOrdinaryBuildIgnoresEarlyAccess(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.SetBeta(SidecarShellBetaMember, 1)
		source.quiet(t)
		testShellOpens(t, vc, false)
	})
}

// A Sidecar that answers what the test sets, and tells what the test says.
type testShellOwner struct {
	unreadAnswer sidecarShellUnread
	areaAnswer   []SidecarShellArea
	areaErr      error
	barAnswer    sidecarShellBarState
	barKnown     bool
	syncAnswer   SidecarShellSync
	// the storage's join page is to open by itself
	joinOpensAnswer bool
	warningId       string

	changed sidecarShellChanged
	// what the icons' source is heard by
	working     sidecarShellWorkingChanged
	workingSubs int
	subs        int
	reads       int
	// the unread read waits for this, when it is set
	hold chan struct{}

	updateAnswer bool
	limitAnswer  *SidecarLimitText
	updateErr    error
}

func (self *testShellOwner) listen(changed sidecarShellChanged) []Sub {
	self.changed = changed
	self.subs += 1
	return []Sub{newSub(func() { self.subs -= 1 })}
}

func (self *testShellOwner) listenWorking(changed sidecarShellWorkingChanged) Sub {
	self.working = changed
	self.workingSubs += 1
	return newSub(func() { self.workingSubs -= 1 })
}

func (self *testShellOwner) unread(ctx context.Context) (sidecarShellUnread, error) {
	self.reads += 1
	unread := self.unreadAnswer
	if self.hold != nil {
		select {
		case <-self.hold:
		case <-ctx.Done():
		}
	}
	return unread, nil
}

func (self *testShellOwner) areas(ctx context.Context) ([]SidecarShellArea, error) {
	return self.areaAnswer, self.areaErr
}

func (self *testShellOwner) bar(ctx context.Context) (sidecarShellBarState, bool) {
	return self.barAnswer, self.barKnown
}

func (self *testShellOwner) sync(ctx context.Context) (SidecarShellSync, bool) {
	return self.syncAnswer, self.syncAnswer != (SidecarShellSync{})
}

func (self *testShellOwner) joinOpens() bool {
	return self.joinOpensAnswer
}

func (self *testShellOwner) warning() string {
	return self.warningId
}

func (self *testShellOwner) standing(ctx context.Context) (sidecarShellStanding, error) {
	return sidecarShellStanding{updateRequired: self.updateAnswer, deviceLimit: self.limitAnswer}, self.updateErr
}

func testShellCount(count int64) sidecarShellCount {
	return sidecarShellCount{known: true, count: count}
}

// The badge of the tab, 0 for none.
func testShellBadge(snapshot *SidecarShellSnapshot, tabId string) int64 {
	for _, tab := range snapshot.Tabs.getAll() {
		if tab.Id == tabId && tab.HasBadge {
			return tab.BadgeCount
		}
	}
	return 0
}

func TestSidecarShellShowsTheAttachedSidecar(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		owner := &testShellOwner{
			unreadAnswer: sidecarShellUnread{burner: testShellCount(12), support: testShellCount(2)},
			areaAnswer: []SidecarShellArea{
				{Id: "burner", StateId: SidecarShellAreaOpen},
				{Id: "team", StateId: SidecarShellAreaOff, ReasonId: "not_admitted"},
				{Id: "bridge", StateId: SidecarShellAreaNotBuilt, ReasonId: "not_built"},
			},
			barAnswer:  sidecarShellBarState{kindId: "skipped", repoCount: 1, skippedRepoNames: []string{"notes"}, destinationName: "nas"},
			barKnown:   true,
			syncAnswer: SidecarShellSync{StateId: SidecarShellSyncWaiting, HolderName: "nas", QueuedCount: 12},
			warningId:  SidecarShellWarningOnlyDevice,
		}
		vc.Start()
		vc.attach(owner)
		synctest.Wait()
		// attached before the gate opened, nothing of it shows
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, testShellBadge(snapshot, "support"), int64(0))
		connect.AssertEqual(t, snapshot.Areas.Len(), 0)
		connect.AssertEqual(t, snapshot.Bar.KindId, "none")
		connect.AssertEqual(t, *snapshot.Sync, SidecarShellSync{StateId: SidecarShellSyncNone})
		connect.AssertEqual(t, snapshot.WarningId, SidecarShellWarningNone)

		source.answer(t, true, nil)
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, testShellBadge(snapshot, "burner"), int64(12))
		connect.AssertEqual(t, testShellBadge(snapshot, "support"), int64(2))
		connect.AssertEqual(t, testShellBadge(snapshot, "bot"), int64(0))
		connect.AssertEqual(t, snapshot.Areas.Len(), 3)
		rows := snapshot.AccountRows.getAll()
		team := rows[slices.IndexFunc(rows, func(row *SidecarShellRow) bool { return row.Id == SidecarShellRowTeam })]
		connect.AssertEqual(t, *team, SidecarShellRow{Id: "team", Enabled: true, ReasonId: "not_admitted"})
		bridge := rows[slices.IndexFunc(rows, func(row *SidecarShellRow) bool { return row.Id == SidecarShellRowBridge })]
		connect.AssertEqual(t, *bridge, SidecarShellRow{Id: "bridge", Enabled: false, ReasonId: "not_built"})
		// an area no one answered is not off
		storage := rows[slices.IndexFunc(rows, func(row *SidecarShellRow) bool { return row.Id == SidecarShellRowStorage })]
		connect.AssertEqual(t, *storage, SidecarShellRow{Id: "storage", Enabled: true})
		connect.AssertEqual(t, snapshot.Bar.ActionId, SidecarShellBarActionReview)
		connect.AssertEqual(t, snapshot.Bar.ScreenId, SidecarShellScreenStorageMove)
		connect.AssertEqual(t, snapshot.Bar.SkippedRepoNames.getAll(), []string{"notes"})
		connect.AssertEqual(t, *snapshot.Sync, owner.syncAnswer)
		connect.AssertEqual(t, snapshot.WarningId, SidecarShellWarningOnlyDevice)

		// a change is told, and shows
		owner.changed.unread(sidecarShellUnread{burner: testShellCount(0), support: testShellCount(120)})
		owner.changed.areas(nil)
		owner.barAnswer = sidecarShellBarState{kindId: "moving", byteCount: 10, movedByteCount: 4}
		owner.changed.bar()
		owner.syncAnswer = SidecarShellSync{StateId: SidecarShellSyncNone, FullHolderName: "nas", FullHere: true}
		connect.AssertEqual(t, snapshot.OpensStorageJoin, false)
		owner.joinOpensAnswer = true
		owner.changed.sync()
		owner.warningId = SidecarShellWarningOnlyStore
		owner.changed.warning()
		synctest.Wait()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, *snapshot.Sync, owner.syncAnswer)
		connect.AssertEqual(t, testShellBadge(snapshot, "burner"), int64(0))
		connect.AssertEqual(t, testShellBadge(snapshot, "support"), int64(99))
		connect.AssertEqual(t, snapshot.Areas.Len(), 0)
		connect.AssertEqual(t, snapshot.Bar.MovedByteCount, int64(4))
		connect.AssertEqual(t, snapshot.WarningId, SidecarShellWarningOnlyStore)
		connect.AssertEqual(t, snapshot.OpensStorageJoin, true)

		// no answer keeps the bar's last
		owner.barKnown = false
		owner.changed.bar()
		synctest.Wait()
		connect.AssertEqual(t, vc.GetSnapshot().Bar.KindId, "moving")

		// taken back: nothing of it is left, and what it still tells is not heard
		tells := owner.changed
		vc.attach(nil)
		synctest.Wait()
		connect.AssertEqual(t, owner.subs, 0)
		tells.unread(sidecarShellUnread{support: testShellCount(5)})
		tells.bar()
		tells.sync()
		tells.warning()
		synctest.Wait()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, snapshot.OpensStorageJoin, false)
		connect.AssertEqual(t, snapshot.Sync.StateId, SidecarShellSyncNone)
		connect.AssertEqual(t, testShellBadge(snapshot, "support"), int64(0))
		connect.AssertEqual(t, snapshot.Bar.KindId, "none")
		connect.AssertEqual(t, snapshot.WarningId, SidecarShellWarningNone)
	})
}

// The line that asks for a newer version comes with the Sidecar's word, stays while the word can't be read, and goes
// with it.
func TestSidecarShellSaysThatTheNetworkNeedsANewerVersion(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		owner := &testShellOwner{updateAnswer: true}
		vc.Start()
		vc.attach(owner)
		synctest.Wait()
		if vc.GetSnapshot().UpdateRequired {
			t.Error("a shell that isn't open asks for an update")
		}
		source.answer(t, true, nil)
		if !vc.GetSnapshot().UpdateRequired {
			t.Error("the shell doesn't ask for an update")
		}
		owner.updateAnswer, owner.updateErr = false, errors.New("no answer")
		owner.changed.update()
		synctest.Wait()
		if !vc.GetSnapshot().UpdateRequired {
			t.Error("a read that failed took the line away")
		}
		owner.updateErr = nil
		owner.changed.update()
		synctest.Wait()
		if vc.GetSnapshot().UpdateRequired {
			t.Error("the line stays after the update")
		}
		owner.updateAnswer = true
		owner.changed.update()
		synctest.Wait()
		tells := owner.changed
		vc.attach(nil)
		tells.update()
		synctest.Wait()
		if vc.GetSnapshot().UpdateRequired {
			t.Error("the line stays with no Sidecar")
		}
	})
}

// The line that says the limit of connected devices comes and goes with the Sidecar's word, and only over an open shell.
func TestSidecarShellSaysThatTheDeviceLimitHoldsItOff(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		limit := &SidecarLimitText{FactKey: "limit_fact_devices", HelpKey: "limit_help_disconnect", Used: 4, Limit: 4}
		owner := &testShellOwner{limitAnswer: limit}
		vc.Start()
		vc.attach(owner)
		synctest.Wait()
		if vc.GetSnapshot().DeviceLimit != nil {
			t.Error("a shell that isn't open says a limit")
		}
		source.answer(t, true, nil)
		if snapshot := vc.GetSnapshot(); snapshot.DeviceLimit == nil || *snapshot.DeviceLimit != *limit || snapshot.UpdateRequired {
			t.Errorf("the shell says %+v", snapshot.DeviceLimit)
		}
		owner.limitAnswer = nil
		owner.changed.update()
		synctest.Wait()
		if vc.GetSnapshot().DeviceLimit != nil {
			t.Error("the line stays once the device is connected")
		}
	})
}

func TestSidecarShellAChangeReplacesAReadStillOut(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		owner := &testShellOwner{unreadAnswer: sidecarShellUnread{support: testShellCount(1)}, hold: make(chan struct{})}
		vc.Start()
		source.answer(t, true, nil)
		vc.attach(owner)
		synctest.Wait()
		owner.changed.unread(sidecarShellUnread{support: testShellCount(2)})
		synctest.Wait()
		close(owner.hold)
		synctest.Wait()
		connect.AssertEqual(t, testShellBadge(vc.GetSnapshot(), "support"), int64(2))
	})
}

func TestSidecarShellFollowsOnlyWhileStarted(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		first, second := &testShellOwner{}, &testShellOwner{}
		vc.attach(first)
		synctest.Wait()
		connect.AssertEqual(t, first.subs, 0)
		vc.Start()
		synctest.Wait()
		connect.AssertEqual(t, first.subs, 1)
		vc.attach(second)
		synctest.Wait()
		connect.AssertEqual(t, first.subs, 0)
		connect.AssertEqual(t, second.subs, 1)
		vc.Stop()
		synctest.Wait()
		connect.AssertEqual(t, second.subs, 0)
		vc.Start()
		synctest.Wait()
		connect.AssertEqual(t, second.subs, 1)
		vc.Close()
		synctest.Wait()
		connect.AssertEqual(t, second.subs, 0)
	})
}

func TestSidecarShellAsksForTheTabs(t *testing.T) {
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		connect.AssertEqual(t, vc.TabAfterGateChange("bot"), "connect")
		connect.AssertEqual(t, vc.Land("support").TabId, "connect")
		connect.AssertEqual(t, vc.LandSurvey().TabId, SidecarShellTabSupport)
		connect.AssertEqual(t, vc.LandSurvey().ScreenIds.Len(), 0)
		vc.Start()
		source.answer(t, true, nil)
		connect.AssertEqual(t, vc.TabAfterGateChange("bot"), "bot")
		connect.AssertEqual(t, vc.TabTap("connect", "connect", true), SidecarShellTapFoldDrawer)
		connect.AssertEqual(t, vc.TabForScreen("bot"), "bot")
		landing := vc.Land("needs_you")
		connect.AssertEqual(t, landing.TabId, "bot")
		connect.AssertEqual(t, landing.Once, true)
		connect.AssertEqual(t, landing.ScreenIds.getAll(), []string{"needs_you"})
		connect.AssertEqual(t, landing.ItemId, "")
		connect.AssertEqual(t, vc.Land("program:01890a5d-ac96-774b-bcce-b302099a8057").ItemId, "01890a5d-ac96-774b-bcce-b302099a8057")
		connect.AssertEqual(t, vc.LandSurvey().ScreenIds.getAll(), []string{"settings", "survey"})
	})
}
