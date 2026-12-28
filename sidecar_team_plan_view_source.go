//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_plan_view_source.go -- the calls behind buying a Team and its seats
// (sidecar_team_plan_view_controller.go), each made once with the person's own
// sign-in: what is for sale and what bills the Team (GET /network/team-billing),
// the network made a team in place (POST /network/team-create), the checkout
// (POST /network/team-checkout), and a change of its seats with its price first
// (POST /network/team-seats-quote, POST /network/team-seats).

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"runtime"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

// How long the plan is paid for at a time (SidecarTeamPlanTerm.TermId). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarTeamTermMonth = "month"
	SidecarTeamTermYear  = "year"
)

// One way to buy the plan on ur.io. Prices are cents, as they are charged.
type sidecarTeamWebOffer struct {
	term           string
	firstSeatCents int64
	seatCents      int64
	// a TiB past the pool; 0 where transfer stops at the pool
	transferTibCents int64
}

// A store's product of the first seats.
type sidecarTeamStoreOffer struct {
	term      string
	productId string
	seats     int64
}

// What bills the Team now.
type sidecarTeamSubscription struct {
	market    string
	term      string
	seats     int64
	nextSeats int64
	renews    bool
	endMillis int64
	metered   bool
	// the service ended it, and only its paid time runs on
	ended bool
}

type sidecarTeamWaitingMember struct {
	memberId   string
	email      string
	waitMillis int64
}

type sidecarTeamPlanSeats struct {
	paid    int64
	used    int64
	waiting int64
	next    int64
	least   int64
	most    int64
	fixed   bool
	// the storage with URnetwork that is included now
	storageByteCount int64
	members          []sidecarTeamWaitingMember
}

// A Pro that runs beside the plan.
type sidecarTeamPlanPro struct {
	market      string
	creditKnown bool
	creditCents int64
	personEnds  bool
}

// What is for sale and what the Team has. Never changed once read.
type sidecarTeamBilling struct {
	team          bool
	subscriptions []sidecarTeamSubscription
	seats         *sidecarTeamPlanSeats
	paymentDue    bool
	firstSeats    int64
	// what each paid seat adds to the storage that is included, 0 for nothing
	seatStorageByteCount int64
	// why nothing is sold to this network where others can buy it, "" for none
	notForSale string
	// with notForSale of the own storage: it can be moved to URnetwork, and is then sold
	move  bool
	web   []sidecarTeamWebOffer
	store []sidecarTeamStoreOffer
	pros  []sidecarTeamPlanPro
}

func (self *sidecarTeamBilling) webOffer(term string) *sidecarTeamWebOffer {
	for i := range self.web {
		if self.web[i].term == term {
			return &self.web[i]
		}
	}
	return nil
}

// The storage that is included with so many paid seats, 0 where seats add none: for
// a Team from before the seats were sold too, which keeps its own amount.
func (self *sidecarTeamBilling) storageByteCount(seats int64) int64 {
	if self == nil || self.seats != nil && self.seats.fixed {
		return 0
	}
	return max(0, seats) * self.seatStorageByteCount
}

// Whether the Team has its plan now, also one whose paid time runs out.
func (self *sidecarTeamBilling) on() bool {
	return 0 < len(self.subscriptions) || self.seats != nil && self.seats.fixed && 0 < self.seats.paid
}

// Whether something still bills the plan's first seats, so that no plan is sold beside
// it. One that the service ended bills nothing any more, and can be bought again.
func (self *sidecarTeamBilling) billed() bool {
	return self.on() && (len(self.subscriptions) == 0 || slices.ContainsFunc(self.subscriptions, func(subscription sidecarTeamSubscription) bool {
		return !subscription.ended
	}))
}

// The paid seats without those that only run out.
func (self *sidecarTeamBilling) billedSeats() int64 {
	if self.seats == nil {
		return 0
	}
	seats := self.seats.paid
	for i := range self.subscriptions {
		if self.subscriptions[i].ended {
			seats -= self.subscriptions[i].seats
		}
	}
	return max(0, seats)
}

// The subscription that market bills, nil for none.
func (self *sidecarTeamBilling) billedBy(market string) *sidecarTeamSubscription {
	for i := range self.subscriptions {
		if self.subscriptions[i].market == market && !self.subscriptions[i].ended {
			return &self.subscriptions[i]
		}
	}
	return nil
}

