//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Moving storage over moves that stand in.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testMoveSource struct {
	stateLock sync.Mutex
	changed   func()
	value     *sidecarMovesReading
	err       error
	// what a refresh meets
	refreshErr error
	acts       []string
	result     *SidecarResult
	actErr     error
	// what the act leaves
	then func()
	// what a look finds
	offer           *SidecarMigration
	lookErr         error
	lookCount       int
	lookDirectionId string
}

func (self *testMoveSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testMoveSource) show(migrations ...*SidecarMigration) {
	var changed func()
	self.set(func() {
		self.value = &sidecarMovesReading{migrations: migrations, holderName: "nas", holderReachable: true}
		changed = self.changed
	})
	changed()
}

func (self *testMoveSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
	changed()
}

func (self *testMoveSource) reading() (reading *sidecarMovesReading, err error) {
	self.set(func() { reading, err = self.value, self.err })
	return
}

func (self *testMoveSource) refresh(ctx context.Context) error {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.refreshErr
}

func (self *testMoveSource) act(ctx context.Context, act string) (result *SidecarResult, err error) {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	self.set(func() {
		self.acts = append(self.acts, act)
		result, err = self.result, self.actErr
		if self.then != nil {
			self.then()
		}
	})
	return
}

func (self *testMoveSource) start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error) {
	return self.act(ctx, strings.TrimSpace("start "+placeKey))
}

func (self *testMoveSource) answer(ctx context.Context, clash *SidecarMigrationClash, choiceId string) (*SidecarResult, error) {
	return self.act(ctx, "answer "+clash.Name+" "+choiceId)
}

func (self *testMoveSource) pause(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, "pause")
}

func (self *testMoveSource) resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, "resume")
}

func (self *testMoveSource) cancel(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, "cancel")
}

func (self *testMoveSource) look(ctx context.Context, directionId string) (look *SidecarMigration, err error) {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	self.set(func() {
		self.lookCount += 1
		self.lookDirectionId = directionId
		look, err = self.offer, self.lookErr
	})
	return
}

func (self *testMoveSource) useMobileData(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, "mobile data")
}

func (self *testMoveSource) goOnWithout(ctx context.Context, migration *SidecarMigration, leave []*Id) (*SidecarResult, error) {
	act := "go on without " + migration.DriverName
	for _, repoId := range leave {
		act += " leave " + repoId.String()
	}
	return self.act(ctx, act)
}

func (self *testMoveSource) answerRemovedDevice(ctx context.Context, migration *SidecarMigration, remove bool) (*SidecarResult, error) {
	if remove {
		return self.act(ctx, "remove "+migration.WaitsForName)
	}
	return self.act(ctx, "keep "+migration.WaitsForName)
}

func (self *testMoveSource) approveSecond(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, "approve second")
}

func (self *testMoveSource) pauseSession(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error) {
	return self.act(ctx, "pause "+migration.WaitsForName)
}

// A move of sam-phone's island to nas, with what change makes of it.
func testMigration(state string, change func(migration *SidecarMigration)) *SidecarMigration {
	migration := &SidecarMigration{
		MigrationId: NewId(), Reason: "designated", State: state, Driver: true,
		Source: SidecarStorageStoreIsland, SourceName: "sam-phone",
		Destination: SidecarStorageStoreNetwork, DestinationId: NewId(), DestinationName: "nas",
		Choices: NewSidecarDeviceList(), Repos: NewSidecarMigrationRepoList(), Clashes: NewSidecarMigrationClashList(), Readmit: NewSidecarDeviceList(),
		RoomByteCount: -1,
	}
	if change != nil {
		change(migration)
	}
	return migration
}

// The same move later, with what change makes of it.
func testMigrationLater(migration *SidecarMigration, change func(migration *SidecarMigration)) *SidecarMigration {
	later := *migration
	later.Repos = NewSidecarMigrationRepoList()
	for _, repo := range migration.Repos.getAll() {
		next := *repo
		later.Repos.Add(&next)
	}
	later.Clashes = NewSidecarMigrationClashList()
	for _, clash := range migration.Clashes.getAll() {
		next := *clash
		later.Clashes.Add(&next)
	}
	change(&later)
	return &later
}

func testMoveRepo(name string, step string, byteCount int64) *SidecarMigrationRepo {
	return &SidecarMigrationRepo{RepoId: NewId(), Name: name, Kind: "REPO_KIND_GENERAL", Step: step, Admin: true, ByteCount: byteCount, ObjectCount: 1, Finished: step == "freed" || step == "skipped"}
}

