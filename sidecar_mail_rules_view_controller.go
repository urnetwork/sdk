//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_rules_view_controller.go -- Rules in Burner's Mail tools
// (DESIGN-UI.md B18): "Unsubscribe from lists I never open". It is off until the
// person has seen the lists it would leave today, taken out those they want to
// keep, and turned it on: that is what they agree to, and nothing is asked again.
// What it did is among Blocked senders (sidecar_mail_blocked_view_controller.go).
//
// A model of this device's own decides, one list at a time, so the lists come one
// after another. A device that runs none says why, and can turn the rule off
// alone.
//
// Turning it on names the lists that showed (SidecarMailRulePreview.Version). The
// core refuses it once one of them is not as it was, and they are read again, with
// what the person took out still out.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"
)

// The rules there are (SidecarMailRule.Id). Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailRuleUnopenedLists = "unopened_lists"
)

// Why a rule does not run on this device, on or off (SidecarMailRule.NotHereId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// this device can't run a model
	SidecarMailRuleNoModel = "no_model"
	// it can, once a model is downloaded
	SidecarMailRuleModelNotReady = "model_not_ready"
	// its models could not be read
	SidecarMailRuleModelUnread = "model_unread"
)

// Why what the person asked for was not done (SidecarMailRulesSnapshot.ErrorId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// their lists changed: they are read again, to look at before turning it on
	SidecarMailRuleErrorChanged = "changed"
	SidecarMailRuleErrorFailed  = "failed"
	SidecarMailRuleErrorOffline = "offline"
)

// Called when the page changed. Read GetSnapshotSince; the call says nothing more,
// and comes on a Go thread.
type SidecarMailRulesListener interface {
	MailRulesChanged()
}

// One rule, the same on all of the person's devices but for what this device can
// do.
type SidecarMailRule struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarMailRule* id
	Id string `json:"id"`
	On bool   `json:"on"`
	// Preview shows the lists, from which it is turned on
	CanTurnOn  bool `json:"can_turn_on"`
	CanTurnOff bool `json:"can_turn_off"`
	// why it doesn't run here, on or off: "" where it does. On, it runs on the
	// person's other devices
	NotHereId string `json:"not_here_id"`
	// a model for it can be downloaded here
	CanGetModel bool `json:"can_get_model"`
	// it is being turned on or off
	Working bool `json:"working"`
	// the lists it left, and how many of those in the last 24 hours
	DoneCount  int `json:"done_count"`
	TodayCount int `json:"today_count"`
	// when it last looked, on any device: 0 for not yet
	LastRunMillis int64 `json:"last_run_millis"`
	// its fixed limits: at least so many messages in so many days, and at most so
	// many lists a day
	MessageMinCount int `json:"message_min_count"`
	WindowDays      int `json:"window_days"`
	DayMaxCount     int `json:"day_max_count"`
}

func (self *SidecarMailRule) rowKey() string {
	return self.Key
}

func (self *SidecarMailRule) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailRuleList struct {
	exportedList[*SidecarMailRule]
}

func NewSidecarMailRuleList() *SidecarMailRuleList {
	return &SidecarMailRuleList{
		exportedList: *newExportedList[*SidecarMailRule](),
	}
}

// A list that a rule would leave today. Never logged.
type SidecarMailRuleSender struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// as the sender calls itself: their claim
	Name    string `json:"name"`
	Address string `json:"address"`
	// the sender checks hold for it
	Verified     bool  `json:"verified"`
	MessageCount int   `json:"message_count"`
	LastMillis   int64 `json:"last_millis"`
	// false once the person took it out: the rule keeps it from then on
	Leave bool `json:"leave"`
}

func (self *SidecarMailRuleSender) rowKey() string {
	return self.Key
}

func (self *SidecarMailRuleSender) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailRuleSenderList struct {
	exportedList[*SidecarMailRuleSender]
}

func NewSidecarMailRuleSenderList() *SidecarMailRuleSenderList {
	return &SidecarMailRuleSenderList{
		exportedList: *newExportedList[*SidecarMailRuleSender](),
	}
}

