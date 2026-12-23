//go:build !ios_extension && !js

package sdk

// A team's bought seats in the app (DESIGN.md 20.9's Seats on GitHub's model; owner decisions 911, 929; PAY-6): what
// the Team holds, who waits for a seat, and adding and removing them, over the server's routes with the person's own
// sign-in (api_team.go). Every answer is an action's (sidecar_team_actions.go).
//
//	Seats()             GET /network/team-seats, an Owner's, an Admin's or a Billing admin's: the seats paid, renewing
//	                    and held, how many joins wait and, for an Owner or an Admin, who, with whether this person
//	                    invited them; whether the person may add a seat (may_approve), what one costs a month
//	                    (seat_usd), and whether the team can buy one here (sold)
//	QuoteSeats(json)    {"seats"}: what that many more seats cost now, prorated to period_end_millis, and what they add to
//	                    each renewal. It charges nothing. The Owner's or a Billing admin's, as the two below
//	ApproveSeats(json)  {"order_id"}: buys the quote the person read and confirmed, charged at once, and lets in the joins
//	                    that wait. Sent again after a failure of the network, it charges once
//	RemoveSeats(json)   {"seats", "renews"}: stops that many seats, which nobody holds, renewing at the period's end;
//	                    renews is what Seats answered, so a second press removes nothing twice
//	CheckoutSeats(json) {"seats", "ui_mode", "redirect_on_completion"}: where Seats answered checkout, the Stripe
//	                    Checkout of the team's first further seats, answered as Checkout's is; the Owner's or a
//	                    Billing admin's too
//
// Invite's answer says seats_full where the person it invites will wait, and AcceptInvite's waiting_for_seat where the
// joining person does, each with the roles that add a seat (approver_roles). A team a store bills buys its first further
// seats by CheckoutSeats and the rest by a quote. One bought by x402 adds its seats there: the server refuses it here
// with seats_not_sold.

import (
	"context"
	"time"
)

// A join that waits for a seat.
type sidecarTeamSeatWait struct {
	MemberId *Id    `json:"member_id"`
	Email    string `json:"email,omitempty"`
	// This person invited it, so this app asks for the seat.
	Mine bool `json:"mine,omitempty"`
	// An admin still admits and invites the person once a seat is free (§7.6).
	NeedsAdmission bool  `json:"needs_admission,omitempty"`
	CreateMillis   int64 `json:"create_millis"`
}

// The team's seats as an answer holds them.
type sidecarTeamSeatsState struct {
	// The seats paid now, 0 for a team held to none; those of them that renew; and the members holding one.
	Paid   int64 `json:"paid"`
	Renews int64 `json:"renews"`
	Used   int64 `json:"used"`
	// Of Paid, the plan's own and those bought past them.
	Included int64 `json:"included"`
	Further  int64 `json:"further"`
	// The end of the period the further seats are paid to; 0 for none.
	PeriodEndMillis int64                  `json:"period_end_millis,omitempty"`
	WaitingCount    int64                  `json:"waiting_count"`
	Waiting         []*sidecarTeamSeatWait `json:"waiting,omitempty"`
	MoreWaiting     bool                   `json:"more_waiting,omitempty"`
}

// The team's seats as the routes answer them.
type sidecarTeamSeatsWire struct {
	Paid          int64      `json:"paid"`
	Renews        int64      `json:"renews"`
	Used          int64      `json:"used"`
	Included      int64      `json:"included"`
	Further       int64      `json:"further"`
	PeriodEndTime *time.Time `json:"period_end_time"`
	WaitingCount  int64      `json:"waiting_count"`
	Waiting       []*struct {
		MemberId       *Id        `json:"member_id"`
		Email          string     `json:"email"`
		InviterUserId  *Id        `json:"inviter_user_id"`
		NeedsAdmission bool       `json:"needs_admission"`
		CreateTime     *time.Time `json:"create_time"`
	} `json:"waiting"`
	MoreWaiting bool `json:"more_waiting"`
}

