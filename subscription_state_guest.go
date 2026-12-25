//go:build !sidecar_page

package sdk

// When a guest, a network with no way to sign in, is asked to add one (owner,
// 2026-12-22: "Pay first, sign-in after", for every way to pay).
//
//   - before_payment: the server doesn't take a guest's payment yet (it does
//     not send guest_can_pay). The app asks before it opens a payment, as it
//     always did. An app that is ahead of the server asks first too.
//   - after_payment: the guest holds something they paid for
//     (paid_without_sign_in). The app asks right after the payment and again
//     at every start until a sign-in is added. Each time the user can put it
//     off, until the next start (SubscriptionStateTracker.PutOffGuestSignIn).
//   - "": nothing to ask.
//
// An email or phone counts only once its code was entered. When one was added
// and its code never was, the request opens on the code of that address
// (GuestSignInCodeUserAuth), not on the choice of a sign-in again.
//
// js/src/utils/subscription_state.ts is the TypeScript twin, and
// js/test/guest_sign_in_vectors.json holds the vectors both replay.

const (
	// ask before opening a payment
	GuestSignInBeforePayment = "before_payment"
	// ask now: the guest has paid
	GuestSignInAfterPayment = "after_payment"
)

// The localizations keys of the request after a payment: GuestSignInTitle is
// its title and its button.
const (
	GuestSignInTitle  = "add_a_sign_in_method"
	GuestSignInBody   = "guest_paid_add_sign_in_body"
	GuestSignInPutOff = "not_now"
)

// The localizations keys of the question before a guest that has paid signs
// out (SubscriptionStateTracker.AsksBeforeSignOut). Its first button is
// GuestSignInTitle and opens what the request opens; closing it keeps the user
// signed in.
const (
	GuestSignOutTitle  = "guest_paid_sign_out_title"
	GuestSignOutBody   = "guest_paid_sign_out_body"
	GuestSignOutAnyway = "guest_paid_sign_out_anyway"
)

// GuestSignInCodeUserAuth is the email or phone of the account whose code is
// still to be entered, "" for none: the network has paid, it is no guest any
// more, and yet nothing signs back in to it (paid_without_sign_in), so every
// email and phone it has is one added without its code. The app sends a code to
// it and asks for that, where it would ask for a sign-in.
func GuestSignInCodeUserAuth(balance *SubscriptionBalanceResult, user *NetworkUser) string {
	if balance == nil || !balance.PaidWithoutSignIn || balance.Guest || user == nil || user.UserAuths == nil {
		return ""
	}
	for i := 0; i < user.UserAuths.Len(); i += 1 {
		if userAuth := user.UserAuths.Get(i); userAuth != nil && userAuth.UserAuth != "" {
			return userAuth.UserAuth
		}
	}
	return ""
}

// GuestSignInFor is when the balance's network is asked to add a sign-in
// (GuestSignIn*), "" for never. "" while the balance is not read.
func GuestSignInFor(balance *SubscriptionBalanceResult) string {
	switch {
	case balance == nil:
		return ""
	case balance.PaidWithoutSignIn:
		return GuestSignInAfterPayment
	case balance.Guest && !balance.GuestCanPay:
		return GuestSignInBeforePayment
	}
	return ""
}
