//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_view_controller.go -- the plan sheets of the signed-in
// shell (DESIGN-UI T63 to T68): the compute plans, a larger plan, credits and a
// coin's invoice, asking those who may buy, starting an enclave
// (sidecar_compute_plans_launch.go), and the first suggestions. One controller
// serves the shell, so a payment outlives the screen that began it, and what
// needed paying for goes on after it.
//
// The sheet has one button, and the snapshot says what it does or why it can't
// be pressed (Button). A press hands back the offer it was drawn with
// (OfferId), so a payment is only ever for what was on the screen.
//
// What a guest buys could not be found again, so a guest adds a sign-in first,
// for every way to pay (UI-88). The sheet says why before the press
// (Button.SignInFirst), and once the network is no guest's the same payment goes
// on by itself: the plan or the amount, and the way to pay, are kept for it, over
// a restart too. Another network's sign-in, a cancel, or another choice drops it.
//
// Where only the account's own sign-in buys and none is held here, a press asks for
// it in the same way (sidecar_compute_account_sign_in.go).
//
// What only an app can do comes as a handoff: read the store, open the store's
// sheet or a page, add a sign-in, finish a transaction. An app takes each one
// once (TakeHandoff) and says how it went (HandoffDone).
//
// A store's purchase survives a restart: the app keeps the store's proof on
// disk before it says anything here, hands it over at each start
// (ReportPurchase), and forgets it when the finish or acknowledge handoff says
// so. This controller reports it until the server's answer is final. The proof
// and the app's Api stay in memory, out of the snapshot, and are dropped at
// Stop. The payment itself, a page or an invoice, what was chosen for an enclave and the
// suggestion survive one too: this controller keeps them on the device by itself, for the
// person in the network, before anything that takes money opens
// (sidecar_compute_plans_kept.go).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"sync"
	"time"
)

type SidecarComputePlansListener interface {
	// The snapshot changed. Called on a Go thread.
	ComputePlansChanged()
}

// The tunables of the plan sheets.
type sidecarComputePlansSettings struct {
	view *sidecarViewSettings
	// How long a press waits for the app to know whether the network is a
	// guest's, and for the store to answer a read. Past it the press failed and
	// can be made again. The store's answer comes over the network, so this is a
	// request's timeout.
	HandoffTimeout time.Duration
	// How long a payment is waited for after a restart. One finished later shows
	// in the plans by itself.
	KeptPaymentAge time.Duration
	// How long the service lets a checkout page take money, its CheckoutExpireTime.
	// A page stays open that long here though this device's clock, when it is
	// ahead, says that it expired.
	CheckoutPageAge time.Duration
	// How long its sheet opens again after a restart: the person was away to pay
	// it. Later it would open over something else.
	KeptSheetAge time.Duration
	// How long after a payment's answer was lost it can't be made again, however
	// often it is checked. A store or a bank can take minutes to send a charge.
	UnknownPaymentHold time.Duration
	// Whether the service takes pay as you go's change from an app too, and not
	// from ur.io's page alone (sidecarComputeBuild.paygo).
	PaygoInApps bool
}

func defaultSidecarComputePlansSettings() *sidecarComputePlansSettings {
	return &sidecarComputePlansSettings{
		view:               defaultSidecarViewSettings(),
		HandoffTimeout:     30 * time.Second,
		KeptPaymentAge:     24 * time.Hour,
		CheckoutPageAge:    time.Hour,
		KeptSheetAge:       30 * time.Minute,
		UnknownPaymentHold: 10 * time.Minute,
		PaygoInApps:        true,
	}
}

// Where the plan sheets read and write. Its errors are sidecarReadError for a
// read, sidecarComputeActError for a refusal, and any other for a lost answer.
type sidecarComputePlansSource interface {
	sidecarViewMember
	sidecarComputeEnclaveSource
	// Which sheet the action needs. From memory. asked is whether the person
	// opened it: something then always opens, also while pay as you go covers it.
	prompt(catalog *sidecarComputeCatalog, build sidecarComputeBuild, action string, asked bool) sidecarComputePrompt
	// Opens a checkout for the plan as shown has it. A page with no url is a plan
	// changed in place, which charges.
	subscribe(ctx context.Context, shown *sidecarComputeCatalog, plan string) (*sidecarComputePage, error)
	// Has the plan in force as shown has it renew as plan, and charges nothing. From when
	// it holds.
	changeAtRenewal(ctx context.Context, shown *sidecarComputeCatalog, plan string) (startMillis int64, err error)
	// Opens a checkout page, or a coin's invoice, the other nil. Neither takes a
	// payment.
	buyCredits(ctx context.Context, shown *sidecarComputeCatalog, credits int64, method string) (*sidecarComputePage, *sidecarComputeInvoiceAnswer, error)
	// Whether the account's own sign-in is held here (sidecar_compute_account_sign_in.go).
	// From memory.
	holdsAccountSignIn() bool
	request(ctx context.Context, action string) error
	// Stripe's page where a subscription is ended.
	managePage(ctx context.Context) (url string, err error)
	paygo(ctx context.Context) (*sidecarComputePaygoMeter, error)
	// The page to turn pay as you go on with limits, or with nil turns it off.
	setPaygo(ctx context.Context, limits *sidecarComputePaygoLimits) (checkoutUrl string, err error)
	// Pay as you go changed: the balance's page reads again.
	paygoMoved()
	notNow(ctx context.Context, action string) error
	// What keeping the bytes costs, nil when it is too little to say. From
	// memory.
	storage(byteCount int64) *sidecarComputeStorageCost
	// Reports a store's proof with the app's own Api. Making it again is safe.
	report(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error)
	// Calls changed when the balance or the plan may have, needed when an action
	// was refused for the balance, and kept with the bytes a file adds.
	listen(changed func(), needed func(action string), kept func(byteCount int64)) Sub
}

// A checkout page, good until it expires; 0 when it does not say.
type sidecarComputePage struct {
	url           string
	expiresMillis int64
}

// What keeping a file costs, before it is kept.
type sidecarComputeStorageCost struct {
	byteCount        int64
	retentionNanoUsd int64
	monthNanoUsd     int64
}

// What an app is asked to do (SidecarComputeHandoff.Kind).
const (
	// read every plan's product and the account's subscriptions: StoreProduct
	// and StoreSubscription for each, then HandoffDone
	SidecarComputeHandoffReadStore = "read_store"
	// open the store's sheet for the product, for the account id given
	SidecarComputeHandoffBuyInStore = "buy_in_store"
	SidecarComputeHandoffOpenUrl    = "open_url"
	SidecarComputeHandoffAddSignIn  = "add_sign_in"
	// open the app's sign-in to the account (NetworkSpace.KeepAccountSignIn), then
	// HandoffDone: SidecarComputeOutcomeDone once it was kept
	SidecarComputeHandoffAccountSignIn = "account_sign_in"
	// read again whether the network is a guest's, then SetGuest
	SidecarComputeHandoffCheckGuest = "check_guest"
	// the server is done with the proof: finish the App Store's transaction, or
	// acknowledge Play's subscription, and then forget the proof
	SidecarComputeHandoffFinish      = "finish"
	SidecarComputeHandoffAcknowledge = "acknowledge"
	// the server is done with the proof: only forget it. A proof the server does
	// not hold yet gets none of the three: the app keeps it, and the App Store's
	// transaction open
	SidecarComputeHandoffForget = "forget"
)

// How a handoff went (HandoffDone).
const (
	SidecarComputeOutcomeDone      = "done"
	SidecarComputeOutcomeFailed    = "failed"
	SidecarComputeOutcomeCancelled = "cancelled"
	// the store will finish it later, as with a purchase someone must approve
	SidecarComputeOutcomePending = "pending"
	// the store's sheet went away without an answer
	SidecarComputeOutcomeUnknown = "unknown"
)

// Whether the network is a guest's, whose purchases nothing could sign back in to
// (SetGuest).
const (
	SidecarComputeGuestUnknown = ""
	SidecarComputeGuestYes     = "yes"
	SidecarComputeGuestNo      = "no"
)

// The state of asking those who may buy (SidecarComputePlansSnapshot.RequestState).
const (
	SidecarComputeRequestNone    = ""
	SidecarComputeRequestSending = "sending"
	SidecarComputeRequestSent    = "sent"
	SidecarComputeRequestFailed  = "failed"
)

// What the plan sheets are, as the snapshot is made from. Immutable once set.
type sidecarComputePlansState struct {
	build sidecarComputeBuild
	guest string
	// the store that renews UR Pro for the network, as the server names it
	proStore string
	// where UR Pro renews, one for each market
	proRenewals []sidecarComputeProRenewal
	// opening the page where one is ended
	manageState string

	read    sidecarRead
	catalog *sidecarComputeCatalog

	sheet  string
	action string
	// the sheet waits for the catalog to settle what it shows, and for one opened
	// by an action, which sheet it is
	resolving bool
	byAction  bool
	// it was asked for by a refusal and not by the person, who can silence it
	prompted bool
	raiseCap bool
	chosen   string
	storage  *sidecarComputeStorageCost

	// the store's own price of each product, nil until it answered
	storePrices map[string]string
	storeFailed bool

	credits int64
	method  string
	// the most dollars the network can add now, from a refusal that said it, 0
	// for no more than the catalog says
	limitCredits int64
	// the method sells less at once, so the amount was lowered
	creditsLowered bool

	purchase sidecarComputePurchase
	// the payments the sheets went on from, for as long as they are looked for
	earlier []sidecarComputeEarlier
	// one of them has a page that could still be paid when the sheet opened or was
	// last read
	pageLeft bool
	// it is being read whether the purchase went through, as the person asked, or
	// before its page is left for another choice, or why the last such read did
	// not answer
	checking     bool
	choosing     bool
	checkErrorId string
	// the balance before the credits were bought, nil when it could not be read
	before *sidecarComputeAmounts
	// the balance as last read while credits are waited for, nil before that
	amounts *sidecarComputeAmounts
	invoice *sidecarComputeInvoice
	// when the page or the invoice expires, 0 for never
	expiresMillis int64
	expired       bool
	// from when a payment that no one can tell of may be paid again, 0 once that
	// is past and for any other
	againMillis int64

	requestState   string
	requestErrorId string

	launch sidecarComputeLaunchState

	paygo      sidecarComputePaygoState
	planChange sidecarComputeChangeState

	suggestion string
	handoffs   []sidecarComputeHandoff
}

