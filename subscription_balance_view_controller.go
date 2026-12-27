//go:build !ios_extension && !sidecar_page

// Refresh the balance, plan and early access state visible to the current account.
package sdk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
)

// subscriptionBalanceSettings holds the view controller's tunables. The
// exported accessors bind durations as int64 millis.
type subscriptionBalanceSettings struct {
	// BackgroundPollInterval keeps the balance fresh while nothing special is
	// happening (the usage bar, the plan badge).
	BackgroundPollInterval time.Duration
	// ConfirmationPollInterval is the post-purchase poll rate, bridging the
	// gap until the server's payment webhook lands.
	ConfirmationPollInterval time.Duration
	// ConfirmationBudget is how much POLLING time a confirmation may consume
	// before giving up. It is a budget, not a wall-clock deadline: time spent
	// paused (app backgrounded, window hidden -- SetForeground(false)) does
	// not count, so a user who spends minutes in their browser typing card
	// details resumes with the budget intact.
	ConfirmationBudget time.Duration
	// FetchDeadline is how long a balance fetch may go unanswered before it
	// counts as failed: the apps' 20 s and then a verdict. Without it a fetch
	// whose answer never came back kept every later fetch out, the poll and
	// Refresh included, and a client with no snapshot loaded for the session
	// (monitor alert 213).
	FetchDeadline time.Duration
}

func defaultSubscriptionBalanceSettings() *subscriptionBalanceSettings {
	return &subscriptionBalanceSettings{
		BackgroundPollInterval:   30 * time.Second,
		ConfirmationPollInterval: 5 * time.Second,
		ConfirmationBudget:       120 * time.Second,
		FetchDeadline:            20 * time.Second,
	}
}

// SubscriptionBalanceChangeListener fires whenever the published balance or
// plan state changes. The app re-reads the Get* accessors.
type SubscriptionBalanceChangeListener interface {
	SubscriptionBalanceChanged()
}

// SubscriptionJwtOutOfSyncListener fires when the jwt's `pro` claim and the
// server's plan state disagree (in EITHER direction: an upgrade and a lapse
// both go stale in the token). The PLATFORM owns the actual refresh -- it
// calls Api.RefreshJwt (or its own auth flow), installs the new jwt, and then
// calls JwtRefreshed() on the controller so the claim tracking advances. The
// controller only owns the detection, and fires once per jwt
// (SubscriptionProTracker): again only after JwtRefreshed brought a new jwt
// whose claim still disagrees. A refresh that left the jwt as it was (it
// renewed another token, or failed) does not fire again.
type SubscriptionJwtOutOfSyncListener interface {
	// serverIsPro is the server's side of the disagreement (the source of
	// truth): true on an upgrade the jwt missed, false on a lapse.
	SubscriptionJwtOutOfSync(serverIsPro bool)
}

// SubscriptionBalanceFetchErrorListener fires when a balance fetch fails; the
// message is the api error, or errSubscriptionBalanceFetchTimeout's for a fetch
// with no answer by its deadline. The last snapshot stays published and the poll
// retries, so a client that has no snapshot yet (GetIsLoaded false) can show
// the error with a retry (Refresh) instead of loading until a poll succeeds.
type SubscriptionBalanceFetchErrorListener interface {
	Message(string)
}

// The purchase-confirmation lifecycle, delivered via
// PurchaseConfirmationListener and readable from
// GetPurchaseConfirmationState. Confirmed and ConfirmationGaveUp are TERMINAL
// states a UI must consume (show, then ClearPurchaseConfirmation) -- they are
// pushed through the listener precisely so no platform can leave a timeout
// flag unread.
const (
	// No confirmation in progress.
	PurchaseConfirmationStateIdle = "idle"
	// WaitingForConfirmation: the purchase was handed to the store/browser
	// and the controller is polling for the server to reflect it.
	PurchaseConfirmationStateWaitingForConfirmation = "waiting_for_confirmation"
	// Confirmed: the server reflects the purchase (see StartPurchaseConfirmation
	// for the exact rule). Confirmation polling has stopped.
	PurchaseConfirmationStateConfirmed = "confirmed"
	// ConfirmationGaveUp: the polling budget ran out without the server ever
	// reflecting the purchase (a lost or slow payment webhook). The money was
	// likely taken; the purchase usually still lands later -- the background
	// poll and the next launch pick it up. The UI must say so honestly
	// instead of spinning or silently staying Free.
	PurchaseConfirmationStateConfirmationGaveUp = "confirmation_gave_up"
)

// Why a confirmation gave up, from GetPurchaseConfirmationGiveUpReason. The
// two need different words: one is "we could not check", the other "the
// payment has not reached your account yet".
const (
	// the server answered and never reflected the purchase within the budget
	// (a lost or slow payment webhook)
	PurchaseConfirmationGiveUpReasonNotReflected = "not_reflected"
	// no balance fetch succeeded during the confirmation, or the last one
	// failed: the purchase state is unknown (GetLastFetchError has the error)
	PurchaseConfirmationGiveUpReasonUnreachable = "unreachable"
)

// PurchaseConfirmationListener receives every confirmation state transition
// (one of the PurchaseConfirmationState* values).
type PurchaseConfirmationListener interface {
	PurchaseConfirmationStateChanged(state string)
}

// SubscriptionBalanceRefreshCallback is told once that a fetch RefreshThen
// asked for has settled.
type SubscriptionBalanceRefreshCallback interface {
	// ok is whether the fetch succeeded: the Get* accessors then read its
	// answer, else the last snapshot (Stop settles with false too)
	BalanceRefreshed(ok bool)
}

// A RefreshThen caller, settled by the first fetch launched after the call.
type subscriptionBalanceRefreshWaiter struct {
	// the fetches launched before the call (launchedFetches then)
	launchedBefore int
	callback       SubscriptionBalanceRefreshCallback
}

