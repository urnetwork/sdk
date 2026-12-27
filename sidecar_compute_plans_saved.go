//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_saved.go -- what an app keeps of the plan sheets while
// it is closed: what was typed and chosen for an enclave, and a payment on its
// way. A phone closes the sidecar while the browser or a wallet is in front of
// the app, so without this a person would come back from paying to a sheet that
// knows nothing of it.
//
// The app keeps the text on the device, for this member alone, and reads
// nothing in it. A store's proof is never in it: the app has that on its own
// (ReportPurchase). Nothing is charged from what comes back. A payment on its way
// is only waited for, and an address or a page is checked again before it shows.
// One that took money and did not go through stays until the person says to pay
// again.
// One that waited for a guest's sign-in opens once more after it, while the
// person is still about it. One that the sheets went on from is still looked for,
// for its day.

import (
	"encoding/json"
	"slices"
	"time"
)

type sidecarComputeSaved struct {
	// T67's choices, by the kind of enclave
	Drafts  map[string]sidecarComputeLaunchDraft `json:"drafts"`
	Payment *sidecarComputeSavedPayment          `json:"payment"`
	// what the sheets went on from and still look for
	Earlier []*sidecarComputeSavedEarlier `json:"earlier"`
	// a change of the plan that a store has
	Change *sidecarComputeSavedChange `json:"change,omitempty"`
}

type sidecarComputeSavedEarlier struct {
	NetworkId  string `json:"network_id"`
	LeftMillis int64  `json:"left_millis"`
	Plan       string `json:"plan"`
	Credits    int64  `json:"credits"`
	Method     string `json:"method"`
	// its checkout page takes money until then, 0 for always
	Page          bool                        `json:"page"`
	ExpiresMillis int64                       `json:"expires_millis"`
	Before        *sidecarComputeSavedAmounts `json:"before"`
}

type sidecarComputeSavedPayment struct {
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
	Before *sidecarComputeSavedAmounts `json:"before"`
	// the sheet it was made from, and the one to go back to once it is paid
	Sheet       string `json:"sheet"`
	Action      string `json:"action"`
	ReturnSheet string `json:"return_sheet"`
}

type sidecarComputeSavedAmounts struct {
	BalanceNanoUsd     int64 `json:"balance_nano_usd"`
	CreditExpireMillis int64 `json:"credit_expire_millis"`
}

func (self *sidecarComputeAmounts) saved() *sidecarComputeSavedAmounts {
	if self == nil {
		return nil
	}
	return &sidecarComputeSavedAmounts{BalanceNanoUsd: self.balanceNanoUsd, CreditExpireMillis: self.creditExpireMillis}
}

func (self *sidecarComputeSavedAmounts) restored() *sidecarComputeAmounts {
	if self == nil {
		return nil
	}
	return &sidecarComputeAmounts{balanceNanoUsd: self.BalanceNanoUsd, creditExpireMillis: self.CreditExpireMillis}
}