func testMoveClash(repo *SidecarMigrationRepo, order int32, choiceIds ...string) *SidecarMigrationClash {
	clash := &SidecarMigrationClash{
		ClashId: NewId(), Detected: true, Reason: "name", RepoId: repo.RepoId, Name: repo.Name, Kind: repo.Kind, Choices: NewStringList(),
		KeepBothName: repo.Name + " (sam-phone)", Order: order, Open: true,
	}
	clash.Choices.addAll(choiceIds...)
	return clash
}

type testMovePage struct {
	*SidecarStorageMoveViewController
	source *testMoveSource
	member *testShownMember
	app    *sidecarTestApp[SidecarStorageMoveSnapshot]
	rows   sidecarTestHolder[SidecarStorageMoveRepoRow]
}

func (self *testMovePage) StorageMoveViewChanged() {
	self.app.changed()
}

func (self *testMovePage) settled() *SidecarStorageMoveSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

func testMovePageShown(t *testing.T, test func(t *testing.T, page *testMovePage), migrations ...*SidecarMigration) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testMovePage{
			source: &testMoveSource{
				value:  &sidecarMovesReading{migrations: migrations, holderName: "nas", holderReachable: true},
				result: &SidecarResult{Ok: true},
			},
			member: &testShownMember{},
		}
		page.SidecarStorageMoveViewController = newSidecarStorageMoveViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		page.app = &sidecarTestApp[SidecarStorageMoveSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarStorageMoveSnapshot) int64 { return snapshot.Version },
			apply: func(snapshot *SidecarStorageMoveSnapshot) {
				page.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			},
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func TestSidecarStorageMoveSteps(t *testing.T) {
	open := testMoveClash(testMoveRepo("notes", "", 1), 1, SidecarMigrationSkip)
	review := testMoveClash(testMoveRepo("settings", "review", 1), 1)
	review.Open, review.Review = true, true
	with := func(clash *SidecarMigrationClash) func(migration *SidecarMigration) {
		return func(migration *SidecarMigration) { migration.Clashes.Add(clash) }
	}
	for name, test := range map[string]struct {
		state  string
		change func(migration *SidecarMigration)
		stepId string
	}{
		"nothing listed yet":      {"pending", nil, SidecarStorageMoveStepNew},
		"an act of it runs":       {"pending", func(migration *SidecarMigration) { migration.Running = true }, SidecarStorageMoveStepMoving},
		"what moves needs a look": {"paused", func(migration *SidecarMigration) { migration.NeedsReview = true }, SidecarStorageMoveStepReview},
		"it was looked at":        {"paused", func(migration *SidecarMigration) { migration.NeedsReview, migration.Reviewed = true, true }, SidecarStorageMoveStepPaused},
		"a clash":                 {"clash", with(open), SidecarStorageMoveStepClash},
		"settings to be signed":   {"clash", with(review), SidecarStorageMoveStepSettings},
		"it runs":                 {"running", with(open), SidecarStorageMoveStepMoving},
		"it failed":               {"failed", with(open), SidecarStorageMoveStepFailed},
		"it is done":              {"done", nil, SidecarStorageMoveStepDone},
	} {
		if stepId := sidecarMoveStepOf(testMigration(test.state, test.change)); stepId != test.stepId {
			t.Errorf("%s: %s", name, stepId)
		}
	}
}

// What moves is counted without what stays, and a repo that was skipped was not
// moved.
func TestSidecarStorageMoveCounts(t *testing.T) {
	elsewhere := testMoveRepo("team", "inventoried", 5)
	elsewhere.Admin = false
	migration := testMigration("running", func(migration *SidecarMigration) {
		migration.Repos.addAll(
			testMoveRepo("notes", "freed", 40), testMoveRepo("photos", "skipped", 1000), testMoveRepo("code", "copied", 50),
			testMoveRepo("mail", "verified", 5), elsewhere,
		)
		migration.ByteCount, migration.EstimateMillis, migration.RoomByteCount = 1100, 10_000, 59
		migration.Readmit.Add(&SidecarDevice{SidecarId: NewId()})
	})
	now := newSidecarMoveReading(&sidecarMovesReading{}, migration)
	connect.AssertEqual(t, now.move.RepoCount, int64(4))
	connect.AssertEqual(t, now.move.ByteCount, int64(100))
	connect.AssertEqual(t, now.move.MovedRepoCount, int64(1))
	connect.AssertEqual(t, now.move.MovedByteCount, int64(40))
	connect.AssertEqual(t, now.move.SkippedByteCount, int64(1000))
	connect.AssertEqual(t, now.move.ElsewhereRepoCount, int64(1))
	connect.AssertEqual(t, now.move.NowRepoName, "code")
	connect.AssertEqual(t, now.move.NowRepoState, SidecarStorageMoveRepoMoving)
	connect.AssertEqual(t, now.move.RemainingMillis, int64(6000))
	connect.AssertEqual(t, now.move.NoRoom, true)
	connect.AssertEqual(t, now.move.ReadmitCount, int64(1))
	connect.AssertEqual(t, now.move.CanPause, true)
	connect.AssertEqual(t, now.rows[3].StateId, SidecarStorageMoveRepoFreeing)
	connect.AssertEqual(t, now.rows[0].KindId, "general")
}

