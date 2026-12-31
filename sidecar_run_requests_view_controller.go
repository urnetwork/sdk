//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_requests_view_controller.go -- what a run waits for the person to answer beside an approval and a
// question: a tool's dialog, the harness's own choices, such as after a failed call or at a plan's limit (DESIGN-UI.md's
// T1 and T23), and a disclosure to read first.
//
// Nothing runs and nothing is charged until the person answers. An answer is one the request offers, and it is sent
// once: when it was taken the request is gone here, whatever is still told of it. A disclosure is acknowledged only as
// the text that was shown, by its version, revision and language.
//
// The harness's own questions have a purpose and its facts, so that an app asks them in the person's words. Without a
// purpose the title, the message and the options are a tool's or a model's: they are shown as such, never as the app's.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// There is a disclosure for each service that shows what it was given, a handful. More are not asked for.
const sidecarRunDisclosureMaxCount = 64

// How a request is answered (SidecarRunRequest.Kind). Keep these untyped so gomobile exports them on every app platform.
const (
	// one of Options, with Choose
	SidecarRunRequestSelect = "select"
	// yes or no, with Confirm
	SidecarRunRequestConfirm = "confirm"
	// a text, with SetText and SendText
	SidecarRunRequestInput = "input"
	// Acknowledge
	SidecarRunRequestDisclosure = "disclosure"
	// the page of the privacy tiers (SidecarModelTiersViewController), whose accepting ends it by itself, here or on
	// another device. It waits also while nobody watches the run. Cancel is Not now
	SidecarRunRequestModelTiers = "model_tiers"
	// the person connects Connect on the page of the connections, and their sign-in answers it. Cancel declines it
	SidecarRunRequestConnect = "connect"
)

// What a request of the harness's own is about (SidecarRunRequest.Purpose).
const (
	// a tool's, a program's or a model's request
	SidecarRunPurposeNone = ""
	// a call to Model failed, for Code and Reason
	SidecarRunPurposeModelFailure = "model_failure"
	SidecarRunPurposeModel        = "model"
	// another provider of Model, and whether Provider is for this once or always
	SidecarRunPurposeProvider      = "provider"
	SidecarRunPurposeProviderScope = "provider_scope"
	// Plan is at its limit: until ResetMillis, or its company didn't say until when
	SidecarRunPurposePlanLimit = "plan_limit"
	// a paid model after that. Each option has its price
	SidecarRunPurposePaidModel = "paid_model"
	// the person's own provider key that Model is on can't be used, for Code and Reason: it reached a limit, or it
	// doesn't work any more. "retry" goes on once the limit is raised or the key is replaced, on ProviderKey's page
	SidecarRunPurposeProviderKey = "provider_key"
	// the plan of a run that shows it first, and how it is to change
	SidecarRunPurposePlanReview = "plan_review"
	SidecarRunPurposePlanSteer  = "plan_steer"
	// the models wait until the person confirms Settings, since a removed device wrote them last
	SidecarRunPurposeSettings = "settings_to_confirm"
	// what the run made did not pass its review, which Review holds (T70)
	SidecarRunPurposeDeliveryReview = "delivery_review"
)

// Why a provider key stopped a run (SidecarRunRequest.ProviderKeyStop).
const (
	// the monthly limit that the person set on it is used up
	SidecarRunKeyStopLimit = "limit"
	// its limit or its credit at the provider is
	SidecarRunKeyStopProviderLimit = "provider_limit"
	// the provider refused it
	SidecarRunKeyStopRefused = "refused"
)

// What an option of a request with a purpose does (SidecarRunRequestOption.Choice).
const (
	// the option's own text says it: a model's name, or a tool's words
	SidecarRunChoiceNone            = ""
	SidecarRunChoiceRetry           = "retry"
	SidecarRunChoiceAnotherProvider = "another_provider"
	SidecarRunChoiceAnotherModel    = "another_model"
	SidecarRunChoiceLocalModel      = "local_model"
	SidecarRunChoiceAddCredit       = "add_credit"
	SidecarRunChoiceRaiseBudget     = "raise_budget"
	SidecarRunChoiceWaitForReset    = "wait_for_reset"
	SidecarRunChoicePaidModel       = "paid_model"
	SidecarRunChoiceOnce            = "once"
	SidecarRunChoiceAlways          = "always"
	SidecarRunChoiceGo              = "go"
	SidecarRunChoiceSteer           = "steer"
	SidecarRunChoiceStop            = "stop"
	// keeps Settings as they are shown, and the run goes on
	SidecarRunChoiceConfirmSettings = "confirm_settings"
	// delivers what did not pass its review
	SidecarRunChoiceSendAnyway = "send_anyway"
)

