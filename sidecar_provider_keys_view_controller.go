//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_provider_keys_view_controller.go -- the person's own provider keys
// (DESIGN-THIRD-PASS §56.4 to §56.6, §56.10, §56.11): which are connected, what
// this month cost, and the steps of connecting, replacing and removing one, of
// its models, its limit and the other programs that may spend from it.
//
// One step is open at a time. Proceed names the revision of what the step
// showed: when anything of it has moved, nothing is sent and the step shows
// what it is now. The provider's text comes before the key is taken, since the
// free check already sends the key.
//
// The typed key is held here from SubmitKey until the core answered, the step
// ended, or the screen was hidden, whichever is first, and then cleared in
// place. No snapshot, error or log has a byte of it. A screen that comes back
// asks for the key again and keeps what was chosen.
//
// What a provider said is its own words, which may quote what the person sent:
// it goes to the screen as ProviderText and nowhere else.

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

type SidecarProviderKeysViewListener interface {
	// The snapshot changed. Called on a Go thread.
	ProviderKeysViewChanged()
}

// An address of the person's own, as a provider (SidecarProviderKeyRow.Provider).
// Keep these untyped so gomobile exports them on every app platform.
const SidecarProviderKeyCustom = "custom"

// Where a key stands (SidecarProviderKeyRow.State).
const (
	SidecarProviderKeyNotConnected = "not_connected"
	SidecarProviderKeyActive       = "active"
	// the provider takes it no more
	SidecarProviderKeyRefused = "refused"
	// a device the person removed typed it, so it is typed again
	SidecarProviderKeyTypeAgain = "type_again"
	// this device has no copy yet, and waits for another of the person's
	SidecarProviderKeyWaiting = "waiting"
)

// What the person is told of a key, the most urgent first
// (SidecarProviderKeyRow.Notices).
const (
	SidecarProviderKeyNoticeTypeAgain = "type_again"
	SidecarProviderKeyNoticeRefused   = "refused"
	// a removed device wrote the limit and the models: AnswerChoices
	SidecarProviderKeyNoticeChoices = "choices"
	// a removed device had this key: replace it, or KeepKey
	SidecarProviderKeyNoticeFormer  = "former"
	SidecarProviderKeyNoticeWaiting = "waiting"
	// saved though the provider gave no word on it
	SidecarProviderKeyNoticeUnchecked = "unchecked"
	// the address answers without a key, so nothing is known of this one
	SidecarProviderKeyNoticeOpen = "open"
	// with a limit, a model without a price is not used
	SidecarProviderKeyNoticeUnpriced = "unpriced"
)

// What can be done (SidecarProviderKeyStep.Act, SidecarProviderKeysSnapshot.ErrorAct).
const (
	SidecarProviderKeyActConnect = "connect"
	SidecarProviderKeyActReplace = "replace"
	// the models and the limit
	SidecarProviderKeyActChoose = "choose"
	SidecarProviderKeyActRemove = "remove"
	// another program of this computer
	SidecarProviderKeyActAllow = "allow"
	SidecarProviderKeyActCheck = "check"
	// what a removed device wrote
	SidecarProviderKeyActAnswer = "answer"
	// a key that a removed device had
	SidecarProviderKeyActKeep = "keep"
	// the provider's text again, which Cancel closes
	SidecarProviderKeyActRead = "read"
)

// What the open step shows (SidecarProviderKeyStep.Kind).
const (
	// a name and an address: SubmitAddress
	SidecarProviderKeyStepAddress = "address"
	// the provider's text is read
	SidecarProviderKeyStepOpening = "opening"
	// the provider's text, whole: Proceed is the person's yes
	SidecarProviderKeyStepTerms = "terms"
	// the key's field: SubmitKey
	SidecarProviderKeyStepKey      = "key"
	SidecarProviderKeyStepChecking = "checking"
	// the provider could not be asked: TryAgain, or Proceed to save it unchecked
	SidecarProviderKeyStepUnreachable = "unreachable"
	// the models and the limit: Proceed saves
	SidecarProviderKeyStepChoices = "choices"
	// a question before the act, which Proceed answers
	SidecarProviderKeyStepConfirm = "confirm"
	// Text, whole, before another program may use the key
	SidecarProviderKeyStepWarning = "warning"
	// the act is on its way
	SidecarProviderKeyStepSaving = "saving"
)

// The provider's list of models, while a step offers it (SidecarProviderKeyStep.ListState).
const (
	SidecarProviderKeyListLoading = "loading"
	SidecarProviderKeyListReady   = "ready"
	// it gave none: AddModel takes a name
	SidecarProviderKeyListNone = "none"
	// it could not be read now: the models that are chosen show
	SidecarProviderKeyListUnread = "unread"
)

// Why something was not done (SidecarProviderKeysSnapshot.ErrorId), or was not
// taken as typed (SidecarProviderKeyStep.ErrorId). On ur.io SidecarSaveNoKey
// and SidecarSaveNotConfirmed too: what was typed is kept, to be saved again.
const (
	SidecarProviderKeyErrorOffline = "offline"
	SidecarProviderKeyErrorFailed  = "failed"
	// what was shown is not so any more: nothing was sent
	SidecarProviderKeyErrorChanged = "changed"
	// a tagged, delegated or suspended device is no person's
	SidecarProviderKeyErrorNotAllowed = "not_allowed"
	// URnetwork turned this provider off for now
	SidecarProviderKeyErrorOff = "provider_off"
	// this device has no copy of the key yet
	SidecarProviderKeyErrorWaiting = "waiting"
	// another program needs a limit on the key
	SidecarProviderKeyErrorNeedsLimit = "needs_limit"
	// eight addresses at most
	SidecarProviderKeyErrorTooMany = "too_many"

	// an address's name: lowercase letters and digits, a letter first
	SidecarProviderKeyErrorName      = "name_form"
	SidecarProviderKeyErrorNameTaken = "name_taken"
	// the address, by the core's rules
	SidecarProviderKeyErrorAddressHttps   = "not_https"
	SidecarProviderKeyErrorAddressForm    = "address_form"
	SidecarProviderKeyErrorAddressName    = "not_a_name"
	SidecarProviderKeyErrorAddressLocal   = "local_name"
	SidecarProviderKeyErrorAddressOwn     = "own_name"
	SidecarProviderKeyErrorAddressListed  = "listed_provider"
	SidecarProviderKeyErrorAddressPort    = "port_refused"
	SidecarProviderKeyErrorAddressPrivate = "private_address"

	// no key: too short, too long, or with a space or a quote in it
	SidecarProviderKeyErrorKeyForm = "key_form"
	// a key of another provider, which is sent nowhere (OtherName)
	SidecarProviderKeyErrorKeyOther = "key_of_another"

	// the provider's answer
	SidecarProviderKeyErrorUnreachable = "unreachable"
	SidecarProviderKeyErrorRefused     = "key_refused"
	SidecarProviderKeyErrorLimit       = "key_limit"
	SidecarProviderKeyErrorBusy        = "key_busy"
	SidecarProviderKeyErrorRegion      = "key_region"
	// the key is the whole organization's: SubmitKey takes the workspace too
	SidecarProviderKeyErrorWorkspace = "key_workspace"
	SidecarProviderKeyErrorModel     = "model_unavailable"
	SidecarProviderKeyErrorRequest   = "request_refused"
	SidecarProviderKeyErrorProvider  = "provider_error"

	SidecarProviderKeyErrorNoModel    = "no_model"
	SidecarProviderKeyErrorManyModels = "too_many_models"
	SidecarProviderKeyErrorModelName  = "model_name"
	// the limit or a price, as it was typed
	SidecarProviderKeyErrorAmount = "amount"
)

// The tunables of the keys' page.
type sidecarProviderKeysViewSettings struct {
	view *sidecarViewSettings
	// Models shown before MoreModels is asked for: OpenRouter lists hundreds.
	ModelPageCount int
	// The core's own.
	keys *sidecar.ProviderKeySettings
}

