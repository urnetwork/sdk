//go:build !ios_extension

package sdk

// sidecar_compute_plans_button.go -- the one button of a plan sheet and of an enclave's
// start: what it does, whether it can be pressed, and what pressing it agrees to.

// What the button does (SidecarComputeButton.Act). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarComputeActNone = ""
	// buy the chosen plan
	SidecarComputeActPlan = "buy_plan"
	// buy the credits: a checkout page or a coin's invoice
	SidecarComputeActCredits = "buy_credits"
	// a new invoice in place of one that expired
	SidecarComputeActQuote = "new_quote"
	// ask those who may buy
	SidecarComputeActRequest = "request"
	// add a way to sign in, after which the payment goes on
	SidecarComputeActSignIn = "add_sign_in"
	// sign in to the account again, after which the payment goes on
	SidecarComputeActAccountSignIn = "account_sign_in"
	// open the checkout page again
	SidecarComputeActPage = "open_page"
	// read what is missing again
	SidecarComputeActRetry = "retry"
	// read whether a payment that was begun went through. It never pays, and
	// nothing is sold on the sheet until it is known or PayAgain: a quiet button,
	// with Done as the main one
	SidecarComputeActCheck = "check"
)

// Whether the button can be pressed (SidecarComputeButton.State).
const (
	SidecarComputeButtonReady = "ready"
	// it was pressed and its work runs
	SidecarComputeButtonBusy = "busy"
	// it can't be, and Reason says why
	SidecarComputeButtonOff = "off"
)

// More reasons of the button, beside those of a plan (SidecarComputeReason*).
const (
	// the plans or the store's prices are being read
	SidecarComputeReasonLoading = "loading"
	// the request was sent
	SidecarComputeReasonSent = "sent"
	// no amount of credits is on sale here
	SidecarComputeReasonNoCredits = "no_credits"
)

// The button of the open sheet.
type sidecarComputeButton struct {
	act        string
	state      string
	reason     string
	offerId    string
	nanoUsd    int64
	storePrice string
	// pressing it charges at once, with no page or store sheet between
	chargesNow bool
	// pressing it asks a guest for a sign-in, and the payment follows
	signInFirst bool
	// pressing it asks for the account's own sign-in, and the payment follows
	accountSignInFirst bool
}

type SidecarComputeButton struct {
	// SidecarComputeAct*, "" for no button
	Act string `json:"act"`
	// SidecarComputeButton*
	State string `json:"state"`
	// Why it is off (SidecarComputeReason*).
	Reason string `json:"reason"`
	// What pressing it agrees to, handed back with Proceed.
	OfferId string `json:"offer_id"`
	// The price to show on it, 0 for none.
	NanoUsd    int64  `json:"nano_usd"`
	StorePrice string `json:"store_price"`
	// Pressing it charges at once: say so before it is pressed.
	ChargesNow bool `json:"charges_now"`
	// The network is a guest's, and pressing it asks for a sign-in, after which
	// the same payment goes on by itself: say why before it is pressed.
	SignInFirst bool `json:"sign_in_first"`
	// Only the account's own sign-in buys for this network, and none is held here.
	// Pressing it asks for one (SidecarComputeHandoffAccountSignIn), after which the
	// same payment goes on by itself: say why before it is pressed.
	AccountSignInFirst bool `json:"account_sign_in_first"`
}

func (self *sidecarComputeButton) snapshot() *SidecarComputeButton {
	return &SidecarComputeButton{
		Act: self.act, State: self.state, Reason: self.reason, OfferId: self.offerId, NanoUsd: self.nanoUsd,
		StorePrice: self.storePrice, ChargesNow: self.chargesNow, SignInFirst: self.signInFirst, AccountSignInFirst: self.accountSignInFirst,
	}
}
