//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_providers_view_controller.go -- the providers whose calls the
// network pays without verified hardware (DESIGN-UI T60; COMPUTE §44.5 to
// §44.8): their state, what they charged past a budget, the questions this
// raises, and the answers of those who may give one.
//
// One controller serves the page, the question cards of the balance and of what
// needs the person, and the app's notifications, so it is open while the
// sidecar's shell runs.
//
// An answer is given to what was shown: Ask shows it, with every model a Stop
// moves or stops, and Answer names that review. The core checks it again. An
// answer is sent once: one whose reply was lost is read, never sent again.

import (
	"context"
	"slices"
	"strings"
	"time"
)

type SidecarModelProvidersViewListener interface {
	// The snapshot changed. Called on a Go thread.
	ModelProvidersViewChanged()
}

// The state of a provider (SidecarModelProviderRow.State).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarModelProviderInUse = "in_use"
	// in use after an answer
	SidecarModelProviderKept = "kept"
	// it charged past a budget twice before anyone answered
	SidecarModelProviderPaused  = "paused"
	SidecarModelProviderStopped = "stopped"
)

// What can be answered (Ask).
const (
	SidecarModelProviderKeep = "keep"
	SidecarModelProviderStop = "stop"
	// uses a stopped provider again
	SidecarModelProviderResume = "resume"
)

// Why the last answer was not taken (SidecarModelProvidersSnapshot.ErrorId),
// beside SidecarComputeErrorOffline, SidecarComputeErrorFailed and the api's
// own.
const (
	// the provider is not as it was shown: review it again
	SidecarModelProviderErrorChanged = "provider_changed"
	// another admin answered first
	SidecarModelProviderErrorAnswered = "already_answered"
)

// The tunables of the providers' page.
type sidecarModelProvidersViewSettings struct {
	view *sidecarViewSettings
	list *sidecarListSettings
}

func defaultSidecarModelProvidersViewSettings() *sidecarModelProvidersViewSettings {
	return &sidecarModelProvidersViewSettings{
		view: defaultSidecarViewSettings(),
		list: defaultSidecarListSettings(),
	}
}

// Where the page reads and writes. Its errors are sidecarReadError for a read
// and sidecarComputeActError for an answer that was refused.
type sidecarModelProvidersSource interface {
	sidecarViewMember
	// every direct provider, with the newest calls
	providers(ctx context.Context) (*sidecarModelProviders, error)
	// the calls that went past a budget, newest first, of every provider
	overruns(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarModelOverrunRow], error)
	answer(ctx context.Context, answer sidecarModelProviderAnswer) error
	// Calls changed when a provider may have, and overrun when one charged past
	// a budget in a way to tell the person of.
	listen(changed func(), overrun func(provider string)) Sub
}

type sidecarModelProviders struct {
	// the person decides for the network, on this device
	canAnswer bool
	providers []sidecarModelProvider
	// the companies whose calls run in verified hardware
	verified []string
}

type sidecarModelProvider struct {
	provider string
	name     string
	tierId   string
	// SidecarModelProvider*
	state string
	// someone has to answer
	open     bool
	revision int64
	// of the last 30 days
	overrunCount   int64
	overrunNanoUsd int64
	// since the last answer
	sinceAnswer  int64
	answerMillis int64
	// "" for one this device can't name
	answeredBy string
	// what a Stop does, nil when this device can't tell all of it
	stop *sidecarModelProviderStop
	// the newest call that went past a budget, nil for none
	latest *SidecarModelOverrunRow
}

type sidecarModelProviderStop struct {
	policyRevision string
	moves          []sidecarModelProviderMove
}

type sidecarModelProviderMove struct {
	model string
	// where the model's calls go, both "" when it stops
	provider     string
	providerName string
}

// An answer as it was confirmed.
type sidecarModelProviderAnswer struct {
	provider string
	answer   string
	revision int64
	// what a Stop was shown to do
	policyRevision string
}

// Everything of a provider that an answer is given to.
func (self *sidecarModelProvider) digest() string {
	parts := []any{self.provider, self.state, self.open, self.revision, self.answerMillis}
	if stop := self.stop; stop != nil {
		parts = append(parts, stop.policyRevision)
		for _, move := range stop.moves {
			parts = append(parts, move)
		}
	}
	return sidecarDigestOf(parts...)
}