// confirmationBudgetTracker meters how much running time a confirmation has
// consumed against its budget. The clock advances ONLY between resume and
// pause -- pausing (app backgrounded) freezes both the poll timer and the
// budget, so a paused confirmation can never expire (the fix for the
// windows/linux false "timed out" after a normal hosted checkout).
type confirmationBudgetTracker struct {
	budget   time.Duration
	consumed time.Duration
	// zero when paused
	runningSince time.Time
}

func (self *confirmationBudgetTracker) running() bool {
	return !self.runningSince.IsZero()
}

func (self *confirmationBudgetTracker) resume(now time.Time) {
	if self.runningSince.IsZero() {
		self.runningSince = now
	}
}

func (self *confirmationBudgetTracker) pause(now time.Time) {
	if !self.runningSince.IsZero() {
		if d := now.Sub(self.runningSince); d > 0 {
			self.consumed += d
		}
		self.runningSince = time.Time{}
	}
}

func (self *confirmationBudgetTracker) consumedAt(now time.Time) time.Duration {
	consumed := self.consumed
	if !self.runningSince.IsZero() {
		if d := now.Sub(self.runningSince); d > 0 {
			consumed += d
		}
	}
	return consumed
}

func (self *confirmationBudgetTracker) remainingAt(now time.Time) time.Duration {
	return self.budget - self.consumedAt(now)
}

func (self *confirmationBudgetTracker) expiredAt(now time.Time) bool {
	return self.remainingAt(now) <= 0
}

// SubscriptionBalanceViewController is the shared subscription-balance state
// machine for every app: one implementation of the plan/balance snapshot, the
// jwt `pro`-claim reconciliation, and the polling policy that every platform
// previously hand-rolled (apple/android SubscriptionBalanceViewModel, windows
// + linux SubscriptionBalance, web AuthContext/CheckoutReturn).
//
// It owns:
//
//   - The latest SubscriptionBalanceResult and its derivations: IsPro
//     (current_subscription != nil, the server's source of truth), the Plan
//     to show (Pro, Free, or unknown before the server answers), the used
//     balance (start - available - pending, clamped at 0), the multi-store
//     Subscriptions list, and the normalized store family of the current
//     subscription (ClassifySubscriptionStore).
//
//   - Jwt reconciliation: the jwt's `pro` claim is baked in at issue time and
//     goes stale on BOTH an upgrade and a lapse. When it disagrees with the
//     server, the controller fires SubscriptionJwtOutOfSyncListener, once per
//     jwt; the platform refreshes the jwt and reports back via JwtRefreshed.
//     The decision is SubscriptionProTracker's, which the apps that read the
//     balance themselves use too.
//
//   - The polling state machine: idle / background (default 30 s, stops once
//     the network is a supporter with a positive balance and no pending transfers) / confirmation
//     (default 5 s, with a 120 s polling BUDGET). SetForeground(false)
//     pauses the poll timer AND the budget clock together, so time the user
//     spends off in a browser typing card details does not burn the budget;
//     SetForeground(true) resumes with an immediate poll. Confirmation ends
//     in a terminal state (Confirmed / ConfirmationGaveUp) that is pushed to
//     the app -- never a silently-set flag.
//
// The controller does NOT perform the jwt refresh, open any checkout, or
// finish any store transaction. Those stay platform-owned.
type SubscriptionBalanceViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	api    *Api

	wake chan struct{}

	stateLock sync.Mutex

	settings *subscriptionBalanceSettings

	started    bool
	foreground bool
	// invalidates in-flight fetches across Stop/Start (logout/login)
	generation int

	// the fetch in flight, by its number in launchedFetches (0 for none), and
	// when it counts as failed without an answer (settings.FetchDeadline). A
	// fetch is in flight until it answers or its deadline passes, never only
	// until it answers: an answer that never came back once kept every later
	// fetch out for the session (monitor alert 213).
	inFlightFetch   int
	fetchDeadlineAt time.Time
	// the number of the fetch whose balance is the snapshot: a late answer of
	// a fetch given up at its deadline loads only when it is newer
	lastAppliedFetch int
	// fetches launched since the controller was made, numbering each fetch,
	// and the RefreshThen callers waiting on one launched after their call
	launchedFetches int
	refreshWaiters  []subscriptionBalanceRefreshWaiter
	// next scheduled poll; the zero time means "due now"
	nextPollAt time.Time
	// force one poll regardless of the background stop rule (Refresh, Start,
	// foreground resume, StartPurchaseConfirmation)
	forcePoll bool

	// confirmation
	confirming        bool
	budget            confirmationBudgetTracker
	baselineLoaded    bool
	baselineIsPro     bool
	baselineAvailable ByteCount
	confirmationState string
	// fetch outcomes during the running confirmation, for the give-up reason
	confirmationFetchSucceeded  bool
	confirmationLastFetchFailed bool
	giveUpReason                string

	// sent with every fetch so the plan fields (price tier, offer) are the
	// store's; "" lets the server resolve the tier
	storefrontCountry string
	// the last successful fetch, whole (price tier, offer, experiments)
	lastResult          *SubscriptionBalanceResult
	earlyAccessVersions snapshotVersions
	// the last failed fetch's error, "" once a fetch succeeds
	lastFetchError string

	// snapshot (server state; seeded from the jwt claims before first load)
	loaded              bool
	startBalance        ByteCount
	available           ByteCount
	pending             ByteCount
	serverIsPro         bool
	serverGuest         bool
	currentSubscription *Subscription
	subscriptions       *SubscriptionList

	// jwt claim tracking: Pro and the refresh decision, and the guest_mode
	// claim
	proTracker *SubscriptionProTracker
	jwtGuest   bool

	balanceListeners      *connect.CallbackList[SubscriptionBalanceChangeListener]
	jwtListeners          *connect.CallbackList[SubscriptionJwtOutOfSyncListener]
	confirmationListeners *connect.CallbackList[PurchaseConfirmationListener]
	fetchErrorListeners   *connect.CallbackList[SubscriptionBalanceFetchErrorListener]

	// test seams (unexported; not bound)
	nowFunc   func() time.Time
	fetchFunc func(storefrontCountry string, callback SubscriptionBalanceCallback)
}

