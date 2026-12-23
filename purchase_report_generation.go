//go:build !sidecar_page

package sdk

// Which store proofs an app reports again when the server starts crediting
// proofs it refused before, and what a Play report's answer means for the
// screen. The apps record each terminal answer (IsPurchaseReportTerminal) with
// the PurchaseReportGeneration it was given under; these rules read that
// record. The store clients only keep the record and draw the outcome.
//
// The 2026-12-08 decisions (factury support/pro-uncredited-1208) are
// generation 2:
//   - "Yes, bind via signed-in app": a Play purchase that carries no
//     obfuscated account id (bought in the Play Store's own pages, or with a
//     Play promo code) is bound to the network whose signed-in app reports it
//     and credited, data plans included. The server refused it before unless
//     it was the welcome offer, and the Android app acknowledged it, recorded
//     the invalid answer and never asked again.
//   - "Yes, credit every paid one": an App Store offer-code purchase Apple
//     charged outside the welcome offer's rules is credited. Before, it was
//     refused, and the Apple app finished it and recorded the entitlement as
//     reported.
//   - "Give family members Pro": a family member's App Store copy of a
//     subscription (inAppOwnershipType FAMILY_SHARED) reported by their
//     signed-in app gives their account Pro while the organizer pays,
//     recorded as a family grant, not a sale. Before, it was refused the same
//     way.

// PurchaseReportGeneration is the generation of the server's crediting rules an
// app records beside each terminal report answer. A record without one (made
// before the apps recorded generations) is generation 1.
const PurchaseReportGeneration = int32(2)

// What an app does with one Play purchase the billing client returned
// (PlayPurchaseReportAction).
const (
	// nothing: not a completed purchase, or already answered terminally under
	// rules that would answer the same
	PlayPurchaseReportActionNone = "none"
	// not acknowledged yet: report until terminal, then acknowledge
	PlayPurchaseReportActionReportAndAcknowledge = "report_and_acknowledge"
	// acknowledged already: report only
	PlayPurchaseReportActionReport = "report"
)

// PlayPurchaseReportAction is what an app does with one Play purchase:
//   - not purchased (pending, or a state the client does not know): nothing;
//   - not acknowledged: report until terminal, then acknowledge;
//   - acknowledged, with a persisted proof or never answered terminally (a
//     purchase a build before the report path acknowledged, or a crash
//     between the acknowledge and the clear): report;
//   - acknowledged, carrying no account id (linkedToAccount false), last
//     answered invalid under a generation before PurchaseReportGeneration:
//     report once more, since the server now binds such a purchase to the
//     reporting network and credits it. Its new answer is recorded under the
//     current generation;
//   - otherwise nothing.
//
// reportedTerminalStatus is the terminal status recorded for the purchase's
// token, "" when none; reportedGeneration is the generation recorded with it,
// 0 when the record has none.
func PlayPurchaseReportAction(
	purchased bool,
	acknowledged bool,
	linkedToAccount bool,
	hasPersistedProof bool,
	reportedTerminalStatus string,
	reportedGeneration int32,
) string {
	if !purchased {
		return PlayPurchaseReportActionNone
	}
	if !acknowledged {
		return PlayPurchaseReportActionReportAndAcknowledge
	}
	if hasPersistedProof || reportedTerminalStatus == "" {
		return PlayPurchaseReportActionReport
	}
	if !linkedToAccount &&
		reportedTerminalStatus == PurchaseReportStatusInvalid &&
		purchaseReportRecordedGeneration(reportedGeneration) < PurchaseReportGeneration {
		return PlayPurchaseReportActionReport
	}
	return PlayPurchaseReportActionNone
}

// A record without a generation was made under generation 1.
func purchaseReportRecordedGeneration(reportedGeneration int32) int32 {
	if reportedGeneration < 1 {
		return 1
	}
	return reportedGeneration
}

// What a Play report's answer means for the screen (PlayPurchaseReportOutcome).
const (
	// credited or already_credited: this network has the purchase
	PurchaseReportOutcomeCredited = "credited"
	// the purchase belongs to another network than the session's: a purchase
	// linked to it, or one without an account id bound to it (the server never
	// moves a binding)
	PurchaseReportOutcomeWrongNetwork = "wrong_network"
	// the server will never credit a purchase this app launched for this
	// network: the screen says it could not be verified
	PurchaseReportOutcomeInvalid = "invalid"
	// invalid for a purchase without an account id: not one the server credits
	// to any network (its paid time is over, or it is not a product this
	// server sells). It is real and stays acknowledged, and is never shown as
	// an error
	PurchaseReportOutcomeNotThisNetwork = "not_this_network"
	// no terminal answer this session: the background reconcile carries it
	PurchaseReportOutcomeDeferred = "deferred"
)

// PlayPurchaseReportOutcome classifies one Play report's terminal status (""
// when the session ended without one) for a purchase that carries an account
// id (linkedToAccount) or not.
func PlayPurchaseReportOutcome(status string, linkedToAccount bool) string {
	switch status {
	case PurchaseReportStatusCredited, PurchaseReportStatusAlreadyCredited:
		return PurchaseReportOutcomeCredited
	case PurchaseReportStatusWrongNetwork:
		return PurchaseReportOutcomeWrongNetwork
	case PurchaseReportStatusInvalid:
		if !linkedToAccount {
			return PurchaseReportOutcomeNotThisNetwork
		}
		return PurchaseReportOutcomeInvalid
	default:
		return PurchaseReportOutcomeDeferred
	}
}
