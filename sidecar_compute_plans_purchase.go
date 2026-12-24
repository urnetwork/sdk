//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_purchase.go -- where a payment of the plan sheets stands
// (DESIGN-UI T63 to T65), what is told of it, and what a store must be asked to
// take the place of.
//
// Three rules hold for every payment:
//   - A payment is never made again by the sdk. After an answer that was lost,
//     what is true is read, and the person decides. One that took money, or may
//     have, stays on the sheets until it is seen to have gone through or the
//     person says to pay again (PayAgain): closing a sheet or the app does not
//     forget it. While no one can tell, that can't be said before a read that
//     answers UnknownPaymentHold later. Neither the sdk nor a store can be asked
//     about one lost payment, so only an answer that the app got itself
//     (cancelled, failed, refused) ends it sooner. One that the sheets went on
//     from is still looked for, for a day: when it is heard of after all, that is
//     said, and not that another one went through.
//   - What is told is whether money moved, first. Once a store charged, there are
//     two answers: it is on, or it is paid and being added. A read that fails
//     afterwards changes neither.
//   - A failure says which it was, so the next press can work.
//   - While its page or its invoice is open, a payment is all the sheet tells of:
//     the service may not have heard yet of one that was just made. Another choice
//     is a press of its own (ChooseAnother), which reads first and then says that
//     a page that was left still takes money.

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Where a payment stands (SidecarComputePurchase.State). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarComputePurchaseNone = ""
	// the price is read once more, and the checkout asked for. Nothing opened
	SidecarComputePurchaseChecking = "checking"
	// the store's own sheet has it
	SidecarComputePurchaseStore = "store"
	// a guest adds a way to sign in first, and the payment goes on after it
	SidecarComputePurchaseSignIn = "sign_in"
	// the checkout page is open in the browser
	SidecarComputePurchaseBrowser = "browser"
	// a coin's invoice is shown and waits for its payment
	SidecarComputePurchaseInvoice = "invoice"
	// the store has not finished it, as with a purchase someone must approve
	SidecarComputePurchaseStorePending = "store_pending"
	// paid, and being added
	SidecarComputePurchaseCrediting = "crediting"
	// the plan is on, or the credits are there
	SidecarComputePurchaseDone = "done"
	// the person closed the store's sheet or came back without paying
	SidecarComputePurchaseNotPaid = "not_paid"
	// it did not go through: ErrorId says why
	SidecarComputePurchaseFailed = "failed"
)

// Whether the payment took money (SidecarComputePurchase.MoneyMoved).
const (
	SidecarComputeMoneyNo      = "no"
	SidecarComputeMoneyYes     = "yes"
	SidecarComputeMoneyUnknown = "unknown"
)