// NewSubscriptionBalanceViewController creates a standalone controller on an
// Api. Platforms with a Device should prefer
// OpenSubscriptionBalanceViewController, which ties the controller into the
// device's view-controller lifecycle; this constructor serves platforms that
// only hold an Api (the web app, pre-login flows). The caller owns Close.
func NewSubscriptionBalanceViewController(api *Api) *SubscriptionBalanceViewController {
	return newSubscriptionBalanceViewController(api.ctx, api)
}

func newSubscriptionBalanceViewController(ctx context.Context, api *Api) *SubscriptionBalanceViewController {
	vc := newSubscriptionBalanceViewControllerWithoutRun(ctx, api)
	go vc.run()
	return vc
}

// newSubscriptionBalanceViewControllerWithoutRun is the controller without its
// polling loop; a test drives step() itself on an injected clock.
func newSubscriptionBalanceViewControllerWithoutRun(ctx context.Context, api *Api) *SubscriptionBalanceViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &SubscriptionBalanceViewController{
		ctx:                   cancelCtx,
		cancel:                cancel,
		api:                   api,
		wake:                  make(chan struct{}, 1),
		settings:              defaultSubscriptionBalanceSettings(),
		foreground:            true,
		confirmationState:     PurchaseConfirmationStateIdle,
		subscriptions:         NewSubscriptionList(),
		proTracker:            NewSubscriptionProTracker(),
		balanceListeners:      connect.NewCallbackList[SubscriptionBalanceChangeListener](),
		jwtListeners:          connect.NewCallbackList[SubscriptionJwtOutOfSyncListener](),
		confirmationListeners: connect.NewCallbackList[PurchaseConfirmationListener](),
		fetchErrorListeners:   connect.NewCallbackList[SubscriptionBalanceFetchErrorListener](),
		nowFunc:               time.Now,
	}
	vc.fetchFunc = func(storefrontCountry string, callback SubscriptionBalanceCallback) {
		api.SubscriptionBalanceForStorefront(storefrontCountry, callback)
	}
	return vc
}

// ---- lifecycle ---------------------------------------------------------------

// Start begins polling: it seeds the plan state offline from the stored jwt's
// claims (readable without any network call), fetches once immediately, and
// then keeps the balance fresh per the polling policy.
func (self *SubscriptionBalanceViewController) Start() {
	self.stateLock.Lock()
	if self.started {
		self.stateLock.Unlock()
		return
	}
	self.started = true
	self.applyJwtClaimsLocked()
	self.forcePoll = true
	self.nextPollAt = time.Time{}
	if self.confirming && self.foreground {
		self.budget.resume(self.nowFunc())
	}
	self.stateLock.Unlock()

	self.balanceChanged()
	self.scheduleWake()
}

// Stop halts all polling and clears the snapshot and any in-progress
// confirmation (logout).
func (self *SubscriptionBalanceViewController) Stop() {
	var confirmationChanged bool
	self.stateLock.Lock()
	if !self.started {
		self.stateLock.Unlock()
		return
	}
	self.started = false
	self.generation += 1
	self.inFlightFetch = 0
	self.fetchDeadlineAt = time.Time{}
	self.forcePoll = false
	self.nextPollAt = time.Time{}
	self.confirming = false
	self.budget = confirmationBudgetTracker{}
	self.giveUpReason = ""
	if self.confirmationState != PurchaseConfirmationStateIdle {
		self.confirmationState = PurchaseConfirmationStateIdle
		confirmationChanged = true
	}
	self.lastResult = nil
	self.lastFetchError = ""
	self.loaded = false
	self.startBalance = 0
	self.available = 0
	self.pending = 0
	self.serverIsPro = false
	self.serverGuest = false
	self.currentSubscription = nil
	self.subscriptions = NewSubscriptionList()
	self.proTracker.Reset()
	self.jwtGuest = false
	// no session left to read: every waiter settles without an answer
	refreshWaiters := self.refreshWaiters
	self.refreshWaiters = nil
	self.stateLock.Unlock()

	for _, waiter := range refreshWaiters {
		waiter.callback.BalanceRefreshed(false)
	}
	if confirmationChanged {
		self.confirmationStateChanged(PurchaseConfirmationStateIdle)
	}
	self.balanceChanged()
	self.scheduleWake()
}

func (self *SubscriptionBalanceViewController) Close() {
	self.cancel()
}

// SetForeground reports whether the app can usefully poll (window visible,
// app foregrounded). Backgrounding pauses the poll timers AND the
// confirmation budget clock together -- a confirmation can never expire while
// paused, so a user who spends minutes off in their browser resumes with the
// budget intact instead of a false "timed out". Foregrounding fires an
// immediate poll.
func (self *SubscriptionBalanceViewController) SetForeground(foreground bool) {
	self.stateLock.Lock()
	if self.foreground == foreground {
		self.stateLock.Unlock()
		return
	}
	self.foreground = foreground
	now := self.nowFunc()
	if foreground {
		if self.started {
			if self.confirming {
				self.budget.resume(now)
			}
			self.forcePoll = true
			self.nextPollAt = time.Time{}
		}
	} else {
		self.budget.pause(now)
	}
	self.stateLock.Unlock()

	self.scheduleWake()
}

