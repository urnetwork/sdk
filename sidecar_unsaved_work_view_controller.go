//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_unsaved_work_view_controller.go -- what the agents in this browser made that stands nowhere else (DESIGN-UI
// T85). A browser keeps no folder: it goes with the tab, so ur.io says so where the run stands, and has the browser ask
// before the tab closes. It is saved by a copy of each file (T44), or a push of what is in a repository.
//
// The names are the files' own, and the texts stay in the file's page. Nothing tells of a file that was written, so it is
// looked at again and again while the page is shown; the core counts only what changed. A read that fails takes nothing
// back that was said before it.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarUnsavedWorkPollInterval = 2 * time.Second
	// how many times the length of a read the page rests after it
	sidecarUnsavedWorkRestCount = 10
)

type SidecarUnsavedWorkListener interface {
	UnsavedWorkChanged()
}

// What one session made. Immutable.
type SidecarUnsavedSession struct {
	// whose files these are, which opens one (T44), and its run
	AgentId string `json:"agent_id"`
	RunId   string `json:"run_id"`
	Name    string `json:"name"`
	// the files, by their paths, the first of them alone where there are very many
	Files     *StringList `json:"files"`
	FileCount int         `json:"file_count"`
	// the commits that no remote has
	CommitCount int `json:"commit_count"`
	// a repository couldn't be read, so there may be more
	Unread bool `json:"unread"`
}

type SidecarUnsavedSessionList struct {
	exportedList[*SidecarUnsavedSession]
}

func NewSidecarUnsavedSessionList() *SidecarUnsavedSessionList {
	return &SidecarUnsavedSessionList{
		exportedList: *newExportedList[*SidecarUnsavedSession](),
	}
}

// What the page draws. Immutable.
type SidecarUnsavedWorkSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the oldest session first; empty where nothing would go with the tab
	Sessions *SidecarUnsavedSessionList `json:"sessions"`
	// an agent works in this browser now, and may write while the page is hidden and told of nothing
	Running bool `json:"running"`
}

// The snapshot's state. Immutable.
type sidecarUnsavedWorkState struct {
	read     sidecarRead
	sessions []*SidecarUnsavedSession
	running  bool
}

type sidecarUnsavedWorkRead struct {
	sessions []*SidecarUnsavedSession
	running  bool
}

type SidecarUnsavedWorkViewController struct {
	*sidecarView[sidecarUnsavedWorkState]
	owner  *Sidecar
	reader *sidecarReader[sidecarUnsavedWorkState, *sidecarUnsavedWorkRead]
	waits  sidecarViewAsks
	// when the read that is out was asked for
	askedAt time.Time
}

// Opens the unsaved work of the member this browser is enrolled as. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenUnsavedWorkViewController(api *Api) *SidecarUnsavedWorkViewController {
	controller := &SidecarUnsavedWorkViewController{owner: self}
	controller.sidecarView = newSidecarView(self.ctx, defaultSidecarViewSettings(), sidecarUnsavedWorkState{}, sidecarViewHooks[sidecarUnsavedWorkState]{
		member: newSidecarViewMember(self, api),
		left:   func(state *sidecarUnsavedWorkState) { *state = sidecarUnsavedWorkState{} },
		start:  func() { controller.look(false) },
	})
	controller.reader = &sidecarReader[sidecarUnsavedWorkState, *sidecarUnsavedWorkRead]{
		view:   controller.sidecarView,
		readOf: func(state *sidecarUnsavedWorkState) *sidecarRead { return &state.read },
		read:   controller.read,
		set: func(state *sidecarUnsavedWorkState, answer *sidecarUnsavedWorkRead) bool {
			state.sessions, state.running = answer.sessions, answer.running
			return len(answer.sessions) == 0
		},
		done: func(error) { controller.again() },
	}
	return controller
}

func (self *SidecarUnsavedWorkViewController) AddListener(listener SidecarUnsavedWorkListener) Sub {
	return self.listen(listener.UnsavedWorkChanged)
}

func (self *SidecarUnsavedWorkViewController) GetSnapshot() *SidecarUnsavedWorkSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarUnsavedWorkSnapshot{Version: version, Read: state.read.snapshot(), Sessions: NewSidecarUnsavedSessionList(), Running: state.running}
	for _, session := range state.sessions {
		snapshot.Sessions.Add(session)
	}
	return snapshot
}

// Reads it now, as the person asks after a read that failed.
func (self *SidecarUnsavedWorkViewController) Refresh() {
	self.do(func() { self.look(true) })
}

func (self *SidecarUnsavedWorkViewController) look(asked bool) {
	if self.checkMember() {
		self.askedAt = time.Now()
		self.reader.ask(asked)
	}
}

// Reads it again in a while, as long as the page is there. A count that takes long is made less often.
func (self *SidecarUnsavedWorkViewController) again() {
	wait := max(sidecarUnsavedWorkPollInterval, sidecarUnsavedWorkRestCount*time.Since(self.askedAt))
	self.asking(true, func() {
		sidecarViewAsk(self.sidecarView, &self.waits, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, wait)
		}, func(_ bool, err error) {
			if err == nil {
				self.look(false)
			}
		})
	})
}

func (self *SidecarUnsavedWorkViewController) read(ctx context.Context) (*sidecarUnsavedWorkRead, error) {
	page, err := sidecarPageHarnessOf(self.owner)
	if err != nil {
		return nil, err
	}
	held, err := page.harness.MemoryWork(ctx)
	if err != nil {
		return nil, err
	}
	answer := &sidecarUnsavedWorkRead{}
	for _, agent := range page.harness.Agents() {
		answer.running = answer.running || agent.Running()
	}
	for _, one := range held {
		answer.sessions = append(answer.sessions, sidecarUnsavedSessionOf(one))
	}
	return answer, nil
}

func sidecarUnsavedSessionOf(held *sidecar.HarnessMemorySession) *SidecarUnsavedSession {
	session := &SidecarUnsavedSession{AgentId: held.AgentId.String(), RunId: held.RunId.String(), Name: sidecarShownText(held.Name), Files: NewStringList(),
		FileCount: held.FileCount, CommitCount: held.CommitCount, Unread: held.Unread}
	for _, name := range held.Files {
		session.Files.Add(name)
	}
	return session
}