// What a change of the seats costs, in the server's own words, which the change
// names again: what the person saw is what is charged.
type sidecarTeamSeatQuote struct {
	FromSeats     int64     `json:"from_seats"`
	FromNextSeats int64     `json:"from_next_seats"`
	Seats         int64     `json:"seats"`
	AmountNow     int64     `json:"amount_now"`
	Currency      string    `json:"currency"`
	ProrationTime int64     `json:"proration_time,omitempty"`
	RenewTime     time.Time `json:"renew_time"`
	Term          string    `json:"term"`
}

// A refusal that names the fewest seats that can stay.
type sidecarTeamPlanError struct {
	*sidecarTeamError
	minSeats int64
}

func (self *sidecarTeamPlanError) Unwrap() error {
	return self.sidecarTeamError
}

// Where the calls go. Safe for concurrent use. An error of one that may have been
// done has the code SidecarTeamErrorUnknown.
type sidecarTeamPlanSource interface {
	billing(ctx context.Context) (*sidecarTeamBilling, error)
	// Makes the person's network a team, them its Owner. byJwt is their new
	// sign-in where the app must keep it by itself, else nil.
	create(ctx context.Context) (byJwt *sidecarTeamSecret, err error)
	// The page that takes the payment for seats in all, for a term.
	checkout(ctx context.Context, term string, seats int64) (url string, err error)
	quote(ctx context.Context, seats int64) (*sidecarTeamSeatQuote, error)
	setSeats(ctx context.Context, quote *sidecarTeamSeatQuote) error
	// Reports a store's proof of a purchase: its status and what the app does with
	// the proof (SidecarComputeHandoff*), as the compute plans' does.
	report(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error)
	// Stripe's page where a subscription is ended.
	managePage(ctx context.Context) (url string, err error)
	// The network of the sign-in, which a store's purchase is made for.
	networkId() string
}

type sidecarTeamPlanApiSource struct {
	*sidecarTeamJoinApiSource
}

func newSidecarTeamPlanApiSource(api *Api) *sidecarTeamPlanApiSource {
	return &sidecarTeamPlanApiSource{sidecarTeamJoinApiSource: &sidecarTeamJoinApiSource{api: api}}
}

// Dollars as the service writes them, in cents; 0 for what is no price.
func sidecarTeamCentsOf(usd float64) int64 {
	if !(0 < usd) || 1e12 < usd {
		return 0
	}
	return int64(math.Round(usd * 100))
}

type sidecarTeamBillingAnswer struct {
	Team          *bool `json:"team"`
	Subscriptions []*struct {
		Market    string    `json:"market"`
		Term      string    `json:"term"`
		Seats     int64     `json:"seats"`
		NextSeats int64     `json:"next_seats"`
		Renews    bool      `json:"renews"`
		EndTime   time.Time `json:"period_end_time"`
		Metered   bool      `json:"metered"`
		Ended     bool      `json:"ended"`
	} `json:"subscriptions"`
	Seats *struct {
		Paid           int64 `json:"paid"`
		Used           int64 `json:"used"`
		Waiting        int64 `json:"waiting"`
		Next           int64 `json:"next"`
		Least          int64 `json:"least"`
		Most           int64 `json:"most"`
		Fixed          bool  `json:"fixed"`
		StorageBytes   int64 `json:"storage_byte_count"`
		WaitingMembers []*struct {
			MemberId string    `json:"member_id"`
			Email    string    `json:"email"`
			WaitTime time.Time `json:"wait_time"`
		} `json:"waiting_members"`
	} `json:"seats"`
	PaymentDue           bool   `json:"payment_due"`
	SeatStorageByteCount int64  `json:"seat_storage_byte_count"`
	NotForSale           string `json:"not_for_sale"`
	Move                 bool   `json:"move"`
	Offer                *struct {
		FirstSeats int64 `json:"first_seats"`
		Web        []*struct {
			Term                     string  `json:"term"`
			FirstSeatsUsd            float64 `json:"first_seats_usd"`
			SeatUsd                  float64 `json:"seat_usd"`
			TransferOverageUsdPerTib float64 `json:"transfer_overage_usd_per_tib"`
		} `json:"web"`
		StoreProducts []*struct {
			ProductId string `json:"product_id"`
			Term      string `json:"term"`
			Seats     int64  `json:"seats"`
		} `json:"store_products"`
	} `json:"offer"`
	Pro []*struct {
		Market     string   `json:"market"`
		CreditUsd  *float64 `json:"credit_usd"`
		PersonEnds bool     `json:"person_ends"`
	} `json:"pro"`
}