// Refresh fetches the balance now (navigating to the account screen, a
// redeem success), regardless of the background stop rule.
func (self *SubscriptionBalanceViewController) Refresh() {
	self.stateLock.Lock()
	self.forcePoll = true
	self.nextPollAt = time.Time{}
	self.stateLock.Unlock()

	self.scheduleWake()
}

// RefreshThen fetches the balance now, as Refresh does, and tells the
// callback once a fetch launched after this call has settled: for a screen
// that waits on a fresh read (pull to refresh, the plan after a sign-in
// method was added, a start connect's gate). A fetch already in flight does
// not count, since it may have been sent before what the caller waits for.
// Without a session (before Start, after Stop) the callback is told at once
// with false. While paused (SetForeground(false)) the fetch waits for the
// resume, so a caller that cannot wait bounds its own wait.
func (self *SubscriptionBalanceViewController) RefreshThen(callback SubscriptionBalanceRefreshCallback) {
	self.stateLock.Lock()
	if !self.started {
		self.stateLock.Unlock()
		callback.BalanceRefreshed(false)
		return
	}
	self.refreshWaiters = append(self.refreshWaiters, subscriptionBalanceRefreshWaiter{
		launchedBefore: self.launchedFetches,
		callback:       callback,
	})
	self.forcePoll = true
	self.nextPollAt = time.Time{}
	self.stateLock.Unlock()

	self.scheduleWake()
}

// SetStorefrontCountry sets the store's storefront country (StoreKit
// Storefront.countryCode, Play billing region) sent with every fetch, so the
// plan fields of GetSubscriptionBalanceResult (price tier, welcome offer) are
// the store's rather than an ip estimate. "" (the default, and the desktop
// and web, which have no store) lets the server resolve the tier. A change
// fetches again.
func (self *SubscriptionBalanceViewController) SetStorefrontCountry(storefrontCountry string) {
	storefrontCountry = strings.TrimSpace(storefrontCountry)
	self.stateLock.Lock()
	if self.storefrontCountry == storefrontCountry {
		self.stateLock.Unlock()
		return
	}
	self.storefrontCountry = storefrontCountry
	self.forcePoll = true
	self.nextPollAt = time.Time{}
	self.stateLock.Unlock()

	self.scheduleWake()
}

// ---- purchase confirmation ---------------------------------------------------

// StartPurchaseConfirmation begins the post-purchase confirmation poll: after
// a checkout was handed to the store/browser (or a balance code redeemed),
// poll every ConfirmationPollInterval until the server reflects the purchase,
// giving up once the polling BUDGET (ConfirmationBudget, default 120 s of
// actual polling time -- paused time does not count) is consumed.
//
// The confirmation rule is anchored to a BASELINE captured from the last
// loaded snapshot, so a pre-existing balance can never instantly
// "confirm" a purchase (the web CheckoutReturn bug):
//
//   - upgraded to Pro (server pro flipped false -> true vs the baseline), or
//   - balance increased above the baseline (a data pack landing), or
//   - if no snapshot was ever loaded: pro with a positive balance (the
//     legacy "supporter with balance" rule; there is nothing to diff against).
//
// Calling this while a confirmation is already running restarts it (fresh
// budget, fresh baseline): each hand-back of a new purchase deserves a full
// window. Terminal states arrive via PurchaseConfirmationListener.
func (self *SubscriptionBalanceViewController) StartPurchaseConfirmation() {
	self.startPurchaseConfirmation(true)
}

// StartPlanPurchaseConfirmation is StartPurchaseConfirmation for a purchase
// that can only give the plan (Pro), never data: it waits for the server's
// Pro with data left, whatever the snapshot said before (the rule with no
// baseline). A network that is already Pro (a store's renewal, a restore, a
// purchase made on another device) confirms at the next read instead of
// polling out its budget against a baseline that can never move, and then
// hearing the purchase could not be confirmed. This is the rule the mobile
// apps' confirmation had while the controller ran only for it, with no
// snapshot (owner 2026-12-08: every app onto this controller).
func (self *SubscriptionBalanceViewController) StartPlanPurchaseConfirmation() {
	self.startPurchaseConfirmation(false)
}

// withBaseline: compare with the snapshot when one is loaded
// (StartPurchaseConfirmation); without, the rule with no baseline
// (StartPlanPurchaseConfirmation).
func (self *SubscriptionBalanceViewController) startPurchaseConfirmation(withBaseline bool) {
	self.stateLock.Lock()
	now := self.nowFunc()
	self.confirming = true
	self.budget = confirmationBudgetTracker{budget: self.settings.ConfirmationBudget}
	if self.started && self.foreground {
		self.budget.resume(now)
	}
	self.baselineLoaded = withBaseline && self.loaded
	self.baselineIsPro = self.serverIsPro
	self.baselineAvailable = self.available
	self.confirmationFetchSucceeded = false
	self.confirmationLastFetchFailed = false
	self.giveUpReason = ""
	self.confirmationState = PurchaseConfirmationStateWaitingForConfirmation
	self.forcePoll = true
	self.nextPollAt = time.Time{}
	self.stateLock.Unlock()

	self.confirmationStateChanged(PurchaseConfirmationStateWaitingForConfirmation)
	self.scheduleWake()
}

// CancelPurchaseConfirmation ends a confirmation whose purchase will not land
// (the store refused the card): its poll stops at once, without the give-up's
// terminal state, and the state is Idle again. The background poll goes on
// as before the purchase.
func (self *SubscriptionBalanceViewController) CancelPurchaseConfirmation() {
	self.stateLock.Lock()
	if !self.confirming && self.confirmationState == PurchaseConfirmationStateIdle {
		self.stateLock.Unlock()
		return
	}
	self.confirming = false
	self.budget = confirmationBudgetTracker{}
	self.giveUpReason = ""
	self.confirmationState = PurchaseConfirmationStateIdle
	// the next poll at the background interval, not the confirmation's
	self.nextPollAt = self.nowFunc().Add(self.settings.BackgroundPollInterval)
	self.stateLock.Unlock()

	self.confirmationStateChanged(PurchaseConfirmationStateIdle)
	self.scheduleWake()
}

