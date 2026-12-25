//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_program_notices_view_controller.go -- when a program the member asked
// about finished (DESIGN-UI T14, Q-UI-99), and when a program's schedule failed or
// paused on this device, which is told to every member (DESIGN-COMPUTE 29.10): one
// system notification for each, whose words the app writes in the person's language.
//
//   - A finish is told once. The app calls Told after the system took the
//     notification; until then the same notice, with the same key, is given again,
//     so one that the app didn't live to show is not lost.
//   - A notice names the program, and nothing of its goal, its steps or its text.

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Why a program is told of (SidecarProgramNotice.Reason).
const (
	SidecarProgramNoticeDone    = "goal_done"
	SidecarProgramNoticeStopped = "stopped"
	SidecarProgramNoticeFailed  = "failed"
	// a scheduled run failed after one that didn't. The schedule goes on
	SidecarProgramNoticeScheduleFailed = "schedule_failed"
	// a schedule runs no more until the person has done what its program says
	// (SidecarProgramTimes.PausedFor)
	SidecarProgramNoticeSchedulePaused = "schedule_paused"
)

// Whether a notice for reason can be shown, and is about the program's schedule. A
// newer core's reason waits for an app that has words for it.
func sidecarProgramNoticeKnown(reason string) (known bool, ofSchedule bool) {
	switch reason {
	case SidecarProgramNoticeDone, SidecarProgramNoticeStopped, SidecarProgramNoticeFailed:
		return true, false
	case SidecarProgramNoticeScheduleFailed, SidecarProgramNoticeSchedulePaused:
		return true, true
	}
	return false, false
}

// A program that finished, or whose schedule needs the person. Immutable.
type SidecarProgramNotice struct {
	// names the notification
	Key       string `json:"key"`
	ProgramId string `json:"program_id"`
	// what opens the run (T10). AgentId is "" where it is about the schedule: that
	// opens the program (T14), whose schedule says why
	RunId   string `json:"run_id"`
	AgentId string `json:"agent_id"`
	// untrusted, "" where it could not be read: say that a program finished
	Name string `json:"name"`
	// a SidecarProgramNotice* value
	Reason string `json:"reason"`

	notice *sidecar.ProgramFinishNotice
}

type SidecarProgramNoticeList struct {
	exportedList[*SidecarProgramNotice]
}

func NewSidecarProgramNoticeList() *SidecarProgramNoticeList {
	return &SidecarProgramNoticeList{
		exportedList: *newExportedList[*SidecarProgramNotice](),
	}
}

// What the app's notifier shows. Immutable.
type SidecarProgramNoticesSnapshot struct {
	Version int64                     `json:"version"`
	Notices *SidecarProgramNoticeList `json:"notices"`
}

type SidecarProgramNoticesListener interface {
	ProgramNoticesChanged()
}

// Where the finishes come from. Each method but follow runs off the view's
// goroutine.
type sidecarProgramNoticesSource interface {
	sidecarViewMember
	// settles the finishes that were told, then the ones that still wait
	finishes(ctx context.Context, told []*sidecar.ProgramFinishNotice) ([]*sidecar.ProgramFinishNotice, error)
	// the program's name, "" for none
	name(ctx context.Context, programId string) string
	follow(finished func()) Sub
}

// The snapshot's state. Immutable.
type sidecarProgramNoticesState struct {
	read    sidecarRead
	notices []*SidecarProgramNotice
}

type SidecarProgramNoticesViewController struct {
	*sidecarView[sidecarProgramNoticesState]
	source sidecarProgramNoticesSource
	reader *sidecarReader[sidecarProgramNoticesState, []*SidecarProgramNotice]
	// those the app told, by key, until the core has them settled: whether that is on
	// its way
	told    map[string]bool
	settles sidecarViewSends
}

// Opens the finishes of the programs that the member signed in to api asked to be
// told of.
func (self *Sidecar) OpenProgramNoticesViewController(api *Api) *SidecarProgramNoticesViewController {
	source := &sidecarProgramNoticesCoreSource{sidecarViewMember: newSidecarViewMember(self, api), programs: self.Programs()}
	return newSidecarProgramNoticesViewController(self.ctx, source, defaultSidecarViewSettings())
}

func newSidecarProgramNoticesViewController(
	ownerCtx context.Context,
	source sidecarProgramNoticesSource,
	viewSettings *sidecarViewSettings,
) *SidecarProgramNoticesViewController {
	self := &SidecarProgramNoticesViewController{source: source, told: map[string]bool{}}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarProgramNoticesState{}, sidecarViewHooks[sidecarProgramNoticesState]{
		member: source,
		left: func(state *sidecarProgramNoticesState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			if self.checkMember() {
				self.keep(source.follow(func() {
					self.do(func() { self.reader.ask(false) })
				}))
			}
			self.reader.ask(false)
		},
	})
	self.reader = &sidecarReader[sidecarProgramNoticesState, []*SidecarProgramNotice]{
		view:   self.sidecarView,
		readOf: func(state *sidecarProgramNoticesState) *sidecarRead { return &state.read },
		read:   self.read,
		set:    self.set,
	}
	return self
}

