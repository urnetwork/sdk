package sdk

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// The invoice state machine on a fake clock and a fake api, driven step by
// step: no loop, no sleeps, no network. js/test/crypto_invoice.test.ts runs
// the same cases against the TypeScript twin.

const (
	cryptoInvoiceTestNetworkId      = "00000000-0000-0000-0000-00000000c0f1"
	cryptoInvoiceTestOtherNetworkId = "00000000-0000-0000-0000-00000000c0f2"
	cryptoInvoiceTestQuoteTtl       = 30 * time.Minute
)

func cryptoInvoiceTestTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// The server's xmr yearly invoice, quoted at now.
func cryptoInvoiceTestIntent(now time.Time) *CryptoPaymentIntentResult {
	expiresAt := now.Add(cryptoInvoiceTestQuoteTtl)
	return &CryptoPaymentIntentResult{
		IntentId:              cryptoPayTestIntentId,
		StatusToken:           cryptoPayTestStatusToken,
		Asset:                 CryptoAssetXmr,
		Plan:                  PlanYearly,
		Delivery:              CryptoPaymentDeliveryAccount,
		Tier:                  "standard",
		PriceUsd:              40,
		RegularPriceUsd:       40,
		RateUsd:               555.36,
		Address:               cryptoPayTestXmrAddress,
		Amount:                "0.072387",
		AmountAtomic:          "72387000000",
		Uri:                   cryptoPayTestXmrUri,
		QuotedAt:              cryptoInvoiceTestTime(now),
		ExpiresAt:             cryptoInvoiceTestTime(expiresAt),
		ConfirmationsRequired: 1,
		Status:                cryptoInvoiceTestStatus(CryptoPaymentStatusPending, expiresAt),
	}
}

// The status of the invoice above.
func cryptoInvoiceTestStatus(status string, expiresAt time.Time) *CryptoPaymentStatusResult {
	result := &CryptoPaymentStatusResult{
		IntentId:              cryptoPayTestIntentId,
		Asset:                 CryptoAssetXmr,
		Plan:                  PlanYearly,
		Delivery:              CryptoPaymentDeliveryAccount,
		Status:                status,
		Amount:                "0.072387",
		AmountAtomic:          "72387000000",
		Received:              "0",
		ReceivedAtomic:        "0",
		Remaining:             "0.072387",
		RemainingAtomic:       "72387000000",
		ConfirmationsRequired: 1,
		ExpiresAt:             cryptoInvoiceTestTime(expiresAt),
	}
	switch status {
	case CryptoPaymentStatusSeen:
		result.Received, result.ReceivedAtomic = "0.05", "50000000000"
		result.Remaining, result.RemainingAtomic = "0.022387", "22387000000"
	case CryptoPaymentStatusConfirming, CryptoPaymentStatusPaid:
		result.Received, result.ReceivedAtomic = "0.072387", "72387000000"
		result.Remaining, result.RemainingAtomic = "0", "0"
		if status == CryptoPaymentStatusPaid {
			result.Confirmations = 1
			result.CreditedAt = cryptoInvoiceTestTime(expiresAt.Add(-cryptoInvoiceTestQuoteTtl / 2))
		}
	case CryptoPaymentStatusReview:
		result.ReviewReason = "underpaid"
		result.Received, result.ReceivedAtomic = "0.05", "50000000000"
		result.Remaining, result.RemainingAtomic = "0.022387", "22387000000"
		result.Error = &CryptoPaymentError{Code: PurchaseErrorCodeUnderpaid, Message: "Underpaid."}
	case CryptoPaymentStatusExpired:
		result.Error = &CryptoPaymentError{Code: PurchaseErrorCodeQuoteExpired, Message: "The quote expired."}
	case CryptoPaymentStatusUnknown:
		return &CryptoPaymentStatusResult{Status: CryptoPaymentStatusUnknown}
	}
	return result
}

const (
	cryptoInvoiceTestBalanceCode = "SYNTHETICBALANCECODE0000000"
	// the sdk's fixture key, never the merchant
	cryptoInvoiceTestUsdcAddress = "4wsaez5pzZPytskrQgV4TEc7mBqhT4WStJXfvMKRc2tQ"
	cryptoInvoiceTestUsdcMemo    = "7cVfgArCheMR6Cs4t6vz5rfnqd56vZq4ndaBrY5xkxXy"
)

// A 1 TiB data pack bought with USDC for a balance code, quoted at now. USDC
// reports only pending, paid and expired, so its status never says that money
// is on its way.
func cryptoInvoiceTestCodeIntent(intentId string, statusToken string, now time.Time) *CryptoPaymentIntentResult {
	expiresAt := now.Add(cryptoInvoiceTestQuoteTtl)
	return &CryptoPaymentIntentResult{
		IntentId:        intentId,
		StatusToken:     statusToken,
		Asset:           CryptoAssetUsdcSolana,
		ItemId:          StripeItemData1Tib,
		Delivery:        CryptoPaymentDeliveryCode,
		PriceUsd:        40,
		RegularPriceUsd: 40,
		RateUsd:         1,
		Address:         cryptoInvoiceTestUsdcAddress,
		Amount:          "40.001234",
		AmountAtomic:    "40001234",
		Memo:            cryptoInvoiceTestUsdcMemo,
		Uri: "solana:" + cryptoInvoiceTestUsdcAddress + "?amount=40.001234&spl-token=EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v" +
			"&reference=" + cryptoInvoiceTestUsdcMemo + "&label=URnetwork&message=URnetwork%201%20TiB%20data",
		QuotedAt:              cryptoInvoiceTestTime(now),
		ExpiresAt:             cryptoInvoiceTestTime(expiresAt),
		ConfirmationsRequired: 1,
		Status:                cryptoInvoiceTestCodeStatus(intentId, CryptoPaymentStatusPending, expiresAt),
	}
}