// The lists a rule would leave today, before it is turned on.
type SidecarMailRulePreview struct {
	RuleId string `json:"rule_id"`
	// of the lists: what TurnOn is given. What the person takes out leaves it as
	// it is
	Version int64 `json:"version"`
	// loading until the model has read every list, those it found showing already.
	// Empty: there is none today, and it can be turned on for those to come
	Read *SidecarReadState          `json:"read"`
	List *SidecarListWindow         `json:"list"`
	Rows *SidecarMailRuleSenderList `json:"rows"`
	// those not taken out, and how many of them it leaves at once
	LeaveCount int `json:"leave_count"`
	TodayCount int `json:"today_count"`
	// how many lists the model has read, and will have
	CheckedCount int  `json:"checked_count"`
	ToCheckCount int  `json:"to_check_count"`
	CanTurnOn    bool `json:"can_turn_on"`
	Working      bool `json:"working"`
}

type SidecarMailRulesSnapshot struct {
	Version int64                `json:"version"`
	Read    *SidecarReadState    `json:"read"`
	Rules   *SidecarMailRuleList `json:"rules"`
	// nil while none is open
	Preview *SidecarMailRulePreview `json:"preview"`
	// a SidecarMailRuleError* value, "" for none
	ErrorId string `json:"error_id"`
}

type sidecarDeskMailRule struct {
	id              string
	on              bool
	notHereId       string
	doneCount       int
	todayCount      int
	lastRunMillis   int64
	messageMinCount int
	windowDays      int
	dayMaxCount     int
}

type sidecarDeskMailRuleSender struct {
	key          string
	name         string
	address      string
	verified     bool
	messageCount int
	lastMillis   int64
}

// A preview as far as the model has read. Immutable.
type sidecarDeskMailRulePreview struct {
	// names it for the next list, and for turning the rule on
	review string
	// the lists to leave
	lists        []*sidecarDeskMailRuleSender
	checkedCount int
	toCheckCount int
	done         bool
}

// Each write answers the rules as they stand after it.
type sidecarMailRulesSource interface {
	readMailRules(ctx context.Context) ([]*sidecarDeskMailRule, error)
	// Begins a preview, and with its review asks this device's model about one
	// more list of it.
	readMailRulePreview(ctx context.Context, ruleId string, review string) (*sidecarDeskMailRulePreview, error)
	turnOnMailRule(ctx context.Context, review string, keepKeys []string) ([]*sidecarDeskMailRule, error)
	turnOffMailRule(ctx context.Context, ruleId string) ([]*sidecarDeskMailRule, error)
}

type sidecarMailRulesSettings struct {
	View *sidecarViewSettings
	// The most lists of a preview shown at a time (DESIGN-UI.md, Size-adaptive
	// display).
	LargeCount int
}

func defaultSidecarMailRulesSettings() *sidecarMailRulesSettings {
	return &sidecarMailRulesSettings{
		View:       defaultSidecarViewSettings(),
		LargeCount: 101,
	}
}

// A preview in the state. A change makes another.
type sidecarMailRulePreviewState struct {
	ruleId  string
	version int64
	read    sidecarRead
	// nil until it has begun
	lists *sidecarDeskMailRulePreview
	// the lists taken out, by key
	kept    map[string]bool
	rows    sidecarWindow[SidecarMailRuleSender]
	working bool
}

type sidecarMailRulesState struct {
	read    sidecarRead
	rules   []*sidecarDeskMailRule
	rows    sidecarWindow[SidecarMailRule]
	preview *sidecarMailRulePreviewState
	// the rule being turned on or off, "" for none
	workingId string
	errorId   string
}

// What a write that no answer came to asked for.
type sidecarMailRuleAsked struct {
	ruleId string
	on     bool
}

