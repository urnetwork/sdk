//go:build !ios_extension

package sdk

// sidecar_team_billing_view_controller.go -- a Team's billing page (DESIGN-UI.md's
// TM1): the seats it has, and what bills the network, with where each is managed.
//
//   - It opens no payment page and offers none. A bill of Stripe's is managed in
//     Stripe's portal: an app that opens the portal today may do it from here
//     (Api.StripeCreateCustomerPortal), and any other says where it is managed.
//   - The server lists the subscriptions of a person's own plan, and none that is
//     the Team's (TeamReasonId), so a page without bills never says that nothing
//     bills the Team.
//   - It changes nothing. Seats are bought by another page (A4).

import (
	"context"
	"strings"
	"time"
)

// Where a bill is managed (SidecarTeamBill.ManagedId).
const (
	// in Stripe's portal
	SidecarTeamBillPortal = "portal"
	// at ManageUrl, the store's own page
	SidecarTeamBillStore = "store"
	// a single payment: there is nothing to manage
	SidecarTeamBillOnce = "once"
)

// Whether a bill comes again (SidecarTeamBill.RenewsId).
const (
	SidecarTeamBillRenews = "renews"
	SidecarTeamBillEnds   = "ends"
	// the store could not say
	SidecarTeamBillUnknown = "unknown"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamBillingViewListener interface {
	TeamBillingChanged()
}

// A store that bills the network.
type SidecarTeamBill struct {
	// the server's word for it: stripe, apple, google, solana, "" for one it does
	// not know
	StoreId string `json:"store_id"`
	// yearly, monthly, or "" where the store did not say
	CadenceId string `json:"cadence_id"`
	// the end of what is paid for, and the next payment where it renews; 0 where it
	// is not known
	EndsMillis int64 `json:"ends_millis"`
	// SidecarTeamBillRenews, SidecarTeamBillEnds or SidecarTeamBillUnknown
	RenewsId string `json:"renews_id"`
	// a payment failed, and the store tries again
	PastDue bool `json:"past_due"`
	// SidecarTeamBillPortal, SidecarTeamBillStore or SidecarTeamBillOnce
	ManagedId string `json:"managed_id"`
	// an https address, for SidecarTeamBillStore
	ManageUrl string `json:"manage_url"`
}

type SidecarTeamBillList struct {
	exportedList[*SidecarTeamBill]
}

// The page as it is now.
type SidecarTeamBillingSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the seats the Team has and how many are taken
	SeatsKnown bool  `json:"seats_known"`
	SeatsPaid  int64 `json:"seats_paid"`
	SeatsUsed  int64 `json:"seats_used"`

	Bills *SidecarTeamBillList `json:"bills"`
	// Stripe's portal can open for the network
	HasPortal bool `json:"has_portal"`
	// why the Team's own subscription is not among Bills
	TeamReasonId string `json:"team_reason_id"`
}

// What bills the network, as a source read it. Immutable.
type sidecarTeamBills struct {
	bills     []*SidecarTeamBill
	hasPortal bool
}

type sidecarTeamBillingSource interface {
	sidecarTeamSource
	bills(ctx context.Context) (*sidecarTeamBills, error)
}

type sidecarTeamBillingState struct {
	read     sidecarRead
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	bills    *sidecarTeamBills
}

// The controller. Safe for concurrent use.
type SidecarTeamBillingViewController struct {
	*sidecarView[sidecarTeamBillingState]
	source sidecarTeamBillingSource

	// the goroutine's own
	team   *sidecarTeamReading[sidecarTeamBillingState]
	reader *sidecarReader[sidecarTeamBillingState, *sidecarTeamBills]
}

