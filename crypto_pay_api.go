//go:build !sidecar_page

package sdk

import (
	"fmt"

	"github.com/urnetwork/connect"
)

// Crypto invoices: Pro and data packs paid in USDC on Solana, Zcash, Monero,
// TAO, Bitcoin, ETH or SOL (connect/api/bringyour.yml, /pay/crypto/*). The
// server builds every quote, address and payment uri; a client shows them and
// polls the invoice's status.
// The pure rules (which methods to offer, uri checks, tickers) are in
// crypto_pay.go, and the invoice state machine every app renders is
// CryptoInvoiceViewController.
//
// Atomic amounts are decimal strings, never numbers: a piconero amount does not
// fit a float, and a rounded amount is a payment the server cannot match. Times
// are RFC 3339 strings, as the server sends them.
//
// The routes that need no sign-in (the asset list, the buy-data invoice, the
// status and the requote) are sent without any credential. The status token is
// the only credential an invoice needs, and a code bought without signing in
// must not arrive carrying the device's network.

// An asset the server takes payment in now, and what it sells. A client never
// offers an asset or an item the list does not name (CryptoAssetSells). The
// server lists only the assets it would quote now: one whose quotes it refuses
// for now (a wallet scanner that lags the network, a Coinbase coin with no
// address yet) is left out of the list and of
// SubscriptionBalanceResult.CryptoAssets, so it is never offered. The route
// lists it in `unavailable_assets` instead, and the balance in
// CryptoUnavailableAssets, which CryptoPaymentTabs shows greyed out. Which list
// a coin is in is what this sdk reads; the server's per-coin `available` and
// `unavailable_reason` say the same, and are not read.
type CryptoPaymentAsset struct {
	// one of the CryptoAsset* values
	Asset string `json:"asset"`
	// the plans the asset sells (PlanYearly, PlanYearlyOnboarding); never
	// PlanMonthly, which is card only
	Plans *StringList `json:"plans,omitempty"`
	// the data packs the asset sells (StripeItemData1Tib, StripeItemData10Tib)
	Items *StringList `json:"items,omitempty"`
	// the confirmations a payment needs before it is credited
	ConfirmationsRequired int `json:"confirmations_required"`
	// how long a quote holds: the window to send the payment in
	QuoteTtlSeconds int `json:"quote_ttl_seconds"`
	// how long past a quote's expiry a payment sent within it may confirm and
	// still be credited at the quoted price: 10800 (3 hours) for Bitcoin,
	// whose payments the server sees only once mined; 0 (left out) for every
	// other coin
	ConfirmationGraceSeconds int `json:"confirmation_grace_seconds,omitempty"`
}

type CryptoPaymentAssetList struct {
	exportedList[*CryptoPaymentAsset]
}

func NewCryptoPaymentAssetList() *CryptoPaymentAssetList {
	return &CryptoPaymentAssetList{
		exportedList: *newExportedList[*CryptoPaymentAsset](),
	}
}

type CryptoPaymentAssetsResult struct {
	// the assets that can be paid with now, in no particular order
	// (PaymentMethods and CryptoPaymentTabs order them)
	Assets *CryptoPaymentAssetList `json:"assets"`
	// the assets that are on but whose quotes the server refuses for now:
	// never offered, and greyed out by CryptoPaymentTabs. Absent from a server
	// before 2026-11-10.
	UnavailableAssets *CryptoPaymentAssetList `json:"unavailable_assets,omitempty"`
}

// The network's latest one-time crypto credit whose grace has not ended
// (SubscriptionBalanceResult.CryptoTerm). A one-time credit never renews, so
// an app shows its renewal notice while TermEndTime <= now < GraceEndTime, and
// never before (CryptoTermNoticeDue).
type CryptoTerm struct {
	// the subscription market of the coin it was paid in (CryptoAssetMarket):
	// "solana", "monero", "zcash", "bittensor", "bitcoin" or "ethereum"
	Market string `json:"market"`
	// the coin it was paid in: one of the CryptoAsset* values. USDC and native
	// SOL share the solana market, and this tells them apart for the whole
	// term. "" from a server before 2026-11-10; name the coin with
	// CryptoPaidAsset(Market, Asset), never by the market.
	Asset string `json:"asset"`
	// when the paid term ends and the grace begins, RFC 3339
	TermEndTime string `json:"term_end_time"`
	// when the grace ends, and Pro with it, RFC 3339
	GraceEndTime string `json:"grace_end_time"`
}