// The rules of Burner. Its methods return at once and are safe for concurrent use.
type SidecarMailRulesViewController struct {
	*sidecarView[sidecarMailRulesState]
	source   sidecarMailRulesSource
	desk     *sidecarMailDesk
	settings *sidecarMailRulesSettings

	// the view's goroutine's own
	reader       *sidecarReader[sidecarMailRulesState, []*sidecarDeskMailRule]
	previewAsks  sidecarViewAsks
	sends        sidecarViewSends
	ruleKeeper   sidecarRowKeeper[SidecarMailRule]
	senderKeeper sidecarRowKeeper[SidecarMailRuleSender]
	// of the previews, one after another
	previewVersion int64
	// how often it began again by itself since the person asked for it
	previewAgainCount int
	limit             int
	revision          int64
	// nil for none
	asked *sidecarMailRuleAsked
}

func newSidecarMailRulesViewController(
	ctx context.Context,
	source sidecarMailRulesSource,
	desk *sidecarMailDesk,
	settings *sidecarMailRulesSettings,
) *SidecarMailRulesViewController {
	self := &SidecarMailRulesViewController{
		source:   source,
		desk:     desk,
		settings: settings,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailRulesState{}, sidecarViewHooks[sidecarMailRulesState]{
		member: desk.source,
		left: func(state *sidecarMailRulesState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.start,
	})
	self.reader = &sidecarReader[sidecarMailRulesState, []*sidecarDeskMailRule]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMailRulesState) *sidecarRead { return &state.read },
		read:   source.readMailRules,
		set: func(state *sidecarMailRulesState, rules []*sidecarDeskMailRule) bool {
			state.rules = rules
			if asked := self.asked; asked != nil {
				self.asked = nil
				if rule := state.rule(asked.ruleId); rule != nil && rule.on == asked.on {
					// its answer was lost, and it was done
					state.errorId = ""
					if asked.on {
						state.preview = nil
					}
				}
			}
			// they are as the mailbox has them, for what the rows offer
			state.read.answer(len(rules) == 0)
			self.workOut(state)
			return len(rules) == 0
		},
		done: func(err error) {
			if err != nil {
				sidecarViewSet(self.sidecarView, self.workOut)
			}
		},
	}
	return self
}

func (self *SidecarMailRulesViewController) AddListener(listener SidecarMailRulesListener) Sub {
	return self.listen(listener.MailRulesChanged)
}

func (self *SidecarMailRulesViewController) GetSnapshot() *SidecarMailRulesSnapshot {
	return self.GetSnapshotSince(0)
}

// The page as it is now, the preview's rows as what changed since the version the
// app holds; 0 for none.
func (self *SidecarMailRulesViewController) GetSnapshotSince(version int64) *SidecarMailRulesSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarMailRulesSnapshot{
		Version: nowVersion,
		Read:    now.read.snapshot(),
		Rules:   NewSidecarMailRuleList(),
		ErrorId: now.errorId,
	}
	for _, rule := range now.rows.rows {
		snapshot.Rules.Add(rule)
	}
	if now.preview == nil {
		return snapshot
	}
	var heldRows *sidecarWindow[SidecarMailRuleSender]
	if held != nil && held.preview != nil {
		heldRows = &held.preview.rows
	}
	snapshot.Preview = now.preview.snapshot(now.canTurnOn(), heldRows)
	return snapshot
}

func (self *sidecarMailRulePreviewState) snapshot(canTurnOn bool, held *sidecarWindow[SidecarMailRuleSender]) *SidecarMailRulePreview {
	preview := &SidecarMailRulePreview{
		RuleId: self.ruleId, Version: self.version, Read: self.read.snapshot(), Rows: NewSidecarMailRuleSenderList(), CanTurnOn: canTurnOn,
		Working: self.working,
	}
	if self.lists != nil {
		preview.CheckedCount = self.lists.checkedCount
		preview.ToCheckCount = self.lists.toCheckCount
		preview.LeaveCount = len(self.lists.lists) - len(self.keptKeys())
		// the core shows no more than a day's
		preview.TodayCount = preview.LeaveCount
	}
	preview.List = sidecarListWindowOf(&self.rows, held, preview.Rows.Add)
	return preview
}

// The lists of the preview that the person took out.
func (self *sidecarMailRulePreviewState) keptKeys() []string {
	keys := []string{}
	for _, list := range self.lists.lists {
		if self.kept[list.key] {
			keys = append(keys, list.key)
		}
	}
	return keys
}

