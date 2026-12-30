package sdk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Waits for a callback's result, up to a bound that covers the resend of a
// request whose connection closed: a bound, not a timing.
func moneyTestAwait[R any](t *testing.T, results chan connect.ApiCallbackResult[R], what string) connect.ApiCallbackResult[R] {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(30 * time.Second):
		t.Fatalf("%s never answered", what)
		panic("unreachable")
	}
}

// A call of TestApiMoneyOperationCarriesItsOwnKey: the route it requests, and
// the call.
type apiMoneyOperationTestCase struct {
	path string
	call func(api *Api) error
}

// Each call of a payment start, a purchase report or a money request of the
// network is one operation, a user's action, with an idempotency key of its
// own (connect.NewIdempotentOperation). A request of the call whose
// connection closed with the answer lost is sent again with the call's key,
// by the transport or by the call while its outcome is unknown, so a server
// that deduplicates runs it once. The user trying again is a new operation
// with a new key, even after a call that got no final answer (a server
// error): the key is never inferred from the request's url and body. Uses
// the helpers of api_idempotency_test.go and api_network_credential_test.go.
func TestApiMoneyOperationCarriesItsOwnKey(t *testing.T) {
	ctx := context.Background()
	for _, c := range append([]apiMoneyOperationTestCase{
		{
			path: "/stripe/payment-intent",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*StripeCreatePaymentIntentResult](ctx)
				api.CreateStripePaymentIntent(&StripeCreatePaymentIntentArgs{}, callback)
				return moneyTestAwait(t, results, "the payment intent").Error
			},
		},
		{
			path: "/stripe/create-checkout-session",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*StripeCreateCheckoutSessionResult](ctx)
				api.CreateStripeCheckoutSession(&StripeCreateCheckoutSessionArgs{ItemId: "pro_monthly"}, callback)
				return moneyTestAwait(t, results, "the checkout session").Error
			},
		},
		{
			path: "/subscription/stripe/payment-sheet",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*StripePaymentSheetResult](ctx)
				api.StripePaymentSheet(&StripePaymentSheetArgs{Plan: "monthly"}, callback)
				return moneyTestAwait(t, results, "the payment sheet").Error
			},
		},
		{
			path: "/subscription/stripe/trial-answer",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*StripeTrialAnswerResult](ctx)
				api.StripeTrialAnswer(&StripeTrialAnswerArgs{SubscriptionId: "sub_synthetic", Subscribe: true}, callback)
				return moneyTestAwait(t, results, "the trial answer").Error
			},
		},
		{
			path: "/wallet/circle-init",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*WalletCircleInitResult](ctx)
				api.WalletCircleInit(callback)
				return moneyTestAwait(t, results, "the wallet initialization").Error
			},
		},
		{
			path: "/subscription/create-payment-id",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*SubscriptionCreatePaymentIdResult](ctx)
				api.SubscriptionCreatePaymentId(&SubscriptionCreatePaymentIdArgs{}, callback)
				return moneyTestAwait(t, results, "the payment id").Error
			},
		},
		{
			path: "/solana/payment-intent",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*SolanaPaymentIntentResult](ctx)
				api.CreateSolanaPaymentIntent(&SolanaPaymentIntentArgs{Reference: "synthetic-reference", Plan: "monthly"}, callback)
				return moneyTestAwait(t, results, "the solana intent").Error
			},
		},
		{
			path: "/pay/crypto/intent",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*CryptoPaymentIntentResult](ctx)
				api.CreateCryptoPaymentIntent(&CreateCryptoPaymentIntentArgs{Asset: "usdc_solana", ItemId: "data_1tib"}, callback)
				return moneyTestAwait(t, results, "the crypto intent").Error
			},
		},
		{
			path: "/pay/data/crypto-intent",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*CryptoPaymentIntentResult](ctx)
				api.CreateDataCryptoPaymentIntent(&CreateDataCryptoPaymentIntentArgs{Asset: "usdc_solana", ItemId: "data_1tib"}, callback)
				return moneyTestAwait(t, results, "the data crypto intent").Error
			},
		},
		// an account or a Team is deleted once for one press, as money is taken once
		{
			path: "/auth/network-delete",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](ctx)
				api.NetworkDelete(callback)
				return moneyTestAwait(t, results, "the account's deletion").Error
			},
		},
		{
			path: "/network/team-delete",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*NetworkDeleteResult](ctx)
				api.TeamDelete(credentialTestNetworkId, "credential-test", credentialTestUserId, callback)
				return moneyTestAwait(t, results, "the Team's deletion").Error
			},
		},
		{
			path: "/pay/crypto/requote",
			call: func(api *Api) error {
				callback, results := connect.NewBlockingApiCallback[*CryptoPaymentIntentResult](ctx)
				api.RequoteCryptoPayment(&CryptoPaymentStatusArgs{IntentId: "synthetic-intent", StatusToken: "synthetic-token"}, callback)
				return moneyTestAwait(t, results, "the requote").Error
			},
		},
		{
			path: "/subscription/verify-play-purchase",
			call: func(api *Api) error {
				_, err := api.VerifyPlayPurchaseSyncWithContext(ctx, &VerifyPlayPurchaseArgs{PurchaseToken: "synthetic-token", ProductId: "synthetic-product"})
				return err
			},
		},
		{
			path: "/subscription/verify-apple-transaction",
			call: func(api *Api) error {
				_, err := api.VerifyAppleTransactionSyncWithContext(ctx, &VerifyAppleTransactionArgs{SignedTransaction: "synthetic.jws.value"})
				return err
			},
		},
		{
			path: "/subscription/verify-stripe-checkout",
			call: func(api *Api) error {
				_, err := api.VerifyStripeCheckoutSyncWithContext(ctx, &VerifyStripeCheckoutArgs{SessionId: "cs_synthetic"})
				return err
			},
		},
	}, apiMoneyOperationNoExtensionTestCases(ctx)...) {
		keys := &apiIdempotencyTestKeys{}
		_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != c.path {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			io.Copy(io.Discard, r.Body)
			switch keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) {
			case 1:
				// the first operation gets no final answer, and returns it
				http.Error(w, "synthetic failure", http.StatusInternalServerError)
				return
			case 3:
				// the third operation's request ran, and its answer is lost
				// with its connection: it is sent again with its key
				connection, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				connection.Close()
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, "{}")
		}))
		// the network's own credential, which the network routes need
		api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
		if err := c.call(api); err == nil {
			t.Fatalf("%s: the failed operation answered", c.path)
		}
		// the user tries again
		if err := c.call(api); err != nil {
			t.Fatalf("%s: the second operation failed: %v", c.path, err)
		}
		if err := c.call(api); err != nil {
			t.Fatalf("%s: the third operation, resent, failed: %v", c.path, err)
		}
		seen := keys.seen()
		if len(seen) != 4 || seen[0] == "" || seen[1] == "" || seen[1] == seen[0] || seen[2] == "" || seen[2] == seen[1] || seen[3] != seen[2] {
			t.Errorf("%s: keys %v, want a key of its own for each operation, the user trying again included, and the resend carrying its operation's", c.path, seen)
		}
	}
}
