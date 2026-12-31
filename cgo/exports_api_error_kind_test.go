//go:build cgo

package main

// The sdk's error classifier over the c abi (errors.go): an error crosses as
// its text, and urnet_api_error_kind_for takes that text back, resolved to the
// Go error the abi handed out under it, so the sdk reads the error's type.

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/sdk/v2026"
)

// The kind the c abi answers for the error text at p, as a host passes it;
// nil passes NULL.
func testingApiErrorKindAt(t *testing.T, p unsafe.Pointer) string {
	t.Helper()
	var arg any
	if p != nil {
		arg = p
	}
	answer := callExportNil(t, urnet_api_error_kind_for, arg)[0]
	if answer.IsNil() {
		t.Fatal("urnet_api_error_kind_for answered NULL")
	}
	text := goStringAt(answer.UnsafePointer())
	callExportNil(t, urnet_free_string, answer.UnsafePointer())
	return text
}

// An operation whose last answer was that another copy is in progress, as
// connect ends one (IdempotentOperation.fail).
func testingInProgressFailure() error {
	return fmt.Errorf("%w: %w", connect.ErrIdempotentOperationFailed, &connect.HttpStatusError{
		StatusCode: http.StatusConflict,
		Status:     "409 Conflict",
		Body:       []byte(`{"error":"synthetic","code":"idempotency_in_progress"}`),
		RetryAfter: time.Second,
	})
}

// A callback's error and an out_error resolve to the error they were: by the
// text the abi handed out, and by a host's copy of it. NULL is no error, and
// a text the abi never handed out is an error of no kind, as is any text once
// the abi keeps none.
func TestApiErrorKindForResolvesTheErrorTheAbiHandedOut(t *testing.T) {
	failure := testingInProgressFailure()
	handedOut := cError(failure)
	defer cStringFree(handedOut)
	copied := cString(goString(handedOut))
	defer cStringFree(copied)

	if kind := testingApiErrorKindAt(t, unsafe.Pointer(handedOut)); kind != sdk.ApiErrorKindInProgress {
		t.Errorf("the handed out text is kind %q, want %q", kind, sdk.ApiErrorKindInProgress)
	}
	if kind := testingApiErrorKindAt(t, unsafe.Pointer(copied)); kind != sdk.ApiErrorKindInProgress {
		t.Errorf("the host's copy of the text is kind %q, want %q", kind, sdk.ApiErrorKindInProgress)
	}
	if millis := callExportNil(t, urnet_api_error_retry_after_millis_for, unsafe.Pointer(copied))[0].Int(); millis != 1000 {
		t.Errorf("the wait is %d ms, want 1000", millis)
	}
	if kind := testingApiErrorKindAt(t, nil); kind != "" {
		t.Errorf("NULL is kind %q, want none", kind)
	}
	other := cString("synthetic text the abi never handed out")
	defer cStringFree(other)
	if kind := testingApiErrorKindAt(t, unsafe.Pointer(other)); kind != sdk.ApiErrorKindFailed {
		t.Errorf("text the abi never handed out is kind %q, want %q", kind, sdk.ApiErrorKindFailed)
	}

	// an out_error is kept the same way
	notSent := &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST /auth/email-change", sdk.ErrNetworkCredentialRequired)}
	out := cString("")
	empty := out
	setErrorOut(&out, notSent)
	cStringFree(empty)
	defer cStringFree(out)
	if kind := testingApiErrorKindAt(t, unsafe.Pointer(out)); kind != sdk.ApiErrorKindNotSent {
		t.Errorf("an out_error is kind %q, want %q", kind, sdk.ApiErrorKindNotSent)
	}
}

