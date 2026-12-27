//go:build !ios_extension && !js

package sdk

// Settings > Agents over a source that is not real. Ported from Android's
// AgentPreferencesTest and FolderCoverageTest, which this replaces. The rules of
// the instructions' text are T34's.

import (
	"context"
	"encoding/json"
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

type testAgentSettingsSource struct {
	stateLock sync.Mutex
	left      bool
	counts    map[string]int
	writes    []string

	values       sidecarAgentDefaults
	digestNow    sidecarAgentDigest
	approvalRows []sidecarAgentApproval
	folderRows   []sidecarAgentFolder
	readErr      error
	writeErr     error
	told         func(digest *sidecarAgentDigest, err error)
	readDelay    time.Duration
	writeDelay   time.Duration
}

func newTestAgentSettingsSource() *testAgentSettingsSource {
	return &testAgentSettingsSource{
		counts: map[string]int{},
		values: sidecarAgentDefaults{
			vault: "vault", writable: true, instructionsByteCount: 7, instructionsChangedTime: time.UnixMilli(testPlanMillis),
			parallel:  &sidecarAgentParallel{hedge: SidecarAgentHedgeAuto, whenBusy: SidecarAgentWhenBusyAuto},
			deadlines: &sidecarAgentDeadlines{defaultMinutes: 60, proposalCapMinutes: 240, notifyFirstPass: true},
		},
		approvalRows: []sidecarAgentApproval{{repository: "pkg", target: "main", remote: "origin", destination: "e/p", practice: "merge", standing: true}},
		folderRows:   []sidecarAgentFolder{{path: "/member/work", state: SidecarAgentFolderReady, fileCount: 4_000_000_000, repositoryCount: 2, warning: SidecarAgentFolderCache}},
	}
}

func (self *testAgentSettingsSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testAgentSettingsSource) update(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testAgentSettingsSource) counted(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.counts[name]
}

func (self *testAgentSettingsSource) written() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.writes)
}

// Counts a read and answers after the delay, with the lock held until done is
// called.
func (self *testAgentSettingsSource) reading(ctx context.Context, name string) (done func(), err error) {
	self.stateLock.Lock()
	self.counts[name] += 1
	if delay := self.readDelay; 0 < delay {
		self.stateLock.Unlock()
		err = sidecarViewWait(ctx, delay)
		self.stateLock.Lock()
	}
	return self.stateLock.Unlock, errors.Join(err, self.readErr)
}

func (self *testAgentSettingsSource) defaults(ctx context.Context) (*sidecarAgentDefaults, error) {
	done, err := self.reading(ctx, "defaults")
	defer done()
	values := self.values
	return &values, err
}

func (self *testAgentSettingsSource) digest(ctx context.Context) (*sidecarAgentDigest, error) {
	done, err := self.reading(ctx, "digest")
	defer done()
	digest := self.digestNow
	return &digest, err
}

func (self *testAgentSettingsSource) approvals(ctx context.Context) ([]sidecarAgentApproval, error) {
	done, err := self.reading(ctx, "approvals")
	defer done()
	return slices.Clone(self.approvalRows), err
}

func (self *testAgentSettingsSource) folders(ctx context.Context) ([]sidecarAgentFolder, error) {
	done, err := self.reading(ctx, "folders")
	defer done()
	return slices.Clone(self.folderRows), err
}

// Keeps a change when what was shown still stands, as the core does.
func (self *testAgentSettingsSource) write(ctx context.Context, name string, stands func() bool, keep func()) error {
	if err := sidecarViewWait(ctx, self.writeDelay); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.writeErr != nil {
		return self.writeErr
	}
	if !stands() {
		return &sidecarAgentSettingsError{id: SidecarAgentErrorChanged}
	}
	self.writes = append(self.writes, name)
	keep()
	return nil
}

func (self *testAgentSettingsSource) setParallel(ctx context.Context, vault string, before sidecarAgentParallel, next sidecarAgentParallel) error {
	return self.write(ctx, fmt.Sprintf("%s %v %v", vault, before, next), func() bool { return *self.values.parallel == before }, func() { self.values.parallel = &next })
}

