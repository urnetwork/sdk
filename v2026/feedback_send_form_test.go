//go:build !ios_extension

package sdk

import (
	"testing"
)

// Send is enabled for some text or a rating of 1 to 5 stars. The Windows and
// Linux forms enabled it for an empty form and sent empty feedback; text of
// only whitespace is no text.
func TestFeedbackSendEnabled(t *testing.T) {
	cases := []struct {
		message string
		rating  int
		want    bool
	}{
		{message: "", rating: 0, want: false},
		// a cleared rating control's value
		{message: "", rating: -1, want: false},
		{message: " \n\t ", rating: -1, want: false},
		{message: "", rating: 6, want: false},
		{message: "", rating: 1, want: true},
		{message: "", rating: 5, want: true},
		{message: "the tunnel stops after an hour", rating: -1, want: true},
		{message: "the tunnel stops after an hour", rating: 0, want: true},
		{message: " x ", rating: 0, want: true},
		{message: "the tunnel stops after an hour", rating: 4, want: true},
	}
	for _, c := range cases {
		if got := FeedbackSendEnabled(c.message, c.rating); got != c.want {
			t.Errorf("FeedbackSendEnabled(%q, %d) = %t, want %t", c.message, c.rating, got, c.want)
		}
	}
}

// The feedback a form sends: its text as written, its rating as star_count
// with 0 for no rating (the Windows and Linux forms sent -1), and only an
// email's reason id. A form Send is not enabled for sends nothing.
func TestFeedbackSendArgsForForm(t *testing.T) {
	cases := []struct {
		message         string
		rating          int
		emailReason     string
		wantStarCount   int
		wantEmailReason string
	}{
		{message: "it is slow", rating: -1, emailReason: "", wantStarCount: 0, wantEmailReason: ""},
		{message: "it is slow", rating: 0, emailReason: "slow", wantStarCount: 0, wantEmailReason: "slow"},
		{message: "it is slow", rating: 7, emailReason: "", wantStarCount: 0, wantEmailReason: ""},
		{message: "", rating: 1, emailReason: "2", wantStarCount: 1, wantEmailReason: "not_working"},
		{message: " with spaces ", rating: 5, emailReason: "I typed this", wantStarCount: 5, wantEmailReason: ""},
	}
	for _, c := range cases {
		args := FeedbackSendArgsForForm(c.message, c.rating, c.emailReason)
		if args == nil {
			t.Fatalf("FeedbackSendArgsForForm(%q, %d, %q) = nil", c.message, c.rating, c.emailReason)
		}
		if args.Needs == nil || args.Needs.Other != c.message {
			t.Errorf("FeedbackSendArgsForForm(%q, %d, %q) needs %+v, want the text as written", c.message, c.rating, c.emailReason, args.Needs)
		}
		if args.StarCount != c.wantStarCount {
			t.Errorf("FeedbackSendArgsForForm(%q, %d, %q) star_count %d, want %d", c.message, c.rating, c.emailReason, args.StarCount, c.wantStarCount)
		}
		if args.EmailReason != c.wantEmailReason {
			t.Errorf("FeedbackSendArgsForForm(%q, %d, %q) email reason %q, want %q", c.message, c.rating, c.emailReason, args.EmailReason, c.wantEmailReason)
		}
	}
	for _, c := range []struct {
		message string
		rating  int
	}{
		{message: "", rating: 0},
		{message: "", rating: -1},
		{message: "  ", rating: -1},
	} {
		if args := FeedbackSendArgsForForm(c.message, c.rating, "slow"); args != nil {
			t.Errorf("FeedbackSendArgsForForm(%q, %d) = %+v, want nil: there is nothing to send", c.message, c.rating, args)
		}
	}
}

// The server accepted a send when it answered a result and no error; every
// other answer is the one failure kind, whatever its text, which no app shows.
func TestFeedbackSendErrorKindFor(t *testing.T) {
	cases := []struct {
		result       *FeedbackSendResult
		errorMessage string
		want         string
	}{
		{result: &FeedbackSendResult{}, errorMessage: "", want: ""},
		{result: nil, errorMessage: "", want: FeedbackSendErrorKindFailed},
		{result: nil, errorMessage: "http request attempts exhausted", want: FeedbackSendErrorKindFailed},
		{result: nil, errorMessage: "401 Unauthorized", want: FeedbackSendErrorKindFailed},
		{result: &FeedbackSendResult{}, errorMessage: "503 Service Unavailable", want: FeedbackSendErrorKindFailed},
	}
	for _, c := range cases {
		if got := FeedbackSendErrorKindFor(c.result, c.errorMessage); got != c.want {
			t.Errorf("FeedbackSendErrorKindFor(%v, %q) = %q, want %q", c.result, c.errorMessage, got, c.want)
		}
	}
}

// The reason clears after a sent feedback only when it is still the one that
// went; a newer link's reason stays for the next feedback. The Apple form
// cleared it unconditionally.
func TestFeedbackEmailReasonAfterSend(t *testing.T) {
	cases := []struct {
		emailReason     string
		sentEmailReason string
		want            string
	}{
		{emailReason: "not_working", sentEmailReason: "not_working", want: ""},
		{emailReason: "", sentEmailReason: "", want: ""},
		// another link set a newer reason while the send was out
		{emailReason: "slow", sentEmailReason: "not_working", want: "slow"},
		// a link opened the form while a send without a reason was out
		{emailReason: "trust", sentEmailReason: "", want: "trust"},
	}
	for _, c := range cases {
		if got := FeedbackEmailReasonAfterSend(c.emailReason, c.sentEmailReason); got != c.want {
			t.Errorf("FeedbackEmailReasonAfterSend(%q, %q) = %q, want %q", c.emailReason, c.sentEmailReason, got, c.want)
		}
	}
}
