//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_blocked_view_controller.go -- Blocked senders (DESIGN-UI.md B25):
// every decision of the Block Wizard with what became of it, newest first, and
// Unblock. Changing one is a cleanup of its own (ShowChange,
// sidecar_mail_cleanup_view_controller.go).
//
// What the person's rule decided (sidecar_mail_rules_view_controller.go) is among
// them. It blocks nobody, so there is no Unblock: Keep instead keeps the list from
// the rule, or gives it back to it.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
)

// What became of a decision (SidecarMailBlocked.State), as the core says it. One
// that is not among these is shown as not known. Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailBlockedKept              = "kept"
	SidecarMailBlockedBlocked           = "blocked"
	SidecarMailBlockedUnblocked         = "unblocked"
	SidecarMailBlockedUnsubscribed      = "unsubscribed"
	SidecarMailBlockedUnsubscribeSent   = "unsubscribe_sent"
	SidecarMailBlockedUnsubscribeFailed = "unsubscribe_failed"
	SidecarMailBlockedPending           = "pending"
	SidecarMailBlockedQueued            = "queued"
	SidecarMailBlockedApproval          = "approval"
)

// Which decisions show (Filter). Keep these untyped so gomobile exports them on
// every app platform.
const (
	SidecarMailBlockedFilterAll       = ""
	SidecarMailBlockedFilterBlocked   = "blocked"
	SidecarMailBlockedFilterKept      = "kept"
	SidecarMailBlockedFilterUnblocked = "unblocked"
	// those of a rule, whatever came of them
	SidecarMailBlockedFilterRule = "rule"
)

// Called when the list changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailBlockedListener interface {
	MailBlockedChanged()
}

// One decision. Never logged.
type SidecarMailBlocked struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
	// list, spam, person or other
	Kind string `json:"kind"`
	// a SidecarMailBlocked* value, "" for one not known
	State string `json:"state"`
	// why the list was not asked to stop, "" for no failure
	FailureId  string `json:"failure_id"`
	TimeMillis int64  `json:"time_millis"`
	// where the person can stop the list themselves, or join it again: opened in
	// the browser on a tap, "" for none
	UnsubscribeUrl string `json:"unsubscribe_url"`
	SubscribeUrl   string `json:"subscribe_url"`
	// it can be unblocked. For a list say that it may not send again by itself
	CanUnblock bool `json:"can_unblock"`
	// the choice ShowChange is given, "" where it cannot be changed
	ChangeTo string `json:"change_to"`
	// the person's rule that decided it, a SidecarMailRule* id: "" for their own
	RuleId string `json:"rule_id"`
	// SubscribeUrl is there, to join the list again
	CanSubscribe bool `json:"can_subscribe"`
	// Keep works for it: with true where it is not Kept, and with false where it is
	CanKeep bool `json:"can_keep"`
	// the person keeps this list, and the rule leaves it alone
	Kept bool `json:"kept"`
	// what the last Unblock or Keep of it came to, nil for none
	Task *SidecarMailTask `json:"task"`
}

func (self *SidecarMailBlocked) rowKey() string {
	return self.Key
}

func (self *SidecarMailBlocked) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailBlockedList struct {
	exportedList[*SidecarMailBlocked]
}

func NewSidecarMailBlockedList() *SidecarMailBlockedList {
	return &SidecarMailBlockedList{
		exportedList: *newExportedList[*SidecarMailBlocked](),
	}
}

type SidecarMailBlockedSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the list is as the mailbox has it, so Unblock and a change work
	CanChange bool `json:"can_change"`
	// those of each kind of decision, whatever shows
	BlockedCount   int `json:"blocked_count"`
	KeptCount      int `json:"kept_count"`
	UnblockedCount int `json:"unblocked_count"`
	RuleCount      int `json:"rule_count"`
	// as many are blocked as can be: no more until one is unblocked. Oldest names
	// the first to look at
	Full     bool                    `json:"full"`
	MaxCount int                     `json:"max_count"`
	Oldest   *SidecarMailBlockedList `json:"oldest"`

	List *SidecarListWindow      `json:"list"`
	Rows *SidecarMailBlockedList `json:"rows"`
	// the rows are in the order of their filters, one after another
	Grouped   bool   `json:"grouped"`
	CanSearch bool   `json:"can_search"`
	Query     string `json:"query"`
	// a SidecarMailBlockedFilter* value
	Filter string `json:"filter"`
}

