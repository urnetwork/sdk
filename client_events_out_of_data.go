//go:build !sidecar_page

package sdk

import (
	"slices"
	"strings"
)

// The out-of-data upsell and the data and plan alerts (owner 2026-12-15):
// what each app shows when the account runs out of data, or is about to, and
// when a year of Pro that does not renew on its own is about to end.
//
//   - A free account out of today's free data is offered Pro first: the
//     welcome offer when the network has one it can redeem (issued at that
//     moment from OfferSurfaceOutOfData when it never had one), else the
//     regular trial. A Pro account out of its plan's data is offered data.
//   - The low-data banner: a free account with at most 20% of today's free
//     data left.
//   - The Pro-ending banner: a year of Pro that does not renew on its own,
//     from 14 days before its end.
//
// The events carry no experiment, and the names and props are a closed set in
// the server schema (server model/onboarding_event_schema.go). An app sends
// them best-effort: a refusal never blocks the screen.

// Event names.
const (
	// the low-data banner showed
	EventAlertDataLowShown = "alert.data_low.shown"
	// the Pro-ending banner showed
	EventAlertProEndingShown = "alert.pro_ending.shown"
	// the out-of-data screen showed
	EventUpsellOutOfDataShown = "upsell.out_of_data.shown"
	// the out-of-data screen's action was tapped
	EventUpsellOutOfDataTapped = "upsell.out_of_data.tapped"
)

// The account's plan when it ran out (upsell.out_of_data.* plan).
const (
	UpsellPlanFree = "free"
	UpsellPlanPro  = "pro"
)

// What the out-of-data screen offers (upsell.out_of_data.* offer).
const (
	// the welcome offer, for a free account whose network can redeem one
	UpsellOfferWelcome = "welcome"
	// the regular trial at the regular price, for a free account
	UpsellOfferTrial = "trial"
	// data, for a Pro account
	UpsellOfferData = "data"
)

var upsellPlans = []string{
	UpsellPlanFree,
	UpsellPlanPro,
}

var upsellOffers = []string{
	UpsellOfferWelcome,
	UpsellOfferTrial,
	UpsellOfferData,
}

// The low-data banner showed: a free account with at most 20% of today's free
// data left.
func NewAlertDataLowShownEvent() *ClientEvent {
	return newClientEvent(EventAlertDataLowShown)
}

// The Pro-ending banner showed: a year of Pro that does not renew on its own,
// from 14 days before its end.
func NewAlertProEndingShownEvent() *ClientEvent {
	return newClientEvent(EventAlertProEndingShown)
}

// The out-of-data screen showed. plan is one of the UpsellPlan* values and
// offer one of the UpsellOffer* values. Nil when either is outside its set:
// the server requires both and would refuse the event.
func NewUpsellOutOfDataShownEvent(plan string, offer string) *ClientEvent {
	return newUpsellOutOfDataEvent(EventUpsellOutOfDataShown, plan, offer)
}

// The out-of-data screen's action was tapped, with the props of its
// NewUpsellOutOfDataShownEvent. Nil when plan or offer is outside its set.
func NewUpsellOutOfDataTappedEvent(plan string, offer string) *ClientEvent {
	return newUpsellOutOfDataEvent(EventUpsellOutOfDataTapped, plan, offer)
}

func newUpsellOutOfDataEvent(name string, plan string, offer string) *ClientEvent {
	plan = strings.TrimSpace(plan)
	offer = strings.TrimSpace(offer)
	if !slices.Contains(upsellPlans, plan) || !slices.Contains(upsellOffers, offer) {
		return nil
	}
	return newClientEvent(name).setString("plan", plan).setString("offer", offer)
}
