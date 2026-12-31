//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_view_controller.go -- the compute balance's page and pill
// (DESIGN-UI T7): the balance, what is set aside, the plan, where the credits
// went, the activity, the credits that were added and giving one back
// (sidecar_compute_refund.go), web search terms and Redeem code. Buying is the plan sheets' (sidecar_compute_plans_view_controller.go):
// this says only which of them to open, and always says one, whatever could not
// be read.
//
// Each part has its own read, so one that fails hides no other. The balance's
// version rises at each change, so while it stands the spend and the activity
// are not read again.

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"
)

type SidecarComputeViewListener interface {
	// The snapshot changed. Called on a Go thread.
	ComputeViewChanged()
}

// The tunables of the balance's page.
type sidecarComputeViewSettings struct {
	view *sidecarViewSettings
	list *sidecarListSettings
	// The credits are fewer than the charges and come by months.
	creditList *sidecarListSettings
	// The longest promotion code that is sent. A longer one is no code.
	RedeemCodeMaxCharCount int
}

func defaultSidecarComputeViewSettings() *sidecarComputeViewSettings {
	list := defaultSidecarListSettings()
	// a page of the api, so that reading on is one page and not two
	list.PageRowCount = 100
	creditList := defaultSidecarListSettings()
	creditList.PageRowCount = 20
	return &sidecarComputeViewSettings{
		view:                   defaultSidecarViewSettings(),
		list:                   list,
		creditList:             creditList,
		RedeemCodeMaxCharCount: 64,
	}
}

// Where the page reads and acts. Its errors are those of the plan sheets'
// source.
type sidecarComputeViewSource interface {
	sidecarViewMember
	account(ctx context.Context) (*sidecarComputeAccount, error)
	tiers(ctx context.Context) (*sidecarComputeCatalog, error)
	// by is model or agent.
	spend(ctx context.Context, by string) (*sidecarComputeSpend, error)
	charges(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeChargeRow], error)
	// cursor is a month, "" for this one.
	credits(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarComputeCreditRow], error)
	// Gives a credit back to its card, the amount or nothing: what went back.
	refund(ctx context.Context, key string, amountNanoUsd int64) (int64, error)
	terms(ctx context.Context) (*sidecarComputeTerms, error)
	acceptTerms(ctx context.Context, version int64) error
	redeem(ctx context.Context, code string) (*sidecarComputeRedemption, error)
	// Sets an enclave's next month aside, or stops doing so. The amount that was
	// missing, 0 when it is done.
	reserve(ctx context.Context, enclaveId string, on bool) (needNanoUsd int64, err error)
	listen(changed func()) Sub
}

// The network's balance as the person may see it. Immutable.
type sidecarComputeAccount struct {
	// rises at each change
	version int64
	// active, low, grace, suspended or closed
	state            string
	balanceNanoUsd   int64
	availableNanoUsd int64
	heldNanoUsd      int64
	promoNanoUsd     int64
	mayBuy           bool
	salesOpen        bool
	// 0 while credits do not expire
	creditExpireMillis int64
	updateMillis       int64
	// what a suspension would stop
	atRiskEnclaveCount int
	// -1 when the network has no indexer enclave to warn of
	indexerDaysLeft int64
	reserves        []sidecarComputeAccountReserve
	storage         *sidecarComputeStorageReserve
	// when the hosted files are deleted, for the one who is told of it, 0 for
	// nobody, and whether credit stops it
	storageDeleteMillis int64
	storageAddCredit    bool
}

type sidecarComputeAccountReserve struct {
	enclaveId string
	// as this device names it, "" when it can't
	name          string
	endMillis     int64
	amountNanoUsd int64
	leftNanoUsd   int64
	renew         bool
	open          bool
	// a device changes it, and this page has none
	fixed bool
}

// The row as it was shown, for its switch.
func (self sidecarComputeAccountReserve) revision() string {
	return sidecarDigestOf("reserve", self.enclaveId, self.endMillis, self.amountNanoUsd, self.renew, self.open)
}

type sidecarComputeStorageReserve struct {
	amountNanoUsd int64
	targetNanoUsd int64
	byteCount     int64
	funded        bool
}

