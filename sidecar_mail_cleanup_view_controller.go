//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_cleanup_view_controller.go -- the Block Wizard (DESIGN-UI.md B23),
// its summary (B24), one sender to block (B26), and a decision changed (B25).
//
// A choice is saved in the mailbox as it is made, so another device can go on
// with the cleanup, and nothing is blocked by it. Only Finish, or Block of one
// sender, blocks: it names the review of the very cards that were shown, and the
// core refuses it for any other. The next card shows at once while the choice
// before it saves; a choice that does not save brings its card back.
//
// Finish and Block are made once for each press. Where no answer came, the
// mailbox says whether it was done.

import (
	"context"
	"errors"
	"slices"
	"time"
)

// What a card is offered as (SidecarMailCleanupCard.Choice, Choose). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarMailCleanupUndecided = ""
	SidecarMailCleanupKeep      = "keep"
	// decided another time: it is offered again after the others
	SidecarMailCleanupLater = "later"
	SidecarMailCleanupBlock = "block"
	// the list is asked to stop as well
	SidecarMailCleanupUnsubscribe = "unsubscribe_block"
)

// What the screen shows (SidecarMailCleanupSnapshot.Page). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailCleanupPageNone = ""
	// one card after another: Index
	SidecarMailCleanupPageCard = "card"
	// every choice, to look at and change, before Finish
	SidecarMailCleanupPageSummary = "summary"
	// one sender, before Block
	SidecarMailCleanupPageSender = "sender"
	SidecarMailCleanupPageDone   = "done"
)

// Called when the cleanup changed. Read GetSnapshot; the call says nothing more,
// and comes on a Go thread.
type SidecarMailCleanupListener interface {
	MailCleanupChanged()
}

// One sender. Never logged.
type SidecarMailCleanupCard struct {
	Key string `json:"key"`
	// as the sender calls itself: their claim
	Name string `json:"name"`
	// list, spam, person or other
	Kind string `json:"kind"`
	// the sender checks hold for it
	Verified bool `json:"verified"`
	// what came of it, and how many of those were opened
	MessageCount int `json:"message_count"`
	OpenedCount  int `json:"opened_count"`
	// its latest subjects, and why it is offered, as the mail's words for it
	Subjects  *StringList `json:"subjects"`
	ReasonIds *StringList `json:"reason_ids"`
	// why the list is not asked to stop, "" where it is
	WhyId string `json:"why_id"`
	// a SidecarMailCleanup* value
	Choice string `json:"choice"`
	// the choice its main button makes: block, or unsubscribe_block
	Primary string `json:"primary"`
}

type SidecarMailCleanupCardList struct {
	exportedList[*SidecarMailCleanupCard]
}

func NewSidecarMailCleanupCardList() *SidecarMailCleanupCardList {
	return &SidecarMailCleanupCardList{
		exportedList: *newExportedList[*SidecarMailCleanupCard](),
	}
}

type SidecarMailCleanupSnapshot struct {
	Version int64 `json:"version"`
	// empty: there is nobody to decide on. With an ErrorId of MAIL_INVALID for one
	// sender, that sender is decided already or a cleanup is not finished
	Read *SidecarReadState `json:"read"`
	// a SidecarMailCleanupPage* value
	Page string `json:"page"`
	// the card that shows, of Cards
	Index int                         `json:"index"`
	Cards *SidecarMailCleanupCardList `json:"cards"`
	// it was begun before, here or on another device
	Resumed bool `json:"resumed"`
	// it changes one decision of Blocked senders
	OneChange bool `json:"one_change"`
	CanBack   bool `json:"can_back"`
	// a choice is on its way
	Saving bool `json:"saving"`
	// the choice for this card did not save, and why
	FailedKey     string `json:"failed_key"`
	FailedErrorId string `json:"failed_error_id"`
	// the cleanup was changed on another device: what shows is that one's
	Changed bool `json:"changed"`

	// how many are chosen for each, those who are asked to stop among the blocked
	BlockedCount       int `json:"blocked_count"`
	KeptCount          int `json:"kept_count"`
	LaterCount         int `json:"later_count"`
	UnsubscribingCount int `json:"unsubscribing_count"`
	// those who wait outside this cleanup: More to review
	LeftCount int `json:"left_count"`

	// what Finish is given: it is of the cards that show
	Review    string           `json:"review"`
	CanFinish bool             `json:"can_finish"`
	Task      *SidecarMailTask `json:"task"`
}