func defaultSidecarProviderKeysViewSettings() *sidecarProviderKeysViewSettings {
	return &sidecarProviderKeysViewSettings{
		view:           defaultSidecarViewSettings(),
		ModelPageCount: 100,
		keys:           sidecar.DefaultProviderKeySettings(),
	}
}

// Why a source did not do an act.
type sidecarProviderKeyError struct {
	// a SidecarProviderKeyError* value, "" when the person ended it
	id string
}

func (self *sidecarProviderKeyError) Error() string {
	return "provider key: " + self.id
}

// Where the page reads and writes. Its errors are sidecarReadError for a read
// and sidecarProviderKeyError for an act. A draft's key is the caller's.
type sidecarProviderKeysSource interface {
	sidecarViewMember
	keys(ctx context.Context) (*sidecarProviderKeys, error)
	usage(ctx context.Context) ([]*sidecarProviderKeyUse, error)
	terms(ctx context.Context, provider string) (*sidecar.ComputeDisclosureView, error)
	// That the person saw the text whole and said yes.
	acknowledge(ctx context.Context, terms *sidecar.ComputeDisclosureView) error
	check(ctx context.Context, draft *sidecar.ProviderKeyDraft) (*sidecar.ProviderKeyCheckView, error)
	connect(ctx context.Context, draft *sidecar.ProviderKeyDraft) (*sidecar.ProviderKeyConnected, error)
	choose(ctx context.Context, slug string, choice *sidecar.ProviderKeyChoice) error
	recheck(ctx context.Context, slug string) (*sidecar.ProviderKeyCheckView, error)
	answer(ctx context.Context, slug string, savedMillis int64, keep bool) error
	keep(ctx context.Context, slug string, sidecarIds []sidecar.Id) error
	// warning is the text that was shown, "" to turn it off.
	allow(ctx context.Context, slug string, harness string, warning string) error
	remove(ctx context.Context, slug string) error
	listen(changed func()) Sub
}

type sidecarProviderKeys struct {
	keys []*sidecar.ProviderKeyView
	// the person's devices, by id
	deviceNames map[string]string
	// the privacy tier of all of them
	tierId string
}

// What one model of a key was used for.
type sidecarProviderKeyUse struct {
	slug    string
	model   string
	month   sidecarProviderKeySpan
	allTime sidecarProviderKeySpan
}

type sidecarProviderKeySpan struct {
	nanoUsd      int64
	inputTokens  int64
	outputTokens int64
	// calls that ended without counts
	notReported int64
}

// A typed key: cleared once, from wherever it ends.
type sidecarProviderKeyTyped struct {
	stateLock sync.Mutex
	key       []byte
}

