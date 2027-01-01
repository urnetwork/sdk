//go:build !sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Client events (POST /client/events): the CLOSED product-event schema and the
// queue that batches, persists and retries them.
//
// An app never names an event or a prop itself: it calls one of the New*Event
// constructors below, which are the only way to make a ClientEvent, so the
// binding cannot send a name or a prop key the server would refuse. The queue
// fills platform / app version / locale / session, batches every 30 s or on
// Flush (at most 200 per call), retries a failed call three times, then drops
// the events, and persists the pending events to the local state dir so a
// killed app loses nothing. It names each event it takes with an id that every
// send of the event carries, so a call whose answer was lost, sent again in
// the same batch or in a later one, stores each event once.
//
// Events belong to the network signed in when they were added (owner decision
// 2026-10-05: logout must not cross contaminate other networks). An event
// queued under one network is never sent under another network's credential:
// what a signed-out network left unsent is dropped once another network is
// signed in. A session never spans two networks either: the session id
// changes when events stop coming from the network the session started under,
// so a signed-out stretch, and the sign-in that follows it, start a new one.

// Event names.
const (
	EventOnboardingStepShown     = "onboarding.step.shown"
	EventOnboardingStepCompleted = "onboarding.step.completed"
	EventOnboardingStepSkipped   = "onboarding.step.skipped"
	EventOfferScreenShown        = "offer.screen.shown"
	EventOfferCardTapped         = "offer.card.tapped"
	EventOfferCtaTapped          = "offer.cta.tapped"
	EventOfferDeclined           = "offer.declined"
	EventPurchaseStarted         = "purchase.started"
	EventPurchaseCompleted       = "purchase.completed"
	EventPurchaseCancelled       = "purchase.cancelled"
	EventPurchaseFailed          = "purchase.failed"
	EventConnectFirst            = "connect.first"
	EventWidgetAdded             = "widget.added"
	EventFeedbackSubmitted       = "feedback.submitted"
	EventSignupOptoutChanged     = "signup.optout_changed"
)

// The in-app re-engagement events (reengage_in_app.go). ReengageInApp sends
// them; an app never builds one itself.
const (
	EventReengageReminderScheduled      = "reengage.reminder.scheduled"
	EventReengageReminderOpened         = "reengage.reminder.opened"
	EventReengageReminderSettingChanged = "reengage.reminder.setting_changed"
	EventReengageWelcomeBackShown       = "reengage.welcome_back.shown"
	EventReengageWelcomeBackConnect     = "reengage.welcome_back.connect"
	EventReengageWelcomeBackDismissed   = "reengage.welcome_back.dismissed"
	EventReengageReasonSubmitted        = "reengage.reason.submitted"
	EventReengageAutoConnectShown       = "reengage.auto_connect.shown"
	EventReengageAutoConnectAccepted    = "reengage.auto_connect.accepted"
	EventReengageAutoConnectDismissed   = "reengage.auto_connect.dismissed"
)

// The product-updates email prompt's events (ReengageInApp's
// ProductUpdatesPrompt*): it showed, its "Open Settings" tap, its dismissal.
// The opt-in itself is the server's consent record.
const (
	EventProductUpdatesPromptShown     = "product_updates.prompt.shown"
	EventProductUpdatesPromptOpened    = "product_updates.prompt.opened"
	EventProductUpdatesPromptDismissed = "product_updates.prompt.dismissed"
)

// Where a "why did you stop" answer was given (reengage.reason.submitted surface).
const reengageReasonSurfaceWelcomeBack = "welcome_back"

// Platforms (ClientEventQueue platform).
const (
	EventPlatformIos     = "ios"
	EventPlatformMacos   = "macos"
	EventPlatformAndroid = "android"
	EventPlatformWeb     = "web"
	EventPlatformWindows = "windows"
	EventPlatformLinux   = "linux"
)

// Stores (purchase.* store, offer.cta.tapped store). A crypto purchase names
// its coin's market (CryptoAssetMarket): EventStoreSolana for USDC and SOL,
// EventStoreZcash, EventStoreMonero, EventStoreBittensor for TAO,
// EventStoreBitcoin and EventStoreEthereum.
const (
	EventStoreApple     = "apple"
	EventStorePlay      = "play"
	EventStoreStripe    = "stripe"
	EventStoreSolana    = "solana"
	EventStoreZcash     = "zcash"
	EventStoreMonero    = "monero"
	EventStoreBittensor = "bittensor"
	EventStoreBitcoin   = "bitcoin"
	EventStoreEthereum  = "ethereum"
)

// Decline controls (offer.declined control).
const (
	OfferDeclineControlFreePlanLink  = "free_plan_link"
	OfferDeclineControlBack          = "back"
	OfferDeclineControlSystemDismiss = "system_dismiss"
)