type sidecarComputeHandoff struct {
	handoffId        int64
	kind             string
	productId        string
	accountId        string
	replaceProductId string
	replaceMode      string
	url              string
	proofId          string
}

// The plan sheets of the signed-in shell. It is safe for concurrent use.
type SidecarComputePlansViewController struct {
	*sidecarView[sidecarComputePlansState]

	settings *sidecarComputePlansSettings
	source   sidecarComputePlansSource
	// for the view's goroutine
	purchases *sidecarKeptPurchases

	// the handoffs no app has taken yet
	handoffLock sync.Mutex
	untaken     map[int64]bool

	// the rest is for the view's goroutine
	handoffId  int64
	purchaseId int64

	refreshAsks sidecarViewAsks
	// a change came while a read was out, which may have been before it
	refreshAgain bool
	neededAsks   sidecarViewAsks
	answeredAt   time.Time

	// a purchase's steps before anything opened
	purchaseAsks  sidecarViewAsks
	purchaseSends sidecarViewSends
	// the end of the page or the invoice shown
	expireAsks sidecarViewAsks
	// the time until a payment that no one can tell of may be paid again
	againAsks  sidecarViewAsks
	otherSends sidecarViewSends

	store     *sidecarComputeStoreRead
	storeAsks sidecarViewAsks
	// a payment waits for the store's read, or to know whether the network is a
	// guest's
	storeWaits bool
	guestWaits bool
	// from start to stop, while a payment may go on by itself
	follows bool
	// sidecar_compute_plans_account.go
	account sidecarComputePlansAccountRead

	paygo sidecarReader[sidecarComputePlansState, *sidecarComputePaygoMeter]
	// the last pages that opened for it, to turn it on and any other
	paygoHandoffId     int64
	paygoPageHandoffId int64

	// the question about the plan's change that waits for the store's read, 0 for none,
	// and the store's sheet that opened for one last
	changeWaits     int64
	changeHandoffId int64
	changeAsks      sidecarViewAsks

	proofs map[string]*sidecarComputeProof

	// the start of an enclave, on its sheet (T67)
	launch *sidecarEnclaveLaunchFlow[sidecarComputePlansState]
}

// What the app read from its store so far, for one handoff.
type sidecarComputeStoreRead struct {
	handoffId int64
	prices    map[string]string
	owned     []sidecarComputeStoreOwned
}

// A store's proof of a purchase, reported until the answer is final.
type sidecarComputeProof struct {
	api          *Api
	market       string
	purchaseJson string
	purchaseId   int64
	attempt      int
	// the person was told that it paid for another network; it is still
	// reported, until the server holds it for that one
	told bool
	asks sidecarViewAsks
	// it is of a change from the renewal, for which nothing was paid
	change bool
}

// Opens the plan sheets. One serves the whole signed-in shell.
func (self *Sidecar) OpenComputePlansViewController(api *Api) *SidecarComputePlansViewController {
	return newSidecarComputePlansViewController(self.ctx, newSidecarComputePlansSource(self, api), newSidecarKeptPurchases(api), defaultSidecarComputePlansSettings())
}

func newSidecarComputePlansViewController(
	ctx context.Context,
	source sidecarComputePlansSource,
	purchases *sidecarKeptPurchases,
	settings *sidecarComputePlansSettings,
) *SidecarComputePlansViewController {
	self := &SidecarComputePlansViewController{
		settings:  settings,
		source:    source,
		purchases: purchases,
		untaken:   map[int64]bool{},
		proofs:    map[string]*sidecarComputeProof{},
	}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarComputePlansState{
		method: sidecarComputeMethodCard,
	}, sidecarViewHooks[sidecarComputePlansState]{
		member: source,
		left: func(state *sidecarComputePlansState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.paygo = sidecarComputePaygoState{askId: state.paygo.askId + 1}
			// a change that a store has goes on
			state.planChange = sidecarComputeChangeState{askId: state.planChange.askId + 1, store: state.planChange.store}
		},
		start: self.start,
		stop:  self.stop,
		acted: func(state *sidecarComputePlansState) {
			self.purchases.keep(self.keptOf(state))
		},
	})
	self.do(self.findKept)
	self.paygo = sidecarReader[sidecarComputePlansState, *sidecarComputePaygoMeter]{
		view:   self.sidecarView,
		readOf: func(state *sidecarComputePlansState) *sidecarRead { return &state.paygo.read },
		read:   source.paygo,
		set: func(state *sidecarComputePlansState, meter *sidecarComputePaygoMeter) bool {
			state.paygo.meter = meter
			return false
		},
		done: self.paygoRead,
	}
	self.launch = newSidecarComputePlansLaunch(self)
	return self
}

func (self *SidecarComputePlansViewController) AddListener(listener SidecarComputePlansListener) Sub {
	return self.listen(listener.ComputePlansChanged)
}

func (self *SidecarComputePlansViewController) start() {
	self.follows = true
	// another controller may have begun a payment while this one was hidden
	self.findKept()
	self.keep(self.source.listen(
		func() {
			self.do(self.changed)
		},
		func(action string) {
			self.do(func() {
				self.needed(action)
			})
		},
		func(byteCount int64) {
			self.do(func() {
				self.kept(byteCount)
			})
		},
	))
	self.waitExpire()
	self.waitAgain()
	self.launch.waitTiers()
	state := self.current()
	if state.paygo.open {
		self.paygo.ask(false)
	}
	enclave := sidecarComputeRoleOf(state.sheet) != ""
	switch {
	case enclave:
		self.launch.read(false)
	case state.sheet != SidecarComputeSheetNone:
		self.readStore(false)
	}
	if state.planChange.open && state.sheet == SidecarComputeSheetNone {
		self.readStore(false)
	}
	if state.sheet != SidecarComputeSheetNone && !enclave || state.purchase.waits() || state.planChange.open || state.planChange.store.plan != "" {
		self.refresh(false)
	}
	self.resume()
	// a store's sheet over the app stops the screen, and its proof can come before
	// the next start
	for proofId, proof := range self.proofs {
		self.report(proofId, proof)
	}
}

func (self *SidecarComputePlansViewController) stop() {
	self.refreshAgain = false
	// a read of the store answered to a screen that is gone is not used
	self.store = nil
	self.storeWaits = false
	guestWaits := self.guestWaits
	self.guestWaits = false
	self.follows = false
	self.change(func(state *sidecarComputePlansState) {
		if state.purchase.state == SidecarComputePurchaseChecking && (state.build.store() || guestWaits) {
			// nothing had opened, so nothing was bought
			state.purchase = sidecarComputePurchase{}
		}
		if state.planChange.state == SidecarComputeActionSending && state.build.store() && state.planChange.store.plan == "" {
			// the store's sheet had not opened
			state.planChange.state = SidecarComputeActionNone
		}
		state.launch.stop()
	})
}

// Whether the source or the store can still say that the payment went through.
func (self *sidecarComputePurchase) waits() bool {
	switch self.state {
	case SidecarComputePurchaseBrowser, SidecarComputePurchaseInvoice, SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting:
		return true
	case SidecarComputePurchaseFailed:
		// one that took money too: support can put it right. That is a plan's
		// today, as no store sells credits, and credits would be read for as well
		return self.unsettled()
	}
	return false
}

// -- the app's facts

// How this build reached the device (ClientDistribution*), and whether it is a
// store's test build. Called once, before Start.
func (self *SidecarComputePlansViewController) SetBuild(distribution string, beta bool) {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.build = sidecarComputeBuildOf(distribution, beta)
			state.build.paygoInApps = self.settings.PaygoInApps
		})
	})
}

// Whether the network is a guest's (SidecarComputeGuest*), at each change.
func (self *SidecarComputePlansViewController) SetGuest(guest string) {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.guest = guest
		})
		if self.guestWaits && guest != SidecarComputeGuestUnknown {
			self.passGuest(false)
		}
		self.resume()
	})
}

// The store that renews UR Pro for the network, as the subscription balance
// names it ("google", "apple"), "" for none. The compute plan takes its place.
func (self *SidecarComputePlansViewController) SetProStore(store string) {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.proStore = store
		})
	})
}

// When UR Pro renews in a store ("google", "apple", "stripe"), 0 when it does
// not. Set for each one of the subscription details.
func (self *SidecarComputePlansViewController) SetProRenewal(store string, renewMillis int64) {
	self.do(func() {
		market := sidecarComputeProMarket(store)
		if market == "" {
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			// a new list: the one a snapshot was made of stays as it is
			renewals := slices.DeleteFunc(slices.Clone(state.proRenewals), func(renewal sidecarComputeProRenewal) bool {
				return renewal.market == market
			})
			if 0 < renewMillis {
				renewals = append(renewals, sidecarComputeProRenewal{market: market, renewMillis: renewMillis})
			}
			state.proRenewals = renewals
		})
	})
}

// Opens the page where a renewal is ended, by its market
// (SidecarComputeProRenewal.Market). It ends nothing by itself. What a card pays
// for is on the card company's page, which a store's build doesn't open.
func (self *SidecarComputePlansViewController) ManageRenewal(market string) {
	setState := func(manageState string) {
		self.change(func(state *sidecarComputePlansState) {
			state.manageState = manageState
		})
	}
	open := func(url string) {
		setState(SidecarComputeActionNone)
		self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: url})
	}
	self.do(func() {
		switch market {
		case sidecarComputeMarketApple:
			open(accountDeletionAppStoreSubscriptionsUrl)
		case sidecarComputeMarketGoogle:
			open(accountDeletionGooglePlaySubscriptionsUrl)
		case sidecarComputeMarketStripe:
			if !self.current().build.opensCardPage() || self.current().manageState == SidecarComputeActionSending {
				return
			}
			setState(SidecarComputeActionSending)
			sidecarViewSend(self.sidecarView, &self.otherSends, self.source.managePage, func(url string, err error) {
				if err != nil || !sidecarComputeUrlOpens(url) {
					setState(SidecarComputeActionFailed)
					return
				}
				open(url)
			})
		}
	})
}

// -- the sheets

// Opens a sheet (SidecarComputeSheetPlans or SidecarComputeSheetCredits), or
// with "" the one the action needs. It opens at once, before anything is read.
func (self *SidecarComputePlansViewController) Open(sheet string, action string) {
	self.do(func() {
		switch sheet {
		case SidecarComputeSheetNone, SidecarComputeSheetPlans, SidecarComputeSheetCredits:
			self.open(sheet, action, "")
		}
	})
}

