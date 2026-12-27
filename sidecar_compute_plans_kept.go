//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_kept.go -- what this device keeps of the plan sheets over the
// app's end: what was chosen for an enclave, the suggestion that comes next, and a payment
// on its way (sidecar_kept_purchases.go). A phone closes the sidecar, and the app with it,
// while the browser or a wallet is in front of it, so without this a person would come back
// from paying to a sheet that knows nothing of it, and could pay twice.
//
// Nothing is charged from what comes back. A payment on its way is only waited for, and an
// address or a page is checked again before it shows. One that took money and did not go
// through stays until the person says to pay again. One that waited for a guest's sign-in
// opens once more after it, while the person is still about it, in one window alone. One
// that the sheets went on from is still looked for, for its day. A store's proof is never
// in it: the app has that on its own (ReportPurchase).

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// One thing kept: one of the fields after the head.
type sidecarComputeKept struct {
	keptPurchaseHead
	Payment *sidecarComputeKeptPayment `json:"payment,omitempty"`
	// what the sheets went on from and still look for
	Earlier *sidecarComputeKeptEarlier `json:"earlier,omitempty"`
	// T67's choices, by the kind of enclave
	Drafts     map[string]sidecarComputeLaunchDraft `json:"drafts,omitempty"`
	Suggestion string                               `json:"suggestion,omitempty"`
	// a change of the plan that a store has (sidecar_compute_change.go)
	Change *sidecarComputeKeptChange `json:"change,omitempty"`
}

type sidecarComputeKeptEarlier struct {
	NetworkId  string `json:"network_id"`
	LeftMillis int64  `json:"left_millis"`
	Plan       string `json:"plan"`
	Credits    int64  `json:"credits"`
	Method     string `json:"method"`
	// its checkout page takes money until then, 0 for always
	Page          bool                       `json:"page"`
	ExpiresMillis int64                      `json:"expires_millis"`
	Before        *sidecarComputeKeptAmounts `json:"before"`
}

type sidecarComputeKeptPayment struct {
	NetworkId   string `json:"network_id"`
	StartMillis int64  `json:"start_millis"`
	State       string `json:"state"`
	MoneyMoved  string `json:"money_moved"`
	// why one that took money did not go through
	ErrorId string `json:"error_id"`
	// its page expired at StartMillis
	PageEnded bool   `json:"page_ended"`
	Plan      string `json:"plan"`
	Credits   int64  `json:"credits"`
	Method    string `json:"method"`
	// what the person agreed to, for a payment that waits for a sign-in
	OfferId string `json:"offer_id"`
	// the page, or the invoice as it was shown
	Url           string                 `json:"url"`
	Invoice       *SidecarComputeInvoice `json:"invoice"`
	ExpiresMillis int64                  `json:"expires_millis"`
	// the balance before the credits, nil when it was not read
	Before *sidecarComputeKeptAmounts `json:"before"`
	// the sheet it was made from, and the one to go back to once it is paid
	Sheet       string `json:"sheet"`
	Action      string `json:"action"`
	ReturnSheet string `json:"return_sheet"`
}

type sidecarComputeKeptAmounts struct {
	BalanceNanoUsd     int64 `json:"balance_nano_usd"`
	CreditExpireMillis int64 `json:"credit_expire_millis"`
}

func (self *sidecarComputeAmounts) kept() *sidecarComputeKeptAmounts {
	if self == nil {
		return nil
	}
	return &sidecarComputeKeptAmounts{BalanceNanoUsd: self.balanceNanoUsd, CreditExpireMillis: self.creditExpireMillis}
}

func (self *sidecarComputeKeptAmounts) restored() *sidecarComputeAmounts {
	if self == nil {
		return nil
	}
	return &sidecarComputeAmounts{balanceNanoUsd: self.BalanceNanoUsd, creditExpireMillis: self.CreditExpireMillis}
}