// Reads the rules again, and what failed of the preview.
func (self *SidecarMailRulesViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
		if preview := self.current().preview; preview != nil && preview.read.failed && !preview.working {
			self.previewAgainCount = 0
			self.readPreview()
		}
	})
}

// Shows the lists that ruleId would leave today. Nothing is left yet.
func (self *SidecarMailRulesViewController) Preview(ruleId string) {
	self.do(func() {
		state := self.current()
		rule := state.rule(ruleId)
		if rule == nil || !state.ruleCanTurnOn(rule) || state.preview != nil && state.preview.ruleId == ruleId && !state.preview.read.failed {
			return
		}
		self.setError("")
		self.previewAgainCount = 0
		self.beginPreview(ruleId, nil)
	})
}

// Takes a list out of the preview, or puts it back in.
func (self *SidecarMailRulesViewController) Leave(key string, leave bool) {
	self.do(func() {
		self.changePreview(func(preview *sidecarMailRulePreviewState) {
			if preview.working || preview.lists == nil || !slices.ContainsFunc(preview.lists.lists, func(list *sidecarDeskMailRuleSender) bool { return list.key == key }) {
				return
			}
			kept := maps.Clone(preview.kept)
			if kept == nil {
				kept = map[string]bool{}
			}
			delete(kept, key)
			if !leave {
				kept[key] = true
			}
			preview.kept = kept
		})
	})
}

func (self *SidecarMailRulesViewController) LoadMore() {
	self.do(func() {
		if preview := self.current().preview; preview != nil && preview.rows.hasOlder {
			self.limit += self.settings.LargeCount - 1
			self.changePreview(func(preview *sidecarMailRulePreviewState) {})
		}
	})
}

// Closes the preview, and nothing was turned on. One that is on its way goes on.
func (self *SidecarMailRulesViewController) CancelPreview() {
	self.do(func() {
		if preview := self.current().preview; preview == nil || preview.working {
			return
		}
		self.previewAsks.drop()
		self.change(func(state *sidecarMailRulesState) {
			state.preview = nil
			state.errorId = ""
		})
	})
}

// Turns the rule on over the lists that show, which are left now but for those
// taken out: the person's consent to those, and to lists like them later. version
// is the preview's.
func (self *SidecarMailRulesViewController) TurnOn(ruleId string, version int64) {
	self.do(func() {
		state := self.current()
		preview := state.preview
		if preview == nil || preview.ruleId != ruleId || !state.canTurnOn() {
			return
		}
		if preview.version != version {
			// others show by now than the ones they agreed to
			self.setError(SidecarMailRuleErrorChanged)
			return
		}
		review, keepKeys := preview.lists.review, preview.keptKeys()
		self.setWorking(ruleId, true)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) ([]*sidecarDeskMailRule, error) {
			return self.source.turnOnMailRule(ctx, review, keepKeys)
		}, func(rules []*sidecarDeskMailRule, err error) {
			self.wrote(ruleId, true, rules, err)
		})
	})
}

// Turns the rule off on all of the person's devices. What has not left yet stays.
func (self *SidecarMailRulesViewController) TurnOff(ruleId string) {
	self.do(func() {
		state := self.current()
		rule := state.rule(ruleId)
		if rule == nil || !rule.on || state.workingId != "" || !state.canChange() {
			return
		}
		self.setWorking(ruleId, false)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) ([]*sidecarDeskMailRule, error) {
			return self.source.turnOffMailRule(ctx, ruleId)
		}, func(rules []*sidecarDeskMailRule, err error) {
			self.wrote(ruleId, false, rules, err)
		})
	})
}

func (self *SidecarMailRulesViewController) ClearError() {
	self.do(func() {
		self.setError("")
	})
}

func (self *SidecarMailRulesViewController) start() {
	self.revision = self.desk.current().inboxRevision
	self.keep(self.desk.follow(func() {
		self.do(self.followDesk)
	}))
	self.reader.ask(false)
	if preview := self.current().preview; preview != nil && !preview.working && !preview.read.answered {
		// the answer was dropped as the screen was hidden
		self.readPreview()
	}
}