// Opens the plans with one of them chosen (SidecarComputePlanRow.Plan), for a
// link that names it. It buys nothing. One that can't be bought here stays chosen
// and says why, and an id of no compute plan opens nothing.
func (self *SidecarComputePlansViewController) OpenPlan(plan string) {
	self.do(func() {
		if slices.Contains(sidecarComputeTiers, plan) {
			self.open(SidecarComputeSheetPlans, "enclave", plan)
		}
	})
}

// Opens what a member asked for (SidecarComputeRequestRow.Key), for one who may
// buy. It shows a plan and buys nothing.
func (self *SidecarComputePlansViewController) OpenRequest(key string) {
	self.do(func() {
		state := self.current()
		if state.catalog == nil {
			return
		}
		for _, request := range state.catalog.requests {
			if request.key() != key {
				continue
			}
			prompt := state.catalog.requestPrompt(state.build, request)
			if prompt.sheet == SidecarComputeSheetNone {
				// the network's plan covers it now
				self.refresh(true)
				return
			}
			self.open(prompt.sheet, request.action, prompt.plan)
			return
		}
	})
}

func (self *SidecarComputePlansViewController) open(sheet string, action string, plan string) {
	if self.current().purchase.running() {
		return
	}
	if !slices.Contains(sidecarComputeActions, action) {
		action = "enclave"
	}
	self.change(func(state *sidecarComputePlansState) {
		state.closeSheet()
		state.launch.returnSheet = SidecarComputeSheetNone
		state.byAction = sheet == SidecarComputeSheetNone
		if state.byAction {
			sheet = SidecarComputeSheetPlans
		}
		state.sheet = sheet
		state.action = action
		state.chosen = plan
		state.resolving = true
		state.openPayment()
		self.resolve(state)
	})
	self.refresh(false)
	self.readStore(false)
}

// Settles which sheet is shown once the catalog says who may buy and what.
// Called in a change.
func (self *SidecarComputePlansViewController) resolve(state *sidecarComputePlansState) {
	catalog := state.catalog
	if catalog == nil || !state.resolving {
		return
	}
	state.resolving = false
	if state.openPayment() {
		return
	}
	prompt := self.source.prompt(catalog, state.build, state.action, true)
	switch {
	case !catalog.mayBuy:
		state.sheet = SidecarComputeSheetRequest
	case prompt.sheet == SidecarComputeSheetNone:
	case state.byAction,
		// a store sells no credits by themselves
		state.sheet == SidecarComputeSheetCredits && catalog.creditRange(state.build, sidecarComputeMethodCard) == nil:
		state.sheet = prompt.sheet
	}
	state.raiseCap = prompt.raiseCap
	if plan := catalog.plan(state.chosen); plan == nil || plan.tier == "" {
		state.chosen = catalog.suggested(state.build, prompt.plan)
	}
	state.setCredits(state.credits)
	if state.suggestion == SidecarComputeSuggestionCompute && state.sheet != SidecarComputeSheetNone {
		// the last suggestion is used once it has shown the plans, and not by a
		// press that led nowhere
		state.suggestion = SidecarComputeSuggestionDone
	}
}

// The plan to show first: the one named when it can be bought, else the
// smallest that can and isn't the one in force, else the named one with its
// reason.
func (self *sidecarComputeCatalog) suggested(build sidecarComputeBuild, named string) string {
	if self.planReason(build, named) == SidecarComputeReasonNone {
		return named
	}
	for _, tier := range sidecarComputeTiers {
		if self.planReason(build, tier) == SidecarComputeReasonNone && !self.renewsAgain(build, tier) {
			return tier
		}
	}
	if plan := self.plan(named); plan != nil && plan.tier != "" {
		return named
	}
	return self.currentPlan()
}

// Chooses a plan of the sheet. Nothing while a payment is looked for or was just
// made, as with SetCredits and SetMethod.
func (self *SidecarComputePlansViewController) Choose(plan string) {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			if state.choiceHeld() || state.catalog == nil {
				return
			}
			if chosen := state.catalog.plan(plan); chosen == nil || chosen.tier == "" {
				return
			}
			state.chosen = plan
			if state.purchase.plan != plan {
				state.payAnotherWay()
			} else {
				state.clearFailure()
			}
		})
	})
}

// Sets how many credits to buy, in dollars, lowered to an amount on sale.
func (self *SidecarComputePlansViewController) SetCredits(credits int64) {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			if state.choiceHeld() {
				return
			}
			state.creditsLowered = false
			state.setCredits(credits)
			state.payAnotherWay()
		})
	})
}

// Sets how credits are paid: a card, or one of the coins of the snapshot. The
// amount stays, lowered when the method sells less at once.
func (self *SidecarComputePlansViewController) SetMethod(method string) {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			if state.choiceHeld() || method != sidecarComputeMethodCard && !slices.Contains(sidecarComputeCoins, method) {
				return
			}
			credits := state.credits
			state.method = method
			state.setCredits(credits)
			state.creditsLowered = state.credits < credits
			state.payAnotherWay()
		})
	})
}

func (self *sidecarComputePlansState) setCredits(credits int64) {
	if self.catalog == nil {
		// kept until the catalog says what can be bought
		self.credits = max(credits, 0)
		return
	}
	if creditRange := self.creditRange(self.method); creditRange != nil {
		self.credits = creditRange.lowered(credits)
	}
}

// What a card, or the coin, can buy now: the catalog's range, up to what the
// network's limit still lets through.
func (self *sidecarComputePlansState) creditRange(method string) *sidecarComputeCreditRange {
	creditRange := self.catalog.creditRange(self.build, method)
	if creditRange != nil && self.limitCredits != 0 {
		creditRange.max = creditRange.lowered(self.limitCredits)
	}
	return creditRange
}

// Leaves a sign-in, or an invoice that ran out, that was for another plan, amount
// or method. A payment already sent still counts: the service credits it by itself.
func (self *sidecarComputePlansState) payAnotherWay() {
	self.clearFailure()
	switch self.purchase.state {
	case SidecarComputePurchaseInvoice, SidecarComputePurchaseSignIn, SidecarComputePurchaseAccountSignIn:
		self.leavePurchase()
	}
}

// Goes on from the payment, which is still looked for.
func (self *sidecarComputePlansState) leavePurchase() {
	self.keepEarlier()
	self.clearPurchase()
}

func (self *sidecarComputePlansState) clearPurchase() {
	self.purchase = sidecarComputePurchase{}
	self.checking = false
	self.choosing = false
	self.checkErrorId = SidecarComputeErrorNone
	self.before = nil
	self.invoice = nil
	self.expired = false
	self.expiresMillis = 0
	self.againMillis = 0
	self.amounts = nil
}

// Clears what an earlier press said, when nothing hangs on it.
func (self *sidecarComputePlansState) clearFailure() {
	switch self.purchase.state {
	case SidecarComputePurchaseFailed, SidecarComputePurchaseNotPaid:
		if self.purchase.money == SidecarComputeMoneyNo {
			self.clearPurchase()
		}
	}
	if self.requestState == SidecarComputeRequestFailed {
		self.requestState = SidecarComputeRequestNone
		self.requestErrorId = ""
	}
}

// Closes the sheet. A payment on its way stays in the snapshot. A sheet that a
// refusal opened is then not opened by the same kind of action for a day.
func (self *SidecarComputePlansViewController) Dismiss() {
	self.do(func() {
		state := self.current()
		if state.purchase.holdsSheet() {
			return
		}
		returnSheet := SidecarComputeSheetNone
		if state.purchase.state == SidecarComputePurchaseDone {
			returnSheet = state.launch.returnSheet
		}
		silenced := ""
		if state.prompted && state.sheet != SidecarComputeSheetStorage {
			silenced = state.action
		}
		self.change(func(state *sidecarComputePlansState) {
			state.closeSheet()
			state.launch.returnSheet = SidecarComputeSheetNone
		})
		if returnSheet != SidecarComputeSheetNone {
			// it is paid for: back to what needed it, as it was left
			self.openEnclave(returnSheet, false)
			return
		}
		if silenced != "" {
			sidecarViewSend(self.sidecarView, &self.otherSends, func(ctx context.Context) (bool, error) {
				return true, self.source.notNow(ctx, silenced)
			}, func(bool, error) {})
		}
	})
}

// Clears the sheet, and what a payment that is over said on it.
func (self *sidecarComputePlansState) closeSheet() {
	self.sheet = SidecarComputeSheetNone
	self.action = ""
	// a press on a sheet that is gone leaves nothing
	self.choosing = false
	self.resolving = false
	self.byAction = false
	self.prompted = false
	self.raiseCap = false
	self.chosen = ""
	self.storage = nil
	self.limitCredits = 0
	if self.launch.state != SidecarComputeLaunchStarting {
		self.launch.clearReview()
	}
	self.requestState = SidecarComputeRequestNone
	self.requestErrorId = ""
	switch self.purchase.state {
	case SidecarComputePurchaseDone, SidecarComputePurchaseNotPaid, SidecarComputePurchaseFailed, SidecarComputePurchaseStore,
		SidecarComputePurchaseSignIn, SidecarComputePurchaseAccountSignIn:
		if self.purchase.unsettled() {
			// the next sheet must not sell it again as if nothing had been pressed
			break
		}
		// a store's sheet that is still open tells of its purchase with its proof
		self.clearPurchase()
	}
}

// Reads again, as the person asked. After a return from the browser it is how
// the sheet learns of the payment. On T67 it compares the clouds the person
// connected, so there it is for their tap alone.
func (self *SidecarComputePlansViewController) Refresh() {
	self.do(func() {
		state := self.current()
		if state.paygo.open {
			self.paygo.ask(true)
		}
		enclave := sidecarComputeRoleOf(state.sheet) != ""
		if enclave {
			self.launch.read(true)
		}
		if !enclave || state.purchase.waits() {
			self.refresh(true)
		}
	})
}

// -- the sources

func (self *SidecarComputePlansViewController) changed() {
	state := self.current()
	if state.paygo.open {
		self.paygo.ask(false)
	}
	if state.sheet == SidecarComputeSheetNone && !state.purchase.waits() && !state.planChange.open {
		// nothing shows it
		return
	}
	self.refresh(false)
}