func (self *testAgentSettingsSource) setDeadlines(ctx context.Context, vault string, before sidecarAgentDeadlines, next sidecarAgentDeadlines) error {
	return self.write(ctx, fmt.Sprintf("%s %v %v", vault, before, next), func() bool { return *self.values.deadlines == before }, func() { self.values.deadlines = &next })
}

func (self *testAgentSettingsSource) setDigest(ctx context.Context, before sidecarAgentDigest, next sidecarAgentDigest) error {
	return self.write(ctx, fmt.Sprintf("digest %v", next), func() bool { return self.digestNow == before }, func() { self.digestNow = next })
}

func (self *testAgentSettingsSource) revoke(ctx context.Context, approval sidecarAgentApproval) error {
	return self.write(ctx, "revoke "+approval.repository, func() bool { return slices.Contains(self.approvalRows, approval) }, func() {
		i := slices.Index(self.approvalRows, approval)
		self.approvalRows[i].standing = false
	})
}

func (self *testAgentSettingsSource) pathsStand(before []string) bool {
	return slices.EqualFunc(self.folderRows, before, func(folder sidecarAgentFolder, path string) bool { return folder.path == path })
}

func (self *testAgentSettingsSource) addFolder(ctx context.Context, before []string, path string) error {
	return self.write(ctx, "add "+path, func() bool { return self.pathsStand(before) }, func() {
		self.folderRows = append(self.folderRows, sidecarAgentFolder{path: path, state: SidecarAgentFolderIndexing})
	})
}

func (self *testAgentSettingsSource) removeFolder(ctx context.Context, before []string, path string) error {
	return self.write(ctx, "remove "+path, func() bool { return self.pathsStand(before) }, func() {
		self.folderRows = slices.DeleteFunc(self.folderRows, func(folder sidecarAgentFolder) bool { return folder.path == path })
	})
}

func (self *testAgentSettingsSource) listen(told func(digest *sidecarAgentDigest, err error)) Sub {
	self.told = told
	self.tell()
	return newSub(func() {})
}

func (self *testAgentSettingsSource) tell() {
	self.stateLock.Lock()
	digest := self.digestNow
	self.stateLock.Unlock()
	self.told(&digest, nil)
}

type testAgentSettingsApp struct {
	*sidecarTestApp[SidecarAgentSettingsSnapshot]
}

func (self *testAgentSettingsApp) AgentSettingsViewChanged() {
	self.changed()
}

func openTestAgentSettings(ctx context.Context, t *testing.T, source *testAgentSettingsSource) (*SidecarAgentSettingsViewController, *testAgentSettingsApp) {
	t.Helper()
	vc := newSidecarAgentSettingsViewController(ctx, source, defaultSidecarAgentSettingsViewSettings())
	app := &testAgentSettingsApp{sidecarTestApp: &sidecarTestApp[SidecarAgentSettingsSnapshot]{
		t: t, since: vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarAgentSettingsSnapshot) int64 { return snapshot.Version },
	}}
	sub := vc.AddListener(app)
	t.Cleanup(func() {
		sub.Close()
		vc.Close()
		app.checkGiven()
	})
	vc.Start()
	time.Sleep(time.Second)
	return vc, app
}