// Why an answer was not taken (SidecarRunRequest.FailedReason), beside SidecarSaveNoKey and
// SidecarSaveNotConfirmed.
const (
	SidecarRunRequestFailed  = "failed"
	SidecarRunRequestOffline = "offline"
	// the disclosure is another text now, which is shown
	SidecarRunRequestChanged = "changed"
)

// One option of a select.
type SidecarRunRequestOption struct {
	// what Choose takes. Never shown: see Label
	Option string `json:"option"`
	// the words to show where Choice is ""
	Label string `json:"label"`
	// a SidecarRunChoice* value
	Choice string `json:"choice"`
	// of a paid model with its shown name, for a million tokens of each kind. HasPrice says there is one, a price of nothing included
	HasPrice                     bool   `json:"has_price"`
	Model                        string `json:"model"`
	ModelName                    string `json:"model_name"`
	InputNanoUsdPerMillion       int64  `json:"input_nano_usd_per_million"`
	CachedInputNanoUsdPerMillion int64  `json:"cached_input_nano_usd_per_million"`
	OutputNanoUsdPerMillion      int64  `json:"output_nano_usd_per_million"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
}

type SidecarRunRequestOptionList struct {
	exportedList[*SidecarRunRequestOption]
}

func NewSidecarRunRequestOptionList() *SidecarRunRequestOptionList {
	return &SidecarRunRequestOptionList{
		exportedList: *newExportedList[*SidecarRunRequestOption](),
	}
}

// One request.
type SidecarRunRequest struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarRunRequest* kind and a SidecarRunPurpose* value
	Kind    string `json:"kind"`
	Purpose string `json:"purpose"`
	// Title, Message and the options come from a tool, a program or a model
	Untrusted bool   `json:"untrusted"`
	Title     string `json:"title"`
	Message   string `json:"message"`

	Options     *SidecarRunRequestOptionList `json:"options"`
	Placeholder string                       `json:"placeholder"`
	// of a connect request, the service it asks for; nil for another, and where it can't be read
	Connect *SidecarRunRequestService `json:"connect"`
	// what the person has typed
	Text string `json:"text"`

	// of a purpose, those it has: the model and the provider, why a call failed, and who can add credit where the
	// person cannot
	Model     string `json:"model"`
	ModelName string `json:"model_name"`
	Provider  string `json:"provider"`
	Code      string `json:"code"`
	Reason    string `json:"reason"`
	Buyer     string `json:"buyer"`
	// the failed call may have been charged, and trying again may cost a second time: say so beside the answers
	MaybeCharged bool `json:"maybe_charged"`
	// the provider key that Model is on, as SidecarProviderKeysViewController's OpenKey takes it
	ProviderKey string `json:"provider_key"`
	// whose key it is, as a name: the company's, or the person's own for an address
	ProviderKeyName string `json:"provider_key_name"`
	// why it can't be used, "" for no question of a key
	ProviderKeyStop string `json:"provider_key_stop"`
	// what the key's provider said: its words, shown as such and never kept
	ProviderText string `json:"provider_text"`
	// the plan at its limit, and when that ends, 0 where the company did not say. A key's limit ends then too
	Plan        string `json:"plan"`
	ResetMillis int64  `json:"reset_millis"`
	// when waiting for the plan asks its company again, and the company's page of what is left, "" for none
	RetryMillis int64  `json:"retry_millis"`
	UsageUrl    string `json:"usage_url"`
	// the company of that plan as a name, "" for no plan's question
	PlanCompany string `json:"plan_company"`
	// the person can say to always wait for this plan, and whether they do
	CanAlwaysWait    bool `json:"can_always_wait"`
	AlwaysWait       bool `json:"always_wait"`
	AlwaysWaitFailed bool `json:"always_wait_failed"`
	// the revision of the plan to review
	PlanRevision int64 `json:"plan_revision"`
	// of a delivery review: the verdict, its reasons and what would be sent, all in the reviewer's and the agent's words.
	// nil where it can only be told as Message, which then has the whole of it
	Review *SidecarDeliveryReview `json:"review"`

	// what SidecarRunChoiceConfirmSettings keeps, each as it holds until then
	Settings *SidecarSettingToConfirmList `json:"settings"`

	// nil until it is read, which DisclosureRead tells of. Whole, never cut
	Disclosure     *SidecarDisclosureText `json:"disclosure"`
	DisclosureRead *SidecarReadState      `json:"disclosure_read"`

	// an answer can be sent
	CanAnswer bool `json:"can_answer"`
	CanCancel bool `json:"can_cancel"`
	// it is on its way
	Sending      bool   `json:"sending"`
	FailedReason string `json:"failed_reason"`
}

type SidecarRunRequestList struct {
	exportedList[*SidecarRunRequest]
}

func NewSidecarRunRequestList() *SidecarRunRequestList {
	return &SidecarRunRequestList{
		exportedList: *newExportedList[*SidecarRunRequest](),
	}
}

// What the run waits for. Immutable. Version rises with every change.
type SidecarRunRequestsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	AgentId string            `json:"agent_id"`
	// the first asked first
	Requests *SidecarRunRequestList `json:"requests"`
	// the disclosures that the transcript names, as far as they are read (ReadDisclosure): what a web search shows
	// beside its results
	Disclosures *SidecarRunDisclosureList `json:"disclosures"`
}

type SidecarRunDisclosureList struct {
	exportedList[*SidecarDisclosureText]
}

func NewSidecarRunDisclosureList() *SidecarRunDisclosureList {
	return &SidecarRunDisclosureList{
		exportedList: *newExportedList[*SidecarDisclosureText](),
	}
}

type SidecarRunRequestsListener interface {
	RunRequestsChanged()
}

// A request as it was asked. Immutable.
type sidecarRunRequestAsked struct {
	id      string
	kind    string
	purpose string
	title   string
	message string
	options []*SidecarRunRequestOption
	// what an empty text shows
	placeholder string
	connect     *SidecarRunRequestService

	model        string
	provider     string
	code         string
	reason       string
	buyer        string
	maybeCharged bool
	providerKey  string
	plan         string
	resetMillis  int64
	retryMillis  int64
	usageUrl     string
	planRevision int64
	review       *SidecarDeliveryReview
	// the settings to confirm, and the removed device
	settings       []*sidecar.MemberHarnessConfigUnconfirmed
	settingsDevice *sidecar.Id
	// exported, since a printed value hides a provider's words in no other field
	ProviderText sidecar.ProviderWords

	disclosureId      string
	disclosureVersion int64
}

func (self *sidecarRunRequestAsked) providerKeyName() string {
	if self.providerKey == "" {
		return ""
	}
	return sidecarModelProviderNameOf(self.providerKey)
}

func (self *sidecarRunRequestAsked) providerKeyStop() string {
	switch {
	case self.purpose != SidecarRunPurposeProviderKey:
		return ""
	case self.code != string(sidecar.InferErrorKeyLimit):
		return SidecarRunKeyStopRefused
	case self.reason == sidecar.InferKeyLimitReasonProvider:
		return SidecarRunKeyStopProviderLimit
	default:
		return SidecarRunKeyStopLimit
	}
}

// The person's answer: exactly one of the four.
type sidecarRunRequestAnswer struct {
	option    *string
	confirmed *bool
	text      *string
	canceled  bool
	// canceled, of a connect request, which the harness's own dialogs know nothing of
	declinesConnection bool
	// what option says is confirmed, and is saved before the run is told so
	settings []*sidecar.MemberHarnessConfigUnconfirmed
}

// What the agent's run waits for now. waiting is nil where the source knows only what it was told since, and then what
// was told stands.
type sidecarRunRequestsRead struct {
	runId   string
	waiting []*sidecarRunRequestAsked
}

// What a source tells as it happens. Any goroutine may call them.
type sidecarRunRequestsWatch struct {
	asked func(request *sidecarRunRequestAsked)
	// it was answered, here or elsewhere, or waits no more
	closed func(id string)
	// the run may be another one, or something was missed
	changed func()
}

// The disclosure is not the text that was shown any more.
var errSidecarRunRequestChanged = errors.New("the disclosure changed since it was shown")

// Where the requests are.
type sidecarRunRequestsSource interface {
	read(ctx context.Context, agentId string) (*sidecarRunRequestsRead, error)
	watch(agentId string, watch *sidecarRunRequestsWatch) Sub
	answer(ctx context.Context, id string, answer *sidecarRunRequestAnswer) error
	disclosure(ctx context.Context, id string) (*SidecarDisclosureText, error)
	acknowledge(ctx context.Context, shown *SidecarDisclosureText) error
	// the plans that can always be waited for, by their ids, with whether they are
	alwaysWaits(ctx context.Context) (map[string]bool, error)
	setAlwaysWait(ctx context.Context, plan string, wait bool) error
	// the names of the member's devices by their ids, none where they can't be read
	deviceNames(ctx context.Context) map[string]string
}

// A request and where its answer stands. Immutable: a change is another value.
type sidecarRunRequestEntry struct {
	request        *sidecarRunRequestAsked
	version        int64
	text           string
	sending        bool
	failedReason   string
	disclosure     *SidecarDisclosureText
	disclosureRead sidecarRead
}

type sidecarRunRequestsState struct {
	read    sidecarRead
	agentId string
	runId   string
	entries []*sidecarRunRequestEntry

	alwaysWaits map[string]bool
	// the plan whose standing answer is on its way, and what it is to be, and the last one that could not be set
	waitPlan       string
	waitNext       bool
	waitFailedPlan string

	// the disclosures asked for by their ids, nil for one that is not read
	named map[string]*SidecarDisclosureText
	// the names of the member's devices, nil until a request needs one
	deviceNames map[string]string
}

func (self *sidecarRunRequestsState) entry(id string) *sidecarRunRequestEntry {
	for _, entry := range self.entries {
		if entry.request.id == id {
			return entry
		}
	}
	return nil
}

// The requests' controller. Safe for concurrent use.
type SidecarRunRequestsViewController struct {
	*sidecarView[sidecarRunRequestsState]
	source sidecarRunRequestsSource

	// the rest is the view's goroutine's
	started         bool
	agentGeneration uint64
	watch           Sub
	news            sidecarViewPace
	reads           sidecarReader[sidecarRunRequestsState, *sidecarRunRequestsRead]
	disclosures     sidecarViewAsks
	names           sidecarViewAsks
	devices         sidecarViewAsks
	waits           sidecarViewAsks
	sends           sidecarViewSends
	// those answered or closed, which an older read may still hold
	closed map[string]bool
}

// What the run of an agent of this device waits for, SetAgent's. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenRunRequestsViewController(api *Api) *SidecarRunRequestsViewController {
	return newSidecarRunRequestsViewController(self.ctx, newSidecarRunRequestsSource(self), newSidecarViewMember(self, api), defaultSidecarViewSettings())
}

func newSidecarRunRequestsViewController(
	ownerCtx context.Context,
	source sidecarRunRequestsSource,
	member sidecarViewMember,
	settings *sidecarViewSettings,
) *SidecarRunRequestsViewController {
	self := &SidecarRunRequestsViewController{
		source: source,
		closed: map[string]bool{},
	}
	opening := sidecarRunRequestsState{read: sidecarRead{answered: true, empty: true}}
	self.sidecarView = newSidecarView(ownerCtx, settings, opening, sidecarViewHooks[sidecarRunRequestsState]{
		member: member,
		left: func(state *sidecarRunRequestsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			self.started = true
			self.follow()
		},
		stop: func() {
			if self.started {
				self.started = false
				self.unfollow()
			}
		},
		forget: func(state *sidecarRunRequestsState) {
			// what an agent asks for can be a key or a code: it does not outlast the screen
			state.entries = slices.Clone(state.entries)
			for i, entry := range state.entries {
				if entry.text != "" {
					next := *entry
					next.text = ""
					next.version += 1
					state.entries[i] = &next
				}
			}
		},
	})
	self.reads = sidecarReader[sidecarRunRequestsState, *sidecarRunRequestsRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarRunRequestsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarRunRequestsRead, error) {
			return self.source.read(ctx, self.current().agentId)
		},
		set: func(state *sidecarRunRequestsState, read *sidecarRunRequestsRead) bool {
			state.entries = self.merged(state, read)
			state.runId = read.runId
			return len(state.entries) == 0
		},
		done: func(err error) {
			self.change(func(state *sidecarRunRequestsState) {
				if state.read.hidden != "" {
					state.entries = nil
				}
			})
			if err == nil {
				self.readFacts(true)
			}
		},
	}
	return self
}

func (self *SidecarRunRequestsViewController) AddListener(listener SidecarRunRequestsListener) Sub {
	return self.listen(listener.RunRequestsChanged)
}

// All that is shown. The requests are few and small, so they cross whole.
func (self *SidecarRunRequestsViewController) GetSnapshot() *SidecarRunRequestsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarRunRequestsSnapshot{
		Version:  version,
		Read:     state.read.snapshot(),
		AgentId:  state.agentId,
		Requests: NewSidecarRunRequestList(),

		Disclosures: NewSidecarRunDisclosureList(),
	}
	for _, entry := range state.entries {
		snapshot.Requests.Add(state.shown(entry))
	}
	for _, id := range slices.Sorted(maps.Keys(state.named)) {
		if text := state.named[id]; text != nil {
			snapshot.Disclosures.Add(text)
		}
	}
	return snapshot
}

func (self *sidecarRunRequestsState) shown(entry *sidecarRunRequestEntry) *SidecarRunRequest {
	request := entry.request
	shown := &SidecarRunRequest{
		Key:          request.id,
		Version:      entry.version,
		Kind:         request.kind,
		Purpose:      request.purpose,
		Untrusted:    request.purpose == SidecarRunPurposeNone || request.purpose == SidecarRunPurposeDeliveryReview,
		Title:        request.title,
		Message:      request.message,
		Options:      NewSidecarRunRequestOptionList(),
		Placeholder:  request.placeholder,
		Text:         entry.text,
		Model:        request.model,
		ModelName:    sidecarModelShownName(nil, request.model),
		Provider:     request.provider,
		Code:         request.code,
		Reason:       request.reason,
		Buyer:        request.buyer,
		MaybeCharged: request.maybeCharged,
		ProviderText: sidecarShownText(request.ProviderText.Shown()),
		Plan:         request.plan,
		ResetMillis:  request.resetMillis,
		RetryMillis:  request.retryMillis,
		UsageUrl:     request.usageUrl,
		PlanCompany:  sidecarPersonalPlanCompany(request.plan),
		PlanRevision: request.planRevision,
		Review:       request.review,
		Connect:      request.connect,
		Settings:     NewSidecarSettingToConfirmList(),
		// a review has Stop
		CanCancel:    !entry.sending && request.purpose != SidecarRunPurposeDeliveryReview,
		Sending:      entry.sending,
		FailedReason: entry.failedReason,
	}
	shown.ProviderKey, shown.ProviderKeyName, shown.ProviderKeyStop = request.providerKey, sidecarShownText(request.providerKeyName()), request.providerKeyStop()

	shown.Options.addAll(request.options...)
	for _, setting := range request.settings {
		if setting != nil {
			shown.Settings.Add(newSidecarSettingToConfirm(setting, request.settingsDevice, self.deviceNames))
		}
	}
	switch request.kind {
	case SidecarRunRequestConnect, SidecarRunRequestModelTiers:
	case SidecarRunRequestDisclosure:
		shown.Disclosure = entry.disclosure
		shown.DisclosureRead = entry.disclosureRead.snapshot()
		shown.CanAnswer = !entry.sending && entry.disclosure != nil
	case SidecarRunRequestInput:
		shown.CanAnswer = !entry.sending && strings.TrimSpace(entry.text) != ""
	default:
		shown.CanAnswer = !entry.sending
	}
	if request.purpose == SidecarRunPurposePlanLimit {
		shown.AlwaysWait, shown.CanAlwaysWait = self.alwaysWaits[request.plan]
		if self.waitPlan == request.plan {
			shown.AlwaysWait = self.waitNext
			shown.CanAlwaysWait = false
		}
		shown.AlwaysWaitFailed = self.waitFailedPlan == request.plan
	}
	return shown
}

// Shows what the agent's run waits for, "" for no agent.
func (self *SidecarRunRequestsViewController) SetAgent(agentId string) {
	agentId = idTextOf(agentId)
	self.do(func() {
		if self.current().agentId == agentId {
			return
		}
		self.unfollow()
		self.agentGeneration += 1
		self.reads.answeredAt = time.Time{}
		clear(self.closed)
		self.change(func(state *sidecarRunRequestsState) {
			*state = sidecarRunRequestsState{agentId: agentId, alwaysWaits: state.alwaysWaits, named: state.named, deviceNames: state.deviceNames}
			if agentId == "" {
				state.read.answer(true)
			}
		})
		if self.started {
			self.follow()
		}
	})
}

// Reads the requests again, and the disclosures that could not be read, for the person's Retry.
func (self *SidecarRunRequestsViewController) Retry() {
	self.do(func() {
		if self.current().agentId == "" {
			return
		}
		self.reads.ask(true)
	})
}

// Answers a select with one of its options.
func (self *SidecarRunRequestsViewController) Choose(key string, option string) {
	self.answer(key, SidecarRunRequestSelect, func(entry *sidecarRunRequestEntry) *sidecarRunRequestAnswer {
		isOffered := slices.ContainsFunc(entry.request.options, func(offered *SidecarRunRequestOption) bool { return offered.Option == option })
		if !isOffered {
			return nil
		}
		answer := &sidecarRunRequestAnswer{option: &option}
		if entry.request.purpose == SidecarRunPurposeSettings && option == sidecar.HarnessSettingsConfirmed {
			answer.settings = entry.request.settings
		}
		return answer
	})
}

// Answers a confirm.
func (self *SidecarRunRequestsViewController) Confirm(key string, confirmed bool) {
	self.answer(key, SidecarRunRequestConfirm, func(entry *sidecarRunRequestEntry) *sidecarRunRequestAnswer {
		return &sidecarRunRequestAnswer{confirmed: &confirmed}
	})
}

// Keeps what the person types for an input.
func (self *SidecarRunRequestsViewController) SetText(key string, text string) {
	self.do(func() {
		entry := self.current().entry(key)
		if entry == nil || entry.sending || entry.request.kind != SidecarRunRequestInput || entry.text == text {
			return
		}
		self.setEntry(key, func(entry *sidecarRunRequestEntry) { entry.text = text })
	})
}

// Answers an input with its text.
func (self *SidecarRunRequestsViewController) SendText(key string) {
	self.answer(key, SidecarRunRequestInput, func(entry *sidecarRunRequestEntry) *sidecarRunRequestAnswer {
		if strings.TrimSpace(entry.text) == "" {
			return nil
		}
		return &sidecarRunRequestAnswer{text: &entry.text}
	})
}

// Declines a request: Cancel, and for a disclosure Not now.
func (self *SidecarRunRequestsViewController) Cancel(key string) {
	self.answer(key, "", func(entry *sidecarRunRequestEntry) *sidecarRunRequestAnswer {
		return &sidecarRunRequestAnswer{canceled: true, declinesConnection: entry.request.kind == SidecarRunRequestConnect}
	})
}

// Acknowledges the disclosure as it was shown: the version, revision and language of its text.
func (self *SidecarRunRequestsViewController) Acknowledge(key string, textVersion int64, textRevision int64, locale string) {
	self.do(func() {
		entry := self.current().entry(key)
		if entry == nil || entry.sending || entry.disclosure == nil {
			return
		}
		shown := entry.disclosure
		if shown.TextVersion != textVersion || shown.TextRevision != textRevision || shown.Locale != locale {
			self.setEntry(key, func(entry *sidecarRunRequestEntry) { entry.failedReason = SidecarRunRequestChanged })
			return
		}
		self.send(key, func(ctx context.Context) error { return self.source.acknowledge(ctx, shown) })
	})
}

// Has a plan always wait for its reset, or ask at each limit. It does not answer the request.
func (self *SidecarRunRequestsViewController) SetAlwaysWait(plan string, wait bool) {
	self.do(func() {
		state := self.current()
		if was, ok := state.alwaysWaits[plan]; !ok || was == wait || state.waitPlan != "" {
			return
		}
		self.waits.drop()
		self.change(func(state *sidecarRunRequestsState) {
			state.waitPlan = plan
			state.waitNext = wait
			state.waitFailedPlan = ""
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return true, self.source.setAlwaysWait(ctx, plan, wait)
		}, func(_ bool, err error) {
			self.change(func(state *sidecarRunRequestsState) {
				state.waitPlan = ""
				if err != nil {
					state.waitFailedPlan = plan
					return
				}
				waits := map[string]bool{}
				for plan, wait := range state.alwaysWaits {
					waits[plan] = wait
				}
				waits[plan] = wait
				state.alwaysWaits = waits
			})
		})
	})
}

// Sends the answer to a request of kind, "" for any, once. answerOf gives nil for one that cannot be sent.
func (self *SidecarRunRequestsViewController) answer(key string, kind string, answerOf func(entry *sidecarRunRequestEntry) *sidecarRunRequestAnswer) {
	self.do(func() {
		entry := self.current().entry(key)
		if entry == nil || entry.sending || kind != "" && entry.request.kind != kind {
			return
		}
		if answer := answerOf(entry); answer != nil {
			self.send(key, func(ctx context.Context) error { return self.source.answer(ctx, key, answer) })
		}
	})
}

func (self *SidecarRunRequestsViewController) send(key string, write func(ctx context.Context) error) {
	self.setEntry(key, func(entry *sidecarRunRequestEntry) {
		entry.sending = true
		entry.failedReason = ""
	})
	agentGeneration := self.agentGeneration
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, write(ctx)
	}, func(_ bool, err error) {
		if agentGeneration != self.agentGeneration {
			return
		}
		if err == nil {
			self.close(key)
			return
		}
		self.setEntry(key, func(entry *sidecarRunRequestEntry) {
			entry.sending = false
			switch {
			case errors.Is(err, errSidecarRunRequestChanged):
				entry.failedReason = SidecarRunRequestChanged
				entry.disclosure = nil
				entry.disclosureRead = sidecarRead{}
			case sidecarIsOffline(err):
				entry.failedReason = SidecarRunRequestOffline
			case sidecarSaveKeyReason(err) != "":
				// a disclosure accepted here, which nothing was saved of
				entry.failedReason = sidecarSaveKeyReason(err)
			default:
				entry.failedReason = SidecarRunRequestFailed
			}
		})
		if self.started {
			// it may wait no more
			self.reads.ask(false)
		}
	})
}

// Changes the entry of key, if there is one.
func (self *SidecarRunRequestsViewController) setEntry(key string, change func(entry *sidecarRunRequestEntry)) {
	self.change(func(state *sidecarRunRequestsState) {
		i := slices.IndexFunc(state.entries, func(entry *sidecarRunRequestEntry) bool { return entry.request.id == key })
		if i < 0 {
			return
		}
		next := *state.entries[i]
		change(&next)
		next.version += 1
		state.entries = slices.Clone(state.entries)
		state.entries[i] = &next
	})
}

// A request waits no more.
func (self *SidecarRunRequestsViewController) close(id string) {
	self.closed[id] = true
	self.change(func(state *sidecarRunRequestsState) {
		state.entries = slices.DeleteFunc(slices.Clone(state.entries), func(entry *sidecarRunRequestEntry) bool { return entry.request.id == id })
		state.read.empty = state.read.answered && len(state.entries) == 0
	})
}

// Follows the agent and reads what waits, in that order, so that no request falls between them.
func (self *SidecarRunRequestsViewController) follow() {
	state := self.current()
	if state.agentId == "" {
		return
	}
	agentGeneration := self.agentGeneration
	told := func(action func()) {
		self.do(func() {
			if self.started && agentGeneration == self.agentGeneration && self.checkMember() {
				action()
			}
		})
	}
	self.watch = self.source.watch(state.agentId, &sidecarRunRequestsWatch{
		asked:  func(request *sidecarRunRequestAsked) { told(func() { self.add(request) }) },
		closed: func(id string) { told(func() { self.close(id) }) },
		changed: func() {
			told(func() {
				sidecarViewPaced(self.sidecarView, &self.news, func() {
					if self.started {
						self.reads.ask(false)
					}
				})
			})
		},
	})
	self.reads.ask(false)
}

func (self *SidecarRunRequestsViewController) unfollow() {
	if self.watch != nil {
		self.watch.Close()
		self.watch = nil
	}
	self.reads.drop()
	self.disclosures.drop()
	self.waits.drop()
}

func (self *SidecarRunRequestsViewController) add(request *sidecarRunRequestAsked) {
	if self.closed[request.id] || self.current().entry(request.id) != nil {
		return
	}
	self.change(func(state *sidecarRunRequestsState) {
		state.entries = append(slices.Clone(state.entries), &sidecarRunRequestEntry{request: request, version: 1})
		state.read.empty = false
	})
	self.readFacts(false)
}

// The requests held that still wait, and those that read has beside them.
func (self *SidecarRunRequestsViewController) merged(state *sidecarRunRequestsState, read *sidecarRunRequestsRead) []*sidecarRunRequestEntry {
	entries := []*sidecarRunRequestEntry{}
	for _, entry := range state.entries {
		waits := read.waiting == nil || entry.sending ||
			slices.ContainsFunc(read.waiting, func(request *sidecarRunRequestAsked) bool { return request.id == entry.request.id })
		if waits && (state.runId == "" || state.runId == read.runId) {
			entries = append(entries, entry)
		}
	}
	for _, request := range read.waiting {
		isHeld := slices.ContainsFunc(entries, func(entry *sidecarRunRequestEntry) bool { return entry.request.id == request.id })
		if !isHeld && !self.closed[request.id] {
			entries = append(entries, &sidecarRunRequestEntry{request: request, version: 1})
		}
	}
	return entries
}

// Reads what the requests shown need beside themselves: a disclosure's text, and a plan's standing answer. again is
// whether one that could not be read is tried again.
func (self *SidecarRunRequestsViewController) readFacts(again bool) {
	disclosureIds := map[string]bool{}
	isLimit, isSettings := false, false
	for _, entry := range self.current().entries {
		if entry.request.kind == SidecarRunRequestDisclosure && entry.disclosure == nil && (again || !entry.disclosureRead.failed) {
			disclosureIds[entry.request.disclosureId] = true
		}
		isLimit = isLimit || entry.request.purpose == SidecarRunPurposePlanLimit
		isSettings = isSettings || entry.request.purpose == SidecarRunPurposeSettings
	}
	if 0 < len(disclosureIds) {
		self.readDisclosures(disclosureIds)
	}
	if again {
		self.readNames()
	}
	if isSettings && self.current().deviceNames == nil && !self.devices.asking() {
		sidecarViewAsk(self.sidecarView, &self.devices, func(ctx context.Context) (map[string]string, error) {
			return self.source.deviceNames(ctx), nil
		}, func(names map[string]string, err error) {
			// one with no name is told of as a removed device
			if len(names) != 0 {
				self.change(func(state *sidecarRunRequestsState) { state.deviceNames = names })
			}
		})
	}
	if isLimit && self.current().waitPlan == "" && !self.waits.asking() {
		sidecarViewAsk(self.sidecarView, &self.waits, self.source.alwaysWaits, func(waits map[string]bool, err error) {
			if err == nil {
				self.change(func(state *sidecarRunRequestsState) { state.alwaysWaits = waits })
			}
			// one that cannot be read cannot be set either, and the choices are the same without it
		})
	}
}

// Reads the disclosure of id, which a row of the transcript names, once. Retry reads one that could not be read again.
func (self *SidecarRunRequestsViewController) ReadDisclosure(id string) {
	self.do(func() {
		if _, isNamed := self.current().named[id]; isNamed || id == "" || sidecarRunDisclosureMaxCount <= len(self.current().named) {
			return
		}
		self.change(func(state *sidecarRunRequestsState) {
			state.named = maps.Clone(state.named)
			if state.named == nil {
				state.named = map[string]*SidecarDisclosureText{}
			}
			state.named[id] = nil
		})
		self.readNames()
	})
}

func (self *SidecarRunRequestsViewController) readNames() {
	ids := []string{}
	for id, text := range self.current().named {
		if text == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || !self.started {
		return
	}
	// one asked for meanwhile is read with these
	sidecarViewAsk(self.sidecarView, &self.names, func(ctx context.Context) (map[string]*SidecarDisclosureText, error) {
		texts := map[string]*SidecarDisclosureText{}
		for _, id := range ids {
			// one that cannot be read shows no results of its searches
			if text, err := self.source.disclosure(ctx, id); err == nil && text != nil {
				texts[id] = text
			}
		}
		return texts, nil
	}, func(texts map[string]*SidecarDisclosureText, err error) {
		if len(texts) == 0 {
			return
		}
		self.change(func(state *sidecarRunRequestsState) {
			state.named = maps.Clone(state.named)
			maps.Copy(state.named, texts)
		})
	})
}

type sidecarRunDisclosureRead struct {
	text *SidecarDisclosureText
	err  error
}

func (self *SidecarRunRequestsViewController) readDisclosures(ids map[string]bool) {
	sidecarViewAsk(self.sidecarView, &self.disclosures, func(ctx context.Context) (map[string]sidecarRunDisclosureRead, error) {
		reads := map[string]sidecarRunDisclosureRead{}
		for id := range ids {
			text, err := self.source.disclosure(ctx, id)
			reads[id] = sidecarRunDisclosureRead{text: text, err: err}
		}
		return reads, nil
	}, func(reads map[string]sidecarRunDisclosureRead, err error) {
		for _, entry := range self.current().entries {
			read, ok := reads[entry.request.disclosureId]
			if !ok || entry.request.kind != SidecarRunRequestDisclosure || entry.disclosure != nil {
				continue
			}
			self.setEntry(entry.request.id, func(entry *sidecarRunRequestEntry) {
				switch {
				case read.err != nil:
					entry.disclosureRead.fail(read.err, time.Time{})
				case read.text == nil || read.text.TextVersion != entry.request.disclosureVersion:
					// the run waits for another version than this device can show: none may be acknowledged for it
					entry.disclosureRead.fail(&sidecarReadError{}, time.Time{})
				default:
					entry.disclosureRead.answer(false)
					entry.disclosure = read.text
				}
			})
		}
	})
}
