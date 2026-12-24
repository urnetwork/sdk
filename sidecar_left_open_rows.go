//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_left_open_rows.go -- what is left open, as its screens show it (DESIGN-UI.md's T35 to T37).

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// A group's kind. Keep these untyped so gomobile exports them on every app platform.
const (
	// on the person, and in no folder: what runs ask, the problems they report
	SidecarLeftOpenWaiting = "waiting"
	// the work of one folder or repository
	SidecarLeftOpenRepository = "repository"
	// what the first scan of a folder found that is from before it
	SidecarLeftOpenBacklog = "backlog"
	// on a reviewer, a check or another project
	SidecarLeftOpenOthers = "others"
	// closed in the last days, and dropped, which can be restored
	SidecarLeftOpenClosed  = "closed"
	SidecarLeftOpenDropped = "dropped"
)

// An item's kind.
const (
	SidecarLeftOpenQuestion = "question"
	SidecarLeftOpenWork     = "work"
	SidecarLeftOpenProblem  = "problem"
)

// An item's state.
const (
	SidecarLeftOpenStateOpen      = "open"
	SidecarLeftOpenStateFinishing = "finishing"
	// its branch or folder went, and nothing shows that it was merged
	SidecarLeftOpenStateGone     = "gone"
	SidecarLeftOpenStateFinished = "finished"
	SidecarLeftOpenStateDropped  = "dropped"
)

// What an item's own page is, when it is not decided here.
const (
	SidecarLeftOpenPagePrivacy = "privacy"
	SidecarLeftOpenPageEditor  = "editor"
)

// One item. Its texts are of agents, folders and hosts: data, never markup. Immutable.
type SidecarLeftOpenRow struct {
	Key string `json:"key"`
	// rises when anything of it changes
	Version int64 `json:"version"`
	// of its content: an action names the one that was shown
	Revision string `json:"revision"`
	GroupKey string `json:"group_key"`
	// SidecarLeftOpenQuestion, SidecarLeftOpenWork or SidecarLeftOpenProblem
	Kind string `json:"kind"`
	// what it is of its kind, the core's name: "unmerged", "stash", "pull_request", "change" for one of jj's. What can be done with it is
	// in the Can fields alone: no app decides it by this name
	What string `json:"what"`
	// a SidecarLeftOpenState* value
	State string `json:"state"`
	Title string `json:"title"`
	// its words are of a run that read content from outside
	Untrusted bool `json:"untrusted"`
	// "person", "reviewer", "ci" or "upstream"
	WaitsOn string `json:"waits_on"`
	// it has waited on the person too long
	Amber bool `json:"amber"`
	// since when it waits on the person, 0 when it does not
	SinceMillis int64 `json:"since_millis"`
	// when it closed and by what, the core's name. A waiting action that the person dropped ends as "taken_back", or as
	// "started" where it had begun before
	ClosedMillis int64  `json:"closed_millis"`
	ClosedBy     string `json:"closed_by"`
	// the person dropped the action here, and the device it waits on hasn't confirmed that yet
	DropUnconfirmed bool `json:"drop_unconfirmed"`
	// how long it can be restored
	RestoreUntilMillis int64 `json:"restore_until_millis"`

	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// where it is from: "run", "session" or "folder", and the run's agent, the session's harness or the folder
	FromKind string `json:"from_kind"`
	FromName string `json:"from_name"`
	RunId    string `json:"run_id"`
	AgentId  string `json:"agent_id"`
	// the runs that reported a problem
	RunCount int `json:"run_count"`

	CanFinish    bool `json:"can_finish"`
	CanDrop      bool `json:"can_drop"`
	CanRestore   bool `json:"can_restore"`
	CanRecommend bool `json:"can_recommend"`
	// a SidecarLeftOpenPage* value for one that is decided on its own page, "" for none
	PageId string `json:"page_id"`

	openedMillis int64
	// an agent waits for the answer now
	isLive bool
}

func (self *SidecarLeftOpenRow) rowKey() string {
	return self.Key
}