// The billing of the Team of the person signed in to api. Close it with the screen.
func (self *Sidecar) OpenTeamBillingViewController(api *Api) *SidecarTeamBillingViewController {
	return newSidecarTeamBillingViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamBillingViewController(ctx context.Context, source sidecarTeamBillingSource, member sidecarViewMember) *SidecarTeamBillingViewController {
	self := &SidecarTeamBillingViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamBillingState{}, sidecarViewHooks[sidecarTeamBillingState]{
		member: member,
		left: func(state *sidecarTeamBillingState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() { self.team.start() },
	})
	self.reader = &sidecarReader[sidecarTeamBillingState, *sidecarTeamBills]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamBillingState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamBills, error) {
			bills, err := source.bills(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, self.current().facts.standing.offline)
			}
			return bills, nil
		},
		set: func(state *sidecarTeamBillingState, bills *sidecarTeamBills) bool {
			state.bills = bills
			return false
		},
	}
	self.team = &sidecarTeamReading[sidecarTeamBillingState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamBillingState) *sidecarRead { return &state.teamRead },
		factsOf: func(state *sidecarTeamBillingState) **sidecarTeamFacts { return &state.facts },
		moved:   self.moved,
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamBillingViewController) AddListener(listener SidecarTeamBillingViewListener) Sub {
	return self.listen(listener.TeamBillingChanged)
}

func (self *SidecarTeamBillingViewController) moved(facts *sidecarTeamFacts) {
	state := self.current()
	if facts.refused == nil && facts.standing.sees(sidecarTeamActBuySeats) {
		if state.read.hidden == SidecarReadNotAllowed {
			self.change(func(state *sidecarTeamBillingState) {
				state.read = sidecarRead{}
			})
		}
		// read once; the person asks for it again
		if read := &self.current().read; !read.answered && !read.failed && !self.reader.asks.asking() {
			self.reader.ask(false)
		}
		return
	}
	// the role went, or never was: what is shown goes at once
	self.reader.drop()
	self.change(func(state *sidecarTeamBillingState) {
		state.bills, state.read = nil, sidecarRead{}
		if facts.refused == nil {
			state.read.fail(facts.notSeen(sidecarTeamActBuySeats), time.Time{})
		}
	})
}

// Reads it again, as the person asked.
func (self *SidecarTeamBillingViewController) Refresh() {
	self.do(func() {
		if facts := self.current().facts; facts != nil && facts.refused == nil && facts.standing.sees(sidecarTeamActBuySeats) {
			self.reader.ask(true)
		}
		self.source.refresh()
	})
}

func (self *SidecarTeamBillingViewController) GetSnapshot() *SidecarTeamBillingSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTeamBillingSnapshot{
		Version: version, Read: sidecarTeamAccessReadState(&state.read, &state.teamRead, state.facts), Bills: &SidecarTeamBillList{}, TeamReasonId: SidecarViewNotBuilt,
	}
	if facts := state.facts; facts != nil && facts.refused == nil && facts.standing.sees(sidecarTeamActBuySeats) {
		snapshot.SeatsKnown, snapshot.SeatsPaid, snapshot.SeatsUsed = facts.seatsKnown, facts.seatsPaid, facts.seatsUsed
	}
	if state.bills != nil {
		snapshot.Bills.addAll(state.bills.bills...)
		snapshot.HasPortal = state.bills.hasPortal
	}
	return snapshot
}

// The bill as the page has it. manageUrl is the server's word, so none but an https
// address is one.
func sidecarTeamBillOf(store string, cadence string, endTime string, renews string, pastDue bool, manageUrl string) *SidecarTeamBill {
	bill := &SidecarTeamBill{StoreId: sidecarViewLine(store), CadenceId: sidecarViewLine(cadence), RenewsId: renews, PastDue: pastDue, ManagedId: SidecarTeamBillOnce}
	if ends, err := time.Parse(time.RFC3339, endTime); err == nil {
		bill.EndsMillis = ends.UnixMilli()
	}
	switch {
	case bill.StoreId == "stripe":
		bill.ManagedId = SidecarTeamBillPortal
	case strings.HasPrefix(manageUrl, "https://"):
		bill.ManagedId, bill.ManageUrl = SidecarTeamBillStore, manageUrl
	}
	return bill
}
