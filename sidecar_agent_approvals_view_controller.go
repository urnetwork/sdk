//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_approvals_view_controller.go -- what agents ask the person to approve, each whole with its decisions:
// beside a run (DESIGN-UI.md's T1), at the head of the agents' feed (T5) and on an agent's page (T8). Settings > Pending
// approvals has every other kind too, a teammate's request for a session among them, and those past the ones shown here.
//
// A decision is made on the very request that was shown: Decide names its version, and the core compares it again as it
// decides. It is sent once. One whose answer was lost may have been decided, so it waits for the next read, which says.

import (
	"cmp"
	"context"
	"reflect"
	"slices"
)

// The tunables of the agents' approvals.
// The core's name of the action that a run's held result asks for, which has a page of its own.
const sidecarDeliveryReview = "delivery_review"

type sidecarAgentApprovalsSettings struct {
	// The most requests shown, the newest. 50 whole texts are several screens; the rest are in Settings.
	ShownCount int
	View       *sidecarViewSettings
}

func defaultSidecarAgentApprovalsSettings() *sidecarAgentApprovalsSettings {
	return &sidecarAgentApprovalsSettings{
		ShownCount: 50,
		View:       defaultSidecarViewSettings(),
	}
}

// One request, whole. Immutable.
type SidecarAgentApproval struct {
	// the approval's id as a run's thread names it (SidecarThreadItem's approval_id), without the "request:" of Detail.Key.
	// Another text for a request that has no id, or one that another request has too: neither is decided here
	Key string `json:"key"`
	// rises when anything of it changes; Decide names it
	Version int64 `json:"version"`
	// who asks, "" where an older daemon does not say
	AgentId string `json:"agent_id"`
	RunId   string `json:"run_id"`
	// its run read content from outside, whose words may be another's: said beside its decisions
	Tainted bool `json:"tainted"`
	// what is asked, as the decision signs it
	Detail *SidecarApprovalDetail `json:"detail"`
	// The member's other devices that can answer it, by name, the one added last first: to be named where this device
	// may not decide it, never as one that is on now. At most three, or two and AnswerDevicesMore: or another of the
	// person's devices. Empty where none is known, and then no device is named
	AnswerDevices     *StringList `json:"answer_devices"`
	AnswerDevicesMore bool        `json:"answer_devices_more"`
	// a run's result that did not pass review, "" for none: it is read and decided on its own page
	ReviewRunId string `json:"review_run_id"`
	// with ReviewRunId: the reviewer's reasons, what waits and until when, as fields; nil for none, and from an older core,
	// whose request is only its text
	Review *SidecarDeliveryReview `json:"review"`
	// the decision that is on its way, a SidecarDecision* value, "" for none
	DecidingId string `json:"deciding_id"`
	// what came of the last one, a SidecarApprovalsOutcome* value, whose words say it all: OutcomeText is always empty
	OutcomeId   string `json:"outcome_id"`
	OutcomeText string `json:"outcome_text"`
	// one refused: the core's own line in English, for support
	OutcomeSupportText string `json:"outcome_support_text"`
	// see SidecarApprovalsSnapshot
	OutcomeReasonId string `json:"outcome_reason_id"`
	// see SidecarApprovalsSnapshot
	OutcomePresenceId string `json:"outcome_presence_id"`
	// see SidecarApprovalsSnapshot
	OutcomeUnlockId string `json:"outcome_unlock_id"`
	// "Stop asking in this session", a SidecarThreadStopAsking* value: where the request's warning is act_offline, on ur.io.
	// "" elsewhere, also in the apps, whose run's thread offers it
	StopAskingId string `json:"stop_asking_id"`
	// with failed: why the run's device wasn't reached, a SidecarThreadLink* value, or "" for one that answered and refused
	StopAskingErrorId string `json:"stop_asking_error_id"`
}

type SidecarAgentApprovalList struct {
	exportedList[*SidecarAgentApproval]
}

func NewSidecarAgentApprovalList() *SidecarAgentApprovalList {
	return &SidecarAgentApprovalList{
		exportedList: *newExportedList[*SidecarAgentApproval](),
	}
}

