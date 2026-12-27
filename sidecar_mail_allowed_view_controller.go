//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_allowed_view_controller.go -- the domains that mail goes to from
// this device although their mail server can't be authenticated (sidecar DESIGN.md
// §14.4; owner decisions 38 and 436). A message to any other is not sent there. The
// person allows one domain, for some days, where a message that wasn't sent says
// why (SidecarMailSentDomain.CanAllow), and the mail settings list what is allowed
// and end it.
//
// Allowing is approved by the person. Allow answers waiting then, and pressed again
// after the approval it makes the choice. The approval is of the domain and of the
// very end, so the end is that of a day, by UTC: pressed again the same day, from
// another screen or after a restart, it is the same one. Ending needs no approval,
// since it takes a right away.
//
// Whom the person writes to is theirs: no domain is logged.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

// For how many days a domain is allowed (Allow). There is no choice without an end.
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarMailAllowDay = 1
	// the one that is marked
	SidecarMailAllowWeek  = 7
	SidecarMailAllowMonth = 30
)

// What a domain's task is of (SidecarMailAllowedDomain.Act). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailAllowedActNone  = ""
	SidecarMailAllowedActAllow = "allow"
	SidecarMailAllowedActEnd   = "end"
)

// As many domains are allowed on this device as it keeps: one has to be ended first.
const SidecarMailErrorAllowedFull = "allowed_full"

// Called when the domains changed. Read GetSnapshot; the call says nothing more, and
// comes on a Go thread.
type SidecarMailAllowedListener interface {
	MailAllowedChanged()
}

// One domain. Never logged.
type SidecarMailAllowedDomain struct {
	Domain string `json:"domain"`
	// mail goes to it from this device though its mail server can't be authenticated
	Allowed bool `json:"allowed"`
	// when that ends, 0 for one with no end, which no app of this version makes
	EndMillis int64 `json:"end_millis"`
	// Allow and End work for it now
	CanAllow bool `json:"can_allow"`
	CanEnd   bool `json:"can_end"`
	// a SidecarMailAllowedAct* value, and what became of it. Waiting is for the
	// person's approval, after which Allow is pressed again
	Act  string           `json:"act"`
	Task *SidecarMailTask `json:"task"`
}

type SidecarMailAllowedDomainList struct {
	exportedList[*SidecarMailAllowedDomain]
}

func NewSidecarMailAllowedDomainList() *SidecarMailAllowedDomainList {
	return &SidecarMailAllowedDomainList{
		exportedList: *newExportedList[*SidecarMailAllowedDomain](),
	}
}

// Never logged.
type SidecarMailAllowedSnapshot struct {
	Version int64 `json:"version"`
	// of Domains. An empty one says that mail goes only to servers that this device
	// can authenticate
	Read *SidecarReadState `json:"read"`
	// the allowed ones, by name
	Domains *SidecarMailAllowedDomainList `json:"domains"`
	// the domain that ShowDomain named, allowed or not; nil for none
	Shown *SidecarMailAllowedDomain `json:"shown"`
}

// A domain the person allowed.
type sidecarDeskAllowedDomain struct {
	// in lower case
	domain string
	// 0 for no end
	endMillis int64
}

// What the screen reads and changes.
type sidecarMailAllowedSource interface {
	sidecarViewMember
	readAllowedDomains(ctx context.Context) ([]*sidecarDeskAllowedDomain, error)
	// Allows domain until end, or a few seconds later where that end was used. A
	// refusal with an approvalId while it waits for the person's approval.
	allowDomain(ctx context.Context, domain string, end time.Time) error
	endAllowedDomain(ctx context.Context, domain string) error
}

type sidecarMailAllowedSettings struct {
	View *sidecarViewSettings
	// While the page shows, the domains are read again this often: another screen or
	// program of this device may change them, and one of them may have ended.
	RefreshInterval time.Duration
}