func TestSidecarAgentSettingsShowEachPart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSettingsSource()
		source.digestNow = sidecarAgentDigest{on: true, day: 6, hour: 23, minute: 59}
		vc, app := openTestAgentSettings(ownerCtx, t, source)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Hedge, snapshot.WhenBusy, snapshot.DefaultMinutes, snapshot.ProposalCapMinutes, snapshot.NotifyFirstPass, snapshot.CanChange},
			[]any{"auto", "auto", int64(60), int64(240), true, true})
		connect.AssertEqual(t, []any{snapshot.InstructionsByteCount, snapshot.InstructionsChangedMillis}, []any{7, testPlanMillis})
		connect.AssertEqual(t, []any{snapshot.DigestOn, snapshot.DigestDay, snapshot.DigestHour, snapshot.DigestMinute}, []any{true, 6, 23, 59})
		folder := snapshot.Folders.Get(0)
		connect.AssertEqual(t, []any{folder.State, folder.FileCount, folder.RepositoryCount, folder.Warning}, []any{"ready", int64(4_000_000_000), int64(2), "cache"})
		// one read of each part, and none of what the listener brings
		for name, count := range map[string]int{"defaults": 1, "approvals": 1, "folders": 1, "digest": 0} {
			connect.AssertEqual(t, source.counted(name), count)
		}
		// a page that comes back keeps what it shows, and writes nothing
		vc.Stop()
		vc.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.written()), 0)
		last, _ := app.lastSnapshot()
		connect.AssertEqual(t, last.Read.State, SidecarReadContent)

		// a failure says so, and keeps what was read
		source.update(func() { source.readErr = errors.New("lost") })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Read.Stale != SidecarStaleNone, snapshot.Folders.Len()}, []any{SidecarReadContent, true, 1})
		source.told(nil, errors.New("lost"))
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().DigestRead.Stale != SidecarStaleNone, true)

		source.update(func() { source.left = true })
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.FoldersRead.State, snapshot.Folders.Len()}, []any{SidecarReadNotAllowed, SidecarReadNotAllowed, 0})
	})
}

func TestSidecarAgentSettingsSaveAChoiceAsItIsMade(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSettingsSource()
		source.writeDelay = time.Second
		vc, _ := openTestAgentSettings(ownerCtx, t, source)
		reads := source.counted("defaults")
		vc.SetWhenBusy(SidecarAgentWhenBusyQueue)
		vc.SetHedge(SidecarAgentHedgeOff)
		time.Sleep(time.Millisecond)
		// shown at once, before it is kept
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.WhenBusy, snapshot.Hedge, snapshot.UndoSetting, snapshot.IsSaving, len(source.written())}, []any{"queue", "off", SidecarAgentSettingHedge, true, 0})
		time.Sleep(3 * time.Second)
		// each on what was before it, with the other choice kept
		connect.AssertEqual(t, source.written(), []string{"vault {auto auto} {auto queue}", "vault {auto queue} {off queue}"})
		connect.AssertEqual(t, source.counted("defaults")-reads <= 2, true)

		vc.Undo()
		vc.Undo()
		time.Sleep(3 * time.Second)
		connect.AssertEqual(t, source.written()[2:], []string{"vault {off queue} {auto queue}"})
		connect.AssertEqual(t, vc.GetSnapshot().UndoSetting, "")

		vc.SetNotifyFirstPass(false)
		vc.SetDefaultMinutes(90)
		time.Sleep(3 * time.Second)
		connect.AssertEqual(t, source.written()[3:], []string{"vault {60 240 true} {60 240 false}", "vault {60 240 false} {90 240 false}"})
		// an Undo is there for a while
		connect.AssertEqual(t, vc.GetSnapshot().UndoSetting, SidecarAgentSettingDeadline)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().UndoSetting, "")
		vc.Undo()

		// one that took longer than that to save can still be put back once it is
		source.update(func() { source.writeDelay = 30 * time.Second })
		vc.SetDefaultMinutes(100)
		time.Sleep(31 * time.Second)
		connect.AssertEqual(t, []any{vc.GetSnapshot().IsSaving, vc.GetSnapshot().UndoSetting}, []any{false, SidecarAgentSettingDeadline})
		source.update(func() { source.writeDelay = time.Second })
		vc.Undo()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().DefaultMinutes, vc.GetSnapshot().UndoSetting}, []any{int64(90), ""})

		// a page that was hidden meanwhile still ends it
		vc.SetDefaultMinutes(95)
		time.Sleep(3 * time.Second)
		vc.Stop()
		time.Sleep(time.Second)
		vc.Start()
		time.Sleep(time.Second)
		connect.AssertEqual(t, vc.GetSnapshot().UndoSetting, SidecarAgentSettingDeadline)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().UndoSetting, "")
		vc.SetDefaultMinutes(90)
		sidecarViewSettle()

		// what is no choice, or is the one that stands, is not sent
		for _, minutes := range []int64{0, -1, 90, sidecarAgentDeadlineMinutesMax + 1} {
			vc.SetDefaultMinutes(minutes)
		}
		vc.SetProposalCapMinutes(240)
		vc.SetHedge("always")
		vc.SetWhenBusy("steer")
		vc.SetDigest(true, 7, 0, 0)
		vc.SetDigest(true, 0, 24, 0)
		vc.SetDigest(true, 0, 0, 60)
		vc.SetDigest(false, 3, 4, 5)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.written()), 9)

		vc.SetDigest(true, 6, 23, 59)
		sidecarViewSettle()
		vc.SetDigest(false, 6, 23, 59)
		sidecarViewSettle()
		connect.AssertEqual(t, source.written()[9:], []string{"digest {true 6 23 59}", "digest {false 0 0 0}"})
	})
}

func TestSidecarAgentSettingsAskWhereItCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSettingsSource()
		vc, _ := openTestAgentSettings(ownerCtx, t, source)
		vc.SetHedge(SidecarAgentHedgeOn)
		sidecarViewSettle()
		review := vc.GetSnapshot().Review
		connect.AssertEqual(t, []any{review.Kind, vc.GetSnapshot().Hedge}, []any{SidecarAgentReviewHedge, "auto"})
		vc.CancelReview()
		vc.Confirm(review.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.written()), 0)
		vc.SetHedge(SidecarAgentHedgeOn)
		vc.Confirm(review.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.written(), []string{"vault {auto auto} {on auto}"})
		connect.AssertEqual(t, []any{vc.GetSnapshot().Hedge, vc.GetSnapshot().Review == nil}, []any{"on", true})
	})
}

func TestSidecarAgentSettingsRefuseWhatMoved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSettingsSource()
		vc, _ := openTestAgentSettings(ownerCtx, t, source)
		// another device chose meanwhile
		source.update(func() { source.values.parallel = &sidecarAgentParallel{hedge: "off", whenBusy: "queue"} })
		vc.SetWhenBusy(SidecarAgentWhenBusyNewSession)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Hedge, snapshot.WhenBusy, snapshot.ErrorSetting, snapshot.ErrorId, snapshot.UndoSetting},
			[]any{"off", "queue", SidecarAgentSettingWhenBusy, SidecarAgentErrorChanged, ""})
		connect.AssertEqual(t, len(source.written()), 0)

		// a choice that this version does not know is not written over
		source.update(func() { source.values.parallel = nil })
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().Hedge, vc.GetSnapshot().DefaultMinutes}, []any{"", int64(60)})
		vc.SetHedge(SidecarAgentHedgeOff)
		vc.SetWhenBusy(SidecarAgentWhenBusyQueue)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.written()), 0)

		// nowhere to keep it
		source.update(func() { source.values.writable = false })
		vc.Refresh()
		sidecarViewSettle()
		vc.SetDefaultMinutes(30)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{len(source.written()), vc.GetSnapshot().CanChange}, []any{0, false})

		// no answer: the page shows what stands, and tries nothing again
		source.update(func() { source.writeErr = &sidecarReadError{offline: true} })
		vc.SetDigest(true, 1, 9, 30)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.DigestOn, snapshot.ErrorSetting, snapshot.ErrorId}, []any{false, SidecarAgentSettingDigest, SidecarAgentErrorOffline})
	})
}

