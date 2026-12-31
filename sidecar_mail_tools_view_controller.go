//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_tools_view_controller.go -- Mail tools (DESIGN-UI.md B18): the
// inboxes and groups they are for, how many senders the Block Wizard would show,
// how many rules are on, and the calendars this member's events go to. The wizard
// itself, Blocked senders and Rules are sidecar_mail_cleanup_view_controller.go's,
// sidecar_mail_blocked_view_controller.go's and
// sidecar_mail_rules_view_controller.go's.
//
// The tools of an inbox show while the book, as read last, says that it is this
// person's. When the book changes that is checked again first.

import (
	"context"
	"slices"
	"strings"
	"unicode"
)

// Whether the inbox has tools (SidecarMailToolsSnapshot.Target). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// none is chosen: the inboxes show
	SidecarMailToolsNone      = ""
	SidecarMailToolsChecking  = "checking"
	SidecarMailToolsAvailable = "available"
	// it is not this person's, is no longer there, or that could not be read
	SidecarMailToolsUnavailable = "unavailable"
)

// Called when the tools changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailToolsListener interface {
	MailToolsChanged()
}

// An inbox or a group with tools.
type SidecarMailToolsInbox struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the person's own name for it, "" for none
	Name    string `json:"name"`
	Address string `json:"address"`
	// the group itself, "" for an inbox of the person's own: with the address it
	// is what Show is given
	GroupRepoId string `json:"group_repo_id"`
}

func (self *SidecarMailToolsInbox) rowKey() string {
	return self.Key
}

func (self *SidecarMailToolsInbox) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailToolsInboxList struct {
	exportedList[*SidecarMailToolsInbox]
}

func NewSidecarMailToolsInboxList() *SidecarMailToolsInboxList {
	return &SidecarMailToolsInboxList{
		exportedList: *newExportedList[*SidecarMailToolsInbox](),
	}
}

// A calendar of the member's, without its secret or its address.
type SidecarMailCalendar struct {
	RepoId string `json:"repo_id"`
	Label  string `json:"label"`
	// its own name and its server, "" where that says no more than what is before
	// it
	Calendar string `json:"calendar"`
	Host     string `json:"host"`
	// events can be added to it
	Writable bool `json:"writable"`
	// and are, unless the person says another
	IsDefault bool `json:"default"`
}

type SidecarMailCalendarList struct {
	exportedList[*SidecarMailCalendar]
}

func NewSidecarMailCalendarList() *SidecarMailCalendarList {
	return &SidecarMailCalendarList{
		exportedList: *newExportedList[*SidecarMailCalendar](),
	}
}

type SidecarMailToolsSnapshot struct {
	Version int64 `json:"version"`
	// of the inboxes
	Read      *SidecarReadState          `json:"read"`
	List      *SidecarListWindow         `json:"list"`
	Inboxes   *SidecarMailToolsInboxList `json:"inboxes"`
	CanSearch bool                       `json:"can_search"`
	Query     string                     `json:"query"`

	// a SidecarMailTools* value, for the inbox that was chosen
	Target      string `json:"target"`
	Address     string `json:"address"`
	Name        string `json:"name"`
	GroupRepoId string `json:"group_repo_id"`
	// the Block Wizard and Blocked senders are for it: an inbox of the person's
	// own, never a group
	CanClean bool `json:"can_clean"`
	// how many senders the wizard would show, which takes a while the first time
	CleanupRead  *SidecarReadState `json:"cleanup_read"`
	CleanupCount int               `json:"cleanup_count"`
	// Rules is for it (sidecar_mail_rules_view_controller.go), as the two are, and
	// how many of them are on
	CanRule      bool `json:"can_rule"`
	RulesOnCount int  `json:"rules_on_count"`

	// Forwarding is for it (sidecar_mail_forwarding_view_controller.go), as the two
	// are, and how it stands: a SidecarMailForwarding* value, "" until it is known.
	// Say it where it is paused: the person's mail stays here then
	CanForward   bool   `json:"can_forward"`
	ForwardingId string `json:"forwarding_id"`

	CalendarRead *SidecarReadState        `json:"calendar_read"`
	Calendars    *SidecarMailCalendarList `json:"calendars"`
	// whether an agent's events are asked for or go in by themselves, one setting
	// for every inbox: a SidecarAutoApproval* value, "" while it is not known
	EventsModeId string `json:"events_mode_id"`
}

type sidecarDeskCalendar struct {
	repoId   string
	label    string
	form     string
	calendar string
	egress   string
	host     string
	writable bool
	chosen   bool
}

