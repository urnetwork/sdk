//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The finishes that wait. Safe for concurrent use.
type testProgramNoticesSource struct {
	stateLock sync.Mutex
	left      bool
	held      []*sidecar.ProgramFinishNotice
	err       error
	heard     func()
	settled   []string
	nameCount int
}

func testProgramNoticeId(value string) sidecar.Id {
	id, err := sidecar.ParseId(value)
	if err != nil {
		panic(err)
	}
	return id
}

func testProgramFinish(run int, reason string, goalRevision uint64) *sidecar.ProgramFinishNotice {
	return &sidecar.ProgramFinishNotice{
		ProgramId: testProgramNoticeId(testProgramId(1)), RunId: testProgramNoticeId(testProgramId(run)), AgentId: testProgramNoticeId(testProgramId(9)),
		Reason: sidecar.ProgramFinishReason(reason), GoalRevision: goalRevision,
	}
}

func (self *testProgramNoticesSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testProgramNoticesSource) finishes(ctx context.Context, told []*sidecar.ProgramFinishNotice) ([]*sidecar.ProgramFinishNotice, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return nil, self.err
	}
	for _, one := range told {
		self.settled = append(self.settled, one.RunId.String())
		self.held = slices.DeleteFunc(slices.Clone(self.held), func(held *sidecar.ProgramFinishNotice) bool { return *held == *one })
	}
	return slices.Clone(self.held), nil
}

func (self *testProgramNoticesSource) name(ctx context.Context, programId string) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nameCount += 1
	return "Report"
}

func (self *testProgramNoticesSource) follow(finished func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.heard = finished
	return newSub(func() {})
}

func (self *testProgramNoticesSource) change(set func(source *testProgramNoticesSource)) {
	heard := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		set(self)
		return self.heard
	}()
	if heard != nil {
		heard()
	}
}

type testProgramNoticesApp struct {
	*sidecarTestApp[SidecarProgramNoticesSnapshot]
	vc *SidecarProgramNoticesViewController
}

func newTestProgramNoticesApp(t *testing.T, ownerCtx context.Context, source *testProgramNoticesSource) *testProgramNoticesApp {
	t.Helper()
	vc := newSidecarProgramNoticesViewController(ownerCtx, source, defaultSidecarViewSettings())
	self := &testProgramNoticesApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarProgramNoticesSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarProgramNoticesSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarProgramNoticesSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testProgramNoticesApp) ProgramNoticesChanged() {
	self.changed()
}

func (self *testProgramNoticesApp) settle() []string {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	shown := []string{}
	for _, one := range self.vc.GetSnapshot().Notices.getAll() {
		shown = append(shown, one.Name+" "+one.Reason)
	}
	return shown
}

// Each finish once, by a key that stays, until it was told.
func TestProgramNoticesAreToldOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		done, failed := testProgramFinish(21, SidecarProgramNoticeDone, 3), testProgramFinish(22, SidecarProgramNoticeFailed, 0)
		source := &testProgramNoticesSource{held: []*sidecar.ProgramFinishNotice{
			failed, done, done, testProgramFinish(23, "another", 0), {Reason: sidecar.ProgramFinishReasonStopped},
		}}
		app := newTestProgramNoticesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, []string{"Report goal_done", "Report failed"}, app.settle())
		connect.AssertEqual(t, 1, source.nameCount)
		keys := []string{app.vc.GetSnapshot().Notices.Get(0).Key, app.vc.GetSnapshot().Notices.Get(1).Key}

		app.vc.Told(keys[0])
		app.vc.Told(keys[0])
		app.vc.Told("another")
		connect.AssertEqual(t, []string{"Report failed"}, app.settle())
		connect.AssertEqual(t, []string{testProgramId(21)}, source.settled)

		// the settling is lost: it is not told again, and is settled with the next read
		source.change(func(source *testProgramNoticesSource) { source.err = &sidecarReadError{offline: true} })
		app.vc.Told(keys[1])
		connect.AssertEqual(t, 0, len(app.settle()))
		source.change(func(source *testProgramNoticesSource) { source.err = nil })
		connect.AssertEqual(t, 0, len(app.settle()))
		connect.AssertEqual(t, []string{testProgramId(21), testProgramId(22)}, source.settled)

		// a second goal of the run is one of its own
		source.change(func(source *testProgramNoticesSource) {
			source.held = []*sidecar.ProgramFinishNotice{testProgramFinish(21, SidecarProgramNoticeDone, 4)}
		})
		connect.AssertEqual(t, []string{"Report goal_done"}, app.settle())
	})
}

