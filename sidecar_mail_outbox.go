//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_outbox.go -- what the person wrote and sent: drafts, messages on
// their way, those that wait for an approval, those that did not go, and what
// became of the rest (DESIGN-UI.md B1 and B12). The Outbox's screen
// (SidecarMailOutboxViewController) and the screen a message is written on
// (sidecar_mail_compose_view_controller.go) follow it.
//
// It is one for the member's time signed in, and not for one open Sidecar: an app
// closes its Sidecar in the background, and what was written stays. A sign-out, or
// another device enrollment, drops all of it. What did not go is also kept in the
// device's sealed state (sidecarMailDraftSource, AN-74), and is a draft again once
// the app opens later: nothing sends it but the person's next press of Send. One
// that was being sent as the app closed may have gone, and says so. What went is
// in memory alone, since the core lists no sends (AN-73).
//
// Each press of Send is asked once and never again by itself. Where a person has
// to approve a message, the approval sends it only if the person asked for that
// for this very message (QD-2011). Otherwise nothing was sent, and they press
// Send again. A message that may have gone is never called not sent.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Where a message in the Outbox stands. Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarMailOutboxNotSent = "not_sent"
	// it may have been sent all the same: the person looks before they send it
	// again
	SidecarMailOutboxMaybeSent = "maybe_sent"
	// it went, and at least one domain did not take it
	SidecarMailOutboxProblem = "problem"
	// it went, and at least one domain never said whether it took it: it may have
	// arrived, and only the person sends it again
	SidecarMailOutboxUnconfirmed = "unconfirmed"
	// a person must approve it: nothing was sent, and Send is pressed again after
	SidecarMailOutboxWaiting = "waiting"
	// the approval sends it
	SidecarMailOutboxOnApproval = "on_approval"
	SidecarMailOutboxDraft      = "draft"
	SidecarMailOutboxSending    = "sending"
	SidecarMailOutboxOnWay      = "on_way"
	// the person took it back while it waited, from at least one domain
	SidecarMailOutboxCancelled = "cancelled"
	SidecarMailOutboxSent      = "sent"
)

// The states, the one a person most needs to see first.
var sidecarMailOutboxStates = []string{
	SidecarMailOutboxNotSent, SidecarMailOutboxMaybeSent, SidecarMailOutboxProblem, SidecarMailOutboxUnconfirmed, SidecarMailOutboxWaiting,
	SidecarMailOutboxOnApproval, SidecarMailOutboxDraft, SidecarMailOutboxSending, SidecarMailOutboxOnWay, SidecarMailOutboxCancelled,
	SidecarMailOutboxSent,
}

// What became of a message at one domain outside the network
// (SidecarMailOutcome.Outcome). The core's own words (sidecar_mail_send.go).
const (
	SidecarMailOutcomeSent       = "sent"
	SidecarMailOutcomeQueued     = "queued"
	SidecarMailOutcomeDeferred   = "deferred"
	SidecarMailOutcomeTooLarge   = "too_large"
	SidecarMailOutcomeRefused    = "refused"
	SidecarMailOutcomeTlsRefused = "tls_refused"
	SidecarMailOutcomeFailed     = "failed"
	SidecarMailOutcomeCancelled  = "cancelled"
	// the domain's mail server got the whole mail and its answer never came: it may
	// have arrived or not, and nothing sends it again by itself
	SidecarMailOutcomeUnconfirmed = "unconfirmed"
	// What an app draws of a queued one (SidecarMailSentDomain.Outcome), by who sends
	// it: queued where a computer of the member's does, here where this app does
	// while it is open, needs_computer where nothing can, and unknown where that is
	// not known
	SidecarMailOutcomeQueuedHere          = "queued_here"
	SidecarMailOutcomeQueuedNeedsComputer = "queued_needs_computer"
	SidecarMailOutcomeQueuedUnknown       = "queued_unknown"
	// neither delivery nor failure
	SidecarMailOutcomeUnknown = "unknown"
)

// Who sends the member's mail outside the network (sidecar.MailOutsideSender): this
// app, while it is open, a computer of theirs, this one's ur too, or nothing they
// have. Unknown is no word that nothing does.
const (
	sidecarMailSenderUnknown  = ""
	sidecarMailSenderHere     = "here"
	sidecarMailSenderComputer = "computer"
	sidecarMailSenderNone     = "none"
)

// GetSendResult at one domain.
type sidecarDeskOutcome struct {
	// in lower case
	domain  string
	outcome string
	// too_large: the message's size and the most the domain takes
	byteCount    int64
	capByteCount int64
	// queued: about what this device uploads to send it, 0 for not known
	uploadByteCount int64
	// deferred: when it is tried again
	retryAtMillis int64
	// deferred: the plan's limit it waits for, nil for any other wait
	limit *SidecarLimitText
	// refused: the mail server's code, 0 where it gave none
	replyCode int
	// sent: it went where an active URnetwork edge could read it (I-11)
	readable bool
	// tls_refused: the mail server only couldn't be authenticated, so the person may
	// allow the domain (sidecar_mail_allowed_view_controller.go)
	allowable bool
}

// Whether it can still change.
func (self *sidecarDeskOutcome) open() bool {
	switch self.outcome {
	case SidecarMailOutcomeSent, SidecarMailOutcomeTooLarge, SidecarMailOutcomeRefused, SidecarMailOutcomeTlsRefused, SidecarMailOutcomeFailed,
		SidecarMailOutcomeCancelled, SidecarMailOutcomeUnconfirmed:
		return false
	}
	return true
}

// Whether it surely did not arrive.
func (self *sidecarDeskOutcome) problem() bool {
	return !self.open() && self.outcome != SidecarMailOutcomeSent && self.outcome != SidecarMailOutcomeCancelled && !self.unconfirmed()
}