// ClearPurchaseConfirmation acknowledges a terminal confirmation state
// (Confirmed or ConfirmationGaveUp), returning to Idle. It does not stop a
// confirmation still in progress.
func (self *SubscriptionBalanceViewController) ClearPurchaseConfirmation() {
	self.stateLock.Lock()
	if self.confirming || self.confirmationState == PurchaseConfirmationStateIdle {
		self.stateLock.Unlock()
		return
	}
	self.confirmationState = PurchaseConfirmationStateIdle
	self.giveUpReason = ""
	self.stateLock.Unlock()

	self.confirmationStateChanged(PurchaseConfirmationStateIdle)
}

// GetPurchaseConfirmationState returns the current
// PurchaseConfirmationState* value.
func (self *SubscriptionBalanceViewController) GetPurchaseConfirmationState() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.confirmationState
}

// GetPurchaseConfirmationGiveUpReason is why the confirmation gave up, one of
// the PurchaseConfirmationGiveUpReason* values, while the state is
// ConfirmationGaveUp; "" otherwise.
func (self *SubscriptionBalanceViewController) GetPurchaseConfirmationGiveUpReason() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.confirmationState != PurchaseConfirmationStateConfirmationGaveUp {
		return ""
	}
	return self.giveUpReason
}

// GetConfirmationBudgetRemainingMillis returns how much polling budget the
// in-progress confirmation has left, for a UI countdown. 0 when no
// confirmation is running.
func (self *SubscriptionBalanceViewController) GetConfirmationBudgetRemainingMillis() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.confirming {
		return 0
	}
	remaining := self.budget.remainingAt(self.nowFunc())
	if remaining < 0 {
		return 0
	}
	return remaining.Milliseconds()
}

// ---- jwt reconciliation ------------------------------------------------------

// JwtRefreshed tells the controller the platform installed a (freshly
// refreshed) jwt on the Api, so the claim tracking advances from the real new
// token. If the jwt changed and its claim STILL disagrees with the server, the
// next poll fires SubscriptionJwtOutOfSyncListener again; the same jwt does
// not fire again. Pro stays the server's once a balance has loaded.
func (self *SubscriptionBalanceViewController) JwtRefreshed() {
	self.stateLock.Lock()
	previousGuest := self.jwtGuest
	proChanged := self.applyJwtClaimsLocked()
	changed := proChanged || previousGuest != self.jwtGuest
	self.stateLock.Unlock()

	if changed {
		self.balanceChanged()
	}
}

// Reads the claims of the Api's jwt, and reports whether Pro changed (only
// before a balance has loaded). caller must hold stateLock
func (self *SubscriptionBalanceViewController) applyJwtClaimsLocked() bool {
	byJwt := self.api.GetByJwt()
	_, self.jwtGuest = parseJwtProGuestClaims(byJwt)
	return self.proTracker.SetJwt(byJwt)
}

func parseJwtProGuestClaims(byJwt string) (pro bool, guest bool) {
	if byJwt == "" {
		return false, false
	}
	claims := gojwt.MapClaims{}
	if _, _, err := gojwt.NewParser().ParseUnverified(byJwt, claims); err != nil {
		return false, false
	}
	if v, ok := claims["pro"].(bool); ok {
		pro = v
	}
	if v, ok := claims["guest_mode"].(bool); ok {
		guest = v
	}
	return
}

// ---- snapshot accessors ------------------------------------------------------

// GetIsPro is the plan state: the server's current_subscription != nil once a
// snapshot has loaded, seeded from the jwt's `pro` claim before that.
func (self *SubscriptionBalanceViewController) GetIsPro() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.isProLocked()
}

// caller must hold stateLock
func (self *SubscriptionBalanceViewController) isProLocked() bool {
	return self.proTracker.GetIsPro()
}

// The plan to show, one of the ShownPlan* values
// (SubscriptionProTracker.GetShownPlan): the server's answer once a snapshot
// has loaded; before that Pro when the jwt's claim is, else unknown, while the
// first fetch is on its way and after it failed (GetLastFetchError), never
// Free.
func (self *SubscriptionBalanceViewController) GetShownPlan() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.proTracker.GetShownPlan()
}

// GetIsGuest reports a legacy guest network, one with no login method: the
// server's `guest` once a snapshot has loaded, or the jwt's guest_mode claim.
// The claim alone is not enough: every token refresh signs the jwt without it,
// so a refreshed guest would read as a normal account and could be sold a plan
// for a network nothing can sign back in to. A claim that is still set (an
// older server, or a guest that just added a login method and has not
// refreshed yet) keeps reading as a guest until the jwt is re-signed.
func (self *SubscriptionBalanceViewController) GetIsGuest() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.jwtGuest || (self.loaded && self.serverGuest)
}

// The beta snapshot for program from the controller's last plan read, rebuilt
// on every read: SubscriptionBalanceChangeListener fires after each one, and
// there is no push (Q9). Before the first read, and after Stop, it is
// EarlyAccessViewHidden.
func (self *SubscriptionBalanceViewController) GetEarlyAccess(program string) *EarlyAccessSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	guest := self.jwtGuest || (self.loaded && self.serverGuest)
	snapshot := newEarlyAccessSnapshot(program, self.lastResult, guest)
	snapshot.Version = self.earlyAccessVersions.of(snapshot)
	return snapshot
}

// Asks for program's beta and, once the server takes it,
// reads the plan again so GetEarlyAccess shows the waitlist.
func (self *SubscriptionBalanceViewController) RequestEarlyAccess(program string, callback EarlyAccessCallback) {
	self.api.EarlyAccessRequest(&EarlyAccessArgs{Program: program}, self.refreshAfterEarlyAccess(callback))
}