type sidecarDeskBlockCard struct {
	key          string
	name         string
	kind         string
	verified     bool
	messageCount int
	openedCount  int
	subjects     []string
	reasonIds    []string
	unsubscribe  string
	whyId        string
	choice       string
}

func (self *sidecarDeskBlockCard) primary() string {
	if self.kind == "list" && (self.unsubscribe == "post" || self.unsubscribe == "mailto") {
		return SidecarMailCleanupUnsubscribe
	}
	return SidecarMailCleanupBlock
}

func (self *sidecarDeskBlockCard) with(choice string) *sidecarDeskBlockCard {
	card := *self
	card.choice = choice
	return &card
}

func (self *sidecarDeskBlockCard) equal(card *sidecarDeskBlockCard) bool {
	return self.key == card.key && self.name == card.name && self.kind == card.kind && self.verified == card.verified &&
		self.messageCount == card.messageCount && self.openedCount == card.openedCount && self.unsubscribe == card.unsubscribe &&
		self.whyId == card.whyId && self.choice == card.choice && slices.Equal(self.subjects, card.subjects) &&
		slices.Equal(self.reasonIds, card.reasonIds)
}

// The cards of one cleanup. Immutable.
type sidecarDeskBlockBatch struct {
	// names the cards with their choices, "" where none is saved
	review    string
	cards     []*sidecarDeskBlockCard
	leftCount int
	resumed   bool
	done      bool
}

// One decision of the history.
type sidecarDeskBlockEntry struct {
	card           *sidecarDeskBlockCard
	state          string
	failureId      string
	timeMillis     int64
	unsubscribeUrl string
	subscribeUrl   string
	// the person's rule that made it, which blocks nobody: "" for their own
	ruleId string
	// the person keeps the list from the rule
	kept bool
}

type sidecarDeskBlockHistory struct {
	// newest first
	entries []*sidecarDeskBlockEntry
	// those whose mail is refused now
	blockedCount int
}

// Why nothing was done: what was confirmed is not what the mailbox holds now.
const SidecarMailErrorCleanupChanged = "cleanup_changed"

// What a cleanup reads and changes.
type sidecarMailCleanupSource interface {
	// The cleanup that is not finished, else a new one; of the Spam folder's
	// senders alone where spam is true.
	readBlockBatch(ctx context.Context, spam bool) (*sidecarDeskBlockBatch, error)
	// The sender of a message as one card, and nothing is begun.
	previewBlockSender(ctx context.Context, messageId string) (*sidecarDeskBlockBatch, error)
	// Begins the cleanup of that one sender.
	beginBlockSender(ctx context.Context, messageId string) (*sidecarDeskBlockBatch, error)
	decideBlock(ctx context.Context, key string, choice string) error
	finishBlock(ctx context.Context, review string) (*sidecarDeskBlockBatch, error)
	readBlockHistory(ctx context.Context) (*sidecarDeskBlockHistory, error)
}

type sidecarMailCleanupSettings struct {
	View *sidecarViewSettings
	// The most cards of a cleanup, the core's own bound: 12.
	CardMaxCount int
}

func defaultSidecarMailCleanupSettings() *sidecarMailCleanupSettings {
	return &sidecarMailCleanupSettings{
		View:         defaultSidecarViewSettings(),
		CardMaxCount: 12,
	}
}

type sidecarMailCleanupState struct {
	read sidecarRead
	page string
	// as the mailbox had them last, with the choices made here since
	cards     []*sidecarDeskBlockCard
	index     int
	editing   bool
	resumed   bool
	oneChange bool
	changed   bool
	leftCount int
	// of cards, "" while a choice is not saved yet
	review string
	// a choice, or the review of what was chosen, is on its way
	saving bool
	// the choice that did not save, as far as is known
	failedKey     string
	failedChoice  string
	failedErrorId string
	task          sidecarMailTask
}

// Which cleanup a screen is of.
type sidecarMailCleanupWay struct {
	spam bool
	// the message whose sender is to be blocked
	messageId string
	// the decision to change
	key    string
	choice string
}

// The Block Wizard. Its methods return at once and are safe for concurrent use.
type SidecarMailCleanupViewController struct {
	*sidecarView[sidecarMailCleanupState]
	source   sidecarMailCleanupSource
	settings *sidecarMailCleanupSettings

	// the view's goroutine's own
	way   *sidecarMailCleanupWay
	asks  sidecarViewAsks
	sends sidecarViewSends
	// the choices on their way, and the number of the cleanup they are of
	savingCount int
	number      int64
	showing     bool
	// the decision to change is on its way to its cleanup
	staging bool
}