// Reads the catalog, and the balance with it while credits are looked for. A
// change that comes while a read is out is read once after it.
func (self *SidecarComputePlansViewController) refresh(asked bool) {
	if self.refreshAsks.asking() && !asked {
		self.refreshAgain = true
		return
	}
	self.refreshAgain = false
	self.readAccount(asked)
	self.change(func(state *sidecarComputePlansState) {
		state.read.begin(asked)
	})
	asking := self.current()
	purchase, checking, choosing, askTime := asking.purchase, asking.checking, asking.choosing, time.Now()
	waits := purchase.credits != 0 && purchase.waits()
	looks := waits || slices.ContainsFunc(asking.earlier, func(earlier sidecarComputeEarlier) bool { return earlier.credits != 0 })
	type answer struct {
		catalog    *sidecarComputeCatalog
		amounts    *sidecarComputeAmounts
		amountsErr error
	}
	sidecarViewAsk(self.sidecarView, &self.refreshAsks, func(ctx context.Context) (answer, error) {
		catalog, err := self.source.tiers(ctx)
		if err != nil {
			return answer{}, err
		}
		read := answer{catalog: catalog.readable()}
		if looks {
			// without it the credits are still waited for, and the plans still show
			read.amounts, read.amountsErr = self.source.balance(ctx)
		}
		if !waits {
			// the payment on the sheet has nothing to do with it
			read.amountsErr = nil
		}
		return read, nil
	}, func(read answer, err error) {
		if err != nil {
			self.change(func(state *sidecarComputePlansState) {
				if state.read.fail(err, self.answeredAt) {
					state.catalog = nil
				}
				if checking || choosing && state.choosing {
					state.checking, state.choosing = false, false
					state.checkErrorId, _ = sidecarComputeActErrorOf(err)
				}
			})
		} else {
			self.setCatalog(read.catalog)
			self.settle(purchase.purchaseId, read.amounts, asking.expired)
			if read.amountsErr == nil {
				if waits {
					self.movePurchase(purchase.purchaseId, func(state *sidecarComputePlansState, _ *sidecarComputePurchase) {
						state.amounts = read.amounts
					})
				}
				self.release(purchase.purchaseId, askTime)
			}
			if checking {
				self.change(func(state *sidecarComputePlansState) {
					state.checking = false
					if read.amountsErr != nil {
						state.checkErrorId, _ = sidecarComputeActErrorOf(read.amountsErr)
					}
				})
			}
			if choosing {
				self.change(func(state *sidecarComputePlansState) {
					if !state.choosing || state.purchase.purchaseId != purchase.purchaseId {
						return
					}
					state.choosing = false
					switch {
					case !state.canChooseAnother():
						// it went through, or its page ran out meanwhile, and that is told
					case read.amountsErr != nil && state.before != nil:
						// credits are seen in the balance alone, and never without the one
						// from before them
						state.checkErrorId, _ = sidecarComputeActErrorOf(read.amountsErr)
					default:
						state.chooseAnother()
					}
				})
			}
		}
		if self.refreshAgain {
			self.refresh(false)
		}
	})
}

func (self *SidecarComputePlansViewController) setCatalog(catalog *sidecarComputeCatalog) {
	self.answeredAt = time.Now()
	self.change(func(state *sidecarComputePlansState) {
		sidecarReadAnswered(state, func(state *sidecarComputePlansState) *sidecarRead {
			return &state.read
		}, self.answeredAt, func() bool {
			state.catalog = catalog
			state.earlier = slices.DeleteFunc(slices.Clone(state.earlier), func(earlier sidecarComputeEarlier) bool {
				return earlier.networkId != catalog.networkId
			})
			if state.purchase.networkId != "" && state.purchase.networkId != catalog.networkId {
				// one kept from another network's sign-in
				state.clearPurchase()
				state.closeSheet()
			}
			self.resolve(state)
			state.findLeftPage()
			return false
		})
	})
	self.changeRead()
}

// Says that a payment went through once the catalog or the balance shows it.
// expired is whether its page had expired before they were read. One that they
// don't show by then may still have been paid at the last moment, which the
// service can take minutes to hear of: no one can tell yet.
//
// An earlier payment that they show is told of first, on the sheet: what is
// there may be from it, and the page of the one after it can still take money. A
// press that did not go through ends here too, since that may be why.
func (self *SidecarComputePlansViewController) settle(purchaseId int64, amounts *sidecarComputeAmounts, expired bool) {
	now := time.Now()
	self.change(func(state *sidecarComputePlansState) {
		state.earlier = slices.DeleteFunc(slices.Clone(state.earlier), func(earlier sidecarComputeEarlier) bool {
			return self.settings.KeptPaymentAge <= sidecarComputeElapsed(earlier.leftTime, now)
		})
	})
	state := self.current()
	purchase := state.purchase
	if purchase.purchaseId != purchaseId {
		return
	}
	shown := purchase.waits() && state.shows(purchase.plan, purchase.credits, state.before, amounts)
	earlier := state.earlierShown(amounts)
	// one payment came, and it may be either's
	either := shown && earlier != nil && earlier.plan == purchase.plan
	if either && purchase.credits != 0 && amounts.off(state.before, purchase.credits) < amounts.off(earlier.before, earlier.credits) {
		earlier = nil
	}
	switch {
	case earlier != nil && purchase.givesWay() && (!shown || either):
		if state.sheet != SidecarComputeSheetNone && sidecarComputeRoleOf(state.sheet) == "" {
			self.showEarlier(earlier, amounts)
			if earlier.credits != 0 {
				self.countFrom(amounts)
			}
		}
	case shown:
		pageOpen := either && purchase.state == SidecarComputePurchaseBrowser && !state.expired
		if purchase.credits != 0 {
			self.change(func(state *sidecarComputePlansState) {
				state.amounts = amounts
			})
		}
		self.finishPurchase(purchaseId, SidecarComputePurchaseDone, purchase.moneyOnceShown(), SidecarComputeErrorNone)
		if pageOpen {
			self.movePurchase(purchaseId, func(_ *sidecarComputePlansState, purchase *sidecarComputePurchase) {
				purchase.pageOpen = true
			})
		}
		if purchase.credits != 0 {
			self.countFrom(amounts)
		}
	case expired && purchase.state == SidecarComputePurchaseBrowser:
		self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyUnknown, SidecarComputeErrorUnanswered)
	}
}

// Says that what an earlier payment was for is there, in the place of what the
// sheet has. For credits with the balance that shows them.
func (self *SidecarComputePlansViewController) showEarlier(earlier *sidecarComputeEarlier, amounts *sidecarComputeAmounts) {
	self.purchaseId += 1
	purchase := sidecarComputePurchase{
		purchaseId: self.purchaseId, keptName: earlier.keptName, plan: earlier.plan, credits: earlier.credits, method: earlier.method,
		networkId: earlier.networkId, startTime: earlier.leftTime,
	}
	self.change(func(state *sidecarComputePlansState) {
		state.earlier = slices.DeleteFunc(slices.Clone(state.earlier), func(other sidecarComputeEarlier) bool {
			return other == *earlier
		})
		state.leavePurchase()
		state.purchase = purchase
		state.amounts = amounts
	})
	self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseDone, purchase.moneyOnceShown(), SidecarComputeErrorNone)
}

// The credits that came are told of: the ones still looked for come on top.
func (self *SidecarComputePlansViewController) countFrom(amounts *sidecarComputeAmounts) {
	if amounts == nil {
		return
	}
	self.change(func(state *sidecarComputePlansState) {
		state.earlier = slices.Clone(state.earlier)
		for i := range state.earlier {
			state.earlier[i].before = amounts
		}
	})
}

// What was read does not show a payment that no one can tell of. Long enough
// after it, one whose page expired was not paid, and any other may be paid again
// if the person says so. After a day it is not waited for any more. askTime is
// when it was read: a slow answer says nothing of the time since.
func (self *SidecarComputePlansViewController) release(purchaseId int64, askTime time.Time) {
	state := self.current()
	purchase := state.purchase
	since := sidecarComputeElapsed(purchase.startTime, askTime)
	if purchase.purchaseId != purchaseId || !purchase.unsettled() || purchase.paid() || since < self.settings.UnknownPaymentHold {
		return
	}
	if purchase.pageEnded && (purchase.credits == 0 || state.before != nil) {
		// credits can't be seen without the balance from before them
		self.change((*sidecarComputePlansState).keepEarlier)
		self.finishPurchase(purchaseId, SidecarComputePurchaseNotPaid, SidecarComputeMoneyNo, SidecarComputeErrorNone)
		return
	}
	self.movePurchase(purchaseId, func(state *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		purchase.released = true
		state.againMillis = 0
		if self.settings.KeptPaymentAge <= since {
			state.clearPurchase()
			*purchase = state.purchase
		}
	})
}

// Says from when a payment that no one can tell of may be paid again, and reads
// at that time whether it went through.
func (self *SidecarComputePlansViewController) waitAgain() {
	purchase := self.current().purchase
	if !purchase.unsettled() || purchase.paid() {
		return
	}
	left := self.settings.UnknownPaymentHold - sidecarComputeElapsed(purchase.startTime, time.Now())
	againMillis := int64(0)
	if 0 < left {
		againMillis = sidecarComputeFullMinute(time.Now().Add(left))
	}
	self.change(func(state *sidecarComputePlansState) {
		state.againMillis = againMillis
	})
	if left <= 0 {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.againAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, left)
	}, func(bool, error) {
		if self.current().purchase.purchaseId != purchase.purchaseId {
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			state.againMillis = 0
		})
		self.refresh(false)
	})
}

// How long from start to end, by the device's own count or by its clock, whichever
// says more: the count stands still while a device sleeps, and a clock can be set
// back.
func sidecarComputeElapsed(start time.Time, end time.Time) time.Duration {
	return max(end.Sub(start), end.Round(0).Sub(start.Round(0)))
}

// The first full minute that is not before at: an app shows a time without its
// seconds, and what was waited for must be true then.
func sidecarComputeFullMinute(at time.Time) int64 {
	const minuteMillis = int64(time.Minute / time.Millisecond)
	return (at.UnixMilli() + minuteMillis - 1) / minuteMillis * minuteMillis
}

