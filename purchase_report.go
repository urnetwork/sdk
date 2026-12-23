//go:build !sidecar_page

package sdk

// Purchase reporting policy, shared by every store client (UPGRADE.md §4
// item 2).
//
// THE CONTRACT every platform purchase flow implements:
//
//  1. PERSIST the proof of purchase (the Play purchase token / the StoreKit
//     transaction JWS) durably BEFORE anything else, so process death loses
//     nothing.
//  2. REPORT it (Api.VerifyPlayPurchase / Api.VerifyAppleTransaction) and
//     RETRY on transport failure or a "pending" answer, sleeping
//     PurchaseReportBackoffMillis between attempts, until the server answers
//     a TERMINAL status: credited, already_credited, wrong_network, or
//     invalid.
//  3. Only THEN finalize with the store: acknowledge the purchase (android) /
//     call Transaction.finish() (apple), and drop the persisted proof.
//
// Finalizing early destroys the safety net: an acknowledged/finished purchase
// is never redelivered by the store, so if the server never saw the proof
// (lost webhook AND lost report), the money is gone. Finalizing late is safe:
// the server-side crediting gates make every re-report idempotent.
//
// wrong_network is terminal for THIS session but not a loss: the purchase is
// linked to a different network, which the webhook/reconciler paths still
// credit. Surface it as "purchased under a different account", finalize, and
// keep the store receipt UI as the user's recourse.

import (
	"strings"
)

// Purchase report statuses, the wire values of VerifyStorePurchaseResult
// .Status from POST /subscription/verify-play-purchase,
// POST /subscription/verify-apple-transaction and
// POST /subscription/verify-stripe-checkout.
const (
	// PurchaseReportStatusCredited: this report landed the credit. Terminal.
	PurchaseReportStatusCredited = "credited"
	// PurchaseReportStatusAlreadyCredited: the credit was already there (an
	// earlier report, the webhook, or the reconciler). Terminal.
	PurchaseReportStatusAlreadyCredited = "already_credited"
	// PurchaseReportStatusPending: the store says the purchase is not
	// complete yet (e.g. Play PENDING awaiting approval). NOT terminal --
	// keep the proof, keep retrying, do not finalize.
	PurchaseReportStatusPending = "pending"
	// PurchaseReportStatusInvalid: the proof will never verify (unknown
	// token, failed JWS verification, disallowed product, canceled before
	// completing). Terminal. A refused card payment is invalid with
	// VerifyStorePurchaseResult.Error naming why (PurchaseErrorCodeIncorrectCvc).
	PurchaseReportStatusInvalid = "invalid"
	// PurchaseReportStatusWrongNetwork: the proof verified but the purchase
	// is linked to a DIFFERENT network than this session. Terminal for this
	// session; the linked network is credited through the webhook paths.
	PurchaseReportStatusWrongNetwork = "wrong_network"
)

// IsPurchaseReportTerminal reports whether status ends the retry loop: after
// a terminal status the client finalizes with the store (acknowledge/finish)
// and drops the persisted proof. A transport failure has no status; it is
// never terminal.
//
// A terminal answer is final for the server's crediting rules of its time.
// When those rules start crediting proofs they refused, PurchaseReportGeneration
// moves, and the apps report such a proof once more.
func IsPurchaseReportTerminal(status string) bool {
	switch status {
	case PurchaseReportStatusCredited,
		PurchaseReportStatusAlreadyCredited,
		PurchaseReportStatusInvalid,
		PurchaseReportStatusWrongNetwork:
		return true
	}
	return false
}

// PurchaseReportErrorCode is the PurchaseErrorCode* value an invalid answer
// names (VerifyStorePurchaseResult.Error.Code), or "" when the answer is not
// invalid, names no code, or comes from an older server. Apps pick their
// line from the code, never from the server's message text.
func PurchaseReportErrorCode(result *VerifyStorePurchaseResult) string {
	if result == nil || result.Status != PurchaseReportStatusInvalid || result.Error == nil {
		return ""
	}
	return result.Error.Code
}

// The store id a card purchase's attempt (PurchaseAttempt Complete or Fail)
// ends with, from its report's answer (nil for none): the invoice the answer
// names (InvoiceId, in_...), which the server's invoice ledger and renewals
// key the credit on, else reportedId, the checkout session (cs_...) or
// subscription (sub_...) the purchase was reported by. An older server names
// no invoice, and neither does an answer no credit follows (wrong_network,
// invalid, a refusal).
func PurchaseReportStoreId(result *VerifyStorePurchaseResult, reportedId string) string {
	if result != nil {
		invoiceId := strings.TrimSpace(result.InvoiceId)
		if strings.HasPrefix(invoiceId, purchaseStripeInvoicePrefix) && purchaseStoreRef(EventStoreStripe, invoiceId) == invoiceId {
			return invoiceId
		}
	}
	return reportedId
}

// IsSandboxPurchaseRefusal reports whether the answer refuses an App Store
// sandbox purchase (a TestFlight build) because the network is not an
// internal tester (PurchaseErrorCodeSandboxPurchase). The answer is invalid,
// so the app finishes the transaction as usual; instead of the "couldn't be
// verified" line it shows the neutral one: test purchases in test builds
// don't unlock Pro.
func IsSandboxPurchaseRefusal(result *VerifyStorePurchaseResult) bool {
	return PurchaseReportErrorCode(result) == PurchaseErrorCodeSandboxPurchase
}

// purchaseReportBackoffMillis is the retry schedule: quick retries first (the
// common failure is a blip), then settling at a 5 minute cap -- which also
// keeps a well-behaved client polling a pending purchase safely under the
// server's per-account verify budget (30/hour).
var purchaseReportBackoffMillis = []int64{
	1_000,   // 1s
	5_000,   // 5s
	30_000,  // 30s
	300_000, // 5m cap
}

// PurchaseReportBackoffMillis returns how long to sleep before retry number
// `attempt` of a purchase report, in millis. attempt 0 is the first RETRY
// (i.e. after the first report failed or answered pending): 1s, then 5s, 30s,
// and 5m for every attempt after, uncapped in count -- the loop only ends on
// a terminal status (IsPurchaseReportTerminal). Out-of-range attempts clamp
// (negative -> first delay). Pure; no clock, no jitter.
func PurchaseReportBackoffMillis(attempt int32) int64 {
	if attempt < 0 {
		attempt = 0
	}
	if int(attempt) < len(purchaseReportBackoffMillis) {
		return purchaseReportBackoffMillis[attempt]
	}
	return purchaseReportBackoffMillis[len(purchaseReportBackoffMillis)-1]
}
