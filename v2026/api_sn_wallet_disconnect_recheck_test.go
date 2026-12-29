//go:build !ios_extension

package sdk

// The payout wallet's disconnect that re-checks the wallet when its answer
// was lost (api_sn_wallet_disconnect_recheck.go), against a server of fixed
// answers (api_recheck_test.go).

import (
	"net/http"
	"testing"
)

func TestSnWalletDisconnectAndRecheckAnswersWhatTheDisconnectDid(t *testing.T) {
	const (
		disconnected = `{"disconnected":true}`
		refused      = `{"disconnected":false,"error":{"code":"code_invalid","message":"synthetic"}}`
		// the provider's own signed consent stays, and nothing can be
		// disconnected
		gone = `{"wallets":[{"coldkey_ss58":"5SyntheticProviderColdkey","set_at_millis":1,"consent_scope":"provider"}]}`
		// a wallet connected without a consent
		still = `{"wallets":[{"coldkey_ss58":"5SyntheticNetworkColdkey","set_at_millis":1}]}`
	)
	cases := []struct {
		name         string
		disconnect   http.HandlerFunc
		wallets      http.HandlerFunc
		outcome      string
		errorKind    string
		disconnected bool
	}{
		{name: "answered", disconnect: testingRecheckAnswer(disconnected), outcome: RecheckOutcomeDone, disconnected: true},
		{name: "refused", disconnect: testingRecheckAnswer(refused), outcome: RecheckOutcomeNotDone},
		{name: "lost, and the wallet is gone", disconnect: testingRecheckOutcomeUnknown, wallets: testingRecheckAnswer(gone), outcome: RecheckOutcomeDone, errorKind: ApiErrorKindOutcomeUnknown, disconnected: true},
		{name: "lost, and the wallet is still there", disconnect: testingRecheckOutcomeUnknown, wallets: testingRecheckAnswer(still), outcome: RecheckOutcomeNotDone, errorKind: ApiErrorKindOutcomeUnknown},
		{name: "in progress, and the wallet is still there", disconnect: testingRecheckInProgress, wallets: testingRecheckAnswer(still), outcome: RecheckOutcomeUnknown, errorKind: ApiErrorKindInProgress},
		{name: "in progress, and the wallet is gone", disconnect: testingRecheckInProgress, wallets: testingRecheckAnswer(gone), outcome: RecheckOutcomeDone, errorKind: ApiErrorKindInProgress, disconnected: true},
		{name: "lost, and the wallets cannot be read", disconnect: testingRecheckOutcomeUnknown, wallets: testingRecheckServerError, outcome: RecheckOutcomeUnknown, errorKind: ApiErrorKindOutcomeUnknown},
		{name: "busy", disconnect: testingRecheckUnavailable, outcome: RecheckOutcomeNotDone, errorKind: ApiErrorKindRetryShortly},
	}
	for _, c := range cases {
		routes := map[string]http.HandlerFunc{"POST /sn/wallet/disconnect": c.disconnect}
		if c.wallets != nil {
			routes["GET /sn/wallet"] = c.wallets
		}
		ctx, api := newTestingRecheckApi(t, routes)
		recheck := api.snWalletDisconnectAndRecheck(ctx, "123 456")
		disconnected := recheck.Result != nil && recheck.Result.Disconnected
		if recheck.Outcome != c.outcome || recheck.ErrorKind != c.errorKind || disconnected != c.disconnected {
			t.Errorf("%s: %s, kind %q, disconnected %t; want %s, %q, %t", c.name, recheck.Outcome, recheck.ErrorKind, disconnected, c.outcome, c.errorKind, c.disconnected)
		}
	}
}
