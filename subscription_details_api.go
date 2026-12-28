//go:build !sidecar_page

package sdk

// GET /subscription/details: one entry per store billing the network, with
// the window it bought, whether the store renews it, and the store's free
// trial while the network is in one (its end and what the store charges
// then). The subscription state (subscription_state.go) reads the trial from
// it; ur.io's Manage subscription reads the rest.

import (
	"encoding/json"
	"fmt"

	"github.com/urnetwork/connect"
)

type SubscriptionDetailsCallback connect.ApiCallback[*SubscriptionDetailsResult]

type SubscriptionDetailsResult struct {
	// one entry per store, a list because gomobile binds no slice of structs
	Subscriptions *SubscriptionDetailList `json:"subscriptions,omitempty"`
	// the Stripe billing portal can open for the network
	HasStripeCustomer bool   `json:"has_stripe_customer"`
	UpdateTime        string `json:"update_time"`
}

// A store billing the network (SubscriptionDetailsResult.Subscriptions).
type SubscriptionDetail struct {
	// stripe | apple | google | solana | monero | zcash | bittensor | bitcoin |
	// ethereum | manual | x402 | gamma | gift | ""
	Store string `json:"store"`
	// the wire plan value ("supporter"); the ui names it Pro
	Plan string `json:"plan"`
	// yearly | monthly | "" when the store did not say
	Cadence string `json:"cadence"`
	// the active window, RFC 3339; EndTime is the expiry, or the next renewal
	// when the store renews
	StartTime string `json:"start_time"`
	EndTime   string `json:"end_time"`
	// the store renews it; meaningful only when AutoRenewKnown (the server
	// sends null when the store lookup failed)
	AutoRenew      bool `json:"auto_renew"`
	AutoRenewKnown bool `json:"auto_renew_known"`
	// the store lets the current period run out and bills no more
	CancelAtPeriodEnd bool `json:"cancel_at_period_end"`
	// POST /subscription/cancel works for this entry (Stripe only)
	CanCancel bool `json:"can_cancel"`
	// where the customer manages it when the app cannot (App Store, Play)
	ManageUrl string `json:"manage_url"`
	// the store handle, for support
	TransactionId string `json:"transaction_id,omitempty"`
	// a one-time crypto year's coin
	CryptoAsset string `json:"crypto_asset,omitempty"`
	// the store retries a payment that did not go through
	PastDue bool `json:"past_due"`
	// the failing payment's Stripe-hosted page
	PaymentUrl string `json:"payment_url,omitempty"`
	// a card month bought beside other paid time, until its own days end: a
	// change to yearly costs the full price and starts after them. false from
	// an older server
	PaidAhead bool `json:"paid_ahead,omitempty"`
	// the store's free trial while the entry is in it; nil otherwise, and from
	// an older server
	Trial *SubscriptionTrial `json:"trial,omitempty"`
}

// The wire shape of SubscriptionDetail: auto_renew is a nullable bool, which
// gomobile cannot bind, and auto_renew_known is what this sdk adds for it when
// it encodes a detail itself (the c abi carries data as this json).
type subscriptionDetailJson struct {
	Store             string             `json:"store"`
	Plan              string             `json:"plan"`
	Cadence           string             `json:"cadence"`
	StartTime         string             `json:"start_time"`
	EndTime           string             `json:"end_time"`
	AutoRenew         *bool              `json:"auto_renew"`
	AutoRenewKnown    *bool              `json:"auto_renew_known"`
	CancelAtPeriodEnd bool               `json:"cancel_at_period_end"`
	CanCancel         bool               `json:"can_cancel"`
	ManageUrl         string             `json:"manage_url"`
	TransactionId     string             `json:"transaction_id,omitempty"`
	CryptoAsset       string             `json:"crypto_asset,omitempty"`
	PastDue           bool               `json:"past_due"`
	PaymentUrl        string             `json:"payment_url,omitempty"`
	PaidAhead         bool               `json:"paid_ahead,omitempty"`
	Trial             *SubscriptionTrial `json:"trial,omitempty"`
}

// Reads the server's nullable auto_renew into AutoRenew and AutoRenewKnown,
// and a detail this sdk encoded by its own auto_renew_known.
func (self *SubscriptionDetail) UnmarshalJSON(b []byte) error {
	var wire subscriptionDetailJson
	if err := json.Unmarshal(b, &wire); err != nil {
		return err
	}
	*self = SubscriptionDetail{
		Store:             wire.Store,
		Plan:              wire.Plan,
		Cadence:           wire.Cadence,
		StartTime:         wire.StartTime,
		EndTime:           wire.EndTime,
		CancelAtPeriodEnd: wire.CancelAtPeriodEnd,
		CanCancel:         wire.CanCancel,
		ManageUrl:         wire.ManageUrl,
		TransactionId:     wire.TransactionId,
		CryptoAsset:       wire.CryptoAsset,
		PastDue:           wire.PastDue,
		PaymentUrl:        wire.PaymentUrl,
		PaidAhead:         wire.PaidAhead,
		Trial:             wire.Trial,
	}
	if wire.AutoRenew != nil {
		self.AutoRenew = *wire.AutoRenew
		self.AutoRenewKnown = true
	}
	if wire.AutoRenewKnown != nil {
		self.AutoRenewKnown = *wire.AutoRenewKnown
	}
	return nil
}

// A store's free trial (SubscriptionDetail.Trial).
type SubscriptionTrial struct {
	// when the free period ends, RFC 3339: the store charges Price then,
	// unless renewal is off
	EndTime string `json:"end_time"`
	// what the store charges then for the first period; nil when it did not
	// say
	Price *SubscriptionPrice `json:"price,omitempty"`
}

// An amount of money, exactly.
type SubscriptionPrice struct {
	// millionths of the currency's unit (39.99 is 39990000)
	AmountMicros int64 `json:"amount_micros"`
	// ISO 4217, upper case
	Currency string `json:"currency"`
}

type SubscriptionDetailList struct {
	exportedList[*SubscriptionDetail]
}

func NewSubscriptionDetailList() *SubscriptionDetailList {
	return &SubscriptionDetailList{
		exportedList: *newExportedList[*SubscriptionDetail](),
	}
}

func (self *Api) SubscriptionDetails(callback SubscriptionDetailsCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/subscription/details", self.apiUrl),
			self.GetByJwt(),
			&SubscriptionDetailsResult{},
			callback,
		)
	})
}