// What the app keeps over a restart, for RestoreState, "" for nothing. Kept at
// each change: the same text comes until something of it moved. From memory, on
// any thread.
func (self *SidecarComputePlansViewController) SavedState() string {
	state := self.current()
	saved := sidecarComputeSaved{Drafts: state.launch.drafts, Payment: state.savedPayment(), Change: state.savedChange()}
	for _, earlier := range state.earlier {
		saved.Earlier = append(saved.Earlier, &sidecarComputeSavedEarlier{
			NetworkId: earlier.networkId, LeftMillis: earlier.leftTime.UnixMilli(), Plan: earlier.plan, Credits: earlier.credits,
			Method: earlier.method, Page: earlier.page, ExpiresMillis: earlier.expiresMillis, Before: earlier.before.saved(),
		})
	}
	if len(saved.Drafts) == 0 && saved.Payment == nil && len(saved.Earlier) == 0 && saved.Change == nil {
		return ""
	}
	encoded, err := json.Marshal(saved)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// Whether a payment was made, may have been, or can still be: the one of the
// sheets, or one they went on from.
func (self *sidecarComputePlansState) keepsPayment() bool {
	return self.purchase.open() || 0 < len(self.earlier) || self.planChange.store.plan != ""
}

func (self *sidecarComputePlansState) savedPayment() *sidecarComputeSavedPayment {
	purchase := &self.purchase
	if !purchase.open() && purchase.state != SidecarComputePurchaseSignIn {
		return nil
	}
	payment := &sidecarComputeSavedPayment{
		NetworkId: purchase.networkId, StartMillis: purchase.startTime.UnixMilli(), State: purchase.state, MoneyMoved: purchase.money, ErrorId: purchase.errorId,
		PageEnded: purchase.pageEnded,
		Plan:      purchase.plan, Credits: purchase.credits, Method: purchase.method, OfferId: purchase.offerId,
		Url: purchase.url, Invoice: self.invoice.shown(false), ExpiresMillis: self.expiresMillis, Before: self.before.saved(),
		Sheet: self.sheet, Action: self.action, ReturnSheet: self.launch.returnSheet,
	}
	return payment
}

// Takes back what SavedState gave for this member, before Start. Anything else
// is ignored.
func (self *SidecarComputePlansViewController) RestoreState(text string) {
	saved := sidecarComputeSaved{}
	if json.Unmarshal([]byte(text), &saved) != nil {
		return
	}
	self.do(func() {
		if 0 < len(saved.Drafts) && len(self.current().launch.drafts) == 0 {
			self.change(func(state *sidecarComputePlansState) {
				state.launch.drafts = saved.Drafts
			})
		}
		if saved.Payment != nil {
			self.restorePayment(saved.Payment)
		}
		self.restoreEarlier(saved.Earlier)
		self.restoreChange(saved.Change)
	})
}

func (self *SidecarComputePlansViewController) restoreEarlier(saved []*sidecarComputeSavedEarlier) {
	if 0 < len(self.current().earlier) {
		return
	}
	now := time.Now()
	restored := []sidecarComputeEarlier{}
	for _, earlier := range saved {
		if earlier == nil {
			continue
		}
		// a clock set back counts from now
		age := max(0, now.Sub(time.UnixMilli(earlier.LeftMillis)))
		restored = append(restored, sidecarComputeEarlier{
			plan: earlier.Plan, credits: earlier.Credits, method: earlier.Method, networkId: earlier.NetworkId,
			before: earlier.Before.restored(), page: earlier.Page, expiresMillis: earlier.ExpiresMillis, leftTime: now.Add(-age),
		})
	}
	if 0 < len(restored) {
		self.change(func(state *sidecarComputePlansState) {
			state.earlier = restored
		})
	}
}

func (self *SidecarComputePlansViewController) restorePayment(payment *sidecarComputeSavedPayment) {
	state := self.current()
	if state.purchase.state != SidecarComputePurchaseNone || state.sheet != SidecarComputeSheetNone {
		return
	}
	now := time.Now()
	age := now.Sub(time.UnixMilli(payment.StartMillis))
	// a clock set back can't say how long ago it was: it counts from now, which is
	// later, so what is waited for is never waited for less
	ageKnown := 0 <= age
	age = max(age, 0)
	// one that took money, or may have, is not forgotten for being old
	kept := false
	purchase := sidecarComputePurchase{
		state: payment.State, money: payment.MoneyMoved, plan: payment.Plan, credits: payment.Credits, method: payment.Method,
		networkId: payment.NetworkId, startTime: now.Add(-age), offerId: payment.OfferId,
	}
	var invoice *sidecarComputeInvoice
	switch payment.State {
	case SidecarComputePurchaseBrowser:
		if !sidecarComputeUrlOpens(payment.Url) {
			return
		}
		purchase.url = payment.Url
	case SidecarComputePurchaseInvoice:
		if invoice = payment.Invoice.restored(); invoice == nil {
			return
		}
	case SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting:
	case SidecarComputePurchaseSignIn:
		if !ageKnown || self.settings.SavedSheetAge < age || payment.MoneyMoved != SidecarComputeMoneyNo || payment.NetworkId == "" || payment.OfferId == "" ||
			(payment.Plan == "") == (payment.Credits <= 0) {
			return
		}
	case SidecarComputePurchaseChecking, SidecarComputePurchaseStore, SidecarComputePurchaseFailed:
		kept = true
		switch {
		case payment.MoneyMoved == SidecarComputeMoneyUnknown:
			purchase.state, purchase.errorId = SidecarComputePurchaseFailed, SidecarComputeErrorUnanswered
			if payment.State != SidecarComputePurchaseFailed {
				// the app closed before the answer came, and no one knows how long
				// the store went on: it counts from when it is first found open,
				// which SavedState keeps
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
			return
		}
	default:
		return
	}
	if !kept && self.settings.SavedPaymentAge < age {
		return
	}
	self.purchaseId += 1
	purchase.purchaseId = self.purchaseId
	self.change(func(state *sidecarComputePlansState) {
		state.purchase = purchase
		state.invoice = invoice
		state.expiresMillis = payment.ExpiresMillis
		state.before = payment.Before.restored()
		switch payment.Sheet {
		case SidecarComputeSheetPlans, SidecarComputeSheetUpgrade, SidecarComputeSheetCredits:
		default:
			return
		}
		if !ageKnown || self.settings.SavedSheetAge < age || !slices.Contains(sidecarComputeActions, payment.Action) {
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

// The invoice as a snapshot and SavedState have it, nil for none.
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