// Leaves the page or the invoice that the payment (SidecarComputePurchase.PurchaseId)
// waits on, for another plan, amount or method. Whether it was paid is read first:
// one that went through is told, and no choice is shown in its place. When the read
// fails everything stays as it is, and CheckErrorId says why. A page that is left
// can still be paid, so it is looked for as before and PageLeft says to close it.
func (self *SidecarComputePlansViewController) ChooseAnother(purchaseId int64) {
	self.do(func() {
		state := self.current()
		if state.purchase.purchaseId != purchaseId || !state.canChooseAnother() || state.choosing {
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			state.choosing = true
			state.checkErrorId = SidecarComputeErrorNone
		})
		self.refresh(true)
	})
}

// The person says to pay again, for a payment that took money or may have
// (SidecarComputePurchase.CanPayAgain). This buys nothing: the sheet then sells,
// at its own price and with its own button. A payment that shows up later is
// still told of.
func (self *SidecarComputePlansViewController) PayAgain(purchaseId int64) {
	self.do(func() {
		purchase := self.current().purchase
		if purchase.purchaseId != purchaseId || !purchase.canPayAgain() {
			return
		}
		self.change((*sidecarComputePlansState).leavePurchase)
	})
}

// An action was refused for the balance. It opens a sheet only when the person
// is in none, and only when the plans say one helps.
func (self *SidecarComputePlansViewController) needed(action string) {
	if !slices.Contains(sidecarComputeActions, action) || !self.acceptsEvent(action) || self.neededAsks.asking() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.neededAsks, self.source.tiers, func(catalog *sidecarComputeCatalog, err error) {
		if err != nil || !self.acceptsEvent(action) {
			return
		}
		self.setCatalog(catalog.readable())
		state := self.current()
		prompt := self.source.prompt(state.catalog, state.build, action, false)
		if prompt.sheet == SidecarComputeSheetNone {
			return
		}
		storage := state.storage
		self.change(func(state *sidecarComputePlansState) {
			state.closeSheet()
			state.sheet = prompt.sheet
			state.action = action
			state.prompted = true
			state.raiseCap = prompt.raiseCap
			state.chosen = state.catalog.suggested(state.build, prompt.plan)
			state.setCredits(state.credits)
			if action == "storage" {
				// what the file costs stays beside what would pay for it
				state.storage = storage
			}
			state.openPayment()
		})
		self.readStore(false)
	})
}

// Keeping a file costs enough to say so first.
func (self *SidecarComputePlansViewController) kept(byteCount int64) {
	if byteCount <= 0 || !self.acceptsEvent("storage") {
		return
	}
	cost := self.source.storage(byteCount)
	if cost == nil {
		return
	}
	self.change(func(state *sidecarComputePlansState) {
		state.closeSheet()
		state.sheet = SidecarComputeSheetStorage
		state.action = "storage"
		state.storage = cost
	})
}

// A refusal can follow its own estimate. Nothing else takes a sheet's place.
func (self *SidecarComputePlansViewController) acceptsEvent(action string) bool {
	state := self.current()
	return !state.purchase.running() &&
		(state.sheet == SidecarComputeSheetNone || state.sheet == SidecarComputeSheetStorage && action == "storage")
}

// -- the button

// Does what the button says. offerId is the button's own as it was shown: when
// what it stands for moved since, nothing is bought and the new offer is shown.
func (self *SidecarComputePlansViewController) Proceed(offerId string) {
	self.do(func() {
		state := self.current()
		if sidecarComputeRoleOf(state.sheet) != "" {
			self.launch.proceed(offerId)
			return
		}
		button := state.button()
		if button.state != SidecarComputeButtonReady {
			return
		}
		if button.offerId != offerId {
			if button.offerId != "" && offerId != "" {
				self.purchaseId += 1
				self.change(func(state *sidecarComputePlansState) {
					state.purchase = sidecarComputePurchase{
						purchaseId: self.purchaseId, state: SidecarComputePurchaseFailed,
						money: SidecarComputeMoneyNo, errorId: SidecarComputeErrorOfferChanged,
					}
				})
			}
			return
		}
		switch button.act {
		case SidecarComputeActRetry:
			if state.catalog == nil {
				self.refresh(true)
			}
			self.readStore(true)
		case SidecarComputeActCheck:
			// the plans and the balance alone: the store is not asked, so nothing
			// can open that charges
			self.change(func(state *sidecarComputePlansState) {
				state.checking = true
				state.checkErrorId = SidecarComputeErrorNone
			})
			self.refresh(true)
		case SidecarComputeActRequest:
			if state.sheet != SidecarComputeSheetRequest {
				self.change(func(state *sidecarComputePlansState) {
					state.sheet = SidecarComputeSheetRequest
				})
				return
			}
			self.sendRequest()
		case SidecarComputeActSignIn:
			self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffAddSignIn})
		case SidecarComputeActAccountSignIn:
			self.proceedAccount()
		case SidecarComputeActPage:
			self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: state.purchase.url})
		case SidecarComputeActPlan:
			self.buyPlan(state.chosen, offerId)
		case SidecarComputeActCredits, SidecarComputeActQuote:
			self.buyCredits(state.credits, state.method, offerId)
		}
	})
}

// What the button of the open sheet does, or why it does nothing.
func (self *sidecarComputePlansState) button() sidecarComputeButton {
	ready := func(act string) sidecarComputeButton {
		return sidecarComputeButton{act: act, state: SidecarComputeButtonReady}
	}
	off := func(act string, reason string) sidecarComputeButton {
		return sidecarComputeButton{act: act, state: SidecarComputeButtonOff, reason: reason}
	}
	check := func() sidecarComputeButton {
		if self.checking {
			return sidecarComputeButton{act: SidecarComputeActCheck, state: SidecarComputeButtonBusy}
		}
		if self.readsAsAccount() {
			return ready(SidecarComputeActAccountSignIn)
		}
		return ready(SidecarComputeActCheck)
	}
	act := SidecarComputeActPlan
	switch self.sheet {
	case SidecarComputeSheetPlans, SidecarComputeSheetUpgrade:
	case SidecarComputeSheetCredits:
		act = SidecarComputeActCredits
	case SidecarComputeSheetRequest:
		switch self.requestState {
		case SidecarComputeRequestSending:
			return sidecarComputeButton{act: SidecarComputeActRequest, state: SidecarComputeButtonBusy}
		case SidecarComputeRequestSent:
			return off(SidecarComputeActRequest, SidecarComputeReasonSent)
		}
		return ready(SidecarComputeActRequest)
	case SidecarComputeSheetIndexer, SidecarComputeSheetTask:
		return self.launch.button(self.catalog)
	default:
		return sidecarComputeButton{}
	}
	// what was already paid or is being paid comes before what could be bought
	switch self.purchase.state {
	case SidecarComputePurchaseChecking, SidecarComputePurchaseStore:
		return sidecarComputeButton{act: act, state: SidecarComputeButtonBusy}
	case SidecarComputePurchaseSignIn:
		if self.guest == SidecarComputeGuestNo {
			// signed in: the payment goes on by itself
			return sidecarComputeButton{act: act, state: SidecarComputeButtonBusy}
		}
		return ready(SidecarComputeActSignIn)
	case SidecarComputePurchaseAccountSignIn:
		if self.purchase.signedIn {
			return sidecarComputeButton{act: act, state: SidecarComputeButtonBusy}
		}
		return ready(SidecarComputeActAccountSignIn)
	case SidecarComputePurchaseBrowser:
		if self.expired {
			// the page is gone, and whether it was paid is still to be read
			return check()
		}
		return ready(SidecarComputeActPage)
	case SidecarComputePurchaseInvoice:
		if !self.expired {
			return sidecarComputeButton{}
		}
		act = SidecarComputeActQuote
	case SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting:
		return check()
	case SidecarComputePurchaseFailed:
		if self.purchase.unsettled() {
			return check()
		}
	case SidecarComputePurchaseDone:
		return sidecarComputeButton{}
	}
	if self.catalog == nil {
		if self.readsAsAccount() {
			return ready(SidecarComputeActAccountSignIn)
		}
		if self.read.failed || self.read.offline || self.read.hidden != "" {
			return ready(SidecarComputeActRetry)
		}
		return off(act, SidecarComputeReasonLoading)
	}
	if act != SidecarComputeActPlan {
		creditRange := self.creditRange(self.method)
		switch {
		case !self.catalog.creditOpen:
			return off(act, SidecarComputeReasonSalesClosed)
		case !creditRange.contains(self.credits):
			return off(act, SidecarComputeReasonNoCredits)
		}
		button := ready(act)
		button.nanoUsd = sidecarComputeCreditsNanoUsd(self.credits)
		button.offerId = self.catalog.creditsOfferId(self.credits, self.method)
		button.signInFirst, button.accountSignInFirst = self.guest == SidecarComputeGuestYes, self.accountFirst()
		return button
	}
	switch reason := self.catalog.planReason(self.build, self.chosen); reason {
	case SidecarComputeReasonNone:
	case SidecarComputeReasonMayNotBuy:
		return ready(SidecarComputeActRequest)
	case SidecarComputeReasonNoPrice:
		// no button: the plan's row says that its price isn't available
		return sidecarComputeButton{reason: reason}
	default:
		return off(act, reason)
	}
	plan := self.catalog.plan(self.chosen)
	button := ready(act)
	button.nanoUsd = plan.monthNanoUsd
	if self.build.store() {
		price, listed := self.storePrices[self.build.productId(self.catalog, plan)]
		switch {
		case self.storeFailed:
			return ready(SidecarComputeActRetry)
		case self.storePrices == nil:
			return off(act, SidecarComputeReasonLoading)
		case !listed:
			return off(act, SidecarComputeReasonStoreMissing)
		}
		button.storePrice = price
	} else {
		button.chargesNow = self.catalog.paidHere(self.build) != nil && !self.catalog.renewsAgain(self.build, self.chosen)
	}
	button.offerId = self.catalog.planOfferId(self.chosen, button.storePrice)
	button.signInFirst, button.accountSignInFirst = self.guest == SidecarComputeGuestYes, self.accountFirst()
	return button
}

// -- a payment

func (self *SidecarComputePlansViewController) beginPurchase(purchase sidecarComputePurchase) int64 {
	self.purchaseId += 1
	purchase.purchaseId = self.purchaseId
	purchase.keptName = newSidecarKeptName(sidecarKeptComputePayment)
	purchase.state = SidecarComputePurchaseChecking
	purchase.money = SidecarComputeMoneyNo
	purchase.startTime = time.Now()
	if catalog := self.current().catalog; catalog != nil {
		purchase.networkId = catalog.networkId
	}
	self.change(func(state *sidecarComputePlansState) {
		state.leavePurchase()
		state.purchase = purchase
	})
	return purchase.purchaseId
}