func (self *SidecarLeftOpenRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarLeftOpenRowList struct {
	exportedList[*SidecarLeftOpenRow]
}

func NewSidecarLeftOpenRowList() *SidecarLeftOpenRowList {
	return &SidecarLeftOpenRowList{
		exportedList: *newExportedList[*SidecarLeftOpenRow](),
	}
}

// One item with all that is known of it. Immutable.
type SidecarLeftOpenItem struct {
	Row *SidecarLeftOpenRow `json:"row"`
	// why it is open, and what its record says comes next
	Why      string      `json:"why"`
	Next     string      `json:"next"`
	Standing string      `json:"standing"`
	Closed   string      `json:"closed"`
	Worktree string      `json:"worktree"`
	Paths    *StringList `json:"paths"`
	RunIds   *StringList `json:"run_ids"`
}

// A group of the list, in the list's order. Immutable.
type SidecarLeftOpenGroup struct {
	Key string `json:"key"`
	// SidecarLeftOpenWaiting and its like
	Kind string `json:"kind"`
	// the folder or repository, and the program it is worked on in, "" for none
	Repository string `json:"repository"`
	ProgramId  string `json:"program_id"`
	// its items, and those the rows are limited to
	RowCount   int `json:"row_count"`
	MatchCount int `json:"match_count"`
	// how many Finish all takes, 0 for none
	FinishCount int `json:"finish_count"`
	// the whole group can be dropped at once
	CanDropAll bool `json:"can_drop_all"`

	// the core's name for a backlog
	backlog string
}

type SidecarLeftOpenGroupList struct {
	exportedList[*SidecarLeftOpenGroup]
}

func NewSidecarLeftOpenGroupList() *SidecarLeftOpenGroupList {
	return &SidecarLeftOpenGroupList{
		exportedList: *newExportedList[*SidecarLeftOpenGroup](),
	}
}

// An item as it was read. Immutable.
type sidecarLeftOpenItem struct {
	row      SidecarLeftOpenRow
	why      string
	next     string
	standing string
	closed   string
	worktree string
	paths    []string
	runIds   []string
	// the program whose runs reported a problem
	programId string
}

func (self *sidecarLeftOpenItem) isOpen() bool {
	switch self.row.State {
	case SidecarLeftOpenStateOpen, SidecarLeftOpenStateGone, SidecarLeftOpenStateFinishing:
		return true
	}
	return false
}

func (self *sidecarLeftOpenItem) shown() *SidecarLeftOpenItem {
	row := self.row
	item := &SidecarLeftOpenItem{
		Row:      &row,
		Why:      self.why,
		Next:     self.next,
		Standing: self.standing,
		Closed:   self.closed,
		Worktree: self.worktree,
		Paths:    NewStringList(),
		RunIds:   NewStringList(),
	}
	item.Paths.addAll(self.paths...)
	item.RunIds.addAll(self.runIds...)
	return item
}

// All that is left open, as one read of it says. Immutable.
type sidecarLeftOpenAnswer struct {
	questionCount int
	workCount     int
	problemCount  int
	amber         bool
	// the reminder that is shown as unread, "" for none
	notice string
	groups []*SidecarLeftOpenGroup
	items  []*sidecarLeftOpenItem

	// counted once, by settle
	waitingCount int
	closedCount  int
	droppedCount int
	finishCount  int
	byKey        map[string]*sidecarLeftOpenItem
}

// Counts the items, before the answer is shown. Once.
func (self *sidecarLeftOpenAnswer) settle() {
	self.byKey = map[string]*sidecarLeftOpenItem{}
	for _, item := range self.items {
		self.byKey[item.row.Key] = item
		switch {
		case item.row.State == SidecarLeftOpenStateFinished:
			self.closedCount += 1
		case item.row.State == SidecarLeftOpenStateDropped:
			self.droppedCount += 1
		case item.row.WaitsOn == "person":
			self.waitingCount += 1
		}
		if item.finishesInBatch() {
			self.finishCount += 1
		}
	}
}

func (self *sidecarLeftOpenAnswer) item(key string) *sidecarLeftOpenItem {
	if self == nil {
		return nil
	}
	return self.byKey[key]
}

func (self *sidecarLeftOpenAnswer) group(key string) *SidecarLeftOpenGroup {
	if self == nil {
		return nil
	}
	for _, group := range self.groups {
		if group.Key == key {
			return group
		}
	}
	return nil
}

// How a group's kinds follow one another: what waits on the person first.
var sidecarLeftOpenGroupOrder = []string{
	SidecarLeftOpenWaiting, SidecarLeftOpenRepository, SidecarLeftOpenBacklog, SidecarLeftOpenOthers, SidecarLeftOpenClosed, SidecarLeftOpenDropped,
}

// A group's key is its kind, its program and its folder, so its order is known from the key alone. Only the folder can
// have a slash.
func sidecarLeftOpenGroupKey(kind string, programId string, name string) string {
	return kind + "/" + programId + "/" + name
}

func compareSidecarLeftOpenGroupKeys(a string, b string) int {
	if a == b {
		return 0
	}
	aKind, aRest, _ := strings.Cut(a, "/")
	bKind, bRest, _ := strings.Cut(b, "/")
	aIsLoose, bIsLoose := strings.HasPrefix(aRest, "/"), strings.HasPrefix(bRest, "/")
	if order := cmp.Compare(slices.Index(sidecarLeftOpenGroupOrder, aKind), slices.Index(sidecarLeftOpenGroupOrder, bKind)); order != 0 || aIsLoose == bIsLoose {
		return cmp.Or(order, cmp.Compare(aRest, bRest))
	}
	// a program's folders come before those of no program
	if bIsLoose {
		return -1
	}
	return 1
}

// The row that is shown first is the lesser: what an agent waits for now, other questions, then the rest, each the
// oldest first; and of what closed the newest first.
func compareSidecarLeftOpenShown(a *SidecarLeftOpenRow, b *SidecarLeftOpenRow) int {
	rank := func(row *SidecarLeftOpenRow) int {
		switch {
		case row.isLive:
			return 0
		case row.Kind == SidecarLeftOpenQuestion:
			return 1
		}
		return 2
	}
	if order := compareSidecarLeftOpenGroupKeys(a.GroupKey, b.GroupKey); order != 0 {
		return order
	}
	if a.ClosedMillis != 0 || b.ClosedMillis != 0 {
		return cmp.Or(cmp.Compare(b.ClosedMillis, a.ClosedMillis), cmp.Compare(a.Key, b.Key))
	}
	return cmp.Or(cmp.Compare(rank(a), rank(b)), cmp.Compare(a.openedMillis, b.openedMillis), cmp.Compare(a.Key, b.Key))
}

// For the list, whose newest end is its top.
func compareSidecarLeftOpenRows(a *SidecarLeftOpenRow, b *SidecarLeftOpenRow) int {
	return compareSidecarLeftOpenShown(b, a)
}

// Whether the row has the words, which are in lower case, in anything it shows.
func (self *sidecarLeftOpenItem) has(words string) bool {
	if words == "" {
		return true
	}
	row := &self.row
	for _, text := range []string{row.Title, row.Repository, row.Branch, row.DeviceName, row.FromName, self.why, self.next, self.worktree} {
		if strings.Contains(strings.ToLower(text), words) {
			return true
		}
	}
	return slices.ContainsFunc(self.paths, func(path string) bool { return strings.Contains(strings.ToLower(path), words) })
}

// What a row of a review is. Keep these untyped so gomobile exports them on every app platform.
const (
	// one branch that is finished, in Step, and what it takes
	SidecarLeftOpenEffectStep       = "step"
	SidecarLeftOpenEffectCommitFile = "commit_file"
	SidecarLeftOpenEffectCheck      = "check"
	SidecarLeftOpenEffectCommand    = "command"
	// one piece of work that is dropped or restored, in Loss, and what is in it
	SidecarLeftOpenEffectLoss        = "loss"
	SidecarLeftOpenEffectIgnoredFile = "ignored_file"
	SidecarLeftOpenEffectFile        = "file"
	SidecarLeftOpenEffectCommit      = "commit"
	SidecarLeftOpenEffectStash       = "stash"
	// the answer that is sent, whole
	SidecarLeftOpenEffectQuestion = "question"
	SidecarLeftOpenEffectChoice   = "choice"
	SidecarLeftOpenEffectOther    = "other"
)

// How a branch is finished, one of a review's rows (T36). Immutable.
type SidecarLeftOpenStep struct {
	Repository string `json:"repository"`
	Branch     string `json:"branch"`
	Tip        string `json:"tip"`
	Target     string `json:"target"`
	Base       string `json:"base"`
	// "merge", into Target and then pushed, or "pull_request"
	Practice    string `json:"practice"`
	Remote      string `json:"remote"`
	Destination string `json:"destination"`
	// where it runs, the core's words, and the session it runs in
	Where   string `json:"where"`
	Session string `json:"session"`
	// the branch is brought up to date first, and has a conflict to resolve
	Update   bool `json:"update"`
	Conflict bool `json:"conflict"`
	// it builds on the verified merge of this branch, "" for none
	AfterBranch string `json:"after_branch"`
	// the digest of the content that was reviewed, "" for none
	Content         string `json:"content"`
	CommitFileCount int    `json:"commit_file_count"`
	// this repository finishes without asking
	Standing bool `json:"standing"`
}

// What a drop takes away or a restore brings back, one of a review's rows (T37). Immutable.
type SidecarLeftOpenLoss struct {
	Title        string `json:"title"`
	Repository   string `json:"repository"`
	Branch       string `json:"branch"`
	Worktree     string `json:"worktree"`
	DeviceName   string `json:"device_name"`
	ArchiveBytes int64  `json:"archive_bytes"`
	// 0 when it is not archived yet
	RestoreUntilMillis int64 `json:"restore_until_millis"`
}

// One line of what a review does. Immutable.
type SidecarLeftOpenEffect struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarLeftOpenEffect* value
	Kind string `json:"kind"`
	// the path, the commit, the command, the check, or the question's and the answer's words
	Text        string `json:"text"`
	Description string `json:"description"`
	Preview     string `json:"preview"`
	ByteCount   int64  `json:"byte_count"`
	// of a file: "untracked", "staged", "unstaged" or "staged_unstaged", and whether it is that the file went
	Change  string               `json:"change"`
	Deleted bool                 `json:"deleted"`
	Step    *SidecarLeftOpenStep `json:"step"`
	Loss    *SidecarLeftOpenLoss `json:"loss"`

	place int
}

