//go:build !ios_extension && !js

package sdk

// The page that asks before a device is signed out, over a source a test answers for: which question comes when, that
// each yes does only what it was given for, and that a refusal changes nothing.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Safe for concurrent use.
type testSignOutSource struct {
	stateLock sync.Mutex
	left      bool
	now       sidecarSignOutRead
	err       error
	// how long a read and a sign-out take
	wait time.Duration
	// what the sign-outs answer, the last one from then on
	results []*SidecarResult
	calls   []string
	// what the person had been shown at the last sign-out
	shown *sidecarSignOutLosses
	// whether the app may sign out by now
	may bool
}

func (self *testSignOutSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// What was asked of it since the last call.
func (self *testSignOutSource) called() string {
	calls := ""
	self.set(func() { calls, self.calls = strings.Join(self.calls, " "), nil })
	return calls
}

func (self *testSignOutSource) enrolled() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testSignOutSource) read(ctx context.Context) (*sidecarSignOutRead, error) {
	read, wait, err := func() (sidecarSignOutRead, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, "read")
		return self.now, self.wait, self.err
	}()
	if waitErr := sidecarViewWait(ctx, wait); waitErr != nil {
		return nil, waitErr
	}
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (self *testSignOutSource) signOut(ctx context.Context, shown *sidecarSignOutLosses, deleteStorage bool, keepUnreadableStorage bool) (*SidecarResult, error) {
	wait := time.Duration(0)
	self.set(func() {
		self.shown = shown
		self.calls = append(self.calls, fmt.Sprintf("sign_out(%t,%t)", deleteStorage, keepUnreadableStorage))
		wait = self.wait
	})
	if err := sidecarViewWait(ctx, wait); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.results) == 0 {
		return &SidecarResult{Ok: true}, nil
	}
	result := self.results[0]
	if 1 < len(self.results) {
		self.results = self.results[1:]
	}
	return result, nil
}

func (self *testSignOutSource) answered() { self.set(func() { self.may = true }) }

type testSignOutView struct {
	*SidecarSignOutViewController
	t      *testing.T
	source *testSignOutSource
}

func openTestSignOutView(t *testing.T, ownerCtx context.Context, source *testSignOutSource) *testSignOutView {
	source.set(func() { source.may = false })
	view := &testSignOutView{SidecarSignOutViewController: newSidecarSignOutViewController(ownerCtx, source), t: t, source: source}
	view.Start()
	return view
}

// The step the page shows once nothing more happens by itself. The app may sign out from Done on, whichever way led there,
// and not before.
func (self *testSignOutView) step() string {
	sidecarViewSettle()
	stepId, may := self.GetSnapshot().StepId, false
	self.source.set(func() { may = self.source.may })
	connect.AssertEqual(self.t, may, stepId == SidecarSignOutStepDone)
	return stepId
}

func testSignOutRead(stateId string) sidecarSignOutRead {
	return sidecarSignOutRead{unsaved: &sidecarUnsavedSessions{}, storage: &SidecarSignOutStorage{StateId: stateId}, losses: &sidecarSignOutLosses{review: "ab"}}
}

func testSignOutOthers(others ...*SidecarSignOutOther) *SidecarSignOutOtherList {
	list := newSidecarSignOutOtherList()
	list.addAll(others...)
	return list
}