func defaultSidecarMailAllowedSettings() *sidecarMailAllowedSettings {
	return &sidecarMailAllowedSettings{
		View:            defaultSidecarViewSettings(),
		RefreshInterval: 1 * time.Minute,
	}
}

type sidecarMailAllowedTask struct {
	act  string
	task sidecarMailTask
}

type sidecarMailAllowedState struct {
	read    sidecarRead
	domains []*sidecarDeskAllowedDomain
	// "" for none
	shown string
	// by domain
	tasks map[string]sidecarMailAllowedTask
}

// The allowed domains. Its methods return at once and are safe for concurrent use.
type SidecarMailAllowedViewController struct {
	*sidecarView[sidecarMailAllowedState]
	source   sidecarMailAllowedSource
	settings *sidecarMailAllowedSettings
	told     sidecarViewFold

	// the view's goroutine's own
	reader *sidecarReader[sidecarMailAllowedState, []*sidecarDeskAllowedDomain]
	sends  sidecarViewSends
}

func newSidecarMailAllowedViewController(
	ctx context.Context,
	source sidecarMailAllowedSource,
	settings *sidecarMailAllowedSettings,
) *SidecarMailAllowedViewController {
	self := &SidecarMailAllowedViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailAllowedState{}, sidecarViewHooks[sidecarMailAllowedState]{
		member: source,
		left: func(state *sidecarMailAllowedState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
		forget: func(state *sidecarMailAllowedState) {
			if state.read.hidden != "" {
				state.domains, state.shown, state.tasks = nil, "", nil
			}
		},
	})
	self.reader = &sidecarReader[sidecarMailAllowedState, []*sidecarDeskAllowedDomain]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailAllowedState) *sidecarRead { return &state.read },
		read:   source.readAllowedDomains,
		set: func(state *sidecarMailAllowedState, domains []*sidecarDeskAllowedDomain) bool {
			state.domains = domains
			return len(domains) == 0
		},
	}
	return self
}

func (self *SidecarMailAllowedViewController) AddListener(listener SidecarMailAllowedListener) Sub {
	return self.listen(listener.MailAllowedChanged)
}

func (self *SidecarMailAllowedViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go func() {
		for sidecarViewWait(ctx, self.settings.RefreshInterval) == nil {
			self.told.do(self.do, func() {
				if ctx.Err() == nil {
					self.reader.ask(false)
				}
			})
		}
	}()
	self.reader.ask(false)
}

// Reads them again: the person's Retry.
func (self *SidecarMailAllowedViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
	})
}

// A domain as the choices name it.
func sidecarMailAllowedKey(domain string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
}

// Shows one domain, a message's that wasn't sent; "" for none.
func (self *SidecarMailAllowedViewController) ShowDomain(domain string) {
	key := sidecarMailAllowedKey(domain)
	self.do(func() {
		sidecarViewSet(self.sidecarView, func(state *sidecarMailAllowedState) {
			state.shown = key
		})
	})
}

// When a choice for so many days ends, if the person makes it now: what the page
// says beside each. 0 for a number of days that is not offered.
func (self *SidecarMailAllowedViewController) EndMillis(days int) int64 {
	end, ok := sidecarMailAllowEnd(time.Now(), days)
	if !ok {
		return 0
	}
	return end.UnixMilli()
}

// The end of the day, by UTC, that is days after now's: at least so many days.
func sidecarMailAllowEnd(now time.Time, days int) (time.Time, bool) {
	switch days {
	case SidecarMailAllowDay, SidecarMailAllowWeek, SidecarMailAllowMonth:
	default:
		return time.Time{}, false
	}
	year, month, day := now.UTC().Date()
	return time.Date(year, month, day+days+1, 0, 0, 0, 0, time.UTC), true
}