// The app's shape of a route's seats, whose waits name userId's own; nil for none.
func (self *sidecarTeamSeatsWire) state(userId *Id) *sidecarTeamSeatsState {
	if self == nil {
		return nil
	}
	state := &sidecarTeamSeatsState{
		Paid: self.Paid, Renews: self.Renews, Used: self.Used, Included: self.Included, Further: self.Further,
		PeriodEndMillis: sidecarTeamMillis(self.PeriodEndTime), WaitingCount: self.WaitingCount, MoreWaiting: self.MoreWaiting,
	}
	for _, wait := range self.Waiting {
		if wait == nil || wait.MemberId == nil {
			continue
		}
		state.Waiting = append(state.Waiting, &sidecarTeamSeatWait{
			MemberId: wait.MemberId, Email: wait.Email, NeedsAdmission: wait.NeedsAdmission, CreateMillis: sidecarTeamMillis(wait.CreateTime),
			Mine: userId != nil && wait.InviterUserId != nil && wait.InviterUserId.id == userId.id,
		})
	}
	return state
}

// The user the Api's credential names, nil for none.
func (self *SidecarTeam) credentialUserId() *Id {
	credential, refusal := self.credentialOf(self.currentApi())
	if refusal != nil {
		return nil
	}
	return sidecarTeamCredentialOf(credential).userId
}

type sidecarTeamSeatsAnswer struct {
	sidecarTeamRefusal
	Seats *sidecarTeamSeatsState `json:"seats,omitempty"`
	// What one further seat costs, in USD a month, and whether the team can buy one here now.
	SeatUsd float64 `json:"seat_usd,omitempty"`
	Sold    bool    `json:"sold"`
	// The next seat is bought by CheckoutSeats, not by a quote.
	Checkout bool `json:"checkout,omitempty"`
	// The person may add and remove seats, and the roles that may.
	MayApprove    bool     `json:"may_approve"`
	ApproverRoles []string `json:"approver_roles,omitempty"`
}

// The team's seats and who waits for one (the file's comment).
func (self *SidecarTeam) Seats() (string, error) {
	return traceWithReturnError(func() (string, error) {
		result := &struct {
			Seats         *sidecarTeamSeatsWire `json:"seats"`
			SeatUsd       float64               `json:"seat_usd"`
			Sold          bool                  `json:"sold"`
			Checkout      bool                  `json:"checkout"`
			MayApprove    bool                  `json:"may_approve"`
			ApproverRoles []string              `json:"approver_roles"`
		}{}
		answer := &sidecarTeamSeatsAnswer{}
		userId := self.credentialUserId()
		ctx, cancel := self.callCtx()
		defer cancel()
		if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
			return api.teamSeats(ctx)
		}, result); refusal != nil {
			return self.answer(answer, refusal)
		}
		answer.Seats = result.Seats.state(userId)
		answer.SeatUsd, answer.Sold, answer.Checkout = result.SeatUsd, result.Sold, result.Checkout
		answer.MayApprove, answer.ApproverRoles = result.MayApprove, result.ApproverRoles
		return self.answer(answer, nil)
	})
}

type sidecarTeamSeatQuoteAnswer struct {
	sidecarTeamRefusal
	// What ApproveSeats takes, and until when it may.
	OrderId      *Id   `json:"order_id,omitempty"`
	ExpireMillis int64 `json:"expire_millis,omitempty"`
	Seats        int64 `json:"seats,omitempty"`
	// Charged at the approval, and added to each renewal, in US cents.
	AmountCents     int64 `json:"amount_cents"`
	RenewCents      int64 `json:"renew_cents"`
	PeriodEndMillis int64 `json:"period_end_millis,omitempty"`
}