// The registry keeps the most recent errors, each text once, with the later
// error for a text handed out twice; past its count it lets the oldest go,
// and one that keeps none resolves nothing.
func TestCgoErrorRegistryKeepsTheMostRecentErrors(t *testing.T) {
	settings := defaultCgoErrorSettings()
	settings.RetainedErrorCount = 2
	registry := newCgoErrorRegistry(settings)
	first := errors.New("synthetic first")
	again := errors.New("synthetic first")
	second := errors.New("synthetic second")
	third := errors.New("synthetic third")

	registry.add(first.Error(), first)
	registry.add(second.Error(), second)
	registry.add(again.Error(), again)
	registry.add(third.Error(), third)
	if _, ok := registry.get(second.Error()); ok {
		t.Error("the oldest text was kept past the count")
	}
	if err, ok := registry.get(first.Error()); !ok || err != again {
		t.Errorf("a text handed out twice resolves to %v (%t), want the later error", err, ok)
	}
	if err, ok := registry.get(third.Error()); !ok || err != third {
		t.Errorf("the newest text resolves to %v (%t)", err, ok)
	}

	settings = defaultCgoErrorSettings()
	settings.RetainedErrorCount = 0
	none := newCgoErrorRegistry(settings)
	none.add(first.Error(), first)
	if _, ok := none.get(first.Error()); ok {
		t.Error("a registry that keeps none kept an error")
	}
}

// An ordinary failure takes no place in the registry: a stream of them after
// an error with a kind (an app's polls while offline) does not let that error
// go, so an app that classifies a stored error later still reads its kind,
// and each ordinary failure still reads as failed.
func TestCgoErrorsWithoutAKindTakeNoPlace(t *testing.T) {
	handedOut := cError(testingInProgressFailure())
	defer cStringFree(handedOut)
	for i := range 2 * defaultCgoErrorSettings().RetainedErrorCount {
		plain := cError(fmt.Errorf("synthetic poll failure %d", i))
		kind := testingApiErrorKindAt(t, unsafe.Pointer(plain))
		cStringFree(plain)
		if kind != sdk.ApiErrorKindFailed {
			t.Fatalf("an ordinary failure is kind %q, want %q", kind, sdk.ApiErrorKindFailed)
		}
	}
	if _, ok := errorRegistry.get("synthetic poll failure 0"); ok {
		t.Error("an ordinary failure was kept")
	}
	if kind := testingApiErrorKindAt(t, unsafe.Pointer(handedOut)); kind != sdk.ApiErrorKindInProgress {
		t.Errorf("the error with a kind, after %d ordinary failures, is kind %q, want %q", 2*defaultCgoErrorSettings().RetainedErrorCount, kind, sdk.ApiErrorKindInProgress)
	}
}

// An answer that reached the host and did not decode there is an error only the
// host sees. The abi hands it out, so its kind is that of a call that may have
// taken effect, and not of one that failed or of a sign-in to repeat. The same
// answer again takes no second place.
func TestUnreadableAnswerIsAnUnknownOutcome(t *testing.T) {
	const detail = "synthetic decoder's words"
	decoderWords := cString(detail)
	defer cStringFree(decoderWords)
	handedOut := urnet_unreadable_answer_error(decoderWords)
	if handedOut == nil {
		t.Fatal("urnet_unreadable_answer_error answered NULL")
	}
	defer urnet_free_string(handedOut)
	text := goString(handedOut)
	if !strings.HasSuffix(text, detail) {
		t.Errorf("the error %q does not carry the decoder's words", text)
	}

	if kind := testingApiErrorKindAt(t, unsafe.Pointer(handedOut)); kind != sdk.ApiErrorKindOutcomeUnknown {
		t.Errorf("an answer the host could not decode is kind %q, want %q", kind, sdk.ApiErrorKindOutcomeUnknown)
	}
	var unreadable *connect.HttpAnswerUnreadableError
	if err := goError(handedOut); !errors.As(err, &unreadable) {
		t.Errorf("the text resolves to %v, want the error handed out", err)
	}
	if kind := sdk.SignInFailureKindForError(goError(handedOut)); kind != sdk.SignInFailureKindFailed {
		t.Errorf("a sign-in's unreadable answer is kind %q, want %q", kind, sdk.SignInFailureKindFailed)
	}
	// the text alone, as a host that makes it itself hands it back, has no kind
	other := cString("urnet: json: " + detail)
	defer cStringFree(other)
	if kind := testingApiErrorKindAt(t, unsafe.Pointer(other)); kind != sdk.ApiErrorKindFailed {
		t.Errorf("text the abi never handed out is kind %q, want %q", kind, sdk.ApiErrorKindFailed)
	}

	again := urnet_unreadable_answer_error(decoderWords)
	defer urnet_free_string(again)
	places := 0
	for _, kept := range errorRegistry.texts {
		if kept == text {
			places += 1
		}
	}
	if places != 1 {
		t.Errorf("the same unreadable answer twice takes %d places, want 1", places)
	}
}