// Leaves program's waitlist or beta and, once the server
// takes it, reads the plan again, which turns Burner and Bot off. Nothing on
// the device is deleted (Q19).
func (self *SubscriptionBalanceViewController) LeaveEarlyAccess(program string, callback EarlyAccessCallback) {
	self.api.EarlyAccessLeave(&EarlyAccessArgs{Program: program}, self.refreshAfterEarlyAccess(callback))
}

// Only an accepted action requires a fresh plan.
func (self *SubscriptionBalanceViewController) refreshAfterEarlyAccess(callback EarlyAccessCallback) EarlyAccessCallback {
	return connect.NewApiCallback[*EarlyAccessResult](func(result *EarlyAccessResult, err error) {
		if err == nil && result != nil && result.Error == nil {
			self.Refresh()
		}
		if callback != nil {
			callback.Result(result, err)
		}
	})
}

// GetIsLoaded reports whether at least one balance fetch succeeded this
// session. The byte-count accessors are meaningful only once loaded.
func (self *SubscriptionBalanceViewController) GetIsLoaded() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.loaded
}

// GetStartBalanceByteCount is the balance the network started the day with.
func (self *SubscriptionBalanceViewController) GetStartBalanceByteCount() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.startBalance
}

// GetAvailableByteCount is the remaining available balance.
func (self *SubscriptionBalanceViewController) GetAvailableByteCount() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.available
}

// GetPendingByteCount is the balance tied up in open transfers.
func (self *SubscriptionBalanceViewController) GetPendingByteCount() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.pending
}

// GetUsedBalanceByteCount is the derived used balance:
// start - available - pending, clamped at 0 (the server values are sampled
// independently, so the raw difference can transiently go negative; the
// rule is UsedBalanceByteCount's).
func (self *SubscriptionBalanceViewController) GetUsedBalanceByteCount() ByteCount {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return usedBalanceByteCount(self.startBalance, self.available, self.pending)
}

// GetCurrentSubscription is ONE of the active subscriptions, or nil (the
// server's plan indicator). Use GetSubscriptions for the full per-store set.
func (self *SubscriptionBalanceViewController) GetCurrentSubscription() *Subscription {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.currentSubscription
}

// GetSubscriptions is every store currently billing this network, one entry
// per store, so each can be offered its own cancel path.
func (self *SubscriptionBalanceViewController) GetSubscriptions() *SubscriptionList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.subscriptions
}

// GetSubscriptionBalanceResult is the last successful fetch, whole: the plan
// fields the derived accessors do not cover (price tier, welcome offer,
// experiments, active balances). nil before the first successful fetch and
// after Stop.
func (self *SubscriptionBalanceViewController) GetSubscriptionBalanceResult() *SubscriptionBalanceResult {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.lastResult
}

// GetLastFetchError is the error of the last balance fetch when it failed, ""
// once a fetch succeeds. SubscriptionBalanceFetchErrorListener delivers the
// same message as it happens.
func (self *SubscriptionBalanceViewController) GetLastFetchError() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.lastFetchError
}

// GetCurrentStore is the normalized store family
// (ClassifySubscriptionStore) of the current subscription: one of the
// SubscriptionStore* values, or "" when there is no current subscription.
func (self *SubscriptionBalanceViewController) GetCurrentStore() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.currentSubscription == nil {
		return ""
	}
	return ClassifySubscriptionStore(self.currentSubscription.Store)
}

// ---- settings ----------------------------------------------------------------

func (self *SubscriptionBalanceViewController) GetBackgroundPollIntervalMillis() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.settings.BackgroundPollInterval.Milliseconds()
}

func (self *SubscriptionBalanceViewController) SetBackgroundPollIntervalMillis(millis int64) {
	self.stateLock.Lock()
	self.settings.BackgroundPollInterval = time.Duration(millis) * time.Millisecond
	self.stateLock.Unlock()
	self.scheduleWake()
}

func (self *SubscriptionBalanceViewController) GetConfirmationPollIntervalMillis() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.settings.ConfirmationPollInterval.Milliseconds()
}

func (self *SubscriptionBalanceViewController) SetConfirmationPollIntervalMillis(millis int64) {
	self.stateLock.Lock()
	self.settings.ConfirmationPollInterval = time.Duration(millis) * time.Millisecond
	self.stateLock.Unlock()
	self.scheduleWake()
}

func (self *SubscriptionBalanceViewController) GetConfirmationBudgetMillis() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.settings.ConfirmationBudget.Milliseconds()
}

// SetConfirmationBudgetMillis applies to the NEXT StartPurchaseConfirmation;
// an in-progress confirmation keeps the budget it started with.
func (self *SubscriptionBalanceViewController) SetConfirmationBudgetMillis(millis int64) {
	self.stateLock.Lock()
	self.settings.ConfirmationBudget = time.Duration(millis) * time.Millisecond
	self.stateLock.Unlock()
}

// ---- listeners ---------------------------------------------------------------

func (self *SubscriptionBalanceViewController) AddSubscriptionBalanceChangeListener(listener SubscriptionBalanceChangeListener) Sub {
	callbackId := self.balanceListeners.Add(listener)
	return newSub(func() {
		self.balanceListeners.Remove(callbackId)
	})
}

func (self *SubscriptionBalanceViewController) AddSubscriptionJwtOutOfSyncListener(listener SubscriptionJwtOutOfSyncListener) Sub {
	callbackId := self.jwtListeners.Add(listener)
	return newSub(func() {
		self.jwtListeners.Remove(callbackId)
	})
}

func (self *SubscriptionBalanceViewController) AddPurchaseConfirmationListener(listener PurchaseConfirmationListener) Sub {
	callbackId := self.confirmationListeners.Add(listener)
	return newSub(func() {
		self.confirmationListeners.Remove(callbackId)
	})
}

