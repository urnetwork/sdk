//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_snapshot.go -- what an app draws of the plan sheets
// (DESIGN-UI T63 to T68). Ids, amounts and times, never sentences. Money is
// in nano-USD, except StorePrice, which is the store's own text.

// The plan sheets at one moment. Immutable.
type SidecarComputePlansSnapshot struct {
	// Rises at every change, and is never 0.
	Version int64 `json:"version"`
	// The read of the plans. It never hides a payment.
	Read *SidecarReadState `json:"read"`

	// The sheet to show (SidecarComputeSheet*), "" for none.
	Sheet string `json:"sheet"`
	// What needed compute, "" when no sheet is open: model, enclave, search or
	// storage.
	Action string `json:"action"`
	// The sheet can be closed now.
	CanDismiss bool `json:"can_dismiss"`
	// Pay as you go reached its limit, which is raised on the web.
	RaiseCap bool `json:"raise_cap"`

	NetworkPlan string `json:"network_plan"`
	// The plan in force: the compute plan's, else the network's.
	CurrentPlan string `json:"current_plan"`
	MayBuy      bool   `json:"may_buy"`
	// Credits are on sale. Of a plan its row says so (Reason).
	SalesOpen bool `json:"sales_open"`
	// The compute plan being paid for: the market that renews it (stripe,
	// app_store, google_play, or SidecarComputeMarketElsewhere) and when its month
	// ends. "" and 0 for none.
	PaidMarket string `json:"paid_market"`
	// Where that market is a store: the device that the plan is changed on, by the
	// name this device knows it by. "" where it can't name one.
	PaidDeviceName string `json:"paid_device_name"`
	PaidEndMillis  int64  `json:"paid_end_millis"`
	// Its renewal is off: it ends then, and doesn't renew.
	PaidEnding bool `json:"paid_ending"`

	// UR Pro's renewals that go on beside the compute plan, which includes Pro.
	// None before a compute plan is paid for. ManageRenewal opens where one is
	// ended. ManageState is a SidecarComputeAction*.
	ProRenewals *SidecarComputeProRenewalList `json:"pro_renewals"`
	ManageState string                        `json:"manage_state"`

	// The plan in force that another store bills, while a plan can be bought
	// here: it takes over from that one. Say above the button that its paid days
	// are added, and what becomes of its renewal: Stopping, the service ends it;
	// On, the person ends it in its store after they paid. ManageRenewal opens
	// that store, the second choice. nil for none.
	TakesOver *SidecarComputeOtherPlan `json:"takes_over"`
	// The plan another store still has beside the one in force, whose paid days
	// were added to it. Said with the payment that took over from it, and on T7.
	// ManageRenewal opens where it is ended. nil for none.
	OtherPlan *SidecarComputeOtherPlan `json:"other_plan"`

	Plans *SidecarComputePlanRowList `json:"plans"`
	// The plans to choose from, those that renew compute credits. The others are
	// only compared with them.
	Choices    *SidecarComputePlanRowList `json:"choices"`
	ChosenPlan string                     `json:"chosen_plan"`
	// The most a change to the chosen plan adds to this month, 0 when no compute
	// plan is in force here: another begins with its whole price.
	ChangeNanoUsd int64 `json:"change_nano_usd"`

	// The prices beside the plans, 0 when not known.
	EnclaveMonthNanoUsd   int64 `json:"enclave_month_nano_usd"`
	StorageGbMonthNanoUsd int64 `json:"storage_gb_month_nano_usd"`
	// The most a web search costs: the highest price of any search engine. Each
	// engine's own is its row's (SidecarModelSearchEngineRow).
	SearchNanoUsd int64 `json:"search_nano_usd"`

	// The one button of the sheet.
	Button *SidecarComputeButton `json:"button"`
	// The last payment, also while no sheet is open.
	Purchase *SidecarComputePurchase `json:"purchase"`
	// The sheet tells of the payment alone: the plan or the credits it is for and
	// what became of it, with no plan, amount or method to choose, nothing to
	// compare and no way to another sheet. It is so from when its page, its
	// invoice or the store's sheet opened until the sheet closes, PayAgain or
	// ChooseAnother, and Choose, SetCredits and SetMethod do nothing until then.
	PaymentOnly bool `json:"payment_only"`
	// A payment page that was left for another choice can still be paid. Said
	// above the choices: it is to be closed, since paying there still counts.
	PageLeft bool `json:"page_left"`
	// SavedState holds a payment that was made, may have been, or can still be. An
	// app with a store for each of its windows keeps the text for all of them, over
	// a restart, for as long as this is so.
	KeepsPayment bool `json:"keeps_payment"`

	// Credits to buy, in dollars, and what is on sale with the method.
	Credits        int64 `json:"credits"`
	CreditsMin     int64 `json:"credits_min"`
	CreditsMax     int64 `json:"credits_max"`
	CreditsStep    int64 `json:"credits_step"`
	CreditsLowered bool  `json:"credits_lowered"`
	// card, or a coin's id (CryptoAsset*).
	CreditsMethod string      `json:"credits_method"`
	Methods       *StringList `json:"methods"`
	// A coin's invoice, nil for none.
	Invoice *SidecarComputeInvoice `json:"invoice"`

	// Asking those who may buy (SidecarComputeRequest*).
	RequestState   string `json:"request_state"`
	RequestErrorId string `json:"request_error_id"`
	// What it is for, as the person named it: the enclave they were about to
	// start, "" where Action is all there is to say. It is on this screen alone
	// and never in the request.
	RequestName string `json:"request_name"`
	// What members asked for, for one who may buy.
	Requests *SidecarComputeRequestRowList `json:"requests"`

	// T67, nil while its sheet is not open: what is chosen, the saved enclaves,
	// the shapes to choose from, and the sellers of the shape, the cheapest first.
	Launch   *SidecarComputeLaunch         `json:"launch"`
	Enclaves *SidecarComputeEnclaveRowList `json:"enclaves"`
	Shapes   *StringList                   `json:"shapes"`
	Sellers  *SidecarComputeSellerRowList  `json:"sellers"`

	// What keeping a file costs, all 0 for none.
	StorageByteCount        int64 `json:"storage_byte_count"`
	StorageRetentionNanoUsd int64 `json:"storage_retention_nano_usd"`
	StorageMonthNanoUsd     int64 `json:"storage_month_nano_usd"`

	// Pay as you go, which T7 opens over the balance with OpenPaygo. Never nil.
	Paygo *SidecarComputePaygo `json:"paygo"`

	// The first suggestion to show (SidecarComputeSuggestion*). The app keeps it.
	Suggestion string `json:"suggestion"`

	// What the app is asked to do, the first first.
	Handoffs *SidecarComputeHandoffList `json:"handoffs"`
}