// The core stops a move while its files move, and not while a device changes over.
func TestSidecarStorageMoveCanPauseWhileItsFilesMove(t *testing.T) {
	for phaseId, canPause := range map[string]bool{
		SidecarStorageMovePhaseNone: true, SidecarStorageMovePhaseWait: true, SidecarStorageMovePhaseFiles: true,
		SidecarStorageMovePhaseSwitch: false, SidecarStorageMovePhaseTogether: false,
	} {
		now := newSidecarMoveReading(&sidecarMovesReading{}, testMigration("running", func(migration *SidecarMigration) { migration.Phase = phaseId }))
		connect.AssertEqual(t, []any{phaseId, now.move.StepId, now.move.CanPause}, []any{phaseId, SidecarStorageMoveStepMoving, canPause})
	}
}

// Start says yes to the plan that was shown, once, and to a place it offers.
func TestSidecarStorageMoveStarts(t *testing.T) {
	nasId := NewId()
	migration := testMigration("pending", func(migration *SidecarMigration) {
		migration.Destination, migration.DestinationId, migration.DestinationName = "", nil, ""
		migration.Choices.addAll(&SidecarDevice{SidecarId: nasId, Name: "nas", State: "live"}, &SidecarDevice{State: SidecarStorageStoreHosted})
	})
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		move := page.app.read().Move
		connect.AssertEqual(t, move.StepId, SidecarStorageMoveStepNew)
		connect.AssertEqual(t, move.To == nil, true)
		connect.AssertEqual(t, move.Places.Len(), 2)
		connect.AssertEqual(t, move.Places.Get(1).Key, SidecarStorageMoveToHosted)
		page.StartMove(move.PlanVersion, "")
		page.StartMove(move.PlanVersion, NewId().String())
		page.StartMove(move.PlanVersion+1, nasId.String())
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		notes := testMoveRepo("notes", "inventoried", 10)
		listed := testMigrationLater(migration, func(migration *SidecarMigration) {
			migration.State, migration.NeedsReview = "paused", true
			migration.Destination, migration.DestinationId, migration.DestinationName = SidecarStorageStoreNetwork, nasId, "nas"
			migration.Repos.Add(notes)
		})
		page.source.set(func() {
			page.source.then = func() { page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{listed}} }
		})
		page.StartMove(move.PlanVersion, nasId.String())
		page.StartMove(move.PlanVersion, nasId.String())
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().ActId, SidecarStorageMoveActStart)
		snapshot := page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"start " + nasId.String()})
		connect.AssertEqual(t, snapshot.Move.StepId, SidecarStorageMoveStepReview)
		connect.AssertEqual(t, len(page.rows.rows), 1)

		// it grew since the person looked: they look again
		page.source.set(func() {
			page.source.then = nil
			page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{testMigrationLater(listed, func(migration *SidecarMigration) {
				migration.Repos.getAll()[0].ByteCount = 99
			})}}
		})
		page.StartMove(snapshot.Move.PlanVersion, "")
		later := page.settled()
		connect.AssertEqual(t, len(page.source.acts), 1)
		connect.AssertEqual(t, later.Move.PlanVersion, snapshot.Move.PlanVersion+1)
		page.StartMove(later.Move.PlanVersion, "")
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 2)
	}, migration)
}

