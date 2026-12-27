//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_plan_kept.go -- what this device keeps of the page of a Team over the app's
// end: a payment for the Team or its seats on its way, and a change of the seats that was
// sent, which charges the card at once (sidecar_kept_purchases.go). Each is on the disk
// before the page or the store's sheet opens, or before the change is sent. Nothing is
// charged from what comes back: the plan is read, and says what became of it.

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// One thing kept: one of the fields after the head.
type sidecarTeamPlanKept struct {
	keptPurchaseHead
	Payment *sidecarTeamPlanKeptPayment `json:"payment,omitempty"`
	// the change that was sent, as the person agreed to it
	Seats *sidecarTeamSeatQuote `json:"seats,omitempty"`
}

type sidecarTeamPlanKeptPayment struct {
	StartMillis int64  `json:"start_millis"`
	State       string `json:"state"`
	MoneyMoved  string `json:"money_moved"`
	// why one that took money did not go through
	ErrorId string `json:"error_id"`
	TermId  string `json:"term_id"`
	Seats   int64  `json:"seats"`
	Url     string `json:"url"`
}

// All that is kept of state, by name.
func (self *SidecarTeamPlanViewController) keptOf(state *sidecarTeamPlanState) map[string]keptPurchase {
	kept := map[string]keptPurchase{}
	if self.purchases == nil {
		return kept
	}
	if state.purchase.state == SidecarComputePurchaseStore || state.purchase.waits() {
		kept[state.purchase.keptName] = self.keptPayment(&state.purchase)
	}
	if state.change.step == SidecarTeamStepSending {
		kept[sidecarKeptSeats] = self.keptSeats(state.change.quote)
	}
	return kept
}

func (self *SidecarTeamPlanViewController) keptPayment(purchase *sidecarTeamPlanPurchase) keptPurchase {
	payment := &sidecarTeamPlanKeptPayment{
		StartMillis: purchase.startTime.UnixMilli(), State: purchase.state, MoneyMoved: purchase.money, TermId: purchase.term, Seats: purchase.seats, Url: purchase.url,
	}
	if purchase.err != nil {
		payment.ErrorId = purchase.err.code
	}
	age := self.settings.KeptPaymentAge
	if purchase.state == SidecarComputePurchaseStore || purchase.unsettled() {
		// one that took money, or may have, is not forgotten for being old
		age = 0
	}
	return newSidecarKeptPurchase(&sidecarTeamPlanKept{keptPurchaseHead: self.purchases.head(payment.StartMillis, age), Payment: payment})
}

func (self *SidecarTeamPlanViewController) keptSeats(quote *sidecarTeamSeatQuote) keptPurchase {
	return newSidecarKeptPurchase(&sidecarTeamPlanKept{keptPurchaseHead: self.purchases.head(0, 0), Seats: quote})
}

// Moves the payment to where it can take money, once this device keeps it: the page or the
// store's sheet opens after this, and not when it is false. Then the page says why, or
// shows the payment that another window has under way.
func (self *SidecarTeamPlanViewController) openPurchase(purchaseId int64, move func(purchase *sidecarTeamPlanPurchase)) bool {
	next := self.current().purchase
	if purchaseId == 0 || next.purchaseId != purchaseId {
		return false
	}
	move(&next)
	payment := keptPurchase{}
	if self.purchases != nil {
		payment = self.keptPayment(&next)
	}
	held, err := self.purchases.hold(next.keptName, sidecarKeptTeamPayment, payment, func(text string) bool {
		other := &sidecarTeamPlanKept{}
		if json.Unmarshal([]byte(text), other) != nil || other.Payment == nil {
			return false
		}
		_, ok := self.restored(other.Payment)
		return ok
	})
	switch {
	case err != nil:
		self.endPurchase(purchaseId, SidecarComputePurchaseFailed, SidecarComputeMoneyNo, &sidecarTeamError{code: SidecarComputeErrorNotKept})
		return false
	case !held:
		self.change(func(state *sidecarTeamPlanState) {
			state.purchase = sidecarTeamPlanPurchase{}
		})
		self.findKept()
		self.reader.ask(false)
		return false
	}
	self.change(func(state *sidecarTeamPlanState) {
		move(&state.purchase)
	})
	return true
}