// The requests now. Immutable. Version rises with every change.
type SidecarAgentApprovalsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the agent they are of, "" for every agent
	AgentId string `json:"agent_id"`
	// the newest first
	Approvals *SidecarAgentApprovalList `json:"approvals"`
	// how many wait, those that are not shown among them
	WaitingCount int64 `json:"waiting_count"`
	// how many of them this device may decide
	DecidableCount int64 `json:"decidable_count"`
	// the last read lacked requests, as while a device catches up with what hundreds of runs write: the page says that it
	// still reads, over what is shown, and never that nothing waits. The next read goes on where that one stopped
	RequestsUnread bool `json:"requests_unread"`
}

type SidecarAgentApprovalsListener interface {
	AgentApprovalsChanged()
}

// A request as it was read. Immutable.
type sidecarAgentApprovalCard struct {
	*sidecarApprovalCard
	// what key answers, "" for the row's own key
	bareId      string
	agentId     string
	runId       string
	reviewRunId string
	review      *SidecarDeliveryReview
	tainted     bool
}

func (self *sidecarAgentApprovalCard) key() string {
	return cmp.Or(self.bareId, self.row.Key)
}

// Whether both show a person the same.
func (self *sidecarAgentApprovalCard) same(other *sidecarAgentApprovalCard) bool {
	detail := other.detail
	// that nobody waits any more is said beside the same request
	detail.Retired = self.detail.Retired
	if reflect.DeepEqual(self.detail.Files.unseen(), detail.Files.unseen()) {
		// and which of its files the person has seen since
		detail.Files = self.detail.Files
	}
	if detail.AnswerUnsent != self.detail.AnswerUnsent {
		// and so is that the person answered it on this device
		detail.AnswerUnsent, detail.CanApprove, detail.CanDeny, detail.CanRevoke =
			self.detail.AnswerUnsent, self.detail.CanApprove, self.detail.CanDeny, self.detail.CanRevoke
	}
	return self.agentId == other.agentId && self.runId == other.runId && self.reviewRunId == other.reviewRunId &&
		self.review.encoding() == other.review.encoding() && self.tainted == other.tainted && self.answerDevices.equal(other.answerDevices) &&
		reflect.DeepEqual(&self.detail, &detail)
}

// Where the requests are. Safe for concurrent use.
type sidecarAgentApprovalsSource interface {
	// tells of each change until ctx ends
	follow(ctx context.Context, changed func())
	// the agents' requests alone, in any order
	pending(ctx context.Context) ([]*sidecarAgentApprovalCard, error)
	// decides the request card shows, and no other. An error is an answer that did not come
	decide(ctx context.Context, card *sidecarAgentApprovalCard, decision string) (sidecarApprovalAnswer, error)
}

// A source that knows whether its last read lacked requests (SidecarAgentApprovalsSnapshot.RequestsUnread).
type sidecarAgentApprovalsUnreadSource interface {
	requestsUnread() bool
}

// A request and where its decision stands. Immutable: a change is another value.
type sidecarAgentApprovalEntry struct {
	card           *sidecarAgentApprovalCard
	version        int64
	decidingId     string
	outcomeId      string
	outcomeSupport string
	reasonId       string
	presenceId     string
	unlockId       string
	// see SidecarAgentApproval
	stopAskingId      string
	stopAskingErrorId string
}

type sidecarAgentApprovalsState struct {
	read    sidecarRead
	agentId string
	// every agent's, the newest first
	entries []*sidecarAgentApprovalEntry
	// see SidecarAgentApprovalsSnapshot
	requestsUnread bool
}

// The requests' controller. Safe for concurrent use.
type SidecarAgentApprovalsViewController struct {
	*sidecarView[sidecarAgentApprovalsState]
	source   sidecarAgentApprovalsSource
	settings *sidecarAgentApprovalsSettings

	// the rest is the view's goroutine's
	news      sidecarViewPace
	reads     sidecarReader[sidecarAgentApprovalsState, []*sidecarAgentApprovalCard]
	decides   sidecarViewSends
	stops     sidecarViewSends
	isStarted bool
	// the versions given so far
	versionCount int64
	// those decided here, until a read no longer has them
	decided map[string]bool
}