func TestSidecarSignOutAsksForWhatGoes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone)}
		source.now.unsaved = &sidecarUnsavedSessions{sessionCount: 2, unreadCount: 1, changeCount: 3, changesUnread: true}
		source.now.where = &SidecarStorageWhere{Id: SidecarStorageWhereIndexer, HolderName: "nas"}
		inbox := SidecarInboxKeysLoss{KindId: SidecarInboxKindAdmin, RepoId: "a", KeysId: SidecarInboxKeysNobody, Notice: "Nobody else reads it.", Holds: true}
		source.now.losses = &sidecarSignOutLosses{review: "ab", inboxes: sidecarInboxKeysLosses{inbox}}
		view := openTestSignOutView(t, ownerCtx, source)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepNone)
		connect.AssertEqual(t, source.called(), "")
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.UnsavedId, SidecarSignOutUnsavedKnown)
		connect.AssertEqual(t, snapshot.UnsavedSessionCount, 2)
		connect.AssertEqual(t, snapshot.UnreadSessionCount, 1)
		connect.AssertEqual(t, snapshot.UnsavedChangeCount, 3)
		connect.AssertEqual(t, snapshot.ChangesUnread, true)
		connect.AssertEqual(t, snapshot.Where.HolderName, "nas")
		connect.AssertEqual(t, snapshot.LostInboxes.getAll(), []*SidecarInboxKeysLoss{&inbox})
		connect.AssertEqual(t, snapshot.LossesUnread, false)

		// no yes yet, and a yes for the storage or to an older page is none to this
		view.DeleteStorageAndSignOut(snapshot.Version)
		view.LeaveStorageAndSignOut(snapshot.Version)
		view.SignOut(snapshot.Version - 1)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		connect.AssertEqual(t, source.called(), "read")
		view.Cancel()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepNone)

		// what couldn't be checked is never said to be saved
		source.set(func() {
			source.now.unsaved, source.now.lastDevice, source.now.losses = nil, true, &sidecarSignOutLosses{}
		})
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.UnsavedId, SidecarSignOutUnsavedUnknown)
		connect.AssertEqual(t, snapshot.LastDevice, true)
		connect.AssertEqual(t, snapshot.LostInboxes.Len(), 0)
		connect.AssertEqual(t, snapshot.LossesUnread, true)
		source.called()
		view.SignOut(snapshot.Version)
		view.SignOut(snapshot.Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "sign_out(false,false)")
		source.set(func() { connect.AssertEqual(t, source.shown, source.now.losses) })
		view.Cancel()
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "")
		view.Close()
	})
}

func TestSidecarSignOutOfNoNetworkAsksNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{left: true}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "")
		view.Close()
	})
}

// The storage only this device uses goes by a yes of its own, and the tap that said yes to signing out is none.
func TestSidecarSignOutAsksForItsStorageApart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageOwn)}
		source.now.storage.FolderCount, source.now.storage.MailboxCount = 12, 2
		source.now.storage.VaultCount, source.now.storage.ByteCount = 1, 3_400_000_000
		source.now.where = &SidecarStorageWhere{Id: SidecarStorageWhereIsland, HolderThis: true}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		connect.AssertEqual(t, view.GetSnapshot().Where == nil, true)
		view.SignOut(view.GetSnapshot().Version)
		synctest.Wait()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.StepId, SidecarSignOutStepStorage)
		connect.AssertEqual(t, snapshot.FolderCount, 12)
		connect.AssertEqual(t, snapshot.MailboxCount, 2)
		connect.AssertEqual(t, snapshot.VaultCount, 1)
		connect.AssertEqual(t, snapshot.ByteCount, int64(3_400_000_000))
		// the second tap of a double one
		view.DeleteStorageAndSignOut(snapshot.Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepStorage)
		connect.AssertEqual(t, source.called(), "read")
		view.DeleteStorageAndSignOut(snapshot.Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "sign_out(true,false)")
		view.Close()
	})
}

// A removed device whose storage's log names others is asked about only by a page that has the words for it, whose question names
// them and whose word the removal is. Any other page says that others use it, and deletes nothing.
func TestSidecarSignOutOfARemovedDeviceNamesTheOthers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageShared)}
		source.now.storage.Removed, source.now.storage.RemovedByServers = true, true
		source.now.storage.Others = testSignOutOthers(&SidecarSignOutOther{SidecarId: NewId(), Name: "nas", Mine: true}, &SidecarSignOutOther{MemberId: NewId()})
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepShared)
		view.DeleteStorageAndSignOut(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepShared)
		connect.AssertEqual(t, source.called(), "read")

		view.SetShowsRemoved(true)
		view.TryAgain()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		view.SignOut(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepStorage)
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.Removed && snapshot.RemovedByServers, true)
		connect.AssertEqual(t, snapshot.OtherNames.Len(), 1)
		connect.AssertEqual(t, snapshot.OtherNames.Get(0), "nas")
		connect.AssertEqual(t, snapshot.MorePersonCount, 1)
		time.Sleep(sidecarSignOutStorageGuard)
		connect.AssertEqual(t, source.called(), "read")
		view.DeleteStorageAndSignOut(snapshot.Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "sign_out(true,false)")
		view.Close()
	})
}