// A 1 TiB data pack for the network "alice", bought without a sign-in and
// paid in Monero, quoted at now.
func cryptoInvoiceTestNetworkIntent(intentId string, statusToken string, now time.Time) *CryptoPaymentIntentResult {
	intent := cryptoInvoiceTestIntent(now)
	intent.IntentId, intent.StatusToken = intentId, statusToken
	intent.Plan, intent.ItemId = "", StripeItemData1Tib
	intent.Delivery, intent.NetworkName = CryptoPaymentDeliveryNetwork, "alice"
	intent.Status = cryptoInvoiceTestNetworkStatus(intentId, CryptoPaymentStatusPending, now.Add(cryptoInvoiceTestQuoteTtl))
	return intent
}

// The status of a network invoice above.
func cryptoInvoiceTestNetworkStatus(intentId string, status string, expiresAt time.Time) *CryptoPaymentStatusResult {
	result := cryptoInvoiceTestStatus(status, expiresAt)
	if status == CryptoPaymentStatusUnknown {
		return result
	}
	result.IntentId = intentId
	result.Plan, result.ItemId = "", StripeItemData1Tib
	result.Delivery, result.NetworkName = CryptoPaymentDeliveryNetwork, "alice"
	return result
}

// The status of a balance-code invoice above.
func cryptoInvoiceTestCodeStatus(intentId string, status string, expiresAt time.Time) *CryptoPaymentStatusResult {
	if status == CryptoPaymentStatusUnknown {
		return &CryptoPaymentStatusResult{Status: CryptoPaymentStatusUnknown}
	}
	result := &CryptoPaymentStatusResult{
		IntentId:              intentId,
		Asset:                 CryptoAssetUsdcSolana,
		ItemId:                StripeItemData1Tib,
		Delivery:              CryptoPaymentDeliveryCode,
		Status:                status,
		Amount:                "40.001234",
		AmountAtomic:          "40001234",
		Received:              "0",
		ReceivedAtomic:        "0",
		Remaining:             "40.001234",
		RemainingAtomic:       "40001234",
		ConfirmationsRequired: 1,
		ExpiresAt:             cryptoInvoiceTestTime(expiresAt),
	}
	switch status {
	case CryptoPaymentStatusPaid:
		result.Received, result.ReceivedAtomic = "40.001234", "40001234"
		result.Remaining, result.RemainingAtomic = "0", "0"
		result.Confirmations = 1
		result.BalanceCode = cryptoInvoiceTestBalanceCode
	case CryptoPaymentStatusSeen, CryptoPaymentStatusConfirming, CryptoPaymentStatusReview:
		result.Received, result.ReceivedAtomic = "20", "20000000"
		result.Remaining, result.RemainingAtomic = "20.001234", "20001234"
	case CryptoPaymentStatusExpired:
		result.Error = &CryptoPaymentError{Code: PurchaseErrorCodeQuoteExpired, Message: "The quote expired."}
	}
	return result
}

// The api calls the controller made, answered at once from the fields, or
// kept for the test to answer later while hold is set.
type cryptoInvoiceFakeApi struct {
	intentCalls  []*CreateCryptoPaymentIntentArgs
	statusCalls  []*CryptoPaymentStatusArgs
	requoteCalls []*CryptoPaymentStatusArgs

	intentResult  *CryptoPaymentIntentResult
	intentErr     error
	statusResult  *CryptoPaymentStatusResult
	statusErr     error
	requoteResult *CryptoPaymentIntentResult
	requoteErr    error

	holdIntent  bool
	holdStatus  bool
	holdRequote bool
	heldIntent  []CryptoPaymentIntentCallback
	heldStatus  []CryptoPaymentStatusCallback
	heldRequote []CryptoPaymentIntentCallback
}

func (self *cryptoInvoiceFakeApi) createIntent(args *CreateCryptoPaymentIntentArgs, callback CryptoPaymentIntentCallback) {
	self.intentCalls = append(self.intentCalls, args)
	if self.holdIntent {
		self.heldIntent = append(self.heldIntent, callback)
		return
	}
	callback.Result(self.intentResult, self.intentErr)
}

func (self *cryptoInvoiceFakeApi) status(args *CryptoPaymentStatusArgs, callback CryptoPaymentStatusCallback) {
	self.statusCalls = append(self.statusCalls, args)
	if self.holdStatus {
		self.heldStatus = append(self.heldStatus, callback)
		return
	}
	callback.Result(self.statusResult, self.statusErr)
}