// A copy, the caller's to clear; nil once the key is cleared.
func (self *sidecarProviderKeyTyped) take() []byte {
	if self == nil {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return bytes.Clone(self.key)
}

func (self *sidecarProviderKeyTyped) clear() {
	if self == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	clear(self.key)
	self.key = nil
}

// A model as the person chose it in the open step.
type sidecarProviderKeyChosen struct {
	id string
	// what the person entered, 0 and nil for nothing
	window int64
	price  *sidecar.ProviderKeyPriceEntered
	// what they typed since is no price
	priceWrong bool
}

// The step that is open. One is never changed, only replaced.
type sidecarProviderKeyStep struct {
	kind     string
	act      string
	provider string
	// "" for a key that is not connected yet
	slug string

	label     string
	address   string
	workspace string
	terms     *sidecar.ComputeDisclosureView
	// the provider asked for the workspace
	needsWorkspace bool
	// the key was typed, and let go of as the screen was hidden
	keyAgain bool

	// the program, and what is said before it may use the key
	harness string
	warning string

	// the choices, nil until they were offered once
	models    []*sidecar.ProviderKeyListed
	listState string
	chosen    []sidecarProviderKeyChosen
	limit     sidecar.ProviderKeyLimitView
	// what the person typed since is no limit
	limitWrong bool
	// saved though the provider gave no word on it
	unchecked bool
	// the address answers without a key
	open bool
	// the models the key has, with what they cost there
	held []*sidecar.ProviderKeyModelView
	// what the key was as the step opened
	standing string

	// the person saved what they chose
	saved bool
	// the key was sent to be kept, and the act runs to its answer
	sent bool

	errorId      string
	otherName    string
	ProviderText sidecar.ProviderWords
	// it shows something else than it did: say so
	changed bool
}

// The step with one change, and what it said of the last try taken back.
func (self *sidecarProviderKeyStep) with(change func(step *sidecarProviderKeyStep)) *sidecarProviderKeyStep {
	next := *self
	next.errorId, next.otherName, next.ProviderText, next.changed, next.sent = "", "", sidecar.ProviderWords{}, false, false
	change(&next)
	return &next
}

type sidecarProviderKeysState struct {
	read sidecarRead
	// nil before the first answer
	keys *sidecarProviderKeys

	// the page of one key, "" for none
	openSlug  string
	usageRead sidecarRead
	usage     []*sidecarProviderKeyUse

	// nil for none
	step        *sidecarProviderKeyStep
	typed       *sidecarProviderKeyTyped
	modelQuery  string
	modelsShown int

	errorAct     string
	errorSlug    string
	errorId      string
	ProviderText sidecar.ProviderWords
	// the key that was removed last: it still works at its provider
	removed *sidecar.ProviderKeyView
}

func (self *sidecarProviderKeysState) key(slug string) *sidecar.ProviderKeyView {
	if self.keys == nil || slug == "" {
		return nil
	}
	for _, key := range self.keys.keys {
		if key.Slug == slug {
			return key
		}
	}
	return nil
}

func (self *sidecarProviderKeysState) clearError() {
	self.errorAct, self.errorSlug, self.errorId, self.ProviderText, self.removed = "", "", "", sidecar.ProviderWords{}, nil
}

func (self *sidecarProviderKeysState) failed(act string, slug string, errorId string) {
	self.errorAct, self.errorSlug, self.errorId = act, slug, errorId
}

// Lets go of the typed key, and shows its field again where the step needs it.
func (self *sidecarProviderKeysState) forget() {
	self.typed.clear()
	self.typed = nil
	if step := self.step; step != nil && step.holdsKey() && !step.sent {
		self.step = step.with(func(step *sidecarProviderKeyStep) {
			step.kind, step.keyAgain = SidecarProviderKeyStepKey, true
		})
	}
}

// Whether the typed key is needed for what the step shows.
func (self *sidecarProviderKeyStep) holdsKey() bool {
	if self.act != SidecarProviderKeyActConnect && self.act != SidecarProviderKeyActReplace {
		return false
	}
	switch self.kind {
	case SidecarProviderKeyStepChecking, SidecarProviderKeyStepUnreachable, SidecarProviderKeyStepChoices, SidecarProviderKeyStepSaving:
		return true
	}
	return false
}

// What an act on a key takes for the same key: the one that was typed then, with
// the limit and the models it had.
func sidecarProviderKeyStanding(key *sidecar.ProviderKeyView) string {
	if key == nil {
		return ""
	}
	parts := []any{key.Slug, key.Address, key.SavedMs, key.NoLimit, key.LimitNanoUsd, len(key.FormerSidecarIds), key.Unconfirmed != nil}
	for _, model := range key.Models {
		parts = append(parts, model.Id, model.Window)
		if model.Price != nil {
			parts = append(parts, *model.Price)
		}
	}
	return sidecarDigestOf(parts...)
}

// Whether an act fits where a key stands.
func sidecarProviderKeyTakes(key *sidecar.ProviderKeyView, act string) bool {
	switch act {
	case SidecarProviderKeyActReplace, SidecarProviderKeyActRemove, SidecarProviderKeyActRead:
		return true
	case SidecarProviderKeyActChoose:
		// what a removed device wrote is answered first
		return (key.State == sidecar.ProviderKeyViewActive || key.State == sidecar.ProviderKeyViewRefused) && key.Unconfirmed == nil
	case SidecarProviderKeyActCheck:
		return key.State == sidecar.ProviderKeyViewActive || key.State == sidecar.ProviderKeyViewRefused
	case SidecarProviderKeyActAnswer:
		return key.Unconfirmed != nil
	case SidecarProviderKeyActKeep:
		return key.Unconfirmed == nil && 0 < len(key.FormerSidecarIds)
	}
	return false
}

// Names what an answer about a removed device's part is about.
func sidecarProviderKeyRowRevision(key *sidecar.ProviderKeyView) string {
	savedMillis := int64(0)
	if key.Unconfirmed != nil {
		savedMillis = key.Unconfirmed.SavedMs
	}
	return sidecarDigestOf(key.Slug, savedMillis, key.FormerSidecarIds)
}

// A program of this computer, nil for one that has no switch here.
func sidecarProviderKeyAppHere(key *sidecar.ProviderKeyView, harness string) *sidecar.ProviderKeyAppView {
	for _, app := range key.Apps {
		if app.Here && app.Harness == harness {
			return app
		}
	}
	return nil
}

// Names all that a step shows, "" for one that Proceed does not answer.
func (self *sidecarProviderKeyStep) revision() string {
	if self.act == SidecarProviderKeyActRead {
		return ""
	}
	switch self.kind {
	case SidecarProviderKeyStepTerms:
		terms := self.terms
		return sidecarDigestOf(self.kind, self.provider, self.address, terms.Id, terms.Version, terms.Revision, terms.Locale, terms.Summary, terms.Exposed, terms.Private)
	case SidecarProviderKeyStepUnreachable, SidecarProviderKeyStepConfirm:
		return sidecarDigestOf(self.kind, self.act, self.slug, self.provider, self.address, self.standing)
	case SidecarProviderKeyStepWarning:
		return sidecarDigestOf(self.kind, self.slug, self.harness, self.warning, self.standing)
	case SidecarProviderKeyStepChoices:
		parts := []any{self.kind, self.act, self.slug, self.provider, self.address, self.standing, self.limit}
		for _, chosen := range self.chosen {
			parts = append(parts, chosen.id, chosen.window)
			if chosen.price != nil {
				parts = append(parts, chosen.price.InputNanoUsdPerMillion, chosen.price.OutputNanoUsdPerMillion)
			}
		}
		return sidecarDigestOf(parts...)
	}
	return ""
}

func (self *sidecarProviderKeyStep) chosenIndex(id string) int {
	return slices.IndexFunc(self.chosen, func(chosen sidecarProviderKeyChosen) bool { return chosen.id == id })
}

func (self *sidecarProviderKeyStep) model(id string) *sidecar.ProviderKeyListed {
	for _, model := range self.models {
		if model.Id == id {
			return model
		}
	}
	return nil
}

// What the person chose, as the core takes it.
func (self *sidecarProviderKeyStep) choice() *sidecar.ProviderKeyChoice {
	choice := &sidecar.ProviderKeyChoice{NoLimit: self.limit.NoLimit, LimitNanoUsd: self.limit.LimitNanoUsd, Models: []*sidecar.ProviderKeyModelChoice{}}
	if choice.NoLimit {
		choice.LimitNanoUsd = 0
	}
	for _, chosen := range self.chosen {
		choice.Models = append(choice.Models, &sidecar.ProviderKeyModelChoice{Id: chosen.id, Window: chosen.window, Price: chosen.price})
	}
	return choice
}

// Offers the provider's list, the chosen ones first, then its newest: from here
// on no row moves as it is chosen. A key that is new starts with the newest.
func (self *sidecarProviderKeyStep) offer(listed []*sidecar.ProviderKeyListed, listState string) {
	models := []*sidecar.ProviderKeyListed{}
	add := func(model *sidecar.ProviderKeyListed) {
		if !slices.ContainsFunc(models, func(held *sidecar.ProviderKeyListed) bool { return held.Id == model.Id }) {
			models = append(models, model)
		}
	}
	byId := map[string]*sidecar.ProviderKeyListed{}
	newest := []*sidecar.ProviderKeyListed{}
	for _, model := range listed {
		if model == nil || model.Id == "" || byId[model.Id] != nil {
			continue
		}
		byId[model.Id] = model
		if 0 < model.Newest && model.Fit != sidecar.ProviderKeyFitNo {
			newest = append(newest, model)
		}
	}
	slices.SortStableFunc(newest, func(a *sidecar.ProviderKeyListed, b *sidecar.ProviderKeyListed) int { return a.Newest - b.Newest })
	if self.chosen == nil {
		self.chosen = []sidecarProviderKeyChosen{}
		for _, model := range newest {
			self.chosen = append(self.chosen, sidecarProviderKeyChosen{id: model.Id})
		}
	}
	for _, chosen := range self.chosen {
		if model := byId[chosen.id]; model != nil {
			add(model)
		} else if model := self.model(chosen.id); model != nil {
			// typed, or no longer listed
			add(model)
		}
	}
	for _, model := range newest {
		add(model)
	}
	first := len(models)
	for _, model := range listed {
		if model != nil && byId[model.Id] == model && !slices.Contains(models[:first], model) {
			models = append(models, model)
		}
	}
	self.models, self.listState = models, listState
}

// The keys' page. It is safe for concurrent use.
type SidecarProviderKeysViewController struct {
	*sidecarView[sidecarProviderKeysState]

	settings *sidecarProviderKeysViewSettings
	source   sidecarProviderKeysSource

	reader      sidecarReader[sidecarProviderKeysState, *sidecarProviderKeys]
	usageReader sidecarReader[sidecarProviderKeysState, []*sidecarProviderKeyUse]
	// one act at a time: a check that was canceled ends before the next
	acts sidecarViewSends

	// the act that runs: its answer counts while it is this one
	attempt int64
	// ends it, nil for one that runs to its answer
	end context.CancelFunc
}

// Opens the page of the person's own provider keys.
func (self *Sidecar) OpenProviderKeysViewController(api *Api) *SidecarProviderKeysViewController {
	return self.openProviderKeys(self.ctx, api)
}

// ctx is the one that its acts reach the core with.
func (self *Sidecar) openProviderKeys(ctx context.Context, api *Api) *SidecarProviderKeysViewController {
	return newSidecarProviderKeysViewController(ctx, newSidecarProviderKeysSource(self, api), defaultSidecarProviderKeysViewSettings())
}

func newSidecarProviderKeysViewController(ctx context.Context, source sidecarProviderKeysSource, settings *sidecarProviderKeysViewSettings) *SidecarProviderKeysViewController {
	self := &SidecarProviderKeysViewController{settings: settings, source: source}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarProviderKeysState{modelsShown: settings.ModelPageCount}, sidecarViewHooks[sidecarProviderKeysState]{
		member: source,
		left: func(state *sidecarProviderKeysState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.usageRead = state.read
		},
		start:  self.start,
		stop:   self.endAct,
		forget: (*sidecarProviderKeysState).forget,
	})
	self.reader = sidecarReader[sidecarProviderKeysState, *sidecarProviderKeys]{
		view:   self.sidecarView,
		readOf: func(state *sidecarProviderKeysState) *sidecarRead { return &state.read },
		read:   source.keys,
		set: func(state *sidecarProviderKeysState, keys *sidecarProviderKeys) bool {
			if state.keys == nil || !reflect.DeepEqual(state.keys, keys) {
				state.keys = keys
				state.review()
			}
			// the providers always show, connected or not
			return false
		},
	}
	self.usageReader = sidecarReader[sidecarProviderKeysState, []*sidecarProviderKeyUse]{
		view:   self.sidecarView,
		readOf: func(state *sidecarProviderKeysState) *sidecarRead { return &state.usageRead },
		read:   source.usage,
		set: func(state *sidecarProviderKeysState, usage []*sidecarProviderKeyUse) bool {
			state.usage = usage
			return len(usage) == 0
		},
	}
	return self
}

