//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_refund.go -- giving what is left of a credit back to the card
// it was paid with (DESIGN-COMPUTE 9.12, DESIGN-UI T7): a credit's row says what
// would go back and until when, OpenRefund asks the person with the amount,
// SendRefund does it, and SidecarComputeRefund says what came of it.
//
// The service returns the amount that was confirmed or nothing, and a credit
// once: asked again it answers the first refund. So an answer that is lost
// leaves the outcome unknown, never failed, and the same act may be sent again.
// What is read afterwards settles it.

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
)

// Who gives the rest of a credit back (SidecarComputeCreditRow.RefundBy). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// the page does: OpenRefund
	SidecarComputeRefundByCard = "card"
	// the store that sold it alone does, on the page below
	SidecarComputeRefundByAppStore   = "app_store"
	SidecarComputeRefundByGooglePlay = "google_play"

	SidecarComputeRefundAppStoreUrl   = "https://reportaproblem.apple.com"
	SidecarComputeRefundGooglePlayUrl = "https://play.google.com/store/account/orderhistory"
)

// SidecarComputeRefund.State, beside SidecarComputeAction*: the answer was lost
// or the service failed on the way, so the credit may have been returned.
const SidecarComputeActionUnknown = "unknown"

// The service's numbers for the stores.
var sidecarComputeRefundStores = map[int]string{
	2: SidecarComputeRefundByAppStore,
	3: SidecarComputeRefundByGooglePlay,
}

// How long after a purchase a row says that its store is asked: the App Store
// takes no request after it, and Google Play none that late either.
const sidecarComputeStoreRefundWindow = 90 * 24 * time.Hour

// The question whether to give a credit back, and what came of it. Money is in
// nano-USD.
type SidecarComputeRefund struct {
	// false for no question, with nothing else said
	Open bool `json:"open"`
	// the credit's row
	Key string `json:"key"`
	// SendRefund's, "" while there is nothing to send
	Revision string `json:"revision"`
	// what would go back to the card, and once it is done what did
	AmountNanoUsd int64 `json:"amount_nano_usd"`
	// what stays as credit, since it is in use or set aside. The credit can't be
	// returned a second time, so this never goes back to the card
	StaysNanoUsd int64 `json:"stays_nano_usd"`
	UntilMillis  int64 `json:"until_millis"`
	// what is left to spend after it, where the balance was read
	AfterNanoUsd int64 `json:"after_nano_usd"`
	AfterKnown   bool  `json:"after_known"`
	// SidecarComputeAction*, SidecarComputeActionUnknown, and why it failed
	State   string `json:"state"`
	ErrorId string `json:"error_id"`
}

// Asks whether to give the credit with key back to its card. Nothing where
// nothing of it can go back.
func (self *SidecarComputeViewController) OpenRefund(key string) {
	self.do(func() {
		index := slices.IndexFunc(self.current().credits.rows, func(row *SidecarComputeCreditRow) bool {
			return row.Key == key && 0 < row.RefundableNanoUsd
		})
		if index < 0 {
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.clearRefund()
			state.refundCredit = state.credits.rows[index]
		})
	})
}

// Takes the question, or what came of it, off the screen. A refund that was
// sent goes on.
func (self *SidecarComputeViewController) CloseRefund() {
	self.do(func() {
		self.change(func(state *sidecarComputeViewState) {
			state.clearRefund()
		})
	})
}