// All that is kept of state, by name.
func (self *SidecarComputePlansViewController) keptOf(state *sidecarComputePlansState) map[string]keptPurchase {
	kept := map[string]keptPurchase{}
	if self.purchases == nil {
		return kept
	}
	if 0 < len(state.launch.drafts) {
		draft := newSidecarKeptPurchase(&sidecarComputeKept{keptPurchaseHead: self.purchases.head(0, 0), Drafts: state.launch.drafts})
		draft.draft = true
		kept[sidecarKeptDraft] = draft
	}
	switch state.suggestion {
	case SidecarComputeSuggestionNone, SidecarComputeSuggestionBurner:
		// where everybody begins
	default:
		suggestion := newSidecarKeptPurchase(&sidecarComputeKept{keptPurchaseHead: self.purchases.head(0, 0), Suggestion: state.suggestion})
		suggestion.draft = true
		kept[sidecarKeptSuggestion] = suggestion
	}
	if change := state.keptChange(); change != nil {
		kept[sidecarKeptChange] = newSidecarKeptPurchase(&sidecarComputeKept{
			keptPurchaseHead: self.purchases.head(change.StoreMillis, self.settings.KeptPaymentAge), Change: change,
		})
	}
	for i := range state.earlier {
		earlier := &state.earlier[i]
		leftMillis := earlier.leftTime.UnixMilli()
		kept[earlier.keptName] = newSidecarKeptPurchase(&sidecarComputeKept{
			keptPurchaseHead: self.purchases.head(leftMillis, self.settings.KeptPaymentAge),
			Earlier: &sidecarComputeKeptEarlier{
				NetworkId: earlier.networkId, LeftMillis: leftMillis, Plan: earlier.plan, Credits: earlier.credits,
				Method: earlier.method, Page: earlier.page, ExpiresMillis: earlier.expiresMillis, Before: earlier.before.kept(),
			},
		})
	}
	if purchase := &state.purchase; purchase.open() || purchase.state == SidecarComputePurchaseSignIn {
		kept[purchase.keptName] = self.keptPayment(state)
	}
	return kept
}

// The payment of state, as it is kept.
func (self *SidecarComputePlansViewController) keptPayment(state *sidecarComputePlansState) keptPurchase {
	purchase := &state.purchase
	age := self.settings.KeptPaymentAge
	switch {
	case purchase.state == SidecarComputePurchaseSignIn:
		age = self.settings.KeptSheetAge
	case purchase.money != SidecarComputeMoneyNo && purchase.state != SidecarComputePurchaseStorePending && purchase.state != SidecarComputePurchaseCrediting:
		// one that took money, or may have, is not forgotten for being old
		age = 0
	}
	startMillis := purchase.startTime.UnixMilli()
	payment := newSidecarKeptPurchase(&sidecarComputeKept{
		keptPurchaseHead: self.purchases.head(startMillis, age),
		Payment: &sidecarComputeKeptPayment{
			NetworkId: purchase.networkId, StartMillis: startMillis, State: purchase.state, MoneyMoved: purchase.money, ErrorId: purchase.errorId,
			PageEnded: purchase.pageEnded,
			Plan:      purchase.plan, Credits: purchase.credits, Method: purchase.method, OfferId: purchase.offerId,
			Url: purchase.url, Invoice: state.invoice.shown(false), ExpiresMillis: state.expiresMillis, Before: state.before.kept(),
			Sheet: state.sheet, Action: state.action, ReturnSheet: state.launch.returnSheet,
		},
	})
	payment.tab = purchase.state == SidecarComputePurchaseSignIn
	return payment
}

// Moves the payment, when it is still the one shown, to where it can take money, once
// this device keeps it: what takes the money opens after this, and not when it is false.
// Then the sheet says why, or shows the payment that another window has under way.
func (self *SidecarComputePlansViewController) openPurchase(purchaseId int64, move func(state *sidecarComputePlansState, purchase *sidecarComputePurchase)) bool {
	next := *self.current()
	if purchaseId == 0 || next.purchase.purchaseId != purchaseId {
		return false
	}
	move(&next, &next.purchase)
	payment := keptPurchase{}
	if self.purchases != nil {
		payment = self.keptPayment(&next)
	}
	held, err := self.purchases.hold(next.purchase.keptName, sidecarKeptComputePayment, payment, func(text string) bool {
		other := &sidecarComputeKept{}
		if json.Unmarshal([]byte(text), other) != nil || other.Payment == nil || other.Payment.State == SidecarComputePurchaseSignIn {
			return false
		}
		_, ok := self.restored(other.Payment)
		return ok
	})
	switch {
	case err != nil:
		self.finishPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, SidecarComputeErrorNotKept)
		return false
	case !held:
		self.change((*sidecarComputePlansState).clearPurchase)
		self.showKept()
		return false
	}
	self.movePurchase(purchaseId, move)
	return true
}

// Has the open sheet tell of the payment that another window has under way.
func (self *SidecarComputePlansViewController) showKept() {
	self.findKept()
	self.change(func(state *sidecarComputePlansState) {
		if state.sheet != SidecarComputeSheetNone && sidecarComputeRoleOf(state.sheet) == "" && state.purchase.state != SidecarComputePurchaseNone {
			state.openPayment()
			if state.purchase.unsettled() {
				state.sheet = state.purchase.sheet()
			}
		}
	})
	self.waitExpire()
	self.waitAgain()
	self.refresh(false)
}

