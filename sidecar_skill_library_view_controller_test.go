//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The skills and the report of a device, and what the controller asked of them.
// Safe for concurrent use.
type testSkillLibrarySource struct {
	stateLock sync.Mutex
	left      bool
	read      sidecarSkillLibraryRead
	readErr   error
	report    sidecarMissingCommandsRead
	reportErr error
	readCount int
	// how long a read and an act take, and what an act answers
	delay    time.Duration
	actDelay time.Duration
	actErr   error
	acts     []string
	// a download that is out, which a deletion ends
	download context.CancelFunc
}

func newTestSkillLibrarySource() *testSkillLibrarySource {
	return &testSkillLibrarySource{
		read: sidecarSkillLibraryRead{
			on: true, ownNames: []string{"deploy", "review"},
			library: sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryHere, skillCount: 1200, madeAtMillis: 1000, byteCount: 70000000},
		},
	}
}

func (self *testSkillLibrarySource) change(change func(source *testSkillLibrarySource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testSkillLibrarySource) asked() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.acts)
}

func (self *testSkillLibrarySource) reads() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.readCount
}

func (self *testSkillLibrarySource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testSkillLibrarySource) skills(ctx context.Context) (*sidecarSkillLibraryRead, error) {
	read, delay, err := func() (sidecarSkillLibraryRead, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.readCount += 1
		return self.read, self.delay, self.readErr
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	if err != nil {
		return nil, err
	}
	return &read, nil
}

func (self *testSkillLibrarySource) missing(ctx context.Context) (*sidecarMissingCommandsRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.reportErr != nil {
		return nil, self.reportErr
	}
	report := self.report
	return &report, nil
}

// Notes what was asked, and does it with did where it goes well.
func (self *testSkillLibrarySource) act(ctx context.Context, act string, did func(source *testSkillLibrarySource)) error {
	delay, err := func() (time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.acts = append(self.acts, act)
		return self.actDelay, self.actErr
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return waitErr
	}
	if err == nil {
		self.change(did)
	}
	return err
}

func testSwitchWord(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (self *testSkillLibrarySource) setLibraryOn(ctx context.Context, on bool) error {
	return self.act(ctx, "library "+testSwitchWord(on), func(source *testSkillLibrarySource) {
		source.read.on = on
		if on && source.read.library.stateId == SidecarSkillLibraryDeleted {
			source.read.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing}
		}
	})
}

func (self *testSkillLibrarySource) setKept(ctx context.Context, kept bool) error {
	if kept {
		return self.act(ctx, "keep", func(source *testSkillLibrarySource) {
			source.read.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing}
		})
	}
	return self.act(ctx, "delete", func(source *testSkillLibrarySource) {
		if source.download != nil {
			source.download()
		}
		source.read.on, source.read.library = false, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryDeleted}
	})
}

func (self *testSkillLibrarySource) update(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	self.change(func(source *testSkillLibrarySource) { source.download = cancel })
	return self.act(ctx, "update", func(source *testSkillLibrarySource) {
		source.read.library = newTestSkillLibrarySource().read.library
	})
}

func (self *testSkillLibrarySource) removeOwn(ctx context.Context, name string) error {
	return self.act(ctx, "remove "+name, func(source *testSkillLibrarySource) {
		source.read.ownNames = slices.DeleteFunc(slices.Clone(source.read.ownNames), func(own string) bool { return own == name })
	})
}

func (self *testSkillLibrarySource) setMissingOn(ctx context.Context, on bool) error {
	return self.act(ctx, "report "+testSwitchWord(on), func(source *testSkillLibrarySource) {
		if source.report.on = on; !on {
			source.report.waiting = nil
		}
	})
}

// An app that shows the page.
type testSkillLibraryApp struct {
	*sidecarTestApp[SidecarSkillLibrarySnapshot]
	vc *SidecarSkillLibraryViewController
}

// Opens the page on source and shows it.
func newTestSkillLibraryApp(t *testing.T, ownerCtx context.Context, source *testSkillLibrarySource) *testSkillLibraryApp {
	t.Helper()
	vc := newSidecarSkillLibraryViewController(ownerCtx, source, defaultSidecarViewSettings(), defaultSidecarSkillLibrarySettings())
	self := &testSkillLibraryApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarSkillLibrarySnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarSkillLibrarySnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	vc.Start()
	return self
}

func (self *testSkillLibraryApp) SkillLibraryChanged() {
	self.changed()
}

func (self *testSkillLibraryApp) settle() *SidecarSkillLibrarySnapshot {
	self.t.Helper()
	return settleTestGoApp(self.sidecarTestApp)
}

