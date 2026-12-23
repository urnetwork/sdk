//go:build !sidecar_page

package sdk

// How long Resend stays off after a verification code was sent again, the same
// on every app (owner 2026-12-08: "Fix now, through the SDK"): 15 s, the hold
// Apple, Windows and Linux used. Android held it 30 s.

// The verify step's Resend, as every app runs it.
type VerifyResendSettings struct {
	// Resend stays disabled this long after a code was sent again, in
	// milliseconds: a second tap does not send a second code at once, and a
	// lost code can be sent again soon. Non-positive keeps Resend enabled.
	ResendHoldMillis int64 `json:"resend_hold_millis"`
}

// Exported to gomobile and the c abi.
func DefaultVerifyResendSettings() *VerifyResendSettings {
	return &VerifyResendSettings{
		ResendHoldMillis: 15 * 1000,
	}
}