func (self *SubscriptionBalanceViewController) AddSubscriptionBalanceFetchErrorListener(listener SubscriptionBalanceFetchErrorListener) Sub {
	callbackId := self.fetchErrorListeners.Add(listener)
	return newSub(func() {
		self.fetchErrorListeners.Remove(callbackId)
	})
}

func (self *SubscriptionBalanceViewController) balanceFetchFailed(message string) {
	for _, listener := range self.fetchErrorListeners.Get() {
		connect.HandleError(func() {
			listener.Message(message)
		})
	}
}

func (self *SubscriptionBalanceViewController) balanceChanged() {
	for _, listener := range self.balanceListeners.Get() {
		connect.HandleError(func() {
			listener.SubscriptionBalanceChanged()
		})
	}
}

func (self *SubscriptionBalanceViewController) jwtOutOfSync(serverIsPro bool) {
	for _, listener := range self.jwtListeners.Get() {
		connect.HandleError(func() {
			listener.SubscriptionJwtOutOfSync(serverIsPro)
		})
	}
}

func (self *SubscriptionBalanceViewController) confirmationStateChanged(state string) {
	for _, listener := range self.confirmationListeners.Get() {
		connect.HandleError(func() {
			listener.PurchaseConfirmationStateChanged(state)
		})
	}
}

// ---- polling machine ---------------------------------------------------------

func (self *SubscriptionBalanceViewController) scheduleWake() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// run is the polling loop. Each step fires a due poll and/or retires an
// expired confirmation budget, then arms a timer for the earliest next
// deadline (next poll, budget expiry). Paused (background) or fully stopped
// states arm no timer at all.
func (self *SubscriptionBalanceViewController) run() {
	var timer *time.Timer
	var timerC <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	armTimer := func(delay time.Duration, arm bool) {
		if timer != nil && !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if !arm {
			timerC = nil
			return
		}
		if delay < 0 {
			delay = 0
		}
		if timer == nil {
			timer = time.NewTimer(delay)
		} else {
			timer.Reset(delay)
		}
		timerC = timer.C
	}

	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-timerC:
		}
		delay, arm := self.step()
		armTimer(delay, arm)
	}
}

// step advances the state machine once and reports the delay until the next
// deadline (arm == false when there is none).
func (self *SubscriptionBalanceViewController) step() (delay time.Duration, arm bool) {
	var launchFetch bool
	var generation int
	var fetchNumber int
	var storefrontCountry string
	var gaveUp bool
	var expired bool
	var expiredWaiters []subscriptionBalanceRefreshWaiter

	self.stateLock.Lock()
	now := self.nowFunc()

	if !self.started || !self.foreground {
		// fully paused: no polls, and the confirmation budget is frozen too
		self.stateLock.Unlock()
		return 0, false
	}

	// a fetch still unanswered at its deadline fails, as an error answer does,
	// and the next fetch may launch. Its answer may still come: a balance
	// loads when it is newer than the snapshot, a failure is dropped
	// (fetchDone).
	if self.inFlightFetch != 0 && !now.Before(self.fetchDeadlineAt) {
		expiredWaiters = self.fetchFailedLocked(self.inFlightFetch, errSubscriptionBalanceFetchTimeout.Error())
		self.inFlightFetch = 0
		self.fetchDeadlineAt = time.Time{}
		expired = true
	}

	// retire an exhausted confirmation budget
	if self.confirming && self.budget.expiredAt(now) {
		self.confirming = false
		self.budget = confirmationBudgetTracker{}
		self.confirmationState = PurchaseConfirmationStateConfirmationGaveUp
		if self.confirmationFetchSucceeded && !self.confirmationLastFetchFailed {
			self.giveUpReason = PurchaseConfirmationGiveUpReasonNotReflected
		} else {
			self.giveUpReason = PurchaseConfirmationGiveUpReasonUnreachable
		}
		gaveUp = true
	}

	// the background poll stops once the network is a supporter with a
	// positive balance and no pending transfers. Confirmation and forced
	// (Refresh) polls always run.
	pollEligible := self.confirming || self.forcePoll || !self.supporterWithBalanceLocked()

	pollDue := self.forcePoll || !now.Before(self.nextPollAt)
	if pollEligible && pollDue && self.inFlightFetch == 0 {
		self.forcePoll = false
		interval := self.settings.BackgroundPollInterval
		if self.confirming {
			interval = self.settings.ConfirmationPollInterval
		}
		self.nextPollAt = now.Add(interval)
		self.launchedFetches += 1
		fetchNumber = self.launchedFetches
		self.inFlightFetch = fetchNumber
		self.fetchDeadlineAt = now.Add(self.settings.FetchDeadline)
		generation = self.generation
		storefrontCountry = self.storefrontCountry
		launchFetch = true
	}

	// earliest next deadline
	if pollEligible && self.inFlightFetch == 0 {
		delay = self.nextPollAt.Sub(now)
		arm = true
	}
	if self.inFlightFetch != 0 {
		fetchDelay := self.fetchDeadlineAt.Sub(now)
		if !arm || fetchDelay < delay {
			delay = fetchDelay
		}
		arm = true
	}
	if self.confirming && self.budget.running() {
		budgetDelay := self.budget.remainingAt(now)
		if !arm || budgetDelay < delay {
			delay = budgetDelay
		}
		arm = true
	}
	self.stateLock.Unlock()

	if expired {
		self.balanceFetchFailed(errSubscriptionBalanceFetchTimeout.Error())
		for _, waiter := range expiredWaiters {
			waiter.callback.BalanceRefreshed(false)
		}
	}
	if gaveUp {
		self.confirmationStateChanged(PurchaseConfirmationStateConfirmationGaveUp)
	}
	if launchFetch {
		callback := connect.NewApiCallback[*SubscriptionBalanceResult](
			func(result *SubscriptionBalanceResult, err error) {
				self.fetchDone(generation, fetchNumber, result, err)
			},
		)
		self.fetchFunc(storefrontCountry, callback)
	}
	return
}