// The snapshot a moment after an act, which is out still.
func (self *testSkillLibraryApp) soon() *SidecarSkillLibrarySnapshot {
	time.Sleep(100 * time.Millisecond)
	return self.vc.GetSnapshot()
}

func testOwnSkillNames(snapshot *SidecarSkillLibrarySnapshot) []string {
	names := []string{}
	for _, skill := range snapshot.OwnSkills.getAll() {
		names = append(names, skill.Name)
	}
	return names
}

func TestSkillLibraryShowsWhatIsHere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.delay = time.Second
		source.read.ownNames = []string{"deploy", "re\nview\u202e"}
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.soon()
		connect.AssertEqual(t, SidecarReadLoading, snapshot.Read.State)
		connect.AssertEqual(t, "", snapshot.LibraryStateId)
		connect.AssertEqual(t, false, snapshot.CanSetLibraryOn || snapshot.CanDelete || snapshot.CanBringBack || snapshot.CanUpdate)

		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, SidecarSkillLibraryHere, snapshot.LibraryStateId)
		connect.AssertEqual(t, true, snapshot.LibraryOn && snapshot.CanSetLibraryOn && snapshot.CanDelete)
		connect.AssertEqual(t, false, snapshot.CanBringBack || snapshot.CanUpdate)
		connect.AssertEqual(t, 1200, snapshot.SkillCount)
		connect.AssertEqual(t, int64(1000), snapshot.MadeAtMillis)
		connect.AssertEqual(t, int64(70000000), snapshot.ByteCount)
		connect.AssertEqual(t, []string{"deploy", "re view"}, testOwnSkillNames(snapshot))
		connect.AssertEqual(t, "re\nview\u202e", snapshot.OwnSkills.Get(1).Key)
		// one that is here is not read over and over
		connect.AssertEqual(t, 1, source.reads())
	})
}

func TestSkillLibraryIsReadUntilItIsHere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		here := source.read.library
		source.read.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing}
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSkillLibraryComing, snapshot.LibraryStateId)
		// the person has nothing to do for it, and may set the switch before
		connect.AssertEqual(t, false, snapshot.CanUpdate)
		connect.AssertEqual(t, true, snapshot.CanSetLibraryOn)

		// one read that fails doesn't end it
		source.change(func(source *testSkillLibrarySource) { source.readErr = errors.New("busy") })
		connect.AssertEqual(t, SidecarStaleRefreshFailed, app.settle().Read.Stale)
		source.change(func(source *testSkillLibrarySource) { source.readErr, source.read.library = nil, here })
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarSkillLibraryHere, snapshot.LibraryStateId)
		connect.AssertEqual(t, SidecarStaleNone, snapshot.Read.Stale)
		readCount := source.reads()
		app.settle()
		connect.AssertEqual(t, readCount, source.reads())
	})
}

// Nothing is read while the page is away, and all of it when it comes back.
func TestSkillLibraryRestsWhileThePageIsAway(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.read.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing}
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		app.vc.Stop()
		app.vc.Refresh()
		readCount := source.reads()
		app.settle()
		connect.AssertEqual(t, readCount, source.reads())
		connect.AssertEqual(t, false, app.vc.GetSnapshot().Read.Refreshing)

		source.change(func(source *testSkillLibrarySource) {
			source.read = newTestSkillLibrarySource().read
			source.report.on = true
		})
		app.vc.Start()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSkillLibraryHere, snapshot.LibraryStateId)
		connect.AssertEqual(t, true, snapshot.ReportOn)
	})
}

// A switch shows at once what the person set last, whatever a read of before says.
func TestSkillLibrarySwitchShowsAtOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		source.change(func(source *testSkillLibrarySource) {
			source.actDelay, source.delay = time.Second, 1500*time.Millisecond
		})
		app.vc.Refresh()
		app.vc.SetLibraryOn(false)
		connect.AssertEqual(t, false, app.soon().LibraryOn)
		for range 40 {
			connect.AssertEqual(t, false, app.soon().LibraryOn)
		}
		connect.AssertEqual(t, false, app.settle().LibraryOn)
		// what it is set to already is no change
		app.vc.SetLibraryOn(false)
		app.settle()
		connect.AssertEqual(t, []string{"library off"}, source.asked())

		app.vc.SetLibraryOn(true)
		app.vc.SetLibraryOn(false)
		app.vc.SetLibraryOn(true)
		for range 60 {
			connect.AssertEqual(t, true, app.soon().LibraryOn)
		}
		connect.AssertEqual(t, true, app.settle().LibraryOn)
		connect.AssertEqual(t, []string{"library off", "library on", "library off", "library on"}, source.asked())
	})
}