// Gives the credit of the open question back, once the person confirmed what
// they saw (SidecarComputeRefund.Revision).
func (self *SidecarComputeViewController) SendRefund(revision string) {
	self.do(func() {
		refund := self.current().refund()
		if !refund.Open || refund.State == SidecarComputeActionSending || refund.State == SidecarComputeActionDone {
			return
		}
		key, amountNanoUsd := refund.Key, refund.AmountNanoUsd
		if refund.Revision == "" || refund.Revision != revision {
			// the question has the amount of now
			self.refunded(key, SidecarComputeActionFailed, SidecarComputeErrorOfferChanged, 0)
			return
		}
		self.change(func(state *sidecarComputeViewState) {
			state.refundState, state.refundErrorId = SidecarComputeActionSending, ""
			state.refundSent = *refund
			state.refundSent.State, state.refundSent.ErrorId = SidecarComputeActionSending, ""
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (int64, error) {
			return self.source.refund(ctx, key, amountNanoUsd)
		}, func(refundedNanoUsd int64, err error) {
			errorId, refused := "", false
			if err != nil {
				errorId, refused = sidecarComputeActErrorOf(err)
			}
			switch {
			case err == nil:
				self.refunded(key, SidecarComputeActionDone, "", refundedNanoUsd)
			case refused:
				self.refunded(key, SidecarComputeActionFailed, errorId, 0)
			default:
				self.refunded(key, SidecarComputeActionUnknown, SidecarComputeErrorUnanswered, 0)
			}
			// the balance, and the credits also where it did not move
			self.read()
			self.credits.refresh(false)
		})
	})
}

func (self *SidecarComputeViewController) refunded(key string, refundState string, errorId string, refundedNanoUsd int64) {
	self.change(func(state *sidecarComputeViewState) {
		if state.refundCredit == nil || state.refundCredit.Key != key {
			// the question was closed since
			return
		}
		state.refundState, state.refundErrorId, state.refundedNanoUsd = refundState, errorId, refundedNanoUsd
	})
}

func (self *sidecarComputeViewState) clearRefund() {
	self.refundCredit, self.refundState, self.refundErrorId, self.refundedNanoUsd = nil, SidecarComputeActionNone, "", 0
	self.refundSent = SidecarComputeRefund{}
}

// The question as an app shows it, never nil.
func (self *sidecarComputeViewState) refund() *SidecarComputeRefund {
	credit := self.refundCredit
	if credit == nil {
		return &SidecarComputeRefund{}
	}
	if self.refundState == SidecarComputeActionSending {
		// what is read meanwhile may have the refund in it already, and only the
		// answer says what came of it
		sent := self.refundSent
		return &sent
	}
	// as it was read last, where the list still holds it
	if index := slices.IndexFunc(self.credits.rows, func(row *SidecarComputeCreditRow) bool { return row.Key == credit.Key }); 0 <= index {
		credit = self.credits.rows[index]
	}
	refund := &SidecarComputeRefund{Open: true, Key: credit.Key, UntilMillis: credit.RefundUntilMillis, State: self.refundState, ErrorId: self.refundErrorId}
	switch {
	case self.refundState == SidecarComputeActionDone:
		refund.AmountNanoUsd = self.refundedNanoUsd
	case 0 < credit.RefundedNanoUsd:
		// read after an answer that was lost, or somebody else gave it back
		refund.AmountNanoUsd, refund.State, refund.ErrorId = credit.RefundedNanoUsd, SidecarComputeActionDone, ""
	case credit.RefundableNanoUsd == 0:
		// it was spent, or its days are over, since the question was opened
		if refund.ErrorId == "" || refund.ErrorId == SidecarComputeErrorOfferChanged {
			refund.State, refund.ErrorId = SidecarComputeActionFailed, SidecarComputeErrorNotRefundable
		}
	default:
		refund.AmountNanoUsd = credit.RefundableNanoUsd
		refund.StaysNanoUsd = max(0, credit.LeftNanoUsd-credit.RefundableNanoUsd)
		refund.Revision = sidecarDigestOf("refund", credit.Key, credit.RefundableNanoUsd, credit.RefundUntilMillis)
		if account := self.account; account != nil && refund.AmountNanoUsd <= account.availableNanoUsd {
			refund.AfterNanoUsd, refund.AfterKnown = account.availableNanoUsd-refund.AmountNanoUsd, true
		}
	}
	return refund
}

// POST /compute/refund.
type sidecarComputeRefundAnswer struct {
	LotId           string `json:"lot_id"`
	RefundedNanoUsd int64  `json:"refunded_nano_usd"`
}

// Gives amountNanoUsd of the credit with key back to its card: what went back.
// An error that is not refused leaves it open whether it did.
func (self *sidecarComputePlansApiSource) refund(ctx context.Context, key string, amountNanoUsd int64) (int64, error) {
	reply := &sidecarComputeRefundAnswer{}
	if err := self.post(ctx, "/compute/refund", map[string]any{"lot_id": key, "amount_nano_usd": amountNanoUsd}, reply); err != nil {
		return 0, sidecarComputeRefundError(err)
	}
	if reply.LotId != key || reply.RefundedNanoUsd <= 0 {
		return 0, errSidecarComputeAnswer
	}
	return reply.RefundedNanoUsd, nil
}

func sidecarComputeRefundError(err error) error {
	var refusal *ComputeApiError
	if !errors.As(err, &refusal) {
		return err
	}
	switch refusal.Code {
	case SidecarComputeErrorNotRefundable:
		return &sidecarComputeActError{id: SidecarComputeErrorNotRefundable, refused: true}
	case "refund_changed":
		return &sidecarComputeActError{id: SidecarComputeErrorOfferChanged, refused: true}
	case "role_required", "credential_refused":
		return &sidecarComputeActError{id: SidecarComputeErrorMayNotRefund, refused: true}
	}
	// what the service refuses before it moves anything. Any other failure may
	// have come after the balance was lowered, which it then makes good itself
	refused := http.StatusBadRequest <= refusal.StatusCode && refusal.StatusCode < http.StatusInternalServerError && refusal.StatusCode != http.StatusRequestTimeout ||
		refusal.StatusCode == http.StatusNotImplemented ||
		refusal.StatusCode == http.StatusServiceUnavailable && refusal.Code == "unavailable"
	return &sidecarComputeActError{id: sidecarComputeErrorIdOf(refusal.Code), refused: refused, retryMillis: refusal.RetryAfterMs}
}