// Whether an answer fits what the provider is.
func (self *sidecarModelProvider) takes(answer string) bool {
	switch answer {
	case SidecarModelProviderKeep:
		return self.open
	case SidecarModelProviderStop:
		return self.state != SidecarModelProviderStopped && self.stop != nil
	case SidecarModelProviderResume:
		return self.state == SidecarModelProviderStopped
	}
	return false
}

// What of a provider's calls would show new ones.
type sidecarModelProviderLastCall struct {
	count  int64
	charge string
}

func (self *sidecarModelProvider) lastCall() sidecarModelProviderLastCall {
	if self == nil {
		return sidecarModelProviderLastCall{}
	}
	last := sidecarModelProviderLastCall{count: self.overrunCount}
	if self.latest != nil {
		last.charge = self.latest.Key
	}
	return last
}

// Whether the provider is what an answer to shown makes of it, by this device
// or by another.
func (self *sidecarModelProvider) follows(shown *sidecarModelProvider, answer string) bool {
	if self.revision != shown.revision+1 {
		return false
	}
	switch answer {
	case SidecarModelProviderKeep:
		return self.state == SidecarModelProviderKept
	case SidecarModelProviderStop:
		return self.state == SidecarModelProviderStopped
	}
	return self.state != SidecarModelProviderStopped
}

// The place of a provider on the page: what waits for an answer first.
func (self *sidecarModelProvider) order() int {
	switch {
	case self.state == SidecarModelProviderPaused:
		return 0
	case self.open:
		return 1
	case self.state == SidecarModelProviderStopped:
		return 2
	case self.state == SidecarModelProviderKept:
		return 3
	}
	return 4
}

// What the app tells the person of a provider outside of its page.
type sidecarModelProviderNotice struct {
	key      string
	provider string
	// it was kept, and charged past a budget again
	again bool
	// the call it is about
	charge *SidecarModelOverrunRow
}

type sidecarModelProvidersState struct {
	read sidecarRead
	// nil before the first answer
	providers *sidecarModelProviders

	// the provider whose calls are shown, "" for none
	open         string
	overrunsRead sidecarRead
	overruns     sidecarWindow[SidecarModelOverrunRow]

	// the provider and the answer that is reviewed, "" for none
	reviewed string
	answer   string
	// the provider changed while its review was open
	changed bool
	// the provider whose answer is on its way, "" for none
	sending string

	// the provider the last answer was for, and why it was not taken
	errorProvider string
	errorId       string

	notices []*sidecarModelProviderNotice
}

func (self *sidecarModelProvidersState) provider(provider string) *sidecarModelProvider {
	if self.providers == nil {
		return nil
	}
	for i := range self.providers.providers {
		if self.providers.providers[i].provider == provider {
			return &self.providers.providers[i]
		}
	}
	return nil
}

func (self *sidecarModelProvidersState) closeReview() {
	self.reviewed, self.answer, self.changed = "", "", false
}

// What a provider was last told of, so that nothing is told twice.
type sidecarModelProviderTold struct {
	revision int64
	charge   string
	// the UTC day of the last notice after a Keep
	keptDay string
}

// The page of the providers. It is safe for concurrent use.
type SidecarModelProvidersViewController struct {
	*sidecarView[sidecarModelProvidersState]

	settings *sidecarModelProvidersViewSettings
	source   sidecarModelProvidersSource

	reader sidecarReader[sidecarModelProvidersState, *sidecarModelProviders]
	// of the provider that is open, nil before one was
	list  *sidecarList[sidecarModelProvidersState, SidecarModelOverrunRow]
	sends sidecarViewSends

	// the providers that an event named and no read has answered for
	wakes map[string]bool
	told  map[string]sidecarModelProviderTold
}

// Opens the page of the direct providers.
func (self *Sidecar) OpenModelProvidersViewController(api *Api) *SidecarModelProvidersViewController {
	return newSidecarModelProvidersViewController(self.ctx, newSidecarModelProvidersSource(self, api), defaultSidecarModelProvidersViewSettings())
}