// The web search terms the network accepts before a search runs.
type sidecarComputeTerms struct {
	// 0 while there is no text to accept
	version int64
	text    string
	// the last version accepted and when, 0 for none
	acceptedVersion int64
	acceptedMillis  int64
	mayAccept       bool
	searchAccepted  bool
	searchCurrent   bool
}

type sidecarComputeRedemption struct {
	creditNanoUsd int64
	expireMillis  int64
}

// How an act of the page went (RedeemState, AcceptState, SidecarComputeReserveRow.State).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarComputeActionNone    = ""
	SidecarComputeActionSending = "sending"
	SidecarComputeActionDone    = "done"
	SidecarComputeActionFailed  = "failed"
)

// Why Redeem did not add credit, beside SidecarComputeError*.
const (
	SidecarComputeRedeemEmpty = "code_needed"
	// there is no such code
	SidecarComputeRedeemUnknown = "code_unknown"
	SidecarComputeRedeemEnded   = "code_ended"
	SidecarComputeRedeemUsed    = "code_redeemed"
	// another code was redeemed a short while ago
	SidecarComputeRedeemRecently = "redeemed_recently"
	// the code adds to credit that was paid for, and there is none
	SidecarComputeRedeemPaidNeeded = "paid_lot_required"

	// the month could not be set aside, for want of NeedNanoUsd
	SidecarComputeErrorUnfunded = "unfunded"
)

// What the page's payment button opens (SidecarComputeViewSnapshot.PayAct).
const (
	// the plans: OpenComputePlansViewController's Open("plans", ...)
	SidecarComputePayPlans = "plans"
	// the plan in force, to change it
	SidecarComputePayChange = "change"
	// credits by themselves, where this build sells them
	SidecarComputePayCredits = "credits"
	// asking those who may buy
	SidecarComputePayRequest = "request"
)

type sidecarComputeViewState struct {
	build sidecarComputeBuild

	read    sidecarRead
	account *sidecarComputeAccount
	// the storage deadline counts down only from an answer of now
	storageDaysLeft int64

	planRead sidecarRead
	catalog  *sidecarComputeCatalog

	window     string
	modelRead  sidecarRead
	modelSpend *sidecarComputeSpend
	agentRead  sidecarRead
	agentSpend *sidecarComputeSpend

	activityShown bool
	activityRead  sidecarRead
	charges       sidecarWindow[SidecarComputeChargeRow]

	creditsShown bool
	creditRead   sidecarRead
	credits      sidecarWindow[SidecarComputeCreditRow]

	// the credit that the question to give one back is about, nil for no question
	refundCredit *SidecarComputeCreditRow
	// the question as it was sent, while its answer is awaited
	refundSent      SidecarComputeRefund
	refundState     string
	refundErrorId   string
	refundedNanoUsd int64

	termsRead     sidecarRead
	terms         *sidecarComputeTerms
	acceptState   string
	acceptErrorId string

	redeemState   string
	redeemErrorId string
	redemption    *sidecarComputeRedemption

	// the last switch of a reserve
	reserveId      string
	reserveOn      bool
	reserveState   string
	reserveErrorId string
	needNanoUsd    int64
}

// The balance's page of the signed-in shell. It is safe for concurrent use.
type SidecarComputeViewController struct {
	*sidecarView[sidecarComputeViewState]

	settings *sidecarComputeViewSettings
	source   sidecarComputeViewSource

	account sidecarReader[sidecarComputeViewState, *sidecarComputeAccount]
	plan    sidecarReader[sidecarComputeViewState, *sidecarComputeCatalog]
	models  sidecarReader[sidecarComputeViewState, *sidecarComputeSpend]
	agents  sidecarReader[sidecarComputeViewState, *sidecarComputeSpend]
	terms   sidecarReader[sidecarComputeViewState, *sidecarComputeTerms]
	charges *sidecarList[sidecarComputeViewState, SidecarComputeChargeRow]
	credits *sidecarList[sidecarComputeViewState, SidecarComputeCreditRow]

	acts sidecarViewSends
	// the next change of the days left
	storageAsks sidecarViewAsks
	// the account's version and the UTC day that the spend and the activity were
	// read for; 0 when they were read beside the balance, so for no known version
	spentVersion int64
	spentDay     string
	// the balance that is being read is the one they were read beside
	spentBeside bool
	// a change came while the balance was read, which may have been before it
	readAgain bool
}

