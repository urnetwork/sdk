//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_view_snapshot.go -- what an app draws of the compute balance
// (DESIGN-UI T7). Ids, amounts and times, never sentences. Money is in nano-USD
// and times are in unix milliseconds, 0 for none.

import (
	"strconv"
)

// The balance's page at one moment. Immutable.
type SidecarComputeViewSnapshot struct {
	// Rises at every change, and is never 0.
	Version int64 `json:"version"`

	// The read of the balance and what is set aside.
	Read *SidecarReadState `json:"read"`
	// active, low, grace, suspended, closed, or another word
	State            string `json:"state"`
	BalanceNanoUsd   int64  `json:"balance_nano_usd"`
	AvailableNanoUsd int64  `json:"available_nano_usd"`
	// Held for work under way, apart from the available.
	HeldNanoUsd int64 `json:"held_nano_usd"`
	// The part of the balance that is promotional and pays no web search. It is
	// in the amounts above, never beside them.
	PromoNanoUsd       int64 `json:"promo_nano_usd"`
	CreditExpireMillis int64 `json:"credit_expire_millis"`
	// The settlement time the amounts are exact to, for "As of 14:02".
	UpdateMillis int64 `json:"update_millis"`
	// What a suspension would stop.
	AtRiskEnclaveCount int `json:"at_risk_enclave_count"`
	// Days the network's mail has left, -1 for nothing to say.
	IndexerDaysLeft int64 `json:"indexer_days_left"`
	// The hosted files are deleted then, with 0 days for no warning, and credit
	// added before stops it.
	StorageDeleteMillis int64 `json:"storage_delete_millis"`
	StorageDaysLeft     int64 `json:"storage_days_left"`
	StorageAddCredit    bool  `json:"storage_add_credit"`

	// The month set aside for each enclave, and for the hosted files: what is set
	// aside for keeping deleted data its last days, not what they cost a month,
	// and how much it is to be.
	Reserves             *SidecarComputeReserveRowList `json:"reserves"`
	StorageKeptNanoUsd   int64                         `json:"storage_kept_nano_usd"`
	StorageTargetNanoUsd int64                         `json:"storage_target_nano_usd"`
	StorageByteCount     int64                         `json:"storage_byte_count"`
	StorageFunded        bool                          `json:"storage_funded"`
	// Nothing new can be uploaded until compute is added: it was read, and what is
	// kept isn't paid for. False when the balance could not be read, where
	// StorageFunded is false as well and says nothing.
	StoragePaused bool `json:"storage_paused"`

	// The read of the plan, and the plan in force.
	PlanRead    *SidecarReadState `json:"plan_read"`
	Plan        string            `json:"plan"`
	PlanName    string            `json:"plan_name"`
	PlanCredits int64             `json:"plan_credits"`
	// Who renews it (stripe, app_store, google_play) and when, for a compute plan
	// that is paid.
	PlanMarket      string `json:"plan_market"`
	PlanRenewMillis int64  `json:"plan_renew_millis"`
	// Pay as you go: its state, what it adds at a time, and how much it added of
	// its limit this month.
	PaygoState        string `json:"paygo_state"`
	PaygoBlockNanoUsd int64  `json:"paygo_block_nano_usd"`
	PaygoAddedNanoUsd int64  `json:"paygo_added_nano_usd"`
	PaygoCapNanoUsd   int64  `json:"paygo_cap_nano_usd"`
	// What the payment button opens (SidecarComputePay*). Always one.
	PayAct string `json:"pay_act"`

	// The spend of the window (SidecarComputeWindow*).
	Window            string            `json:"window"`
	SpendRead         *SidecarReadState `json:"spend_read"`
	SpendDayCount     int               `json:"spend_day_count"`
	WindowStartMillis int64             `json:"window_start_millis"`
	WindowEndMillis   int64             `json:"window_end_millis"`
	// The UTC day the totals run from, YYYY-MM-DD, "" before any charge.
	FirstChargeDay       string                        `json:"first_charge_day"`
	SpendNanoUsd         int64                         `json:"spend_nano_usd"`
	SpendRefundedNanoUsd int64                         `json:"spend_refunded_nano_usd"`
	SavedNanoUsd         int64                         `json:"saved_nano_usd"`
	Days                 *SidecarComputeSpendDayList   `json:"days"`
	Services             *SidecarComputeServiceRowList `json:"services"`
	Models               *SidecarComputeSpendRowList   `json:"models"`
	AgentRead            *SidecarReadState             `json:"agent_read"`
	Agents               *SidecarComputeSpendRowList   `json:"agents"`
	// The agents' amounts are of the recent days, also in the other window.
	AgentsRecentOnly bool `json:"agents_recent_only"`

	// The activity: what changed of its rows since the version held.
	ActivityRead *SidecarReadState            `json:"activity_read"`
	ChargeList   *SidecarListWindow           `json:"charge_list"`
	Charges      *SidecarComputeChargeRowList `json:"charge_rows"`

	// The web search terms. TermsVersion is AcceptTerms's, "" with no text.
	TermsRead            *SidecarReadState `json:"terms_read"`
	TermsVersion         string            `json:"terms_version"`
	TermsText            string            `json:"terms_text"`
	TermsMayAccept       bool              `json:"terms_may_accept"`
	TermsAcceptedVersion int64             `json:"terms_accepted_version"`
	TermsAcceptedMillis  int64             `json:"terms_accepted_millis"`
	SearchAccepted       bool              `json:"search_accepted"`
	SearchCurrent        bool              `json:"search_current"`
	// SidecarComputeAction*, and why it failed.
	AcceptState   string `json:"accept_state"`
	AcceptErrorId string `json:"accept_error_id"`

	// Redeem code (SidecarComputeAction*, SidecarComputeRedeem*).
	RedeemState          string `json:"redeem_state"`
	RedeemErrorId        string `json:"redeem_error_id"`
	RedeemedNanoUsd      int64  `json:"redeemed_nano_usd"`
	RedeemedExpireMillis int64  `json:"redeemed_expire_millis"`
}