func newSidecarModelProvidersViewController(ctx context.Context, source sidecarModelProvidersSource, settings *sidecarModelProvidersViewSettings) *SidecarModelProvidersViewController {
	self := &SidecarModelProvidersViewController{
		settings: settings, source: source, wakes: map[string]bool{}, told: map[string]sidecarModelProviderTold{},
	}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarModelProvidersState{}, sidecarViewHooks[sidecarModelProvidersState]{
		member: source,
		left: func(state *sidecarModelProvidersState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
	})
	self.reader = sidecarReader[sidecarModelProvidersState, *sidecarModelProviders]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelProvidersState) *sidecarRead { return &state.read },
		read:   source.providers,
		set: func(state *sidecarModelProvidersState, providers *sidecarModelProviders) bool {
			before := state.provider(state.open).lastCall()
			self.setProviders(state, providers)
			if !self.reader.askNext {
				// every wake is from before this read
				clear(self.wakes)
			}
			if state.open != "" && before != state.provider(state.open).lastCall() {
				self.do(func() {
					if self.list != nil {
						self.list.refresh(false)
					}
				})
			}
			return len(providers.providers) == 0 && len(providers.verified) == 0
		},
	}
	return self
}

func (self *SidecarModelProvidersViewController) AddListener(listener SidecarModelProvidersViewListener) Sub {
	return self.listen(listener.ModelProvidersViewChanged)
}

func (self *SidecarModelProvidersViewController) start() {
	self.keep(self.source.listen(func() {
		self.do(func() {
			self.readAll(false)
		})
	}, func(provider string) {
		self.do(func() {
			self.wakes[provider] = true
			// a read that is out may be from before it: another follows that one
			self.reader.ask(false)
		})
	}))
	self.readAll(false)
	if self.list != nil {
		// a Stop ended its read
		self.list.open()
	}
}

func (self *SidecarModelProvidersViewController) readAll(asked bool) {
	self.reader.ask(asked)
	// quietly, the calls shown are read again only for a new one
	if asked && self.list != nil {
		self.list.refresh(true)
	}
}

// Reads what is shown again, for the person's Retry or pull.
func (self *SidecarModelProvidersViewController) Refresh() {
	self.do(func() {
		self.readAll(true)
	})
}

// Sets what a read answered, and what it means for the review that is open and
// for the notices.
func (self *SidecarModelProvidersViewController) setProviders(state *sidecarModelProvidersState, providers *sidecarModelProviders) {
	var shown string
	if provider := state.provider(state.reviewed); provider != nil {
		shown = provider.digest()
	}
	ordered := *providers
	ordered.providers = slices.Clone(providers.providers)
	slices.SortStableFunc(ordered.providers, func(a sidecarModelProvider, b sidecarModelProvider) int {
		if order := a.order() - b.order(); order != 0 {
			return order
		}
		return strings.Compare(a.name, b.name)
	})
	state.providers = &ordered

	if state.reviewed != "" && state.sending == "" {
		switch provider := state.provider(state.reviewed); {
		case provider != nil && ordered.canAnswer && provider.takes(state.answer):
			state.changed = state.changed || provider.digest() != shown
		default:
			state.errorProvider, state.errorId = state.reviewed, SidecarModelProviderErrorChanged
			if provider != nil && !provider.open && provider.answerMillis != 0 {
				state.errorId = SidecarModelProviderErrorAnswered
			}
			state.closeReview()
		}
	}

	notices := []*sidecarModelProviderNotice{}
	for _, notice := range state.notices {
		// one whose question was answered is taken back
		if again, ok := ordered.noticeOf(state.provider(notice.provider)); ok && again == notice.again && !self.wakes[notice.provider] {
			notices = append(notices, notice)
		}
	}
	for provider := range self.wakes {
		if notice := self.noticeFor(&ordered, state.provider(provider)); notice != nil {
			notices = append(notices, notice)
			delete(self.wakes, provider)
		} else if i := slices.IndexFunc(state.notices, func(notice *sidecarModelProviderNotice) bool { return notice.provider == provider }); 0 <= i {
			// told already
			if again, ok := ordered.noticeOf(state.provider(provider)); ok && again == state.notices[i].again {
				notices = append(notices, state.notices[i])
			}
		}
	}
	slices.SortFunc(notices, func(a *sidecarModelProviderNotice, b *sidecarModelProviderNotice) int {
		return strings.Compare(a.provider, b.provider)
	})
	if len(notices) == 0 {
		notices = nil
	}
	state.notices = notices
}