// Opens the balance's page. One can serve the page and the pill together.
func (self *Sidecar) OpenComputeViewController(api *Api) *SidecarComputeViewController {
	return newSidecarComputeViewController(self.ctx, newSidecarComputeViewSource(self, api), defaultSidecarComputeViewSettings())
}

func newSidecarComputeViewController(ctx context.Context, source sidecarComputeViewSource, settings *sidecarComputeViewSettings) *SidecarComputeViewController {
	self := &SidecarComputeViewController{settings: settings, source: source}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarComputeViewState{
		window: SidecarComputeWindowRecent,
	}, sidecarViewHooks[sidecarComputeViewState]{
		member: source,
		left: func(state *sidecarComputeViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.clearRefund()
		},
		start: self.start,
		stop:  self.stop,
	})
	self.account = sidecarReader[sidecarComputeViewState, *sidecarComputeAccount]{
		view:   self.sidecarView,
		readOf: func(state *sidecarComputeViewState) *sidecarRead { return &state.read },
		read:   source.account,
		set: func(state *sidecarComputeViewState, account *sidecarComputeAccount) bool {
			state.account = account
			state.storageDaysLeft = account.storageDaysLeft(time.Now())
			return false
		},
	}
	self.plan = sidecarReader[sidecarComputeViewState, *sidecarComputeCatalog]{
		view:   self.sidecarView,
		readOf: func(state *sidecarComputeViewState) *sidecarRead { return &state.planRead },
		read: func(ctx context.Context) (*sidecarComputeCatalog, error) {
			catalog, err := source.tiers(ctx)
			if err != nil {
				return nil, err
			}
			return catalog.readable(), nil
		},
		set: func(state *sidecarComputeViewState, catalog *sidecarComputeCatalog) bool {
			state.catalog = catalog
			return false
		},
	}
	spendReader := func(by string, readOf func(state *sidecarComputeViewState) *sidecarRead, spendOf func(state *sidecarComputeViewState) **sidecarComputeSpend) sidecarReader[sidecarComputeViewState, *sidecarComputeSpend] {
		return sidecarReader[sidecarComputeViewState, *sidecarComputeSpend]{
			view:   self.sidecarView,
			readOf: readOf,
			read: func(ctx context.Context) (*sidecarComputeSpend, error) {
				return source.spend(ctx, by)
			},
			set: func(state *sidecarComputeViewState, spend *sidecarComputeSpend) bool {
				*spendOf(state) = spend
				return spend.firstChargeDay == "" && len(spend.lines) == 0
			},
		}
	}
	self.models = spendReader("model",
		func(state *sidecarComputeViewState) *sidecarRead { return &state.modelRead },
		func(state *sidecarComputeViewState) **sidecarComputeSpend { return &state.modelSpend })
	self.agents = spendReader("agent",
		func(state *sidecarComputeViewState) *sidecarRead { return &state.agentRead },
		func(state *sidecarComputeViewState) **sidecarComputeSpend { return &state.agentSpend })
	self.terms = sidecarReader[sidecarComputeViewState, *sidecarComputeTerms]{
		view:   self.sidecarView,
		readOf: func(state *sidecarComputeViewState) *sidecarRead { return &state.termsRead },
		read:   source.terms,
		set: func(state *sidecarComputeViewState, terms *sidecarComputeTerms) bool {
			state.terms = terms
			return false
		},
	}
	self.charges = newSidecarList(self.sidecarView, sidecarListConfig[sidecarComputeViewState, SidecarComputeChargeRow]{
		source:      newSidecarComputePages(source.charges, nil),
		settings:    settings.list,
		windowOf:    func(state *sidecarComputeViewState) *sidecarWindow[SidecarComputeChargeRow] { return &state.charges },
		readOf:      func(state *sidecarComputeViewState) *sidecarRead { return &state.activityRead },
		compare:     compareSidecarComputeRows[SidecarComputeChargeRow],
		newestFirst: true,
	})
	self.credits = newSidecarList(self.sidecarView, sidecarListConfig[sidecarComputeViewState, SidecarComputeCreditRow]{
		source:      newSidecarComputePages(source.credits, nil),
		settings:    settings.creditList,
		windowOf:    func(state *sidecarComputeViewState) *sidecarWindow[SidecarComputeCreditRow] { return &state.credits },
		readOf:      func(state *sidecarComputeViewState) *sidecarRead { return &state.creditRead },
		compare:     compareSidecarComputeRows[SidecarComputeCreditRow],
		newestFirst: true,
	})
	return self
}