type SidecarComputeReserveRow struct {
	// SetReserve's
	EnclaveId string `json:"enclave_id"`
	Revision  string `json:"revision"`
	// As this device names it, "" when it can't.
	Name          string `json:"name"`
	EndMillis     int64  `json:"end_millis"`
	AmountNanoUsd int64  `json:"amount_nano_usd"`
	LeftNanoUsd   int64  `json:"left_nano_usd"`
	// As set, and at once as switched.
	Renew bool `json:"renew"`
	// Whether SetReserve can change it here: on ur.io only a device of the
	// member's can.
	CanChange bool `json:"can_change"`
	// The last switch (SidecarComputeAction*), why it failed, and what was
	// missing for the month.
	State       string `json:"state"`
	ErrorId     string `json:"error_id"`
	NeedNanoUsd int64  `json:"need_nano_usd"`
}

type SidecarComputeReserveRowList struct {
	exportedList[*SidecarComputeReserveRow]
}

func NewSidecarComputeReserveRowList() *SidecarComputeReserveRowList {
	return &SidecarComputeReserveRowList{exportedList: *newExportedList[*SidecarComputeReserveRow]()}
}

// A bar of the chart.
type SidecarComputeSpendDay struct {
	// UTC, YYYY-MM-DD
	Day           string `json:"day"`
	AmountNanoUsd int64  `json:"amount_nano_usd"`
}

type SidecarComputeSpendDayList struct {
	exportedList[*SidecarComputeSpendDay]
}

func NewSidecarComputeSpendDayList() *SidecarComputeSpendDayList {
	return &SidecarComputeSpendDayList{exportedList: *newExportedList[*SidecarComputeSpendDay]()}
}

type SidecarComputeServiceRow struct {
	// SidecarComputeService*
	Service         string `json:"service"`
	AmountNanoUsd   int64  `json:"amount_nano_usd"`
	RefundedNanoUsd int64  `json:"refunded_nano_usd"`
	ModelCount      int    `json:"model_count"`
	SearchCount     int64  `json:"search_count"`
}

type SidecarComputeServiceRowList struct {
	exportedList[*SidecarComputeServiceRow]
}

func NewSidecarComputeServiceRowList() *SidecarComputeServiceRowList {
	return &SidecarComputeServiceRowList{exportedList: *newExportedList[*SidecarComputeServiceRow]()}
}

// A model's or an agent's spend.
type SidecarComputeSpendRow struct {
	Key string `json:"key"`
	// As this device names it, "" when it can't.
	Name            string `json:"name"`
	AmountNanoUsd   int64  `json:"amount_nano_usd"`
	RefundedNanoUsd int64  `json:"refunded_nano_usd"`
	// The share of input from a cache in basis points, -1 for nothing to say,
	// and the tokens written to one.
	CachedBasisPoints int64 `json:"cached_basis_points"`
	CacheWriteTokens  int64 `json:"cache_write_tokens"`
}