// Whether the person is told of a provider as it is: of a question, by anyone
// whose call raised it, and of a kept provider that did it again, by those who
// decide.
func (self *sidecarModelProviders) noticeOf(provider *sidecarModelProvider) (again bool, ok bool) {
	switch {
	case provider == nil || provider.latest == nil:
		return false, false
	case provider.state == SidecarModelProviderKept:
		return true, self.canAnswer && 0 < provider.sinceAnswer && provider.answerMillis != 0 && provider.answerMillis < provider.latest.SettleMillis
	}
	return false, provider.open
}

// The notice an event brings, nil for one the person was told of: one for each
// call, and after a Keep one for each UTC day.
func (self *SidecarModelProvidersViewController) noticeFor(providers *sidecarModelProviders, provider *sidecarModelProvider) *sidecarModelProviderNotice {
	again, ok := providers.noticeOf(provider)
	if !ok {
		return nil
	}
	told := self.told[provider.provider]
	if told.revision == provider.revision && told.charge == provider.latest.Key {
		return nil
	}
	if again {
		day := time.UnixMilli(provider.latest.SettleMillis).UTC().Format(time.DateOnly)
		if day <= told.keptDay {
			return nil
		}
		told.keptDay = day
	}
	told.revision, told.charge = provider.revision, provider.latest.Key
	self.told[provider.provider] = told
	return &sidecarModelProviderNotice{key: NewId().String(), provider: provider.provider, again: again, charge: provider.latest}
}

// -- the calls of one provider

// Shows a provider's calls that went past a budget, newest first.
func (self *SidecarModelProvidersViewController) OpenProvider(provider string) {
	self.do(func() {
		self.openProvider(provider)
	})
}

func (self *SidecarModelProvidersViewController) openProvider(provider string) {
	if provider == self.current().open {
		return
	}
	if self.list != nil {
		self.list.asks.drop()
		self.list = nil
	}
	self.change(func(state *sidecarModelProvidersState) {
		state.open, state.overrunsRead, state.overruns = provider, sidecarRead{}, sidecarWindow[SidecarModelOverrunRow]{}
	})
	if provider == "" {
		return
	}
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarModelProvidersState, SidecarModelOverrunRow]{
		source: newSidecarComputePages(self.source.overruns, func(row *SidecarModelOverrunRow) bool {
			return row.Provider == provider
		}),
		settings:    self.settings.list,
		windowOf:    func(state *sidecarModelProvidersState) *sidecarWindow[SidecarModelOverrunRow] { return &state.overruns },
		readOf:      func(state *sidecarModelProvidersState) *sidecarRead { return &state.overrunsRead },
		compare:     compareSidecarComputeRows[SidecarModelOverrunRow],
		newestFirst: true,
	})
	self.list.open()
}

func (self *SidecarModelProvidersViewController) CloseProvider() {
	self.do(func() {
		self.openProvider("")
	})
}

// Shows the next older calls: the app is near the end of those it has.
func (self *SidecarModelProvidersViewController) LoadOlder() {
	self.do(func() {
		if self.list != nil {
			self.list.loadOlder()
		}
	})
}

// Shows the next newer calls, which made room for older ones.
func (self *SidecarModelProvidersViewController) LoadNewer() {
	self.do(func() {
		if self.list != nil {
			self.list.loadNewer()
		}
	})
}

// Whether the newest call is in sight, as the app scrolls.
func (self *SidecarModelProvidersViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		if self.list != nil {
			self.list.setAtNewest(atNewest)
		}
	})
}

// -- the answers

// Gives SidecarModelProviderKeep at once, and shows what
// SidecarModelProviderStop or SidecarModelProviderResume does, for Answer.
func (self *SidecarModelProvidersViewController) Ask(provider string, answer string) {
	self.do(func() {
		self.ask(provider, answer)
	})
}

func (self *SidecarModelProvidersViewController) ask(provider string, answer string) {
	state := self.current()
	shown := state.provider(provider)
	if state.sending != "" || shown == nil || !state.providers.canAnswer || !shown.takes(answer) {
		return
	}
	if answer == SidecarModelProviderKeep {
		// it changes nothing that a question could protect
		self.give(shown, answer)
		return
	}
	self.change(func(state *sidecarModelProvidersState) {
		state.reviewed, state.answer, state.changed = provider, answer, false
		state.errorProvider, state.errorId = "", ""
	})
}