func (self *SidecarProgramNoticesViewController) AddListener(listener SidecarProgramNoticesListener) Sub {
	return self.listen(listener.ProgramNoticesChanged)
}

func (self *SidecarProgramNoticesViewController) GetSnapshot() *SidecarProgramNoticesSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarProgramNoticesSnapshot{Version: version, Notices: NewSidecarProgramNoticeList()}
	snapshot.Notices.addAll(state.notices...)
	return snapshot
}

func (self *SidecarProgramNoticesViewController) read(ctx context.Context) ([]*SidecarProgramNotice, error) {
	finishes, err := self.source.finishes(ctx, nil)
	if err != nil {
		return nil, err
	}
	names := map[sidecar.Id]string{}
	notices := []*SidecarProgramNotice{}
	for _, one := range finishes {
		if one == nil || one.ProgramId == (sidecar.Id{}) || one.RunId == (sidecar.Id{}) {
			continue
		}
		reason, agentId := string(one.Reason), ""
		known, ofSchedule := sidecarProgramNoticeKnown(reason)
		if !known || !ofSchedule && one.AgentId == (sidecar.Id{}) {
			continue
		}
		if !ofSchedule {
			agentId = one.AgentId.String()
		}
		name, ok := names[one.ProgramId]
		if !ok {
			name = self.source.name(ctx, one.ProgramId.String())
			names[one.ProgramId] = name
		}
		notices = append(notices, &SidecarProgramNotice{
			Key:       fmt.Sprintf("%s %s %d", one.RunId, reason, one.GoalRevision),
			ProgramId: one.ProgramId.String(), RunId: one.RunId.String(), AgentId: agentId,
			Name: name, Reason: reason, notice: one,
		})
	}
	// the core gives them in no order: each keeps its place
	slices.SortFunc(notices, func(a *SidecarProgramNotice, b *SidecarProgramNotice) int { return strings.Compare(a.Key, b.Key) })
	return slices.CompactFunc(notices, func(a *SidecarProgramNotice, b *SidecarProgramNotice) bool { return a.Key == b.Key }), nil
}

// Sets the finishes that were read, without those the app told.
func (self *SidecarProgramNoticesViewController) set(state *sidecarProgramNoticesState, notices []*SidecarProgramNotice) bool {
	waits := map[string]bool{}
	next := []*SidecarProgramNotice{}
	for _, one := range notices {
		waits[one.Key] = true
		if settling, told := self.told[one.Key]; !told {
			next = append(next, one)
		} else if !settling {
			// it could not be settled before
			self.do(func() { self.settle(one) })
		}
	}
	maps.DeleteFunc(self.told, func(key string, settling bool) bool { return !waits[key] && !settling })
	state.notices = next
	return len(next) == 0
}

// The system has the notification of key, or the person turned its kind off: it
// is not given again.
func (self *SidecarProgramNoticesViewController) Told(key string) {
	self.do(func() {
		state := self.current()
		i := slices.IndexFunc(state.notices, func(one *SidecarProgramNotice) bool { return one.Key == key })
		if i < 0 {
			return
		}
		notice := state.notices[i]
		self.change(func(state *sidecarProgramNoticesState) {
			state.notices = slices.DeleteFunc(slices.Clone(state.notices), func(one *SidecarProgramNotice) bool { return one.Key == key })
			state.read.empty = len(state.notices) == 0
		})
		self.settle(notice)
	})
}

func (self *SidecarProgramNoticesViewController) settle(notice *SidecarProgramNotice) {
	if self.told[notice.Key] {
		return
	}
	self.told[notice.Key] = true
	sidecarViewSend(self.sidecarView, &self.settles, func(ctx context.Context) (bool, error) {
		_, err := self.source.finishes(ctx, []*sidecar.ProgramFinishNotice{notice.notice})
		return true, err
	}, func(_ bool, err error) {
		// told all the same. The next read says whether the core has it
		self.told[notice.Key] = false
	})
}

// The finishes of the person's programs on this device's core or its daemon.
type sidecarProgramNoticesCoreSource struct {
	sidecarViewMember
	programs *SidecarPrograms
}

func (self *sidecarProgramNoticesCoreSource) finishes(ctx context.Context, told []*sidecar.ProgramFinishNotice) ([]*sidecar.ProgramFinishNotice, error) {
	finishes, err := self.programs.finishesWithCtx(ctx, told)
	return finishes, sidecarProgramsActed(err)
}

func (self *sidecarProgramNoticesCoreSource) name(ctx context.Context, programId string) string {
	encoded, err := self.programs.showWithCtx(ctx, programId)
	if err != nil {
		return ""
	}
	page := newSidecarProgramPage([]byte(encoded), programId, time.Now())
	if page == nil {
		return ""
	}
	return page.Row.Name
}

func (self *sidecarProgramNoticesCoreSource) follow(finished func()) Sub {
	return self.programs.followFinishes(finished)
}
