package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Bitcoin's confirmation grace on the invoice screen (mmm/BTCPAY.md §16.8).
// The server sees a Bitcoin payment only once it is mined, so it credits one
// sent within the quote at its price while it is mined within 3 hours of the
// expiry, keeps the invoice pending through that grace, and refuses a requote
// in it. The countdown still ends at the quote's expiry, which stays the time
// to send by. Past it AwaitingConfirmation says a payment sent in time may
// still confirm: the screen shows the coin's awaiting line in place of the
// expired copy and no Refresh quote, a requote is not asked, and Pay another
// way puts the invoice away instead of dropping it. A coin without a grace is
// as before. On the fake clock and the fake api; js/test/crypto_invoice.test.ts
// runs the same cases against the TypeScript twin.

const (
	cryptoInvoiceTestBtcAddress    = "bc1q0wd209cv5k9pd9mhk7nspacywcj038xxdhnt5u"
	cryptoInvoiceTestBtcGrace      = 3 * time.Hour
	cryptoInvoiceTestBtcGraceInSec = 10800
)

// The server's Bitcoin yearly invoice, quoted at now: $40 at $73,596.90.
func cryptoInvoiceTestBtcIntent(now time.Time) *CryptoPaymentIntentResult {
	expiresAt := now.Add(cryptoInvoiceTestQuoteTtl)
	return &CryptoPaymentIntentResult{
		IntentId:                 cryptoPayTestIntentId,
		StatusToken:              cryptoPayTestStatusToken,
		Asset:                    CryptoAssetBtc,
		Plan:                     PlanYearly,
		Delivery:                 CryptoPaymentDeliveryAccount,
		Tier:                     "standard",
		PriceUsd:                 40,
		RegularPriceUsd:          40,
		RateUsd:                  73596.90,
		Address:                  cryptoInvoiceTestBtcAddress,
		Amount:                   "0.00054622",
		AmountAtomic:             "54622",
		Uri:                      "bitcoin:" + cryptoInvoiceTestBtcAddress + "?amount=0.00054622&label=URnetwork&message=URnetwork%20Pro%20yearly",
		QuotedAt:                 cryptoInvoiceTestTime(now),
		ExpiresAt:                cryptoInvoiceTestTime(expiresAt),
		ConfirmationGraceSeconds: cryptoInvoiceTestBtcGraceInSec,
		ConfirmationsRequired:    1,
		Status:                   cryptoInvoiceTestBtcStatus(CryptoPaymentStatusPending, expiresAt),
	}
}

// The status of the Bitcoin invoice above.
func cryptoInvoiceTestBtcStatus(status string, expiresAt time.Time) *CryptoPaymentStatusResult {
	result := cryptoInvoiceTestStatus(status, expiresAt)
	if status == CryptoPaymentStatusUnknown {
		return result
	}
	result.Asset = CryptoAssetBtc
	result.Amount, result.AmountAtomic = "0.00054622", "54622"
	switch status {
	case CryptoPaymentStatusConfirming, CryptoPaymentStatusPaid:
		result.Received, result.ReceivedAtomic = "0.00054622", "54622"
		result.Remaining, result.RemainingAtomic = "0", "0"
	default:
		result.Received, result.ReceivedAtomic = "0", "0"
		result.Remaining, result.RemainingAtomic = "0.00054622", "54622"
	}
	result.ConfirmationGraceSeconds = cryptoInvoiceTestBtcGraceInSec
	return result
}

// Bitcoin's lines say how long a payment may take to confirm, under the
// countdown, and what to do while it may still confirm; no other coin has
// either line.
func TestCryptoAssetLinesSayBitcoinsConfirmationTime(t *testing.T) {
	lines := CryptoAssetLinesFor(CryptoAssetBtc)
	connect.AssertEqual(t, lines.ConfirmationNoteKey, "crypto_invoice_bitcoin_confirmation_time")
	connect.AssertEqual(t, lines.ConfirmationNote, "Bitcoin payments can take up to 3 hours to confirm. A payment sent before the quote expires is credited at this price.")
	connect.AssertEqual(t, lines.AwaitingConfirmationNoteKey, "crypto_invoice_bitcoin_awaiting_confirmation")
	connect.AssertEqual(t, lines.AwaitingConfirmationNote, "This quote expired. A payment you sent before it expired is credited at this price once it confirms, which can take up to 3 hours. If you didn't send one, pay another way.")
	for _, asset := range []string{CryptoAssetUsdcSolana, CryptoAssetZec, CryptoAssetXmr, CryptoAssetTao, CryptoAssetEth, CryptoAssetSol, "ltc"} {
		other := CryptoAssetLinesFor(asset)
		connect.AssertEqual(t, other.ConfirmationNote, "")
		connect.AssertEqual(t, other.ConfirmationNoteKey, "")
		connect.AssertEqual(t, other.AwaitingConfirmationNote, "")
		connect.AssertEqual(t, other.AwaitingConfirmationNoteKey, "")
	}
}