func (self *cryptoInvoiceFakeApi) requote(args *CryptoPaymentStatusArgs, callback CryptoPaymentIntentCallback) {
	self.requoteCalls = append(self.requoteCalls, args)
	if self.holdRequote {
		self.heldRequote = append(self.heldRequote, callback)
		return
	}
	callback.Result(self.requoteResult, self.requoteErr)
}

// ---- refund code -------------------------------------------------------------

const cryptoInvoiceTestRefundCode = "REFUND-K7Q4-M2XD-3PLF-Z6WN-5RTB-2HJV-YC4A-QE5G"

const cryptoInvoiceTestTaoAddress = "5SyntheticTaoSs58AddressFixture"

// The server's tao yearly invoice, quoted at now. TAO has no payment uri.
func cryptoInvoiceTestTaoIntent(now time.Time) *CryptoPaymentIntentResult {
	expiresAt := now.Add(cryptoInvoiceTestQuoteTtl)
	return &CryptoPaymentIntentResult{
		IntentId:              cryptoPayTestIntentId,
		StatusToken:           cryptoPayTestStatusToken,
		Asset:                 CryptoAssetTao,
		Plan:                  PlanYearly,
		Delivery:              CryptoPaymentDeliveryAccount,
		Tier:                  "standard",
		PriceUsd:              40,
		RegularPriceUsd:       40,
		RateUsd:               217.47,
		Address:               cryptoInvoiceTestTaoAddress,
		Amount:                "0.185774",
		AmountAtomic:          "185774000",
		QuotedAt:              cryptoInvoiceTestTime(now),
		ExpiresAt:             cryptoInvoiceTestTime(expiresAt),
		ConfirmationsRequired: 1,
		Status:                cryptoInvoiceTestTaoStatus("0.185774", "185774000", expiresAt),
	}
}

// The pending status of the tao invoice above, for an amount.
func cryptoInvoiceTestTaoStatus(amount string, amountAtomic string, expiresAt time.Time) *CryptoPaymentStatusResult {
	return &CryptoPaymentStatusResult{
		IntentId:              cryptoPayTestIntentId,
		Asset:                 CryptoAssetTao,
		Plan:                  PlanYearly,
		Delivery:              CryptoPaymentDeliveryAccount,
		Status:                CryptoPaymentStatusPending,
		Amount:                amount,
		AmountAtomic:          amountAtomic,
		Received:              "0",
		ReceivedAtomic:        "0",
		Remaining:             amount,
		RemainingAtomic:       amountAtomic,
		ConfirmationsRequired: 1,
		ExpiresAt:             cryptoInvoiceTestTime(expiresAt),
	}
}

// ---- requote -----------------------------------------------------------------

func cryptoInvoiceTestRequote(now time.Time) *CryptoPaymentIntentResult {
	intent := cryptoInvoiceTestIntent(now)
	intent.Amount, intent.AmountAtomic = "0.071111", "71111000000"
	intent.RateUsd = 562.5
	intent.Uri = "monero:" + cryptoPayTestXmrAddress + "?tx_amount=0.071111&tx_description=URnetwork%20Pro%20yearly"
	intent.Status.Amount, intent.Status.AmountAtomic = intent.Amount, intent.AmountAtomic
	intent.Status.Remaining, intent.Status.RemainingAtomic = intent.Amount, intent.AmountAtomic
	return intent
}

// ---- loop and lifecycle ----------------------------------------------------------

type cryptoInvoiceTestWait struct {
	delay time.Duration
	fire  chan time.Time
}

// ---- the pre-merge review (mmm/ZCASH-CONTRACT.md §4.4.2) ------------------------------

// The Dismiss and countdown vectors of js/test/crypto_pay_vectors.json, which
// js/test/crypto_invoice.test.ts replays against the TypeScript twin.
type cryptoInvoiceVectors struct {
	InvoiceDismiss []struct {
		Name     string `json:"name"`
		Delivery string `json:"delivery"`
		Status   string `json:"status"`
		Expected string `json:"expected"`
	} `json:"invoiceDismiss"`
	InvoiceCountdown []struct {
		Name       string `json:"name"`
		QuotedAt   string `json:"quoted_at"`
		ExpiresAt  string `json:"expires_at"`
		ReceivedAt string `json:"received_at"`
		AfterMs    int64  `json:"after_ms"`
		Expected   int    `json:"expected"`
	} `json:"invoiceCountdown"`
}

func loadCryptoInvoiceVectors(t *testing.T) *cryptoInvoiceVectors {
	t.Helper()
	data, err := os.ReadFile("js/test/crypto_pay_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	vectors := &cryptoInvoiceVectors{}
	if err := json.Unmarshal(data, vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.InvoiceDismiss) == 0 || len(vectors.InvoiceCountdown) == 0 {
		t.Fatal("the invoice vectors were not read")
	}
	return vectors
}

const (
	cryptoInvoiceTestOtherIntentId    = "0b6f0b6f-0000-4000-8000-0000000000ff"
	cryptoInvoiceTestOtherStatusToken = "kq3-synthetic-status-token-other"
)