// Takes back what this device keeps for the person and this controller doesn't have. A
// payment beside the one shown stays where it is, and is found before the next one opens.
func (self *SidecarComputePlansViewController) findKept() {
	found, err := self.purchases.found()
	type keptPayment struct {
		name    string
		text    string
		payment *sidecarComputeKeptPayment
	}
	payments := []keptPayment{}
	earlier := []sidecarComputeEarlier{}
	change := (*sidecarComputeKeptChange)(nil)
	drafts, suggestion := map[string]sidecarComputeLaunchDraft(nil), SidecarComputeSuggestionBurner
	for name, text := range found {
		kept := &sidecarComputeKept{}
		if !sidecarKeptIsCompute(name) {
			continue
		}
		if json.Unmarshal([]byte(text), kept) != nil {
			self.purchases.drop(name)
			continue
		}
		switch {
		case name == sidecarKeptDraft:
			drafts = kept.Drafts
			self.purchases.take(name, text)
		case name == sidecarKeptSuggestion:
			suggestion = kept.Suggestion
			self.purchases.take(name, text)
		case name == sidecarKeptChange:
			change = kept.Change
			self.purchases.take(name, text)
		case kept.Payment != nil:
			payments = append(payments, keptPayment{name: name, text: text, payment: kept.Payment})
		case kept.Earlier != nil:
			earlier = append(earlier, kept.Earlier.restored(name))
			self.purchases.take(name, text)
		default:
			self.purchases.drop(name)
		}
	}
	slices.SortFunc(earlier, func(a sidecarComputeEarlier, b sidecarComputeEarlier) int { return a.leftTime.Compare(b.leftTime) })
	self.change(func(state *sidecarComputePlansState) {
		if len(state.launch.drafts) == 0 && 0 < len(drafts) {
			state.launch.drafts = drafts
		}
		if state.suggestion == SidecarComputeSuggestionNone && err == nil {
			switch suggestion {
			case SidecarComputeSuggestionBot, SidecarComputeSuggestionCompute, SidecarComputeSuggestionDone:
				state.suggestion = suggestion
			default:
				state.suggestion = SidecarComputeSuggestionBurner
			}
		}
		if 0 < len(earlier) {
			state.earlier = append(slices.Clone(state.earlier), earlier...)
		}
	})
	self.restoreChange(change)
	// the last one that was begun
	slices.SortFunc(payments, func(a keptPayment, b keptPayment) int {
		return cmp.Compare(b.payment.StartMillis, a.payment.StartMillis)
	})
	for _, kept := range payments {
		restored, ok := self.restored(kept.payment)
		switch {
		case !ok:
			self.purchases.drop(kept.name)
		case self.current().purchase.state == SidecarComputePurchaseNone:
			self.purchases.take(kept.name, kept.text)
			self.restorePayment(kept.name, kept.payment, restored)
		}
	}
}

// Whether what is kept under name is the plan sheets'.
func sidecarKeptIsCompute(name string) bool {
	return name == sidecarKeptDraft || name == sidecarKeptSuggestion || name == sidecarKeptChange || strings.HasPrefix(name, sidecarKeptComputePayment)
}

func (self *sidecarComputeKeptEarlier) restored(name string) sidecarComputeEarlier {
	now := time.Now()
	// a clock set back counts from now
	age := max(0, now.Sub(time.UnixMilli(self.LeftMillis)))
	return sidecarComputeEarlier{
		keptName: name, plan: self.Plan, credits: self.Credits, method: self.Method, networkId: self.NetworkId,
		before: self.Before.restored(), page: self.Page, expiresMillis: self.ExpiresMillis, leftTime: now.Add(-age),
	}
}

// A kept payment as it goes on.
type sidecarComputeRestored struct {
	purchase sidecarComputePurchase
	invoice  *sidecarComputeInvoice
	// it was begun so shortly before that its sheet opens again
	recent bool
}