// Lets mail go to domain from this device for days, a SidecarMailAllow* number,
// though its mail server can't be authenticated: the person confirmed that somebody
// in between could read it. A later choice for the domain replaces the earlier one.
func (self *SidecarMailAllowedViewController) Allow(domain string, days int) {
	key := sidecarMailAllowedKey(domain)
	end, ok := sidecarMailAllowEnd(time.Now(), days)
	if !ok || key == "" {
		return
	}
	self.do(func() {
		self.act(key, SidecarMailAllowedActAllow, func(ctx context.Context) error {
			return self.source.allowDomain(ctx, key, end)
		})
	})
}

// Ends a choice before its time: from then on mail goes to domain only where its
// mail server can be authenticated. A message that already waits to go out keeps the
// domains it was written with, for 5 days at most; the Outbox takes it back.
func (self *SidecarMailAllowedViewController) End(domain string) {
	key := sidecarMailAllowedKey(domain)
	self.do(func() {
		if self.current().domain(key) == nil {
			return
		}
		self.act(key, SidecarMailAllowedActEnd, func(ctx context.Context) error {
			return self.source.endAllowedDomain(ctx, key)
		})
	})
}

func (self *SidecarMailAllowedViewController) act(key string, act string, write func(ctx context.Context) error) {
	state := self.current()
	before := state.tasks[key].task
	if state.read.hidden != "" || before.running() {
		return
	}
	self.setTask(key, act, sidecarMailTask{state: SidecarMailTaskRunning})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, write(before.pressed(ctx))
	}, func(_ bool, err error) {
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		self.setTask(key, act, sidecarMailTaskOf(err))
		// what stands, whatever came of it
		self.reader.ask(false)
	})
}

func (self *SidecarMailAllowedViewController) setTask(key string, act string, task sidecarMailTask) {
	sidecarViewSet(self.sidecarView, func(state *sidecarMailAllowedState) {
		tasks := maps.Clone(state.tasks)
		if tasks == nil {
			tasks = map[string]sidecarMailAllowedTask{}
		}
		tasks[key] = sidecarMailAllowedTask{act: act, task: task}
		state.tasks = tasks
	})
}

// nil for one that isn't allowed.
func (self *sidecarMailAllowedState) domain(key string) *sidecarDeskAllowedDomain {
	index := slices.IndexFunc(self.domains, func(domain *sidecarDeskAllowedDomain) bool { return domain.domain == key })
	if index < 0 {
		return nil
	}
	return self.domains[index]
}

func (self *sidecarMailAllowedState) rowOf(key string) *SidecarMailAllowedDomain {
	last := self.tasks[key]
	row := &SidecarMailAllowedDomain{Domain: sidecarMailLine(key), Act: last.act, Task: last.task.snapshot()}
	row.CanAllow = !last.task.running()
	if domain := self.domain(key); domain != nil {
		row.Allowed, row.EndMillis = true, domain.endMillis
		row.CanEnd = !last.task.running()
	}
	return row
}

// The domains now.
func (self *SidecarMailAllowedViewController) GetSnapshot() *SidecarMailAllowedSnapshot {
	return self.GetSnapshotSince(0)
}

// The domains now, for an app that holds version.
func (self *SidecarMailAllowedViewController) GetSnapshotSince(version int64) *SidecarMailAllowedSnapshot {
	now, nowVersion, _ := self.since(version)
	snapshot := &SidecarMailAllowedSnapshot{
		Version: nowVersion,
		Read:    now.read.snapshot(),
		Domains: NewSidecarMailAllowedDomainList(),
	}
	if now.read.hidden != "" {
		return snapshot
	}
	domains := slices.SortedFunc(slices.Values(now.domains), func(a *sidecarDeskAllowedDomain, b *sidecarDeskAllowedDomain) int {
		return strings.Compare(a.domain, b.domain)
	})
	for _, domain := range domains {
		snapshot.Domains.Add(now.rowOf(domain.domain))
	}
	if now.shown != "" {
		snapshot.Shown = now.rowOf(now.shown)
	}
	return snapshot
}