// Why a payment, a request or a launch did not go through (ErrorId). An app has
// one line of words for each, and SidecarComputeErrorFailed's for one it does
// not know.
const (
	SidecarComputeErrorNone = ""
	// the price, the plan or the period is not what was shown. The sheet has the
	// new one, and the next press takes it
	SidecarComputeErrorOfferChanged = "offer_changed"
	SidecarComputeErrorOffline      = "offline"
	// the service answered with nothing usable
	SidecarComputeErrorFailed = "failed"
	SidecarComputeErrorBusy   = "rate_limited"
	// the answer to a change that may have charged was lost. The plan shown is
	// the one read after it
	SidecarComputeErrorUnanswered = "unanswered"

	SidecarComputeErrorMayNotBuy   = "may_not_buy"
	SidecarComputeErrorSalesClosed = "sales_closed"
	SidecarComputeErrorOtherStore  = "other_store"
	SidecarComputeErrorCurrentPlan = "current_plan"
	// the network may hold no more credits, or buy no more today
	SidecarComputeErrorBalanceCap = "balance_cap"
	SidecarComputeErrorDailyLimit = "daily_limit"
	// a guest network, which nothing can sign back in to. It is asked to
	// (SidecarComputePurchaseSignIn), so this is for a request alone
	SidecarComputeErrorGuest = "guest_sign_in_required"
	// whether the network is a guest's could not be read
	SidecarComputeErrorGuestUnknown = "guest_unknown"

	// no browser opened. The page's address is there to copy
	SidecarComputeErrorNoBrowser = "no_browser"

	// the store did not answer, or refused to open the purchase
	SidecarComputeErrorStore = "store_failed"
	// the store has no such plan for this account
	SidecarComputeErrorStoreMissing = "store_missing"
	// the store is still finishing an earlier purchase
	SidecarComputeErrorStorePending = "store_purchase_pending"
	// the store's account pays for another network's plan
	SidecarComputeErrorStoreOtherNetwork = "store_other_network"
	// the plan in force was bought with another account of the store
	SidecarComputeErrorStoreOtherAccount = "store_other_account"
	// the store's account pays for two plans of this network, and one must end
	// in the store first
	SidecarComputeErrorStoreTwoPlans = "store_two_plans"

	// after a charge: the purchase belongs to another network, which gets it
	SidecarComputeErrorPaidOtherNetwork = "paid_other_network"
	// after a charge: the store's proof was not accepted. Support can look it up
	SidecarComputeErrorPaidNotAccepted = "paid_not_accepted"

	// T67: the enclave's terms are not the ones chosen
	SidecarComputeErrorTermsChanged = "terms_changed"
)

// A refusal's code as the sdk or the server names it, as the id an app has
// words for.
func sidecarComputeErrorIdOf(code string) string {
	switch code {
	case "manage_in_store", "store_tier":
		// a daemon or a service of before the rule that a payment is taken here
		return SidecarComputeErrorOtherStore
	case "monthly_on":
		return SidecarComputeErrorCurrentPlan
	case "may_not_buy", "role_required", "credential_refused":
		return SidecarComputeErrorMayNotBuy
	case SidecarComputeErrorSalesClosed, SidecarComputeErrorBalanceCap, SidecarComputeErrorDailyLimit,
		SidecarComputeErrorBusy, SidecarComputeErrorGuest:
		return code
	}
	return SidecarComputeErrorFailed
}

// Why a source of the plan sheets could not do what was asked. A source
// returns it for what a sheet tells apart; any other error is a failure whose
// request may have arrived.
type sidecarComputeActError struct {
	// a SidecarComputeError* value
	id string
	// the request was refused, or never left, so nothing was done
	refused bool
	// past a limit (SidecarComputeErrorBalanceCap, SidecarComputeErrorDailyLimit):
	// the most that can be bought now, or how long until something can. 0 when
	// it was not said
	maxNanoUsd  int64
	retryMillis int64
}

// The most dollars that can be bought now after err refused an amount past a
// limit, and how long until something can; 0 for either that was not said.
func sidecarComputeLimitOf(err error) (credits int64, retryMillis int64) {
	var actError *sidecarComputeActError
	if !errors.As(err, &actError) {
		return 0, 0
	}
	switch actError.id {
	case SidecarComputeErrorBalanceCap, SidecarComputeErrorDailyLimit:
		return max(actError.maxNanoUsd, 0) / sidecarComputeNanoUsd, max(actError.retryMillis, 0)
	}
	return 0, 0
}

func (self *sidecarComputeActError) Error() string {
	return "compute: " + self.id
}