// clientEventPropKeys is the closed prop set per event name, mirrored from the
// server schema (server/model/onboarding_event_schema.go). ParseClientEventsJson
// checks incoming json against it; the constructors cannot stray from it.
// A purchase event's purchase_id is its attempt's, and a terminal one that can
// name the store's record carries store_ref (purchase_attempt.go).
var clientEventPropKeys = map[string][]string{
	EventOnboardingStepShown:     {"step", "index", "elapsed_ms"},
	EventOnboardingStepCompleted: {"step", "index", "elapsed_ms"},
	EventOnboardingStepSkipped:   {"step", "index", "elapsed_ms"},
	EventOfferScreenShown:        {"surface", "experiment", "variant", "tier", "price_shown", "currency", "expires_in_s"},
	EventOfferCardTapped:         {"plan"},
	EventOfferCtaTapped:          {"plan", "store"},
	EventOfferDeclined:           {"control", "elapsed_ms"},
	EventPurchaseStarted:         {"store", "product", "plan", "trial", "price", "currency", "error_class", "purchase_id"},
	EventPurchaseCompleted:       {"store", "product", "plan", "trial", "price", "currency", "error_class", "purchase_id", "store_ref"},
	EventPurchaseCancelled:       {"store", "product", "plan", "trial", "price", "currency", "error_class", "purchase_id"},
	EventPurchaseFailed:          {"store", "product", "plan", "trial", "price", "currency", "error_class", "purchase_id", "store_ref"},
	EventConnectFirst:            {},
	EventWidgetAdded:             {"kind"},
	EventFeedbackSubmitted:       {"rating", "reason", "has_text", "text"},
	EventSignupOptoutChanged:     {"product_updates"},

	// the paywall impression (client_events_paywall.go)
	EventPaywallShown: {"entry_point", "feature", "offer"},

	// the welcome offer decision (client_events_exposure.go)
	EventOfferScreenEligible: {"surface", "shows", "experiment", "variant"},

	EventReengageReminderScheduled:      {"experiment", "variant", "day", "fire_in_s", "permission", "enabled", "highlight"},
	EventReengageReminderOpened:         {"day", "highlight"},
	EventReengageReminderSettingChanged: {"enabled"},
	EventReengageWelcomeBackShown:       {"quiet_days", "highlights"},
	EventReengageWelcomeBackConnect:     {"quiet_days"},
	EventReengageWelcomeBackDismissed:   {"quiet_days"},
	EventReengageReasonSubmitted:        {"reason", "surface"},
	EventReengageAutoConnectShown:       {"kind"},
	EventReengageAutoConnectAccepted:    {"kind"},
	EventReengageAutoConnectDismissed:   {"kind"},

	EventProductUpdatesPromptShown:     {"connected_days"},
	EventProductUpdatesPromptOpened:    {"connected_days"},
	EventProductUpdatesPromptDismissed: {"connected_days"},

	// the out-of-data upsell and the data and plan alerts
	// (client_events_out_of_data.go)
	EventAlertDataLowShown:     {},
	EventAlertProEndingShown:   {},
	EventUpsellOutOfDataShown:  {"plan", "offer"},
	EventUpsellOutOfDataTapped: {"plan", "offer"},
}

// ClientEventNames lists the event names a client may send, sorted.
func ClientEventNames() *StringList {
	names := make([]string, 0, len(clientEventPropKeys))
	for name := range clientEventPropKeys {
		names = append(names, name)
	}
	sort.Strings(names)
	list := NewStringList()
	list.addAll(names...)
	return list
}

// ClientEvent is one product event. Make one with a New*Event constructor; the
// props never cross the binding.
type ClientEvent struct {
	Name string `json:"name"`
	// At is the event time (RFC 3339); the constructors stamp the device clock
	At string `json:"at,omitempty"`
	// Platform, AppVersion, Locale and Session are filled by the queue
	Platform   string `json:"platform,omitempty"`
	AppVersion string `json:"app_version,omitempty"`
	Locale     string `json:"locale,omitempty"`
	Session    string `json:"session,omitempty"`

	props map[string]any
	// this occurrence's id, sent as event_id: the server stores an event once
	// by it, so a batch the queue sends again (its answer lost, after a
	// restart, or joined by new events) adds no event twice. The queue names
	// each event it takes (ClientEventQueue.Add); a page names its own in
	// the json it sends (ParseClientEventsJson), and keeps them for its
	// retries.
	eventId string
}