type sidecarMailBlockedSource interface {
	readBlockHistory(ctx context.Context) (*sidecarDeskBlockHistory, error)
	unblock(ctx context.Context, key string) error
	// Keeps a list of the rule's from it, or lets the rule decide on it anew.
	keepRuleList(ctx context.Context, key string, keep bool) error
}

type sidecarMailBlockedSettings struct {
	View *sidecarViewSettings
	// From this many on they are grouped, and from the second searched and shown
	// so many at a time (DESIGN-UI.md, Size-adaptive display).
	MediumCount int
	LargeCount  int
	// The most senders a mailbox blocks, the core's own bound: 5000.
	BlockedMaxCount int
	// The oldest blocks named when it is full: 3.
	OldestCount int
}

func defaultSidecarMailBlockedSettings() *sidecarMailBlockedSettings {
	return &sidecarMailBlockedSettings{
		View:            defaultSidecarViewSettings(),
		MediumCount:     13,
		LargeCount:      101,
		BlockedMaxCount: 5000,
		OldestCount:     3,
	}
}

type sidecarMailBlockedState struct {
	read    sidecarRead
	history *sidecarDeskBlockHistory
	tasks   map[string]sidecarMailTask
	rows    sidecarWindow[SidecarMailBlocked]
	query   string
	filter  string
	// how many of each filter
	counts map[string]int
}

// Blocked senders. Its methods return at once and are safe for concurrent use.
type SidecarMailBlockedViewController struct {
	*sidecarView[sidecarMailBlockedState]
	source   sidecarMailBlockedSource
	desk     *sidecarMailDesk
	settings *sidecarMailBlockedSettings

	// the view's goroutine's own
	reader   *sidecarReader[sidecarMailBlockedState, *sidecarDeskBlockHistory]
	sends    sidecarViewSends
	keeper   sidecarRowKeeper[SidecarMailBlocked]
	limit    int
	revision int64
}

func newSidecarMailBlockedViewController(
	ctx context.Context,
	source sidecarMailBlockedSource,
	desk *sidecarMailDesk,
	settings *sidecarMailBlockedSettings,
) *SidecarMailBlockedViewController {
	self := &SidecarMailBlockedViewController{
		source:   source,
		desk:     desk,
		settings: settings,
		limit:    settings.LargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailBlockedState{}, sidecarViewHooks[sidecarMailBlockedState]{
		member: desk.source,
		left: func(state *sidecarMailBlockedState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
	})
	self.reader = &sidecarReader[sidecarMailBlockedState, *sidecarDeskBlockHistory]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailBlockedState) *sidecarRead { return &state.read },
		read:   source.readBlockHistory,
		set: func(state *sidecarMailBlockedState, history *sidecarDeskBlockHistory) bool {
			state.history = history
			// what was done shows in the history itself
			state.tasks = maps.Clone(state.tasks)
			maps.DeleteFunc(state.tasks, func(key string, task sidecarMailTask) bool { return task.state == SidecarMailTaskDone })
			self.workOut(state)
			return len(history.entries) == 0
		},
	}
	return self
}

func (self *SidecarMailBlockedViewController) AddListener(listener SidecarMailBlockedListener) Sub {
	return self.listen(listener.MailBlockedChanged)
}

func (self *SidecarMailBlockedViewController) GetSnapshot() *SidecarMailBlockedSnapshot {
	return self.GetSnapshotSince(0)
}

// The list as it is now, its rows as what changed since the version the app
// holds; 0 for none.
func (self *SidecarMailBlockedViewController) GetSnapshotSince(version int64) *SidecarMailBlockedSnapshot {
	now, nowVersion, held := self.since(version)
	count := 0
	for _, each := range now.counts {
		count += each
	}
	snapshot := &SidecarMailBlockedSnapshot{
		Version:        nowVersion,
		Read:           now.read.snapshot(),
		CanChange:      now.canChange(),
		BlockedCount:   now.counts[SidecarMailBlockedFilterBlocked],
		KeptCount:      now.counts[SidecarMailBlockedFilterKept],
		UnblockedCount: now.counts[SidecarMailBlockedFilterUnblocked],
		RuleCount:      now.counts[SidecarMailBlockedFilterRule],
		MaxCount:       self.settings.BlockedMaxCount,
		Oldest:         NewSidecarMailBlockedList(),
		Rows:           NewSidecarMailBlockedList(),
		Grouped:        self.settings.MediumCount <= count,
		CanSearch:      self.settings.LargeCount <= count,
		Query:          now.query,
		Filter:         now.filter,
	}
	if now.history != nil && self.settings.BlockedMaxCount <= now.history.blockedCount {
		snapshot.Full = true
		for i := len(now.history.entries) - 1; 0 <= i && snapshot.Oldest.Len() < self.settings.OldestCount; i -= 1 {
			if entry := now.history.entries[i]; entry.filter() == SidecarMailBlockedFilterBlocked {
				snapshot.Oldest.Add(now.rowOf(entry))
			}
		}
	}
	var heldRows *sidecarWindow[SidecarMailBlocked]
	if held != nil {
		heldRows = &held.rows
	}
	snapshot.List = sidecarListWindowOf(&now.rows, heldRows, snapshot.Rows.Add)
	return snapshot
}