// What a rule that is on did shows in its counts.
func (self *SidecarMailRulesViewController) followDesk() {
	revision := self.desk.current().inboxRevision
	if revision == self.revision {
		return
	}
	self.revision = revision
	if slices.ContainsFunc(self.current().rules, func(rule *sidecarDeskMailRule) bool { return rule.on }) {
		self.reader.ask(false)
	}
}

func (self *SidecarMailRulesViewController) setError(errorId string) {
	self.change(func(state *sidecarMailRulesState) {
		state.errorId = errorId
	})
}

func (self *SidecarMailRulesViewController) setWorking(ruleId string, turnsOn bool) {
	sidecarViewSet(self.sidecarView, func(state *sidecarMailRulesState) {
		state.workingId = ruleId
		state.errorId = ""
		if turnsOn {
			preview := *state.preview
			preview.working = true
			state.preview = &preview
		}
		self.workOut(state)
	})
}

// What became of a turning on or off.
func (self *SidecarMailRulesViewController) wrote(ruleId string, on bool, rules []*sidecarDeskMailRule, err error) {
	if errors.Is(err, errSidecarViewLeft) {
		return
	}
	var refusal *sidecarMailRefusal
	unknown := errors.As(err, &refusal) && refusal.unknown
	changed := sidecarMailErrorIdOf(err) == sidecarMailCodeRuleChanged
	var kept map[string]bool
	sidecarViewSet(self.sidecarView, func(state *sidecarMailRulesState) {
		state.workingId = ""
		if state.preview != nil && on {
			kept = state.preview.kept
			preview := *state.preview
			preview.working = false
			state.preview = &preview
		}
		switch {
		case err == nil:
			state.rules = rules
			if on {
				state.preview = nil
			}
		case changed:
			state.errorId = SidecarMailRuleErrorChanged
		default:
			state.errorId = sidecarMailRuleErrorOf(err)
		}
		self.workOut(state)
	})
	if err == nil {
		return
	}
	if unknown {
		self.asked = &sidecarMailRuleAsked{ruleId: ruleId, on: on}
	}
	// what stands, whatever came of it
	self.reader.ask(false)
	if on && changed {
		self.previewAgainCount = 0
		self.beginPreview(ruleId, kept)
	}
}

// How often a preview begins again by itself before it says that it failed. A device too slow for it, or another page's
// preview in its place, would have it begin for ever.
const sidecarMailRulePreviewAgainMaxCount = 3

func sidecarMailRuleErrorOf(err error) string {
	if sidecarIsOffline(err) || sidecarMailErrorIdOf(err) == sidecarMailCodeHolderOffline {
		return SidecarMailRuleErrorOffline
	}
	return SidecarMailRuleErrorFailed
}

// Begins a preview in place of the one that shows, with what the person took out
// of that one still out.
func (self *SidecarMailRulesViewController) beginPreview(ruleId string, kept map[string]bool) {
	self.previewVersion += 1
	self.limit = self.settings.LargeCount - 1
	self.change(func(state *sidecarMailRulesState) {
		state.preview = &sidecarMailRulePreviewState{ruleId: ruleId, version: self.previewVersion, kept: kept}
	})
	self.readPreview()
}

// Reads the preview on, one list after another, from where it is.
func (self *SidecarMailRulesViewController) readPreview() {
	preview := self.current().preview
	if preview == nil {
		return
	}
	review := ""
	if preview.lists != nil {
		review = preview.lists.review
	}
	self.changePreview(func(preview *sidecarMailRulePreviewState) {
		preview.read.begin(true)
	})
	ruleId := preview.ruleId
	sidecarViewAsk(self.sidecarView, &self.previewAsks, func(ctx context.Context) (*sidecarDeskMailRulePreview, error) {
		return self.source.readMailRulePreview(ctx, ruleId, review)
	}, func(lists *sidecarDeskMailRulePreview, err error) {
		self.tookPreview(review, lists, err)
	})
}