type SidecarComputeOtherPlan struct {
	Plan string `json:"plan"`
	Name string `json:"name"`
	// stripe, app_store or google_play, or SidecarComputeMarketElsewhere
	Market string `json:"market"`
	// SidecarComputeRenewal*
	Renewal string `json:"renewal"`
	// Its next bill where it renews, else the end of its paid days.
	EndMillis int64 `json:"end_millis"`
}

type SidecarComputeProRenewal struct {
	// stripe, app_store or google_play, or SidecarComputeMarketElsewhere
	Market      string `json:"market"`
	RenewMillis int64  `json:"renew_millis"`
}

type SidecarComputeProRenewalList struct {
	exportedList[*SidecarComputeProRenewal]
}

func NewSidecarComputeProRenewalList() *SidecarComputeProRenewalList {
	return &SidecarComputeProRenewalList{exportedList: *newExportedList[*SidecarComputeProRenewal]()}
}

// What a plan's price is (SidecarComputePlanRow.PriceState).
const (
	// StorePrice, or MonthNanoUsd where that is ""
	SidecarComputePriceMonth = "month"
	// the plan without a price: Community alone
	SidecarComputePriceFree = "free"
	// the service did not say it: it isn't available, and the plan isn't free
	SidecarComputePriceMissing = "missing"
)