// Moves the payment on, when it is still the one shown. Id 0 is a payment that
// is not shown.
func (self *SidecarComputePlansViewController) movePurchase(purchaseId int64, move func(state *sidecarComputePlansState, purchase *sidecarComputePurchase)) {
	self.change(func(state *sidecarComputePlansState) {
		if purchaseId != 0 && state.purchase.purchaseId == purchaseId {
			purchase := state.purchase
			move(state, &purchase)
			state.purchase = purchase
		}
	})
}

func (self *SidecarComputePlansViewController) finishPurchase(purchaseId int64, purchaseState string, money string, errorId string) {
	self.movePurchase(purchaseId, func(state *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		if purchase.state == SidecarComputePurchaseDone {
			// it went through, and a later answer does not undo it
			return
		}
		pageEnded, expireTime := purchase.state == SidecarComputePurchaseBrowser && state.expired, time.UnixMilli(state.expiresMillis)
		purchase.state = purchaseState
		purchase.money = money
		purchase.errorId = errorId
		purchase.url = ""
		purchase.released = false
		purchase.pageEnded = false
		purchase.signedIn = false
		if purchaseState == SidecarComputePurchaseDone {
			now := time.Now()
			purchase.pageOpen = slices.ContainsFunc(state.earlier, func(earlier sidecarComputeEarlier) bool { return earlier.pageOpen(now) })
			state.earlier = slices.DeleteFunc(slices.Clone(state.earlier), func(earlier sidecarComputeEarlier) bool {
				// its plan is on, whichever of them paid for it
				return earlier.plan != "" && earlier.plan == purchase.plan
			})
		}
		state.invoice = nil
		state.expiresMillis = 0
		state.expired = false
		state.againMillis = 0
		if purchase.unsettled() && !purchase.paid() {
			// a store's sheet can be open for long, and charge at its end. A page
			// takes nothing after its own
			now := time.Now()
			purchase.startTime = now
			if pageEnded {
				purchase.pageEnded = true
				purchase.startTime = now.Add(-max(0, now.Sub(expireTime)))
			}
		}
	})
	self.waitAgain()
}

func (self *SidecarComputePlansViewController) buyPlan(plan string, offerId string) {
	self.beginPurchase(sidecarComputePurchase{plan: plan, offerId: offerId})
	self.passGuest(true)
}

func (self *SidecarComputePlansViewController) buyCredits(credits int64, method string, offerId string) {
	self.beginPurchase(sidecarComputePurchase{credits: credits, method: method, offerId: offerId})
	self.passGuest(true)
}

// Lets a payment go on when the network is not a guest's, and asks a guest for a
// sign-in first. told is whether the sheet said why before the press: if not, it
// says so now, and the next press opens the sign-in.
func (self *SidecarComputePlansViewController) passGuest(told bool) {
	purchaseId := self.current().purchase.purchaseId
	self.guestWaits = false
	self.purchaseAsks.drop()
	switch self.current().guest {
	case SidecarComputeGuestNo:
		self.pay()
	case SidecarComputeGuestYes:
		self.askSignIn(purchaseId)
		if told {
			self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffAddSignIn})
		}
	default:
		self.guestWaits = true
		if !self.readAccount(true) {
			self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffCheckGuest})
		}
		sidecarViewAsk(self.sidecarView, &self.purchaseAsks, self.waitHandoff, func(bool, error) {
			// nothing had opened, and the next press asks again
			self.guestWaits = false
			self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorGuestUnknown)
		})
	}
}

func (self *SidecarComputePlansViewController) askSignIn(purchaseId int64) {
	self.movePurchase(purchaseId, func(_ *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		purchase.state = SidecarComputePurchaseSignIn
	})
}

// Goes on with the payment that waited for a sign-in. What it is for is read
// again first: another network's sign-in drops it, and a price that moved
// meanwhile is shown and not bought.
func (self *SidecarComputePlansViewController) resume() {
	state := self.current()
	signedIn := false
	switch state.purchase.state {
	case SidecarComputePurchaseSignIn:
		signedIn = state.guest == SidecarComputeGuestNo
	case SidecarComputePurchaseAccountSignIn:
		signedIn = state.purchase.signedIn
	}
	if !self.follows || !signedIn || self.purchaseAsks.asking() {
		return
	}
	purchase := state.purchase
	waits := func() bool {
		return self.current().purchase == purchase
	}
	sidecarViewAsk(self.sidecarView, &self.purchaseAsks, self.source.tiers, func(catalog *sidecarComputeCatalog, err error) {
		if !waits() {
			// dropped or chosen again meanwhile
			return
		}
		errorId := SidecarComputeErrorNone
		if err != nil {
			errorId, _ = sidecarComputeActErrorOf(err)
		} else {
			self.setCatalog(catalog.readable())
			if !waits() {
				return
			}
			errorId = self.current().offers(&purchase)
		}
		if errorId != SidecarComputeErrorNone {
			self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, errorId)
			self.settle(purchase.purchaseId, nil, false)
			return
		}
		if !self.purchases.claim(purchase.keptName) {
			// another window goes on with it, or it was erased
			self.change((*sidecarComputePlansState).clearPurchase)
			self.showKept()
			return
		}
		self.movePurchase(purchase.purchaseId, func(_ *sidecarComputePlansState, purchase *sidecarComputePurchase) {
			purchase.state = SidecarComputePurchaseChecking
			purchase.signedIn = false
		})
		self.pay()
	})
}

// Whether the catalog still has what the person agreed to, or the error that
// says what moved. A store's price is its own, and compared once it answered.
func (self *sidecarComputePlansState) offers(purchase *sidecarComputePurchase) string {
	if purchase.plan != "" {
		if reason := self.catalog.planReason(self.build, purchase.plan); reason != SidecarComputeReasonNone {
			return sidecarComputeReasonError(reason)
		}
		if !self.build.store() && self.catalog.planOfferId(purchase.plan, "") != purchase.offerId {
			return SidecarComputeErrorOfferChanged
		}
		return SidecarComputeErrorNone
	}
	switch {
	case !self.catalog.mayBuy:
		return SidecarComputeErrorMayNotBuy
	case !self.catalog.creditOpen:
		return SidecarComputeErrorSalesClosed
	case !self.catalog.creditRange(self.build, purchase.method).contains(purchase.credits),
		self.catalog.creditsOfferId(purchase.credits, purchase.method) != purchase.offerId:
		return SidecarComputeErrorOfferChanged
	}
	return SidecarComputeErrorNone
}

// Opens the payment that was begun: the store's sheet, a checkout page or a
// coin's invoice, or a plan in force changed at once.
func (self *SidecarComputePlansViewController) pay() {
	state := self.current()
	purchase := state.purchase
	switch {
	case state.build.store():
		self.storeWaits = true
		self.readStore(true)
	case state.build.asksAccount() && state.catalog.buysSignedIn && !self.source.holdsAccountSignIn():
		self.askAccount(purchase.purchaseId, SidecarComputeErrorNone)
	case purchase.plan != "":
		self.payPlan(purchase.purchaseId, purchase.plan)
	default:
		self.payCredits(purchase.purchaseId, purchase.credits, purchase.method)
	}
}

func (self *SidecarComputePlansViewController) payPlan(purchaseId int64, plan string) {
	shown := self.current().catalog
	// a plan that renews here is changed at once and charged for, where a first
	// one, or one that takes over from another store's, is paid on a page that
	// opens. One that was cancelled renews again and takes no money now, so it
	// can be asked again when no answer comes
	renews := shown.renewsAgain(self.current().build, plan)
	inPlace := shown.paidHere(self.current().build) != nil && !renews
	paidMoney := SidecarComputeMoneyYes
	if renews {
		paidMoney = SidecarComputeMoneyNo
	}
	if inPlace && !self.openPurchase(purchaseId, func(_ *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		// until it answers, no one knows
		purchase.money = SidecarComputeMoneyUnknown
	}) {
		return
	}
	sidecarViewSend(self.sidecarView, &self.purchaseSends, func(ctx context.Context) (*sidecarComputePage, error) {
		return self.source.subscribe(ctx, shown, plan)
	}, func(page *sidecarComputePage, err error) {
		switch {
		case err == nil && page.url != "":
			self.openPage(purchaseId, page)
		case err == nil:
			self.finishPurchase(purchaseId, SidecarComputePurchaseDone, paidMoney, SidecarComputeErrorNone)
			self.refresh(false)
		case self.refusedGuest(purchaseId, err), self.refusedAccount(purchaseId, err):
		default:
			errorId, refused := sidecarComputeActErrorOf(err)
			if inPlace && !refused {
				self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyUnknown, SidecarComputeErrorUnanswered)
			} else {
				self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, errorId)
			}
			// what is true now, before the next press
			self.refresh(false)
		}
	})
}

// The service knows of a guest that the app did not: nothing was bought, and the
// sheet asks for a sign-in.
func (self *SidecarComputePlansViewController) refusedGuest(purchaseId int64, err error) bool {
	if errorId, refused := sidecarComputeActErrorOf(err); !refused || errorId != SidecarComputeErrorGuest {
		return false
	}
	self.movePurchase(purchaseId, func(state *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		state.guest = SidecarComputeGuestYes
		purchase.state = SidecarComputePurchaseSignIn
		purchase.money = SidecarComputeMoneyNo
	})
	return true
}