// PropsJson is the props as json, for logging and tests.
func (self *ClientEvent) PropsJson() string {
	if len(self.props) == 0 {
		return "{}"
	}
	b, err := json.Marshal(self.props)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func (self *ClientEvent) MarshalJSON() ([]byte, error) {
	type wire struct {
		EventId    string         `json:"event_id,omitempty"`
		Name       string         `json:"name"`
		At         string         `json:"at,omitempty"`
		Platform   string         `json:"platform,omitempty"`
		AppVersion string         `json:"app_version,omitempty"`
		Locale     string         `json:"locale,omitempty"`
		Session    string         `json:"session,omitempty"`
		Props      map[string]any `json:"props,omitempty"`
	}
	return json.Marshal(&wire{
		EventId:    self.eventId,
		Name:       self.Name,
		At:         self.At,
		Platform:   self.Platform,
		AppVersion: self.AppVersion,
		Locale:     self.Locale,
		Session:    self.Session,
		Props:      self.props,
	})
}

func (self *ClientEvent) UnmarshalJSON(b []byte) error {
	var wire struct {
		EventId    string         `json:"event_id,omitempty"`
		Name       string         `json:"name"`
		At         string         `json:"at,omitempty"`
		Platform   string         `json:"platform,omitempty"`
		AppVersion string         `json:"app_version,omitempty"`
		Locale     string         `json:"locale,omitempty"`
		Session    string         `json:"session,omitempty"`
		Props      map[string]any `json:"props,omitempty"`
	}
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	self.eventId = wire.EventId
	self.Name = wire.Name
	self.At = wire.At
	self.Platform = wire.Platform
	self.AppVersion = wire.AppVersion
	self.Locale = wire.Locale
	self.Session = wire.Session
	self.props = wire.Props
	return nil
}

func newClientEvent(name string) *ClientEvent {
	return &ClientEvent{
		Name:  name,
		At:    time.Now().UTC().Format(time.RFC3339Nano),
		props: map[string]any{},
	}
}

func (self *ClientEvent) setString(key string, value string) *ClientEvent {
	if value = strings.TrimSpace(value); value != "" {
		self.props[key] = value
	}
	return self
}

// setInt sets a non-negative integer prop; a negative value means "not given"
func (self *ClientEvent) setInt(key string, value int64) *ClientEvent {
	if 0 <= value {
		self.props[key] = value
	}
	return self
}

// setNumber sets a non-negative number prop; a negative value means "not given"
func (self *ClientEvent) setNumber(key string, value float64) *ClientEvent {
	if 0 <= value {
		self.props[key] = value
	}
	return self
}

func (self *ClientEvent) setBool(key string, value bool) *ClientEvent {
	self.props[key] = value
	return self
}

func newStepEvent(name string, step string, index int, elapsedMs int64) *ClientEvent {
	return newClientEvent(name).setString("step", step).setInt("index", int64(index)).setInt("elapsed_ms", elapsedMs)
}

// NewOnboardingStepShownEvent: an onboarding step rendered. index and
// elapsedMs may be -1 when unknown.
func NewOnboardingStepShownEvent(step string, index int, elapsedMs int64) *ClientEvent {
	return newStepEvent(EventOnboardingStepShown, step, index, elapsedMs)
}

// NewOnboardingStepCompletedEvent: the user finished a step.
func NewOnboardingStepCompletedEvent(step string, index int, elapsedMs int64) *ClientEvent {
	return newStepEvent(EventOnboardingStepCompleted, step, index, elapsedMs)
}

// NewOnboardingStepSkippedEvent: the user skipped a step.
func NewOnboardingStepSkippedEvent(step string, index int, elapsedMs int64) *ClientEvent {
	return newStepEvent(EventOnboardingStepSkipped, step, index, elapsedMs)
}

// NewOfferScreenShownEvent: an offer surface rendered. surface is one of the
// OfferSurface* values; experiment/variant come from the plan response's
// assignment for the surface; tier is the price tier name; priceShown is the
// figure displayed (-1 when none); expiresInS the remaining validity.
func NewOfferScreenShownEvent(surface string, experiment string, variant string, tier string, priceShown float64, currency string, expiresInS int64) *ClientEvent {
	return newClientEvent(EventOfferScreenShown).
		setString("surface", surface).
		setString("experiment", experiment).
		setString("variant", variant).
		setString("tier", tier).
		setNumber("price_shown", priceShown).
		setString("currency", currency).
		setInt("expires_in_s", expiresInS)
}

// NewOfferCardTappedEvent: a plan card was tapped (PlanYearly or PlanMonthly).
func NewOfferCardTappedEvent(plan string) *ClientEvent {
	return newClientEvent(EventOfferCardTapped).setString("plan", plan)
}

// NewOfferCtaTappedEvent: the purchase button was tapped for a plan on a store
// (EventStore*).
func NewOfferCtaTappedEvent(plan string, store string) *ClientEvent {
	return newClientEvent(EventOfferCtaTapped).setString("plan", plan).setString("store", store)
}

// NewOfferDeclinedEvent: the offer was passed on through a control
// (OfferDeclineControl*); elapsedMs may be -1.
func NewOfferDeclinedEvent(control string, elapsedMs int64) *ClientEvent {
	return newClientEvent(EventOfferDeclined).setString("control", control).setInt("elapsed_ms", elapsedMs)
}

func newPurchaseEvent(name string, store string, product string, plan string, trial bool, price float64, currency string, errorClass string) *ClientEvent {
	return newClientEvent(name).
		setString("store", store).
		setString("product", product).
		setString("plan", plan).
		setBool("trial", trial).
		setNumber("price", price).
		setString("currency", currency).
		setString("error_class", errorClass)
}

// NewPurchaseStartedEvent: a store purchase flow began. price may be -1.
func NewPurchaseStartedEvent(store string, product string, plan string, trial bool, price float64, currency string) *ClientEvent {
	return newPurchaseEvent(EventPurchaseStarted, store, product, plan, trial, price, currency, "")
}

// NewPurchaseCompletedEvent: the store confirmed the purchase.
func NewPurchaseCompletedEvent(store string, product string, plan string, trial bool, price float64, currency string) *ClientEvent {
	return newPurchaseEvent(EventPurchaseCompleted, store, product, plan, trial, price, currency, "")
}

// NewPurchaseCancelledEvent: the user backed out of the store flow.
func NewPurchaseCancelledEvent(store string, product string, plan string, trial bool, price float64, currency string) *ClientEvent {
	return newPurchaseEvent(EventPurchaseCancelled, store, product, plan, trial, price, currency, "")
}

// NewPurchaseFailedEvent: the store flow failed; errorClass is a short token
// (e.g. card_declined, network, store_unavailable), never a message.
func NewPurchaseFailedEvent(store string, product string, plan string, trial bool, price float64, currency string, errorClass string) *ClientEvent {
	return newPurchaseEvent(EventPurchaseFailed, store, product, plan, trial, price, currency, errorClass)
}

// NewConnectFirstEvent: the network's first connection (once per network; the
// server deduplicates resends).
func NewConnectFirstEvent() *ClientEvent {
	return newClientEvent(EventConnectFirst)
}

// NewWidgetAddedEvent: a home/lock screen widget was added (kind is a short
// token: dashboard, globe, contracts, quick_connect, ...).
func NewWidgetAddedEvent(kind string) *ClientEvent {
	return newClientEvent(EventWidgetAdded).setString("kind", kind)
}

// NewFeedbackSubmittedEvent: feedback was sent. rating 1-5 (0 = none), reason
// a short token (or ""), text the free text (or ""; redacted server-side; the
// has_text flag is derived).
func NewFeedbackSubmittedEvent(rating int, reason string, text string) *ClientEvent {
	event := newClientEvent(EventFeedbackSubmitted).setString("reason", reason)
	if 1 <= rating && rating <= 5 {
		event.setInt("rating", int64(rating))
	}
	text = strings.TrimSpace(text)
	event.setBool("has_text", text != "")
	if text != "" {
		event.props["text"] = text
	}
	return event
}

// NewSignupOptoutChangedEvent: the sign-up form's product-updates line changed.
func NewSignupOptoutChangedEvent(productUpdates bool) *ClientEvent {
	return newClientEvent(EventSignupOptoutChanged).setBool("product_updates", productUpdates)
}

// newReengageReminderScheduledEvent: a connection (re)scheduled the reminders,
// in either arm. variant is the arm the device applied ("" before any plan
// response); day and fireInS name the first reminder still ahead; permission
// and enabled are the platform's notification permission and the Settings
// switch; highlight is the change it would name ("" for the neutral line).
func newReengageReminderScheduledEvent(experiment string, variant string, day int, fireInS int64, permission bool, enabled bool, highlight string) *ClientEvent {
	return newClientEvent(EventReengageReminderScheduled).
		setString("experiment", experiment).
		setString("variant", variant).
		setInt("day", int64(day)).
		setInt("fire_in_s", fireInS).
		setBool("permission", permission).
		setBool("enabled", enabled).
		setString("highlight", highlight)
}

// newReengageReminderOpenedEvent: the app opened from a reminder.
func newReengageReminderOpenedEvent(day int, highlight string) *ClientEvent {
	return newClientEvent(EventReengageReminderOpened).
		setInt("day", int64(day)).
		setString("highlight", highlight)
}

// newReengageReminderSettingChangedEvent: the Settings switch changed.
func newReengageReminderSettingChangedEvent(enabled bool) *ClientEvent {
	return newClientEvent(EventReengageReminderSettingChanged).setBool("enabled", enabled)
}

// newReengageWelcomeBackShownEvent: the welcome-back sheet showed, after
// quietDays without a connection, with highlightCount "what changed" items.
func newReengageWelcomeBackShownEvent(quietDays int, highlightCount int) *ClientEvent {
	return newClientEvent(EventReengageWelcomeBackShown).
		setInt("quiet_days", int64(quietDays)).
		setInt("highlights", int64(highlightCount))
}

// newReengageWelcomeBackEvent: the sheet's Connect tap or its dismissal.
func newReengageWelcomeBackEvent(name string, quietDays int) *ClientEvent {
	return newClientEvent(name).setInt("quiet_days", int64(quietDays))
}

// newReengageReasonSubmittedEvent: a "why did you stop" answer.
func newReengageReasonSubmittedEvent(reason string, surface string) *ClientEvent {
	return newClientEvent(EventReengageReasonSubmitted).
		setString("reason", reason).
		setString("surface", surface)
}

// newReengageAutoConnectEvent: the auto-connect offer of kind showed, was
// accepted or was dismissed.
func newReengageAutoConnectEvent(name string, kind string) *ClientEvent {
	return newClientEvent(name).setString("kind", kind)
}

// newProductUpdatesPromptEvent: the product-updates email prompt showed, was
// opened or was dismissed, after connections on connected_days distinct days.
func newProductUpdatesPromptEvent(name string, connectedDays int) *ClientEvent {
	return newClientEvent(name).setInt("connected_days", int64(connectedDays))
}

// ClientEventList is a gomobile-safe list of events.
type ClientEventList struct {
	exportedList[*ClientEvent]
}

func NewClientEventList() *ClientEventList {
	return &ClientEventList{
		exportedList: *newExportedList[*ClientEvent](),
	}
}

// ParseClientEventsJson parses a json array of events (`[{name, at?, props?}]`,
// the web's path) and checks every name and prop key against the closed schema,
// so a page cannot send what the constructors cannot make. The whole batch is
// refused on the first bad event.
func ParseClientEventsJson(eventsJson string) (*ClientEventList, error) {
	var events []*ClientEvent
	if err := json.Unmarshal([]byte(eventsJson), &events); err != nil {
		return nil, err
	}
	list := NewClientEventList()
	for i, event := range events {
		if event == nil {
			return nil, fmt.Errorf("event %d: missing", i)
		}
		if err := checkClientEvent(event); err != nil {
			return nil, fmt.Errorf("event %d: %w", i, err)
		}
		if event.At == "" {
			event.At = time.Now().UTC().Format(time.RFC3339Nano)
		}
		list.Add(event)
	}
	return list, nil
}

func checkClientEvent(event *ClientEvent) error {
	allowed, ok := clientEventPropKeys[event.Name]
	if !ok {
		return fmt.Errorf("unknown event name %q", event.Name)
	}
	for key := range event.props {
		found := false
		for _, a := range allowed {
			if a == key {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("event %q: unknown prop %q", event.Name, key)
		}
	}
	return nil
}

// ----- the endpoint -----

type ClientEventsSendArgs struct {
	Events *ClientEventList `json:"events"`
}

type ClientEventRejection struct {
	Index   int    `json:"index"`
	Message string `json:"message"`
}

type ClientEventRejectionList struct {
	exportedList[*ClientEventRejection]
}

func NewClientEventRejectionList() *ClientEventRejectionList {
	return &ClientEventRejectionList{
		exportedList: *newExportedList[*ClientEventRejection](),
	}
}

type ClientEventsSendResult struct {
	Accepted int `json:"accepted"`
	// schema refusals by batch index; final, never resent
	Rejected *ClientEventRejectionList `json:"rejected,omitempty"`
}

type ClientEventsSendCallback connect.ApiCallback[*ClientEventsSendResult]

// MaxClientEventsPerCall is the server's batch bound.
const MaxClientEventsPerCall = 200

// ClientEventsSend posts one batch (at most MaxClientEventsPerCall events).
// Apps use a ClientEventQueue instead of calling this directly.
func (self *Api) ClientEventsSend(args *ClientEventsSendArgs, callback ClientEventsSendCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/client/events", self.apiUrl),
			args,
			self.GetByJwt(),
			&ClientEventsSendResult{},
			callback,
		)
	})
}