func (self *SidecarMailRulesViewController) tookPreview(review string, lists *sidecarDeskMailRulePreview, err error) {
	preview := self.current().preview
	if preview == nil {
		return
	}
	switch errorId := sidecarMailErrorIdOf(err); {
	case err == nil && review != "" && !lists.done && lists.checkedCount <= preview.lists.checkedCount:
		// nothing more was read, and would be asked for on and on
		err = &sidecarReadError{}
	case err == nil:
	case errorId == sidecarMailCodeRuleChanged && review != "" && self.previewAgainCount < sidecarMailRulePreviewAgainMaxCount:
		// it stood for too long, or the mail's process began again
		self.previewAgainCount += 1
		self.beginPreview(preview.ruleId, preview.kept)
		return
	case errorId == sidecarMailCodeRuleNotHere:
		// the rule says why
		self.change(func(state *sidecarMailRulesState) {
			state.preview = nil
		})
		self.reader.ask(false)
		return
	}
	if err != nil {
		self.changePreview(func(preview *sidecarMailRulePreviewState) {
			preview.read.fail(err, time.Time{})
		})
		return
	}
	self.changePreview(func(preview *sidecarMailRulePreviewState) {
		preview.lists = lists
		if lists.done {
			preview.read.answer(len(lists.lists) == 0)
		}
	})
	if !lists.done {
		self.readPreview()
	}
}

// Changes the preview that shows, if any, with its rows.
func (self *SidecarMailRulesViewController) changePreview(change func(preview *sidecarMailRulePreviewState)) {
	if self.current().preview == nil {
		return
	}
	sidecarViewSet(self.sidecarView, func(state *sidecarMailRulesState) {
		preview := *state.preview
		change(&preview)
		rows := []*SidecarMailRuleSender{}
		count := 0
		if preview.lists != nil {
			count = len(preview.lists.lists)
			for _, list := range preview.lists.lists[:min(count, self.limit)] {
				rows = append(rows, &SidecarMailRuleSender{
					Key: list.key, Name: sidecarMailLine(list.name), Address: sidecarMailLine(list.address), Verified: list.verified,
					MessageCount: list.messageCount, LastMillis: list.lastMillis, Leave: !preview.kept[list.key],
				})
			}
		}
		preview.rows = self.senderKeeper.keep(&preview.rows, rows, count)
		state.preview = &preview
	})
}

func (self *sidecarMailRulesState) rule(ruleId string) *sidecarDeskMailRule {
	for _, rule := range self.rules {
		if rule.id == ruleId {
			return rule
		}
	}
	return nil
}

// Whether the rules are as the mailbox has them.
func (self *sidecarMailRulesState) canChange() bool {
	return self.read.answered && !self.read.failed && !self.read.offline
}

func (self *sidecarMailRulesState) ruleCanTurnOn(rule *sidecarDeskMailRule) bool {
	return !rule.on && rule.notHereId == "" && self.workingId == "" && self.canChange()
}

// Whether the preview that shows can be agreed to: all of it was read.
func (self *sidecarMailRulesState) canTurnOn() bool {
	if self.preview == nil || self.preview.working || self.preview.lists == nil || !self.preview.lists.done || !self.preview.read.answered {
		return false
	}
	rule := self.rule(self.preview.ruleId)
	return rule != nil && self.ruleCanTurnOn(rule)
}

// Works out the rules that show, in a state that is being changed.
func (self *SidecarMailRulesViewController) workOut(state *sidecarMailRulesState) {
	rows := make([]*SidecarMailRule, 0, len(state.rules))
	for _, rule := range state.rules {
		rows = append(rows, &SidecarMailRule{
			Key: rule.id, Id: rule.id, On: rule.on, CanTurnOn: state.ruleCanTurnOn(rule),
			CanTurnOff: rule.on && state.workingId == "" && state.canChange(), NotHereId: rule.notHereId,
			CanGetModel: rule.notHereId == SidecarMailRuleModelNotReady, Working: state.workingId == rule.id,
			DoneCount: rule.doneCount, TodayCount: rule.todayCount, LastRunMillis: rule.lastRunMillis,
			MessageMinCount: rule.messageMinCount, WindowDays: rule.windowDays, DayMaxCount: rule.dayMaxCount,
		})
	}
	state.rows = self.ruleKeeper.keep(&state.rows, rows, len(rows))
}