type sidecarMailToolsSource interface {
	// The senders the Block Wizard would show now.
	countBlockBatch(ctx context.Context) (int, error)
	// The rules that are on.
	countMailRules(ctx context.Context) (int, error)
	// How forwarding stands: a SidecarMailForwarding* value.
	readForwardingState(ctx context.Context) (string, error)
	// Of this member alone.
	readCalendars(ctx context.Context, memberId string) ([]*sidecarDeskCalendar, error)
	// Whether the calendars changed, while this device can tell.
	listenCalendars(memberId string, changed func()) Sub
	// How the member's automatic approvals stand.
	readApprovals(ctx context.Context) (sidecarAutoApprovalSettings, error)
}

type sidecarMailToolsSettings struct {
	View *sidecarViewSettings
	// From this many inboxes on they are searched and shown so many at a time
	// (DESIGN-UI.md, Size-adaptive display).
	LargeCount int
	// The most senders a cleanup shows: 12.
	CleanupMaxCount int
}

func defaultSidecarMailToolsSettings() *sidecarMailToolsSettings {
	return &sidecarMailToolsSettings{
		View:            defaultSidecarViewSettings(),
		LargeCount:      101,
		CleanupMaxCount: 12,
	}
}

type sidecarMailToolsTarget struct {
	address     string
	groupRepoId string
}

type sidecarMailToolsState struct {
	bookRead    sidecarRead
	book        *sidecarDeskBook
	bookCurrent bool
	rows        sidecarWindow[SidecarMailToolsInbox]
	large       bool
	query       string

	target *sidecarMailToolsTarget
	// the inbox chosen, while it is this person's
	inbox *SidecarMailToolsInbox

	cleanupRead  sidecarRead
	cleanupCount int
	rulesRead    sidecarRead
	rulesOnCount int
	forwardRead  sidecarRead
	forwardingId string
	calendarRead sidecarRead
	calendars    []*sidecarDeskCalendar
	eventsModeId string
}

// Mail tools. Its methods return at once and are safe for concurrent use.
type SidecarMailToolsViewController struct {
	*sidecarView[sidecarMailToolsState]
	source   sidecarMailToolsSource
	desk     *sidecarMailDesk
	settings *sidecarMailToolsSettings

	// the view's goroutine's own
	countReader    *sidecarReader[sidecarMailToolsState, int]
	rulesReader    *sidecarReader[sidecarMailToolsState, int]
	forwardReader  *sidecarReader[sidecarMailToolsState, string]
	calendarReader *sidecarReader[sidecarMailToolsState, []*sidecarDeskCalendar]
	eventsAsks     sidecarViewAsks
	keeper         sidecarRowKeeper[SidecarMailToolsInbox]
	limit          int
	// whose calendars are read and heard
	memberId string
}

func newSidecarMailToolsViewController(
	ctx context.Context,
	source sidecarMailToolsSource,
	desk *sidecarMailDesk,
	settings *sidecarMailToolsSettings,
) *SidecarMailToolsViewController {
	self := &SidecarMailToolsViewController{
		source:   source,
		desk:     desk,
		settings: settings,
		limit:    settings.LargeCount - 1,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailToolsState{}, sidecarViewHooks[sidecarMailToolsState]{
		member: desk.source,
		left: func(state *sidecarMailToolsState) {
			state.bookRead.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		stop: func() {
			self.memberId = ""
		},
	})
	self.countReader = &sidecarReader[sidecarMailToolsState, int]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailToolsState) *sidecarRead { return &state.cleanupRead },
		read: func(ctx context.Context) (int, error) {
			count, err := source.countBlockBatch(ctx)
			if err == nil && (count < 0 || settings.CleanupMaxCount < count) {
				err = &sidecarReadError{}
			}
			return count, err
		},
		set: func(state *sidecarMailToolsState, count int) bool {
			state.cleanupCount = count
			return count == 0
		},
	}
	self.rulesReader = &sidecarReader[sidecarMailToolsState, int]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailToolsState) *sidecarRead { return &state.rulesRead },
		read:   source.countMailRules,
		set: func(state *sidecarMailToolsState, count int) bool {
			state.rulesOnCount = count
			return count == 0
		},
	}
	self.forwardReader = &sidecarReader[sidecarMailToolsState, string]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailToolsState) *sidecarRead { return &state.forwardRead },
		read:   source.readForwardingState,
		set: func(state *sidecarMailToolsState, stateId string) bool {
			state.forwardingId = stateId
			return stateId == SidecarMailForwardingOff
		},
	}
	self.calendarReader = &sidecarReader[sidecarMailToolsState, []*sidecarDeskCalendar]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailToolsState) *sidecarRead { return &state.calendarRead },
		set: func(state *sidecarMailToolsState, calendars []*sidecarDeskCalendar) bool {
			state.calendars = calendars
			return len(calendars) == 0
		},
	}
	return self
}