// Shows the senders whose name matches alone; "" for all.
func (self *SidecarMailBlockedViewController) Search(query string) {
	self.do(func() {
		self.limit = self.settings.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarMailBlockedState) {
			state.query = strings.TrimSpace(query)
			self.workOut(state)
		})
	})
}

// SetFilter for a page that opens this one: Rules shows its own.
func (self *SidecarMailBlockedViewController) Show(filter string) {
	self.SetFilter(filter)
}

// Shows the decisions of one kind: a SidecarMailBlockedFilter* value.
func (self *SidecarMailBlockedViewController) SetFilter(filter string) {
	self.do(func() {
		self.limit = self.settings.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarMailBlockedState) {
			state.filter = filter
			self.workOut(state)
		})
	})
}

func (self *SidecarMailBlockedViewController) LoadMore() {
	self.do(func() {
		if self.current().rows.hasOlder {
			self.limit += self.settings.LargeCount - 1
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

// Lets a sender's mail in again: the person confirmed it.
func (self *SidecarMailBlockedViewController) Unblock(key string) {
	self.do(func() {
		self.changeOne(key, func(row *SidecarMailBlocked) bool { return row.CanUnblock }, func(ctx context.Context) error {
			return self.source.unblock(ctx, key)
		})
	})
}

// Keeps a list that the rule decided on, which stops a request that has not left
// yet too; with false the rule may decide on it again.
func (self *SidecarMailBlockedViewController) Keep(key string, keep bool) {
	self.do(func() {
		self.changeOne(key, func(row *SidecarMailBlocked) bool { return row.CanKeep && row.Kept != keep }, func(ctx context.Context) error {
			return self.source.keepRuleList(ctx, key, keep)
		})
	})
}

// Changes the decision of key where its row offers it.
func (self *SidecarMailBlockedViewController) changeOne(key string, offers func(row *SidecarMailBlocked) bool, change func(ctx context.Context) error) {
	state := self.current()
	if !state.canChange() || !slices.ContainsFunc(state.history.entries, func(entry *sidecarDeskBlockEntry) bool {
		return entry.card.key == key && offers(state.rowOf(entry))
	}) {
		return
	}
	self.setTask(key, sidecarMailTask{state: SidecarMailTaskRunning})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, change(ctx)
	}, func(answered bool, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		self.setTask(key, sidecarMailTaskOf(err))
		// what stands, whatever came of it
		self.reader.ask(false)
	})
}

func (self *SidecarMailBlockedViewController) setTask(key string, task sidecarMailTask) {
	sidecarViewSet(self.sidecarView, func(state *sidecarMailBlockedState) {
		tasks := maps.Clone(state.tasks)
		if tasks == nil {
			tasks = map[string]sidecarMailTask{}
		}
		tasks[key] = task
		state.tasks = tasks
		self.workOut(state)
	})
}

func (self *SidecarMailBlockedViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
	})
}

func (self *SidecarMailBlockedViewController) start() {
	self.revision = self.desk.current().inboxRevision
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.reader.ask(false)
}

// The list that is to stop is asked in the background, and the mail says when
// something changed.
func (self *SidecarMailBlockedViewController) followDesk() {
	revision := self.desk.current().inboxRevision
	if revision == self.revision {
		return
	}
	self.revision = revision
	if history := self.current().history; history != nil && slices.ContainsFunc(history.entries, func(entry *sidecarDeskBlockEntry) bool {
		switch entry.state {
		case SidecarMailBlockedPending, SidecarMailBlockedQueued, SidecarMailBlockedApproval, SidecarMailBlockedUnsubscribeSent:
			return true
		}
		return false
	}) {
		self.reader.ask(false)
	}
}

func (self *sidecarMailBlockedState) canChange() bool {
	return self.history != nil && self.read.answered && !self.read.failed && !self.read.offline
}