// caller must hold stateLock
func (self *SubscriptionBalanceViewController) supporterWithBalanceLocked() bool {
	return self.loaded && self.serverIsPro && self.available > 0 && self.pending == 0
}

// fetchNumber is the fetch's place in launchedFetches: it settles the
// RefreshThen callers that asked before it was launched.
func (self *SubscriptionBalanceViewController) fetchDone(generation int, fetchNumber int, result *SubscriptionBalanceResult, err error) {
	var confirmed bool
	var jwtDisagrees bool
	var serverIsPro bool

	self.stateLock.Lock()
	if generation != self.generation {
		// a Stop (logout) superseded this fetch
		self.stateLock.Unlock()
		return
	}
	// false for a fetch given up at its deadline (step), whose answer came late
	inFlight := fetchNumber == self.inFlightFetch
	if inFlight {
		self.inFlightFetch = 0
		self.fetchDeadlineAt = time.Time{}
	}
	failed := err != nil || result == nil
	if !inFlight && (failed || fetchNumber <= self.lastAppliedFetch) {
		// the deadline reported this fetch failed already, or a newer
		// balance is the snapshot: the figures never go back
		self.stateLock.Unlock()
		return
	}
	if failed {
		// keep the last snapshot; the poll retries. Report the failure: with
		// no snapshot yet a client otherwise loads until a poll succeeds.
		message := "no balance"
		if err != nil {
			message = err.Error()
		}
		settledWaiters := self.fetchFailedLocked(fetchNumber, message)
		self.stateLock.Unlock()
		self.balanceFetchFailed(message)
		for _, waiter := range settledWaiters {
			waiter.callback.BalanceRefreshed(false)
		}
		self.scheduleWake()
		return
	}

	settledWaiters := self.takeRefreshWaitersLocked(fetchNumber)
	self.lastAppliedFetch = fetchNumber
	self.loaded = true
	self.lastResult = result
	self.lastFetchError = ""
	if self.confirming {
		self.confirmationFetchSucceeded = true
		self.confirmationLastFetchFailed = false
	}
	self.startBalance = result.StartBalanceByteCount
	self.available = result.BalanceByteCount
	self.pending = result.OpenTransferByteCount
	self.currentSubscription = result.CurrentSubscription
	self.serverGuest = result.Guest
	if result.Subscriptions != nil {
		self.subscriptions = result.Subscriptions
	} else {
		self.subscriptions = NewSubscriptionList()
	}
	// The server is the source of truth for Pro: current_subscription is set
	// exactly when the network is Pro.
	serverIsPro = result.CurrentSubscription != nil
	self.serverIsPro = serverIsPro

	// jwt reconciliation, both directions: one refresh per jwt, asked again
	// only once JwtRefreshed brings another jwt that still disagrees
	jwtDisagrees = self.proTracker.BalanceLoaded(serverIsPro)

	if self.confirming && self.purchaseConfirmedLocked() {
		self.confirming = false
		self.budget = confirmationBudgetTracker{}
		self.confirmationState = PurchaseConfirmationStateConfirmed
		confirmed = true
	}
	self.stateLock.Unlock()

	if jwtDisagrees {
		self.jwtOutOfSync(serverIsPro)
	}
	if confirmed {
		self.confirmationStateChanged(PurchaseConfirmationStateConfirmed)
	}
	self.balanceChanged()
	// after the change listeners, so a waiter reads the new snapshot
	for _, waiter := range settledWaiters {
		waiter.callback.BalanceRefreshed(true)
	}
	// re-arm: the mode may have changed (confirmation ended, or supporter
	// pending transfers cleared and the background poll can stop)
	self.scheduleWake()
}

// errSubscriptionBalanceFetchTimeout is the failure of a fetch with no answer
// by its deadline (settings.FetchDeadline).
var errSubscriptionBalanceFetchTimeout = errors.New("balance read timed out")

// Fetch fetchNumber failed, with an error answer or at its deadline: the last
// snapshot stays, the error is the last fetch's, and the plan stays the
// server's last answer, or before one Pro by the claim or unknown, never Free
// (GetShownPlan). Returns the RefreshThen callers it settles, to be told false
// once the lock is released, after the fetch error listeners. Caller must hold
// stateLock.
func (self *SubscriptionBalanceViewController) fetchFailedLocked(fetchNumber int, message string) []subscriptionBalanceRefreshWaiter {
	self.lastFetchError = message
	if self.confirming {
		self.confirmationLastFetchFailed = true
	}
	self.proTracker.BalanceFailed()
	return self.takeRefreshWaitersLocked(fetchNumber)
}

// The RefreshThen callers a fetch settles: those that asked before it was
// launched. Caller must hold stateLock.
func (self *SubscriptionBalanceViewController) takeRefreshWaitersLocked(fetchNumber int) []subscriptionBalanceRefreshWaiter {
	var settled []subscriptionBalanceRefreshWaiter
	waiting := self.refreshWaiters[:0]
	for _, waiter := range self.refreshWaiters {
		if waiter.launchedBefore < fetchNumber {
			settled = append(settled, waiter)
		} else {
			waiting = append(waiting, waiter)
		}
	}
	self.refreshWaiters = waiting
	return settled
}

// caller must hold stateLock; see StartPurchaseConfirmation for the rule
func (self *SubscriptionBalanceViewController) purchaseConfirmedLocked() bool {
	if self.baselineLoaded {
		return (self.serverIsPro && !self.baselineIsPro) ||
			self.available > self.baselineAvailable
	}
	return self.serverIsPro && self.available > 0
}