func (self *SidecarMailToolsViewController) AddListener(listener SidecarMailToolsListener) Sub {
	return self.listen(listener.MailToolsChanged)
}

// Shows the tools of an inbox, or of a group by its repo as well: its address can
// be another's later. "" for none, and the inboxes.
func (self *SidecarMailToolsViewController) Show(address string, groupRepoId string) {
	groupRepoId = idTextOf(groupRepoId)
	self.do(func() {
		self.change(func(state *sidecarMailToolsState) {
			state.target = nil
			if address != "" {
				state.target = &sidecarMailToolsTarget{address: address, groupRepoId: groupRepoId}
			}
			state.findInbox()
		})
		self.readTools()
	})
}

// Shows the inboxes whose name or address matches alone; "" for all.
func (self *SidecarMailToolsViewController) Search(query string) {
	self.do(func() {
		self.limit = self.settings.LargeCount - 1
		sidecarViewSet(self.sidecarView, func(state *sidecarMailToolsState) {
			state.query = strings.TrimSpace(query)
			self.workOut(state)
		})
	})
}

func (self *SidecarMailToolsViewController) LoadMore() {
	self.do(func() {
		if self.current().rows.hasOlder {
			self.limit += self.settings.LargeCount - 1
			sidecarViewSet(self.sidecarView, self.workOut)
		}
	})
}

// Reads what failed again.
func (self *SidecarMailToolsViewController) Refresh() {
	self.do(func() {
		state := self.current()
		if state.bookRead.failed || state.book == nil {
			self.desk.retry()
		}
		if state.canClean() && state.cleanupRead.failed {
			self.countReader.ask(true)
		}
		if state.canClean() && state.rulesRead.failed {
			self.rulesReader.ask(true)
		}
		if state.canClean() && state.forwardRead.failed {
			self.forwardReader.ask(true)
		}
		if state.inbox != nil && state.calendarRead.failed {
			self.calendarReader.ask(true)
		}
	})
}

// The person's cleanup ended, or a sender was unblocked: the count is another.
func (self *SidecarMailToolsViewController) CountCleanup() {
	self.do(func() {
		if self.current().canClean() {
			self.countReader.ask(false)
		}
	})
}

// Rules closed: another number of them may be on.
func (self *SidecarMailToolsViewController) CountRules() {
	self.do(func() {
		if self.current().canClean() {
			self.rulesReader.ask(false)
		}
	})
}

// Forwarding closed: it may stand another way.
func (self *SidecarMailToolsViewController) ReadForwarding() {
	self.do(func() {
		if self.current().canClean() {
			self.forwardReader.ask(false)
		}
	})
}

func (self *SidecarMailToolsViewController) start() {
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.readEventsMode()
	counted := self.current().cleanupRead.answered
	countedRules := self.current().rulesRead.answered
	readForwarding := self.current().forwardRead.answered
	self.followDesk()
	if countedRules && self.current().canClean() {
		// another device may have turned one on or off
		self.rulesReader.ask(false)
	}
	if readForwarding && self.current().canClean() {
		// the address may have asked to stop since
		self.forwardReader.ask(false)
	}
	if counted && self.current().canClean() {
		// senders came and went while it did not show
		self.countReader.ask(false)
	}
}

// Reads how events are approved, each time the screen shows: the person comes
// back to it from where that is set. What is not known says nothing.
func (self *SidecarMailToolsViewController) readEventsMode() {
	sidecarViewAsk(self.sidecarView, &self.eventsAsks, self.source.readApprovals, func(settings sidecarAutoApprovalSettings, err error) {
		self.change(func(state *sidecarMailToolsState) {
			switch {
			case err != nil:
				state.eventsModeId = ""
			case settings.networkRefuses:
				state.eventsModeId = SidecarAutoApprovalAsk
			default:
				state.eventsModeId = settings.modeId
			}
		})
	})
}