func (self *sidecarComputePlan) priceState() string {
	switch {
	case self.plan == "community":
		return SidecarComputePriceFree
	case self.monthNanoUsd == 0:
		return SidecarComputePriceMissing
	}
	return SidecarComputePriceMonth
}

// A plan of T63. Reason says why it can't be bought here
// (SidecarComputeReason*), "" when it can.
type SidecarComputePlanRow struct {
	Plan    string `json:"plan"`
	Name    string `json:"name"`
	Compute bool   `json:"compute"`
	// SidecarComputePrice*. MonthNanoUsd is a price only for "month".
	PriceState     string `json:"price_state"`
	MonthNanoUsd   int64  `json:"month_nano_usd"`
	ComputeCredits int64  `json:"compute_credits"`
	// The storage with URnetwork that the plan includes without credit: for the
	// network, and on "team" for each paid seat, all seats together. 0 for none, or
	// when the service doesn't say: show no line then. What lies on the person's own
	// devices never counts. Show it in decimal GB, as every size
	StorageByteCount int64  `json:"storage_byte_count"`
	Current          bool   `json:"current"`
	Chosen           bool   `json:"chosen"`
	Reason           string `json:"reason"`
	// The store's product and its own price, "" where no store sells it.
	ProductId  string `json:"product_id"`
	StorePrice string `json:"store_price"`
}

type SidecarComputePlanRowList struct {
	exportedList[*SidecarComputePlanRow]
}

func NewSidecarComputePlanRowList() *SidecarComputePlanRowList {
	return &SidecarComputePlanRowList{exportedList: *newExportedList[*SidecarComputePlanRow]()}
}

type SidecarComputePurchase struct {
	// Which payment it is, 0 for none.
	PurchaseId int64 `json:"purchase_id"`
	// SidecarComputePurchase*
	State string `json:"state"`
	// Whether it took money (SidecarComputeMoney*): what is said first. Once it is
	// done it is SidecarComputeMoneyYes only where a store or the service answered
	// for this very payment. Else the plan is on or credits came, and another
	// member may have bought them: say that, and never that this one was paid.
	MoneyMoved string `json:"money_moved"`
	// Why it stands where it does (SidecarComputeError*).
	ErrorId string `json:"error_id"`
	Plan    string `json:"plan"`
	Credits int64  `json:"credits"`
	Method  string `json:"method"`
	// The checkout page while it is open, to copy when no browser opened.
	Url string `json:"url"`
	// After an amount past a limit of the network (SidecarComputeErrorBalanceCap,
	// SidecarComputeErrorDailyLimit): the most dollars that work now, which
	// Credits then has, or, with 0, when something works again. 0 when not known.
	LimitCredits int64 `json:"limit_credits"`
	LimitMillis  int64 `json:"limit_millis"`
	// Why the last check of it did not answer (SidecarComputeError*).
	CheckErrorId string `json:"check_error_id"`
	// For one that no one can tell of (SidecarComputeMoneyUnknown): it can't be
	// paid again before this time, a full minute, however often it is checked. 0
	// once that is past.
	AgainMillis int64 `json:"again_millis"`
	// The person may say to pay again (PayAgain): beside the button, never in its
	// place, and saying that it is a second payment.
	CanPayAgain bool `json:"can_pay_again"`
	// Whether its page or its invoice can be left for another choice
	// (ChooseAnother): SidecarComputeButtonReady, SidecarComputeButtonBusy while a
	// press reads whether it was paid, "" when there is nothing to leave.
	// CheckErrorId says why that read failed.
	ChooseAnother string `json:"choose_another"`
	// The balance as it is now, once credits came, and for credits that no one can
	// tell of once they can be paid again: the person sees for themselves whether
	// theirs did.
	HasBalance     bool  `json:"has_balance"`
	BalanceNanoUsd int64 `json:"balance_nano_usd"`
	// For one that is done: the checkout page of another payment may still be open,
	// and paying there is a charge of its own. Say to close it. No app can close it
	// itself.
	PageOpen bool `json:"page_open"`
}