func newSidecarAgentApprovalsViewController(
	ownerCtx context.Context,
	source sidecarAgentApprovalsSource,
	member sidecarViewMember,
	settings *sidecarAgentApprovalsSettings,
) *SidecarAgentApprovalsViewController {
	self := &SidecarAgentApprovalsViewController{
		source:   source,
		settings: settings,
		decided:  map[string]bool{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarAgentApprovalsState{}, sidecarViewHooks[sidecarAgentApprovalsState]{
		member: member,
		left: func(state *sidecarAgentApprovalsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: self.follow,
		stop: func() {
			if self.isStarted {
				self.isStarted = false
				self.reads.drop()
			}
		},
	})
	self.reads = sidecarReader[sidecarAgentApprovalsState, []*sidecarAgentApprovalCard]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAgentApprovalsState) *sidecarRead { return &state.read },
		read:   source.pending,
		set: func(state *sidecarAgentApprovalsState, cards []*sidecarAgentApprovalCard) bool {
			state.entries = self.merged(state.entries, cards)
			return len(state.entries) == 0
		},
		done: func(err error) {
			unread, ok := source.(sidecarAgentApprovalsUnreadSource)
			self.change(func(state *sidecarAgentApprovalsState) {
				state.requestsUnread = ok && unread.requestsUnread()
				if state.read.hidden != "" {
					state.entries, state.requestsUnread = nil, false
				}
			})
		},
	}
	return self
}

func (self *SidecarAgentApprovalsViewController) AddListener(listener SidecarAgentApprovalsListener) Sub {
	return self.listen(listener.AgentApprovalsChanged)
}

func (self *SidecarAgentApprovalsViewController) GetSnapshot() *SidecarAgentApprovalsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarAgentApprovalsSnapshot{
		Version:   version,
		Read:      state.read.snapshot(),
		AgentId:   state.agentId,
		Approvals: NewSidecarAgentApprovalList(),

		RequestsUnread: state.requestsUnread,
	}
	for _, entry := range state.entries {
		if state.agentId != "" && state.agentId != entry.card.agentId {
			continue
		}
		snapshot.WaitingCount += 1
		if entry.card.row.CanDecide {
			snapshot.DecidableCount += 1
		}
		if snapshot.Approvals.Len() < self.settings.ShownCount {
			shown := entry.shown()
			if shown.StopAskingId = self.stopAsking(entry); shown.StopAskingId == SidecarThreadStopAskingFailed {
				shown.StopAskingErrorId = entry.stopAskingErrorId
			}
			snapshot.Approvals.Add(shown)
		}
	}
	if state.read.answered && snapshot.WaitingCount == 0 && snapshot.Read.State == SidecarReadContent {
		// others wait, and none of this agent
		snapshot.Read.State = SidecarReadEmpty
	}
	return snapshot
}