// A default that the browser's key didn't confirm goes back, and there is nothing to put back.
func TestSidecarAgentSettingsWithoutTheKey(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSettingsSource()
		vc, _ := openTestAgentSettings(ownerCtx, t, source)
		for err, reason := range map[error]string{errSidecarPresenceNoSigner: SidecarSaveNoKey, context.Canceled: SidecarSaveNotConfirmed} {
			source.update(func() { source.writeErr = fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, err) })
			vc.SetDefaultMinutes(120)
			sidecarViewSettle()
			snapshot := vc.GetSnapshot()
			connect.AssertEqual(t, []any{snapshot.DefaultMinutes, snapshot.ErrorSetting, snapshot.ErrorId, snapshot.UndoSetting},
				[]any{int64(60), SidecarAgentSettingDeadline, reason, ""})
		}
	})
}

func TestSidecarAgentSettingsApprovalsAndFolders(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSettingsSource()
		vc, _ := openTestAgentSettings(ownerCtx, t, source)
		row := vc.GetSnapshot().Approvals.Get(0)
		vc.AskRevoke("another")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Review == nil, true)
		vc.AskRevoke(row.Key)
		sidecarViewSettle()
		review := vc.GetSnapshot().Review
		connect.AssertEqual(t, []any{review.Kind, *review.Approval}, []any{SidecarAgentReviewRevoke, *row})
		// the approval is another one now: the question goes
		source.update(func() { source.approvalRows[0].target = "other" })
		source.tell()
		sidecarViewSettle()
		vc.Confirm(review.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().Review == nil, len(source.written())}, []any{true, 0})
		vc.AskRevoke(vc.GetSnapshot().Approvals.Get(0).Key)
		sidecarViewSettle()
		vc.Confirm(vc.GetSnapshot().Review.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.written(), []string{"revoke pkg"})
		row = vc.GetSnapshot().Approvals.Get(0)
		connect.AssertEqual(t, row.Standing, false)
		vc.AskRevoke(row.Key)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Review == nil, true)

		vc.AddFolder("/member/work")
		vc.AddFolder("/member/new")
		time.Sleep(time.Second)
		connect.AssertEqual(t, source.written()[1:], []string{"add /member/new"})
		connect.AssertEqual(t, vc.GetSnapshot().Folders.Get(1).State, SidecarAgentFolderIndexing)
		// followed until its index is there
		source.update(func() { source.folderRows[1].state, source.folderRows[1].fileCount = SidecarAgentFolderReady, 8 })
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Folders.Get(1).FileCount, int64(8))
		reads := source.counted("folders")
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("folders"), reads)

		vc.AskRemoveFolder("/elsewhere")
		vc.AskRemoveFolder("/member/new")
		sidecarViewSettle()
		review = vc.GetSnapshot().Review
		connect.AssertEqual(t, []any{review.Kind, review.Path}, []any{SidecarAgentReviewRemove, "/member/new"})
		vc.Confirm(review.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, source.written()[2:], []string{"remove /member/new"})
		connect.AssertEqual(t, vc.GetSnapshot().Folders.Len(), 1)
	})
}

func TestSidecarAgentSettingsCosts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAgentSettingsSource()
		source.approvalRows, source.folderRows = nil, nil
		for i := range 1000 {
			source.approvalRows = append(source.approvalRows, sidecarAgentApproval{repository: fmt.Sprint(i), target: "main", remote: "origin", destination: "e/p", practice: "merge", standing: true})
			source.folderRows = append(source.folderRows, sidecarAgentFolder{path: fmt.Sprintf("/member/work-%d", i), state: SidecarAgentFolderReady})
		}
		vc, app := openTestAgentSettings(ownerCtx, t, source)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Folders.Len(), snapshot.FolderCount, snapshot.MoreFolders, snapshot.Approvals.Len(), snapshot.ApprovalCount, snapshot.MoreApprovals},
			[]any{100, 1000, true, 100, 1000, true})
		vc.SetFolderQuery("work-77")
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().FolderCount, 11)
		vc.SetFolderQuery("")
		vc.LoadMoreFolders()
		vc.LoadMoreApprovals()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().Folders.Len(), vc.GetSnapshot().Approvals.Len(), source.counted("folders")}, []any{200, 200, 1})
		// a thousand changes of what is left open: a handful of reads and calls
		source.update(func() { source.readDelay = 100 * time.Millisecond })
		reads, calls := source.counted("approvals"), app.calls()
		for range 1000 {
			source.tell()
		}
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("approvals")-reads <= 2, true)
		connect.AssertEqual(t, app.calls()-calls <= 4, true)
		connect.AssertEqual(t, []int{source.counted("defaults"), source.counted("folders")}, []int{1, 1})
	})
}