// A coin's invoice, shown exactly as given: the amount and the address are what
// a wallet must send.
type SidecarComputeInvoice struct {
	Credits        int64  `json:"credits"`
	Asset          string `json:"asset"`
	Network        string `json:"network"`
	NetworkWarning string `json:"network_warning"`
	Amount         string `json:"amount"`
	Address        string `json:"address"`
	Memo           string `json:"memo"`
	// What a wallet opens, and the code's text. Each is "" when it did not check
	// out, and the address and the amount are then copied.
	WalletUri     string `json:"wallet_uri"`
	QrText        string `json:"qr_text"`
	ExpiresMillis int64  `json:"expires_millis"`
	Expired       bool   `json:"expired"`
}

type SidecarComputeRequestRow struct {
	// OpenRequest's
	Key string `json:"key"`
	// The member as this device names them, "" when it can't: say that a member
	// asked, never their id.
	MemberName      string `json:"member_name"`
	Action          string `json:"action"`
	Plan            string `json:"plan"`
	RequestedMillis int64  `json:"requested_millis"`
}

type SidecarComputeRequestRowList struct {
	exportedList[*SidecarComputeRequestRow]
}

func NewSidecarComputeRequestRowList() *SidecarComputeRequestRowList {
	return &SidecarComputeRequestRowList{exportedList: *newExportedList[*SidecarComputeRequestRow]()}
}

// One thing only the app can do (SidecarComputeHandoff*). Take it with
// TakeHandoff, and say how it went with HandoffDone.
type SidecarComputeHandoff struct {
	HandoffId int64  `json:"handoff_id"`
	Kind      string `json:"kind"`
	// buy_in_store: the product, and the account id to buy it for. The
	// subscription it takes the place of, "" for none, and how that is charged
	// (SidecarComputeReplace*).
	ProductId        string `json:"product_id"`
	AccountId        string `json:"account_id"`
	ReplaceProductId string `json:"replace_product_id"`
	ReplaceMode      string `json:"replace_mode"`
	// open_url
	Url string `json:"url"`
	// finish, acknowledge, forget: ReportPurchase's
	ProofId string `json:"proof_id"`
}

type SidecarComputeHandoffList struct {
	exportedList[*SidecarComputeHandoff]
}

func NewSidecarComputeHandoffList() *SidecarComputeHandoffList {
	return &SidecarComputeHandoffList{exportedList: *newExportedList[*SidecarComputeHandoff]()}
}

// The plan sheets now. From memory, on any thread.
func (self *SidecarComputePlansViewController) GetSnapshot() *SidecarComputePlansSnapshot {
	return self.GetSnapshotSince(0)
}

// The same: nothing here is long enough to send in parts.
func (self *SidecarComputePlansViewController) GetSnapshotSince(heldVersion int64) *SidecarComputePlansSnapshot {
	state, version, _ := self.since(heldVersion)
	return state.snapshot(version)
}

func (self *sidecarComputeCatalog) otherPlanRow(other *sidecarComputeOtherPlan, build sidecarComputeBuild) *SidecarComputeOtherPlan {
	if other == nil {
		return nil
	}
	plan := self.plan(other.tier)
	if plan == nil {
		return nil
	}
	return &SidecarComputeOtherPlan{
		Plan: plan.plan, Name: plan.name, Market: build.marketShown(other.market), Renewal: other.renewal, EndMillis: other.endMillis,
	}
}