func TestSkillLibrarySwitchGoesBackWhenItWasNotSaved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.actErr = errors.New("the disk\nis full")
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		app.vc.SetLibraryOn(false)
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.LibraryOn)
		connect.AssertEqual(t, SidecarSkillLibraryActSetOn, snapshot.ErrorActId)
		connect.AssertEqual(t, SidecarSkillLibraryErrorFailed, snapshot.ErrorId)
		connect.AssertEqual(t, "the disk is full", snapshot.ErrorText)
		app.vc.ClearError()
		connect.AssertEqual(t, "", app.settle().ErrorActId)

		source.change(func(source *testSkillLibrarySource) { source.actErr = errSidecarRemoteOffline })
		app.vc.SetReportOn(true)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.ReportOn)
		connect.AssertEqual(t, SidecarSkillLibraryActSetReport, snapshot.ErrorActId)
		connect.AssertEqual(t, SidecarStaleOffline, snapshot.ErrorId)
		connect.AssertEqual(t, "", snapshot.ErrorText)
		// the next act that goes well says nothing of it
		source.change(func(source *testSkillLibrarySource) { source.actErr = nil })
		app.vc.SetReportOn(true)
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.ReportOn)
		connect.AssertEqual(t, "", snapshot.ErrorId)
	})
}

func TestSkillLibraryIsDeletedAndBroughtBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.actDelay = time.Second
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		app.vc.DeleteLibrary()
		app.vc.DeleteLibrary()
		snapshot := app.soon()
		connect.AssertEqual(t, true, snapshot.Deleting)
		connect.AssertEqual(t, false, snapshot.CanDelete || snapshot.CanSetLibraryOn)
		// what goes is there until it is gone
		connect.AssertEqual(t, SidecarSkillLibraryHere, snapshot.LibraryStateId)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.Deleting)
		connect.AssertEqual(t, SidecarSkillLibraryDeleted, snapshot.LibraryStateId)
		connect.AssertEqual(t, int64(0), snapshot.ByteCount)
		connect.AssertEqual(t, true, snapshot.CanBringBack)
		connect.AssertEqual(t, false, snapshot.CanDelete || snapshot.CanUpdate || snapshot.LibraryOn)
		// the person's own stay
		connect.AssertEqual(t, []string{"deploy", "review"}, testOwnSkillNames(snapshot))

		app.vc.BringLibraryBack()
		app.vc.BringLibraryBack()
		connect.AssertEqual(t, true, app.soon().BringingBack)
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarSkillLibraryComing, snapshot.LibraryStateId)
		connect.AssertEqual(t, false, snapshot.BringingBack || snapshot.CanBringBack)
		connect.AssertEqual(t, []string{"delete", "keep"}, source.asked())
		source.change(func(source *testSkillLibrarySource) { source.read = newTestSkillLibrarySource().read })
		connect.AssertEqual(t, SidecarSkillLibraryHere, app.settle().LibraryStateId)
	})
}

// On a device where nobody wanted it yet, the switch is off and turning it on brings the library.
func TestSkillLibraryComesOnceItIsTurnedOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.read.on, source.read.library = false, sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryDeleted}
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, false, snapshot.LibraryOn)
		connect.AssertEqual(t, true, snapshot.CanSetLibraryOn && snapshot.CanBringBack)
		app.vc.SetLibraryOn(true)
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.LibraryOn)
		connect.AssertEqual(t, SidecarSkillLibraryComing, snapshot.LibraryStateId)
	})
}

func TestSkillLibraryStaysWhenItWasNotDeleted(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.actErr = &sidecarReadError{id: SidecarSkillLibraryErrorNotAllowed}
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		app.vc.DeleteLibrary()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSkillLibraryHere, snapshot.LibraryStateId)
		connect.AssertEqual(t, SidecarSkillLibraryActDelete, snapshot.ErrorActId)
		connect.AssertEqual(t, SidecarSkillLibraryErrorNotAllowed, snapshot.ErrorId)
		connect.AssertEqual(t, true, snapshot.CanDelete)
	})
}