func sidecarLeftOpenEffectKey(place int) string {
	return "effect-" + strconv.Itoa(place)
}

func (self *SidecarLeftOpenEffect) rowKey() string {
	return self.Key
}

func (self *SidecarLeftOpenEffect) rowVersion() *int64 {
	return &self.Version
}

// For the list, whose newest end is its top.
func compareSidecarLeftOpenEffects(a *SidecarLeftOpenEffect, b *SidecarLeftOpenEffect) int {
	return cmp.Compare(b.place, a.place)
}

func (self *SidecarLeftOpenEffect) has(words string) bool {
	texts := []string{self.Text}
	if self.Step != nil {
		texts = append(texts, self.Step.Repository, self.Step.Branch)
	}
	if self.Loss != nil {
		texts = append(texts, self.Loss.Title, self.Loss.Repository, self.Loss.Branch, self.Loss.Worktree)
	}
	return slices.ContainsFunc(texts, func(text string) bool { return strings.Contains(strings.ToLower(text), words) })
}

type SidecarLeftOpenEffectList struct {
	exportedList[*SidecarLeftOpenEffect]
}

func NewSidecarLeftOpenEffectList() *SidecarLeftOpenEffectList {
	return &SidecarLeftOpenEffectList{
		exportedList: *newExportedList[*SidecarLeftOpenEffect](),
	}
}

// A fact of a review, the core's name for it, which the app words: "archived", "pull_open". Text is a name or words of
// others, Count what it counts.
type SidecarLeftOpenNote struct {
	Id    string `json:"id"`
	Text  string `json:"text"`
	Count int64  `json:"count"`
}

type SidecarLeftOpenNoteList struct {
	exportedList[*SidecarLeftOpenNote]
}

func NewSidecarLeftOpenNoteList() *SidecarLeftOpenNoteList {
	return &SidecarLeftOpenNoteList{
		exportedList: *newExportedList[*SidecarLeftOpenNote](),
	}
}