func TestSidecarSignOutIsRefusedWhileOthersUseTheStorage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		device, person := NewId(), NewId()
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageShared)}
		source.now.storage.Others = testSignOutOthers(
			&SidecarSignOutOther{SidecarId: device, Name: "nas", Mine: true}, &SidecarSignOutOther{SidecarId: device, Name: ""},
			&SidecarSignOutOther{SidecarId: device, Name: "sam-phone"}, &SidecarSignOutOther{MemberId: person},
			&SidecarSignOutOther{SidecarId: device, Name: "studio"}, &SidecarSignOutOther{SidecarId: device, Name: "tablet"},
		)
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepShared)
		snapshot := view.GetSnapshot()
		names := []string{}
		for i := range snapshot.OtherNames.Len() {
			names = append(names, snapshot.OtherNames.Get(i))
		}
		connect.AssertEqual(t, names, []string{"nas", "sam-phone", "studio"})
		connect.AssertEqual(t, snapshot.MoreDeviceCount, 2)
		connect.AssertEqual(t, snapshot.MorePersonCount, 1)
		view.SignOut(snapshot.Version)
		view.DeleteStorageAndSignOut(snapshot.Version)
		view.LeaveStorageAndSignOut(snapshot.Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepShared)
		connect.AssertEqual(t, source.called(), "read")

		source.set(func() { source.now = testSignOutRead(SidecarSignOutStorageUnknown); source.now.storage.Moving = true })
		view.TryAgain()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepMoving)
		view.LeaveStorageAndSignOut(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepMoving)
		// it was moved
		source.set(func() { source.now = testSignOutRead(SidecarSignOutStorageNone) })
		view.TryAgain()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		connect.AssertEqual(t, source.called(), "read read")
		view.Close()
	})
}

func TestSidecarSignOutLeavesAStorageThatCantBeRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		// also for a state this build doesn't know
		source := &testSignOutSource{now: testSignOutRead("something new")}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepUnreadable)
		version := view.GetSnapshot().Version
		view.SignOut(version)
		view.DeleteStorageAndSignOut(version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepUnreadable)
		view.LeaveStorageAndSignOut(version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "read sign_out(false,true)")
		view.Close()
	})
}

func TestSidecarSignOutThatDidntGoThrough(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), err: sidecar.ErrSidecarStoreLocked}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepFailed)
		connect.AssertEqual(t, view.GetSnapshot().ErrorId, SidecarSignOutLocked)
		source.set(func() { source.err = errors.New("anything else") })
		view.TryAgain()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepFailed)
		connect.AssertEqual(t, view.GetSnapshot().ErrorId, SidecarSignOutFailed)
		source.set(func() {
			source.err = nil
			source.results = []*SidecarResult{{Code: SidecarSignOutOffline}, {Code: SidecarSignOutAsksOwn}, {Ok: true, Value: SidecarSignOutErasePending}}
		})
		view.TryAgain()
		view.step()
		view.SignOut(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepFailed)
		connect.AssertEqual(t, view.GetSnapshot().ErrorId, SidecarSignOutOffline)

		// the storage came here meanwhile, so the person is asked anew
		view.TryAgain()
		view.step()
		source.called()
		source.set(func() { source.now = testSignOutRead(SidecarSignOutStorageOwn) })
		view.SignOut(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		connect.AssertEqual(t, source.called(), "sign_out(false,false) read")
		view.SignOut(view.GetSnapshot().Version)
		view.step()
		view.DeleteStorageAndSignOut(view.GetSnapshot().Version)
		// what is left goes at the next start: the person is signed out
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		view.Close()
	})
}

// A page that comes back asks about what is here then, and a sign-out that began ends whether or not anybody looks.
func TestSidecarSignOutOverAPageThatGoesAway(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), wait: 10 * time.Second}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		time.Sleep(time.Second)
		connect.AssertEqual(t, view.GetSnapshot().StepId, SidecarSignOutStepReading)
		view.Cancel()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepNone)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		view.Stop()
		source.set(func() { source.now = testSignOutRead(SidecarSignOutStorageShared) })
		view.Start()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepShared)
		source.set(func() { source.now = testSignOutRead(SidecarSignOutStorageNone) })
		view.TryAgain()
		view.step()
		view.SignOut(view.GetSnapshot().Version)
		time.Sleep(time.Second)
		connect.AssertEqual(t, view.GetSnapshot().StepId, SidecarSignOutStepSigningOut)
		view.Cancel()
		view.Stop()
		sidecarViewSettle()
		view.Start()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		view.Close()
	})
}

