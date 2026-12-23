//go:build !sidecar_page

package sdk

// Account changes that re-check the state when their answer was lost (owner
// decision 2026-12-14), modelled on RedeemBalanceCodeAndClassify: in Go,
// where the call's error is still typed, so every app gets one answer.
//
// Each helper makes its keyed call as the plain call does, and answers what
// the call did (RecheckOutcome*): done or not done when the server answered,
// or when the call's failure says nothing ran. When the outcome is unknown
// (ApiErrorKindOutcomeUnknown, ApiErrorKindInProgress), it reads the state
// once and answers done when the state shows the change. It answers not done
// when the state shows none and no copy of the request can still make it: the
// copy ended (outcome_unknown), or the state rules the change out. Otherwise,
// as when the state cannot be read, it answers RecheckOutcomeUnknown, which
// an app words as "couldn't confirm".
//
// The callback runs once, on an sdk goroutine, always with a re-check and a
// nil error. The re-check carries the call's own failure (ErrorKind,
// RetryAfterMillis), so an app words a failure that changed nothing too:
// sign in again for ApiErrorKindNotSent, try again in a moment for
// ApiErrorKindRetryShortly. The wallet disconnect's helper is in
// api_sn_wallet_disconnect_recheck.go.

import (
	"context"
	"fmt"
	"strings"

	"github.com/urnetwork/connect"
)

// What an account change did, as a re-check helper answers it.
const (
	// the change took effect: the server answered it, or the state shows it
	RecheckOutcomeDone = "done"
	// the change did not take effect: the server refused it, its call
	// changed nothing, or the state shows it did not
	RecheckOutcomeNotDone = "not_done"
	// neither the answer nor the state can tell: "couldn't confirm"
	// (ApiErrorKindOutcomeUnknown's value)
	RecheckOutcomeUnknown = "outcome_unknown"
)

// What an email change request did (Api.AuthEmailChangeAndRecheck).
type AuthEmailChangeRecheck struct {
	// RecheckOutcome*: done when the change waits for its codes, which the
	// request mailed
	Outcome string `json:"outcome"`
	// the server's answer, its refusal included; or, when the re-check found
	// the change waiting, the status's addresses and expiry. Nil when there
	// is neither
	Result *AuthEmailChangeResult `json:"result,omitempty"`
	// the call's failure (ApiErrorKind*), "" when the server answered; kept
	// when the re-check decided the outcome
	ErrorKind string `json:"error_kind,omitempty"`
	// the wait the server asked for, in milliseconds; 0 for none
	RetryAfterMillis int64 `json:"retry_after_millis,omitempty"`
}

type AuthEmailChangeRecheckCallback connect.ApiCallback[*AuthEmailChangeRecheck]

// What an email change confirmation did
// (Api.AuthEmailChangeConfirmAndRecheck).
type AuthEmailChangeConfirmRecheck struct {
	// RecheckOutcome*: done when the change completed
	Outcome string `json:"outcome"`
	// the server's answer, its refusal included; or what the re-check found:
	// the codes still waiting (CurrentConfirmed, NewConfirmed), the change
	// complete (Complete, Email), or the change ended without completing
	// (Error AuthEmailChangeErrorCodeNoChange, which EndsRequest). Nil when
	// there is neither
	Result *AuthEmailChangeConfirmResult `json:"result,omitempty"`
	// the call's failure (ApiErrorKind*), "" when the server answered; kept
	// when the re-check decided the outcome
	ErrorKind string `json:"error_kind,omitempty"`
	// the wait the server asked for, in milliseconds; 0 for none
	RetryAfterMillis int64 `json:"retry_after_millis,omitempty"`
}

type AuthEmailChangeConfirmRecheckCallback connect.ApiCallback[*AuthEmailChangeConfirmRecheck]