// Starts an invoice for the signed-in network (delivery "account"). Exactly
// one of Plan and ItemId. The price is never a field here: the server quotes
// it from the plan or the pack and the caller's regional tier.
type CreateCryptoPaymentIntentArgs struct {
	// one of the CryptoAsset* values
	Asset string `json:"asset"`
	// PlanYearly, or PlanYearlyOnboarding for the welcome offer. PlanMonthly
	// is card only, and the server refuses it.
	Plan string `json:"plan,omitempty"`
	// StripeItemData1Tib or StripeItemData10Tib
	ItemId string `json:"item_id,omitempty"`
	// the store's storefront country, when the app knows it; else the server
	// resolves the regional tier
	StorefrontCountry string `json:"storefront_country,omitempty"`
	// true only from a UI that shows the buyer the invoice's refund code
	// (RefundCode) and asks them to keep it: the server then makes one, and
	// unlinks the payment from the account it paid for once it is credited and
	// final on its chain, after which only that code claims a refund. Leave it
	// false anywhere the code is not displayed; the payment then stays linked
	// for 30 days, as before refund codes, and support refunds it by its
	// invoice. The sdk never sets it on its own.
	ShowsRefundCode bool `json:"shows_refund_code,omitempty"`
}

// Starts an invoice for a data pack without a sign-in (the ur.io buy-data
// page). With NetworkName the data goes to that network (delivery "network");
// without it the payment buys a balance code (delivery "code"), shown once
// paid and emailed too when Email is set.
type CreateDataCryptoPaymentIntentArgs struct {
	Asset       string `json:"asset"`
	ItemId      string `json:"item_id"`
	NetworkName string `json:"network_name"`
	Email       string `json:"email"`
	// as CreateCryptoPaymentIntentArgs.ShowsRefundCode
	ShowsRefundCode bool `json:"shows_refund_code,omitempty"`
}

// Names an invoice for its status and requote. StatusToken is the invoice's
// bearer secret: it travels in this POST body, never in a url query or a log.
type CryptoPaymentStatusArgs struct {
	IntentId    string `json:"intent_id"`
	StatusToken string `json:"status_token"`
	// sent with a requote by a UI that shows the refund code, and changes
	// nothing: an invoice keeps the choice it was made with
	// (CreateCryptoPaymentIntentArgs.ShowsRefundCode). A status ignores it
	ShowsRefundCode bool `json:"shows_refund_code,omitempty"`
}