// The answer in plain values, nil for one that is not the route's.
func (self *sidecarTeamBillingAnswer) billing() *sidecarTeamBilling {
	if self.Team == nil {
		return nil
	}
	billing := &sidecarTeamBilling{team: *self.Team, paymentDue: self.PaymentDue, notForSale: self.NotForSale, move: self.Move, seatStorageByteCount: max(0, self.SeatStorageByteCount)}
	for _, row := range self.Subscriptions {
		if row != nil {
			billing.subscriptions = append(billing.subscriptions, sidecarTeamSubscription{
				market: row.Market, term: row.Term, seats: row.Seats, nextSeats: row.NextSeats, renews: row.Renews,
				endMillis: row.EndTime.UnixMilli(), metered: row.Metered, ended: row.Ended,
			})
		}
	}
	if seats := self.Seats; seats != nil {
		billing.seats = &sidecarTeamPlanSeats{
			paid: seats.Paid, used: seats.Used, waiting: seats.Waiting, next: seats.Next, least: seats.Least, most: seats.Most, fixed: seats.Fixed,
			storageByteCount: max(0, seats.StorageBytes),
		}
		for _, member := range seats.WaitingMembers {
			if member != nil {
				billing.seats.members = append(billing.seats.members, sidecarTeamWaitingMember{
					memberId: member.MemberId, email: sidecarViewLine(member.Email), waitMillis: member.WaitTime.UnixMilli(),
				})
			}
		}
	}
	if offer := self.Offer; offer != nil && 0 < offer.FirstSeats {
		billing.firstSeats = offer.FirstSeats
		for _, row := range offer.Web {
			if row == nil || row.Term != SidecarTeamTermMonth && row.Term != SidecarTeamTermYear || billing.webOffer(row.Term) != nil {
				continue
			}
			web := sidecarTeamWebOffer{
				term: row.Term, firstSeatCents: sidecarTeamCentsOf(row.FirstSeatsUsd), seatCents: sidecarTeamCentsOf(row.SeatUsd),
				transferTibCents: sidecarTeamCentsOf(row.TransferOverageUsdPerTib),
			}
			if 0 < web.firstSeatCents && 0 < web.seatCents {
				billing.web = append(billing.web, web)
			}
		}
		for _, row := range offer.StoreProducts {
			if row != nil && row.ProductId != "" && 0 < row.Seats && (row.Term == SidecarTeamTermMonth || row.Term == SidecarTeamTermYear) {
				billing.store = append(billing.store, sidecarTeamStoreOffer{term: row.Term, productId: row.ProductId, seats: row.Seats})
			}
		}
	}
	for _, row := range self.Pro {
		if row != nil {
			pro := sidecarTeamPlanPro{market: row.Market, personEnds: row.PersonEnds}
			if row.CreditUsd != nil {
				pro.creditKnown, pro.creditCents = true, sidecarTeamCentsOf(*row.CreditUsd)
			}
			billing.pros = append(billing.pros, pro)
		}
	}
	return billing
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) billing(ctx context.Context) (*sidecarTeamBilling, error) {
	networkId := self.networkId()
	body, err := self.api.teamBilling(ctx)
	if err != nil {
		return nil, sidecarTeamJoinError(err, SidecarTeamErrorFailed)
	}
	answer := &sidecarTeamBillingAnswer{}
	if json.Unmarshal(body, answer) == nil {
		if billing := answer.billing(); billing != nil {
			self.api.teamPlanRead(networkId, billing.on())
			return billing, nil
		}
	}
	return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) create(ctx context.Context) (*sidecarTeamSecret, error) {
	result := &struct {
		NetworkId *Id                     `json:"network_id"`
		ByJwt     string                  `json:"by_jwt"`
		Error     *sidecarTeamJoinRefusal `json:"error"`
	}{}
	sent := ""
	if err := self.post(ctx, func(ctx context.Context, requestBody []byte) ([]byte, error) {
		sent = self.api.networkCredential()
		return self.api.teamCreate(ctx, requestBody)
	}, &struct{}{}, result); err != nil {
		return nil, err
	}
	switch {
	case result.Error != nil && result.Error.Code == "already_team":
		// this person's other device did it, or an answer of ours was lost
		return nil, nil
	case result.Error != nil:
		return nil, result.Error.err()
	case result.NetworkId == nil:
		return nil, &sidecarTeamError{code: SidecarTeamErrorUnknown}
	}
	if result.ByJwt == "" || self.api.keepRenewedNetworkCredential(sent, result.ByJwt) && runtime.GOOS != "js" {
		return nil, nil
	}
	// a page keeps its sign-in itself
	return newSidecarTeamSecret([]byte(result.ByJwt)), nil
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) checkout(ctx context.Context, term string, seats int64) (string, error) {
	result := &struct {
		CheckoutUrl string                  `json:"checkout_url"`
		Error       *sidecarTeamPlanRefusal `json:"error"`
	}{}
	if err := self.post(ctx, self.api.teamCheckout, &struct {
		Term  string `json:"term"`
		Seats int64  `json:"seats"`
	}{Term: term, Seats: seats}, result); err != nil {
		return "", err
	}
	switch {
	case result.Error != nil:
		return "", result.Error.err()
	case !sidecarComputeUrlOpens(result.CheckoutUrl):
		return "", &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return result.CheckoutUrl, nil
}

type sidecarTeamPlanRefusal struct {
	sidecarTeamJoinRefusal
	MinSeats int64 `json:"min_seats"`
}

func (self *sidecarTeamPlanRefusal) err() error {
	refusal := &sidecarTeamPlanError{sidecarTeamError: &sidecarTeamError{}, minSeats: max(self.MinSeats, 0)}
	errors.As(self.sidecarTeamJoinRefusal.err(), &refusal.sidecarTeamError)
	return refusal
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) quote(ctx context.Context, seats int64) (*sidecarTeamSeatQuote, error) {
	result := &struct {
		Quote *sidecarTeamSeatQuote   `json:"quote"`
		Error *sidecarTeamPlanRefusal `json:"error"`
	}{}
	if err := self.post(ctx, self.api.teamSeatsQuote, &struct {
		Seats int64 `json:"seats"`
	}{Seats: seats}, result); err != nil {
		return nil, err
	}
	switch {
	case result.Error != nil:
		return nil, result.Error.err()
	case result.Quote == nil || result.Quote.Seats != seats || result.Quote.AmountNow < 0 || 0 < result.Quote.AmountNow && result.Quote.Currency == "":
		// the price of something else is none
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return result.Quote, nil
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) setSeats(ctx context.Context, quote *sidecarTeamSeatQuote) error {
	result := &struct {
		Seats int64                   `json:"seats"`
		Error *sidecarTeamPlanRefusal `json:"error"`
	}{}
	if err := self.post(ctx, self.api.teamSeats, &struct {
		Seats         int64  `json:"seats"`
		FromSeats     int64  `json:"from_seats"`
		FromNextSeats int64  `json:"from_next_seats"`
		AmountNow     int64  `json:"amount_now"`
		Currency      string `json:"currency"`
		ProrationTime int64  `json:"proration_time,omitempty"`
	}{
		Seats: quote.Seats, FromSeats: quote.FromSeats, FromNextSeats: quote.FromNextSeats, AmountNow: quote.AmountNow, Currency: quote.Currency,
		ProrationTime: quote.ProrationTime,
	}, result); err != nil {
		return err
	}
	switch {
	case result.Error != nil:
		return result.Error.err()
	case result.Seats <= 0:
		return &sidecarTeamError{code: SidecarTeamErrorUnknown}
	}
	return nil
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) report(ctx context.Context, api *Api, market string, purchaseJson string) (status string, finalize string, err error) {
	if api == nil {
		api = self.api
	}
	return sidecarTeamStoreReport(ctx, api, market, purchaseJson)
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) managePage(ctx context.Context) (string, error) {
	return sidecarComputeStripePage(ctx, self.api)
}

// See sidecarTeamPlanSource.
func (self *sidecarTeamPlanApiSource) networkId() string {
	networkId, ok := credentialNetworkId(self.api.networkCredential())
	if !ok || networkId == (connect.Id{}) {
		return ""
	}
	return networkId.String()
}