func (self *SidecarComputeViewController) AddListener(listener SidecarComputeViewListener) Sub {
	return self.listen(listener.ComputeViewChanged)
}

func (self *SidecarComputeViewController) start() {
	self.keep(self.source.listen(func() {
		self.do(self.read)
	}))
	self.readAll(false)
}

func (self *SidecarComputeViewController) stop() {
	self.change(func(state *sidecarComputeViewState) {
		state.clearStorageWarning()
	})
}

// Whole days until the hosted files are deleted, a part of one as one, 0 for
// none.
func (self *sidecarComputeAccount) storageDaysLeft(now time.Time) int64 {
	left := self.storageDeleteMillis - now.UnixMilli()
	if self.state != "suspended" || !self.mayBuy || self.storageDeleteMillis == 0 || left <= 0 {
		return 0
	}
	day := (24 * time.Hour).Milliseconds()
	return (left-1)/day + 1
}

// The deadline is only shown from an answer of now: an old one may have been
// paid for since.
func (self *sidecarComputeViewState) clearStorageWarning() {
	self.storageDaysLeft = 0
}

// Reads all of the page at once, for a start and for the person's Retry or pull.
func (self *SidecarComputeViewController) readAll(asked bool) {
	self.spentVersion, self.spentDay, self.spentBeside, self.readAgain = 0, self.today(), true, false
	self.readSpend(asked)
	self.terms.ask(asked)
	self.readAccount(asked)
}

// Reads the balance and the plan, and what was spent once the balance says that
// it moved. Changes that come while the balance is read are one more read after
// it.
func (self *SidecarComputeViewController) read() {
	if self.account.asks.asking() {
		self.readAgain = true
		return
	}
	self.readAccount(false)
}

func (self *SidecarComputeViewController) readNext() {
	self.spentBeside = false
	if self.readAgain {
		self.readAgain = false
		self.readAccount(false)
	}
}

func (self *SidecarComputeViewController) readAccount(asked bool) {
	self.plan.ask(asked)
	self.change(func(state *sidecarComputeViewState) {
		state.read.begin(asked)
	})
	sidecarViewAsk(self.sidecarView, &self.account.asks, self.account.read, func(account *sidecarComputeAccount, err error) {
		if err != nil {
			self.change(func(state *sidecarComputeViewState) {
				if state.read.fail(err, self.account.answeredAt) {
					state.account = nil
				}
				state.clearStorageWarning()
			})
			self.readNext()
			return
		}
		self.account.answeredAt = time.Now()
		self.change(func(state *sidecarComputeViewState) {
			sidecarReadAnswered(state, self.account.readOf, self.account.answeredAt, func() bool {
				return self.account.set(state, account)
			})
		})
		self.waitStorageDay()
		if day := self.today(); !self.spentBeside && (self.spentVersion != account.version || self.spentDay != day) {
			self.spentVersion, self.spentDay = account.version, day
			self.readSpend(false)
		}
		self.readNext()
	})
}

func (self *SidecarComputeViewController) today() string {
	return time.Now().UTC().Format(time.DateOnly)
}

func (self *SidecarComputeViewController) readSpend(asked bool) {
	self.models.ask(asked)
	self.agents.ask(asked)
	switch {
	case !self.current().activityShown:
	case self.charges.opened:
		self.charges.refresh(asked)
	default:
		self.charges.open()
	}
	switch {
	case !self.current().creditsShown:
	case self.credits.opened:
		self.credits.refresh(asked)
	default:
		self.credits.open()
	}
}

// Reads the balance again as the days left change, up to the deadline.
func (self *SidecarComputeViewController) waitStorageDay() {
	state := self.current()
	if state.storageDaysLeft == 0 {
		self.storageAsks.drop()
		return
	}
	next := time.UnixMilli(state.account.storageDeleteMillis).Add(-time.Duration(state.storageDaysLeft-1) * 24 * time.Hour)
	sidecarViewAsk(self.sidecarView, &self.storageAsks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(next))
	}, func(bool, error) {
		self.change(func(state *sidecarComputeViewState) {
			// the count is wrong from now on, until the balance answers
			state.clearStorageWarning()
		})
		self.read()
	})
}