// Another person's sign-in is told nothing.
func TestProgramNoticesAreTheMembers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testProgramNoticesSource{held: []*sidecar.ProgramFinishNotice{testProgramFinish(21, SidecarProgramNoticeStopped, 0)}}
		app := newTestProgramNoticesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, 1, len(app.settle()))
		source.change(func(source *testProgramNoticesSource) { source.left = true })
		connect.AssertEqual(t, 0, len(app.settle()))
	})
}

func TestProgramNoticesCostLittle(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testProgramNoticesSource{}
		for i := range 100 {
			source.held = append(source.held, testProgramFinish(100+i, SidecarProgramNoticeDone, 1))
		}
		app := newTestProgramNoticesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, 100, len(app.settle()))
		connect.AssertEqual(t, 1, source.nameCount)
		started := time.Now()
		for _, one := range app.vc.GetSnapshot().Notices.getAll() {
			app.vc.Told(one.Key)
		}
		connect.AssertEqual(t, 0, len(app.settle()))
		connect.AssertEqual(t, 100, len(source.settled))
		if time.Minute < time.Since(started) {
			t.Fatal("settling waited")
		}
	})
}

// What the daemon is asked and answers.
type testProgramNoticesBackend struct {
	sidecarBackend
	calls  []string
	answer string
	err    error
}

func (self *testProgramNoticesBackend) network() string {
	return testProgramId(5)
}

func (self *testProgramNoticesBackend) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	encoded, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.calls = append(self.calls, fmt.Sprintf("%s %s %t", method, encoded, confirmed))
	if self.err != nil {
		return self.err
	}
	return json.Unmarshal([]byte(self.answer), result)
}

func TestProgramNoticesOfADaemon(t *testing.T) {
	ctx := context.Background()
	backend := &testProgramNoticesBackend{answer: `{"notify":true}`}
	programs := newSidecarPrograms(&sidecarComputeArgs{remote: backend})
	on, err := programs.notifyWithCtx(ctx, testProgramId(1), nil)
	connect.AssertEqual(t, true, on && err == nil)
	set := true
	on, err = programs.notifyWithCtx(ctx, testProgramId(1), &set)
	connect.AssertEqual(t, true, on && err == nil)
	network := fmt.Sprintf(`"network":%q,`, testProgramId(5))
	connect.AssertEqual(t, []string{
		fmt.Sprintf(`program.notify {%s"program":%q} false`, network, testProgramId(1)),
		fmt.Sprintf(`program.notify {%s"program":%q,"notify":true} true`, network, testProgramId(1)),
	}, backend.calls)

	// an answer without the switch is not that it is off
	backend.answer = `{}`
	_, err = programs.notifyWithCtx(ctx, testProgramId(1), nil)
	connect.AssertEqual(t, true, errors.Is(err, errSidecarProgramsRequest))
	_, err = programs.finishesWithCtx(ctx, nil)
	connect.AssertEqual(t, true, errors.Is(err, errSidecarProgramsRequest))

	backend.answer = fmt.Sprintf(`{"finishes":[{"program":%q,"run":%q,"agent":%q,"reason":"goal_done","goal_revision":3}]}`, testProgramId(1), testProgramId(21), testProgramId(9))
	finishes, err := programs.finishesWithCtx(ctx, []*sidecar.ProgramFinishNotice{testProgramFinish(21, SidecarProgramNoticeDone, 3)})
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, *testProgramFinish(21, SidecarProgramNoticeDone, 3), *finishes[0])
	connect.AssertEqual(t, fmt.Sprintf(`program.finishes {%s"acknowledge":[{"program":%q,"run":%q,"agent":%q,"reason":"goal_done","goal_revision":3}]} false`,
		network, testProgramId(1), testProgramId(21), testProgramId(9)), backend.calls[len(backend.calls)-1])
}

// A schedule's notice opens its program and names no agent. A run's own notice that
// names none isn't shown.
func TestProgramNoticesTellOfSchedules(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		ofSchedule := func(run int, reason string) *sidecar.ProgramFinishNotice {
			notice := testProgramFinish(run, reason, 0)
			notice.AgentId = sidecar.Id{}
			return notice
		}
		source := &testProgramNoticesSource{held: []*sidecar.ProgramFinishNotice{
			ofSchedule(21, SidecarProgramNoticeScheduleFailed), ofSchedule(22, SidecarProgramNoticeSchedulePaused), ofSchedule(23, SidecarProgramNoticeFailed),
		}}
		app := newTestProgramNoticesApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, []string{"Report schedule_failed", "Report schedule_paused"}, app.settle())
		first := app.vc.GetSnapshot().Notices.Get(0)
		connect.AssertEqual(t, []string{testProgramId(1), testProgramId(21), ""}, []string{first.ProgramId, first.RunId, first.AgentId})
		app.vc.Told(first.Key)
		connect.AssertEqual(t, []string{"Report schedule_paused"}, app.settle())
		connect.AssertEqual(t, []string{testProgramId(21)}, source.settled)
	})
}