func (self *sidecarAgentApprovalEntry) shown() *SidecarAgentApproval {
	detail := self.card.detail
	detail.Version = self.version
	// every list is a new one: the app could write to it
	detail.Fields = self.card.detail.Fields.copied()
	detail.SupportFields = self.card.detail.SupportFields.copied()
	detail.Reasons = self.card.detail.Reasons.copied()
	detail.Warnings = self.card.detail.Warnings.copied()
	detail.Meanings = self.card.detail.Meanings.copied()
	detail.Flags = NewStringList()
	detail.Flags.addAll(self.card.detail.Flags.getAll()...)
	detail.Workers = NewSidecarApprovalWorkerList()
	detail.Events = NewSidecarApprovalEventList()
	for _, event := range self.card.detail.Events.getAll() {
		shown := *event
		shown.Version = self.version
		shown.Warnings = event.Warnings.copied()
		// the whole of a calendar write is decided here. Its events one by one are Settings'
		shown.On = true
		detail.Events.Add(&shown)
	}
	detail.OnCount = int64(detail.Events.Len())
	detail.Files = self.card.detail.Files.copied()
	detail.OffersApprove = detail.CanApprove
	detail.Instead = nil
	if !detail.OffersApprove {
		detail.Instead = self.card.detail.Instead.copied()
	}
	isFree := self.decidingId == "" && self.card.reviewRunId == ""
	detail.CanApprove = detail.CanApprove && isFree && !detail.Files.waits()
	detail.CanDeny = detail.CanDeny && isFree
	detail.CanRevoke, detail.SignOutHintId = false, SidecarSignOutHintNone
	if detail.AnswerUnsent {
		// what came of an earlier try is over
		unsent := *self
		unsent.outcomeId, unsent.outcomeSupport, unsent.reasonId, unsent.presenceId, unsent.unlockId = SidecarApprovalsOutcomeUnsent, "", "", "", ""
		self = &unsent
	}
	return &SidecarAgentApproval{
		Key:                self.card.key(),
		Version:            self.version,
		AgentId:            self.card.agentId,
		RunId:              self.card.runId,
		Tainted:            self.card.tainted,
		Detail:             &detail,
		AnswerDevices:      self.card.answerDevices.list(),
		AnswerDevicesMore:  self.card.answerDevices.more,
		ReviewRunId:        self.card.reviewRunId,
		Review:             self.card.review,
		DecidingId:         self.decidingId,
		OutcomeId:          self.outcomeId,
		OutcomeSupportText: self.outcomeSupport,
		OutcomeReasonId:    self.reasonId,
		OutcomePresenceId:  self.presenceId,
		OutcomeUnlockId:    self.unlockId,
	}
}

// Shows the requests of one agent alone, "" for every agent.
func (self *SidecarAgentApprovalsViewController) SetAgent(agentId string) {
	agentId = idTextOf(agentId)
	self.do(func() {
		if self.current().agentId != agentId {
			self.change(func(state *sidecarAgentApprovalsState) { state.agentId = agentId })
		}
	})
}

// Reads the requests again, for the person's Retry or pull.
func (self *SidecarAgentApprovalsViewController) Retry() {
	self.do(func() {
		self.reads.ask(true)
	})
}

// Decides the request of key as it was shown at version: a SidecarDecision* value it offers. A key that two rows could
// mean decides neither, and one of a run's held result, which has a page of its own, decides nothing.
func (self *SidecarAgentApprovalsViewController) Decide(key string, version int64, decision string) {
	self.do(func() {
		i := self.askedIndexOf(key)
		if i < 0 {
			return
		}
		entry := self.current().entries[i]
		if entry.version != version || !entry.shown().Detail.takes(decision) {
			return
		}
		self.set(key, func(entry *sidecarAgentApprovalEntry) {
			entry.decidingId = decision
			entry.outcomeId = SidecarApprovalsOutcomeNone
			entry.outcomeSupport = ""
			entry.reasonId = ""
			entry.presenceId = ""
			entry.unlockId = ""
		})
		card := entry.card
		sidecarViewSend(self.sidecarView, &self.decides, func(ctx context.Context) (sidecarApprovalAnswer, error) {
			return self.source.decide(ctx, card, decision)
		}, func(answer sidecarApprovalAnswer, err error) {
			if err != nil {
				answer = sidecarApprovalAnswer{outcomeId: SidecarApprovalsOutcomeUnknown}
			}
			if answer.outcomeId == SidecarApprovalsOutcomeDone {
				self.decided[key] = true
				self.change(func(state *sidecarAgentApprovalsState) {
					state.entries = slices.DeleteFunc(slices.Clone(state.entries), func(entry *sidecarAgentApprovalEntry) bool {
						return entry.card.key() == key
					})
					state.read.empty = len(state.entries) == 0
				})
			}
			self.set(key, func(entry *sidecarAgentApprovalEntry) {
				entry.outcomeId = answer.outcomeId
				entry.outcomeSupport = answer.support
				entry.reasonId = answer.reasonId
				entry.presenceId = answer.presenceId
				entry.unlockId = answer.unlockId
				if answer.outcomeId != SidecarApprovalsOutcomeUnknown {
					entry.decidingId = ""
				}
			})
			// a read from now on: one that may have been decided takes no other decision until it says that it still waits
			if self.isStarted {
				self.reads.drop()
				self.reads.ask(false)
			}
		})
	})
}