// What newly read keys mean for the step that is open: it closes when its key is
// gone or takes the act no more, and says that it changed when the key is
// another, or another device changed it. What the person chose stays.
func (self *sidecarProviderKeysState) review() {
	if self.openSlug != "" && self.key(self.openSlug) == nil {
		self.openSlug = ""
	}
	step := self.step
	if step == nil || step.slug == "" || step.kind == SidecarProviderKeyStepSaving || step.kind == SidecarProviderKeyStepChecking {
		return
	}
	key := self.key(step.slug)
	fits := key != nil && sidecarProviderKeyTakes(key, step.act)
	if key != nil && step.act == SidecarProviderKeyActAllow {
		app := sidecarProviderKeyAppHere(key, step.harness)
		fits = app != nil && !app.Allowed && !key.NoLimit
	}
	if !fits {
		self.typed.clear()
		self.typed, self.step = nil, nil
		self.failed(step.act, step.slug, SidecarProviderKeyErrorChanged)
		return
	}
	if standing := sidecarProviderKeyStanding(key); standing != step.standing {
		self.step = step.with(func(step *sidecarProviderKeyStep) {
			step.standing, step.changed = standing, true
		})
	}
}

func (self *SidecarProviderKeysViewController) AddListener(listener SidecarProviderKeysViewListener) Sub {
	return self.listen(listener.ProviderKeysViewChanged)
}

func (self *SidecarProviderKeysViewController) start() {
	self.keep(self.source.listen(func() {
		self.do(func() {
			self.readAll(false)
		})
	}))
	self.readAll(false)
}

func (self *SidecarProviderKeysViewController) readAll(asked bool) {
	self.reader.ask(asked)
	if self.current().openSlug != "" {
		self.usageReader.ask(asked)
	}
}

// Reads what is shown again, for the person's Retry or pull.
func (self *SidecarProviderKeysViewController) Refresh() {
	self.do(func() {
		self.readAll(true)
	})
}

// Takes back what the last act said.
func (self *SidecarProviderKeysViewController) ClearError() {
	self.do(func() {
		self.change((*sidecarProviderKeysState).clearError)
	})
}

// Opens the page of one key, "" to leave it.
func (self *SidecarProviderKeysViewController) OpenKey(slug string) {
	self.do(func() {
		if slug != "" && self.current().key(slug) == nil {
			return
		}
		self.change(func(state *sidecarProviderKeysState) {
			state.openSlug = slug
			state.clearError()
		})
		if slug != "" {
			self.usageReader.ask(false)
		}
	})
}

func (self *SidecarProviderKeysViewController) setStep(step *sidecarProviderKeyStep) {
	self.change(func(state *sidecarProviderKeysState) {
		state.step = step
		state.clearError()
		if step == nil || !step.holdsKey() {
			state.typed.clear()
			state.typed = nil
		}
		if step == nil {
			state.modelQuery = ""
		}
	})
}

// -- the acts

// Begins to connect a listed provider's key.
func (self *SidecarProviderKeysViewController) Connect(provider string) {
	self.do(func() {
		definition := sidecar.ProviderKeyDefinitionOf(provider)
		state := self.current()
		if state.step != nil || state.keys == nil || definition == nil || definition.Id == sidecar.ProviderKeyCustom || state.key(definition.Slug("")) != nil {
			return
		}
		self.openTerms(&sidecarProviderKeyStep{act: SidecarProviderKeyActConnect, provider: provider})
	})
}

// Begins to connect an address of the person's own.
func (self *SidecarProviderKeysViewController) AddAddress() {
	self.do(func() {
		state := self.current()
		if state.step != nil || !state.takesAddress(self.settings) {
			return
		}
		self.setStep(&sidecarProviderKeyStep{kind: SidecarProviderKeyStepAddress, act: SidecarProviderKeyActConnect, provider: sidecar.ProviderKeyCustom})
	})
}

// Whether there is room for one more address.
func (self *sidecarProviderKeysState) takesAddress(settings *sidecarProviderKeysViewSettings) bool {
	if self.keys == nil {
		return false
	}
	count := 0
	for _, key := range self.keys.keys {
		if key.Provider == sidecar.ProviderKeyCustom {
			count += 1
		}
	}
	return count < settings.keys.AddressMaxCount
}

// Takes a new key for one that stands. Its models and its limit stay.
func (self *SidecarProviderKeysViewController) Replace(slug string) {
	self.do(func() {
		key := self.actsOn(slug, SidecarProviderKeyActReplace)
		if key == nil {
			return
		}
		step := &sidecarProviderKeyStep{
			act: SidecarProviderKeyActReplace, provider: key.Provider, slug: slug, label: key.Label, address: key.Address,
			standing: sidecarProviderKeyStanding(key),
		}
		if key.Provider == sidecar.ProviderKeyCustom && key.Address == "" {
			// typed on a device the person removed, so it counts for nothing
			step.kind = SidecarProviderKeyStepAddress
			if key.Label == "" {
				// nor does its name read, so this one is asked for as a new one is
				step.act, step.slug = SidecarProviderKeyActConnect, ""
			}
			self.setStep(step)
			return
		}
		self.openTerms(step)
	})
}

// Shows what the provider of a key sees and keeps, which the person said yes to.
func (self *SidecarProviderKeysViewController) ReadTerms(slug string) {
	self.do(func() {
		if key := self.actsOn(slug, SidecarProviderKeyActRead); key != nil {
			self.openTerms(&sidecarProviderKeyStep{
				act: SidecarProviderKeyActRead, provider: key.Provider, slug: slug, label: key.Label, address: key.Address, standing: sidecarProviderKeyStanding(key),
			})
		}
	})
}

// Offers the models and the limit of a key that stands.
func (self *SidecarProviderKeysViewController) Choose(slug string) {
	self.do(func() {
		key := self.actsOn(slug, SidecarProviderKeyActChoose)
		if key == nil {
			return
		}
		step := &sidecarProviderKeyStep{
			kind: SidecarProviderKeyStepChoices, act: SidecarProviderKeyActChoose, provider: key.Provider, slug: slug, label: key.Label,
			address: key.Address, limit: key.ProviderKeyLimitView, standing: sidecarProviderKeyStanding(key),
		}
		step.stand(key)
		step.offer(nil, SidecarProviderKeyListLoading)
		self.setStep(step)
		sidecarProviderKeysRun(self, true, func(ctx context.Context) (*sidecar.ProviderKeyCheckView, error) {
			return self.source.recheck(ctx, slug)
		}, func(answer *sidecar.ProviderKeyCheckView, err error) {
			now := self.current().step
			if now == nil || now.kind != SidecarProviderKeyStepChoices {
				return
			}
			next, listState := *now, SidecarProviderKeyListReady
			listed := []*sidecar.ProviderKeyListed{}
			switch {
			case err != nil || answer.Unanswered != "" || answer.Refused != "":
				listState = SidecarProviderKeyListUnread
			case len(answer.Models) == 0:
				listState = SidecarProviderKeyListNone
			default:
				listed = answer.Models
			}
			next.offer(listed, listState)
			self.change(func(state *sidecarProviderKeysState) {
				state.step = &next
			})
			// the check may have found the key refused
			self.reader.ask(false)
		})
	})
}

// Sets what the key has as what is chosen.
func (self *sidecarProviderKeyStep) stand(key *sidecar.ProviderKeyView) {
	self.held, self.chosen, self.models = key.Models, []sidecarProviderKeyChosen{}, nil
	for _, model := range key.Models {
		listed := &sidecar.ProviderKeyListed{Id: model.Id, Title: model.Title, Window: model.Window, Fit: sidecar.ProviderKeyFitUnknown, Price: model.Price}
		if model.WindowAssumed {
			listed.Window = 0
		}
		self.models = append(self.models, listed)
		self.chosen = append(self.chosen, sidecarProviderKeyChosen{id: model.Id})
	}
}