func (self *SidecarMailToolsViewController) followDesk() {
	desk := self.desk.current()
	sidecarViewSet(self.sidecarView, func(state *sidecarMailToolsState) {
		state.bookRead = desk.bookRead
		state.bookCurrent = desk.bookCurrent
		if state.book != desk.book {
			state.book = desk.book
			self.workOut(state)
		}
		state.findInbox()
	})
	self.readTools()
}

// Reads the chosen inbox's tools, once each: the count again only when asked for,
// since it goes through weeks of mail, and the calendars when they changed.
func (self *SidecarMailToolsViewController) readTools() {
	state := self.current()
	if state.inbox == nil {
		return
	}
	if state.canClean() && !state.cleanupRead.answered && !state.cleanupRead.failed && !self.countReader.asks.asking() {
		self.countReader.ask(false)
	}
	if state.canClean() && !state.rulesRead.answered && !state.rulesRead.failed && !self.rulesReader.asks.asking() {
		self.rulesReader.ask(false)
	}
	if state.canClean() && !state.forwardRead.answered && !state.forwardRead.failed && !self.forwardReader.asks.asking() {
		self.forwardReader.ask(false)
	}
	me := state.book.me()
	if me == nil || me.memberId == self.memberId {
		return
	}
	memberId := me.memberId
	self.memberId = memberId
	self.calendarReader.read = func(ctx context.Context) ([]*sidecarDeskCalendar, error) {
		calendars, err := self.source.readCalendars(ctx, memberId)
		if err == nil && !sidecarDeskCalendarsTold(calendars) {
			err = &sidecarReadError{}
		}
		return calendars, err
	}
	if sub := self.source.listenCalendars(memberId, func() {
		self.do(func() { self.calendarReader.ask(false) })
	}); sub != nil {
		self.keep(sub)
	}
	self.calendarReader.ask(false)
}

// The inboxes and groups whose tools are this person's.
func (self *sidecarDeskBook) toolInboxes() []*SidecarMailToolsInbox {
	me := self.me()
	if me == nil || me.memberId == "" {
		return nil
	}
	inboxes := []*SidecarMailToolsInbox{}
	counts := map[string]int{}
	if !self.misses(sidecarDeskPartAddresses) {
		for _, address := range self.addresses {
			if address.mine || address.kind == sidecarDeskKindAdmin && me.administers() {
				inboxes = append(inboxes, &SidecarMailToolsInbox{
					Key: "inbox:" + strings.ToLower(address.address), Name: sidecarMailLine(address.displayName), Address: address.address,
				})
			}
		}
	}
	if !self.misses(sidecarDeskPartGroups) {
		for _, group := range self.groups {
			if group.repoId != "" && (group.manages || slices.ContainsFunc(group.members, func(member *sidecarDeskMember) bool {
				return member.me && member.memberId == me.memberId
			})) {
				inboxes = append(inboxes, &SidecarMailToolsInbox{
					Key: "group:" + strings.ToLower(group.repoId), Name: sidecarMailLine(group.displayName), Address: group.address, GroupRepoId: group.repoId,
				})
			}
		}
	}
	for _, inbox := range inboxes {
		counts[inbox.Key] += 1
	}
	// one that is told twice is not told
	return slices.DeleteFunc(inboxes, func(inbox *SidecarMailToolsInbox) bool { return 1 < counts[inbox.Key] })
}

// Sets the inbox chosen, while a book read since it last changed says that it is
// this person's.
func (self *sidecarMailToolsState) findInbox() {
	self.inbox = nil
	if self.target == nil || self.book == nil || !self.bookCurrent {
		return
	}
	for _, inbox := range self.book.toolInboxes() {
		if strings.EqualFold(inbox.Address, self.target.address) && strings.EqualFold(inbox.GroupRepoId, self.target.groupRepoId) {
			self.inbox = inbox
			return
		}
	}
}

func (self *sidecarMailToolsState) canClean() bool {
	return self.inbox != nil && self.inbox.GroupRepoId == ""
}

func (self *sidecarMailToolsState) targetState() string {
	switch {
	case self.target == nil:
		return SidecarMailToolsNone
	case self.inbox != nil:
		return SidecarMailToolsAvailable
	case self.bookRead.hidden == "" && !self.bookRead.failed && !self.bookCurrent:
		return SidecarMailToolsChecking
	}
	return SidecarMailToolsUnavailable
}