func newSidecarMailCleanupViewController(
	ctx context.Context,
	source sidecarMailCleanupSource,
	member sidecarViewMember,
	settings *sidecarMailCleanupSettings,
) *SidecarMailCleanupViewController {
	self := &SidecarMailCleanupViewController{
		source:   source,
		settings: settings,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailCleanupState{}, sidecarViewHooks[sidecarMailCleanupState]{
		member: member,
		left: func(state *sidecarMailCleanupState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.showing = true
			self.follow()
		},
		stop: func() {
			self.showing = false
		},
	})
	return self
}

func (self *SidecarMailCleanupViewController) AddListener(listener SidecarMailCleanupListener) Sub {
	return self.listen(listener.MailCleanupChanged)
}

func (self *SidecarMailCleanupViewController) GetSnapshot() *SidecarMailCleanupSnapshot {
	now, version, _ := self.since(0)
	snapshot := &SidecarMailCleanupSnapshot{
		Version:       version,
		Read:          now.read.snapshot(),
		Page:          now.page,
		Index:         now.index,
		Cards:         NewSidecarMailCleanupCardList(),
		Resumed:       now.resumed,
		OneChange:     now.oneChange,
		CanBack:       now.canBack(),
		Saving:        now.saving,
		FailedKey:     now.failedKey,
		FailedErrorId: now.failedErrorId,
		Changed:       now.changed,
		LeftCount:     now.leftCount,
		Review:        now.review,
		CanFinish:     now.canFinish(),
		Task:          now.task.snapshot(),
	}
	for _, card := range now.cards {
		snapshot.Cards.Add(card.snapshot())
		switch card.choice {
		case SidecarMailCleanupKeep:
			snapshot.KeptCount += 1
		case SidecarMailCleanupLater:
			snapshot.LaterCount += 1
		case SidecarMailCleanupUnsubscribe:
			snapshot.UnsubscribingCount += 1
			snapshot.BlockedCount += 1
		case SidecarMailCleanupBlock:
			snapshot.BlockedCount += 1
		}
	}
	return snapshot
}

func (self *sidecarDeskBlockCard) snapshot() *SidecarMailCleanupCard {
	card := &SidecarMailCleanupCard{
		Key: self.key, Name: sidecarMailLine(self.name), Kind: self.kind, Verified: self.verified, MessageCount: self.messageCount,
		OpenedCount: self.openedCount, Subjects: NewStringList(), ReasonIds: NewStringList(), WhyId: self.whyId, Choice: self.choice,
		Primary: self.primary(),
	}
	for _, subject := range self.subjects {
		card.Subjects.Add(sidecarMailLine(subject))
	}
	card.ReasonIds.addAll(self.reasonIds...)
	return card
}

// Shows the cleanup that is not finished, else a new one; of the Spam folder's
// senders where spam is true.
func (self *SidecarMailCleanupViewController) ShowCleanup(spam bool) {
	self.do(func() {
		self.show(&sidecarMailCleanupWay{spam: spam})
	})
}

// Shows the sender of a message, to block them (B26).
func (self *SidecarMailCleanupViewController) ShowSender(messageId string) {
	self.do(func() {
		if messageId != "" {
			self.show(&sidecarMailCleanupWay{messageId: messageId})
		}
	})
}

// Shows a decision of Blocked senders as it would be changed: the summary of that
// one. Nothing is blocked or let in before Finish.
func (self *SidecarMailCleanupViewController) ShowChange(key string, choice string) {
	self.do(func() {
		if key != "" && (choice == SidecarMailCleanupKeep || choice == SidecarMailCleanupBlock) {
			self.show(&sidecarMailCleanupWay{key: key, choice: choice})
		}
	})
}

func (self *SidecarMailCleanupViewController) show(way *sidecarMailCleanupWay) {
	if self.way != nil && *self.way == *way {
		return
	}
	self.way = way
	self.begin()
	if self.showing {
		self.follow()
	}
}

// Reads what shows, unless something of it is on its way, or it is done.
func (self *SidecarMailCleanupViewController) follow() {
	state := self.current()
	switch {
	case self.way == nil || state.page == SidecarMailCleanupPageDone || state.task.running() || self.savingCount != 0 || self.staging:
	case self.way.key != "" && state.page == SidecarMailCleanupPageNone:
		self.stage()
	default:
		self.readAgain()
	}
}

