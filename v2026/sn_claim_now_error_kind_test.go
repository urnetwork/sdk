//go:build !ios_extension

package sdk

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The root cause of SDK-4 in Claim now: a tap whose call ended with its
// outcome unknown, that the server could not take now, or that was refused
// before it was sent, was reported as server_error with the call's text, so
// an app showed connect's English or the server's JSON, and could not tell a
// claim that may have been asked for from one that was not. Each is now its
// kind's code, worded by the app; a claim that timed out may have been asked
// for too.
func TestSnClaimNowReportsACallFailureByItsKind(t *testing.T) {
	_, aliceSs58 := testAliceSs58(t)
	refusal := func(statusCode int, code string) *connect.HttpStatusError {
		return &connect.HttpStatusError{
			StatusCode: statusCode,
			Status:     fmt.Sprintf("%d %s", statusCode, http.StatusText(statusCode)),
			Body:       []byte(fmt.Sprintf(`{"error":"synthetic","code":%q}`, code)),
		}
	}
	cases := []struct {
		name string
		err  error
		code string
	}{
		{name: "outcome unknown", err: fmt.Errorf("%w: %w", connect.ErrIdempotentOperationFailed, refusal(http.StatusConflict, "idempotency_outcome_unknown")), code: SnErrorCodeOutcomeUnknown},
		{name: "in progress", err: fmt.Errorf("%w: %w", connect.ErrIdempotentOperationFailed, refusal(http.StatusConflict, "idempotency_in_progress")), code: SnErrorCodeInProgress},
		{name: "timed out", err: fmt.Errorf("synthetic post: %w", context.DeadlineExceeded), code: SnErrorCodeInProgress},
		{name: "busy", err: refusal(http.StatusServiceUnavailable, "idempotency_unavailable"), code: SnErrorCodeRetryShortly},
		{name: "not sent", err: &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST /sn/claim-relay/claim-now", ErrNetworkCredentialRequired)}, code: SnErrorCodeNotSent},
	}
	for _, c := range cases {
		result := snClaimNowOf(aliceSs58, func() (string, bool) { return "", false }, func(*SnClaimRelayClaimNowArgs) (*SnClaimRelayClaimNowResult, error) {
			return nil, c.err
		})
		if result.Error == nil || result.Error.Code != c.code || result.Requested {
			t.Errorf("%s: %+v, want the code %q", c.name, result.Error, c.code)
			continue
		}
		if result.Error.Message == c.err.Error() {
			t.Errorf("%s: the message is the call's text %q", c.name, result.Error.Message)
		}
	}
}