func (self *sidecarDeskOutcome) unconfirmed() bool {
	return self.outcome == SidecarMailOutcomeUnconfirmed
}

// The SidecarMailOutcome* value an app draws, where sender sends what waits.
func (self *sidecarDeskOutcome) shown(sender string) string {
	if self.outcome != SidecarMailOutcomeQueued {
		return self.outcome
	}
	switch sender {
	case sidecarMailSenderHere:
		return SidecarMailOutcomeQueuedHere
	case sidecarMailSenderComputer:
		return SidecarMailOutcomeQueued
	case sidecarMailSenderNone:
		return SidecarMailOutcomeQueuedNeedsComputer
	}
	return SidecarMailOutcomeQueuedUnknown
}

// Whether no computer has it, as far as this device knows: the core tells when it
// is taken back (sidecarMailOutboxSource.cancelSend).
func (self *sidecarDeskOutcome) waits() bool {
	return self.outcome == SidecarMailOutcomeQueued || self.outcome == SidecarMailOutcomeDeferred
}

// A send whose mail outside the network has not ended. Never logged.
type sidecarDeskWaiting struct {
	sendId string
	from   string
	// outside the network
	recipients []string
	subject    string
}

// Where a message goes from and how it is followed. Each call ends when its ctx
// does.
type sidecarMailOutboxSource interface {
	// Sends a draft: the send's id, by which its outcomes are read. pending is
	// nil, or hears of the approval that will send it.
	sendMail(ctx context.Context, draft *sidecarDeskDraft, pending func(approvalId string)) (string, error)
	sidecarMailApprovals
	// What became of a send at each domain outside the network, in the
	// recipients' order. One the core knows nothing of is a refusal of
	// MAIL_INVALID.
	readOutcomes(ctx context.Context, sendId string) ([]*sidecarDeskOutcome, error)
	// The member's sends with mail outside the network that has not ended, the
	// newest first, also from before the app was opened and from their other devices.
	readWaiting(ctx context.Context) ([]*sidecarDeskWaiting, error)
	// Takes back what of a send still waits, and what became of it at each domain
	// then. A refusal of MAIL_NOT_WAITING took nothing back.
	cancelSend(ctx context.Context, sendId string) ([]*sidecarDeskOutcome, error)
	// Tells, on any goroutine, of each send whose outcome changed.
	listenSends(changed func(sendId string)) Sub
}

// The message a draft answers was erased: the draft goes with it.
var errSidecarMailDraftErased = errors.New("the message this draft answers was erased")

// Where a source keeps what was not sent beyond the app's close. One without it
// keeps nothing.
type sidecarMailDraftSource interface {
	// Every draft of the member's on this device, the one kept last first.
	readDrafts(ctx context.Context) ([]*sidecarMailSend, error)
	// errSidecarMailDraftErased where it answers an erased message, and another
	// error where it could not be kept.
	keepDraft(ctx context.Context, send *sidecarMailSend) error
	sidecarMailDropSource
}

// Where a source has something of a message that is let go of. One that keeps no
// draft may have its files still.
type sidecarMailDropSource interface {
	dropDraft(ctx context.Context, key string) error
}

// What became of a message that went out. Immutable.
type sidecarMailOutcomes struct {
	// nothing of it left the network
	inside  bool
	domains []*sidecarDeskOutcome
}

// One message the person wrote here. Immutable: another takes its place as it
// changes. Never logged.
type sidecarMailSend struct {
	key  string
	kind string
	form *sidecarMailForm
	// the message it answers or sends on, "" for none
	about string
	// it is being written on a screen: no list has it yet
	open bool
	// this device could not keep it beyond the app's close
	unkept bool
	// draft, sending, waiting, on_approval, not_sent for one that was refused, or
	// sent for one that went out of here
	stage string
	// the approval that would send it is being withdrawn, for what the person
	// asked: nothing else can be asked meanwhile
	withdrawing bool
	// the request that waits, while stage is waiting
	approvalId string
	// of a refusal, "" for none
	errorId string
	// of a refusal: the limit that kept it inside the network, nil for none
	limit *SidecarLimitText
	// of a refusal because this same message was sent before: when, 0 otherwise
	sentBeforeMillis int64
	// the person chose to send it all the same: the time they were told
	againMillis int64
	// an earlier try may have sent it
	maybeSent bool
	// it was written from one whose answer was lost (againForm), so it could arrive
	// twice. Kept as maybeSent beyond the app's close
	again bool
	// found among what waits: only whom it goes to and its subject are known here
	headOnly bool
	// the domains outside the network, as the core last checked this very
	// message; nil where it did not
	outside []string

	sendId string
	// nil until they were read
	outcomes        *sidecarMailOutcomes
	outcomesFailed  bool
	outcomesErrorId string

	// the person takes back what of it waits, and why that failed, "" for no
	// failure
	cancelling    bool
	cancelErrorId string
}

// Whether what became of it can still change.
func (self *sidecarMailSend) following() bool {
	switch {
	case self.stage != SidecarMailOutboxSent:
		return false
	case self.outcomes == nil:
		return true
	}
	return slices.ContainsFunc(self.outcomes.domains, (*sidecarDeskOutcome).open)
}

// Whether the person can take it back: it went to the outbox, and nothing of it is
// known to be on its way beyond that.
func (self *sidecarMailSend) canCancel() bool {
	if self.stage != SidecarMailOutboxSent || self.sendId == "" || self.outcomes == nil || self.cancelling {
		return false
	}
	return slices.ContainsFunc(self.outcomes.domains, (*sidecarDeskOutcome).waits) &&
		!slices.ContainsFunc(self.outcomes.domains, func(outcome *sidecarDeskOutcome) bool { return outcome.open() && !outcome.waits() })
}