// The one request that key names by its approval id. -1 where none does, where another row has the same id, whatever it
// is, and where the row is a held result's: what a person decides is never looked for among another kind.
func (self *SidecarAgentApprovalsViewController) askedIndexOf(key string) int {
	found := -1
	for i, entry := range self.current().entries {
		if key == "" || entry.card.detail.ApprovalId != key {
			continue
		}
		if 0 <= found {
			return -1
		}
		found = i
	}
	if 0 <= found {
		detail := self.current().entries[found].card.detail
		if detail.KindId != SidecarApprovalKindRequest || detail.ActionId == sidecarDeliveryReview {
			return -1
		}
	}
	return found
}

func (self *SidecarAgentApprovalsViewController) indexOf(key string) int {
	return slices.IndexFunc(self.current().entries, func(entry *sidecarAgentApprovalEntry) bool { return entry.card.key() == key })
}

func (self *SidecarAgentApprovalsViewController) set(key string, change func(entry *sidecarAgentApprovalEntry)) {
	i := self.indexOf(key)
	if i < 0 {
		return
	}
	self.change(func(state *sidecarAgentApprovalsState) {
		next := *state.entries[i]
		change(&next)
		next.version = self.nextVersion()
		state.entries = slices.Clone(state.entries)
		state.entries[i] = &next
	})
}

func (self *SidecarAgentApprovalsViewController) nextVersion() int64 {
	self.versionCount += 1
	return self.versionCount
}

func (self *SidecarAgentApprovalsViewController) follow() {
	self.isStarted = true
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.do(func() {
			sidecarViewPaced(self.sidecarView, &self.news, func() {
				if self.isStarted {
					self.reads.ask(false)
				}
			})
		})
	})
	self.reads.ask(false)
}

// The requests that cards has, each as it was held where it is the same one. For the state's change.
func (self *SidecarAgentApprovalsViewController) merged(held []*sidecarAgentApprovalEntry, cards []*sidecarAgentApprovalCard) []*sidecarAgentApprovalEntry {
	heldOf := map[string]*sidecarAgentApprovalEntry{}
	for _, entry := range held {
		heldOf[entry.card.key()] = entry
	}
	isDecided := map[string]bool{}
	entries := make([]*sidecarAgentApprovalEntry, 0, len(cards))
	for _, card := range cards {
		key := card.key()
		if self.decided[key] {
			// the core still has it: it was decided since
			isDecided[key] = true
			if !card.detail.AnswerUnsent {
				continue
			}
		}
		entry := heldOf[key]
		switch {
		case entry == nil:
			entry = &sidecarAgentApprovalEntry{card: card, version: self.nextVersion()}
		case entry.decidingId == "" && !entry.card.same(card) && card.disclosesMore(entry.card.sidecarApprovalCard):
			// the same request, which lacked a disclosure's line before
			entry = &sidecarAgentApprovalEntry{card: card, version: self.nextVersion()}
		case !entry.card.same(card):
			// what was decided or refused was another request
			entry = &sidecarAgentApprovalEntry{card: card, version: self.nextVersion(), outcomeId: SidecarApprovalsOutcomeChanged}
		case entry.outcomeId == SidecarApprovalsOutcomeUnknown && entry.decidingId != "":
			next := *entry
			next.card, next.decidingId, next.version = card, "", self.nextVersion()
			entry = &next
		default:
			next := *entry
			if next.card.detail.Retired != card.detail.Retired || next.card.detail.AnswerUnsent != card.detail.AnswerUnsent ||
				next.card.detail.Files.waits() != card.detail.Files.waits() {
				next.version = self.nextVersion()
			}
			next.card = card
			entry = &next
		}
		entries = append(entries, entry)
	}
	self.decided = isDecided
	slices.SortStableFunc(entries, func(a *sidecarAgentApprovalEntry, b *sidecarAgentApprovalEntry) int {
		return cmp.Or(cmp.Compare(b.card.row.AtMillis, a.card.row.AtMillis), cmp.Compare(a.card.key(), b.card.key()))
	})
	return entries
}
