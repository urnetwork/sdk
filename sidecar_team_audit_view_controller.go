//go:build !ios_extension

package sdk

// sidecar_team_audit_view_controller.go -- a Team's audit log and the webhooks it
// is sent to (DESIGN-UI.md's TM1): the newest event first, in a window over a log
// that can hold years, and for an Owner the webhooks.
//
//   - The server reads the log forward from an event's number alone. The numbers
//     follow one another, so an older page is asked for by number, and the newest
//     event is found by halving once, and remembered.
//     TODO ask for the newest page once the server takes that.
//   - The window's events are grouped by the person's own days, which the app's
//     time zone says.
//   - An event names who and what by id. The Team's own people are named beside
//     theirs, for who may read them.
//   - An Owner also sees what this device took from a shortened log, which no server
//     says (sidecar_team_audit_decided.go).
//   - A webhook's signing key is given once, in the snapshot of the change that
//     made it.

import (
	"cmp"
	"context"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// What is done to the webhooks (SidecarTeamWebhookChange.ActId).
const (
	SidecarTeamWebhookAdd    = "add"
	SidecarTeamWebhookRemove = "remove"
)

type sidecarTeamAuditSettings struct {
	List *sidecarListSettings
	// The factor by which the search for the newest event steps ahead. A log of a
	// million events is passed in eight steps.
	StepFactor int64
	// The search ends within so many events of the newest one, and the page's read
	// is that much longer.
	SeekRowCount int
	// The server's limits.
	WebhookCount        int64
	WebhookUrlByteCount int
}

func defaultSidecarTeamAuditSettings() *sidecarTeamAuditSettings {
	return &sidecarTeamAuditSettings{
		List:                defaultSidecarListSettings(),
		StepFactor:          4,
		SeekRowCount:        75,
		WebhookCount:        5,
		WebhookUrlByteCount: 2048,
	}
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamAuditViewListener interface {
	TeamAuditChanged()
}

// One event of the log.
type SidecarTeamAuditRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Seq     int64  `json:"seq"`
	// unix milliseconds
	EventMillis int64 `json:"event_millis"`
	// a SidecarTeamAuditActor* value
	ActorKindId string `json:"actor_kind_id"`
	ActorId     string `json:"actor_id"`
	// their address, for one of the Team's people that is known
	ActorName string `json:"actor_name"`
	// what it was, a SidecarTeamAudit* value (sidecar_team_audit_words.go), or ""
	// for one that is not known here, which shows ActionId
	WordId string `json:"word_id"`
	// the server's word for it, such as member.add
	ActionId     string `json:"action_id"`
	TargetKindId string `json:"target_kind_id"`
	TargetId     string `json:"target_id"`
	TargetName   string `json:"target_name"`
	// the row says what it was done to: not the network itself, which the page is
	// about, and not who did it
	TargetShown bool `json:"target_shown"`
	// the server's word for how it ended, "ok" for most
	ResultId string `json:"result_id"`
	// the word says how it ended, so the row needn't
	ResultTold bool `json:"result_told"`
	// it failed, which the row says. One that is neither told nor failed stands
	// only in the whole of the event, by ResultId.
	ResultFailed bool `json:"result_failed"`
}

func (self *SidecarTeamAuditRow) rowKey() string {
	return self.Key
}

func (self *SidecarTeamAuditRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarTeamAuditRowList struct {
	exportedList[*SidecarTeamAuditRow]
}

// One stretch of the window's events that were on the same day, or in the same
// month. In the rows' order, and together they are all of them.
type SidecarTeamAuditDay struct {
	// a SidecarDay* value, or a month as "2026-11"
	Day string `json:"day"`
	// the events in it
	Count int `json:"count"`
}

type SidecarTeamAuditDayList struct {
	exportedList[*SidecarTeamAuditDay]
}

// One webhook the log is sent to.
type SidecarTeamWebhookRow struct {
	Id  string `json:"id"`
	Url string `json:"url"`
	// the newest event it has received, by its number
	DeliveredSeq int64 `json:"delivered_seq"`
	// since when it has not answered, and when it is tried next, unix
	// milliseconds; 0 for one that answers
	FailMillis int64 `json:"fail_millis"`
	NextMillis int64 `json:"next_millis"`
}

type SidecarTeamWebhookRowList struct {
	exportedList[*SidecarTeamWebhookRow]
}

// A webhook that is being added or removed.
type SidecarTeamWebhookChange struct {
	Id int64 `json:"id"`
	// a SidecarTeamWebhook* value
	ActId string `json:"act_id"`
	// SidecarTeamStepEdit for one to add, SidecarTeamStepConfirm for one to
	// remove, and on
	StateId   string `json:"state_id"`
	WebhookId string `json:"webhook_id"`
	Url       string `json:"url"`
	// "" where it is fine or not typed yet, else a SidecarTeamField* value
	UrlErrorId   string `json:"url_error_id"`
	CanSend      bool   `json:"can_send"`
	SendReasonId string `json:"send_reason_id"`
	// what it signs each event with, once added, given here alone
	Secret       string `json:"secret"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The page as it is now.
type SidecarTeamAuditSnapshot struct {
	Version int64              `json:"version"`
	Read    *SidecarReadState  `json:"read"`
	List    *SidecarListWindow `json:"list"`
	// the rows List's edits add, newest first
	Rows *SidecarTeamAuditRowList `json:"rows"`
	// the window's rows by day, from its first
	Days *SidecarTeamAuditDayList `json:"days"`

	// for an Owner: what this device took from a shortened log, newest first. An
	// app shows the part where there is one, and no reading or empty state for it
	ShowDecided bool                            `json:"show_decided"`
	DecidedRead *SidecarReadState               `json:"decided_read"`
	Decided     *SidecarTeamAuditDecidedRowList `json:"decided"`

	// for an Owner: the webhooks
	ShowWebhooks    bool                       `json:"show_webhooks"`
	WebhooksRead    *SidecarReadState          `json:"webhooks_read"`
	Webhooks        *SidecarTeamWebhookRowList `json:"webhooks"`
	MaxWebhookCount int64                      `json:"max_webhook_count"`
	// why a webhook cannot be added or removed, "" where it can
	WebhooksReasonId string `json:"webhooks_reason_id"`
	// there are as many as there can be
	WebhooksFull bool                      `json:"webhooks_full"`
	Change       *SidecarTeamWebhookChange `json:"change"`
}

// The Audit controller's source.
type sidecarTeamAuditSource interface {
	sidecarTeamSource
	// At most count events after the number after, in order, and whether there are
	// more.
	events(ctx context.Context, after int64, count int) (rows []*SidecarTeamAuditRow, more bool, err error)
	// What this device took from a shortened log, newest first.
	decided(ctx context.Context) ([]*SidecarTeamAuditDecidedRow, error)
	webhooks(ctx context.Context) ([]SidecarTeamWebhookRow, error)
	addWebhook(ctx context.Context, webhookUrl string) (signingKey *sidecarTeamSecret, err error)
	removeWebhook(ctx context.Context, id string) error
}

// Pages of the log from its newest end, over a source that reads it forward.
type sidecarTeamAuditPager struct {
	source   sidecarTeamAuditSource
	settings *sidecarTeamAuditSettings

	stateLock sync.Mutex
	// the newest event known, 0 for none
	head int64
}

func (self *sidecarTeamAuditPager) headNow() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.head
}

func (self *sidecarTeamAuditPager) setHead(head int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.head = max(self.head, head)
}

// See sidecarListSource.
func (self *sidecarTeamAuditPager) readPage(ctx context.Context, request *sidecarPageRequest[SidecarTeamAuditRow]) (*sidecarPage[SidecarTeamAuditRow], error) {
	switch {
	case !request.older:
		after := int64(0)
		if request.from != nil {
			after = request.from.Seq
			if request.inclusive {
				after -= 1
			}
		}
		rows, more, err := self.source.events(ctx, after, request.rowCount)
		if err != nil {
			return nil, err
		}
		return &sidecarPage[SidecarTeamAuditRow]{rows: rows, more: more}, nil
	case request.from == nil:
		return self.newestPage(ctx, request.rowCount)
	}
	end := request.from.Seq
	if request.inclusive {
		end += 1
	}
	return self.pageBefore(ctx, end, request.rowCount)
}

// The events just before the number end.
func (self *sidecarTeamAuditPager) pageBefore(ctx context.Context, end int64, rowCount int) (*sidecarPage[SidecarTeamAuditRow], error) {
	after := max(end-1-int64(rowCount), 0)
	page := &sidecarPage[SidecarTeamAuditRow]{}
	if end-1 <= after {
		return page, nil
	}
	rows, _, err := self.source.events(ctx, after, int(end-1-after))
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		// the oldest events are dropped with the years, so the server may answer
		// with ones past the end
		if row.Seq < end {
			page.rows = append(page.rows, row)
		}
	}
	page.more = 0 < after && 0 < len(page.rows) && page.rows[0].Seq == after+1
	return page, nil
}

// The newest events. A log of a page and SeekRowCount events is one read, and so
// is a known one with no more than SeekRowCount new events.
func (self *sidecarTeamAuditPager) newestPage(ctx context.Context, rowCount int) (*sidecarPage[SidecarTeamAuditRow], error) {
	for i := 0; ; i += 1 {
		after := max(self.headNow()-int64(rowCount), 0)
		rows, more, err := self.source.events(ctx, after, rowCount+self.settings.SeekRowCount)
		if err != nil {
			return nil, err
		}
		if 0 < len(rows) {
			self.setHead(rows[len(rows)-1].Seq)
		}
		// a log that grows as fast as it is read is shown as far as it was read
		if !more || 2 <= i {
			page := &sidecarPage[SidecarTeamAuditRow]{rows: rows[max(len(rows)-rowCount, 0):]}
			page.more = len(page.rows) < len(rows) || 0 < after && 0 < len(rows) && rows[0].Seq == after+1
			return page, nil
		}
		if err := self.seek(ctx); err != nil {
			return nil, err
		}
	}
}

// Moves the head to within SeekRowCount of the newest event: steps ahead until
// nothing follows, then halves what is between. Each look reads one event.
func (self *sidecarTeamAuditPager) seek(ctx context.Context) error {
	near := int64(max(self.settings.SeekRowCount, 1))
	low := self.headNow()
	high := int64(0)
	for step := near; high == 0 || near < high-low; {
		at := low + step
		if high != 0 {
			at = low + (high-low)/2
		}
		rows, more, err := self.source.events(ctx, at, 1)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			high = at
			continue
		}
		low = rows[len(rows)-1].Seq
		self.setHead(low)
		if !more {
			return nil
		}
		step *= max(self.settings.StepFactor, 2)
	}
	return nil
}

// A change of the webhooks. Immutable but for its key.
type sidecarTeamWebhookChange struct {
	id        int64
	act       string
	step      string
	webhookId string
	url       string
	touched   bool
	target    sidecarTeamTarget
	secret    *sidecarTeamSecret
	err       *sidecarTeamError
}

type sidecarTeamAuditState struct {
	// the Team's own read, and its facts
	teamRead sidecarRead
	facts    *sidecarTeamFacts

	read   sidecarRead
	window sidecarWindow[SidecarTeamAuditRow]
	zone   sidecarZone
	// when the day began that the events are grouped from
	todayMillis int64

	decidedRead sidecarRead
	decided     []*SidecarTeamAuditDecidedRow

	webhooksRead sidecarRead
	webhooks     []SidecarTeamWebhookRow
	change       *sidecarTeamWebhookChange
}

// The controller. Safe for concurrent use.
type SidecarTeamAuditViewController struct {
	*sidecarView[sidecarTeamAuditState]
	source   sidecarTeamAuditSource
	settings *sidecarTeamAuditSettings

	// the goroutine's own
	reading        *sidecarTeamReading[sidecarTeamAuditState]
	list           *sidecarList[sidecarTeamAuditState, SidecarTeamAuditRow]
	decidedReader  *sidecarReader[sidecarTeamAuditState, []*SidecarTeamAuditDecidedRow]
	webhooksReader *sidecarReader[sidecarTeamAuditState, []SidecarTeamWebhookRow]
	newAsks        sidecarViewAsks
	dayAsks        sidecarViewAsks
	sends          sidecarViewSends
	nextId         int64
	// the read of the Team that the log was read after last, zero for none since
	// the screen was shown
	readAfter         time.Time
	decidedReadAfter  time.Time
	webhooksReadAfter time.Time
}

// The audit log of the Team of the person signed in to api. Close it with the
// screen.
func (self *Sidecar) OpenTeamAuditViewController(api *Api) *SidecarTeamAuditViewController {
	return newSidecarTeamAuditViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api), defaultSidecarTeamAuditSettings())
}

func newSidecarTeamAuditViewController(ctx context.Context, source sidecarTeamAuditSource, member sidecarViewMember, settings *sidecarTeamAuditSettings) *SidecarTeamAuditViewController {
	self := &SidecarTeamAuditViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamAuditState{}, sidecarViewHooks[sidecarTeamAuditState]{
		member: member,
		left: func(state *sidecarTeamAuditState) {
			state.teamRead.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			self.readAfter, self.decidedReadAfter, self.webhooksReadAfter = time.Time{}, time.Time{}, time.Time{}
			self.followDay()
			self.reading.start()
		},
		forget: func(state *sidecarTeamAuditState) {
			// a key does not outlive its screen, and what was typed does
			if state.change != nil && state.change.secret != nil {
				state.change.secret.clear()
				state.change = nil
			}
			if state.webhooksRead.hidden != "" {
				state.webhooks = nil
			}
			if state.decidedRead.hidden != "" {
				state.decided = nil
			}
		},
	})
	self.reading = &sidecarTeamReading[sidecarTeamAuditState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamAuditState) *sidecarRead { return &state.teamRead },
		factsOf: func(state *sidecarTeamAuditState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarTeamAuditState, SidecarTeamAuditRow]{
		source:      sidecarTeamAuditPages{pager: &sidecarTeamAuditPager{source: source, settings: settings}, readError: self.readError},
		settings:    settings.List,
		windowOf:    func(state *sidecarTeamAuditState) *sidecarWindow[SidecarTeamAuditRow] { return &state.window },
		readOf:      func(state *sidecarTeamAuditState) *sidecarRead { return &state.read },
		compare:     func(a *SidecarTeamAuditRow, b *SidecarTeamAuditRow) int { return cmp.Compare(a.Seq, b.Seq) },
		newestFirst: true,
	})
	self.decidedReader = &sidecarReader[sidecarTeamAuditState, []*SidecarTeamAuditDecidedRow]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamAuditState) *sidecarRead { return &state.decidedRead },
		read: func(ctx context.Context) ([]*SidecarTeamAuditDecidedRow, error) {
			decided, err := source.decided(ctx)
			if err != nil {
				return nil, self.readError(err)
			}
			return decided, nil
		},
		set: func(state *sidecarTeamAuditState, decided []*SidecarTeamAuditDecidedRow) bool {
			state.decided = decided
			return len(decided) == 0
		},
	}
	self.webhooksReader = &sidecarReader[sidecarTeamAuditState, []SidecarTeamWebhookRow]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamAuditState) *sidecarRead { return &state.webhooksRead },
		read: func(ctx context.Context) ([]SidecarTeamWebhookRow, error) {
			webhooks, err := source.webhooks(ctx)
			if err != nil {
				return nil, self.readError(err)
			}
			return webhooks, nil
		},
		set: func(state *sidecarTeamAuditState, webhooks []SidecarTeamWebhookRow) bool {
			state.webhooks = webhooks
			return len(webhooks) == 0
		},
	}
	return self
}

// The pager's pages, its refusals as a screen's read state takes them.
type sidecarTeamAuditPages struct {
	pager     *sidecarTeamAuditPager
	readError func(err error) error
}

func (self sidecarTeamAuditPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarTeamAuditRow]) (*sidecarPage[SidecarTeamAuditRow], error) {
	page, err := self.pager.readPage(ctx, request)
	if err != nil {
		return nil, self.readError(err)
	}
	return page, nil
}

func (self *SidecarTeamAuditViewController) readError(err error) error {
	facts := self.current().facts
	return sidecarTeamReadError(err, facts != nil && facts.standing.offline)
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamAuditViewController) AddListener(listener SidecarTeamAuditViewListener) Sub {
	return self.listen(listener.TeamAuditChanged)
}

// The person's time zone, by its IANA name and its offset from UTC now, which
// counts where the name is not known. Set it before Start, and as it changes.
func (self *SidecarTeamAuditViewController) SetTimeZone(name string, offsetSeconds int) {
	zone := sidecarZoneOf(name, offsetSeconds)
	self.do(func() {
		self.change(func(state *sidecarTeamAuditState) {
			state.zone = zone
		})
		self.followDay()
	})
}

// Groups the events from today, and again as the next day begins.
func (self *SidecarTeamAuditViewController) followDay() {
	nowMillis := time.Now().UnixMilli()
	zone := self.current().zone
	self.change(func(state *sidecarTeamAuditState) {
		state.todayMillis = sidecarStartOfDay(zone.at(nowMillis), 0).UnixMilli()
	})
	wait := zone.untilNextDay(nowMillis)
	sidecarViewAsk(self.sidecarView, &self.dayAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, wait)
	}, func(_ bool, err error) {
		if err == nil {
			self.followDay()
		}
	})
}

// Reads the log and the webhooks for who may, once for each read of the Team,
// and takes them off the screen of who may not any more.
func (self *SidecarTeamAuditViewController) factsMoved(facts *sidecarTeamFacts) {
	readAt := self.reading.takenAt
	if facts.refused == nil && facts.standing.sees(sidecarTeamActReadAudit) {
		if self.readAfter.IsZero() {
			self.list.open()
		} else if !readAt.Equal(self.readAfter) {
			self.readNew()
		}
		self.readAfter = readAt
	} else {
		// a role that comes back opens the log again
		self.readAfter = time.Time{}
		self.list.asks.drop()
		self.newAsks.drop()
		self.change(func(state *sidecarTeamAuditState) {
			state.window = sidecarWindow[SidecarTeamAuditRow]{}
			state.read = sidecarRead{}
		})
	}
	if facts.refused == nil && facts.standing.sees(sidecarTeamActReadDecided) {
		if !readAt.Equal(self.decidedReadAfter) {
			self.decidedReader.ask(false)
		}
		self.decidedReadAfter = readAt
	} else {
		self.decidedReadAfter = time.Time{}
		self.decidedReader.asks.drop()
		self.change(func(state *sidecarTeamAuditState) {
			state.decidedRead, state.decided = sidecarRead{}, nil
		})
	}
	if facts.refused == nil && facts.standing.sees(sidecarTeamActManageWebhooks) {
		if !readAt.Equal(self.webhooksReadAfter) {
			self.webhooksReader.ask(false)
		}
		self.webhooksReadAfter = readAt
	} else {
		self.webhooksReadAfter = time.Time{}
		self.webhooksReader.asks.drop()
		self.change(func(state *sidecarTeamAuditState) {
			state.webhooksRead, state.webhooks = sidecarRead{}, nil
			if change := state.change; change != nil && change.step != SidecarTeamStepSending {
				change.secret.clear()
				state.change = nil
			}
		})
	}
	self.change(func(state *sidecarTeamAuditState) {
		if change := state.change; change != nil && change.target != facts.target() && change.step != SidecarTeamStepSending {
			change.secret.clear()
			state.change = nil
		}
	})
}

// Reads the events after the newest one shown, and those alone: an event never
// changes once it is in the log.
func (self *SidecarTeamAuditViewController) readNew() {
	window := &self.current().window
	if window.hasNewer {
		// the person reads older ones, and more are known to be there
		return
	}
	if len(window.rows) == 0 || self.list.loading() != sidecarListLoadNone {
		self.list.refresh(false)
		return
	}
	newest := window.rows[0].Seq
	pageRowCount := self.settings.List.PageRowCount
	sidecarViewAsk(self.sidecarView, &self.newAsks, func(ctx context.Context) (*sidecarPage[SidecarTeamAuditRow], error) {
		rows, more, err := self.source.events(ctx, newest, pageRowCount)
		return &sidecarPage[SidecarTeamAuditRow]{rows: rows, more: more}, err
	}, func(page *sidecarPage[SidecarTeamAuditRow], err error) {
		if err != nil || page.more {
			// the whole read says why it failed, or goes to the newest
			self.list.refresh(false)
			return
		}
		if 0 < len(page.rows) {
			self.list.put(page.rows...)
		}
	})
}

// Reads the Team, the log and the webhooks again, as the person asked.
func (self *SidecarTeamAuditViewController) Refresh() {
	self.do(func() {
		self.reading.refresh()
		if state := self.current(); state.facts != nil && state.facts.refused == nil {
			if state.facts.standing.sees(sidecarTeamActReadAudit) {
				self.list.refresh(true)
			}
			if state.facts.standing.sees(sidecarTeamActReadDecided) {
				self.decidedReader.ask(true)
			}
			if state.facts.standing.sees(sidecarTeamActManageWebhooks) {
				self.webhooksReader.ask(true)
			}
		}
	})
}

// Reads older events, as the app nears the end.
func (self *SidecarTeamAuditViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Reads the newer events that made room for older ones.
func (self *SidecarTeamAuditViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Goes to the newest event.
func (self *SidecarTeamAuditViewController) OpenNewest() {
	self.do(func() {
		if self.list.opened {
			self.list.openNewest()
		}
	})
}

// Whether the person is at the newest event, as the app's scrolling says.
func (self *SidecarTeamAuditViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.list.setAtNewest(atNewest)
	})
}

// Why the webhooks cannot be changed now, "" where they can.
func (self *sidecarTeamAuditState) notChangeable() string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	return self.facts.standing.not(sidecarTeamActManageWebhooks)
}

func (self *sidecarTeamAuditState) webhook(id string) *SidecarTeamWebhookRow {
	for i := range self.webhooks {
		if self.webhooks[i].Id == id {
			return &self.webhooks[i]
		}
	}
	return nil
}

// Puts change in the place of the one shown, whose key is cleared.
func (self *SidecarTeamAuditViewController) setChange(change *sidecarTeamWebhookChange) {
	self.change(func(state *sidecarTeamAuditState) {
		if state.change != nil && (change == nil || state.change.secret != change.secret) {
			state.change.secret.clear()
		}
		state.change = change
	})
}

func (self *SidecarTeamAuditViewController) openChange(change *sidecarTeamWebhookChange) {
	state := self.current()
	if state.notChangeable() != "" || state.change != nil && state.change.step == SidecarTeamStepSending {
		return
	}
	self.nextId += 1
	change.id, change.target = self.nextId, state.facts.target()
	self.setChange(change)
}

// Opens the form that adds a webhook.
func (self *SidecarTeamAuditViewController) OpenAddWebhook() {
	self.do(func() {
		self.openChange(&sidecarTeamWebhookChange{act: SidecarTeamWebhookAdd, step: SidecarTeamStepEdit})
	})
}

// Asks whether to remove the webhook of id.
func (self *SidecarTeamAuditViewController) OpenRemoveWebhook(webhookId string) {
	webhookId = idTextOf(webhookId)
	self.do(func() {
		if webhook := self.current().webhook(webhookId); webhook != nil {
			self.openChange(&sidecarTeamWebhookChange{act: SidecarTeamWebhookRemove, step: SidecarTeamStepConfirm, webhookId: webhookId, url: webhook.Url})
		}
	})
}

func (self *sidecarTeamWebhookChange) editable() bool {
	return self.act == SidecarTeamWebhookAdd &&
		(self.step == SidecarTeamStepEdit || self.step == SidecarTeamStepFailed && self.err != nil && self.err.code != SidecarTeamErrorUnknown)
}

func (self *SidecarTeamAuditViewController) edit(id int64, edit func(change *sidecarTeamWebhookChange)) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.editable() {
			next := *change
			next.step, next.err = SidecarTeamStepEdit, nil
			edit(&next)
			self.setChange(&next)
		}
	})
}

// The webhook's address as it is typed.
func (self *SidecarTeamAuditViewController) SetWebhookUrl(id int64, webhookUrl string) {
	self.edit(id, func(change *sidecarTeamWebhookChange) {
		change.url = webhookUrl
	})
}

// The person left the address: what is wrong with it is said from now on.
func (self *SidecarTeamAuditViewController) LeaveWebhookUrl(id int64) {
	self.edit(id, func(change *sidecarTeamWebhookChange) {
		change.touched = change.url != ""
	})
}

// Closes the change with the key it made, unless it is being sent.
func (self *SidecarTeamAuditViewController) CloseChange(id int64) {
	self.do(func() {
		if change := self.current().change; change != nil && change.id == id && change.step != SidecarTeamStepSending {
			self.setChange(nil)
		}
	})
}

// Whether webhookUrl is one the server sends to: https, with no user or
// fragment.
func (self *sidecarTeamAuditSettings) webhookUrlGood(webhookUrl string) bool {
	parsed, err := url.Parse(webhookUrl)
	return err == nil && webhookUrl != "" && len(webhookUrl) <= self.WebhookUrlByteCount && parsed.Scheme == "https" &&
		parsed.Hostname() != "" && parsed.User == nil && parsed.Fragment == ""
}

// Whether change can be sent as it is.
func (self *sidecarTeamWebhookChange) whole(settings *sidecarTeamAuditSettings) bool {
	if self.act == SidecarTeamWebhookRemove {
		return self.step == SidecarTeamStepConfirm
	}
	return self.editable() && settings.webhookUrlGood(strings.TrimSpace(self.url))
}

// Adds or removes the webhook, once.
func (self *SidecarTeamAuditViewController) ConfirmChange(id int64) {
	self.do(func() {
		state := self.current()
		change := state.change
		if change == nil || change.id != id || !change.whole(self.settings) || state.notChangeable() != "" || change.target != state.facts.target() {
			return
		}
		sending := *change
		sending.step, sending.err, sending.url = SidecarTeamStepSending, nil, strings.TrimSpace(change.url)
		self.setChange(&sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarTeamSecret, error) {
			if sending.act == SidecarTeamWebhookRemove {
				return nil, self.source.removeWebhook(ctx, sending.webhookId)
			}
			return self.source.addWebhook(ctx, sending.url)
		}, func(secret *sidecarTeamSecret, err error) {
			next := sending
			next.step, next.secret, next.err = SidecarTeamStepDone, secret, sidecarTeamErrorOf(err)
			if err != nil {
				next.step = SidecarTeamStepFailed
			}
			self.setChange(&next)
			self.webhooksReader.ask(false)
		})
	})
}

// The snapshot now, whole.
func (self *SidecarTeamAuditViewController) GetSnapshot() *SidecarTeamAuditSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, with the events that changed since version, 0 for all.
func (self *SidecarTeamAuditViewController) GetSnapshotSince(version int64) *SidecarTeamAuditSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarTeamAuditRow]
	if held != nil {
		heldWindow = &held.window
	}
	rows := &SidecarTeamAuditRowList{}
	snapshot := &SidecarTeamAuditSnapshot{
		Version:          nowVersion,
		Read:             state.logRead(),
		List:             sidecarListWindowOf(&state.window, heldWindow, rows.Add),
		Rows:             rows,
		Days:             state.days(),
		DecidedRead:      sidecarTeamReadState(&state.decidedRead),
		Decided:          &SidecarTeamAuditDecidedRowList{},
		WebhooksRead:     sidecarTeamReadState(&state.webhooksRead),
		Webhooks:         &SidecarTeamWebhookRowList{},
		MaxWebhookCount:  self.settings.WebhookCount,
		WebhooksReasonId: state.notChangeable(),
		WebhooksFull:     self.settings.WebhookCount <= int64(len(state.webhooks)),
	}
	for _, row := range state.decided {
		shown := *row
		snapshot.Decided.Add(&shown)
	}
	snapshot.ShowDecided = 0 < len(state.decided)
	snapshot.ShowWebhooks = state.facts != nil && state.facts.refused == nil && state.facts.standing.sees(sidecarTeamActManageWebhooks)
	for i := range state.webhooks {
		row := state.webhooks[i]
		snapshot.Webhooks.Add(&row)
	}
	if change := state.change; change != nil {
		snapshot.Change = &SidecarTeamWebhookChange{
			Id: change.id, ActId: change.act, StateId: change.step, WebhookId: change.webhookId, Url: change.url, Secret: change.secret.text(),
		}
		snapshot.Change.ErrorId, snapshot.Change.ErrorMessage = change.err.snapshot()
		if change.touched && change.act == SidecarTeamWebhookAdd && !self.settings.webhookUrlGood(strings.TrimSpace(change.url)) {
			snapshot.Change.UrlErrorId = SidecarTeamFieldInvalid
		}
		if change.whole(self.settings) {
			snapshot.Change.SendReasonId = snapshot.WebhooksReasonId
			snapshot.Change.CanSend = snapshot.WebhooksReasonId == ""
		}
	}
	return snapshot
}

// The window's events by day.
func (self *sidecarTeamAuditState) days() *SidecarTeamAuditDayList {
	days := &SidecarTeamAuditDayList{}
	var last *SidecarTeamAuditDay
	for _, row := range self.window.rows {
		day := self.zone.day(row.EventMillis, self.todayMillis)
		if last == nil || last.Day != day {
			last = &SidecarTeamAuditDay{Day: day}
			days.Add(last)
		}
		last.Count += 1
	}
	return days
}

// The log's own read once the Team says who may read it.
func (self *sidecarTeamAuditState) logRead() *SidecarReadState {
	switch {
	case self.facts == nil || self.facts.refused != nil:
		return sidecarTeamReadState(&self.teamRead)
	case !self.facts.standing.sees(sidecarTeamActReadAudit):
		read := sidecarRead{}
		read.fail(self.facts.notSeen(sidecarTeamActReadAudit), time.Time{})
		return sidecarTeamReadState(&read)
	}
	return sidecarTeamReadState(&self.read)
}

// An event's key, by its number.
func sidecarTeamAuditKey(seq int64) string {
	return strconv.FormatInt(seq, 10)
}