// ----- the queue -----

const (
	// ClientEventFlushIntervalMillis is how often the queue sends on its own.
	ClientEventFlushIntervalMillis = 30000
	clientEventFlushInterval       = ClientEventFlushIntervalMillis * time.Millisecond
	// clientEventSendTimeout is how long the queue waits for a call's answer.
	clientEventSendTimeout = 60 * time.Second
	// clientEventCloseTimeout bounds how long Close waits for its final flush.
	clientEventCloseTimeout = 2 * time.Second
	// ClientEventMaxAttempts is how many failed calls an event survives.
	ClientEventMaxAttempts = 3
	// clientEventQueueCapacity bounds the pending events; the oldest are dropped
	// beyond it (a signed-out app can accumulate for a long time).
	clientEventQueueCapacity = 2000
	clientEventQueueFile     = ".client_events.json"
)

// The server's envelope bounds (server controller normalizeClientEvent, with
// model.IsEventToken): a locale is a token of at most 32 characters and an app
// version one of at most 64. The server refuses the whole event otherwise, and
// a refusal is final: the queue drops the event and never resends it.
const (
	clientEventLocaleMaxLen     = 32
	clientEventAppVersionMaxLen = 64
)

// isClientEventToken mirrors the server's envelope token: 1 to maxLen
// characters of [A-Za-z0-9_.:+-].
func isClientEventToken(value string, maxLen int) bool {
	if value == "" || maxLen < len(value) {
		return false
	}
	for _, c := range value {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '_', c == '.', c == ':', c == '+', c == '-':
		default:
			return false
		}
	}
	return true
}