func (self *sidecarDeskBlockEntry) filter() string {
	if self.ruleId != "" {
		return SidecarMailBlockedFilterRule
	}
	switch self.state {
	case SidecarMailBlockedKept:
		return SidecarMailBlockedFilterKept
	case SidecarMailBlockedUnblocked:
		return SidecarMailBlockedFilterUnblocked
	}
	// whatever became of asking the list, its mail is refused
	return SidecarMailBlockedFilterBlocked
}

func (self *sidecarMailBlockedState) rowOf(entry *sidecarDeskBlockEntry) *SidecarMailBlocked {
	row := &SidecarMailBlocked{
		Key: entry.card.key, Name: sidecarMailLine(entry.card.name), Kind: entry.card.kind, FailureId: entry.failureId,
		TimeMillis: entry.timeMillis, UnsubscribeUrl: sidecarMailWebsite(entry.unsubscribeUrl),
		SubscribeUrl: sidecarMailWebsite(entry.subscribeUrl), RuleId: entry.ruleId, Kept: entry.kept,
	}
	row.CanSubscribe = row.SubscribeUrl != ""
	switch entry.state {
	case SidecarMailBlockedKept, SidecarMailBlockedBlocked, SidecarMailBlockedUnblocked, SidecarMailBlockedUnsubscribed,
		SidecarMailBlockedUnsubscribeSent, SidecarMailBlockedUnsubscribeFailed, SidecarMailBlockedPending, SidecarMailBlockedQueued,
		SidecarMailBlockedApproval:
		row.State = entry.state
	}
	task, ok := self.tasks[entry.card.key]
	if ok && task.state != SidecarMailTaskDone {
		row.Task = task.snapshot()
	}
	if !task.running() && task.state != SidecarMailTaskDone {
		switch entry.filter() {
		case SidecarMailBlockedFilterKept:
			row.ChangeTo = SidecarMailCleanupBlock
		case SidecarMailBlockedFilterBlocked:
			row.CanUnblock = true
			row.ChangeTo = SidecarMailCleanupKeep
		case SidecarMailBlockedFilterRule:
			row.CanKeep = true
		}
	}
	return row
}

// Works out the rows that show, in a state that is being changed.
func (self *SidecarMailBlockedViewController) workOut(state *sidecarMailBlockedState) {
	entries := []*sidecarDeskBlockEntry{}
	if state.history != nil {
		entries = state.history.entries
	}
	counts := map[string]int{}
	for _, entry := range entries {
		counts[entry.filter()] += 1
	}
	large := self.settings.LargeCount <= len(entries)
	query := ""
	if large {
		query = strings.ToLower(state.query)
	}
	matching := make([]*sidecarDeskBlockEntry, 0, len(entries))
	for _, entry := range entries {
		if (state.filter == SidecarMailBlockedFilterAll || state.filter == entry.filter()) &&
			(query == "" || strings.Contains(strings.ToLower(entry.card.name), query)) {
			matching = append(matching, entry)
		}
	}
	if self.settings.MediumCount <= len(entries) {
		filters := []string{SidecarMailBlockedFilterBlocked, SidecarMailBlockedFilterKept, SidecarMailBlockedFilterUnblocked, SidecarMailBlockedFilterRule}
		slices.SortStableFunc(matching, func(a *sidecarDeskBlockEntry, b *sidecarDeskBlockEntry) int {
			return slices.Index(filters, a.filter()) - slices.Index(filters, b.filter())
		})
	}
	count := len(matching)
	if large {
		matching = matching[:min(count, self.limit)]
	}
	rows := make([]*SidecarMailBlocked, 0, len(matching))
	for _, entry := range matching {
		rows = append(rows, state.rowOf(entry))
	}
	state.rows = self.keeper.keep(&state.rows, rows, count)
	state.counts = counts
}

// A website as it may be opened: https on its own port, with a host and nobody's
// name in it; "" for any other.
func sidecarMailWebsite(url string) string {
	rest, ok := strings.CutPrefix(url, "https://")
	if !ok || strings.ContainsFunc(url, func(r rune) bool { return r <= ' ' || r == '\\' || r == 0x7f }) {
		return ""
	}
	host := rest
	if end := strings.IndexAny(rest, "/?#"); 0 <= end {
		host = rest[:end]
	}
	host = strings.TrimSuffix(host, ":443")
	if host == "" || strings.ContainsAny(host, "@:%") || sidecarMailLinkHost("https://"+host) == "" {
		return ""
	}
	return url
}