// Asks before a key is removed from every device.
func (self *SidecarProviderKeysViewController) Remove(slug string) {
	self.do(func() {
		if key := self.actsOn(slug, SidecarProviderKeyActRemove); key != nil {
			self.setStep(&sidecarProviderKeyStep{
				kind: SidecarProviderKeyStepConfirm, act: SidecarProviderKeyActRemove, provider: key.Provider, slug: slug, label: key.Label,
				address: key.Address, standing: sidecarProviderKeyStanding(key),
			})
		}
	})
}

// Asks the provider again whether it takes a key. It costs nothing.
func (self *SidecarProviderKeysViewController) CheckAgain(slug string) {
	self.do(func() {
		key := self.actsOn(slug, SidecarProviderKeyActCheck)
		if key == nil {
			return
		}
		step := &sidecarProviderKeyStep{kind: SidecarProviderKeyStepChecking, act: SidecarProviderKeyActCheck, provider: key.Provider, slug: slug, label: key.Label, address: key.Address}
		self.setStep(step)
		sidecarProviderKeysRun(self, true, func(ctx context.Context) (*sidecar.ProviderKeyCheckView, error) {
			return self.source.recheck(ctx, slug)
		}, func(answer *sidecar.ProviderKeyCheckView, err error) {
			self.done(step, err)
			if err != nil {
				return
			}
			self.change(func(state *sidecarProviderKeysState) {
				if errorId := sidecarProviderKeyAnswerOf(&answer.ProviderKeyAnswer); errorId != "" {
					state.failed(step.act, slug, errorId)
					state.ProviderText = answer.ProviderText
				}
			})
		})
	})
}

// Answers what a device the person removed wrote: keep its limit and its models,
// or the stricter ones. revision is the row's.
func (self *SidecarProviderKeysViewController) AnswerChoices(slug string, revision string, keep bool) {
	self.do(func() {
		self.answerRow(slug, revision, SidecarProviderKeyActAnswer, func(ctx context.Context, key *sidecar.ProviderKeyView) error {
			return self.source.answer(ctx, slug, key.Unconfirmed.SavedMs, keep)
		})
	})
}

// Goes on with a key that a removed device had. revision is the row's.
func (self *SidecarProviderKeysViewController) KeepKey(slug string, revision string) {
	self.do(func() {
		self.answerRow(slug, revision, SidecarProviderKeyActKeep, func(ctx context.Context, key *sidecar.ProviderKeyView) error {
			return self.source.keep(ctx, slug, key.FormerSidecarIds)
		})
	})
}

func (self *SidecarProviderKeysViewController) answerRow(slug string, revision string, act string, send func(ctx context.Context, key *sidecar.ProviderKeyView) error) {
	if self.current().step != nil {
		return
	}
	key := self.actsOn(slug, act)
	if key == nil || sidecarProviderKeyRowRevision(key) != revision {
		self.change(func(state *sidecarProviderKeysState) {
			state.clearError()
			state.failed(act, slug, SidecarProviderKeyErrorChanged)
		})
		return
	}
	self.send(&sidecarProviderKeyStep{act: act, provider: key.Provider, slug: slug, label: key.Label, address: key.Address}, func(ctx context.Context) error {
		return send(ctx, key)
	})
}

// Lets a program of this computer spend from a key, once the person has read the
// warning (a step), or no more, at once.
func (self *SidecarProviderKeysViewController) SetAllowed(slug string, harness string, allowed bool) {
	self.do(func() {
		state := self.current()
		key := state.key(slug)
		if state.step != nil || key == nil {
			return
		}
		app := sidecarProviderKeyAppHere(key, harness)
		if app == nil || app.Allowed == allowed {
			return
		}
		step := &sidecarProviderKeyStep{
			kind: SidecarProviderKeyStepWarning, act: SidecarProviderKeyActAllow, provider: key.Provider, slug: slug, label: key.Label,
			address: key.Address, harness: harness, standing: sidecarProviderKeyStanding(key),
		}
		if !allowed {
			self.send(step, func(ctx context.Context) error {
				return self.source.allow(ctx, slug, harness, "")
			})
			return
		}
		warning, err := sidecar.ProviderKeyGatewayWarning(key.KeyName(), harness)
		if err != nil || key.NoLimit {
			self.change(func(state *sidecarProviderKeysState) {
				state.clearError()
				state.failed(step.act, slug, SidecarProviderKeyErrorNeedsLimit)
			})
			return
		}
		step.warning = warning
		self.setStep(step)
	})
}

// The key that act may begin on, nil while a step is open or where it does not
// fit.
func (self *SidecarProviderKeysViewController) actsOn(slug string, act string) *sidecar.ProviderKeyView {
	state := self.current()
	key := state.key(slug)
	if state.step != nil || key == nil || !sidecarProviderKeyTakes(key, act) {
		return nil
	}
	return key
}

// -- the steps

// Reads the provider's text. One that the person said yes to is not shown again,
// but for an address, whose text stands for every address.
func (self *SidecarProviderKeysViewController) openTerms(step *sidecarProviderKeyStep) {
	step = step.with(func(step *sidecarProviderKeyStep) { step.kind = SidecarProviderKeyStepOpening })
	self.setStep(step)
	sidecarProviderKeysRun(self, true, func(ctx context.Context) (*sidecar.ComputeDisclosureView, error) {
		return self.source.terms(ctx, step.provider)
	}, func(terms *sidecar.ComputeDisclosureView, err error) {
		if err != nil {
			self.done(step, err)
			return
		}
		self.setStep(step.with(func(step *sidecarProviderKeyStep) {
			step.kind, step.terms = SidecarProviderKeyStepTerms, terms
			if terms.Covered && step.provider != sidecar.ProviderKeyCustom && step.act != SidecarProviderKeyActRead {
				step.kind = SidecarProviderKeyStepKey
			}
		}))
	})
}

// Goes on from the address step, once both hold to the rules. The step says what
// does not.
func (self *SidecarProviderKeysViewController) SubmitAddress(label string, address string) {
	self.do(func() {
		state := self.current()
		step := state.step
		if step == nil || step.kind != SidecarProviderKeyStepAddress {
			return
		}
		if step.slug == "" {
			step = step.with(func(step *sidecarProviderKeyStep) { step.label = strings.TrimSpace(label) })
		}
		errorId := ""
		parsed, err := sidecar.ParseProviderKeyAddress(strings.TrimSpace(address), nil)
		switch {
		case !sidecar.ProviderKeyLabelValid(step.label, self.settings.keys):
			errorId = SidecarProviderKeyErrorName
		case step.slug == "" && state.key(sidecar.ProviderKeyDefinitionOf(sidecar.ProviderKeyCustom).Slug(step.label)) != nil:
			errorId = SidecarProviderKeyErrorNameTaken
		case err != nil:
			errorId = sidecarProviderKeyErrorOf(sidecarProviderKeyActError(err))
		}
		step = step.with(func(step *sidecarProviderKeyStep) {
			step.address, step.errorId = strings.TrimSpace(address), errorId
			if errorId == "" {
				step.address = parsed.String()
			}
		})
		if errorId != "" {
			self.setStep(step)
			return
		}
		self.openTerms(step)
	})
}