// clientEventLocale is the one language a platform's locale names, as the
// server accepts it, or "" (unknown) when it names none the server would take.
// A platform may hand over a list, or a tag with keywords: the Windows app sent
// MRT's Language qualifier, the user's languages separated by semicolons
// ("en-US;zh-Hans-CN"), and every event it sent was refused for it; an
// Accept-Language list is comma-separated; an Apple locale identifier can carry
// ICU keywords ("en_US@calendar=japanese"). The first language, without
// keywords, is the one meant. A locale the server refuses loses the event, not
// just the locale.
func clientEventLocale(locale string) string {
	if i := strings.IndexAny(locale, ";,"); 0 <= i {
		locale = locale[:i]
	}
	if i := strings.IndexByte(locale, '@'); 0 <= i {
		locale = locale[:i]
	}
	locale = strings.TrimSpace(locale)
	if !isClientEventToken(locale, clientEventLocaleMaxLen) {
		return ""
	}
	return locale
}

// clientEventAppVersion is the app version as the server accepts it, or "" (not
// given) when the server would refuse the event for it.
func clientEventAppVersion(appVersion string) string {
	appVersion = strings.TrimSpace(appVersion)
	if !isClientEventToken(appVersion, clientEventAppVersionMaxLen) {
		return ""
	}
	return appVersion
}