// Puts the decision to change in a cleanup of its own, for its summary.
func (self *SidecarMailCleanupViewController) stage() {
	way := self.way
	number := self.number
	self.staging = true
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarDeskBlockBatch, error) {
		if err := self.source.decideBlock(ctx, way.key, way.choice); err != nil {
			return nil, &sidecarReadError{id: sidecarMailErrorIdOf(err), cause: err}
		}
		return self.source.readBlockBatch(ctx, false)
	}, func(batch *sidecarDeskBlockBatch, err error) {
		if number == self.number {
			self.staging = false
			if !errors.Is(err, errSidecarViewLeft) {
				self.take(batch, err)
			}
		}
	})
}

// Another cleanup: nothing of the one before is left.
func (self *SidecarMailCleanupViewController) begin() {
	self.number += 1
	self.savingCount = 0
	self.staging = false
	self.asks.drop()
	self.change(func(state *sidecarMailCleanupState) {
		*state = sidecarMailCleanupState{oneChange: self.way.key != ""}
	})
}

func (self *SidecarMailCleanupViewController) readAgain() {
	way := self.way
	sidecarViewAsk(self.sidecarView, &self.asks, func(ctx context.Context) (*sidecarDeskBlockBatch, error) {
		if way.messageId != "" {
			return self.source.previewBlockSender(ctx, way.messageId)
		}
		return self.source.readBlockBatch(ctx, way.spam)
	}, self.take)
}

// Takes the cards as the mailbox has them.
func (self *SidecarMailCleanupViewController) take(batch *sidecarDeskBlockBatch, err error) {
	single := self.way.messageId != ""
	switch {
	case err != nil:
	case !batch.valid(self.settings, single):
		err = &sidecarReadError{}
	case self.way.key != "" && (len(batch.cards) != 1 || batch.cards[0].key != self.way.key):
		// the cleanup there is now is not of the decision to change
		err = &sidecarReadError{id: SidecarMailErrorCleanupChanged}
	}
	if err != nil {
		self.change(func(state *sidecarMailCleanupState) {
			state.saving = false
			state.read.fail(err, time.Time{})
		})
		return
	}
	self.change(func(state *sidecarMailCleanupState) {
		state.saving = false
		if i := state.indexOf(state.failedKey); 0 <= i && slices.ContainsFunc(batch.cards, func(card *sidecarDeskBlockCard) bool {
			return card.key == state.failedKey && card.choice == state.failedChoice
		}) {
			// its answer was lost, and it was saved
			state.cards = slices.Clone(state.cards)
			state.cards[i] = state.cards[i].with(state.failedChoice)
			state.failedKey, state.failedChoice, state.failedErrorId = "", "", ""
			state.index = sidecarMailCleanupUndecided(state.cards)
		}
		// what was chosen here and is not so there was changed elsewhere
		same := state.cards == nil || state.sameCards(batch)
		first := state.page == SidecarMailCleanupPageNone
		state.read.answer(len(batch.cards) == 0)
		state.cards = batch.cards
		state.leftCount = batch.leftCount
		state.review = batch.review
		state.resumed = state.resumed || first && batch.resumed
		if single {
			state.page = SidecarMailCleanupPageSender
			return
		}
		if !same {
			state.changed = true
			state.editing = false
		}
		if first || !same {
			state.index = batch.undecided()
		}
		state.setPage()
	})
}

// A cleanup that can be shown: a later core or another build may answer one that
// cannot.
func (self *sidecarDeskBlockBatch) valid(settings *sidecarMailCleanupSettings, single bool) bool {
	if self == nil || self.done || settings.CardMaxCount < len(self.cards) || self.leftCount < 0 {
		return false
	}
	keys := map[string]bool{}
	for _, card := range self.cards {
		if card.key == "" || keys[card.key] || card.openedCount < 0 || card.messageCount < card.openedCount || !card.allows(card.choice) {
			return false
		}
		keys[card.key] = true
	}
	if single {
		return len(self.cards) == 1 && !self.resumed && self.review == "" && self.cards[0].choice == SidecarMailCleanupUndecided
	}
	return true
}

func (self *sidecarDeskBlockCard) allows(choice string) bool {
	switch choice {
	case SidecarMailCleanupUndecided, SidecarMailCleanupKeep, SidecarMailCleanupLater, SidecarMailCleanupBlock:
		return true
	}
	return choice == self.primary()
}

