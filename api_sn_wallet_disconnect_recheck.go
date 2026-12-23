//go:build !ios_extension && !sidecar_page

package sdk

// The payout wallet's disconnect that re-checks the wallet when its answer
// was lost (api_recheck.go).

import (
	"context"

	"github.com/urnetwork/connect"
)

// What a wallet disconnect did (Api.SnWalletDisconnectAndRecheck).
type SnWalletDisconnectRecheck struct {
	// RecheckOutcome*: done when the network has no wallet left to
	// disconnect
	Outcome string `json:"outcome"`
	// the server's answer, its refusal included; or, when the re-check found
	// the wallet disconnected, Disconnected. Nil when there is neither
	Result *SnWalletDisconnectResult `json:"result,omitempty"`
	// the call's failure (ApiErrorKind*), "" when the server answered; kept
	// when the re-check decided the outcome
	ErrorKind string `json:"error_kind,omitempty"`
	// the wait the server asked for, in milliseconds; 0 for none
	RetryAfterMillis int64 `json:"retry_after_millis,omitempty"`
}

type SnWalletDisconnectRecheckCallback connect.ApiCallback[*SnWalletDisconnectRecheck]

// SnWalletDisconnectAndRecheck disconnects the network's payout wallet with
// the emailed code (SnWalletDisconnect) and answers what the disconnect did.
// When its outcome is unknown it reads the network's wallets (SnGetWallet):
// none left that can be disconnected (SnGetWalletResult.Disconnectable) is
// done, so the app shows the wallet disconnected rather than reading a later
// SnWalletDisconnectErrorCodeCodeExpired as a code to ask for again (the
// disconnect used the code up). A wallet still disconnectable is not done
// once the disconnect's copy ended, and the code still works; it is unknown
// while the copy may still run. See api_recheck.go.
func (self *Api) SnWalletDisconnectAndRecheck(code string, callback SnWalletDisconnectRecheckCallback) {
	runAsyncApiRequest[*SnWalletDisconnectRecheck](callback, func(callback connect.ApiCallback[*SnWalletDisconnectRecheck]) {
		callback.Result(self.snWalletDisconnectAndRecheck(self.ctx, code), nil)
	})
}

func (self *Api) snWalletDisconnectAndRecheck(ctx context.Context, code string) *SnWalletDisconnectRecheck {
	result, err := self.snWalletDisconnectWithCallback(ctx, code, connect.NewNoopApiCallback[*SnWalletDisconnectResult]())
	recheck := &SnWalletDisconnectRecheck{
		ErrorKind:        ApiErrorKindFor(err),
		RetryAfterMillis: ApiErrorRetryAfterMillisFor(err),
	}
	switch recheck.ErrorKind {
	case "":
		recheck.Result = result
		recheck.Outcome = RecheckOutcomeNotDone
		if result != nil && result.Error == nil && result.Disconnected {
			recheck.Outcome = RecheckOutcomeDone
		}
	case ApiErrorKindOutcomeUnknown, ApiErrorKindInProgress:
		recheck.Outcome = RecheckOutcomeUnknown
		wallets, walletsErr := self.SnGetWalletSyncWithContext(ctx)
		if walletsErr != nil || wallets == nil || wallets.Error != nil {
			break
		}
		switch {
		case !wallets.Disconnectable():
			recheck.Outcome = RecheckOutcomeDone
			recheck.Result = &SnWalletDisconnectResult{Disconnected: true}
		case recheck.ErrorKind == ApiErrorKindOutcomeUnknown:
			// the disconnect's copy ended, and the wallet is still there
			recheck.Outcome = RecheckOutcomeNotDone
		}
	default:
		// nothing ran, or the server refused
		recheck.Outcome = RecheckOutcomeNotDone
	}
	return recheck
}