// What more seats cost (the file's comment).
func (self *SidecarTeam) QuoteSeats(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Seats int64 `json:"seats"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamSeatQuoteAnswer{}
		if request.Seats < 1 {
			return self.answer(answer, sidecarTeamRequestRefusal("a quote names 1 seat or more"))
		}
		result := &struct {
			OrderId       *Id                    `json:"order_id"`
			ExpireTime    *time.Time             `json:"expire_time"`
			Seats         int64                  `json:"seats"`
			AmountCents   int64                  `json:"amount_cents"`
			RenewCents    int64                  `json:"renew_cents"`
			PeriodEndTime *time.Time             `json:"period_end_time"`
			Error         *sidecarTeamRouteError `json:"error"`
		}{}
		if refusal := self.seatAct(request, (*Api).teamSeatQuote, result, &result.Error); refusal != nil {
			return self.answer(answer, refusal)
		}
		if result.OrderId == nil {
			return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer carried no quote: ask again"})
		}
		answer.OrderId, answer.ExpireMillis, answer.Seats = result.OrderId, sidecarTeamMillis(result.ExpireTime), result.Seats
		answer.AmountCents, answer.RenewCents, answer.PeriodEndMillis = result.AmountCents, result.RenewCents, sidecarTeamMillis(result.PeriodEndTime)
		return self.answer(answer, nil)
	})
}

type sidecarTeamSeatApproveAnswer struct {
	sidecarTeamRefusal
	Seats *sidecarTeamSeatsState `json:"seats,omitempty"`
	// The waiting joins it let in.
	LetInCount int `json:"let_in_count,omitempty"`
}

// Buys a quote's seats (the file's comment).
func (self *SidecarTeam) ApproveSeats(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			OrderId *Id `json:"order_id"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamSeatApproveAnswer{}
		if request.OrderId == nil {
			return self.answer(answer, sidecarTeamRequestRefusal("an approval names its quote's order_id"))
		}
		result := &struct {
			Paid       bool                   `json:"paid"`
			Seats      *sidecarTeamSeatsWire  `json:"seats"`
			LetInCount int                    `json:"let_in_count"`
			Error      *sidecarTeamRouteError `json:"error"`
		}{}
		userId := self.credentialUserId()
		if refusal := self.seatAct(request, (*Api).teamSeatApprove, result, &result.Error); refusal != nil {
			return self.answer(answer, refusal)
		}
		if !result.Paid {
			return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer does not say that the seats were bought: approve again to check"})
		}
		answer.Seats, answer.LetInCount = result.Seats.state(userId), result.LetInCount
		self.Refresh()
		return self.answer(answer, nil)
	})
}

// The Stripe Checkout of the team's first further seats (the file's comment).
func (self *SidecarTeam) CheckoutSeats(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Seats                int64  `json:"seats"`
			UiMode               string `json:"ui_mode,omitempty"`
			RedirectOnCompletion string `json:"redirect_on_completion,omitempty"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		if request.Seats < 1 {
			return self.answer(&sidecarTeamCheckoutAnswer{}, sidecarTeamRequestRefusal("a checkout names 1 seat or more"))
		}
		return self.openCheckout(request, (*Api).teamSeatCheckout)
	})
}

type sidecarTeamSeatRemoveAnswer struct {
	sidecarTeamRefusal
	Seats *sidecarTeamSeatsState `json:"seats,omitempty"`
}

// Stops seats renewing (the file's comment).
func (self *SidecarTeam) RemoveSeats(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &struct {
			Seats  int64 `json:"seats"`
			Renews int64 `json:"renews"`
		}{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamSeatRemoveAnswer{}
		if request.Seats < 1 || request.Renews < request.Seats {
			return self.answer(answer, sidecarTeamRequestRefusal("a removal names 1 seat or more, and the renewing seats it was read from"))
		}
		result := &struct {
			Removed bool                   `json:"removed"`
			Seats   *sidecarTeamSeatsWire  `json:"seats"`
			Error   *sidecarTeamRouteError `json:"error"`
		}{}
		userId := self.credentialUserId()
		if refusal := self.seatAct(request, (*Api).teamSeatRemove, result, &result.Error); refusal != nil {
			return self.answer(answer, refusal)
		}
		if !result.Removed {
			return self.answer(answer, &sidecarTeamRefusal{Code: sidecarTeamCodeError, Message: "the answer does not say that the seats were removed: read them again"})
		}
		answer.Seats = result.Seats.state(userId)
		self.Refresh()
		return self.answer(answer, nil)
	})
}

// Sends one seat request and decodes its answer into result, whose error object routeError points at.
func (self *SidecarTeam) seatAct(request any, route func(api *Api, ctx context.Context, requestBody []byte) ([]byte, error), result any, routeError **sidecarTeamRouteError) *sidecarTeamRefusal {
	body, err := sidecarTeamBody(request)
	if err != nil {
		return sidecarTeamRequestRefusal("the seat request could not be encoded")
	}
	ctx, cancel := self.callCtx()
	defer cancel()
	if refusal := self.call(ctx, func(ctx context.Context, api *Api) ([]byte, error) {
		return route(api, ctx, body)
	}, result); refusal != nil {
		return refusal
	}
	if *routeError != nil {
		return self.routeRefusal(*routeError)
	}
	return nil
}