// Takes the key from its field, which the app clears at once. key is copied and
// then cleared, since a binding hands over a copy that no app can reach. The
// provider is asked whether it takes it, which costs nothing. workspace is for a
// key whose provider asked for one, "" otherwise.
func (self *SidecarProviderKeysViewController) SubmitKey(key []byte, workspace string) {
	typed := &sidecarProviderKeyTyped{key: bytes.Clone(key)}
	clear(key)
	self.do(func() {
		step := self.current().step
		if step == nil || step.kind != SidecarProviderKeyStepKey {
			typed.clear()
			return
		}
		step = step.with(func(step *sidecarProviderKeyStep) { step.workspace = strings.TrimSpace(workspace) })
		if other := sidecarProviderKeyOtherOf(step.provider, typed); other != "" {
			typed.clear()
			self.setStep(step.with(func(step *sidecarProviderKeyStep) {
				step.errorId, step.otherName = SidecarProviderKeyErrorKeyOther, other
			}))
			return
		}
		self.change(func(state *sidecarProviderKeysState) {
			state.typed.clear()
			state.typed = typed
		})
		self.checkTyped(step)
	})
	if self.ctx.Err() != nil {
		// the page closed, and nothing will take it
		typed.clear()
	}
}

// The name of the provider whose keys begin as this one, "" for none: such a key
// is sent nowhere.
func sidecarProviderKeyOtherOf(provider string, typed *sidecarProviderKeyTyped) string {
	key := typed.take()
	defer clear(key)
	begins := func(definition *sidecar.ProviderKeyDefinition) bool {
		return definition != nil && slices.ContainsFunc(definition.KeyPrefixes, func(prefix string) bool {
			return bytes.HasPrefix(bytes.TrimSpace(key), []byte(prefix))
		})
	}
	if begins(sidecar.ProviderKeyDefinitionOf(provider)) {
		return ""
	}
	for _, definition := range sidecar.ProviderKeyDefinitions() {
		if begins(definition) {
			return definition.Name
		}
	}
	return ""
}

// Asks the provider again, with the key that is held.
func (self *SidecarProviderKeysViewController) TryAgain() {
	self.do(func() {
		step := self.current().step
		if step == nil || step.kind != SidecarProviderKeyStepUnreachable {
			return
		}
		if step.saved {
			self.save(step, step.choice())
			return
		}
		self.checkTyped(step)
	})
}

// Whether a key's models and limit stay as they are, so that nothing is asked
// about them.
func (self *sidecarProviderKeyStep) keepsChoices(key *sidecar.ProviderKeyView) bool {
	return self.act == SidecarProviderKeyActReplace && key != nil && 0 < len(key.Models) && key.Address == self.address && self.chosen == nil
}

// The check of a typed key. A key that takes the place of another keeps its
// models and its limit, so it is saved with the same call.
func (self *SidecarProviderKeysViewController) checkTyped(step *sidecarProviderKeyStep) {
	key := self.current().key(step.slug)
	if step.keepsChoices(key) {
		self.save(step.with(func(step *sidecarProviderKeyStep) { step.kind = SidecarProviderKeyStepChecking }), nil)
		return
	}
	checking := step.with(func(step *sidecarProviderKeyStep) {
		step.kind, step.keyAgain, step.unchecked, step.open, step.saved = SidecarProviderKeyStepChecking, false, false, false, false
	})
	self.setStep(checking)
	typed := self.current().typed
	sidecarProviderKeysRun(self, true, func(ctx context.Context) (*sidecar.ProviderKeyCheckView, error) {
		draft := checking.draft(typed)
		defer clear(draft.Key)
		if len(draft.Key) == 0 {
			return nil, errSidecarProviderKeyGone
		}
		return self.source.check(ctx, draft)
	}, func(answer *sidecar.ProviderKeyCheckView, err error) {
		if err != nil {
			self.typedAgain(checking, nil, err)
			return
		}
		if answer.Unanswered != "" || answer.Refused != "" {
			self.typedAgain(checking, &answer.ProviderKeyAnswer, nil)
			return
		}
		listState := SidecarProviderKeyListReady
		if len(answer.Models) == 0 {
			listState = SidecarProviderKeyListNone
		}
		self.showChoices(checking.with(func(step *sidecarProviderKeyStep) {
			step.open = answer.Check == sidecar.ProviderKeyCheckOpen
		}), answer.Models, listState)
	})
}

// Offers the models and the limit, with what was chosen before the key had to be
// typed again.
func (self *SidecarProviderKeysViewController) showChoices(step *sidecarProviderKeyStep, listed []*sidecar.ProviderKeyListed, listState string) {
	next := *step
	next.kind = SidecarProviderKeyStepChoices
	if next.chosen == nil {
		next.limit = sidecar.ProviderKeyLimitView{LimitNanoUsd: self.settings.keys.LimitDefaultNanoUsd}
		if key := self.current().key(next.slug); key != nil {
			next.limit = key.ProviderKeyLimitView
		}
	}
	next.offer(listed, listState)
	self.change(func(state *sidecarProviderKeysState) {
		state.step = &next
		state.modelQuery, state.modelsShown = "", self.settings.ModelPageCount
	})
}

// What the provider's answer to a typed key leads to: its field again, or the
// question whether to save it unchecked.
func (self *SidecarProviderKeysViewController) typedAgain(step *sidecarProviderKeyStep, answer *sidecar.ProviderKeyAnswer, err error) {
	errorId := sidecarProviderKeyErrorOf(err)
	if errors.Is(err, errSidecarProviderKeyGone) {
		self.setStep(step.with(func(step *sidecarProviderKeyStep) {
			step.kind, step.keyAgain = SidecarProviderKeyStepKey, true
		}))
		return
	}
	if answer != nil {
		errorId = sidecarProviderKeyAnswerOf(answer)
		if answer.Unanswered != "" {
			self.change(func(state *sidecarProviderKeysState) {
				state.step = step.with(func(step *sidecarProviderKeyStep) {
					step.kind, step.errorId, step.ProviderText = SidecarProviderKeyStepUnreachable, errorId, answer.ProviderText
				})
			})
			return
		}
	}
	switch errorId {
	case SidecarProviderKeyErrorNotAllowed, SidecarProviderKeyErrorOff, SidecarProviderKeyErrorTooMany:
		// no key would be taken
		self.finish(step, errorId)
		return
	case SidecarProviderKeyErrorOffline, SidecarProviderKeyErrorFailed, SidecarSaveNoKey, SidecarSaveNotConfirmed:
		if step.saved {
			// nothing is wrong with the key: it is still held, to save it again
			self.setStep(step.with(func(step *sidecarProviderKeyStep) {
				step.kind, step.errorId = SidecarProviderKeyStepChoices, errorId
			}))
			return
		}
	}
	self.setStep(step.with(func(step *sidecarProviderKeyStep) {
		step.kind, step.errorId = SidecarProviderKeyStepKey, errorId
		step.needsWorkspace = step.needsWorkspace || errorId == SidecarProviderKeyErrorWorkspace
		if answer != nil {
			step.ProviderText = answer.ProviderText
		}
		if step.provider == sidecar.ProviderKeyCustom && sidecarProviderKeyAddressErrors[errorId] {
			step.kind = SidecarProviderKeyStepAddress
		}
	}))
}

// The typed key had to be let go of before it could be sent.
var errSidecarProviderKeyGone = errors.New("provider key: the typed key is gone")

// The draft of a step, whose key the caller clears.
func (self *sidecarProviderKeyStep) draft(typed *sidecarProviderKeyTyped) *sidecar.ProviderKeyDraft {
	return &sidecar.ProviderKeyDraft{
		Provider: self.provider, Label: self.label, Address: self.address, Workspace: self.workspace, Key: typed.take(), Unchecked: self.unchecked,
	}
}