// Works out the rows that show, in a state that is being changed.
func (self *SidecarMailToolsViewController) workOut(state *sidecarMailToolsState) {
	inboxes := []*SidecarMailToolsInbox{}
	if state.book != nil {
		inboxes = state.book.toolInboxes()
	}
	state.large = self.settings.LargeCount <= len(inboxes)
	if state.large && state.query != "" {
		inboxes = slices.DeleteFunc(inboxes, func(inbox *SidecarMailToolsInbox) bool {
			return !sidecarMailMatches(strings.ToLower(state.query), inbox.Name, inbox.Address)
		})
	}
	count := len(inboxes)
	if state.large {
		inboxes = inboxes[:min(count, self.limit)]
	}
	state.rows = self.keeper.keep(&state.rows, inboxes, count)
}

func (self *SidecarMailToolsViewController) GetSnapshot() *SidecarMailToolsSnapshot {
	return self.GetSnapshotSince(0)
}

// The tools as they are now, the inboxes as what changed since the version the
// app holds; 0 for none.
func (self *SidecarMailToolsViewController) GetSnapshotSince(version int64) *SidecarMailToolsSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarMailToolsSnapshot{
		Version:      nowVersion,
		Read:         now.bookRead.snapshot(),
		Inboxes:      NewSidecarMailToolsInboxList(),
		CanSearch:    now.large,
		Query:        now.query,
		Target:       now.targetState(),
		CanClean:     now.canClean(),
		CleanupRead:  now.cleanupRead.snapshot(),
		CleanupCount: now.cleanupCount,
		// a daemon from before the rules has none
		CanRule:      now.canClean() && now.rulesRead.hidden == "",
		RulesOnCount: now.rulesOnCount,
		CanForward:   now.canClean() && now.forwardRead.hidden == "",
		ForwardingId: now.forwardingId,
		CalendarRead: now.calendarRead.snapshot(),
		Calendars:    NewSidecarMailCalendarList(),
	}
	if now.target != nil {
		snapshot.Address = now.target.address
		snapshot.GroupRepoId = now.target.groupRepoId
	}
	if now.inbox != nil {
		snapshot.Name = now.inbox.Name
		snapshot.EventsModeId = now.eventsModeId
		for _, calendar := range now.calendars {
			snapshot.Calendars.Add(calendar.snapshot())
		}
	}
	var heldRows *sidecarWindow[SidecarMailToolsInbox]
	if held != nil {
		heldRows = &held.rows
	}
	snapshot.List = sidecarListWindowOf(&now.rows, heldRows, snapshot.Inboxes.Add)
	return snapshot
}

// Whether a list of calendars can be shown: each has an id of its own, a label
// and a form this app knows. One that has not makes the others doubtful too.
func sidecarDeskCalendarsTold(calendars []*sidecarDeskCalendar) bool {
	ids := map[string]bool{}
	for _, calendar := range calendars {
		if calendar.repoId == "" || ids[calendar.repoId] || !sidecarCalendarLabel(calendar.label) || sidecarMailLine(calendar.calendar) == "" ||
			calendar.egress != "auto" && calendar.egress != "direct" {
			return false
		}
		switch calendar.form {
		case "caldav", "google", "microsoft":
		case "ics":
			if calendar.writable {
				return false
			}
		default:
			return false
		}
		ids[calendar.repoId] = true
	}
	return true
}

// Lower case letters, digits and dashes, no dash first.
func sidecarCalendarLabel(label string) bool {
	for i, r := range label {
		if !('a' <= r && r <= 'z' || '0' <= r && r <= '9' || r == '-' && 0 < i) {
			return false
		}
	}
	return label != ""
}

func (self *sidecarDeskCalendar) snapshot() *SidecarMailCalendar {
	calendar := &SidecarMailCalendar{
		RepoId: self.repoId, Label: self.label, Calendar: sidecarMailLine(self.calendar), Host: sidecarCalendarHost(self.host),
		Writable: self.writable, IsDefault: self.chosen,
	}
	if strings.EqualFold(calendar.Calendar, self.label) {
		calendar.Calendar = ""
	}
	if strings.EqualFold(calendar.Host, self.label) || strings.EqualFold(calendar.Host, calendar.Calendar) {
		calendar.Host = ""
	}
	return calendar
}

// A server's name as it may show: a host alone, never an address with a name or a
// path in it; "" for any other.
func sidecarCalendarHost(host string) string {
	if host != sidecarMailLine(host) {
		return ""
	}
	address := 2 <= strings.Count(host, ":")
	for _, r := range host {
		switch {
		case address && strings.ContainsRune("0123456789abcdefABCDEF:.", r):
		case !address && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '.'):
		default:
			return ""
		}
	}
	return host
}