// What payment goes on as, false for one that says nothing any more.
func (self *SidecarComputePlansViewController) restored(payment *sidecarComputeKeptPayment) (restored sidecarComputeRestored, ok bool) {
	now := time.Now()
	age := now.Sub(time.UnixMilli(payment.StartMillis))
	// a clock set back can't say how long ago it was: it counts from now, which is
	// later, so what is waited for is never waited for less
	ageKnown := 0 <= age
	age = max(age, 0)
	restored.recent = ageKnown && age <= self.settings.KeptSheetAge
	// one that took money, or may have, is not forgotten for being old
	stays := false
	purchase := &restored.purchase
	*purchase = sidecarComputePurchase{
		state: payment.State, money: payment.MoneyMoved, plan: payment.Plan, credits: payment.Credits, method: payment.Method,
		networkId: payment.NetworkId, startTime: now.Add(-age), offerId: payment.OfferId,
	}
	switch payment.State {
	case SidecarComputePurchaseBrowser:
		if !sidecarComputeUrlOpens(payment.Url) {
			return restored, false
		}
		purchase.url = payment.Url
	case SidecarComputePurchaseInvoice:
		if restored.invoice = payment.Invoice.restored(); restored.invoice == nil {
			return restored, false
		}
	case SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting:
	case SidecarComputePurchaseSignIn:
		if !restored.recent || payment.MoneyMoved != SidecarComputeMoneyNo || payment.NetworkId == "" || payment.OfferId == "" ||
			(payment.Plan == "") == (payment.Credits <= 0) {
			return restored, false
		}
	case SidecarComputePurchaseChecking, SidecarComputePurchaseStore, SidecarComputePurchaseFailed:
		stays = true
		switch {
		case payment.MoneyMoved == SidecarComputeMoneyUnknown:
			purchase.state, purchase.errorId = SidecarComputePurchaseFailed, SidecarComputeErrorUnanswered
			if payment.State != SidecarComputePurchaseFailed {
				// the app closed before the answer came, and no one knows how long
				// the store went on: it counts from when it is first found open,
				// which is kept
				purchase.startTime = now
			} else {
				purchase.pageEnded = payment.PageEnded
			}
		case payment.MoneyMoved == SidecarComputeMoneyYes && payment.State == SidecarComputePurchaseFailed:
			purchase.errorId = SidecarComputeErrorPaidNotAccepted
			if payment.ErrorId == SidecarComputeErrorPaidOtherNetwork {
				purchase.errorId = payment.ErrorId
			}
		default:
			return restored, false
		}
	default:
		return restored, false
	}
	return restored, stays || age <= self.settings.KeptPaymentAge
}

func (self *SidecarComputePlansViewController) restorePayment(name string, payment *sidecarComputeKeptPayment, restored sidecarComputeRestored) {
	self.purchaseId += 1
	purchase := restored.purchase
	purchase.keptName, purchase.purchaseId = name, self.purchaseId
	self.change(func(state *sidecarComputePlansState) {
		state.purchase = purchase
		state.invoice = restored.invoice
		state.expiresMillis = payment.ExpiresMillis
		state.before = payment.Before.restored()
		switch payment.Sheet {
		case SidecarComputeSheetPlans, SidecarComputeSheetUpgrade, SidecarComputeSheetCredits:
		default:
			return
		}
		if !restored.recent || state.sheet != SidecarComputeSheetNone || !slices.Contains(sidecarComputeActions, payment.Action) {
			return
		}
		state.sheet, state.action, state.chosen = payment.Sheet, payment.Action, payment.Plan
		if purchase.credits != 0 {
			state.credits, state.method = purchase.credits, purchase.method
		}
		if sidecarComputeRoleOf(payment.ReturnSheet) != "" {
			state.launch.returnSheet = payment.ReturnSheet
		}
	})
}

// The invoice as a snapshot and what is kept have it, nil for none.
func (self *sidecarComputeInvoice) shown(expired bool) *SidecarComputeInvoice {
	if self == nil {
		return nil
	}
	return &SidecarComputeInvoice{
		Credits: self.credits, Asset: self.asset, Network: self.network, NetworkWarning: self.networkWarning,
		Amount: self.amount, Address: self.address, Memo: self.memo, WalletUri: self.walletUri,
		QrText: self.qrText, ExpiresMillis: self.expiresMillis, Expired: expired,
	}
}

// The invoice that was shown, nil when a part that a payment needs is missing.
// What a wallet opens and what the code shows are made again from the address.
func (self *SidecarComputeInvoice) restored() *sidecarComputeInvoice {
	if self == nil || self.Credits <= 0 || self.Network == "" || self.NetworkWarning == "" ||
		self.Amount == "" || self.Address == "" || self.ExpiresMillis <= 0 {
		return nil
	}
	invoice := &sidecarComputeInvoice{
		credits: self.Credits, asset: self.Asset, network: self.Network, networkWarning: self.NetworkWarning,
		amount: self.Amount, address: self.Address, memo: self.Memo, expiresMillis: self.ExpiresMillis,
		qrText: CryptoPaymentQrText(self.Asset, self.WalletUri, self.Address),
	}
	if CheckCryptoPaymentUri(self.Asset, self.WalletUri, self.Address) {
		invoice.walletUri = self.WalletUri
	}
	return invoice
}