// Goes on from the open step, by its Revision: the person's yes to a text or a
// question, or what they chose, to be saved.
func (self *SidecarProviderKeysViewController) Proceed(revision string) {
	self.do(func() {
		step := self.current().step
		if step == nil {
			return
		}
		now := step.revision()
		if now == "" {
			return
		}
		if revision != now {
			self.change(func(state *sidecarProviderKeysState) {
				next := *step
				next.changed = true
				state.step = &next
			})
			return
		}
		switch step.kind {
		case SidecarProviderKeyStepTerms:
			self.acceptTerms(step)
		case SidecarProviderKeyStepUnreachable:
			unchecked := step.with(func(step *sidecarProviderKeyStep) { step.unchecked = true })
			switch {
			case step.saved:
				self.save(unchecked, step.choice())
			case unchecked.keepsChoices(self.current().key(step.slug)):
				self.save(unchecked, nil)
			default:
				self.showChoices(unchecked, nil, SidecarProviderKeyListUnread)
			}
		case SidecarProviderKeyStepChoices:
			self.saveChoices(step)
		case SidecarProviderKeyStepWarning:
			self.send(step, func(ctx context.Context) error {
				return self.source.allow(ctx, step.slug, step.harness, step.warning)
			})
		case SidecarProviderKeyStepConfirm:
			key := self.current().key(step.slug)
			self.send(step, func(ctx context.Context) error {
				if err := self.checkStanding(ctx, step); err != nil {
					return err
				}
				return self.source.remove(ctx, step.slug)
			}, func(state *sidecarProviderKeysState) {
				state.removed = key
				if state.openSlug == step.slug {
					state.openSlug = ""
				}
			})
		}
	})
}

func (self *SidecarProviderKeysViewController) acceptTerms(step *sidecarProviderKeyStep) {
	saving := step.with(func(step *sidecarProviderKeyStep) { step.kind = SidecarProviderKeyStepOpening })
	self.setStep(saving)
	sidecarProviderKeysRun(self, true, func(ctx context.Context) (bool, error) {
		return true, self.source.acknowledge(ctx, step.terms)
	}, func(_ bool, err error) {
		if sidecarProviderKeyErrorOf(err) == SidecarProviderKeyErrorChanged {
			// another text stands now: it is shown, and asked for again
			self.openTerms(step)
			return
		}
		if reason := sidecarSaveKeyReason(err); reason != "" {
			self.setStep(step.with(func(step *sidecarProviderKeyStep) { step.errorId = reason }))
			return
		}
		if err != nil {
			self.done(saving, err)
			return
		}
		self.setStep(saving.with(func(step *sidecarProviderKeyStep) { step.kind = SidecarProviderKeyStepKey }))
	})
}

// Whether something that was typed is no amount.
func (self *sidecarProviderKeyStep) amountWrong() bool {
	return self.limitWrong || slices.ContainsFunc(self.chosen, func(chosen sidecarProviderKeyChosen) bool { return chosen.priceWrong })
}

func (self *SidecarProviderKeysViewController) saveChoices(step *sidecarProviderKeyStep) {
	if step.amountWrong() {
		self.setStep(step.with(func(step *sidecarProviderKeyStep) { step.errorId = SidecarProviderKeyErrorAmount }))
		return
	}
	if len(step.chosen) == 0 {
		self.change(func(state *sidecarProviderKeysState) {
			state.step = step.with(func(step *sidecarProviderKeyStep) { step.errorId = SidecarProviderKeyErrorNoModel })
		})
		return
	}
	if step.act != SidecarProviderKeyActChoose {
		self.save(step.with(func(step *sidecarProviderKeyStep) { step.saved = true }), step.choice())
		return
	}
	self.send(step, func(ctx context.Context) error {
		if err := self.checkStanding(ctx, step); err != nil {
			return err
		}
		return self.source.choose(ctx, step.slug, step.choice())
	})
}

// Whether a key is still the one that was shown: another device may have
// replaced or changed it.
func (self *SidecarProviderKeysViewController) checkStanding(ctx context.Context, step *sidecarProviderKeyStep) error {
	keys, err := self.source.keys(ctx)
	if err != nil {
		return err
	}
	if sidecarProviderKeyStanding((&sidecarProviderKeysState{keys: keys}).key(step.slug)) != step.standing {
		return &sidecarProviderKeyError{id: SidecarProviderKeyErrorChanged}
	}
	return nil
}

// Saves the typed key, which the provider is asked about once more, and shows
// its page.
func (self *SidecarProviderKeysViewController) save(step *sidecarProviderKeyStep, choice *sidecar.ProviderKeyChoice) {
	saving := step.with(func(step *sidecarProviderKeyStep) {
		step.sent = true
		if step.kind != SidecarProviderKeyStepChecking {
			step.kind = SidecarProviderKeyStepSaving
		}
	})
	self.setStep(saving)
	typed := self.current().typed
	sidecarProviderKeysRun(self, false, func(ctx context.Context) (*sidecar.ProviderKeyConnected, error) {
		draft := saving.draft(typed)
		defer clear(draft.Key)
		if len(draft.Key) == 0 {
			return nil, errSidecarProviderKeyGone
		}
		draft.Choice = choice
		return self.source.connect(ctx, draft)
	}, func(answer *sidecar.ProviderKeyConnected, err error) {
		if err != nil || answer.Key == nil {
			var refused *sidecar.ProviderKeyAnswer
			if err == nil {
				refused = &answer.ProviderKeyAnswer
			}
			self.typedAgain(saving, refused, err)
			return
		}
		self.finish(saving, "")
		self.change(func(state *sidecarProviderKeysState) {
			state.openSlug = answer.Key.Slug
			// shown at once, before the keys are read again
			keys := &sidecarProviderKeys{keys: []*sidecar.ProviderKeyView{}}
			if state.keys != nil {
				keys.deviceNames = state.keys.deviceNames
				for _, key := range state.keys.keys {
					if key.Slug != answer.Key.Slug {
						keys.keys = append(keys.keys, key)
					}
				}
			}
			keys.keys = append(keys.keys, answer.Key)
			state.keys = keys
		})
		self.usageReader.ask(false)
	})
}

// Leaves the open step, and lets go of the typed key. An act that was sent runs
// to its answer.
func (self *SidecarProviderKeysViewController) Cancel() {
	self.do(func() {
		step := self.current().step
		if step == nil || step.sent || step.kind == SidecarProviderKeyStepSaving {
			return
		}
		self.endAct()
		self.setStep(nil)
	})
}

// Ends the check or the read that runs, and drops its answer.
func (self *SidecarProviderKeysViewController) endAct() {
	if self.end == nil {
		return
	}
	self.end()
	self.end = nil
	self.attempt += 1
	// what was being read has no answer now
	self.change(func(state *sidecarProviderKeysState) {
		switch step := state.step; {
		case step == nil:
		case step.kind == SidecarProviderKeyStepOpening, step.kind == SidecarProviderKeyStepChecking && step.act == SidecarProviderKeyActCheck:
			state.step = nil
		case step.listState == SidecarProviderKeyListLoading:
			next := *step
			next.listState = SidecarProviderKeyListUnread
			state.step = &next
		}
	})
}

// Runs act, then answered on the goroutine unless the step was left meanwhile.
// ends is whether Cancel and a hidden screen end it: an act that may have changed
// something runs to its answer.
func sidecarProviderKeysRun[T any](self *SidecarProviderKeysViewController, ends bool, act func(ctx context.Context) (T, error), answered func(answer T, err error)) {
	if self.end != nil {
		// what nobody waits for any more keeps nothing waiting
		self.end()
	}
	self.attempt += 1
	attempt := self.attempt
	endCtx, end := context.WithCancel(context.Background())
	self.end = nil
	if ends {
		self.end = end
	}
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (T, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		defer context.AfterFunc(endCtx, cancel)()
		return act(ctx)
	}, func(answer T, err error) {
		end()
		if attempt != self.attempt {
			return
		}
		self.end = nil
		answered(answer, err)
	})
}