// The first card with no choice, and past the last where each has one.
func (self *sidecarDeskBlockBatch) undecided() int {
	return sidecarMailCleanupUndecided(self.cards)
}

func sidecarMailCleanupUndecided(cards []*sidecarDeskBlockCard) int {
	for i, card := range cards {
		if card.choice == SidecarMailCleanupUndecided {
			return i
		}
	}
	return len(cards)
}

func (self *sidecarMailCleanupState) sameCards(batch *sidecarDeskBlockBatch) bool {
	return slices.EqualFunc(self.cards, batch.cards, func(a *sidecarDeskBlockCard, b *sidecarDeskBlockCard) bool {
		return a.key == b.key && a.choice == b.choice
	})
}

func (self *sidecarMailCleanupState) setPage() {
	switch {
	case len(self.cards) == 0:
		self.page = SidecarMailCleanupPageNone
	case len(self.cards) <= self.index:
		self.page = SidecarMailCleanupPageSummary
	default:
		self.page = SidecarMailCleanupPageCard
	}
}

// Back to the card before, to choose again.
func (self *SidecarMailCleanupViewController) Back() {
	self.do(func() {
		self.change(func(state *sidecarMailCleanupState) {
			if state.canBack() {
				state.index -= 1
				state.editing = false
				state.setPage()
			}
		})
	})
}

func (self *sidecarMailCleanupState) canBack() bool {
	return (self.page == SidecarMailCleanupPageCard || self.page == SidecarMailCleanupPageSummary) && 0 < self.index && !self.task.running()
}

// Opens a card of the summary, to choose again. The choice leads back to it.
func (self *SidecarMailCleanupViewController) EditCard(key string) {
	self.do(func() {
		self.change(func(state *sidecarMailCleanupState) {
			i := state.indexOf(key)
			if state.page == SidecarMailCleanupPageSummary && 0 <= i && !state.task.running() {
				state.index = i
				state.editing = true
				state.setPage()
			}
		})
	})
}

func (self *sidecarMailCleanupState) indexOf(key string) int {
	return slices.IndexFunc(self.cards, func(card *sidecarDeskBlockCard) bool { return card.key == key })
}

// Chooses for the card that shows: a SidecarMailCleanup* value.
func (self *SidecarMailCleanupViewController) Choose(key string, choice string) {
	self.do(func() {
		state := self.current()
		if state.page != SidecarMailCleanupPageCard || state.cards[state.index].key != key || choice == SidecarMailCleanupUndecided {
			return
		}
		card := state.cards[state.index]
		if choice != SidecarMailCleanupKeep && choice != SidecarMailCleanupLater && choice != card.primary() {
			return
		}
		before := card.choice
		self.change(func(state *sidecarMailCleanupState) {
			state.cards = slices.Clone(state.cards)
			state.cards[state.index] = card.with(choice)
			state.review = ""
			state.saving = true
			state.changed = false
			state.failedKey, state.failedChoice, state.failedErrorId = "", "", ""
			state.task = sidecarMailTask{}
			next := sidecarMailCleanupUndecided(state.cards)
			if !state.editing {
				next = min(state.index+1, next)
			}
			state.editing = false
			state.index = next
			state.setPage()
		})
		// a read on its way is of before this choice
		self.asks.drop()
		self.savingCount += 1
		number := self.number
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.decideBlock(ctx, key, choice)
		}, func(answered bool, err error) {
			if number != self.number || errors.Is(err, errSidecarViewLeft) {
				return
			}
			self.savingCount -= 1
			if err != nil {
				self.change(func(state *sidecarMailCleanupState) {
					i := state.indexOf(key)
					if i < 0 || state.cards[i].choice != choice {
						// chosen again meanwhile
						return
					}
					state.cards = slices.Clone(state.cards)
					state.cards[i] = state.cards[i].with(before)
					state.failedKey = key
					state.failedChoice = choice
					state.failedErrorId = sidecarMailErrorIdOf(err)
					state.index = i
					state.setPage()
				})
			}
			if self.savingCount == 0 {
				// the review of all of them, as the mailbox has them
				self.readAgain()
			}
		})
	})
}

func (self *sidecarMailCleanupState) canFinish() bool {
	return self.page == SidecarMailCleanupPageSummary && self.review != "" && !self.saving && !self.read.failed && !self.task.running() &&
		sidecarMailCleanupUndecided(self.cards) == len(self.cards)
}