// -- the page

// How this build reached the device, as the plan sheets' SetBuild.
func (self *SidecarComputeViewController) SetBuild(distribution string, beta bool) {
	self.do(func() {
		self.change(func(state *sidecarComputeViewState) {
			state.build = sidecarComputeBuildOf(distribution, beta)
		})
	})
}

// Reads all of it again, for the person's Retry or pull.
func (self *SidecarComputeViewController) Refresh() {
	self.do(func() {
		self.readAll(true)
	})
}

// Shows the spend of the recent days, or since the first charge
// (SidecarComputeWindow*). Both are in the answer already.
func (self *SidecarComputeViewController) SetWindow(window string) {
	self.do(func() {
		if window != SidecarComputeWindowRecent && window != SidecarComputeWindowAll {
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.window = window
		})
	})
}

// Whether the activity is on the screen. It is first read then.
func (self *SidecarComputeViewController) SetActivityShown(shown bool) {
	self.do(func() {
		if self.current().activityShown == shown {
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.activityShown = shown
		})
		if shown {
			self.charges.open()
		}
	})
}

// Shows the next older charges: the app is near the end of those it has.
func (self *SidecarComputeViewController) LoadOlder() {
	self.do(self.charges.loadOlder)
}

// Shows the next newer charges, which made room for older ones.
func (self *SidecarComputeViewController) LoadNewer() {
	self.do(self.charges.loadNewer)
}

// Whether the newest charge is in sight, as the app scrolls.
func (self *SidecarComputeViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.charges.setAtNewest(atNewest)
	})
}

// Whether the credits are on the screen. They are first read then.
func (self *SidecarComputeViewController) SetCreditsShown(shown bool) {
	self.do(func() {
		if self.current().creditsShown == shown {
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.creditsShown = shown
		})
		if shown {
			self.credits.open()
		}
	})
}

// Shows the next older credits: the app is near the end of those it has.
func (self *SidecarComputeViewController) LoadOlderCredits() {
	self.do(self.credits.loadOlder)
}

// Shows the next newer credits, which made room for older ones.
func (self *SidecarComputeViewController) LoadNewerCredits() {
	self.do(self.credits.loadNewer)
}

// Whether the newest credit is in sight, as the app scrolls.
func (self *SidecarComputeViewController) SetCreditsAtNewest(atNewest bool) {
	self.do(func() {
		self.credits.setAtNewest(atNewest)
	})
}

// -- acts

// Redeems a promotion code as typed. It is sent once, and is nowhere in the
// snapshot.
func (self *SidecarComputeViewController) Redeem(code string) {
	self.do(func() {
		if self.current().redeemState == SidecarComputeActionSending {
			return
		}
		code := strings.TrimSpace(code)
		switch {
		case code == "":
			self.redeemed(nil, SidecarComputeRedeemEmpty)
			return
		case self.settings.RedeemCodeMaxCharCount < len([]rune(code)):
			self.redeemed(nil, SidecarComputeRedeemUnknown)
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.redeemState = SidecarComputeActionSending
			state.redeemErrorId = ""
			state.redemption = nil
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarComputeRedemption, error) {
			return self.source.redeem(ctx, code)
		}, func(redemption *sidecarComputeRedemption, err error) {
			errorId := ""
			if err != nil {
				redemption = nil
				id, refused := sidecarComputeActErrorOf(err)
				errorId = id
				if !refused && id == SidecarComputeErrorFailed {
					// it may have been added: the balance below says, and a second try
					// of the same code says that it was
					errorId = SidecarComputeErrorUnanswered
				}
			}
			self.redeemed(redemption, errorId)
			self.read()
		})
	})
}

func (self *SidecarComputeViewController) redeemed(redemption *sidecarComputeRedemption, errorId string) {
	self.change(func(state *sidecarComputeViewState) {
		state.redemption = redemption
		state.redeemErrorId = errorId
		state.redeemState = SidecarComputeActionDone
		if redemption == nil {
			state.redeemState = SidecarComputeActionFailed
		}
	})
}