type queuedClientEvent struct {
	Event    *ClientEvent `json:"event"`
	Attempts int          `json:"attempts"`
	// The network signed in when the event was added, empty when none was or
	// its credential names none. Absent in a queue an older sdk saved.
	NetworkId string `json:"network_id,omitempty"`
}

// clientEventSender is the queue's send seam (the Api in production).
type clientEventSender func(events []*ClientEvent, callback func(*ClientEventsSendResult, error))

// ClientEventQueue collects events and sends them in batches. One per app
// process: `NewClientEventQueue(networkSpace, platform, appVersion, locale)`,
// then Add from anywhere, Flush when the app goes to the background, Close on
// exit. Events are held (persisted) while there is no signed-in jwt.
type ClientEventQueue struct {
	ctx    context.Context
	cancel context.CancelFunc

	send   clientEventSender
	hasJwt func() bool
	// The network of the credential in force, empty when there is none or it
	// names none.
	networkId func() string
	statePath string

	mutex      sync.Mutex
	pending    []*queuedClientEvent
	platform   string
	appVersion string
	locale     string
	session    string
	// The network the current session's events came from, empty while none
	// has (signed out, or a credential that names no network).
	sessionNetworkId string
	sending          bool
	// closed once the latest send has ended and its outcome is applied, nil
	// before the first
	sendDone chan struct{}

	flushTrigger chan struct{}
	done         chan struct{}
}

// NewClientEventQueue makes the queue for a network space (its Api sends, its
// local state dir persists). platform is one of the EventPlatform* values.
func NewClientEventQueue(networkSpace *NetworkSpace, platform string, appVersion string, locale string) *ClientEventQueue {
	api := networkSpace.GetApi()
	statePath := ""
	if asyncLocalState := networkSpace.GetAsyncLocalState(); asyncLocalState != nil {
		if localState := asyncLocalState.GetLocalState(); localState != nil {
			statePath = filepath.Join(localState.localStorageDir, clientEventQueueFile)
		}
	}
	return newClientEventQueue(
		networkSpace.ctx,
		func(events []*ClientEvent, callback func(*ClientEventsSendResult, error)) {
			list := NewClientEventList()
			list.addAll(events...)
			api.ClientEventsSend(&ClientEventsSendArgs{Events: list}, connect.NewApiCallback[*ClientEventsSendResult](callback))
		},
		func() bool { return api.GetByJwt() != "" },
		func() string { return byJwtNetworkId(api.GetByJwt()) },
		statePath,
		platform,
		appVersion,
		locale,
		clientEventFlushInterval,
	)
}

func newClientEventQueue(
	ctx context.Context,
	send clientEventSender,
	hasJwt func() bool,
	networkId func() string,
	statePath string,
	platform string,
	appVersion string,
	locale string,
	flushInterval time.Duration,
) *ClientEventQueue {
	cancelCtx, cancel := context.WithCancel(ctx)
	q := &ClientEventQueue{
		ctx:          cancelCtx,
		cancel:       cancel,
		send:         send,
		hasJwt:       hasJwt,
		networkId:    networkId,
		statePath:    statePath,
		platform:     platform,
		appVersion:   clientEventAppVersion(appVersion),
		locale:       clientEventLocale(locale),
		session:      newEventSessionId(),
		flushTrigger: make(chan struct{}, 1),
		done:         make(chan struct{}),
	}
	q.load()
	go connect.HandleError(func() {
		q.run(flushInterval)
	})
	return q
}