// Does what the summary says: the person confirmed the one with this Review.
func (self *SidecarMailCleanupViewController) Finish(review string) {
	self.do(func() {
		state := self.current()
		if !state.canFinish() || state.review != review {
			return
		}
		self.end(state.cards, func(ctx context.Context) (*sidecarDeskBlockBatch, error) {
			return self.source.finishBlock(ctx, review)
		})
	})
}

// Blocks the one sender that shows (B26), as its main button says.
func (self *SidecarMailCleanupViewController) BlockSender(key string) {
	self.do(func() {
		state := self.current()
		if state.page != SidecarMailCleanupPageSender || state.cards[0].key != key || state.task.running() || state.read.failed {
			return
		}
		offered := state.cards[0]
		chosen := offered.with(offered.primary())
		messageId := self.way.messageId
		self.end([]*sidecarDeskBlockCard{chosen}, func(ctx context.Context) (*sidecarDeskBlockBatch, error) {
			// each step must be of the very card that was shown, so what differs
			// blocks nobody
			changed := &sidecarMailRefusal{code: SidecarMailErrorCleanupChanged}
			begun, err := self.source.beginBlockSender(ctx, messageId)
			if err != nil {
				return nil, sidecarMailNotDone(err)
			}
			if begun == nil || begun.done || len(begun.cards) != 1 || !begun.cards[0].equal(offered) {
				return nil, changed
			}
			if err := self.source.decideBlock(ctx, key, chosen.choice); err != nil {
				return nil, sidecarMailNotDone(err)
			}
			batch, err := self.source.readBlockBatch(ctx, false)
			if err != nil {
				return nil, sidecarMailNotDone(err)
			}
			if batch.done || batch.review == "" || len(batch.cards) != 1 || !batch.cards[0].equal(chosen) {
				return nil, changed
			}
			return self.source.finishBlock(ctx, batch.review)
		})
	})
}

// Ends a cleanup of cards with finish, once.
func (self *SidecarMailCleanupViewController) end(
	cards []*sidecarDeskBlockCard,
	finish func(ctx context.Context) (*sidecarDeskBlockBatch, error),
) {
	number := self.number
	self.change(func(state *sidecarMailCleanupState) {
		state.task = sidecarMailTask{state: SidecarMailTaskRunning}
		state.changed = false
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (int, error) {
		batch, err := finish(ctx)
		if err == nil && (batch == nil || !batch.done) {
			err = &sidecarMailRefusal{unknown: true}
		}
		if err == nil {
			return batch.leftCount, nil
		}
		// it is saved before the receiver is told, so an error may come of one
		// that was done: the history says
		if history, readErr := self.source.readBlockHistory(ctx); readErr == nil && history.holds(cards) {
			return 0, nil
		}
		return 0, err
	}, func(leftCount int, err error) {
		if number != self.number || errors.Is(err, errSidecarViewLeft) {
			return
		}
		self.change(func(state *sidecarMailCleanupState) {
			state.task = sidecarMailTaskOf(err)
			if err == nil {
				state.cards = cards
				state.leftCount = leftCount
				state.index = len(cards)
				state.page = SidecarMailCleanupPageDone
			}
		})
		if err != nil {
			// what stands, which may be another device's by now
			self.readAgain()
		}
	})
}

// Whether every one of cards was decided as it was chosen, which a blocked one
// shows: nobody is offered who is blocked already. Without one it is not known,
// as a sender who was kept is offered again after a time.
func (self *sidecarDeskBlockHistory) holds(cards []*sidecarDeskBlockCard) bool {
	missing := map[string]string{}
	blocks := false
	for _, card := range cards {
		if card.choice != SidecarMailCleanupLater {
			missing[card.key] = card.choice
			blocks = blocks || card.choice != SidecarMailCleanupKeep
		}
	}
	for _, entry := range self.entries {
		if missing[entry.card.key] == entry.card.choice && entry.state != SidecarMailBlockedUnblocked {
			delete(missing, entry.card.key)
		}
	}
	return blocks && len(missing) == 0
}

// The next cleanup, after one that is done.
func (self *SidecarMailCleanupViewController) More() {
	self.do(func() {
		if self.current().page != SidecarMailCleanupPageDone {
			return
		}
		self.way = &sidecarMailCleanupWay{spam: self.way.spam}
		self.begin()
		self.readAgain()
	})
}

// Reads the cleanup again, for the person's Retry.
func (self *SidecarMailCleanupViewController) Refresh() {
	self.do(func() {
		self.change(func(state *sidecarMailCleanupState) {
			state.read.begin(true)
		})
		self.follow()
	})
}