func (self *sidecarComputePlansState) snapshot(version int64) *SidecarComputePlansSnapshot {
	button := self.button()
	purchase := self.purchase
	purchaseState := purchase.state
	if purchaseState == SidecarComputePurchaseSignIn && self.guest == SidecarComputeGuestNo ||
		purchaseState == SidecarComputePurchaseAccountSignIn && purchase.signedIn {
		// signed in: nothing more is asked of the person
		purchaseState = SidecarComputePurchaseChecking
	}
	snapshot := &SidecarComputePlansSnapshot{
		Version:     version,
		Read:        self.read.snapshot(),
		Sheet:       self.sheet,
		Action:      self.action,
		CanDismiss:  !purchase.holdsSheet(),
		RaiseCap:    self.raiseCap,
		ProRenewals: NewSidecarComputeProRenewalList(),
		Plans:       NewSidecarComputePlanRowList(),
		Choices:     NewSidecarComputePlanRowList(),
		ChosenPlan:  self.chosen,
		Button:      button.snapshot(),
		Purchase: &SidecarComputePurchase{
			PurchaseId: purchase.purchaseId, State: purchaseState, MoneyMoved: purchase.money, ErrorId: purchase.errorId,
			Plan: purchase.plan, Credits: purchase.credits, Method: purchase.method, Url: purchase.url,
			LimitCredits: purchase.limitCredits, LimitMillis: purchase.limitMillis, CheckErrorId: self.checkErrorId,
			AgainMillis: self.againMillis, CanPayAgain: purchase.canPayAgain(), PageOpen: purchase.pageOpen,
		},
		PaymentOnly:    self.paymentOnly(),
		PageLeft:       self.pageLeft && self.sells() && !self.paymentOnly(),
		KeepsPayment:   self.keepsPayment(),
		Credits:        self.credits,
		CreditsLowered: self.creditsLowered,
		CreditsMethod:  self.method,
		Methods:        NewStringList(),
		RequestState:   self.requestState,
		ManageState:    self.manageState,
		RequestErrorId: self.requestErrorId,
		Requests:       NewSidecarComputeRequestRowList(),
		Enclaves:       NewSidecarComputeEnclaveRowList(),
		Shapes:         NewStringList(),
		Sellers:        NewSidecarComputeSellerRowList(),
		Paygo:          self.paygoShown(),
		Suggestion:     self.suggestion,
		Invoice:        self.invoice.shown(self.expired),
		Handoffs:       NewSidecarComputeHandoffList(),
	}
	if self.canChooseAnother() {
		snapshot.Purchase.ChooseAnother = SidecarComputeButtonReady
		if self.choosing {
			snapshot.Purchase.ChooseAnother = SidecarComputeButtonBusy
		}
	}
	creditsCame := purchase.state == SidecarComputePurchaseDone && purchase.credits != 0
	if amounts := self.amounts; amounts != nil && (creditsCame || purchase.canPayAgain()) {
		snapshot.Purchase.HasBalance = true
		snapshot.Purchase.BalanceNanoUsd = amounts.balanceNanoUsd
	}
	if sidecarComputeRoleOf(self.sheet) != "" {
		snapshot.Launch = self.launch.show(self.catalog, snapshot.Enclaves, snapshot.Shapes, snapshot.Sellers)
	}
	if self.sheet == SidecarComputeSheetRequest && sidecarComputeRoleOf(self.launch.returnSheet) != "" {
		snapshot.RequestName = self.launch.draft().Name
	}
	if storage := self.storage; storage != nil {
		snapshot.StorageByteCount = storage.byteCount
		snapshot.StorageRetentionNanoUsd = storage.retentionNanoUsd
		snapshot.StorageMonthNanoUsd = storage.monthNanoUsd
	}
	for _, handoff := range self.handoffs {
		snapshot.Handoffs.Add(&SidecarComputeHandoff{
			HandoffId: handoff.handoffId, Kind: handoff.kind, ProductId: handoff.productId, AccountId: handoff.accountId,
			ReplaceProductId: handoff.replaceProductId, ReplaceMode: handoff.replaceMode, Url: handoff.url, ProofId: handoff.proofId,
		})
	}
	catalog := self.catalog
	if catalog == nil {
		return snapshot
	}
	snapshot.NetworkPlan = catalog.networkPlan
	snapshot.CurrentPlan = catalog.currentPlan()
	// paid for, also where the plans were read before it
	paidFor := purchase.state == SidecarComputePurchaseDone && purchase.plan != ""
	if paidFor {
		snapshot.CurrentPlan = purchase.plan
	}
	snapshot.MayBuy = catalog.mayBuy
	snapshot.SalesOpen = catalog.creditOpen
	if !paidFor {
		snapshot.ChangeNanoUsd = catalog.changeNanoUsd(self.build, self.chosen)
		if catalog.planReason(self.build, self.chosen) == SidecarComputeReasonNone {
			snapshot.TakesOver = catalog.otherPlanRow(catalog.takesOver(self.build), self.build)
		}
	}
	if catalog.mayBuy {
		snapshot.OtherPlan = catalog.otherPlanRow(catalog.other, self.build)
	}
	snapshot.StorageGbMonthNanoUsd = catalog.storageGbMonthNanoUsd
	snapshot.SearchNanoUsd = catalog.searchNanoUsd
	for _, month := range catalog.shapeMonths {
		if month.shape == sidecarComputeSummaryShape && snapshot.EnclaveMonthNanoUsd == 0 {
			snapshot.EnclaveMonthNanoUsd = month.monthNanoUsd
		}
	}
	if paid := catalog.paid(); paid != nil {
		snapshot.PaidMarket = self.build.marketShown(paid.market)
		snapshot.PaidDeviceName = paid.storeDevice
		snapshot.PaidEndMillis = paid.endMillis
		snapshot.PaidEnding = paid.state == sidecarComputePeriodEnding
	}
	for _, renewal := range catalog.proRenewals(self.proRenewals) {
		snapshot.ProRenewals.Add(&SidecarComputeProRenewal{Market: self.build.marketShown(renewal.market), RenewMillis: renewal.renewMillis})
	}
	for i := range catalog.plans {
		plan := &catalog.plans[i]
		row := &SidecarComputePlanRow{
			Plan: plan.plan, Name: plan.name, Compute: plan.tier != "", PriceState: plan.priceState(), MonthNanoUsd: plan.monthNanoUsd,
			ComputeCredits: plan.computeCredits, StorageByteCount: plan.storageByteCount, Current: plan.plan == snapshot.CurrentPlan, Chosen: plan.plan == self.chosen,
			ProductId: self.build.productId(catalog, plan),
		}
		if row.Compute {
			row.Reason = catalog.planReason(self.build, plan.plan)
			row.StorePrice = self.storePrices[row.ProductId]
			snapshot.Choices.Add(row)
		}
		snapshot.Plans.Add(row)
	}
	if creditRange := self.creditRange(self.method); creditRange != nil {
		snapshot.CreditsMin = creditRange.min
		snapshot.CreditsMax = creditRange.max
		snapshot.CreditsStep = creditRange.step
	}
	for _, method := range append([]string{sidecarComputeMethodCard}, sidecarComputeCoins...) {
		if catalog.creditRange(self.build, method) != nil {
			snapshot.Methods.Add(method)
		}
	}
	if catalog.mayBuy {
		for _, request := range catalog.requests {
			if catalog.requestPrompt(self.build, request).sheet == SidecarComputeSheetNone {
				// the network's plan covers it now
				continue
			}
			snapshot.Requests.Add(&SidecarComputeRequestRow{
				Key: request.key(), MemberName: request.memberName, Action: request.action,
				Plan: request.plan, RequestedMillis: request.requestedMillis,
			})
		}
	}
	return snapshot
}
