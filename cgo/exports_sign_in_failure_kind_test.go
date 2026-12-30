//go:build cgo

package main

// A failed sign-in call's kind over the c abi (errors.go): the call's error
// crosses as its text, and urnet_sign_in_failure_kind_for_error takes that
// text back, resolved to the Go error the abi handed out under it, so the sdk
// reads the api's attempt limit (a 429 with a wait), the edge's own limit (a
// 429 without one), a 503 and a call that got no answer by their type
// (support inbox 10236): Windows and Linux word them as every app does.

import (
	"fmt"
	"net/http"
	"testing"
	"time"
	"unsafe"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The kind the c abi answers for the error text at p, as a host passes a
// sign-in call's error; nil passes NULL.
func testingSignInFailureKindAt(t *testing.T, p unsafe.Pointer) string {
	t.Helper()
	var arg any
	if p != nil {
		arg = p
	}
	answer := callExportNil(t, urnet_sign_in_failure_kind_for_error, arg)[0]
	if answer.IsNil() {
		t.Fatal("urnet_sign_in_failure_kind_for_error answered NULL")
	}
	text := goStringAt(answer.UnsafePointer())
	callExportNil(t, urnet_free_string, answer.UnsafePointer())
	return text
}

// A sign-in call's error, handed out as a callback's error and taken back as
// a host's copy of its text, reads as its kind.
func TestSignInFailureKindForErrorResolvesTheErrorTheAbiHandedOut(t *testing.T) {
	cases := []struct {
		name string
		err  error
		kind string
	}{
		{
			name: "the api's attempt limit",
			err:  &connect.HttpStatusError{StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests", Body: []byte("429 synthetic attempt limit"), RetryAfter: 5 * time.Minute},
			kind: sdk.SignInFailureKindTooManyTries,
		},
		{
			name: "the edge's own limit",
			err:  &connect.HttpStatusError{StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests", Body: []byte("<html>synthetic edge limit</html>")},
			kind: sdk.SignInFailureKindTooManyTries,
		},
		{
			name: "busy",
			err:  &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable", Body: []byte("synthetic busy")},
			kind: sdk.SignInFailureKindBusy,
		},
		{
			name: "no answer",
			err:  fmt.Errorf("synthetic sign-in: %w", &connect.HttpRequestExhaustedError{}),
			kind: sdk.SignInFailureKindUnreachable,
		},
		{
			name: "a server error",
			err:  &connect.HttpStatusError{StatusCode: http.StatusInternalServerError, Status: "500 Internal Server Error", Body: []byte("synthetic server error")},
			kind: sdk.SignInFailureKindFailed,
		},
	}
	for _, c := range cases {
		handedOut := cError(c.err)
		copied := cString(goString(handedOut))
		cStringFree(handedOut)
		if kind := testingSignInFailureKindAt(t, unsafe.Pointer(copied)); kind != c.kind {
			t.Errorf("%s: the host's copy of the text is kind %q, want %q", c.name, kind, c.kind)
		}
		cStringFree(copied)
	}
	if kind := testingSignInFailureKindAt(t, nil); kind != "" {
		t.Errorf("NULL is kind %q, want none", kind)
	}
}