// One clash at a time, in order, answered as it was shown with a choice it has.
// Of several places the person chooses one, and the page's button starts the move there. The folders that can only be read
// meanwhile are named before the yes.
func TestSidecarStorageMoveGoesToTheChosenPlace(t *testing.T) {
	nasId := NewId()
	photos := testMoveRepo("photos", "", 10)
	photos.WholeArrival = true
	migration := testMigration("pending", func(migration *SidecarMigration) {
		migration.Destination, migration.DestinationId, migration.DestinationName = "", nil, ""
		migration.Choices.addAll(&SidecarDevice{SidecarId: nasId, Name: "nas", State: "live"}, &SidecarDevice{State: SidecarStorageStoreHosted})
		migration.Repos.Add(photos)
	})
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		starts := func(move *SidecarStorageMove) bool {
			for _, button := range move.Buttons.getAll() {
				if button.ActionId == SidecarStorageActionStart {
					return button.Enabled
				}
			}
			return false
		}
		move := page.app.read().Move
		connect.AssertEqual(t, starts(move), false)
		connect.AssertEqual(t, move.WholeArrivalNames.getAll(), []string{"photos"})
		connect.AssertEqual(t, slices.ContainsFunc(move.Lines.getAll(), func(line *SidecarStorageLine) bool {
			return line.WordId == "storage_move_whole_arrival" && slices.Equal(line.Names.getAll(), []string{"photos"})
		}), true)

		page.ChoosePlace(NewId().String())
		connect.AssertEqual(t, page.settled().Move.To == nil, true)
		page.ChoosePlace(nasId.String())
		chosen := page.settled().Move
		connect.AssertEqual(t, chosen.To.Key, nasId.String())
		connect.AssertEqual(t, starts(chosen), true)
		// what was shown before the choice is no yes to it
		page.Press(move.PlanVersion, chosen.Key, SidecarStorageActionStart)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)
		page.Press(chosen.PlanVersion, chosen.Key, SidecarStorageActionStart)
		page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"start " + nasId.String()})
	}, migration)
}

func TestSidecarStorageMoveClashes(t *testing.T) {
	notes, book := testMoveRepo("notes", "inventoried", 10), testMoveRepo("book", "inventoried", 20)
	second := testMoveClash(notes, 2, SidecarMigrationKeepBoth, SidecarMigrationMerge, SidecarMigrationSkip)
	first := testMoveClash(book, 1, SidecarMigrationMerge, SidecarMigrationSkip)
	migration := testMigration("clash", func(migration *SidecarMigration) {
		migration.Repos.addAll(notes, book)
		migration.Clashes.addAll(second, first)
	})
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		snapshot := page.app.read()
		connect.AssertEqual(t, snapshot.Move.OpenClashCount, int64(2))
		clash := snapshot.Clash
		connect.AssertEqual(t, []any{clash.RepoName, clash.Number, clash.Count, clash.ByteCount, clash.KeepBothName}, []any{"book", int64(1), int64(2), int64(20), ""})
		page.Answer(clash.Version, SidecarMigrationKeepBoth)
		page.Answer(clash.Version+1, SidecarMigrationMerge)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		answered := testMigrationLater(migration, func(migration *SidecarMigration) {
			migration.Clashes.getAll()[1].Open = false
			migration.Clashes.getAll()[1].Choice = SidecarMigrationMerge
		})
		page.source.set(func() {
			page.source.then = func() { page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{answered}} }
		})
		page.Answer(clash.Version, SidecarMigrationMerge)
		page.Answer(clash.Version, SidecarMigrationMerge)
		next := page.settled().Clash
		connect.AssertEqual(t, page.source.acts, []string{"answer book merge"})
		connect.AssertEqual(t, []any{next.RepoName, next.Number, next.KeepBothName}, []any{"notes", int64(2), "notes (sam-phone)"})
		connect.AssertEqual(t, next.Version, clash.Version+1)
		connect.AssertEqual(t, page.rows.rows[1].ChoiceId, SidecarMigrationMerge)
		// the answer to the last one is not one to this
		page.Answer(clash.Version, SidecarMigrationMerge)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 1)

		// a device that may not answer is told of it and not asked
		for _, phone := range []bool{false, true} {
			elsewhere := testMigrationLater(answered, func(migration *SidecarMigration) { migration.Driver, migration.DriverPhone = false, phone })
			page.source.set(func() {
				page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{elsewhere}}
			})
			page.Refresh()
			snapshot := page.settled()
			connect.AssertEqual(t, snapshot.Clash == nil, true)
			connect.AssertEqual(t, []any{snapshot.Move.StepId, snapshot.Move.OpenClashCount}, []any{SidecarStorageMoveStepClash, int64(1)})
		}
	}, migration)
}

