package sdk

import (
	"testing"
)

// Every app holds Resend 15 s after a code was sent again; Android held it 30 s.
func TestDefaultVerifyResendSettingsHoldsResend15Seconds(t *testing.T) {
	settings := DefaultVerifyResendSettings()
	if settings.ResendHoldMillis != 15*1000 {
		t.Fatalf("ResendHoldMillis = %d, want 15000", settings.ResendHoldMillis)
	}
	// a new instance on every call
	settings.ResendHoldMillis = 1
	if DefaultVerifyResendSettings().ResendHoldMillis != 15*1000 {
		t.Fatalf("DefaultVerifyResendSettings shares its instance")
	}
}
