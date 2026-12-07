package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Each reason id an email's feedback link carries is kept as it is, with the
// white space around it trimmed, and older onboarding links' 1..4 become
// their ids.
func TestFeedbackEmailReasonKeepsTheEmailsReasonIds(t *testing.T) {
	for _, c := range []struct {
		why  string
		want string
	}{
		// the onboarding feedback email's four
		{"not_needed", "not_needed"},
		{"not_working", "not_working"},
		{"trust", "trust"},
		{"other", "other"},
		// the re-engagement R2 email's five
		{"stopped", "stopped"},
		{"slow", "slow"},
		{"switched", "switched"},
		{" slow\n", "slow"},
		// older onboarding links
		{"1", "not_needed"},
		{"2", "not_working"},
		{"3", "trust"},
		{"4", "other"},
	} {
		if got := feedbackEmailReason(c.why); got != c.want {
			t.Errorf("feedbackEmailReason(%q) = %q, want %q", c.why, got, c.want)
		}
	}
}

// Anything else is no reason: free text, an unknown id, another case, and
// what could be built from a reason.
func TestFeedbackEmailReasonDropsEverythingElse(t *testing.T) {
	for _, why := range []string{
		"",
		" ",
		"the tunnel stops after an hour",
		"Slow",
		"SLOW",
		"price",
		"5",
		"0",
		"slow,stopped",
		"slow; DROP TABLE account_feedback",
		"not_working​",
	} {
		if got := feedbackEmailReason(why); got != "" {
			t.Errorf("feedbackEmailReason(%q) = %q, want no reason", why, got)
		}
	}
}

// Every answer of the R2 email, as the welcome-back sheet lists them, is an
// email reason, so the two lists cannot drift apart.
func TestFeedbackEmailReasonsHoldEveryR2Answer(t *testing.T) {
	r2Reasons := ReengageReasons()
	for i := 0; i < r2Reasons.Len(); i += 1 {
		if reason := r2Reasons.Get(i); !slices.Contains(feedbackEmailReasons, reason) {
			t.Errorf("the R2 answer %q is not an email reason", reason)
		}
	}
	if len(feedbackEmailReasons) != 7 {
		t.Errorf("%d email reasons, want the onboarding email's 4 and the R2 email's 5, 7 in all", len(feedbackEmailReasons))
	}
}

// The root cause: the request had no email reason, so the why= of the link
// that opened the form never reached the server with the feedback. The body
// SendFeedback posts carries an email's reason id, and only that: free text a
// caller put there is never sent, and a caller's args are left as they were.
func TestApiSendFeedbackSendsOnlyAnEmailReasonId(t *testing.T) {
	api := newApi(t.Context(), nil, "https://feedback.example")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Errorf("close feedback API: %v", err)
		}
	})
	bodies := make(chan []byte, 1)
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, _ string) ([]byte, error) {
		if requestUrl != "https://feedback.example/feedback/send-feedback" {
			t.Errorf("feedback route = %q", requestUrl)
		}
		bodies <- body
		return []byte(`{"feedback_id":"01a177fa-0e54-e3ef-8026-140b8fe92f62"}`), nil
	})

	// sends args and returns the request body's email_reason, "" when absent
	send := func(args *FeedbackSendArgs) (string, bool) {
		t.Helper()
		if err := awaitApiCall(func(cb connect.ApiCallback[*FeedbackSendResult]) { api.SendFeedback(args, cb) }); err != nil {
			t.Fatalf("send feedback: %v", err)
		}
		var body map[string]any
		if err := json.Unmarshal(<-bodies, &body); err != nil {
			t.Fatal(err)
		}
		emailReason, present := body["email_reason"]
		if !present {
			return "", false
		}
		value, _ := emailReason.(string)
		return value, true
	}

	for _, c := range []struct {
		emailReason string
		want        string
	}{
		{"slow", "slow"},
		{"not_working", "not_working"},
		{"2", "not_working"},
	} {
		args := &FeedbackSendArgs{
			Needs:       &FeedbackSendNeeds{Other: "it stops after an hour"},
			StarCount:   2,
			EmailReason: c.emailReason,
		}
		if got, present := send(args); !present || got != c.want {
			t.Errorf("email reason %q sent %q (present %t), want %q", c.emailReason, got, present, c.want)
		}
		if args.EmailReason != c.emailReason {
			t.Errorf("the caller's email reason became %q", args.EmailReason)
		}
	}

	for _, emailReason := range []string{"", "I could not connect from my office", "price"} {
		args := &FeedbackSendArgs{
			Needs:       &FeedbackSendNeeds{Other: "x"},
			StarCount:   3,
			EmailReason: emailReason,
		}
		if got, present := send(args); present {
			t.Errorf("email reason %q sent %q, want none", emailReason, got)
		}
	}
}