// Has this device keep the change of the seats before it is sent. False where it can't, or
// where another window's was sent: the page says so, and nothing is sent.
func (self *SidecarTeamPlanViewController) holdSeats(quote *sidecarTeamSeatQuote) bool {
	seats := keptPurchase{}
	if self.purchases != nil {
		seats = self.keptSeats(quote)
	}
	held, err := self.purchases.hold(sidecarKeptSeats, sidecarKeptSeats, seats, func(string) bool { return false })
	switch {
	case err != nil:
		self.changeFailed(quote.Seats, &sidecarTeamError{code: SidecarComputeErrorNotKept})
		return false
	case !held:
		self.setChange(sidecarTeamSeatChange{step: SidecarTeamStepEdit})
		self.findKept()
		self.reader.ask(false)
		return false
	}
	return true
}

// Takes back what this device keeps for the person and this controller doesn't have.
func (self *SidecarTeamPlanViewController) findKept() {
	found, _ := self.purchases.found()
	type keptPayment struct {
		name    string
		text    string
		payment *sidecarTeamPlanKeptPayment
	}
	payments := []keptPayment{}
	for name, text := range found {
		if name != sidecarKeptSeats && !strings.HasPrefix(name, sidecarKeptTeamPayment) {
			continue
		}
		kept := &sidecarTeamPlanKept{}
		switch {
		case json.Unmarshal([]byte(text), kept) != nil:
			self.purchases.drop(name)
		case kept.Payment != nil:
			payments = append(payments, keptPayment{name: name, text: text, payment: kept.Payment})
		case kept.Seats != nil && name == sidecarKeptSeats:
			if self.current().change.step == SidecarTeamStepSending {
				continue
			}
			self.purchases.take(name, text)
			self.quoteAsks.drop()
			// the plan says whether it was made, once it is read
			self.setChange(sidecarTeamSeatChange{step: SidecarTeamStepSending, seats: kept.Seats.Seats, quote: kept.Seats, found: true})
		default:
			self.purchases.drop(name)
		}
	}
	// the last one that was begun
	slices.SortFunc(payments, func(a keptPayment, b keptPayment) int {
		return cmp.Compare(b.payment.StartMillis, a.payment.StartMillis)
	})
	for _, kept := range payments {
		purchase, ok := self.restored(kept.payment)
		switch {
		case !ok:
			self.purchases.drop(kept.name)
		case self.current().purchase.state == SidecarComputePurchaseNone:
			self.purchases.take(kept.name, kept.text)
			self.purchaseId += 1
			purchase.purchaseId, purchase.keptName = self.purchaseId, kept.name
			self.change(func(state *sidecarTeamPlanState) {
				state.purchase = purchase
				if purchase.term != "" {
					state.term = purchase.term
				}
				state.seats = purchase.seats
			})
		}
	}
}

// What payment goes on as, false for one that says nothing any more.
func (self *SidecarTeamPlanViewController) restored(payment *sidecarTeamPlanKeptPayment) (purchase sidecarTeamPlanPurchase, ok bool) {
	now := time.Now()
	// a clock set back counts from now
	age := max(0, now.Sub(time.UnixMilli(payment.StartMillis)))
	purchase = sidecarTeamPlanPurchase{
		state: payment.State, money: payment.MoneyMoved, term: payment.TermId, seats: payment.Seats, startTime: now.Add(-age),
	}
	switch payment.State {
	case SidecarComputePurchaseBrowser:
		if !sidecarComputeUrlOpens(payment.Url) {
			return purchase, false
		}
		purchase.url = payment.Url
	case SidecarComputePurchaseStorePending, SidecarComputePurchaseCrediting:
	case SidecarComputePurchaseStore:
		// the app closed before the store's answer came: no one knows
		purchase.state, purchase.money, purchase.startTime = SidecarComputePurchaseFailed, SidecarComputeMoneyUnknown, now
		purchase.err = &sidecarTeamError{code: SidecarComputeErrorUnanswered}
		return purchase, true
	case SidecarComputePurchaseFailed:
		purchase.err = &sidecarTeamError{code: payment.ErrorId}
		return purchase, purchase.unsettled()
	default:
		return purchase, false
	}
	return purchase, age <= self.settings.KeptPaymentAge
}

// The change that was sent before the app closed, as the plan that was read since says it.
// Called in a change.
func (self *sidecarTeamPlanState) settleFoundSeats() {
	change := &self.change
	if !change.found || change.step != SidecarTeamStepSending || self.billing == nil {
		return
	}
	settled := sidecarTeamSeatChange{step: SidecarTeamStepDone, seats: change.seats, quote: change.quote}
	if seats := self.billing.seats; !self.billing.on() || seats == nil || seats.next != change.seats {
		// it may still be under way: the service takes no second one beside it
		settled.step, settled.err = SidecarTeamStepFailed, &sidecarTeamError{code: SidecarTeamErrorUnknown}
	}
	self.change = settled
}