// AuthEmailChangeAndRecheck asks for the change to args.NewEmail
// (AuthEmailChange) and answers what the request did. When its outcome is
// unknown it reads the account's waiting change (AuthEmailChangeStatus): a
// change waiting for args.NewEmail is done, with the codes on their way, and
// Result holds the status's addresses, so the app goes on to the codes rather
// than asking again, which would void them. Nothing waiting for the address
// is not done once the request's copy ended (outcome_unknown), and unknown
// while it may still run (in_progress). See the file comment.
func (self *Api) AuthEmailChangeAndRecheck(args *AuthEmailChangeArgs, callback AuthEmailChangeRecheckCallback) {
	runAsyncApiRequest[*AuthEmailChangeRecheck](callback, func(callback connect.ApiCallback[*AuthEmailChangeRecheck]) {
		callback.Result(self.authEmailChangeAndRecheck(self.ctx, args), nil)
	})
}

func (self *Api) authEmailChangeAndRecheck(ctx context.Context, args *AuthEmailChangeArgs) *AuthEmailChangeRecheck {
	result, err := self.authEmailChangeWithCallback(ctx, args, connect.NewNoopApiCallback[*AuthEmailChangeResult]())
	recheck := &AuthEmailChangeRecheck{
		ErrorKind:        ApiErrorKindFor(err),
		RetryAfterMillis: ApiErrorRetryAfterMillisFor(err),
	}
	switch recheck.ErrorKind {
	case "":
		recheck.Result = result
		recheck.Outcome = RecheckOutcomeNotDone
		if result != nil && result.Error == nil {
			recheck.Outcome = RecheckOutcomeDone
		}
	case ApiErrorKindOutcomeUnknown, ApiErrorKindInProgress:
		recheck.Outcome = RecheckOutcomeUnknown
		status, statusErr := self.authEmailChangeStatusWithContext(ctx)
		if statusErr != nil || status == nil || status.Error != nil {
			break
		}
		newEmail := ""
		if args != nil {
			newEmail = args.NewEmail
		}
		switch {
		case status.Pending && sameEmailAddress(status.NewEmail, newEmail):
			recheck.Outcome = RecheckOutcomeDone
			recheck.Result = &AuthEmailChangeResult{
				CurrentEmail:    status.CurrentEmail,
				NewEmail:        status.NewEmail,
				ExpiresAtMillis: status.ExpiresAtMillis,
			}
		case recheck.ErrorKind == ApiErrorKindOutcomeUnknown:
			// the request's copy ended, and no change waits for the address
			recheck.Outcome = RecheckOutcomeNotDone
		}
	default:
		// nothing ran, or the server refused
		recheck.Outcome = RecheckOutcomeNotDone
	}
	return recheck
}

// AuthEmailChangeConfirmAndRecheck confirms the waiting change with one or
// both codes (AuthEmailChangeConfirm) and answers what the confirmation did.
// newEmail is the address the change is to, as the request's answer or the
// status gave it (AuthEmailChangeResult.NewEmail). When the outcome is
// unknown it reads the account's waiting change: a change still waiting is
// not done once the confirmation's copy ended, with the codes still to enter
// (a code the copy did not use still works), and unknown while the copy may
// still run. With no change waiting, it reads the account's email sign-in
// (GetNetworkUser): newEmail is done, so the app shows the change complete
// rather than "ended before it was confirmed"; any other address means the
// change ended without completing, not done with
// AuthEmailChangeErrorCodeNoChange. Without newEmail the two cannot be told
// apart, and the outcome stays unknown. See the file comment.
func (self *Api) AuthEmailChangeConfirmAndRecheck(args *AuthEmailChangeConfirmArgs, newEmail string, callback AuthEmailChangeConfirmRecheckCallback) {
	runAsyncApiRequest[*AuthEmailChangeConfirmRecheck](callback, func(callback connect.ApiCallback[*AuthEmailChangeConfirmRecheck]) {
		callback.Result(self.authEmailChangeConfirmAndRecheck(self.ctx, args, newEmail), nil)
	})
}