// Sends an act, shown as on its way, then reads what it made. did sets what the
// act means for the state, once it is done.
func (self *SidecarProviderKeysViewController) send(step *sidecarProviderKeyStep, act func(ctx context.Context) error, did ...func(state *sidecarProviderKeysState)) {
	saving := step.with(func(step *sidecarProviderKeyStep) { step.kind = SidecarProviderKeyStepSaving })
	self.setStep(saving)
	sidecarProviderKeysRun(self, false, func(ctx context.Context) (bool, error) {
		return true, act(ctx)
	}, func(_ bool, err error) {
		if err == nil {
			self.finish(saving, "")
			for _, did := range did {
				self.change(did)
			}
			return
		}
		self.done(saving, err)
	})
}

// Ends a step with what its act came to.
func (self *SidecarProviderKeysViewController) done(step *sidecarProviderKeyStep, err error) {
	self.finish(step, sidecarProviderKeyErrorOf(err))
}

func (self *SidecarProviderKeysViewController) finish(step *sidecarProviderKeyStep, errorId string) {
	self.setStep(nil)
	if errorId != "" {
		self.change(func(state *sidecarProviderKeysState) {
			state.failed(step.act, step.slug, errorId)
		})
	}
	// a read from before the act would tell what stood then
	self.reader.drop()
	self.reader.ask(false)
}

// -- the choices

func (self *SidecarProviderKeysViewController) choose(change func(step *sidecarProviderKeyStep)) {
	self.do(func() {
		step := self.current().step
		if step == nil || step.kind != SidecarProviderKeyStepChoices {
			return
		}
		self.change(func(state *sidecarProviderKeysState) {
			state.step = step.with(func(step *sidecarProviderKeyStep) {
				step.chosen = slices.Clone(step.chosen)
				change(step)
				if step.errorId == "" && step.amountWrong() {
					step.errorId = SidecarProviderKeyErrorAmount
				}
			})
		})
	})
}

// Shows the models that hold every word of query.
func (self *SidecarProviderKeysViewController) SetModelQuery(query string) {
	self.do(func() {
		self.change(func(state *sidecarProviderKeysState) {
			state.modelQuery, state.modelsShown = query, self.settings.ModelPageCount
		})
	})
}

// Shows more of a long list.
func (self *SidecarProviderKeysViewController) MoreModels() {
	self.do(func() {
		self.change(func(state *sidecarProviderKeysState) {
			if state.step != nil && state.modelsShown < len(state.step.models) {
				state.modelsShown += self.settings.ModelPageCount
			}
		})
	})
}

// Takes a model of the list, or leaves it out.
func (self *SidecarProviderKeysViewController) SetModel(id string, on bool) {
	self.choose(func(step *sidecarProviderKeyStep) {
		model, i := step.model(id), step.chosenIndex(id)
		switch {
		case model == nil || on == (0 <= i):
		case !on:
			step.chosen = slices.Delete(step.chosen, i, i+1)
		case model.Fit == sidecar.ProviderKeyFitNo:
		case self.settings.keys.ModelMaxCount <= len(step.chosen):
			step.errorId = SidecarProviderKeyErrorManyModels
		default:
			step.chosen = append(step.chosen, sidecarProviderKeyChosen{id: id})
		}
	})
}

// Takes a model by the name its provider gives it, for one that lists none.
func (self *SidecarProviderKeysViewController) AddModel(id string) {
	self.choose(func(step *sidecarProviderKeyStep) {
		id := strings.TrimSpace(id)
		switch {
		case id == "" || self.settings.keys.ModelIdMaxByteCount < len(id) || strings.ContainsFunc(id, func(r rune) bool { return r <= ' ' || '~' < r }):
			step.errorId = SidecarProviderKeyErrorModelName
			return
		case 0 <= step.chosenIndex(id):
			return
		case self.settings.keys.ModelMaxCount <= len(step.chosen):
			step.errorId = SidecarProviderKeyErrorManyModels
			return
		}
		model := step.model(id)
		if model == nil {
			step.models = append([]*sidecar.ProviderKeyListed{{Id: id, Fit: sidecar.ProviderKeyFitUnknown}}, step.models...)
		} else if model.Fit == sidecar.ProviderKeyFitNo {
			step.errorId = SidecarProviderKeyErrorModelName
			return
		}
		step.chosen = append(step.chosen, sidecarProviderKeyChosen{id: id})
	})
}

// Sets what a chosen model costs, in USD for a million tokens in and out, as the
// person types it, such as 4 and 0.025. 0 is a price.
func (self *SidecarProviderKeysViewController) SetModelPrice(id string, input string, output string) {
	self.choose(func(step *sidecarProviderKeyStep) {
		i := step.chosenIndex(id)
		if i < 0 {
			return
		}
		inputNanoUsd, inputErr := sidecar.ParseProviderKeyUsd(input)
		outputNanoUsd, outputErr := sidecar.ParseProviderKeyUsd(output)
		if inputErr != nil || outputErr != nil {
			step.chosen[i].priceWrong = true
			return
		}
		step.chosen[i].priceWrong = false
		step.chosen[i].price = &sidecar.ProviderKeyPriceEntered{InputNanoUsdPerMillion: inputNanoUsd, OutputNanoUsdPerMillion: outputNanoUsd}
	})
}

// Sets how many tokens a chosen model takes, where its provider does not say.
func (self *SidecarProviderKeysViewController) SetModelWindow(id string, tokenCount int64) {
	self.choose(func(step *sidecarProviderKeyStep) {
		if i := step.chosenIndex(id); 0 <= i && 0 < tokenCount {
			step.chosen[i].window = tokenCount
		}
	})
}

// Sets the month's limit in USD, as the person types it, such as 20 or 4.50. One
// that is not an amount above 0 leaves the last one, and nothing is saved until
// it is one, so that no other limit counts than the one that the field shows.
// Whatever the text, it ends an earlier choice of no limit.
func (self *SidecarProviderKeysViewController) SetLimit(amount string) {
	self.choose(func(step *sidecarProviderKeyStep) {
		nanoUsd, ok := parseSidecarUsd(amount)
		if !ok {
			step.limitWrong = true
			if step.limit.NoLimit {
				step.limit = sidecar.ProviderKeyLimitView{}
			}
			return
		}
		step.limitWrong = false
		step.limit = sidecar.ProviderKeyLimitView{LimitNanoUsd: nanoUsd}
	})
}

// Sets no limit, by the person's choice.
func (self *SidecarProviderKeysViewController) SetNoLimit() {
	self.choose(func(step *sidecarProviderKeyStep) {
		step.limitWrong = false
		step.limit = sidecar.ProviderKeyLimitView{NoLimit: true}
	})
}

// -- what the core's answers tell

var sidecarProviderKeyAddressErrors = map[string]bool{
	SidecarProviderKeyErrorAddressHttps: true, SidecarProviderKeyErrorAddressForm: true, SidecarProviderKeyErrorAddressName: true,
	SidecarProviderKeyErrorAddressLocal: true, SidecarProviderKeyErrorAddressOwn: true, SidecarProviderKeyErrorAddressListed: true,
	SidecarProviderKeyErrorAddressPort: true, SidecarProviderKeyErrorAddressPrivate: true,
}

// What the provider's answer tells, "" where it took the key.
func sidecarProviderKeyAnswerOf(answer *sidecar.ProviderKeyAnswer) string {
	switch {
	case answer.Refused == "" && answer.Unanswered == "":
		return ""
	case answer.Fault != "":
		return string(answer.Fault)
	case answer.Unanswered != "":
		return SidecarProviderKeyErrorUnreachable
	}
	return SidecarProviderKeyErrorRefused
}

// What an error of an act tells, "" for none.
func sidecarProviderKeyErrorOf(err error) string {
	var keyError *sidecarProviderKeyError
	switch {
	case err == nil, errors.Is(err, errSidecarViewLeft), errors.Is(err, context.Canceled):
		return ""
	case errors.As(err, &keyError):
		return keyError.id
	case sidecarIsOffline(err):
		return SidecarProviderKeyErrorOffline
	case sidecarSaveKeyReason(err) != "":
		return sidecarSaveKeyReason(err)
	}
	return SidecarProviderKeyErrorFailed
}
