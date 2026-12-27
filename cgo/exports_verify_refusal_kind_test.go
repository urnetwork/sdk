//go:build cgo

package main

// A failed verify's kind over the c abi (errors.go): the verify call's error
// crosses as its text, and urnet_verify_refusal_kind_for_error takes that text
// back, resolved to the Go error the abi handed out under it, so the sdk reads
// a 429, a 503 and a call that got no answer by their type (monitor alert
// 202). The abi kept none of a 429 without a wait (the edge's own limit) or a
// call that got no answer, so on Windows and Linux they read "failed".

import (
	"fmt"
	"net/http"
	"testing"
	"unsafe"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The kind the c abi answers for the error text at p, as a host passes a
// verify call's error; nil passes NULL.
func testingVerifyRefusalKindAt(t *testing.T, p unsafe.Pointer, hasResult bool) string {
	t.Helper()
	var arg any
	if p != nil {
		arg = p
	}
	refusalCode := cString("")
	defer cStringFree(refusalCode)
	refusalMessage := cString("")
	defer cStringFree(refusalMessage)
	answer := callExportNil(t, urnet_verify_refusal_kind_for_error, arg, hasResult, unsafe.Pointer(refusalCode), unsafe.Pointer(refusalMessage))[0]
	if answer.IsNil() {
		t.Fatal("urnet_verify_refusal_kind_for_error answered NULL")
	}
	text := goStringAt(answer.UnsafePointer())
	callExportNil(t, urnet_free_string, answer.UnsafePointer())
	return text
}

// A verify call's error, handed out as a callback's error and taken back as a
// host's copy of its text, reads as its kind: the edge's 429 with no json and
// no wait as too many tries, a 503 as busy, a call that got no answer as
// unreachable, and any other failure as failed.
func TestVerifyRefusalKindForErrorResolvesTheErrorTheAbiHandedOut(t *testing.T) {
	cases := []struct {
		name string
		err  error
		kind string
	}{
		{
			name: "the edge's own limit",
			err:  &connect.HttpStatusError{StatusCode: http.StatusTooManyRequests, Status: "429 Too Many Requests", Body: []byte("<html>synthetic edge limit</html>")},
			kind: sdk.VerifyRefusalKindTooManyTries,
		},
		{
			name: "busy",
			err:  &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable", Body: []byte("synthetic busy")},
			kind: sdk.VerifyRefusalKindBusy,
		},
		{
			name: "no answer",
			err:  fmt.Errorf("synthetic verify: %w", &connect.HttpRequestExhaustedError{}),
			kind: sdk.VerifyRefusalKindUnreachable,
		},
		{
			name: "a server error",
			err:  &connect.HttpStatusError{StatusCode: http.StatusInternalServerError, Status: "500 Internal Server Error", Body: []byte("synthetic server error")},
			kind: sdk.VerifyRefusalKindFailed,
		},
	}
	for _, c := range cases {
		handedOut := cError(c.err)
		copied := cString(goString(handedOut))
		cStringFree(handedOut)
		if kind := testingVerifyRefusalKindAt(t, unsafe.Pointer(copied), false); kind != c.kind {
			t.Errorf("%s: the host's copy of the text is kind %q, want %q", c.name, kind, c.kind)
		}
		cStringFree(copied)
	}
	if kind := testingVerifyRefusalKindAt(t, nil, false); kind != sdk.VerifyRefusalKindFailed {
		t.Errorf("NULL with no result is kind %q, want %q", kind, sdk.VerifyRefusalKindFailed)
	}
	if kind := testingVerifyRefusalKindAt(t, nil, true); kind != "" {
		t.Errorf("NULL with a result is kind %q, want none", kind)
	}
}

// Calls that got no answer are kept apart: a stream of them, more than both
// registries keep (an app's polls while offline), lets no error with a kind
// go, keeps no more than its own count, and the newest still reads as
// unreachable.
func TestCgoNoAnswerErrorsLetNoErrorWithAKindGo(t *testing.T) {
	handedOut := cError(testingInProgressFailure())
	defer cStringFree(handedOut)
	settings := defaultCgoErrorSettings()
	count := 2 * (settings.RetainedErrorCount + settings.RetainedNoAnswerErrorCount)
	// NULL until the newest is handed out, typed as the abi's string
	newest := cError(nil)
	for i := range count {
		text := cError(fmt.Errorf("synthetic poll %d: %w", i, &connect.HttpRequestExhaustedError{}))
		if i == count-1 {
			newest = text
		} else {
			cStringFree(text)
		}
	}
	defer cStringFree(newest)
	if kind := testingApiErrorKindAt(t, unsafe.Pointer(handedOut)); kind != sdk.ApiErrorKindInProgress {
		t.Errorf("the error with a kind, after %d calls that got no answer, is kind %q, want %q", count, kind, sdk.ApiErrorKindInProgress)
	}
	if kind := testingVerifyRefusalKindAt(t, unsafe.Pointer(newest), false); kind != sdk.VerifyRefusalKindUnreachable {
		t.Errorf("the newest call that got no answer is kind %q, want %q", kind, sdk.VerifyRefusalKindUnreachable)
	}
	noAnswerErrorRegistry.stateLock.Lock()
	kept := len(noAnswerErrorRegistry.textErrors)
	noAnswerErrorRegistry.stateLock.Unlock()
	if settings.RetainedNoAnswerErrorCount < kept {
		t.Errorf("the abi keeps %d calls that got no answer, want at most %d", kept, settings.RetainedNoAnswerErrorCount)
	}
}