// A device that turns out to be in no network, as one whose enrollment was cut off, signs out unasked.
func TestSidecarSignOutOfADeviceThatWasNeverLetIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{err: fmt.Errorf("storage: %w", sidecar.ErrSidecarNoIdentity), results: []*SidecarResult{{Code: SidecarSignOutNotEnrolled}}}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "read sign_out(false,false)")
		view.Close()
	})
}

// While a start over waits for its new device, another try changes nothing: the page can tell that from a failure.
func TestSidecarSignOutWhileAStartOverWaits(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{err: sidecar.ErrSidecarStartOverPending}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepFailed)
		connect.AssertEqual(t, view.GetSnapshot().ErrorId, SidecarSignOutStartOver)
		connect.AssertEqual(t, source.called(), "read")
		view.Close()
	})
}

// A device that can't leave its network now never holds the person in the app, and leaving it asks nothing of it.
func TestSidecarSignOutThatLeavesEverythingHere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		moving := testSignOutRead(SidecarSignOutStorageOwn)
		moving.storage.Moving = true
		for _, source := range []*testSignOutSource{
			{now: testSignOutRead(SidecarSignOutStorageShared)}, {now: moving},
			{err: errSidecarSignOutNotOpen}, {err: sidecar.ErrSidecarStoreLocked}, {err: sidecar.ErrSidecarStartOverPending},
		} {
			view := openTestSignOutView(t, ownerCtx, source)
			view.Ask()
			view.step()
			version := view.GetSnapshot().Version
			view.SignOutAndLeave(version - 1)
			connect.AssertNotEqual(t, view.step(), SidecarSignOutStepDone)
			view.SignOutAndLeave(version)
			connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
			connect.AssertEqual(t, source.called(), "read")
			view.Close()
		}

		// where it can leave, the yes is to that
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), results: []*SidecarResult{{Code: SidecarSignOutOffline}}}
		view := openTestSignOutView(t, ownerCtx, source)
		view.Ask()
		view.step()
		view.SignOutAndLeave(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		view.SignOut(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepFailed)
		view.SignOutAndLeave(view.GetSnapshot().Version)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "read sign_out(false,false)")
		view.Close()
	})
}

// Switching networks and the like ask only where something would be deleted, left here, or can't be told.
func TestSidecarSignOutAsksOnlyWhereSomethingIsLost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		elsewhere := testSignOutRead(SidecarSignOutStorageNone)
		elsewhere.where = &SidecarStorageWhere{Id: SidecarStorageWhereIndexer, HolderName: "nas"}
		for _, now := range []sidecarSignOutRead{testSignOutRead(SidecarSignOutStorageNone), elsewhere} {
			source := &testSignOutSource{now: now}
			view := openTestSignOutView(t, ownerCtx, source)
			view.AskIfAnythingIsLost()
			connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
			connect.AssertEqual(t, source.called(), "read sign_out(false,false)")
			view.Close()
		}

		read := func(change func(read *sidecarSignOutRead)) sidecarSignOutRead {
			now := testSignOutRead(SidecarSignOutStorageNone)
			change(&now)
			return now
		}
		for _, lost := range []struct {
			now    sidecarSignOutRead
			stepId string
		}{
			{now: testSignOutRead(SidecarSignOutStorageOwn), stepId: SidecarSignOutStepAsk},
			{now: testSignOutRead(SidecarSignOutStorageShared), stepId: SidecarSignOutStepShared},
			{now: testSignOutRead(SidecarSignOutStorageUnknown), stepId: SidecarSignOutStepUnreadable},
			{now: testSignOutRead("something new"), stepId: SidecarSignOutStepUnreadable},
			{now: read(func(read *sidecarSignOutRead) { read.storage.Moving = true }), stepId: SidecarSignOutStepMoving},
			{now: read(func(read *sidecarSignOutRead) { read.unsaved.sessionCount = 1 }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) { read.unsaved.unreadCount = 1 }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) { read.unsaved.changeCount = 1 }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) { read.unsaved.changesUnread = true }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) { read.unsaved = nil }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) { read.lastDevice = true }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) { read.losses = &sidecarSignOutLosses{} }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) { read.losses = &sidecarSignOutLosses{review: "ab", waiting: true} }), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) {
				read.losses = &sidecarSignOutLosses{review: "ab", repoIds: []string{"a"}}
			}), stepId: SidecarSignOutStepAsk},
			{now: read(func(read *sidecarSignOutRead) {
				read.losses = &sidecarSignOutLosses{review: "ab", inboxes: sidecarInboxKeysLosses{{}}}
			}), stepId: SidecarSignOutStepAsk},
		} {
			source := &testSignOutSource{now: lost.now}
			view := openTestSignOutView(t, ownerCtx, source)
			view.AskIfAnythingIsLost()
			connect.AssertEqual(t, view.step(), lost.stepId)
			connect.AssertEqual(t, source.called(), "read")
			// a question that is up is answered by the person, also where nothing is lost any more
			source.set(func() { source.now = testSignOutRead(SidecarSignOutStorageNone) })
			view.Stop()
			view.Start()
			connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
			connect.AssertEqual(t, source.called(), "read")
			view.Close()
		}
	})
}

