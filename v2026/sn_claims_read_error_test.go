//go:build !ios_extension

package sdk

// A failed v1 claims read says why by its error's kind (owner, 2026-12-08:
// "Fix now, through the SDK"; Android's behaviour for every app): the chain or
// the operator's artifacts out of reach ask for a retry, no wallet asks for
// one, and anything else shows its own words. Before, each app chose its own
// line: Apple none, Windows the sdk's raw message for every code, Linux
// "Something went wrong" for all but an unreachable rpc.

import (
	"testing"
)

func TestSnClaimsReadErrorKindByCode(t *testing.T) {
	cases := []struct {
		code    string
		message string
		want    string
	}{
		{code: SnErrorCodeChainRpcUnreachable, message: "dial tcp: i/o timeout", want: SnClaimsReadErrorKindUnreachable},
		{code: SnErrorCodeChainRpcError, message: "execution reverted", want: SnClaimsReadErrorKindUnreachable},
		{code: SnErrorCodeChainNotConfigured, message: "no rpc urls", want: SnClaimsReadErrorKindUnreachable},
		{code: SnErrorCodeArtifactUnavailable, message: "404", want: SnClaimsReadErrorKindUnreachable},
		{code: SnErrorCodeLedgerUnavailable, message: "404", want: SnClaimsReadErrorKindUnreachable},
		{code: SnErrorCodeConnectWalletFirst, message: "connect a Bittensor wallet first", want: SnClaimsReadErrorKindConnectWallet},
		{code: SnErrorCodeLocalState, message: "local state unavailable", want: SnClaimsReadErrorKindConnectWallet},
		// Linux said "Something went wrong" for these, Windows their raw words
		{code: SnErrorCodeServer, message: "500", want: SnClaimsReadErrorKindOther},
		{code: SnErrorCodeProofMismatch, message: "the root does not match", want: SnClaimsReadErrorKindOther},
		{code: SnErrorCodeNotClaimable, message: "below the floor", want: SnClaimsReadErrorKindOther},
		{code: " " + SnErrorCodeChainRpcError + " ", message: "", want: SnClaimsReadErrorKindUnreachable},
	}
	for _, c := range cases {
		if got := SnClaimsReadErrorKind(c.code, c.message); got != c.want {
			t.Errorf("SnClaimsReadErrorKind(%q, %q) = %q, want %q", c.code, c.message, got, c.want)
		}
	}
}

// A failure that came with no code: no answer at all asks for a retry, and
// words of the app's own transport show as they came.
func TestSnClaimsReadErrorKindWithoutCode(t *testing.T) {
	if got := SnClaimsReadErrorKind("", ""); got != SnClaimsReadErrorKindUnreachable {
		t.Errorf("no code and no words = %q, want %q", got, SnClaimsReadErrorKindUnreachable)
	}
	if got := SnClaimsReadErrorKind("", "  "); got != SnClaimsReadErrorKindUnreachable {
		t.Errorf("no code and blank words = %q, want %q", got, SnClaimsReadErrorKindUnreachable)
	}
	if got := SnClaimsReadErrorKind("", "http request attempts exhausted"); got != SnClaimsReadErrorKindOther {
		t.Errorf("no code with words = %q, want %q", got, SnClaimsReadErrorKindOther)
	}
}

// The refusal a device's SnClaims answers with when no wallet is connected
// (snClaimEngine) is the connect-wallet kind.
func TestSnClaimsReadWithoutAWalletIsConnectWallet(t *testing.T) {
	device := &snDevice{state: newDeviceSn()}
	engine, snErr := device.snClaimEngine()
	if engine != nil || snErr == nil {
		t.Fatal("a claims read with no wallet did not refuse")
	}
	if got := SnClaimsReadErrorKind(snErr.Code, snErr.Message); got != SnClaimsReadErrorKindConnectWallet {
		t.Errorf("no wallet = %q, want %q", got, SnClaimsReadErrorKindConnectWallet)
	}
}