// Takes back what the last acts said: a new code is typed, or the line was read.
func (self *SidecarComputeViewController) ClearNotices() {
	self.do(func() {
		self.change(func(state *sidecarComputeViewState) {
			if state.redeemState != SidecarComputeActionSending {
				state.redeemState, state.redeemErrorId, state.redemption = SidecarComputeActionNone, "", nil
			}
			if state.acceptState != SidecarComputeActionSending {
				state.acceptState, state.acceptErrorId = SidecarComputeActionNone, ""
			}
			if state.reserveState != SidecarComputeActionSending {
				state.clearReserve()
			}
		})
	})
}

func (self *sidecarComputeViewState) clearReserve() {
	self.reserveId, self.reserveOn, self.reserveState, self.reserveErrorId, self.needNanoUsd = "", false, SidecarComputeActionNone, "", 0
}

// Accepts the web search terms that were shown whole, by their version as the
// snapshot has it. Any other version is refused, and the text of now is shown.
func (self *SidecarComputeViewController) AcceptTerms(version string) {
	self.do(func() {
		state := self.current()
		terms := state.terms
		if state.acceptState == SidecarComputeActionSending || terms == nil || !terms.mayAccept {
			return
		}
		if strconv.FormatInt(terms.version, 10) != version || terms.version == 0 {
			self.accepted(SidecarComputeErrorTermsChanged)
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.acceptState = SidecarComputeActionSending
			state.acceptErrorId = ""
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
			return true, self.source.acceptTerms(ctx, terms.version)
		}, func(_ bool, err error) {
			errorId := ""
			if err != nil {
				errorId, _ = sidecarComputeActErrorOf(err)
			}
			self.accepted(errorId)
			self.terms.ask(false)
		})
	})
}

func (self *SidecarComputeViewController) accepted(errorId string) {
	self.change(func(state *sidecarComputeViewState) {
		state.acceptState, state.acceptErrorId = SidecarComputeActionDone, errorId
		if errorId != "" {
			state.acceptState = SidecarComputeActionFailed
		}
	})
}

// Turns the renewal of an enclave's month on or off, once the person confirmed
// the row they saw (SidecarComputeReserveRow.Revision).
func (self *SidecarComputeViewController) SetReserve(enclaveId string, revision string, on bool) {
	enclaveId = idTextOf(enclaveId)
	self.do(func() {
		state := self.current()
		if state.reserveState == SidecarComputeActionSending || state.account == nil {
			return
		}
		index := slices.IndexFunc(state.account.reserves, func(reserve sidecarComputeAccountReserve) bool {
			return reserve.enclaveId == enclaveId && reserve.revision() == revision && !reserve.fixed
		})
		if index < 0 {
			self.reserved(enclaveId, on, 0, SidecarComputeErrorOfferChanged)
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.clearReserve()
			state.reserveId, state.reserveOn, state.reserveState = enclaveId, on, SidecarComputeActionSending
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (int64, error) {
			return self.source.reserve(ctx, enclaveId, on)
		}, func(needNanoUsd int64, err error) {
			switch {
			case err != nil:
				errorId, _ := sidecarComputeActErrorOf(err)
				self.reserved(enclaveId, on, 0, errorId)
			case 0 < needNanoUsd:
				self.reserved(enclaveId, on, needNanoUsd, SidecarComputeErrorUnfunded)
			default:
				self.reserved(enclaveId, on, 0, "")
			}
			self.read()
		})
	})
}

func (self *SidecarComputeViewController) reserved(enclaveId string, on bool, needNanoUsd int64, errorId string) {
	self.change(func(state *sidecarComputeViewState) {
		state.reserveId, state.reserveOn, state.needNanoUsd, state.reserveErrorId = enclaveId, on, needNanoUsd, errorId
		state.reserveState = SidecarComputeActionDone
		if errorId != "" {
			state.reserveState = SidecarComputeActionFailed
		}
	})
}

// What the payment button opens. With nothing read it is the plans, which read
// again and say what they can't do.
func (self *sidecarComputeViewState) payAct() string {
	catalog := self.catalog
	switch {
	case catalog == nil:
		return SidecarComputePayPlans
	case !catalog.mayBuy:
		return SidecarComputePayRequest
	case catalog.creditRange(self.build, sidecarComputeMethodCard) != nil:
		return SidecarComputePayCredits
	case catalog.paid() != nil:
		return SidecarComputePayChange
	}
	return SidecarComputePayPlans
}