type CryptoPaymentError struct {
	// one of the `PurchaseErrorCode*` values, when the refusal has one
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// An invoice's state (POST /pay/crypto/status). Amounts are exact decimal
// strings in the coin, each beside its atomic twin.
type CryptoPaymentStatusResult struct {
	IntentId string `json:"intent_id,omitempty"`
	Asset    string `json:"asset,omitempty"`
	Plan     string `json:"plan,omitempty"`
	ItemId   string `json:"item_id,omitempty"`
	// one of the CryptoPaymentDelivery* values
	Delivery    string `json:"delivery,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
	// one of the CryptoPaymentStatus* values. For CryptoPaymentStatusUnknown
	// (no such invoice, or a wrong token) nothing else is filled in.
	Status string `json:"status"`
	// why the invoice is in review: "underpaid" (short at expiry),
	// "late_underpaid", "orphaned" (a credited payment left the chain) or
	// "voided" (a payment to an invoice an operator closed)
	ReviewReason    string `json:"review_reason,omitempty"`
	Amount          string `json:"amount,omitempty"`
	AmountAtomic    string `json:"amount_atomic,omitempty"`
	Received        string `json:"received,omitempty"`
	ReceivedAtomic  string `json:"received_atomic,omitempty"`
	Remaining       string `json:"remaining,omitempty"`
	RemainingAtomic string `json:"remaining_atomic,omitempty"`
	// the lowest among the payments that make up the amount; 0 in the mempool
	Confirmations         int    `json:"confirmations"`
	ConfirmationsRequired int    `json:"confirmations_required"`
	ExpiresAt             string `json:"expires_at,omitempty"`
	// as CryptoPaymentAsset.ConfirmationGraceSeconds: through this long past
	// ExpiresAt a Bitcoin invoice stays pending, since a payment sent in time
	// may not be mined yet
	ConfirmationGraceSeconds int    `json:"confirmation_grace_seconds,omitempty"`
	CreditedAt               string `json:"credited_at,omitempty"`
	// the code a paid invoice bought, for delivery "code"
	BalanceCode string `json:"balance_code,omitempty"`
	// the invoice's refund code while it is open ("REFUND-XXXX-..."), for an
	// invoice made with ShowsRefundCode; "" once it is credited (the server
	// does not show it then, and once the payment is final keeps only the
	// code's keyed hash) or voided, and for an invoice made without
	RefundCode string `json:"refund_code,omitempty"`
	// PurchaseErrorCodeQuoteExpired while expired, PurchaseErrorCodeUnderpaid
	// while in review for a short payment
	Error *CryptoPaymentError `json:"error,omitempty"`
}

// An invoice (POST /pay/crypto/intent, /pay/data/crypto-intent and
// /pay/crypto/requote), or a refusal in Error.
type CryptoPaymentIntentResult struct {
	IntentId string `json:"intent_id,omitempty"`
	// the invoice's bearer secret for its status and requote: keep it in
	// memory or device storage, never in a url query or a log. An open
	// invoice returned again comes with a new token; every token handed out
	// stays valid.
	StatusToken string `json:"status_token,omitempty"`
	// the invoice's refund code ("REFUND-XXXX-..."), the value its buyer
	// presents to claim a refund once it is paid, which names no account:
	// show it with the invoice and keep it with the receipt, kept like the
	// status token. Only for an invoice made with ShowsRefundCode, and only in
	// the answer that made it and to its status token ("" for any other, and
	// for an open invoice returned again): the payment is unlinked from the
	// account once it is credited and final on its chain, and the server does
	// not show the code again once it is credited
	RefundCode  string `json:"refund_code,omitempty"`
	Asset       string `json:"asset,omitempty"`
	Plan        string `json:"plan,omitempty"`
	ItemId      string `json:"item_id,omitempty"`
	Delivery    string `json:"delivery,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
	// when that name went to another network, for the 90 days after: show
	// name_changed_hands beside it before anything is paid. 0 for any other
	NameChangedMs int64 `json:"name_changed_ms,omitempty"`
	// the regional tier the price came from, and whether the welcome offer
	// was applied
	Tier            string  `json:"tier,omitempty"`
	OfferApplied    bool    `json:"offer_applied,omitempty"`
	PriceUsd        float64 `json:"price_usd,omitempty"`
	RegularPriceUsd float64 `json:"regular_price_usd,omitempty"`
	// the coin's USD rate the amount was quoted at (1 for USDC)
	RateUsd float64 `json:"rate_usd,omitempty"`
	// the invoice's own receive address
	Address string `json:"address,omitempty"`
	// the exact amount to send, rounded up to the coin's quote decimals
	// (CryptoAssetQuoteDecimals); a USDC amount carries its unique 6-decimal
	// suffix, so show and pay every decimal.
	Amount       string `json:"amount,omitempty"`
	AmountAtomic string `json:"amount_atomic,omitempty"`
	// usdc_solana only: the Solana Pay reference, for a transfer sent by hand;
	// "" for every other coin, SOL included (CryptoPaymentShowsMemo)
	Memo string `json:"memo,omitempty"`
	// the payment uri the server built. Show it as a QR code and open it in a
	// wallet only when CheckCryptoPaymentUri passes; never build one. A TAO
	// invoice has none: its QR code is the address alone (CryptoPaymentQrText).
	Uri      string `json:"uri,omitempty"`
	QuotedAt string `json:"quoted_at,omitempty"`
	// the end of the window to send the payment in
	ExpiresAt string `json:"expires_at,omitempty"`
	// as CryptoPaymentAsset.ConfirmationGraceSeconds (Bitcoin's 10800, else 0)
	ConfirmationGraceSeconds int                        `json:"confirmation_grace_seconds,omitempty"`
	ConfirmationsRequired    int                        `json:"confirmations_required,omitempty"`
	Status                   *CryptoPaymentStatusResult `json:"status,omitempty"`
	Error                    *CryptoPaymentError        `json:"error,omitempty"`
}

type CryptoPaymentAssetsCallback connect.ApiCallback[*CryptoPaymentAssetsResult]

type CryptoPaymentIntentCallback connect.ApiCallback[*CryptoPaymentIntentResult]

type CryptoPaymentStatusCallback connect.ApiCallback[*CryptoPaymentStatusResult]

// Reads the assets that can be paid with now, and the ones that are on but
// cannot be quoted now, without a sign-in. The apps read the same two lists
// from SubscriptionBalanceResult.CryptoAssets and CryptoUnavailableAssets.
func (self *Api) GetCryptoPaymentAssets(callback CryptoPaymentAssetsCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/pay/crypto/assets", self.apiUrl),
			"",
			&CryptoPaymentAssetsResult{},
			callback,
		)
	})
}

// Starts an invoice for the signed-in network, or returns the network's open
// invoice for the same asset and item.
func (self *Api) CreateCryptoPaymentIntent(args *CreateCryptoPaymentIntentArgs, callback CryptoPaymentIntentCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/pay/crypto/intent", self.apiUrl),
			args,
			self.GetByJwt(),
			&CryptoPaymentIntentResult{},
			callback,
		)
	})
}

// Starts a data-pack invoice without a sign-in, for a named network or a
// balance code. Each call makes a new invoice: a network's name is no
// credential, so no open invoice is handed out again here.
func (self *Api) CreateDataCryptoPaymentIntent(args *CreateDataCryptoPaymentIntentArgs, callback CryptoPaymentIntentCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/pay/data/crypto-intent", self.apiUrl),
			args,
			"",
			&CryptoPaymentIntentResult{},
			callback,
		)
	})
}

// Reads an invoice's state with its status token.
func (self *Api) GetCryptoPaymentStatus(args *CryptoPaymentStatusArgs, callback CryptoPaymentStatusCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/pay/crypto/status", self.apiUrl),
			args,
			"",
			&CryptoPaymentStatusResult{},
			callback,
		)
	})
}

// Quotes an unpaid invoice again (pending or expired): a new amount and expiry
// for the same address, or a later expiry for USDC.
func (self *Api) RequoteCryptoPayment(args *CryptoPaymentStatusArgs, callback CryptoPaymentIntentCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/pay/crypto/requote", self.apiUrl),
			args,
			"",
			&CryptoPaymentIntentResult{},
			callback,
		)
	})
}