func (self *Api) authEmailChangeConfirmAndRecheck(ctx context.Context, args *AuthEmailChangeConfirmArgs, newEmail string) *AuthEmailChangeConfirmRecheck {
	result, err := self.authEmailChangeConfirmWithCallback(ctx, args, connect.NewNoopApiCallback[*AuthEmailChangeConfirmResult]())
	recheck := &AuthEmailChangeConfirmRecheck{
		ErrorKind:        ApiErrorKindFor(err),
		RetryAfterMillis: ApiErrorRetryAfterMillisFor(err),
	}
	switch recheck.ErrorKind {
	case "":
		recheck.Result = result
		recheck.Outcome = RecheckOutcomeNotDone
		if result != nil && result.Error == nil && result.Complete {
			recheck.Outcome = RecheckOutcomeDone
		}
	case ApiErrorKindOutcomeUnknown, ApiErrorKindInProgress:
		recheck.Outcome = RecheckOutcomeUnknown
		status, statusErr := self.authEmailChangeStatusWithContext(ctx)
		if statusErr != nil || status == nil || status.Error != nil {
			break
		}
		if status.Pending {
			if recheck.ErrorKind == ApiErrorKindOutcomeUnknown {
				// the copy ended without completing the change
				recheck.Outcome = RecheckOutcomeNotDone
				recheck.Result = &AuthEmailChangeConfirmResult{
					CurrentConfirmed: status.CurrentConfirmed,
					NewConfirmed:     status.NewConfirmed,
				}
			}
			break
		}
		if strings.TrimSpace(newEmail) == "" {
			break
		}
		// nothing waits: the change completed, or it ended
		userResult, userErr := self.getNetworkUserWithContext(ctx)
		if userErr != nil || userResult == nil || userResult.Error != nil || userResult.NetworkUser == nil {
			break
		}
		if email := userResult.NetworkUser.EmailSignIn(); sameEmailAddress(email, newEmail) {
			recheck.Outcome = RecheckOutcomeDone
			recheck.Result = &AuthEmailChangeConfirmResult{
				CurrentConfirmed: true,
				NewConfirmed:     true,
				Complete:         true,
				Email:            email,
			}
		} else {
			recheck.Outcome = RecheckOutcomeNotDone
			recheck.Result = &AuthEmailChangeConfirmResult{
				Error: &AuthEmailChangeError{
					Code:    AuthEmailChangeErrorCodeNoChange,
					Message: "no email change is waiting",
				},
			}
		}
	default:
		// nothing ran, or the server refused
		recheck.Outcome = RecheckOutcomeNotDone
	}
	return recheck
}

// The account's waiting email change, read under ctx (AuthEmailChangeStatus).
func (self *Api) authEmailChangeStatusWithContext(ctx context.Context) (*AuthEmailChangeStatusResult, error) {
	return connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/auth/email-change", self.apiUrl),
		self.GetByJwt(),
		&AuthEmailChangeStatusResult{},
		connect.NewNoopApiCallback[*AuthEmailChangeStatusResult](),
	)
}

// The network's user, read under ctx (GetNetworkUser).
func (self *Api) getNetworkUserWithContext(ctx context.Context) (*GetNetworkUserResult, error) {
	return connect.HttpGetWithRawFunction(
		ctx,
		self.getHttpGetRaw(),
		fmt.Sprintf("%s/network/user", self.apiUrl),
		self.GetByJwt(),
		&GetNetworkUserResult{},
		connect.NewNoopApiCallback[*GetNetworkUserResult](),
	)
}

// Whether a and b are one email address, as the server keeps addresses:
// without surrounding space and without regard to case. An empty address is
// none.
func sameEmailAddress(a string, b string) bool {
	a = strings.TrimSpace(a)
	return a != "" && strings.EqualFold(a, strings.TrimSpace(b))
}