func (self *SidecarComputePlansViewController) payCredits(purchaseId int64, credits int64, method string) {
	state := self.current()
	networkId, build := state.catalog.networkId, state.build
	type answer struct {
		catalog *sidecarComputeCatalog
		before  *sidecarComputeAmounts
		page    *sidecarComputePage
		invoice *sidecarComputeInvoice
	}
	sidecarViewSend(self.sidecarView, &self.purchaseSends, func(ctx context.Context) (answer, error) {
		read, err := self.source.tiers(ctx)
		if err != nil {
			return answer{}, err
		}
		bought := answer{catalog: read.readable()}
		if bought.catalog.networkId != networkId || !bought.catalog.creditRange(build, method).contains(credits) {
			return bought, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
		}
		// only to know the credits when they come: buying goes on without it
		bought.before, _ = self.source.balance(ctx)
		fresh := *state
		fresh.catalog = bought.catalog
		if fresh.earlierShown(bought.before) != nil {
			// an earlier payment went through: that is told before another opens
			return bought, &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
		}
		page, invoice, err := self.source.buyCredits(ctx, bought.catalog, credits, method)
		if err != nil {
			return bought, err
		}
		if method == sidecarComputeMethodCard {
			bought.page = page
		} else if invoice != nil {
			bought.invoice = sidecarComputeInvoiceOf(*invoice, credits, method, bought.catalog.credits.stepNanoUsd)
		}
		return bought, nil
	}, func(bought answer, err error) {
		if bought.catalog != nil {
			self.setCatalog(bought.catalog)
		}
		if self.refusedGuest(purchaseId, err) || self.refusedAccount(purchaseId, err) {
			return
		}
		if err != nil {
			// an invoice or a page that no one has seen can't have been paid
			errorId, _ := sidecarComputeActErrorOf(err)
			self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, errorId)
			self.offerLess(purchaseId, err)
			self.settle(purchaseId, bought.before, false)
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			state.before = bought.before
		})
		switch {
		case bought.page != nil:
			self.openPage(purchaseId, bought.page)
		case bought.invoice != nil:
			// it is shown once it is kept: its address can be paid from then on
			if self.openPurchase(purchaseId, func(state *sidecarComputePlansState, purchase *sidecarComputePurchase) {
				purchase.state = SidecarComputePurchaseInvoice
				state.invoice = bought.invoice
				state.expiresMillis = bought.invoice.expiresMillis
			}) {
				self.waitExpire()
			}
		default:
			self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorFailed)
		}
	})
}

// After an amount past a limit of the network, the most that works now takes its
// place, so the next press goes through. The person sees it and presses.
func (self *SidecarComputePlansViewController) offerLess(purchaseId int64, err error) {
	credits, retryMillis := sidecarComputeLimitOf(err)
	self.movePurchase(purchaseId, func(state *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		creditRange := state.catalog.creditRange(state.build, purchase.method)
		switch {
		case creditRange != nil && creditRange.min <= credits:
			// never more than was asked for
			state.credits = creditRange.lowered(min(credits, purchase.credits))
			state.creditsLowered = false
			purchase.limitCredits = creditRange.lowered(credits)
			state.limitCredits = purchase.limitCredits
		case 0 < retryMillis:
			purchase.limitMillis = time.Now().UnixMilli() + retryMillis
		}
	})
}

func (self *SidecarComputePlansViewController) openPage(purchaseId int64, page *sidecarComputePage) {
	if !sidecarComputeUrlOpens(page.url) {
		self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorFailed)
		return
	}
	if self.openPurchase(purchaseId, func(state *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		purchase.state = SidecarComputePurchaseBrowser
		purchase.url = page.url
		state.expiresMillis = page.expiresMillis
		if 0 < page.expiresMillis {
			state.expiresMillis = max(page.expiresMillis, time.Now().Add(self.settings.CheckoutPageAge).UnixMilli())
		}
	}) {
		self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffOpenUrl, url: page.url})
		self.waitExpire()
	}
}

// Says when the page or the invoice has expired. An invoice's amount is not
// good after that, and a page no longer opens, so the next press makes another.
func (self *SidecarComputePlansViewController) waitExpire() {
	state := self.current()
	if state.expiresMillis <= 0 || state.expired {
		return
	}
	purchaseId := state.purchase.purchaseId
	expireTime := time.UnixMilli(state.expiresMillis)
	sidecarViewAsk(self.sidecarView, &self.expireAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(expireTime))
	}, func(bool, error) {
		self.movePurchase(purchaseId, func(state *sidecarComputePlansState, _ *sidecarComputePurchase) {
			state.expired = true
		})
		if self.current().purchase.state == SidecarComputePurchaseBrowser {
			// it may have been paid at the last moment: that is read first
			self.refresh(false)
		}
	})
}

// Asks those who may buy. No one is named, and nothing of the work is sent.
func (self *SidecarComputePlansViewController) sendRequest() {
	action := self.current().action
	self.change(func(state *sidecarComputePlansState) {
		state.requestState = SidecarComputeRequestSending
		state.requestErrorId = ""
	})
	sidecarViewSend(self.sidecarView, &self.otherSends, func(ctx context.Context) (*sidecarComputeCatalog, error) {
		catalog, err := self.source.tiers(ctx)
		if err != nil || catalog.mayBuy {
			return catalog, err
		}
		return catalog, self.source.request(ctx, action)
	}, func(catalog *sidecarComputeCatalog, err error) {
		if catalog != nil {
			self.setCatalog(catalog.readable())
		}
		self.change(func(state *sidecarComputePlansState) {
			if state.sheet != SidecarComputeSheetRequest || state.requestState != SidecarComputeRequestSending {
				return
			}
			switch {
			case err != nil:
				state.requestState = SidecarComputeRequestFailed
				state.requestErrorId, _ = sidecarComputeActErrorOf(err)
			case catalog.mayBuy:
				// the person was allowed meanwhile, and sees the plans
				state.requestState = SidecarComputeRequestNone
				state.sheet = SidecarComputeSheetPlans
				state.resolving = true
				self.resolve(state)
			default:
				state.requestState = SidecarComputeRequestSent
			}
		})
	})
}

// -- a store's payment

func (self *SidecarComputePlansViewController) waitHandoff(ctx context.Context) (bool, error) {
	return true, sidecarViewWait(ctx, self.settings.HandoffTimeout)
}

// Asks the app for the store's prices and subscriptions: for the sheet, and
// anew for a payment.
func (self *SidecarComputePlansViewController) readStore(again bool) {
	state := self.current()
	if !state.build.store() || !again && (state.storePrices != nil || self.store != nil) {
		return
	}
	self.change(func(state *sidecarComputePlansState) {
		state.storeFailed = false
	})
	handoffId := self.handOff(sidecarComputeHandoff{kind: SidecarComputeHandoffReadStore})
	store := &sidecarComputeStoreRead{handoffId: handoffId, prices: map[string]string{}}
	self.store = store
	sidecarViewAsk(self.sidecarView, &self.storeAsks, self.waitHandoff, func(bool, error) {
		self.storeRead(store, SidecarComputeOutcomeFailed)
	})
}

// A product the store sells, with its price in the store's own words. Only one
// that renews each month, at one price, is given.
func (self *SidecarComputePlansViewController) StoreProduct(handoffId int64, productId string, price string) {
	self.do(func() {
		if self.store != nil && self.store.handoffId == handoffId && price != "" {
			self.store.prices[productId] = price
		}
	})
}

// A subscription the store's account holds. accountId is the network it was
// bought for, "" when the store does not say.
func (self *SidecarComputePlansViewController) StoreSubscription(handoffId int64, productId string, accountId string, pending bool) {
	self.do(func() {
		if self.store != nil && self.store.handoffId == handoffId {
			self.store.owned = append(self.store.owned, sidecarComputeStoreOwned{productId: productId, accountId: accountId, pending: pending})
		}
	})
}

// The store answered, or did not in time.
func (self *SidecarComputePlansViewController) storeRead(store *sidecarComputeStoreRead, outcome string) {
	waits := self.storeWaits
	self.storeAsks.drop()
	self.store = nil
	self.storeWaits = false
	read := outcome == SidecarComputeOutcomeDone
	self.change(func(state *sidecarComputePlansState) {
		state.storeFailed = !read
		if read {
			state.storePrices = store.prices
		}
	})
	self.changeStoreRead(store, read)
	purchase := self.current().purchase
	if !waits || purchase.state != SidecarComputePurchaseChecking {
		return
	}
	if !read {
		self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorStore)
		return
	}
	shown := self.current().catalog
	// the store has its answer: now the server's, the last thing before it opens
	sidecarViewAsk(self.sidecarView, &self.purchaseAsks, self.source.tiers, func(catalog *sidecarComputeCatalog, err error) {
		if err != nil {
			errorId, _ := sidecarComputeActErrorOf(err)
			self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, errorId)
			return
		}
		self.setCatalog(catalog.readable())
		self.buyInStore(purchase, shown, store)
	})
}

func (self *SidecarComputePlansViewController) buyInStore(purchase sidecarComputePurchase, shown *sidecarComputeCatalog, store *sidecarComputeStoreRead) {
	state := self.current()
	catalog, build := state.catalog, state.build
	fail := func(errorId string) {
		self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, errorId)
		self.settle(purchase.purchaseId, nil, false)
	}
	if reason := catalog.planReason(build, purchase.plan); reason != SidecarComputeReasonNone {
		fail(sidecarComputeReasonError(reason))
		return
	}
	productId := build.productId(catalog, catalog.plan(purchase.plan))
	price, listed := store.prices[productId]
	if !listed {
		fail(SidecarComputeErrorStoreMissing)
		return
	}
	if !catalog.matchesReview(shown, purchase.plan) || catalog.planOfferId(purchase.plan, price) != purchase.offerId {
		fail(SidecarComputeErrorOfferChanged)
		return
	}
	replaceProductId, replaceMode, errorId := catalog.replacement(build, store.owned, build.renewsPro(state.proStore))
	if errorId != SidecarComputeErrorNone {
		fail(errorId)
		return
	}
	if !self.openPurchase(purchase.purchaseId, func(_ *sidecarComputePlansState, purchase *sidecarComputePurchase) {
		purchase.state = SidecarComputePurchaseStore
		purchase.money = SidecarComputeMoneyUnknown
	}) {
		return
	}
	self.handOff(sidecarComputeHandoff{
		kind: SidecarComputeHandoffBuyInStore, productId: productId, accountId: catalog.networkId,
		replaceProductId: replaceProductId, replaceMode: replaceMode,
	})
}

// The error a reason becomes when it is found after the press.
func sidecarComputeReasonError(reason string) string {
	switch reason {
	case SidecarComputeReasonMayNotBuy:
		return SidecarComputeErrorMayNotBuy
	case SidecarComputeReasonSalesClosed:
		return SidecarComputeErrorSalesClosed
	case SidecarComputeReasonPlansClosed:
		return SidecarComputeErrorPlansClosed
	case SidecarComputeReasonOwnStorage:
		return SidecarComputeErrorOwnStorage
	case SidecarComputeReasonCurrentPlan:
		return SidecarComputeErrorCurrentPlan
	case SidecarComputeReasonStoreMissing:
		return SidecarComputeErrorStoreMissing
	}
	return SidecarComputeErrorOfferChanged
}