const testAgentDefaults = `{
	"text":" first\n", "changed_at":"2026-10-22T20:47:11Z", "max_byte_count":8192, "vault":"ae37e6b4-e2c9-4dce-b055-53f1818bc4dc",
	"deadline":{"default_minutes":60,"proposal_cap_minutes":240,"notify_first_pass":true},
	"parallel":{"hedge":"on","when_busy":"auto"},
	"future":false
}`

func TestSidecarAgentDefaultsOfTheCoresAnswer(t *testing.T) {
	defaults, err := sidecarAgentDefaultsOf(testAgentDefaults)
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []any{defaults.writable, defaults.instructionsByteCount, *defaults.parallel, *defaults.deadlines},
		[]any{true, 7, sidecarAgentParallel{hedge: "on", whenBusy: "auto"}, sidecarAgentDeadlines{defaultMinutes: 60, proposalCapMinutes: 240, notifyFirstPass: true}})
	words, err := sidecarAgentJsonOf(defaults.parallel.core(), defaults.deadlines.core())
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, words, []string{`{"hedge":"on","when_busy":"auto"}`, `{"default_minutes":60,"proposal_cap_minutes":240,"notify_first_pass":true}`})
	for _, test := range []struct {
		old       string
		new       string
		parallel  bool
		deadlines bool
	}{
		{old: `"auto"`, new: `"always"`, deadlines: true},
		{old: `"hedge":`, new: `"other":3,"hedge":`, deadlines: true},
		{old: "240", new: "0", parallel: true},
		{old: "240", new: "153722868", parallel: true},
		{old: "true", new: "null", parallel: true},
	} {
		defaults, err := sidecarAgentDefaultsOf(strings.Replace(testAgentDefaults, test.old, test.new, 1))
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, []bool{defaults.parallel != nil, defaults.deadlines != nil}, []bool{test.parallel, test.deadlines})
	}
	defaults, err = sidecarAgentDefaultsOf(strings.Replace(testAgentDefaults, "ae37e6b4-e2c9-4dce-b055-53f1818bc4dc", sidecar.Id{}.String(), 1))
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, defaults.writable, false)
}

func TestSidecarAgentDigestAndApprovalsOfTheCoresAnswer(t *testing.T) {
	review := func(weekly string) string {
		return `{` + weekly + `"cursor":"` + strings.Repeat("0", 64) + `","questions":0,"work":0,"problems":0,"amber":false,"groups":[]}`
	}
	for word, digest := range map[string]*sidecarAgentDigest{
		"": {},
		`"weekly":{"day":0,"hour":8,"minute":0},`:           {on: true, hour: 8},
		`"weekly":{"day":0,"hour":24,"minute":1},`:          nil,
		`"weekly":{"day":0,"hour":8},`:                      nil,
		`"weekly":{"day":0,"hour":8,"minute":0,"other":1},`: nil,
	} {
		read, err := sidecarAgentDigestOf(review(word))
		connect.AssertEqual(t, err == nil, digest != nil)
		connect.AssertEqual(t, read, digest)
	}
	if _, err := sidecarAgentDigestOf(""); err == nil {
		t.Error("no review is no digest that is off")
	}
	policy := `{"repository":"pkg","target":"main","remote":"origin","destination":"e/p","practice":"merge","standing":true}`
	approvals, err := sidecarAgentApprovalsOf("[" + policy + "]")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, approvals, newTestAgentSettingsSource().approvalRows)
	// one that names its approval is that approval alone
	approvals, err = sidecarAgentApprovalsOf("[" + strings.Replace(policy, `"standing":true`, `"standing":true,"approval_id":"a1","allowed_ms":7`, 1) + "]")
	connect.AssertEqual(t, err, nil)
	named := newTestAgentSettingsSource().approvalRows[0]
	named.approvalId, named.allowedMs = "a1", 7
	connect.AssertEqual(t, approvals, []sidecarAgentApproval{named})
	connect.AssertEqual(t, named.key() == newTestAgentSettingsSource().approvalRows[0].key(), false)
	for _, bad := range []string{
		policy + "," + policy, strings.Replace(policy, `"merge"`, `"squash"`, 1), strings.Replace(policy, `"pkg"`, `" "`, 1),
		strings.Replace(policy, `"main"`, `"ma\nin"`, 1), strings.Replace(policy, `"standing":true`, `"standing":true,"other":1`, 1),
		strings.Replace(policy, `"remote":"origin",`, "", 1),
	} {
		if _, err := sidecarAgentApprovalsOf("[" + bad + "]"); err == nil {
			t.Errorf("taken: %s", bad)
		}
	}
}