// What the person sends to those a domain never answered for: the same message, to
// them alone, nil where there is none such.
func (self *sidecarMailSend) againForm() *sidecarMailForm {
	return self.againFormTo((*sidecarDeskOutcome).unconfirmed)
}

// The same message for the people of one domain that it wasn't sent to because its
// mail server couldn't be authenticated, which the person allowed since.
func (self *sidecarMailSend) allowedForm(domain string) *sidecarMailForm {
	return self.againFormTo(func(outcome *sidecarDeskOutcome) bool {
		return outcome.allowable && strings.EqualFold(outcome.domain, domain)
	})
}

// The same message to the recipients of the domains that again names, nil where
// there is none such. The device let its files go when it went, so each is attached
// again, or taken off, before it goes.
func (self *sidecarMailSend) againFormTo(again func(outcome *sidecarDeskOutcome) bool) *sidecarMailForm {
	if self == nil || self.stage != SidecarMailOutboxSent || self.headOnly || self.outcomes == nil {
		return nil
	}
	domains := map[string]bool{}
	for _, outcome := range self.outcomes.domains {
		if again(outcome) {
			domains[strings.ToLower(outcome.domain)] = true
		}
	}
	only := func(recipients sidecarMailRecipients) sidecarMailRecipients {
		return sidecarMailRecipients{entered: slices.DeleteFunc(slices.Clone(recipients.all()), func(address string) bool {
			return !domains[sidecarMailAddressDomain(address)]
		})}
	}
	form := *self.form
	form.to, form.cc, form.bcc = only(form.to), only(form.cc), only(form.bcc)
	if len(form.recipients()) == 0 {
		return nil
	}
	form.missing = nil
	for _, file := range form.files {
		form.missing = append(form.missing, file.Name)
	}
	form.files = nil
	return &form
}

// A SidecarMailOutbox* value.
func (self *sidecarMailSend) state() string {
	switch self.stage {
	case SidecarMailOutboxDraft, SidecarMailOutboxNotSent:
		if self.maybeSent {
			return SidecarMailOutboxMaybeSent
		}
	case SidecarMailOutboxSent:
		switch {
		case self.outcomes != nil && slices.ContainsFunc(self.outcomes.domains, (*sidecarDeskOutcome).problem):
			return SidecarMailOutboxProblem
		case self.outcomes != nil && slices.ContainsFunc(self.outcomes.domains, (*sidecarDeskOutcome).unconfirmed):
			return SidecarMailOutboxUnconfirmed
		case self.following():
			return SidecarMailOutboxOnWay
		case slices.ContainsFunc(self.outcomes.domains, func(outcome *sidecarDeskOutcome) bool { return outcome.outcome == SidecarMailOutcomeCancelled }):
			return SidecarMailOutboxCancelled
		}
	}
	return self.stage
}

// Whether it is kept beyond the app's close: all but what went.
func (self *sidecarMailSend) drafted() bool {
	return self.stage != SidecarMailOutboxSent
}

// Whether, once the app closed, it may have gone all the same.
func (self *sidecarMailSend) mayHaveGone() bool {
	return self.maybeSent || self.stage == SidecarMailOutboxSending || self.stage == SidecarMailOutboxOnApproval
}

// Whether other is kept as the very same draft.
func (self *sidecarMailSend) keepsAs(other *sidecarMailSend) bool {
	return other != nil && self.mayHaveGone() == other.mayHaveGone() && self.form.sends(other.form)
}

// Whether the message cannot be changed now.
func (self *sidecarMailSend) locked() bool {
	return self != nil && self.stage != SidecarMailOutboxDraft && self.stage != SidecarMailOutboxNotSent
}

type sidecarMailOutboxSettings struct {
	View *sidecarViewSettings
	// The messages that went which are remembered, the newest: 20. What did not go
	// stays until the person discards it.
	SentCount int
	// How often a message that waits for an approval asks whether its member is
	// signed in still: 1 s, from memory alone.
	MemberInterval time.Duration
	// The longest one draft is being kept, which a Send waits for: 5 s.
	KeepTimeout time.Duration
}

func defaultSidecarMailOutboxSettings() *sidecarMailOutboxSettings {
	view := defaultSidecarViewSettings()
	// its listeners are controllers, which wait for the frame themselves
	view.PublishInterval = 0
	// no app reads it by version
	view.HeldVersionCount = 0
	return &sidecarMailOutboxSettings{
		View:           view,
		SentCount:      20,
		MemberInterval: time.Second,
		KeepTimeout:    5 * time.Second,
	}
}

type sidecarMailOutboxState struct {
	// the newest first
	sends []*sidecarMailSend
	// the address last written from, "" for none
	lastFrom string
	// this Sidecar keeps what is not sent beyond the app's close
	keeps bool
}

func (self *sidecarMailOutboxState) find(key string) *sidecarMailSend {
	for _, send := range self.sends {
		if send.key == key {
			return send
		}
	}
	return nil
}

// One press of Send. Its answer is its own, even where the same message is sent
// again later.
type sidecarMailAttempt struct {
	sends      sidecarViewSends
	source     sidecarMailOutboxSource
	approvalId string

	withdrawals sidecarViewSends
	withdrawing bool
	// its answer, which came while its approval was being withdrawn; nil for none
	ended func()
}

type sidecarMailOutcomeAsks struct {
	asks sidecarViewAsks
	// it changed while it was read
	again bool
}