// Reports a store's proof of a purchase until the answer is final. The app
// keeps the proof on disk first, and hands every one it still has over again at
// each start. purchaseJson is StorePurchase's. The Api is the app's own, with
// the credential of the network signed in to.
func (self *SidecarComputePlansViewController) ReportPurchase(api *Api, market string, proofId string, productId string, purchaseJson string) {
	self.do(func() {
		if proofId == "" || self.proofs[proofId] != nil {
			return
		}
		proof := &sidecarComputeProof{api: api, market: market, purchaseJson: purchaseJson}
		self.proofs[proofId] = proof
		state := self.current()
		purchase := state.purchase
		if state.changeProof(self.settings) {
			proof.change = true
			self.report(proofId, proof)
			return
		}
		plan := ""
		for _, tier := range sidecarComputeTiers {
			if productId == "compute."+tier+".monthly" {
				plan = tier
			}
		}
		switch {
		case plan != "" && purchase.plan == plan && purchase.state != SidecarComputePurchaseChecking && purchase.state != SidecarComputePurchaseDone:
			proof.purchaseId = purchase.purchaseId
		case !purchase.running() && !purchase.waits():
			// one of an earlier run, or one the store finished by itself
			proof.purchaseId = self.beginPurchase(sidecarComputePurchase{plan: plan})
		}
		self.finishPurchase(proof.purchaseId, SidecarComputePurchaseCrediting, SidecarComputeMoneyYes, SidecarComputeErrorNone)
		self.report(proofId, proof)
	})
}

// The longest wait between two reports of a purchase that the server doesn't hold yet
// for its own network.
const sidecarUnheldReportDelayMax = time.Hour

// How long the next report of the proof waits, after its attempts so far: the
// contract's waits, 1 s to 5 min, and past them, for one whose person was told that it
// is another network's, twice the last each time up to sidecarUnheldReportDelayMax.
func (self *sidecarComputeProof) delay() time.Duration {
	delay := time.Duration(PurchaseReportBackoffMillis(int32(self.attempt-1))) * time.Millisecond
	if self.told {
		for range self.attempt - len(purchaseReportBackoffMillis) {
			if delay = 2 * delay; sidecarUnheldReportDelayMax <= delay {
				return sidecarUnheldReportDelayMax
			}
		}
	}
	return delay
}

func (self *SidecarComputePlansViewController) report(proofId string, proof *sidecarComputeProof) {
	type answer struct {
		status   string
		finalize string
	}
	attempt, delay := proof.attempt, proof.delay()
	sidecarViewAsk(self.sidecarView, &proof.asks, func(ctx context.Context) (answer, error) {
		if 0 < attempt {
			if err := sidecarViewWait(ctx, delay); err != nil {
				return answer{}, err
			}
		}
		status, finalize, err := self.source.report(ctx, proof.api, proof.market, proof.purchaseJson)
		return answer{status: status, finalize: finalize}, err
	}, func(reported answer, err error) {
		if err != nil || !IsPurchaseReportTerminal(reported.status) {
			// the store charged, so this is never a failure: it is paid and being
			// added, and the next report follows
			errorId := SidecarComputeErrorNone
			if err != nil {
				errorId, _ = sidecarComputeActErrorOf(err)
			}
			if !proof.told {
				self.finishPurchase(proof.purchaseId, SidecarComputePurchaseCrediting, SidecarComputeMoneyYes, errorId)
			}
			proof.attempt += 1
			self.report(proofId, proof)
			return
		}
		if reported.finalize == SidecarComputeFinalizeKeep && proof.purchaseId != 0 {
			// another network's, which the server was not told of yet: it is said
			// once, and the store's transaction stays open and is reported again,
			// in this run and at each start, until the server holds it
			if !proof.told {
				proof.told = true
				self.finishPurchase(proof.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyYes, SidecarComputeErrorPaidOtherNetwork)
				self.refresh(false)
			}
			proof.attempt += 1
			self.report(proofId, proof)
			return
		}
		delete(self.proofs, proofId)
		refusedId := SidecarComputeErrorNone
		switch reported.status {
		case PurchaseReportStatusCredited, PurchaseReportStatusAlreadyCredited:
			self.finishPurchase(proof.purchaseId, SidecarComputePurchaseDone, SidecarComputeMoneyYes, SidecarComputeErrorNone)
		case PurchaseReportStatusWrongNetwork:
			refusedId = SidecarComputeErrorPaidOtherNetwork
		default:
			refusedId = SidecarComputeErrorPaidNotAccepted
		}
		if proof.change {
			self.changeReported(refusedId)
		}
		if refusedId != SidecarComputeErrorNone {
			if proof.purchaseId == 0 {
				// another payment is on the sheets. The app keeps the proof, and
				// the next start tells of it: paid for nothing is never kept quiet
				return
			}
			if !proof.told || refusedId != SidecarComputeErrorPaidOtherNetwork {
				self.finishPurchase(proof.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyYes, refusedId)
			}
		}
		kind := SidecarComputeHandoffForget
		switch reported.finalize {
		case SidecarComputeHandoffFinish, SidecarComputeHandoffAcknowledge:
			kind = reported.finalize
		}
		self.handOff(sidecarComputeHandoff{kind: kind, proofId: proofId})
		self.refresh(false)
	})
}

// -- handoffs

func (self *SidecarComputePlansViewController) handOff(handoff sidecarComputeHandoff) int64 {
	self.handoffId += 1
	handoff.handoffId = self.handoffId
	// one of a kind waits at a time, but each proof has its own
	handoffs := []sidecarComputeHandoff{}
	func() {
		self.handoffLock.Lock()
		defer self.handoffLock.Unlock()
		for _, other := range self.current().handoffs {
			if other.kind != handoff.kind || other.proofId != handoff.proofId {
				handoffs = append(handoffs, other)
			} else {
				// no one waits for its answer any more
				delete(self.untaken, other.handoffId)
			}
		}
		self.untaken[handoff.handoffId] = true
	}()
	self.change(func(state *sidecarComputePlansState) {
		state.handoffs = append(handoffs, handoff)
	})
	return handoff.handoffId
}

// Whether the caller is the one to do the handoff: true once, for the first
// that asks, so two windows never open two sheets.
func (self *SidecarComputePlansViewController) TakeHandoff(handoffId int64) bool {
	taken := func() bool {
		self.handoffLock.Lock()
		defer self.handoffLock.Unlock()
		if !self.untaken[handoffId] {
			return false
		}
		delete(self.untaken, handoffId)
		return true
	}()
	if taken {
		self.do(func() {
			self.change(func(state *sidecarComputePlansState) {
				state.handoffs = slices.DeleteFunc(slices.Clone(state.handoffs), func(handoff sidecarComputeHandoff) bool {
					return handoff.handoffId == handoffId
				})
			})
		})
	}
	return taken
}

// How a handoff the app took went (SidecarComputeOutcome*). A purchase the
// store finished is told with ReportPurchase first, and then here.
func (self *SidecarComputePlansViewController) HandoffDone(handoffId int64, kind string, outcome string) {
	self.do(func() {
		purchase := self.current().purchase
		switch kind {
		case SidecarComputeHandoffReadStore:
			if store := self.store; store != nil && store.handoffId == handoffId {
				self.storeRead(store, outcome)
			}
		case SidecarComputeHandoffOpenUrl:
			if outcome != SidecarComputeOutcomeFailed || self.paygoNoBrowser(handoffId) {
				return
			}
			if purchase.state != SidecarComputePurchaseBrowser {
				// a renewal's page, and nothing here opens one
				self.change(func(state *sidecarComputePlansState) {
					state.manageState = SidecarComputeActionFailed
				})
			} else {
				self.movePurchase(purchase.purchaseId, func(_ *sidecarComputePlansState, purchase *sidecarComputePurchase) {
					purchase.errorId = SidecarComputeErrorNoBrowser
				})
			}
		case SidecarComputeHandoffAddSignIn:
			if purchase.state != SidecarComputePurchaseSignIn {
				return
			}
			switch outcome {
			case SidecarComputeOutcomeCancelled:
				self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseNotPaid, SidecarComputeMoneyNo, SidecarComputeErrorNone)
			case SidecarComputeOutcomeDone:
				self.change(func(state *sidecarComputePlansState) {
					state.guest = SidecarComputeGuestNo
				})
				self.resume()
			}
		case SidecarComputeHandoffAccountSignIn:
			self.accountHandoffDone(outcome)
		case SidecarComputeHandoffBuyInStore:
			if self.changeStoreDone(handoffId, outcome) {
				return
			}
			if purchase.state != SidecarComputePurchaseStore {
				// the proof came first, or the sheet was closed
				return
			}
			switch outcome {
			case SidecarComputeOutcomeCancelled:
				self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseNotPaid, SidecarComputeMoneyNo, SidecarComputeErrorNone)
			case SidecarComputeOutcomePending:
				self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseStorePending, SidecarComputeMoneyUnknown, SidecarComputeErrorNone)
			case SidecarComputeOutcomeDone:
				// paid with no proof yet: the store or the next start brings it
				self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseCrediting, SidecarComputeMoneyYes, SidecarComputeErrorNone)
			case SidecarComputeOutcomeFailed:
				self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorStore)
			default:
				self.finishPurchase(purchase.purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyUnknown, SidecarComputeErrorUnanswered)
				self.refresh(false)
			}
		}
	})
}

// -- the first suggestions

// The person used the suggestion shown, or dismissed it: the next one is kept for them. The
// last opens the plans, and is used once they show.
func (self *SidecarComputePlansViewController) AdvanceSuggestion(suggestion string, used bool) {
	self.do(func() {
		state := self.current()
		if state.suggestion != suggestion || suggestion == SidecarComputeSuggestionNone {
			return
		}
		if suggestion == SidecarComputeSuggestionCompute && used {
			self.open(SidecarComputeSheetPlans, "enclave", "")
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			state.suggestion = sidecarComputeSuggestionAfter(suggestion, used)
		})
	})
}

// The request by a name that says nothing of who made it.
func (self sidecarComputeRequest) key() string {
	digest := sha256.Sum256([]byte(self.memberId + "\n" + self.action + "\n" + self.plan + "\n" + strconv.FormatInt(self.requestedMillis, 10)))
	return hex.EncodeToString(digest[:16])
}