// One that waits for Wi-Fi, or whose download failed, comes at the person's word.
func TestSkillLibraryThatIsHeldUpIsFetched(t *testing.T) {
	for _, held := range []sidecarSkillLibraryHeld{
		{stateId: SidecarSkillLibraryWaiting}, {stateId: SidecarSkillLibraryComing, problemText: "it isn't out now"},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestSkillLibrarySource()
			source.read.library = held
			source.actErr = errSidecarRemoteOffline
			app := newTestSkillLibraryApp(t, ownerCtx, source)
			defer app.vc.Close()
			snapshot := app.settle()
			connect.AssertEqual(t, held.stateId, snapshot.LibraryStateId)
			connect.AssertEqual(t, held.problemText, snapshot.ProblemText)
			connect.AssertEqual(t, true, snapshot.CanUpdate)
			app.vc.UpdateLibrary()
			snapshot = app.settle()
			connect.AssertEqual(t, SidecarSkillLibraryActUpdate, snapshot.ErrorActId)
			connect.AssertEqual(t, SidecarStaleOffline, snapshot.ErrorId)
			connect.AssertEqual(t, true, snapshot.CanUpdate)

			source.change(func(source *testSkillLibrarySource) { source.actErr, source.actDelay = nil, 10*time.Minute })
			app.vc.UpdateLibrary()
			app.vc.UpdateLibrary()
			snapshot = app.settle()
			connect.AssertEqual(t, true, snapshot.Updating)
			connect.AssertEqual(t, false, snapshot.CanUpdate)
			// the switch waits for no download, nor does the download for the page
			source.change(func(source *testSkillLibrarySource) { source.actDelay = 0 })
			app.vc.SetLibraryOn(false)
			connect.AssertEqual(t, false, app.settle().LibraryOn)
			app.vc.Stop()
			time.Sleep(10 * time.Minute)
			app.vc.Start()
			snapshot = app.settle()
			connect.AssertEqual(t, false, snapshot.Updating)
			connect.AssertEqual(t, SidecarSkillLibraryHere, snapshot.LibraryStateId)
			connect.AssertEqual(t, []string{"update", "update", "library off"}, source.asked())
		})
	}
}

// A download that the person ends by deleting the library did not go wrong.
func TestSkillLibraryDeletionEndsADownload(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.read.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryWaiting}
		source.actDelay = 10 * time.Minute
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		app.vc.UpdateLibrary()
		app.settle()
		source.change(func(source *testSkillLibrarySource) { source.actDelay = 0 })
		app.vc.DeleteLibrary()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarSkillLibraryDeleted, snapshot.LibraryStateId)
		connect.AssertEqual(t, false, snapshot.Updating || snapshot.Deleting)
		connect.AssertEqual(t, "", snapshot.ErrorActId)
	})
}

func TestOwnSkillsAreRemoved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.actDelay = time.Second
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		app.vc.RemoveOwnSkill("deploy")
		app.vc.RemoveOwnSkill("deploy")
		app.vc.RemoveOwnSkill("nothing")
		snapshot := app.soon()
		connect.AssertEqual(t, true, snapshot.OwnSkills.Get(0).Removing)
		connect.AssertEqual(t, false, snapshot.OwnSkills.Get(1).Removing)
		snapshot = app.settle()
		connect.AssertEqual(t, []string{"review"}, testOwnSkillNames(snapshot))
		connect.AssertEqual(t, []string{"remove deploy"}, source.asked())

		source.change(func(source *testSkillLibrarySource) { source.actErr = errors.New("no") })
		app.vc.RemoveOwnSkill("review")
		snapshot = app.settle()
		connect.AssertEqual(t, []string{"review"}, testOwnSkillNames(snapshot))
		connect.AssertEqual(t, false, snapshot.OwnSkills.Get(0).Removing)
		connect.AssertEqual(t, SidecarSkillLibraryActRemoveSkill, snapshot.ErrorActId)
		connect.AssertEqual(t, "review", snapshot.ErrorKey)
	})
}

// The person's own skills can't be read for a while: their part alone says so, keeps
// what it had, and is read again by itself.
func TestOwnSkillsThatCannotBeReadLeaveTheRest(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.read.ownNames, source.read.ownProblemText = nil, "the storage is locked"
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.soon()
		connect.AssertEqual(t, "the storage is locked", snapshot.OwnProblemText)
		connect.AssertEqual(t, 0, snapshot.OwnSkills.Len())
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, SidecarStaleNone, snapshot.Read.Stale)
		connect.AssertEqual(t, SidecarSkillLibraryHere, snapshot.LibraryStateId)
		connect.AssertEqual(t, true, snapshot.LibraryOn && snapshot.CanSetLibraryOn && snapshot.CanDelete)

		source.change(func(source *testSkillLibrarySource) { source.read = newTestSkillLibrarySource().read })
		snapshot = app.settle()
		connect.AssertEqual(t, "", snapshot.OwnProblemText)
		connect.AssertEqual(t, []string{"deploy", "review"}, testOwnSkillNames(snapshot))
		readCount := source.reads()
		app.settle()
		connect.AssertEqual(t, readCount, source.reads())

		source.change(func(source *testSkillLibrarySource) {
			source.read.ownNames, source.read.ownProblemText = nil, "the storage is moving"
		})
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, "the storage is moving", snapshot.OwnProblemText)
		connect.AssertEqual(t, []string{"deploy", "review"}, testOwnSkillNames(snapshot))
	})
}