// A refresh that is refused, since this device may not read the moves any more,
// takes what was held out of the page.
func TestSidecarStorageMoveRefusedRefreshHidesWhatWasHeld(t *testing.T) {
	migration := testMigration("running", nil)
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		connect.AssertEqual(t, page.app.read().Move != nil, true)
		page.source.set(func() { page.source.refreshErr = &sidecarReadError{state: SidecarReadNotAllowed} })
		page.Refresh()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Move == nil, true)
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
	}, migration)
}

func TestSidecarStorageMovePausesAndResumes(t *testing.T) {
	migration := testMigration("running", func(migration *SidecarMigration) { migration.Repos.Add(testMoveRepo("notes", "copied", 10)) })
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		key := page.app.read().Move.Key
		page.Resume(key)
		page.Pause("another")
		page.source.set(func() {
			page.source.then = func() {
				page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{testMigrationLater(migration, func(migration *SidecarMigration) { migration.State = "paused" })}}
			}
		})
		page.Pause(key)
		connect.AssertEqual(t, page.settled().Move.StepId, SidecarStorageMoveStepPaused)
		page.source.set(func() { page.source.result, page.source.actErr = nil, errors.New("no answer") })
		page.Resume(key)
		connect.AssertEqual(t, page.settled().NoticeId, SidecarStorageNoticeCheck)
		connect.AssertEqual(t, page.source.acts, []string{"pause", "resume"})
	}, migration)
}

// Another device's move is shown with who does it. While that one is away, or
// where this device may not drive it, nothing is asked of it.
func TestSidecarStorageMoveElsewhere(t *testing.T) {
	held := testMigration("running", func(migration *SidecarMigration) { migration.HeldElsewhere = true })
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		move := page.app.read().Move
		connect.AssertEqual(t, move.DoneByName, "nas")
		connect.AssertEqual(t, move.CanPause, true)
		page.source.set(func() {
			page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{held}, holderName: "nas"}
		})
		page.Pause(move.Key)
		page.Refresh()
		move = page.settled().Move
		connect.AssertEqual(t, move.Waits, true)
		connect.AssertEqual(t, move.CanPause, false)

		pending := testMigration("pending", func(migration *SidecarMigration) { migration.Driver = false })
		page.source.show(pending)
		move = page.settled().Move
		connect.AssertEqual(t, move.NotHere, true)
		connect.AssertEqual(t, move.NotHereId, SidecarStorageMoveNotHereDevice)
		connect.AssertEqual(t, move.CanStart, false)
		page.StartMove(move.PlanVersion, "")
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

	}, held)
}

// The move that is shown stays shown to its end; another is chosen.
func TestSidecarStorageMoveStaysShown(t *testing.T) {
	first := testMigration("pending", nil)
	second := testMigration("running", nil)
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		snapshot := page.app.read()
		connect.AssertEqual(t, snapshot.Move.Key, second.MigrationId.String())
		connect.AssertEqual(t, snapshot.Moves.Len(), 2)
		page.source.show(first, testMigrationLater(second, func(migration *SidecarMigration) { migration.State = "done" }))
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Move.Key, second.MigrationId.String())
		connect.AssertEqual(t, snapshot.Move.StepId, SidecarStorageMoveStepDone)
		page.Choose("another")
		page.Choose(first.MigrationId.String())
		connect.AssertEqual(t, page.settled().Move.Key, first.MigrationId.String())

		page.source.show()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, snapshot.Move == nil, true)

		page.source.show(first)
		page.settled()
		page.member.left.Store(true)
		page.Refresh()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Move == nil, true)
	}, first, second)
}

// A move of 5,000 repos: the page has a window of them, a repo that moved is one
// row, and progress is no new plan.
func TestSidecarStorageMoveViewPerf(t *testing.T) {
	migration := testMigration("running", func(migration *SidecarMigration) {
		for i := range 5000 {
			migration.Repos.Add(testMoveRepo(fmt.Sprintf("repo %04d", i), "inventoried", 10))
		}
	})
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		testWindowGrown(func() int { return len(page.rows.rows) }, func() {
			page.source.show(migration)
			page.settled()
		})
		snapshot := page.app.read()
		connect.AssertEqual(t, len(page.rows.rows), defaultSidecarListSettings().RowLimit)
		added := page.rows.addedRowCount
		page.source.show(testMigrationLater(migration, func(migration *SidecarMigration) { migration.Repos.getAll()[2].Step = "freed" }))
		later := page.settled()
		connect.AssertEqual(t, page.rows.addedRowCount-added, 1)
		connect.AssertEqual(t, page.rows.rows[2].StateId, SidecarStorageMoveRepoMoved)
		connect.AssertEqual(t, later.Move.MovedByteCount, int64(10))
		connect.AssertEqual(t, later.Move.PlanVersion, snapshot.Move.PlanVersion)
	}, migration)
}