type SidecarComputeSpendRowList struct {
	exportedList[*SidecarComputeSpendRow]
}

func NewSidecarComputeSpendRowList() *SidecarComputeSpendRowList {
	return &SidecarComputeSpendRowList{exportedList: *newExportedList[*SidecarComputeSpendRow]()}
}

// All that is shown.
func (self *SidecarComputeViewController) GetSnapshot() *SidecarComputeViewSnapshot {
	return self.GetSnapshotSince(0)
}

// What is shown, with ChargeList and Charges as what changed since the snapshot
// with version, the one the app holds.
func (self *SidecarComputeViewController) GetSnapshotSince(version int64) *SidecarComputeViewSnapshot {
	state, nowVersion, held := self.since(version)
	snapshot := state.snapshot(nowVersion)
	var heldWindow *sidecarWindow[SidecarComputeChargeRow]
	if held != nil {
		heldWindow = &held.charges
	}
	snapshot.ChargeList = sidecarListWindowOf(&state.charges, heldWindow, snapshot.Charges.Add)
	return snapshot
}

func (self *sidecarComputeViewState) snapshot(version int64) *SidecarComputeViewSnapshot {
	snapshot := &SidecarComputeViewSnapshot{
		Version: version, Read: self.read.snapshot(), IndexerDaysLeft: -1,
		Reserves: NewSidecarComputeReserveRowList(),
		PlanRead: self.planRead.snapshot(), PayAct: self.payAct(),
		Window: self.window, SpendRead: self.modelRead.snapshot(),
		Days: NewSidecarComputeSpendDayList(), Services: NewSidecarComputeServiceRowList(), Models: NewSidecarComputeSpendRowList(),
		AgentRead: self.agentRead.snapshot(), Agents: NewSidecarComputeSpendRowList(),
		ActivityRead: self.activityRead.snapshot(), Charges: NewSidecarComputeChargeRowList(),
		TermsRead: self.termsRead.snapshot(), AcceptState: self.acceptState, AcceptErrorId: self.acceptErrorId,
		RedeemState: self.redeemState, RedeemErrorId: self.redeemErrorId,
	}
	if account := self.account; account != nil {
		self.addAccount(snapshot, account)
	}
	if catalog := self.catalog; catalog != nil {
		snapshot.addPlan(catalog)
	}
	if spend := self.modelSpend; spend != nil {
		snapshot.addSpend(spend, self.window)
	}
	if spend := self.agentSpend; spend != nil {
		snapshot.Agents.addRows(spend.lines, self.window)
		snapshot.AgentsRecentOnly = self.window == SidecarComputeWindowAll && spend.recentOnly()
	}
	if terms := self.terms; terms != nil {
		if terms.version != 0 {
			snapshot.TermsVersion = strconv.FormatInt(terms.version, 10)
		}
		snapshot.TermsText = terms.text
		snapshot.TermsMayAccept = terms.mayAccept
		snapshot.TermsAcceptedVersion = terms.acceptedVersion
		snapshot.TermsAcceptedMillis = terms.acceptedMillis
		snapshot.SearchAccepted = terms.searchAccepted
		snapshot.SearchCurrent = terms.searchCurrent
	}
	if redemption := self.redemption; redemption != nil {
		snapshot.RedeemedNanoUsd = redemption.creditNanoUsd
		snapshot.RedeemedExpireMillis = redemption.expireMillis
	}
	return snapshot
}

