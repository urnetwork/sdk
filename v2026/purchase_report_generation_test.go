package sdk

// Which Play purchases an app reports, and what a report's answer means
// (purchase_report_generation.go). The defect behind generation 2: a Play
// purchase without an account id (bought in the Play Store's own pages, or
// with a promo code) that the server answered invalid was recorded as
// answered and never reported again, so when the server began binding such a
// purchase to the signed-in network that reports it, no app would have asked
// (factury support/pro-uncredited-1208).

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// An acknowledged purchase without an account id, answered invalid before
// generations were recorded (0) or under generation 1, is reported once more;
// once answered under the current generation it is not.
func TestPlayPurchaseWithoutAccountIdAnsweredInvalidIsReportedOnceMore(t *testing.T) {
	for _, generation := range []int32{0, 1} {
		connect.AssertEqual(
			t,
			PlayPurchaseReportActionReport,
			PlayPurchaseReportAction(true, true, false, false, PurchaseReportStatusInvalid, generation),
		)
	}
	for _, status := range []string{
		PurchaseReportStatusCredited,
		PurchaseReportStatusAlreadyCredited,
		PurchaseReportStatusInvalid,
		PurchaseReportStatusWrongNetwork,
	} {
		connect.AssertEqual(
			t,
			PlayPurchaseReportActionNone,
			PlayPurchaseReportAction(true, true, false, false, status, PurchaseReportGeneration),
		)
	}
	connect.AssertEqual(t, int32(2), PurchaseReportGeneration)
}

// Only invalid for a purchase without an account id changed: a credit, and a
// purchase of another network, answer the same under every generation, and a
// purchase this app launched for its network keeps every answer.
func TestPlayPurchaseOtherAnswersAreNotReportedAgain(t *testing.T) {
	for _, generation := range []int32{0, 1, PurchaseReportGeneration} {
		for _, status := range []string{
			PurchaseReportStatusCredited,
			PurchaseReportStatusAlreadyCredited,
			PurchaseReportStatusWrongNetwork,
		} {
			connect.AssertEqual(t, PlayPurchaseReportActionNone, PlayPurchaseReportAction(true, true, false, false, status, generation))
			connect.AssertEqual(t, PlayPurchaseReportActionNone, PlayPurchaseReportAction(true, true, true, false, status, generation))
		}
		connect.AssertEqual(
			t,
			PlayPurchaseReportActionNone,
			PlayPurchaseReportAction(true, true, true, false, PurchaseReportStatusInvalid, generation),
		)
	}
}

// The report path's own cases (UPGRADE.md N1), for purchases with and without
// an account id: a pending purchase is never reported; an unacknowledged one
// is reported, then acknowledged; an acknowledged one with a persisted proof,
// or never answered terminally, is reported.
func TestPlayPurchaseReportActionKeepsTheReportPath(t *testing.T) {
	for _, linked := range []bool{true, false} {
		connect.AssertEqual(t, PlayPurchaseReportActionNone, PlayPurchaseReportAction(false, false, linked, false, "", 0))
		connect.AssertEqual(t, PlayPurchaseReportActionNone, PlayPurchaseReportAction(false, true, linked, true, "", 0))
		connect.AssertEqual(
			t,
			PlayPurchaseReportActionReportAndAcknowledge,
			PlayPurchaseReportAction(true, false, linked, false, "", 0),
		)
		connect.AssertEqual(
			t,
			PlayPurchaseReportActionReportAndAcknowledge,
			PlayPurchaseReportAction(true, false, linked, true, PurchaseReportStatusCredited, PurchaseReportGeneration),
		)
		// a purchase a build before the report path acknowledged
		connect.AssertEqual(t, PlayPurchaseReportActionReport, PlayPurchaseReportAction(true, true, linked, false, "", 0))
		// a crash between the acknowledge and the clear
		connect.AssertEqual(
			t,
			PlayPurchaseReportActionReport,
			PlayPurchaseReportAction(true, true, linked, true, PurchaseReportStatusCredited, PurchaseReportGeneration),
		)
	}
}

// What an answer means for the screen: a credit is this network's whatever
// the link; wrong_network is another network's (a linked purchase, or one
// without an account id bound to it); invalid is an error only for a purchase
// this app launched for its network; no answer is deferred.
func TestPlayPurchaseReportOutcome(t *testing.T) {
	for _, linked := range []bool{true, false} {
		connect.AssertEqual(t, PurchaseReportOutcomeCredited, PlayPurchaseReportOutcome(PurchaseReportStatusCredited, linked))
		connect.AssertEqual(t, PurchaseReportOutcomeCredited, PlayPurchaseReportOutcome(PurchaseReportStatusAlreadyCredited, linked))
		connect.AssertEqual(t, PurchaseReportOutcomeWrongNetwork, PlayPurchaseReportOutcome(PurchaseReportStatusWrongNetwork, linked))
		connect.AssertEqual(t, PurchaseReportOutcomeDeferred, PlayPurchaseReportOutcome("", linked))
		connect.AssertEqual(t, PurchaseReportOutcomeDeferred, PlayPurchaseReportOutcome(PurchaseReportStatusPending, linked))
	}
	connect.AssertEqual(t, PurchaseReportOutcomeInvalid, PlayPurchaseReportOutcome(PurchaseReportStatusInvalid, true))
	connect.AssertEqual(t, PurchaseReportOutcomeNotThisNetwork, PlayPurchaseReportOutcome(PurchaseReportStatusInvalid, false))
}