// The second device's storage goes nowhere before the person's own yes on it, which
// names what they lose by it: with another name in its trash it is another yes.
func TestSidecarStorageMoveAsksOnTheSecondDevice(t *testing.T) {
	asked := testMigration("running", func(migration *SidecarMigration) {
		migration.Reason, migration.PartId, migration.InApp = sidecarMigrationUpgrade, sidecarMigrationPartAsk, true
		migration.ByteCount, migration.trashNames, migration.reconnectNames = 30, []string{"old notes"}, []string{"codex"}
		migration.Repos.Add(testMoveRepo("notes", "inventoried", 30))
	})
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		move := page.app.read().Move
		connect.AssertEqual(t, []any{move.StepId, move.CanStart, move.CanPause, move.KeepOpen, move.ByteCount}, []any{SidecarStorageMoveStepAsk, true, false, true, int64(30)})
		connect.AssertEqual(t, []any{move.TrashNames.getAll(), move.ReconnectNames.getAll()}, []any{[]string{"old notes"}, []string{"codex"}})
		connect.AssertEqual(t, len(page.rows.rows), 0)

		page.source.set(func() {
			page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{testMigrationLater(asked, func(migration *SidecarMigration) {
				migration.trashNames = []string{"old notes", "a book"}
			})}}
		})
		page.StartMove(move.PlanVersion, "")
		shown := page.settled().Move
		connect.AssertEqual(t, len(page.source.acts), 0)
		connect.AssertEqual(t, shown.PlanVersion, move.PlanVersion+1)
		page.StartMove(shown.PlanVersion, "")
		page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"approve second"})
	}, asked)
}

// The yes to an enclave names the last day of a storage there, and that it becomes an
// admin. With another day, or once it would become one, it is another yes, whether the
// change was shown or not.
func TestSidecarStorageMoveAsksAgainForAnotherLastDay(t *testing.T) {
	enclaveId := NewId()
	offered := func(endsMillis int64, joinsAdmins bool) *SidecarMigration {
		return testMigration("", func(migration *SidecarMigration) {
			migration.MigrationId = nil
			migration.PartId, migration.Direction = sidecarMigrationPartOffer, SidecarStorageMoveDirectionEnclave
			migration.Destination, migration.Repos = "", NewSidecarMigrationRepoList()
			migration.places = []*sidecarMigrationPlace{{ClientId: enclaveId, Name: "indexer", Enclave: true, EndsMs: endsMillis, JoinsAdmins: joinsAdmins}}
		})
	}
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		page.ChoosePlace(enclaveId.String())
		move := page.settled().Move
		connect.AssertEqual(t, []any{move.StepId, move.CanStart, move.To.EndsAtMillis}, []any{SidecarStorageMoveStepOffer, true, int64(100)})

		// the day changed behind the page: Start shows the new one, and starts nothing
		page.source.set(func() {
			page.source.value = &sidecarMovesReading{migrations: []*SidecarMigration{offered(200, false)}}
		})
		page.StartMove(move.PlanVersion, enclaveId.String())
		second := page.settled().Move
		connect.AssertEqual(t, len(page.source.acts), 0)
		connect.AssertEqual(t, []any{second.PlanVersion, second.To.EndsAtMillis}, []any{move.PlanVersion + 1, int64(200)})

		// the page showed the change while its question named the day before
		page.source.show(offered(0, false))
		third := page.settled().Move
		page.StartMove(second.PlanVersion, enclaveId.String())
		page.settled()
		connect.AssertEqual(t, []any{len(page.source.acts), third.PlanVersion, third.To.EndsAtMillis}, []any{0, second.PlanVersion + 1, int64(0)})

		page.source.show(offered(0, true))
		fourth := page.settled().Move
		page.StartMove(third.PlanVersion, enclaveId.String())
		page.settled()
		connect.AssertEqual(t, []any{len(page.source.acts), fourth.PlanVersion, fourth.To.JoinsAdmins}, []any{0, third.PlanVersion + 1, true})

		page.StartMove(fourth.PlanVersion, enclaveId.String())
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 1)
	}, offered(100, false))
}