// newEventSessionId is a short random session id. Ids are time-prefixed
// (the leading hex is the millisecond clock), so the tail is what varies:
// two sessions rotated within the same millisecond must not collide.
func newEventSessionId() string {
	hex := strings.ReplaceAll(NewId().String(), "-", "")
	return "s_" + hex[len(hex)-16:]
}

// SetLocale updates the locale stamped on new events (its first language, as
// clientEventLocale reads it).
func (self *ClientEventQueue) SetLocale(locale string) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.locale = clientEventLocale(locale)
}

// SetAppVersion updates the app version stamped on new events.
func (self *ClientEventQueue) SetAppVersion(appVersion string) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.appVersion = clientEventAppVersion(appVersion)
}

// NewSession starts a new app session id (call when the app returns to the
// foreground after a long pause).
func (self *ClientEventQueue) NewSession() {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.session = newEventSessionId()
	self.sessionNetworkId = ""
}

// GetSession is the current app session id stamped on events.
func (self *ClientEventQueue) GetSession() string {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.session
}

// Add queues one event (made by a New*Event constructor).
func (self *ClientEventQueue) Add(event *ClientEvent) {
	if event == nil || event.Name == "" {
		return
	}
	// read before the lock: it asks the Api for its credential
	networkId := self.currentNetworkId()
	self.mutex.Lock()
	// a session does not outlive the network it started under
	if self.sessionNetworkId != "" && networkId != self.sessionNetworkId {
		self.session = newEventSessionId()
	}
	self.sessionNetworkId = networkId
	if event.Platform == "" {
		event.Platform = self.platform
	}
	if event.AppVersion == "" {
		event.AppVersion = self.appVersion
	}
	if event.Locale == "" {
		event.Locale = self.locale
	}
	// a value the caller set goes out as the server accepts it too
	event.AppVersion = clientEventAppVersion(event.AppVersion)
	event.Locale = clientEventLocale(event.Locale)
	if event.Session == "" {
		event.Session = self.session
	}
	if event.At == "" {
		event.At = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if event.eventId == "" {
		// kept with the event, on disk too, for every send of it
		event.eventId = NewId().String()
	}
	if event.props == nil {
		event.props = map[string]any{}
	}
	self.pending = append(self.pending, &queuedClientEvent{Event: event, NetworkId: networkId})
	if clientEventQueueCapacity < len(self.pending) {
		dropCount := len(self.pending) - clientEventQueueCapacity
		clear(self.pending[:dropCount])
		self.pending = self.pending[dropCount:]
	}
	self.saveLocked()
	self.mutex.Unlock()
}

// AddAll queues every event in the list.
func (self *ClientEventQueue) AddAll(events *ClientEventList) {
	if events == nil {
		return
	}
	for _, event := range events.getAll() {
		self.Add(event)
	}
}

// PendingCount is the number of events waiting to be sent.
func (self *ClientEventQueue) PendingCount() int {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return len(self.pending)
}

// Flush sends the pending events now (asynchronously). Call it when the app
// goes to the background.
func (self *ClientEventQueue) Flush() {
	select {
	case self.flushTrigger <- struct{}{}:
	default:
	}
}

// FlushAndWait sends the pending events and waits (bounded by timeoutMillis)
// for the send to finish; for tests and app shutdown. A send still without an
// answer at the bound goes on, and its outcome is applied when it comes.
func (self *ClientEventQueue) FlushAndWait(timeoutMillis int64) {
	deadline := time.Now().Add(time.Duration(timeoutMillis) * time.Millisecond)
	for {
		self.flushWithin(time.Until(deadline))
		self.mutex.Lock()
		remaining := len(self.pending)
		self.mutex.Unlock()
		if remaining == 0 || !time.Now().Before(deadline) {
			return
		}
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Close stops the queue after a final flush, for which it waits at most
// clientEventCloseTimeout: a host closes the queue on its ui thread. The pending
// events stay on disk. Once it returns, the queue no longer writes them.
func (self *ClientEventQueue) Close() {
	self.flushWithin(clientEventCloseTimeout)
	self.cancel()
	<-self.done
	self.mutex.Lock()
	sendDone := self.sendDone
	self.mutex.Unlock()
	if sendDone != nil {
		<-sendDone
	}
}

func (self *ClientEventQueue) run(flushInterval time.Duration) {
	defer close(self.done)
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-ticker.C:
			self.flushOnce()
		case <-self.flushTrigger:
			self.flushOnce()
		}
	}
}

// flushOnce sends one batch and waits until its outcome is applied.
func (self *ClientEventQueue) flushOnce() {
	if sendDone := self.startSend(); sendDone != nil {
		<-sendDone
	}
}

// flushWithin sends one batch and waits at most `timeout` for its outcome.
func (self *ClientEventQueue) flushWithin(timeout time.Duration) {
	sendDone := self.startSend()
	if sendDone == nil {
		return
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-sendDone:
	case <-timer.C:
	}
}

// startSend sends one batch (at most MaxClientEventsPerCall) on its own
// goroutine and applies the outcome there: success removes the batch; a call
// failure counts an attempt on every event of the batch and drops the ones past
// the limit; a queue that ends first leaves the batch as it is. The result
// closes once that is done, nil when there is nothing to send now.
func (self *ClientEventQueue) startSend() <-chan struct{} {
	// read before the lock: both ask the Api for its credential
	signedIn := self.hasJwt != nil && self.hasJwt()
	networkId := self.currentNetworkId()
	self.mutex.Lock()
	if self.sending || len(self.pending) == 0 || !signedIn {
		self.mutex.Unlock()
		return nil
	}
	if networkId != "" {
		// what another network queued is never sent under this one's
		// credential; dropped, as its sign-out ended it
		kept := self.pending[:0]
		for _, q := range self.pending {
			if q.NetworkId == "" || q.NetworkId == networkId {
				kept = append(kept, q)
			}
		}
		if len(kept) < len(self.pending) {
			clear(self.pending[len(kept):])
			self.pending = kept
			self.saveLocked()
		}
		if len(self.pending) == 0 {
			self.mutex.Unlock()
			return nil
		}
	}
	n := len(self.pending)
	if MaxClientEventsPerCall < n {
		n = MaxClientEventsPerCall
	}
	batch := make([]*queuedClientEvent, n)
	copy(batch, self.pending[:n])
	events := make([]*ClientEvent, n)
	for i, q := range batch {
		events[i] = q.Event
	}
	self.sending = true
	sendDone := make(chan struct{})
	self.sendDone = sendDone
	self.mutex.Unlock()

	go connect.HandleError(func() {
		defer close(sendDone)
		self.sendBatch(batch, events)
	})
	return sendDone
}

// sendBatch sends `events`, those of the pending `batch`, and applies the
// outcome. See startSend.
func (self *ClientEventQueue) sendBatch(batch []*queuedClientEvent, events []*ClientEvent) {
	resultChan := make(chan error, 1)
	self.send(events, func(result *ClientEventsSendResult, err error) {
		if err == nil && result == nil {
			err = errors.New("no result")
		}
		resultChan <- err
	})
	var err error
	ended := false
	select {
	case err = <-resultChan:
	case <-self.ctx.Done():
		ended = true
	case <-time.After(clientEventSendTimeout):
		err = errors.New("timeout")
	}

	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.sending = false
	if ended {
		// not a failed call: the next queue sends the batch again
		return
	}
	// Add may evict the batch prefix while sending. Match queued owners
	// in order so completion cannot retire or retry their replacements.
	batchIndex := 0
	pending := self.pending[:0]
	for _, q := range self.pending {
		for batchIndex < len(batch) && batch[batchIndex] != q {
			batchIndex += 1
		}
		if batchIndex < len(batch) {
			batchIndex += 1
			if err == nil {
				continue
			}
			q.Attempts += 1
			if ClientEventMaxAttempts <= q.Attempts {
				continue
			}
		}
		pending = append(pending, q)
	}
	clear(self.pending[len(pending):])
	self.pending = pending
	self.saveLocked()
}

// The network of the credential in force, empty when there is none or it names
// none. Must not be called with the mutex held.
func (self *ClientEventQueue) currentNetworkId() string {
	if self.networkId == nil {
		return ""
	}
	return self.networkId()
}

// load reads the persisted queue; a corrupt file is discarded.
func (self *ClientEventQueue) load() {
	if self.statePath == "" {
		return
	}
	data, err := os.ReadFile(self.statePath)
	if err != nil {
		return
	}
	var pending []*queuedClientEvent
	if err := json.Unmarshal(data, &pending); err != nil {
		return
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	named := false
	for _, q := range pending {
		if q != nil && q.Event != nil && q.Event.Name != "" {
			// an older sdk saved what the platform gave it (a language list)
			q.Event.AppVersion = clientEventAppVersion(q.Event.AppVersion)
			q.Event.Locale = clientEventLocale(q.Event.Locale)
			if q.Event.eventId == "" {
				// an older sdk saved no id: the event gets one now, and keeps
				// it on disk before any send of it
				q.Event.eventId = NewId().String()
				named = true
			}
			self.pending = append(self.pending, q)
		}
	}
	if clientEventQueueCapacity < len(self.pending) {
		dropCount := len(self.pending) - clientEventQueueCapacity
		clear(self.pending[:dropCount])
		self.pending = self.pending[dropCount:]
	}
	if named {
		self.saveLocked()
	}
}

func (self *ClientEventQueue) saveLocked() {
	if self.statePath == "" {
		return
	}
	if len(self.pending) == 0 {
		os.Remove(self.statePath)
		return
	}
	data, err := json.Marshal(self.pending)
	if err != nil {
		return
	}
	_ = os.WriteFile(self.statePath, data, LocalStorageFilePermissions)
}