func TestSidecarSignOutAsksWhereItCantTellWhatIsLost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), err: errSidecarSignOutNotOpen}
		view := openTestSignOutView(t, ownerCtx, source)
		view.AskIfAnythingIsLost()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepFailed)
		connect.AssertEqual(t, view.GetSnapshot().ErrorId, SidecarSignOutNotOpen)
		connect.AssertEqual(t, source.called(), "read")
		// it can be told now, and nothing is lost
		source.set(func() { source.err = nil })
		view.TryAgain()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		connect.AssertEqual(t, source.called(), "read sign_out(false,false)")
		view.Close()

		// the storage came here between the look and the sign-out: that is asked, and not tried over and over
		source = &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), results: []*SidecarResult{{Code: SidecarSignOutAsksOwn}}}
		view = openTestSignOutView(t, ownerCtx, source)
		view.AskIfAnythingIsLost()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		connect.AssertEqual(t, source.called(), "read sign_out(false,false) read")
		view.Close()

		// who taps Sign out while it looks is asked
		source = &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), wait: 10 * time.Second}
		view = openTestSignOutView(t, ownerCtx, source)
		view.AskIfAnythingIsLost()
		time.Sleep(100 * time.Millisecond)
		view.Ask()
		time.Sleep(100 * time.Millisecond)
		connect.AssertEqual(t, view.GetSnapshot().StepId, SidecarSignOutStepReading)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepAsk)
		connect.AssertEqual(t, source.called(), "read")
		view.Close()
	})
}

// Whoever loses nothing sees no question come and go, but a sign-out that takes long says that it works.
func TestSidecarSignOutThatLosesNothingIsQuiet(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		type look struct {
			at     time.Duration
			stepId string
		}
		for _, run := range []struct {
			wait  time.Duration
			looks []look
		}{
			{wait: 300 * time.Millisecond, looks: []look{{200 * time.Millisecond, SidecarSignOutStepNone}, {500 * time.Millisecond, SidecarSignOutStepNone}, {800 * time.Millisecond, SidecarSignOutStepDone}}},
			{wait: 900 * time.Millisecond, looks: []look{{950 * time.Millisecond, SidecarSignOutStepNone}, {1100 * time.Millisecond, SidecarSignOutStepSigningOut}, {2 * time.Second, SidecarSignOutStepDone}}},
			{wait: 3 * time.Second, looks: []look{{900 * time.Millisecond, SidecarSignOutStepNone}, {2 * time.Second, SidecarSignOutStepReading}, {4 * time.Second, SidecarSignOutStepSigningOut}, {7 * time.Second, SidecarSignOutStepDone}}},
		} {
			source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), wait: run.wait}
			view := openTestSignOutView(t, ownerCtx, source)
			synctest.Wait()
			view.AskIfAnythingIsLost()
			started := time.Now()
			for _, look := range run.looks {
				time.Sleep(look.at - time.Since(started))
				synctest.Wait()
				connect.AssertEqual(t, view.GetSnapshot().StepId, look.stepId)
			}
			view.Close()
		}

		// a failure that shows stays in sight while it is tried again
		source := &testSignOutSource{now: testSignOutRead(SidecarSignOutStorageNone), err: errSidecarSignOutNotOpen}
		view := openTestSignOutView(t, ownerCtx, source)
		view.AskIfAnythingIsLost()
		connect.AssertEqual(t, view.step(), SidecarSignOutStepFailed)
		source.set(func() { source.err, source.wait = nil, 500*time.Millisecond })
		view.TryAgain()
		synctest.Wait()
		connect.AssertEqual(t, view.GetSnapshot().StepId, SidecarSignOutStepReading)
		connect.AssertEqual(t, view.step(), SidecarSignOutStepDone)
		view.Close()
	})
}