// The ask that comes once more names who can read the device's folders, and the yes to
// one that didn't name them is none.
func TestSidecarStorageMoveAsksAgainForReaders(t *testing.T) {
	asked := testMigration("running", func(migration *SidecarMigration) {
		migration.Reason, migration.PartId, migration.InApp = sidecarMigrationUpgrade, sidecarMigrationPartAsk, true
		migration.reconnectNames, migration.depositingNames = []string{"codex"}, []string{"codex"}
	})
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		move := page.app.read().Move
		connect.AssertEqual(t, []any{move.DepositingNames.getAll(), move.ReaderNames.Len()}, []any{[]string{"codex"}, 0})
		page.source.show(testMigrationLater(asked, func(migration *SidecarMigration) { migration.readerNames = []string{"backup agent"} }))
		shown := page.settled().Move
		connect.AssertEqual(t, shown.ReaderNames.getAll(), []string{"backup agent"})
		page.StartMove(move.PlanVersion, "")
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)
		page.StartMove(shown.PlanVersion, "")
		page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"approve second"})
	}, asked)
}

// Going on without a device names what can't be kept, and only the yes to those names
// gives them up.
func TestSidecarStorageMoveNamesWhatItLeaves(t *testing.T) {
	lost := testMigration("running", func(migration *SidecarMigration) {
		migration.Reason, migration.Lost, migration.DriverName = sidecarMigrationUpgrade, true, "laptop"
	})
	brokenId, keylessId := NewId(), NewId()
	// more repos than the page shows at once, with the broken one at the end
	for i := range 300 {
		lost.Repos.Add(testMoveRepo(fmt.Sprintf("repo-%03d", i), "copied", 1))
	}
	broken := testMoveRepo("photos", "", 1)
	broken.RepoId = brokenId
	lost.Repos.Add(broken)
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		move := page.app.read().Move
		connect.AssertEqual(t, []any{move.StepId, move.Left.Len()}, []any{SidecarStorageMoveStepLost, 0})
		page.source.set(func() {
			page.source.result = &SidecarResult{Code: "STORAGE_INCOMPLETE", left: &sidecarStorageLeftRepos{repoIds: []*Id{brokenId}, keylessIds: []*Id{keylessId}}}
		})
		page.GoOnWithout(move.PlanVersion)
		snapshot := page.settled()
		shown := snapshot.Move
		connect.AssertEqual(t, []any{snapshot.NoticeId, snapshot.ActId, shown.Left.Len()}, []any{SidecarStorageNoticeNone, "", 2})
		connect.AssertEqual(t, *shown.Left.Get(0), SidecarStorageMoveLeftRow{Key: brokenId.String(), Name: "photos"})
		connect.AssertEqual(t, *shown.Left.Get(1), SidecarStorageMoveLeftRow{Key: keylessId.String(), Keyless: true})

		page.GoOnWithout(move.PlanVersion)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 1)
		page.source.set(func() { page.source.result = &SidecarResult{Ok: true} })
		page.GoOnWithout(shown.PlanVersion)
		page.settled()
		connect.AssertEqual(t, page.source.acts[1], "go on without laptop leave "+brokenId.String()+" leave "+keylessId.String())
	}, lost)
}