func (self *SidecarModelProvidersViewController) CancelAnswer() {
	self.do(func() {
		if self.current().sending == "" {
			self.change(func(state *sidecarModelProvidersState) {
				state.closeReview()
			})
		}
	})
}

// Takes back what the last answer said.
func (self *SidecarModelProvidersViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarModelProvidersState) {
			state.errorProvider, state.errorId = "", ""
		})
	})
}

// Gives the answer that is reviewed, by the review's Revision. One that is not
// what was shown is not sent: the review shows what it is now.
func (self *SidecarModelProvidersViewController) Answer(revision string) {
	self.do(func() {
		state := self.current()
		provider := state.provider(state.reviewed)
		if state.sending != "" || provider == nil || !state.providers.canAnswer || !provider.takes(state.answer) {
			return
		}
		if provider.digest() != revision {
			self.change(func(state *sidecarModelProvidersState) {
				state.changed = true
			})
			return
		}
		self.give(provider, state.answer)
	})
}

// Sends answer for provider as it is shown, and reads what it is after.
func (self *SidecarModelProvidersViewController) give(provider *sidecarModelProvider, answer string) {
	shown := *provider
	given := sidecarModelProviderAnswer{provider: shown.provider, answer: answer, revision: shown.revision}
	if answer == SidecarModelProviderStop {
		given.policyRevision = shown.stop.policyRevision
	}
	self.change(func(state *sidecarModelProvidersState) {
		if state.reviewed != shown.provider || state.answer != answer {
			state.closeReview()
		}
		state.sending = shown.provider
		state.changed = false
		state.errorProvider, state.errorId = "", ""
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecarModelProviders, error) {
		err := self.source.answer(ctx, given)
		// what it is now says whether an answer without a reply was taken
		providers, readErr := self.source.providers(ctx)
		if readErr != nil {
			providers = nil
		}
		return providers, err
	}, func(providers *sidecarModelProviders, err error) {
		self.answered(&shown, answer, providers, err)
	})
}

// An answer to shown was sent. providers is what was read after it, nil when
// that failed.
func (self *SidecarModelProvidersViewController) answered(shown *sidecarModelProvider, answer string, providers *sidecarModelProviders, err error) {
	self.change(func(state *sidecarModelProvidersState) {
		state.sending = ""
		before := shown.digest()
		if providers != nil {
			state.closeReview()
			self.setProviders(state, providers)
		}
		now := state.provider(shown.provider)
		if err == nil || providers != nil && now != nil && now.follows(shown, answer) {
			state.closeReview()
			return
		}
		state.errorProvider = shown.provider
		state.errorId, _ = sidecarComputeActErrorOf(err)
		if now != nil && now.digest() != before {
			state.errorId = SidecarModelProviderErrorChanged
			if shown.open && !now.open && now.answerMillis != 0 {
				state.errorId = SidecarModelProviderErrorAnswered
			}
		}
		if answer != SidecarModelProviderKeep && now != nil && state.errorId != SidecarModelProviderErrorAnswered &&
			state.providers.canAnswer && now.takes(answer) {
			// it can be given again, to what the provider is now
			state.reviewed, state.answer, state.changed = shown.provider, answer, now.digest() != before
		} else {
			state.closeReview()
		}
	})
	if providers == nil {
		self.readAll(false)
	}
}

// -- the notices

// Shows what a notice of the snapshot is about, and takes the notice back. stop
// also asks for the Stop it offers. Nothing is answered.
func (self *SidecarModelProvidersViewController) OpenNotice(key string, stop bool) {
	self.do(func() {
		state := self.current()
		i := slices.IndexFunc(state.notices, func(notice *sidecarModelProviderNotice) bool { return notice.key == key })
		if i < 0 {
			return
		}
		notice := state.notices[i]
		self.change(func(state *sidecarModelProvidersState) {
			state.notices = slices.Concat(state.notices[:i], state.notices[i+1:])
			if len(state.notices) == 0 {
				state.notices = nil
			}
		})
		self.openProvider(notice.provider)
		if stop && notice.again {
			self.ask(notice.provider, SidecarModelProviderStop)
		}
		self.reader.ask(false)
	})
}