// What an error of a source tells: its id, and whether nothing was done.
func sidecarComputeActErrorOf(err error) (id string, refused bool) {
	var actError *sidecarComputeActError
	if errors.As(err, &actError) {
		return actError.id, actError.refused
	}
	var readError *sidecarReadError
	if errors.As(err, &readError) {
		switch {
		case readError.offline:
			return SidecarComputeErrorOffline, false
		case readError.id != "":
			return readError.id, false
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return SidecarComputeErrorOffline, false
	}
	return SidecarComputeErrorFailed, false
}

// A payment as the sheet tells it. Compared by value.
type sidecarComputePurchase struct {
	// which one it is: 0 for none, a later one for each press
	purchaseId int64
	state      string
	money      string
	errorId    string
	// the plan bought, or the credits and how they are paid
	plan    string
	credits int64
	method  string
	// the offer the person saw and agreed to
	offerId string
	// the checkout page while the browser has it, to copy when none opened
	url string
	// after a refusal past a limit: the most dollars that work now, or when
	// something works again
	limitCredits int64
	limitMillis  int64
	// the network it is for
	networkId string
	// when the person began it, or when its answer was lost: until then the store
	// or the bank could still have been asked for it. For one that an app closed
	// on, when the app first found it open again
	startTime time.Time
	// no one can tell of it still, long enough after, and it may be paid again
	released bool
	// its checkout page expired before it was seen to be paid, and startTime is
	// when: it can't be paid later, only be heard of later
	pageEnded bool
	// it went through, and a checkout page of another payment may still be open
	pageOpen bool
}

// Whether something is on its way that a second press must not repeat.
func (self *sidecarComputePurchase) running() bool {
	switch self.state {
	case SidecarComputePurchaseChecking, SidecarComputePurchaseStore:
		return true
	}
	return false
}

// Whether the sheet must stay until it is known how the store answered.
func (self *sidecarComputePurchase) holdsSheet() bool {
	return self.running()
}

// Whether it was made, may have been, or can still be, and has not gone through.
func (self *sidecarComputePurchase) open() bool {
	return self.state != SidecarComputePurchaseDone && (self.waits() || self.money == SidecarComputeMoneyUnknown)
}

// The sheet that sells what it is for.
func (self *sidecarComputePurchase) sheet() string {
	if self.credits != 0 {
		return SidecarComputeSheetCredits
	}
	return SidecarComputeSheetPlans
}

// Whether the money is known to have moved, after which nothing may say the
// payment failed.
func (self *sidecarComputePurchase) paid() bool {
	return self.money == SidecarComputeMoneyYes
}

// Whether it took money, once the plan is on or the credits are there: what was
// known of it before. That they are there says nothing of this payment, since
// another member may have bought them.
func (self *sidecarComputePurchase) moneyOnceShown() string {
	if self.paid() {
		return SidecarComputeMoneyYes
	}
	return SidecarComputeMoneyUnknown
}

// Whether money moved, or may have, for a payment that did not go through: it
// can be checked, and nothing is sold in its place until PayAgain.
func (self *sidecarComputePurchase) unsettled() bool {
	return self.state == SidecarComputePurchaseFailed && self.money != SidecarComputeMoneyNo
}

// Whether the sheet can tell of an earlier payment in the place of this one:
// nothing of it is on its way but a page or an invoice, which may never be paid.
func (self *sidecarComputePurchase) givesWay() bool {
	switch self.state {
	case SidecarComputePurchaseBrowser, SidecarComputePurchaseInvoice:
		return true
	case SidecarComputePurchaseChecking, SidecarComputePurchaseStore, SidecarComputePurchaseSignIn:
		return false
	}
	return !self.waits()
}

// Whether the person can say to pay again: at once for one that is known to have
// taken money, and once it is released for one that no one can tell of.
func (self *sidecarComputePurchase) canPayAgain() bool {
	return self.unsettled() && (self.paid() || self.released)
}

// A payment that the sheets went on from and that may still be heard of: one that
// was said to be not paid, one the person paid again, and one whose page or
// invoice was left for another choice (ChooseAnother). Never changed once set.
type sidecarComputeEarlier struct {
	plan      string
	credits   int64
	method    string
	networkId string
	// the balance before its credits, nil when it was not read
	before *sidecarComputeAmounts
	// it has a checkout page, which takes money until then, 0 for always
	page          bool
	expiresMillis int64
	// when the sheets went on from it
	leftTime time.Time
}

// Whether its checkout page can still be paid.
func (self *sidecarComputeEarlier) pageOpen(now time.Time) bool {
	return self.page && (self.expiresMillis <= 0 || now.UnixMilli() < self.expiresMillis)
}

// Whether the payment is still looked for: it was made, or may have been, or its
// page or its invoice is open. No one can tell a page that was just paid from one
// that was not until the service says so. An invoice that ran out is not looked
// for on the sheet, which has a new one to offer.
func (self *sidecarComputePlansState) looksForPayment() bool {
	if self.purchase.state == SidecarComputePurchaseInvoice {
		return !self.expired
	}
	return self.purchase.waits()
}

// Whether its page or its invoice can be left for another choice (ChooseAnother).
// Whether one that ran out was paid is read first.
func (self *sidecarComputePlansState) canChooseAnother() bool {
	switch self.purchase.state {
	case SidecarComputePurchaseBrowser, SidecarComputePurchaseInvoice:
		return !self.expired
	}
	return false
}

// Goes on to the choices from a page or an invoice that may still be paid. Called
// in a change.
func (self *sidecarComputePlansState) chooseAnother() {
	sheet := self.purchase.sheet()
	self.leavePurchase()
	self.sheet = sheet
	self.findLeftPage()
}

// Finds whether a page that was left can still be paid, for the sheet that opens
// or was read. Called in a change.
func (self *sidecarComputePlansState) findLeftPage() {
	now := time.Now()
	self.pageLeft = slices.ContainsFunc(self.earlier, func(earlier sidecarComputeEarlier) bool { return earlier.pageOpen(now) })
}

// Whether the open sheet sells plans or credits.
func (self *sidecarComputePlansState) sells() bool {
	switch self.sheet {
	case SidecarComputeSheetPlans, SidecarComputeSheetUpgrade, SidecarComputeSheetCredits:
		return true
	}
	return false
}

// Whether the open sheet tells of the payment and of nothing to choose or buy
// beside it: while it is looked for, and once it went through. Somebody who has
// just paid is not asked to choose again.
func (self *sidecarComputePlansState) paymentOnly() bool {
	return self.sells() && (self.looksForPayment() || self.purchase.state == SidecarComputePurchaseDone)
}

// Whether the plan, the amount and the method stay as they are for now.
func (self *sidecarComputePlansState) choiceHeld() bool {
	return self.purchase.running() || self.looksForPayment() || self.paymentOnly()
}

// Has the sheet that opens tell of the payment that is still looked for, as the
// person chose it, whatever opened the sheet. Whether there is one. Called in a
// change.
func (self *sidecarComputePlansState) openPayment() bool {
	if self.purchase.state == SidecarComputePurchaseInvoice && self.expired {
		self.leavePurchase()
	}
	self.findLeftPage()
	if !self.looksForPayment() {
		return false
	}
	purchase := &self.purchase
	self.sheet = purchase.sheet()
	if purchase.credits != 0 {
		if purchase.method != "" {
			self.method = purchase.method
		}
		self.setCredits(purchase.credits)
	}
	self.chosen = purchase.plan
	// it isn't what a refusal asked for, so closing it silences no later one
	self.prompted = false
	self.raiseCap = false
	self.storage = nil
	return true
}

// Keeps looking for the payment, when anything can still be heard of it.
func (self *sidecarComputePlansState) keepEarlier() {
	purchase := &self.purchase
	if !purchase.waits() {
		return
	}
	earlier := sidecarComputeEarlier{
		plan: purchase.plan, credits: purchase.credits, method: purchase.method, networkId: purchase.networkId,
		before: self.before, page: purchase.state == SidecarComputePurchaseBrowser, expiresMillis: self.expiresMillis, leftTime: time.Now(),
	}
	self.earlier = append(slices.Clone(self.earlier), earlier)
}

// Whether what was read shows that the plan is on or that the credits came.
func (self *sidecarComputePlansState) shows(plan string, credits int64, before *sidecarComputeAmounts, amounts *sidecarComputeAmounts) bool {
	paid := self.catalog.paid()
	return plan != "" && paid != nil && paid.tier == plan || credits != 0 && amounts.credited(before, credits)
}

// The earlier payment that what was read shows to have gone through, nil for
// none: of several for credits, the one nearest to what the balance rose by.
func (self *sidecarComputePlansState) earlierShown(amounts *sidecarComputeAmounts) *sidecarComputeEarlier {
	var shown *sidecarComputeEarlier
	for i := range self.earlier {
		earlier := &self.earlier[i]
		switch {
		case !self.shows(earlier.plan, earlier.credits, earlier.before, amounts):
		case earlier.plan != "":
			return earlier
		case shown == nil || amounts.off(earlier.before, earlier.credits) < amounts.off(shown.before, shown.credits):
			shown = earlier
		}
	}
	return shown
}

// A subscription the store's account holds, as the app read it from the store.
// Its token stays with the app.
type sidecarComputeStoreOwned struct {
	productId string
	// the network it was bought for, "" when the store does not say
	accountId string
	pending   bool
}

// The product of UR Pro in the stores.
const sidecarComputeStoreProProductId = "supporter"

// How a store charges for a plan that takes another's place
// (SidecarComputeHandoff.ReplaceMode).
const (
	SidecarComputeReplaceNone = ""
	// a compute plan's: the difference for what is left of the month
	SidecarComputeReplaceProrated = "prorated"
	// UR Pro's: the compute plan's whole price, from now
	SidecarComputeReplaceFullPrice = "full_price"
)

// Which subscription of the store's account the new one takes the place of, ""
// for none, or why it can't be told. One of another network's is never touched.
// expectsPro is whether the server says Pro renews in this store. A plan that
// another store bills has nothing here to take the place of.
func (self *sidecarComputeCatalog) replacement(build sidecarComputeBuild, owned []sidecarComputeStoreOwned, expectsPro bool) (productId string, mode string, errorId string) {
	if self.networkId == "" {
		return "", "", SidecarComputeErrorFailed
	}
	group := []sidecarComputeStoreOwned{}
	others := 0
	for _, subscription := range owned {
		// a compute plan this version does not know is still one that is paid for
		if !strings.HasPrefix(subscription.productId, "compute.") && subscription.productId != sidecarComputeStoreProProductId {
			continue
		}
		if subscription.pending {
			return "", "", SidecarComputeErrorStorePending
		}
		if subscription.accountId != self.networkId {
			others += 1
			continue
		}
		group = append(group, subscription)
	}
	paid := self.paidHere(build)
	switch {
	case 0 < others:
		return "", "", SidecarComputeErrorStoreOtherNetwork
	case 1 < len(group):
		return "", "", SidecarComputeErrorStoreTwoPlans
	case len(group) == 0 && (paid != nil || expectsPro):
		return "", "", SidecarComputeErrorStoreOtherAccount
	case len(group) == 0:
		return "", "", SidecarComputeErrorNone
	}
	old := group[0]
	if other := self.other; paid == nil && other != nil && build.sells(other.market) && old.productId == "compute."+other.tier+".monthly" {
		// the plan this store still has beside the one in force, whose paid days
		// that one was given already: the new one's whole price, from now
		return old.productId, SidecarComputeReplaceFullPrice, SidecarComputeErrorNone
	}
	if paid == nil {
		if old.productId != sidecarComputeStoreProProductId {
			// the store has a compute plan the server does not know of yet: its
			// proof is on its way, and a second one would be paid twice
			return "", "", SidecarComputeErrorStorePending
		}
		return old.productId, SidecarComputeReplaceFullPrice, SidecarComputeErrorNone
	}
	if old.productId != "compute."+paid.tier+".monthly" {
		return "", "", SidecarComputeErrorStoreOtherAccount
	}
	return old.productId, SidecarComputeReplaceProrated, SidecarComputeErrorNone
}

// A coin's invoice as it is shown. It has no token of the payment's status: a
// device is not given one (QD-1957).
type sidecarComputeInvoice struct {
	credits        int64
	asset          string
	network        string
	networkWarning string
	amount         string
	address        string
	memo           string
	// what a wallet opens and what the code shows, each "" when the sdk's check
	// does not pass
	walletUri     string
	qrText        string
	expiresMillis int64
}

// The invoice when every part of it that a payment needs is there and it is for
// what was asked; quantity is in the catalog's steps.
func sidecarComputeInvoiceOf(invoice sidecarComputeInvoiceAnswer, credits int64, method string, stepNanoUsd int64) *sidecarComputeInvoice {
	if stepNanoUsd <= 0 || invoice.intentId == "" || invoice.asset != method || invoice.network == "" || invoice.networkWarning == "" ||
		invoice.amount == "" || invoice.address == "" || invoice.expiresMillis <= 0 ||
		invoice.quantity != sidecarComputeCreditsNanoUsd(credits)/stepNanoUsd {
		return nil
	}
	shown := &sidecarComputeInvoice{
		credits: credits, asset: invoice.asset, network: invoice.network, networkWarning: invoice.networkWarning,
		amount: invoice.amount, address: invoice.address, memo: invoice.memo, expiresMillis: invoice.expiresMillis,
		qrText: CryptoPaymentQrText(invoice.asset, invoice.uri, invoice.address),
	}
	if CheckCryptoPaymentUri(invoice.asset, invoice.uri, invoice.address) {
		shown.walletUri = invoice.uri
	}
	return shown
}

// Whether a checkout page may be handed to the browser: https with a host. The
// core has checked the host against the ones it knows.
func sidecarComputeUrlOpens(text string) bool {
	page, err := url.Parse(text)
	return err == nil && page.Scheme == "https" && page.Hostname() != ""
}

// An invoice as the service answered it.
type sidecarComputeInvoiceAnswer struct {
	intentId       string
	asset          string
	quantity       int64
	network        string
	networkWarning string
	amount         string
	address        string
	memo           string
	uri            string
	expiresMillis  int64
}

// The balance as the plan sheets read it: to know whether a month can be set
// aside, and whether credits came.
type sidecarComputeAmounts struct {
	availableNanoUsd int64
	balanceNanoUsd   int64
	// a year after the last credits were added, 0 when the rule is not in force
	creditExpireMillis int64
	reserves           []sidecarComputeReserve
}

// Whether credits were added between before and this. Work goes on meanwhile and
// takes from the balance, so a rise smaller than what was bought proves nothing
// by itself, while the credits' one expiry moves only when some are added. Who
// bought them it can't tell, nor how many: another member may have.
func (self *sidecarComputeAmounts) credited(before *sidecarComputeAmounts, credits int64) bool {
	if self == nil || before == nil {
		return false
	}
	if before.creditExpireMillis < self.creditExpireMillis {
		return true
	}
	return sidecarComputeCreditsNanoUsd(credits) <= self.balanceNanoUsd-before.balanceNanoUsd
}

// How far what the balance rose by since before is from the credits, in nano
// dollars: work goes on meanwhile and takes from it.
func (self *sidecarComputeAmounts) off(before *sidecarComputeAmounts, credits int64) int64 {
	off := self.balanceNanoUsd - before.balanceNanoUsd - sidecarComputeCreditsNanoUsd(credits)
	return max(off, -off)
}

// The first suggestions (DESIGN-UI T68), in order. Neither of the first two
// names a price or a plan.
const (
	SidecarComputeSuggestionNone    = ""
	SidecarComputeSuggestionBurner  = "burner"
	SidecarComputeSuggestionBot     = "bot"
	SidecarComputeSuggestionCompute = "compute"
	SidecarComputeSuggestionDone    = "done"
)

// What is suggested after stage: using either of the first two, or dismissing
// both, leads to the third, and the third ends it.
func sidecarComputeSuggestionAfter(stage string, used bool) string {
	switch {
	case stage == SidecarComputeSuggestionBurner && !used:
		return SidecarComputeSuggestionBot
	case stage == SidecarComputeSuggestionBurner, stage == SidecarComputeSuggestionBot:
		return SidecarComputeSuggestionCompute
	}
	return SidecarComputeSuggestionDone
}