func TestMissingCommandsAreShownWordForWord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		report := func(sentAtMillis int64, name string, count int, otherCount int) *SidecarMissingCommandsReport {
			report := &SidecarMissingCommandsReport{SentAtMillis: sentAtMillis, Commands: NewSidecarMissingCommandList(), OtherCount: otherCount}
			report.Commands.Add(&SidecarMissingCommand{Name: name, Count: count})
			return report
		}
		source.report = sidecarMissingCommandsRead{
			on: true, waiting: report(0, "parallel", 3, 0), sent: []*SidecarMissingCommandsReport{report(2000, "gawk", 2, 1), report(1000, "rsync", 1, 0)},
		}
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, true, snapshot.ReportOn && snapshot.CanSetReportOn)
		connect.AssertEqual(t, SidecarMissingCommand{Name: "parallel", Count: 3}, *snapshot.ReportWaiting.Commands.Get(0))
		connect.AssertEqual(t, 2, snapshot.ReportsSent.Len())
		connect.AssertEqual(t, int64(2000), snapshot.ReportsSent.Get(0).SentAtMillis)
		connect.AssertEqual(t, 1, snapshot.ReportsSent.Get(0).OtherCount)

		// off drops what waits, and what was sent stays to be read
		app.vc.SetReportOn(false)
		snapshot = app.settle()
		connect.AssertEqual(t, false, snapshot.ReportOn)
		connect.AssertEqual(t, true, snapshot.ReportWaiting == nil)
		connect.AssertEqual(t, 2, snapshot.ReportsSent.Len())
	})
}

// One of the two that can't be read leaves the other as it is.
func TestSkillLibraryPartsFailApart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.reportErr = errSidecarViewUpdateRequired()
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.ReportRead.State)
		connect.AssertEqual(t, SidecarViewUpdateRequired, snapshot.ReportRead.ErrorId)
		connect.AssertEqual(t, false, snapshot.CanSetReportOn)
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		app.vc.SetReportOn(true)

		source.change(func(source *testSkillLibrarySource) { source.readErr, source.reportErr = errSidecarViewNotBuilt(), nil })
		app.vc.Refresh()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarReadUnavailable, snapshot.Read.State)
		connect.AssertEqual(t, "", snapshot.LibraryStateId)
		connect.AssertEqual(t, 0, snapshot.OwnSkills.Len())
		connect.AssertEqual(t, SidecarReadContent, snapshot.ReportRead.State)
		app.vc.DeleteLibrary()
		app.settle()
		connect.AssertEqual(t, 0, len(source.asked()))
	})
}

// ur.io's page keeps no library, and shows the person's own skills all the same.
func TestSkillLibraryOfADeviceThatKeepsNone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		source.read.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryNone}
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		snapshot := app.settle()
		connect.AssertEqual(t, SidecarReadContent, snapshot.Read.State)
		connect.AssertEqual(t, SidecarSkillLibraryNone, snapshot.LibraryStateId)
		connect.AssertEqual(t, false, snapshot.CanSetLibraryOn || snapshot.CanDelete || snapshot.CanBringBack || snapshot.CanUpdate)
		connect.AssertEqual(t, []string{"deploy", "review"}, testOwnSkillNames(snapshot))
		connect.AssertEqual(t, true, snapshot.CanSetReportOn)
	})
}

// Another member's page is empty at once, and does nothing.
func TestSkillLibraryIsClearedWhenTheMemberLeaves(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestSkillLibrarySource()
		app := newTestSkillLibraryApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.settle()
		source.change(func(source *testSkillLibrarySource) { source.left = true })
		snapshot := app.vc.GetSnapshot()
		connect.AssertEqual(t, SidecarReadNotAllowed, snapshot.Read.State)
		connect.AssertEqual(t, SidecarReadNotAllowed, snapshot.ReportRead.State)
		connect.AssertEqual(t, 0, snapshot.OwnSkills.Len())
		app.vc.RemoveOwnSkill("deploy")
		app.vc.SetReportOn(true)
		app.settle()
		connect.AssertEqual(t, 0, len(source.asked()))
	})
}