func (self *sidecarComputeViewState) addAccount(snapshot *SidecarComputeViewSnapshot, account *sidecarComputeAccount) {
	snapshot.State = account.state
	snapshot.BalanceNanoUsd = account.balanceNanoUsd
	snapshot.AvailableNanoUsd = account.availableNanoUsd
	snapshot.HeldNanoUsd = account.heldNanoUsd
	snapshot.PromoNanoUsd = min(account.promoNanoUsd, max(account.balanceNanoUsd, 0))
	snapshot.CreditExpireMillis = account.creditExpireMillis
	snapshot.UpdateMillis = account.updateMillis
	snapshot.AtRiskEnclaveCount = account.atRiskEnclaveCount
	snapshot.IndexerDaysLeft = account.indexerDaysLeft
	if self.storageDaysLeft != 0 {
		snapshot.StorageDaysLeft = self.storageDaysLeft
		snapshot.StorageDeleteMillis = account.storageDeleteMillis
		snapshot.StorageAddCredit = account.storageAddCredit
	}
	if storage := account.storage; storage != nil {
		snapshot.StorageKeptNanoUsd = storage.amountNanoUsd
		snapshot.StorageTargetNanoUsd = storage.targetNanoUsd
		snapshot.StorageByteCount = storage.byteCount
		snapshot.StorageFunded = storage.funded
		snapshot.StoragePaused = 0 < storage.byteCount && !storage.funded
	}
	for _, reserve := range account.reserves {
		if !reserve.open {
			continue
		}
		row := &SidecarComputeReserveRow{
			EnclaveId: reserve.enclaveId, Revision: reserve.revision(), Name: reserve.name, EndMillis: reserve.endMillis,
			AmountNanoUsd: reserve.amountNanoUsd, LeftNanoUsd: reserve.leftNanoUsd, Renew: reserve.renew,
			CanChange: !reserve.fixed,
		}
		if self.reserveId == reserve.enclaveId {
			row.State, row.ErrorId, row.NeedNanoUsd = self.reserveState, self.reserveErrorId, self.needNanoUsd
			if self.reserveState == SidecarComputeActionSending {
				row.Renew = self.reserveOn
			}
		}
		snapshot.Reserves.Add(row)
	}
}

func (self *SidecarComputeViewSnapshot) addPlan(catalog *sidecarComputeCatalog) {
	self.Plan = catalog.currentPlan()
	if plan := catalog.plan(self.Plan); plan != nil {
		self.PlanName = plan.name
		self.PlanCredits = plan.computeCredits
	}
	if paid := catalog.paid(); paid != nil {
		self.PlanMarket = sidecarComputeMarketOf(paid.market)
		self.PlanRenewMillis = paid.endMillis
	}
	if paygo := catalog.paygo; paygo != nil {
		self.PaygoState = paygo.state
		self.PaygoBlockNanoUsd = paygo.blockNanoUsd
		self.PaygoAddedNanoUsd = paygo.periodAddedNanoUsd
		self.PaygoCapNanoUsd = paygo.capNanoUsd
	}
}

func (self *SidecarComputeViewSnapshot) addSpend(spend *sidecarComputeSpend, window string) {
	figures := spend.figures(window)
	self.SpendNanoUsd = figures.amountNanoUsd
	self.SpendRefundedNanoUsd = figures.refundedNanoUsd
	self.SpendDayCount = len(spend.days)
	self.WindowStartMillis = spend.windowStartMillis
	self.WindowEndMillis = spend.windowEndMillis
	self.FirstChargeDay = spend.firstChargeDay
	if window == SidecarComputeWindowRecent {
		self.SavedNanoUsd = spend.savedNanoUsd
	}
	for i, amountNanoUsd := range spend.dayAmounts() {
		self.Days.Add(&SidecarComputeSpendDay{Day: spend.days[i], AmountNanoUsd: amountNanoUsd})
	}
	for _, sum := range spend.services(window) {
		self.Services.Add(&SidecarComputeServiceRow{
			Service: sum.service, AmountNanoUsd: sum.figures.amountNanoUsd, RefundedNanoUsd: sum.figures.refundedNanoUsd,
			ModelCount: sum.modelCount, SearchCount: sum.figures.searches,
		})
	}
	self.Models.addRows(spend.linesOf(SidecarComputeServiceInference), window)
	self.Models.nameModels()
}

// Names each model as every screen does. Two that would read the same, one
// model at two sellers, keep the catalog's names, which tell them apart.
func (self *SidecarComputeSpendRowList) nameModels() {
	rows := self.getAll()
	counts := map[string]int{}
	for _, row := range rows {
		counts[sidecarModelNameOf("", sidecarShownText(row.Name))] += 1
	}
	for _, row := range rows {
		if name := sidecarModelNameOf("", sidecarShownText(row.Name)); counts[name] == 1 {
			row.Name = name
		}
	}
}

func (self *SidecarComputeSpendRowList) addRows(lines []sidecarComputeSpendLine, window string) {
	for _, row := range sidecarComputeBreakdown(lines, window) {
		self.Add(&SidecarComputeSpendRow{
			Key: row.key, Name: row.name, AmountNanoUsd: row.figures.amountNanoUsd, RefundedNanoUsd: row.figures.refundedNanoUsd,
			CachedBasisPoints: row.figures.cachedBasisPoints(), CacheWriteTokens: row.figures.cacheWriteTokens,
		})
	}
}