type sidecarMailOutbox struct {
	*sidecarView[sidecarMailOutboxState]
	settings *sidecarMailOutboxSettings

	followLock    sync.Mutex
	followerCount int

	// the view's goroutine's own. The source is the open Sidecar's, or the last
	// one's, which answers nothing any more
	source   sidecarMailOutboxSource
	attempts map[string]*sidecarMailAttempt
	reads    map[string]*sidecarMailOutcomeAsks
	cancels  sidecarViewSends
	waiting  sidecarViewAsks
	// the sends whose line the person dropped, which waiting mail does not bring
	// back, by their ids in lower case
	droppedSends map[string]bool
	// it listens to the source, or would with one
	started bool

	// writes the drafts one after another
	keeps     sidecarViewSends
	draftAsks sidecarViewAsks
	// a message as it was last to be kept, and how many of its writes are under way
	keptSends map[string]*sidecarMailSend
	keeping   map[string]int
	// thrown away, or gone: a list of drafts read before does not bring it back. Its
	// value is whether the device has it still
	dropped map[string]bool
	// a file was attached to it, which goes with it
	filed map[string]bool
}

// An Outbox until ownerCtx ends, or member is no longer signed in.
func newSidecarMailOutbox(ownerCtx context.Context, member sidecarViewMember, settings *sidecarMailOutboxSettings) *sidecarMailOutbox {
	self := &sidecarMailOutbox{
		settings:     settings,
		attempts:     map[string]*sidecarMailAttempt{},
		reads:        map[string]*sidecarMailOutcomeAsks{},
		keptSends:    map[string]*sidecarMailSend{},
		keeping:      map[string]int{},
		dropped:      map[string]bool{},
		filed:        map[string]bool{},
		droppedSends: map[string]bool{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarMailOutboxState{}, sidecarViewHooks[sidecarMailOutboxState]{
		member: member,
		left: func(state *sidecarMailOutboxState) {
			self.do(self.leave)
		},
		start: self.start,
		stop:  func() { self.started = false },
	})
	return self
}

// A Sidecar opened: the messages go from it, and are followed on it, from now.
func (self *sidecarMailOutbox) attach(source sidecarMailOutboxSource) {
	self.do(func() {
		if self.source == source {
			return
		}
		self.source = source
		_, keeps := source.(sidecarMailDraftSource)
		self.change(func(state *sidecarMailOutboxState) {
			state.keeps = keeps
		})
		for _, send := range self.current().sends {
			if send.unkept || keeps && self.keptSends[send.key] == nil {
				// the last one could not keep it
				self.keepSend(send, nil)
			}
		}
		for key, had := range self.dropped {
			if had {
				self.letGo(key)
			}
		}
		self.followLock.Lock()
		defer self.followLock.Unlock()
		if self.started && 0 < self.followerCount {
			// to listen to this one, and read what the last one could not
			self.Stop()
			self.Start()
		}
	})
}

// Follows the Outbox until the Sub closes: changed is called, on a goroutine of
// the Outbox's, after a change of its state (current).
func (self *sidecarMailOutbox) follow(changed func()) Sub {
	sub := self.listen(changed)
	count := func(by int) {
		self.followLock.Lock()
		defer self.followLock.Unlock()
		self.followerCount += by
		if 0 < self.followerCount {
			self.Start()
		} else {
			self.Stop()
		}
	}
	count(1)
	var once sync.Once
	return newSub(func() {
		once.Do(func() {
			sub.Close()
			count(-1)
		})
	})
}

func (self *sidecarMailOutbox) start() {
	self.started = true
	if self.source == nil {
		return
	}
	self.keep(self.source.listenSends(func(sendId string) {
		self.do(func() {
			for _, send := range self.current().sends {
				if send.sendId != "" && strings.EqualFold(send.sendId, sendId) {
					self.readOutcomes(send.key)
				}
			}
		})
	}))
	self.readDrafts()
	// it hears of no change while nothing follows it
	for _, send := range self.current().sends {
		if send.following() {
			self.readOutcomes(send.key)
		}
	}
	self.readWaiting()
}

// Finds what waits from before the app was opened: with no computer of the
// member's it waits for days, and they can still take it back. One that fails is
// read again when the Outbox is next followed.
func (self *sidecarMailOutbox) readWaiting() {
	sidecarViewAsk(self.sidecarView, &self.waiting, self.source.readWaiting, func(waiting []*sidecarDeskWaiting, err error) {
		if err != nil {
			return
		}
		keys := []string{}
		self.change(func(state *sidecarMailOutboxState) {
			sends := slices.Clone(state.sends)
			for _, send := range waiting {
				if self.droppedSends[strings.ToLower(send.sendId)] || slices.ContainsFunc(sends, func(held *sidecarMailSend) bool { return strings.EqualFold(held.sendId, send.sendId) }) {
					continue
				}
				// older than what was written here
				sends = append(sends, &sidecarMailSend{
					key: newSidecarMailSendKey(), kind: SidecarMailComposeNew, stage: SidecarMailOutboxSent, sendId: send.sendId, headOnly: true,
					form: &sidecarMailForm{from: send.from, to: sidecarMailRecipients{entered: send.recipients}, subject: send.subject},
				})
				keys = append(keys, sends[len(sends)-1].key)
			}
			state.sends = sends
		})
		for _, key := range keys {
			self.readOutcomes(key)
		}
	})
}

// The member changed: what waits for an approval of theirs goes no more.
func (self *sidecarMailOutbox) leave() {
	for _, attempt := range self.attempts {
		if attempt.approvalId != "" {
			sidecarMailWithdraw(attempt.source, attempt.approvalId)
		}
	}
	clear(self.attempts)
	clear(self.reads)
	clear(self.keptSends)
	clear(self.keeping)
	clear(self.dropped)
	clear(self.droppedSends)
	clear(self.filed)
}

// Reads the drafts of before: those the Outbox does not have are added after the
// rest, and one whose message was erased since goes here too.
func (self *sidecarMailOutbox) readDrafts() {
	from := self.source
	source, ok := from.(sidecarMailDraftSource)
	if !ok {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.draftAsks, source.readDrafts, func(drafts []*sidecarMailSend, err error) {
		if err != nil || self.source != from {
			return
		}
		sends := slices.Clone(self.current().sends)
		found := map[string]bool{}
		for _, draft := range drafts {
			found[draft.key] = true
			if _, dropped := self.dropped[draft.key]; dropped || slices.ContainsFunc(sends, func(send *sidecarMailSend) bool { return send.key == draft.key }) {
				continue
			}
			self.keptSends[draft.key] = draft
			sends = append(sends, draft)
		}
		sends = slices.DeleteFunc(sends, func(send *sidecarMailSend) bool {
			// only what this device surely had, and what no screen or approval holds
			gone := send.about != "" && !found[send.key] && !send.open && !send.unkept && self.keptSends[send.key] != nil && self.keeping[send.key] == 0 &&
				(send.stage == SidecarMailOutboxDraft || send.stage == SidecarMailOutboxNotSent)
			if gone {
				delete(self.keptSends, send.key)
			}
			return gone
		})
		if !slices.Equal(sends, self.current().sends) {
			self.change(func(state *sidecarMailOutboxState) {
				state.sends = sends
			})
		}
	})
}

// Keeps a message as it is now, or lets it go once it went. then, nil for none, is
// called on another goroutine once that is done or could not be.
func (self *sidecarMailOutbox) keepSend(send *sidecarMailSend, then func()) {
	key := send.key
	source, ok := self.source.(sidecarMailDraftSource)
	if !send.drafted() {
		self.letGo(key)
	}
	if !ok || !send.drafted() || send.keepsAs(self.keptSends[key]) && !send.unkept {
		if then != nil {
			then()
		}
		return
	}
	self.keptSends[key] = send
	self.keeping[key] += 1
	sidecarViewSend(self.sidecarView, &self.keeps, func(ctx context.Context) (bool, error) {
		if then != nil {
			defer then()
		}
		ctx, cancel := context.WithTimeout(ctx, self.settings.KeepTimeout)
		defer cancel()
		return true, source.keepDraft(ctx, send)
	}, func(_ bool, err error) {
		if self.keeping[key] -= 1; self.keeping[key] <= 0 {
			delete(self.keeping, key)
		}
		held := self.current().find(key)
		if held == nil || self.keptSends[key] != send || errors.Is(err, errSidecarViewLeft) {
			// a later one says how it is
			return
		}
		if errors.Is(err, errSidecarMailDraftErased) && !held.open && (held.stage == SidecarMailOutboxDraft || held.stage == SidecarMailOutboxNotSent) {
			self.drop(key)
			return
		}
		if held.unkept != (err != nil) {
			next := *held
			next.unkept = err != nil
			self.set(&next)
		}
	})
}

// Lets go of what the device has of a message. It never comes back into this
// Outbox, and where the device could not do it the next Sidecar tries again.
func (self *sidecarMailOutbox) letGo(key string) {
	if self.keptSends[key] == nil && !self.dropped[key] && !self.filed[key] {
		// the device never had it, or has it no more
		return
	}
	delete(self.keptSends, key)
	delete(self.filed, key)
	self.dropped[key] = true
	source, ok := self.source.(sidecarMailDropSource)
	if !ok {
		return
	}
	sidecarViewSend(self.sidecarView, &self.keeps, func(ctx context.Context) (bool, error) {
		ctx, cancel := context.WithTimeout(ctx, self.settings.KeepTimeout)
		defer cancel()
		return true, source.dropDraft(ctx, key)
	}, func(_ bool, err error) {
		if err == nil && self.dropped[key] {
			// a list read before this may still have it
			self.dropped[key] = false
		}
	})
}

// Takes a message out, here and on the device.
func (self *sidecarMailOutbox) drop(key string) {
	self.change(func(state *sidecarMailOutboxState) {
		state.sends = slices.DeleteFunc(slices.Clone(state.sends), func(send *sidecarMailSend) bool { return send.key == key })
	})
	self.letGo(key)
	if read := self.reads[key]; read != nil {
		read.asks.drop()
		delete(self.reads, key)
	}
}

// The person's Send of a message, in place of the one it was, and taken once it
// was. finishOnApproval is their own choice for this very message: an approval
// sends it.
func (self *sidecarMailOutbox) send(send *sidecarMailSend, draft *sidecarDeskDraft, finishOnApproval bool, taken func()) {
	self.do(func() {
		defer taken()
		if 0 < len(send.form.missing) {
			// whoever asks: the person has not seen yet that a file is not in it
			return
		}
		held := self.current().find(send.key)
		if self.attempts[send.key] != nil || held != nil && (held.stage == SidecarMailOutboxSending || held.stage == SidecarMailOutboxSent) || !self.checkMember() {
			return
		}
		next := *send
		next.stage = SidecarMailOutboxSending
		next.sentBeforeMillis = 0
		draft.againMillis = next.againMillis
		waited := ""
		if held != nil && held.stage == SidecarMailOutboxWaiting {
			waited = held.approvalId
		}
		if held != nil {
			next.maybeSent = held.maybeSent
			next.again = held.again
			if next.outside == nil && held.form.sends(send.form) {
				// the very same message was checked before
				next.outside = held.outside
			}
		}
		attempt := &sidecarMailAttempt{source: self.source}
		self.attempts[send.key] = attempt
		self.change(func(state *sidecarMailOutboxState) {
			state.lastFrom = draft.from
		})
		// on the device before it goes: an app that closes meanwhile opens with it,
		// and never sends it by itself
		kept := make(chan struct{})
		self.set(&next)
		self.keepSend(&next, sync.OnceFunc(func() { close(kept) }))
		if attempt.source == nil {
			self.end(send.key, attempt, "", &sidecarMailRefusal{code: SidecarMailErrorNoMail})
			return
		}
		sidecarViewSend(self.sidecarView, &attempt.sends, func(ctx context.Context) (string, error) {
			select {
			case <-kept:
			case <-ctx.Done():
				return "", errSidecarViewLeft
			}
			ctx = sidecarMailPressed(ctx, waited)
			if !finishOnApproval {
				return attempt.source.sendMail(ctx, draft, nil)
			}
			ctx, cancel := context.WithCancel(ctx)
			defer cancel()
			return attempt.source.sendMail(ctx, draft, func(approvalId string) {
				self.do(func() {
					self.wait(send.key, attempt, approvalId)
				})
				// to leave, which withdraws them all
				sidecarMailWatchApproval(ctx, self.settings.MemberInterval, self.checkMember, nil)
			})
		}, func(sendId string, err error) {
			self.end(send.key, attempt, sendId, err)
		})
	})
}

// Whether two forms are one message.
func (self *sidecarMailForm) sends(other *sidecarMailForm) bool {
	return self.from == other.from && !self.writtenSince(other)
}

// The message waits for the approval that sends it.
func (self *sidecarMailOutbox) wait(key string, attempt *sidecarMailAttempt, approvalId string) {
	held := self.current().find(key)
	if self.attempts[key] != attempt || held == nil || !self.checkMember() {
		sidecarMailWithdraw(attempt.source, approvalId)
		return
	}
	attempt.approvalId = approvalId
	next := *held
	next.stage = SidecarMailOutboxOnApproval
	self.put(&next)
}

func (self *sidecarMailOutbox) end(key string, attempt *sidecarMailAttempt, sendId string, err error) {
	if self.attempts[key] != attempt {
		return
	}
	if attempt.withdrawing {
		attempt.ended = func() {
			self.end(key, attempt, sendId, err)
		}
		return
	}
	delete(self.attempts, key)
	held := self.current().find(key)
	if held == nil || errors.Is(err, errSidecarViewLeft) {
		return
	}
	next := *held
	var refusal *sidecarMailRefusal
	switch {
	case err == nil:
		next.stage = SidecarMailOutboxSent
		next.sendId = sendId
		next.maybeSent = false
		next.again = false
	case errors.As(err, &refusal) && refusal.approvalId != "":
		next.stage = SidecarMailOutboxWaiting
		next.approvalId = refusal.approvalId
	default:
		next.stage = SidecarMailOutboxNotSent
		next.errorId = sidecarMailSendErrorIdOf(err)
		next.limit = sidecarMailLimitOf(err)
		next.sentBeforeMillis = 0
		var before *sidecarMailSentBeforeError
		if errors.As(err, &before) {
			next.sentBeforeMillis = before.at.UnixMilli()
		}
		next.maybeSent = held.maybeSent || sidecarMailMayHaveSent(err)
		// where this very try may have gone, that is what the person looks for first
		next.again = held.again && !sidecarMailMayHaveSent(err)
	}
	self.put(&next)
	if err == nil {
		// it may have been found among what waits before its own answer came
		self.change(func(state *sidecarMailOutboxState) {
			state.sends = slices.DeleteFunc(slices.Clone(state.sends), func(send *sidecarMailSend) bool {
				return send.key != key && send.sendId != "" && strings.EqualFold(send.sendId, sendId)
			})
		})
		self.readOutcomes(key)
	}
}

// Whether a message that was refused may have gone all the same. One code stands
// for many refusals, among them one whose send may have happened, and a call that
// ended early says the same as one that never began (AN-72). Only what surely
// sent nothing reads as not sent.
func sidecarMailMayHaveSent(err error) bool {
	var refusal *sidecarMailRefusal
	if !errors.As(err, &refusal) || refusal.unknown {
		return true
	}
	switch refusal.code {
	case SidecarMailErrorSentBefore, SidecarMailErrorNoMail, sidecarMailErrorInvalid, sidecarMailErrorNoMailbox, SidecarMailErrorNotConsented, SidecarMailErrorFiles, sidecarMailErrorBusy,
		// this device is not paired with the one that has the mail
		sidecarMailErrorOnReceiver:
		return false
	}
	return true
}

// Keeps what the person wrote and did not send. One on its way, or that waits
// for an approval of the very words it has, stays as it is.
func (self *sidecarMailOutbox) save(send *sidecarMailSend) {
	self.do(func() {
		held := self.current().find(send.key)
		if held.locked() || !self.checkMember() {
			return
		}
		if held != nil && held.stage == SidecarMailOutboxDraft && held.form.sends(send.form) {
			if held.open != send.open {
				next := *held
				next.open = send.open
				self.put(&next)
			}
			return
		}
		next := *send
		next.stage = SidecarMailOutboxDraft
		if held != nil {
			if held.form.sends(send.form) {
				// why it was refused stands until it is another message
				return
			}
			next.maybeSent = held.maybeSent
			next.again = held.again
		}
		self.put(&next)
	})
}

// The person changes a message that waits: what they asked for is another
// message's now.
func (self *sidecarMailOutbox) edit(key string) {
	self.do(func() {
		held := self.current().find(key)
		if held == nil || held.stage != SidecarMailOutboxWaiting && held.stage != SidecarMailOutboxOnApproval {
			return
		}
		self.withdraw(held, func() {
			next := *held
			next.stage = SidecarMailOutboxDraft
			next.outside = nil
			self.put(&next)
		})
	})
}

// Runs then once no approval sends a message any more. It is not run where the
// approval is used already: its answer is still this message's.
func (self *sidecarMailOutbox) withdraw(held *sidecarMailSend, then func()) {
	attempt := self.attempts[held.key]
	switch {
	case attempt == nil:
		then()
		return
	case attempt.approvalId == "" || attempt.withdrawing:
		return
	}
	attempt.withdrawing = true
	approvalId := attempt.approvalId
	withdrawing := *held
	withdrawing.withdrawing = true
	self.put(&withdrawing)
	sidecarViewSend(self.sidecarView, &attempt.withdrawals, func(ctx context.Context) (bool, error) {
		return attempt.source.withdrawApproval(approvalId), nil
	}, func(withdrawn bool, err error) {
		if self.attempts[held.key] != attempt {
			// the member changed
			return
		}
		attempt.withdrawing = false
		if withdrawn {
			delete(self.attempts, held.key)
			then()
			return
		}
		self.put(held)
		if attempt.ended != nil {
			attempt.ended()
		}
	})
}

// The person throws a message away, or is done with one that went. One on its
// way is not taken back.
func (self *sidecarMailOutbox) discard(key string) {
	self.do(func() {
		held := self.current().find(key)
		if held == nil {
			// never kept, and its files are
			self.letGo(key)
			return
		}
		if held.stage == SidecarMailOutboxSending {
			return
		}
		self.withdraw(held, func() {
			if held.sendId != "" {
				self.droppedSends[strings.ToLower(held.sendId)] = true
			}
			self.drop(key)
		})
	})
}

// The person takes back a message that waits for a computer to send it. What the
// network's own people received stays with them.
func (self *sidecarMailOutbox) cancel(key string) {
	self.do(func() {
		held := self.current().find(key)
		if held == nil || !held.canCancel() || self.source == nil || !self.checkMember() {
			return
		}
		source, sendId := self.source, held.sendId
		next := *held
		next.cancelling = true
		next.cancelErrorId = ""
		self.put(&next)
		sidecarViewSend(self.sidecarView, &self.cancels, func(ctx context.Context) ([]*sidecarDeskOutcome, error) {
			return source.cancelSend(ctx, sendId)
		}, func(domains []*sidecarDeskOutcome, err error) {
			held := self.current().find(key)
			if held == nil {
				return
			}
			next := *held
			next.cancelling = false
			if err == nil {
				next.outcomes = &sidecarMailOutcomes{domains: domains}
				next.outcomesFailed = false
				next.outcomesErrorId = ""
			} else {
				next.cancelErrorId = sidecarMailErrorIdOf(err)
				if next.cancelErrorId == "" {
					next.cancelErrorId = sidecarMailErrorRefused
				}
			}
			self.put(&next)
			// also where a computer was sooner: what became of it since
			self.readOutcomes(key)
		})
	})
}

// Sets a message, a new one before the rest, and keeps it.
func (self *sidecarMailOutbox) put(send *sidecarMailSend) {
	self.set(send)
	self.keepSend(send, nil)
}

func (self *sidecarMailOutbox) set(send *sidecarMailSend) {
	self.change(func(state *sidecarMailOutboxState) {
		sends := slices.Clone(state.sends)
		if i := slices.IndexFunc(sends, func(held *sidecarMailSend) bool { return held.key == send.key }); 0 <= i {
			sends[i] = send
		} else {
			sends = slices.Insert(sends, 0, send)
		}
		sentCount := 0
		state.sends = slices.DeleteFunc(sends, func(held *sidecarMailSend) bool {
			if held.stage != SidecarMailOutboxSent {
				return false
			}
			sentCount += 1
			return self.settings.SentCount < sentCount
		})
	})
}

// Reads what became of a message again, for a person's Retry.
func (self *sidecarMailOutbox) refresh(key string) {
	self.do(func() {
		self.readOutcomes(key)
	})
}

func (self *sidecarMailOutbox) readOutcomes(key string) {
	send := self.current().find(key)
	if send == nil || send.sendId == "" || self.source == nil {
		return
	}
	read := self.reads[key]
	if read == nil {
		read = &sidecarMailOutcomeAsks{}
		self.reads[key] = read
	}
	if read.asks.asking() {
		read.again = true
		return
	}
	read.again = false
	source := self.source
	sidecarViewAsk(self.sidecarView, &read.asks, func(ctx context.Context) ([]*sidecarDeskOutcome, error) {
		return source.readOutcomes(ctx, send.sendId)
	}, func(domains []*sidecarDeskOutcome, err error) {
		held := self.current().find(key)
		if held == nil {
			return
		}
		next := *held
		next.outcomesFailed = false
		next.outcomesErrorId = ""
		switch {
		case err == nil:
			next.outcomes = &sidecarMailOutcomes{inside: len(domains) == 0, domains: domains}
			if slices.ContainsFunc(domains, func(outcome *sidecarDeskOutcome) bool { return outcome.outcome == SidecarMailOutcomeCancelled }) {
				// taken back, though the cancel's answer may have been lost
				next.cancelErrorId = ""
			}
		case sidecarMailErrorIdOf(err) == sidecarMailErrorInvalid && len(held.outside) == 0:
			// the core knows no such send: none of it left the network, unless the
			// check named a domain outside it
			next.outcomes = &sidecarMailOutcomes{inside: true}
		case held.outcomes == nil:
			next.outcomesFailed = true
			next.outcomesErrorId = sidecarMailErrorIdOf(err)
		}
		self.put(&next)
		if read.again {
			self.readOutcomes(key)
		}
	})
}

func newSidecarMailSendKey() string {
	return connect.NewId().String()
}

// Called when the Outbox changed. Read GetSnapshotSince; the call says nothing
// more, and comes on a Go thread.
type SidecarMailOutboxListener interface {
	MailOutboxChanged()
}

// One message of the Outbox. Never logged.
type SidecarMailOutboxRow struct {
	// what the compose screen's Continue opens
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarMailOutbox* value
	State string `json:"state"`
	// a SidecarMailCompose* value
	Kind string `json:"kind"`
	// the first few whom it goes to, and how many there are
	Recipients     *StringList `json:"recipients"`
	RecipientCount int         `json:"recipient_count"`
	Subject        string      `json:"subject"`
	// it can be thrown away, or its line dropped
	CanRemove bool `json:"can_remove"`
	// It waits for a computer to send it, and can be taken back: Cancel. Why the
	// last try failed, "" for no failure; MAIL_NOT_WAITING where a computer has it
	CanCancel     bool   `json:"can_cancel"`
	Cancelling    bool   `json:"cancelling"`
	CancelErrorId string `json:"cancel_error_id"`
}

func (self *SidecarMailOutboxRow) rowKey() string {
	return self.Key
}

func (self *SidecarMailOutboxRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailOutboxRowList struct {
	exportedList[*SidecarMailOutboxRow]
}

func NewSidecarMailOutboxRowList() *SidecarMailOutboxRowList {
	return &SidecarMailOutboxRowList{
		exportedList: *newExportedList[*SidecarMailOutboxRow](),
	}
}

type SidecarMailOutboxSnapshot struct {
	Version int64 `json:"version"`
	// How many messages still need something or are on their way, and the most
	// pressing of their states: Burner's home shows a row for them, and none for 0.
	Count int    `json:"count"`
	State string `json:"state"`
	// They are there after the app closes: this device keeps them, sealed. Where it
	// is false, one of them is gone with the app
	Kept bool `json:"kept"`
	// those messages, the newest first. One that went everywhere is in no list
	List *SidecarListWindow        `json:"list"`
	Rows *SidecarMailOutboxRowList `json:"rows"`
}

type sidecarMailOutboxListState struct {
	state string
	kept  bool
	rows  sidecarWindow[SidecarMailOutboxRow]
}

type sidecarMailOutboxListSettings struct {
	View *sidecarViewSettings
	// The recipients a row names: 3.
	RecipientCount int
}

func defaultSidecarMailOutboxListSettings() *sidecarMailOutboxListSettings {
	return &sidecarMailOutboxListSettings{
		View:           defaultSidecarViewSettings(),
		RecipientCount: 3,
	}
}

// The Outbox. Its methods return at once and are safe for concurrent use.
type SidecarMailOutboxViewController struct {
	*sidecarView[sidecarMailOutboxListState]
	outbox   *sidecarMailOutbox
	settings *sidecarMailOutboxListSettings

	// the view's goroutine's own
	keeper sidecarRowKeeper[SidecarMailOutboxRow]
}

func newSidecarMailOutboxViewController(
	ctx context.Context,
	outbox *sidecarMailOutbox,
	member sidecarViewMember,
	settings *sidecarMailOutboxListSettings,
) *SidecarMailOutboxViewController {
	self := &SidecarMailOutboxViewController{
		outbox:   outbox,
		settings: settings,
	}
	self.sidecarView = newSidecarView(ctx, settings.View, sidecarMailOutboxListState{}, sidecarViewHooks[sidecarMailOutboxListState]{
		member: member,
		start: func() {
			self.keep(self.outbox.follow(func() {
				self.do(self.followOutbox)
			}))
			self.followOutbox()
		},
	})
	return self
}

func (self *SidecarMailOutboxViewController) AddListener(listener SidecarMailOutboxListener) Sub {
	return self.listen(listener.MailOutboxChanged)
}

// Throws a message away by its key, which withdraws an approval it waits for.
// One that is being sent stays, and one that went stays sent. The app asks
// first where the message was not sent.
func (self *SidecarMailOutboxViewController) Remove(key string) {
	self.outbox.discard(key)
}

// Takes back a message by its key while it waits for a computer to send it.
func (self *SidecarMailOutboxViewController) Cancel(key string) {
	self.outbox.cancel(key)
}

func (self *SidecarMailOutboxViewController) followOutbox() {
	if !self.checkMember() {
		return
	}
	rows := []*SidecarMailOutboxRow{}
	mostPressing := len(sidecarMailOutboxStates)
	kept := self.outbox.current().keeps
	for _, send := range self.outbox.current().sends {
		state := send.state()
		if state == SidecarMailOutboxSent || send.open {
			continue
		}
		kept = kept && !send.unkept
		mostPressing = min(mostPressing, slices.Index(sidecarMailOutboxStates, state))
		recipients := send.form.recipients()
		row := &SidecarMailOutboxRow{
			Key: send.key, State: state, Kind: send.kind, Recipients: NewStringList(), RecipientCount: len(recipients), Subject: send.form.subject,
			// a message that can still be taken back is taken back, never only dropped from the list
			CanRemove: send.stage != SidecarMailOutboxSending && !send.withdrawing && !send.canCancel() && !send.cancelling,
			CanCancel: send.canCancel(), Cancelling: send.cancelling, CancelErrorId: send.cancelErrorId,
		}
		row.Recipients.addAll(recipients[:min(len(recipients), self.settings.RecipientCount)]...)
		rows = append(rows, row)
	}
	sidecarViewSet(self.sidecarView, func(state *sidecarMailOutboxListState) {
		state.kept = kept
		state.state = ""
		if mostPressing < len(sidecarMailOutboxStates) {
			state.state = sidecarMailOutboxStates[mostPressing]
		}
		state.rows = self.keeper.keep(&state.rows, rows, len(rows))
	})
}

func (self *SidecarMailOutboxViewController) GetSnapshot() *SidecarMailOutboxSnapshot {
	return self.GetSnapshotSince(0)
}

// The Outbox as it is now, its list as what changed since the version the app
// holds; 0 for none.
func (self *SidecarMailOutboxViewController) GetSnapshotSince(version int64) *SidecarMailOutboxSnapshot {
	now, nowVersion, held := self.since(version)
	snapshot := &SidecarMailOutboxSnapshot{
		Version: nowVersion,
		Count:   now.rows.totalCount,
		State:   now.state,
		Kept:    now.kept,
		Rows:    NewSidecarMailOutboxRowList(),
	}
	var heldRows *sidecarWindow[SidecarMailOutboxRow]
	if held != nil {
		heldRows = &held.rows
	}
	snapshot.List = sidecarListWindowOf(&now.rows, heldRows, snapshot.Rows.Add)
	return snapshot
}