func TestSidecarAgentFoldersOfOneRegistration(t *testing.T) {
	paths := []string{"/member/work", "/member/reports"}
	read := func() ([]string, error) { return paths, nil }
	coverage := func(word string) func() ([]sidecar.ThreadFolderCoverage, error) {
		return func() ([]sidecar.ThreadFolderCoverage, error) {
			rows := []sidecar.ThreadFolderCoverage{}
			return rows, json.Unmarshal([]byte(word), &rows)
		}
	}
	// each count and warning with its own folder
	folders, err := sidecarAgentFoldersOf(read, coverage(`[
		{"path":"/member/reports","state":"ready","files":8,"repositories":1,"warning":"periodic"},
		{"path":"/member/work","state":"indexing"}
	]`))
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, folders, []sidecarAgentFolder{
		{path: "/member/work", state: SidecarAgentFolderIndexing},
		{path: "/member/reports", state: SidecarAgentFolderReady, fileCount: 8, repositoryCount: 1, warning: SidecarAgentFolderPeriodic},
	})
	// no watcher, or one that tells of other folders: no count is shown, and the
	// folders still can be removed
	unknown := []sidecarAgentFolder{{path: "/member/work", state: SidecarAgentFolderUnavailable}, {path: "/member/reports", state: SidecarAgentFolderUnavailable}}
	for _, read := range []func() ([]sidecar.ThreadFolderCoverage, error){
		func() ([]sidecar.ThreadFolderCoverage, error) { return nil, errors.New("lost watcher") },
		coverage(`[]`),
		coverage(`[{"path":"/member/work","state":"ready","files":1,"repositories":0},{"path":"/other","state":"ready","files":1,"repositories":0}]`),
	} {
		folders, err := sidecarAgentFoldersOf(func() ([]string, error) { return paths, nil }, read)
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, folders, unknown)
	}
	// they changed on the way
	reads := 0
	_, err = sidecarAgentFoldersOf(func() ([]string, error) {
		reads += 1
		return paths[:reads], nil
	}, coverage(`[{"path":"/member/work","state":"indexing"}]`))
	connect.AssertEqual(t, err != nil, true)
	// nothing is asked of the watcher where nothing is watched
	folders, err = sidecarAgentFoldersOf(func() ([]string, error) { return nil, nil }, func() ([]sidecar.ThreadFolderCoverage, error) {
		t.Error("asked")
		return nil, nil
	})
	connect.AssertEqual(t, []any{err == nil, len(folders)}, []any{true, 0})
	for _, bad := range []string{"/member/../work", "/member//work", "/member/.", "/", "file:///member", "/member/\u0007"} {
		word, _ := json.Marshal([]string{bad})
		if _, err := sidecarAgentPathsOf(string(word)); err == nil {
			t.Errorf("taken: %s", bad)
		}
	}
	if _, err := sidecarAgentPathsOf(`["/member","/member"]`); err == nil {
		t.Error("a folder twice")
	}
}