// While nobody can say what can't be kept, the page names the computers that have to be on
// first. The next press asks that anew and gives up nothing, whatever was named before.
func TestSidecarStorageMoveNamesTheComputersToTurnOn(t *testing.T) {
	lost := testMigration("running", func(migration *SidecarMigration) {
		migration.Reason, migration.Lost, migration.DriverName = sidecarMigrationUpgrade, true, "laptop"
	})
	brokenId := NewId()
	names := func(left *sidecarStorageLeftRepos) *SidecarResult {
		return &SidecarResult{Code: "STORAGE_REFUSED", left: left}
	}
	testMovePageShown(t, func(t *testing.T, page *testMovePage) {
		move := page.app.read().Move
		connect.AssertEqual(t, []any{move.Left.Len(), move.TurnOn.Len()}, []any{0, 0})
		page.source.set(func() { page.source.result = names(&sidecarStorageLeftRepos{repoIds: []*Id{brokenId}}) })
		page.GoOnWithout(move.PlanVersion)
		first := page.settled().Move
		connect.AssertEqual(t, []any{first.Left.Len(), first.TurnOn.Len()}, []any{1, 0})

		page.source.set(func() {
			page.source.result = names(&sidecarStorageLeftRepos{turnOn: []*SidecarStorageMoveTurnOnRow{
				newSidecarStorageMoveTurnOnRow("a", " nas\n", false, 7), newSidecarStorageMoveTurnOnRow("b", "", true, 0),
			}})
		})
		page.GoOnWithout(first.PlanVersion)
		snapshot := page.settled()
		shown := snapshot.Move
		connect.AssertEqual(t, []any{snapshot.NoticeId, snapshot.ActId, shown.Left.Len(), shown.TurnOn.Len()}, []any{SidecarStorageNoticeNone, "", 0, 2})
		connect.AssertEqual(t, *shown.TurnOn.Get(0), SidecarStorageMoveTurnOnRow{Key: "a", Name: "nas", HeardAtMillis: 7})
		connect.AssertEqual(t, *shown.TurnOn.Get(1), SidecarStorageMoveTurnOnRow{Key: "b", Phone: true})
		connect.AssertEqual(t, first.PlanVersion < shown.PlanVersion, true)

		page.source.set(func() { page.source.result = &SidecarResult{Ok: true} })
		page.GoOnWithout(shown.PlanVersion)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Move.TurnOn.Len(), 0)
		page.settled()
		connect.AssertEqual(t, page.source.acts, []string{
			"go on without laptop", "go on without laptop leave " + brokenId.String(), "go on without laptop",
		})
	}, lost)
}

// The page names the repo whose changes wait while the move does, and before the yes
// each one that arrives whole. Of another device's move it names none.
func TestSidecarStorageMoveNamesWhatWaits(t *testing.T) {
	wire := &sidecarControlStorageMigration{
		MigrationId: NewId(), Reason: sidecarMigrationUpgrade, State: "running", Stage: "files", Driver: NewId(),
		WaitsFor: SidecarStorageMoveWaitsForCredit, ClosedName: "notes",
		Repos: []*sidecarControlStorageMigrationRepo{{RepoId: NewId(), Name: "notes", WholeArrival: true}, {RepoId: NewId(), Name: "photos"}},
	}
	now := newSidecarMoveReading(&sidecarMovesReading{}, wire.bound())
	connect.AssertEqual(t, now.move.ClosedName, "notes")
	connect.AssertEqual(t, []any{len(now.rows), now.rows[0].WholeArrival, now.rows[1].WholeArrival}, []any{2, true, false})

	wire.Holder = NewId()
	connect.AssertEqual(t, newSidecarMoveReading(&sidecarMovesReading{}, wire.bound()).move.ClosedName, "")
}

// Whoever closed the prompt for their unlock knows that nothing was done. A computer
// that can't show one says so.
func TestSidecarStorageNoticeOfAnUnlock(t *testing.T) {
	for code, noticeId := range map[string]string{
		sidecar.StorageRefusalNoUnlock: SidecarStorageNoticeNoUnlock, sidecar.StorageRefusalNotUnlocked: SidecarStorageNoticeNone,
		sidecar.StorageRefusalRefused: SidecarStorageNoticeRefused, SidecarStorageNoticeNoKey: SidecarStorageNoticeNoKey,
		sidecar.StorageRefusalOtherHolder: SidecarStorageNoticeOtherHolder,
	} {
		notice, text := sidecarStorageNoticeOf(&SidecarResult{Code: code, Message: "synthetic"}, nil)
		connect.AssertEqual(t, notice, noticeId)
		connect.AssertEqual(t, text != "", noticeId == SidecarStorageNoticeRefused)
	}
}

// A move's stage, its plan and the step before the files, as ur's answer has them.
func TestSidecarStorageMoveOfAnAnswer(t *testing.T) {
	for _, c := range []struct{ stage, logStep, stepId string }{
		{"ask", "", SidecarStorageMoveStepAsk},
		{"log", "account", SidecarStorageMoveStepAccount},
		{"pay", "account", SidecarStorageMoveStepAccount},
		{"pay", "unpaid", SidecarStorageMoveStepUnpaid},
		{"files", "", SidecarStorageMoveStepMoving},
	} {
		wire := &sidecarControlStorageMigration{MigrationId: NewId(), Reason: sidecarMigrationUpgrade, State: "running", Stage: c.stage, LogStep: c.logStep, Plan: SidecarStorageMovePlanPro}
		migration := wire.bound()
		connect.AssertEqual(t, []any{sidecarMoveStepOf(migration), migration.planId}, []any{c.stepId, SidecarStorageMovePlanPro})
	}
}
