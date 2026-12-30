//go:build !ios_extension

package sdk

import (
	"context"
	"errors"
	"testing"
)

// Records every feedback controller callback in order. The fake request
// answers synchronously, so the order is final when SendFeedback returns.
type feedbackEventRecorder struct {
	events []string
}

func (self *feedbackEventRecorder) StateChanged(isSending bool) {
	if isSending {
		self.events = append(self.events, "sending:true")
	} else {
		self.events = append(self.events, "sending:false")
	}
}

func (self *feedbackEventRecorder) Message(message string) {
	self.events = append(self.events, "error:"+message)
}

func (self *feedbackEventRecorder) Success() {
	self.events = append(self.events, "success")
}

// Sends one feedback through a controller whose api answers err (nil = ok)
// without leaving the goroutine, and returns the callbacks it made.
func sendTestFeedback(t *testing.T, err error) []string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	vc := newFeedbackViewController(ctx, nil)
	defer vc.Close()
	vc.sendFeedbackRequest = func(args *FeedbackSendArgs, callback SendFeedbackCallback) {
		if args.Needs.Other != "the tunnel stops after an hour" || args.StarCount != 4 {
			t.Fatalf("request args %+v", args)
		}
		if err != nil {
			callback.Result(nil, err)
		} else {
			callback.Result(&FeedbackSendResult{}, nil)
		}
	}

	recorder := &feedbackEventRecorder{}
	vc.AddIsSendingFeedbackListener(recorder)
	vc.AddFeedbackSendErrorListener(recorder)
	vc.AddFeedbackSendSuccessListener(recorder)

	vc.SendFeedback("the tunnel stops after an hour", 4)
	return recorder.events
}

// The root cause: the api error was dropped and a failed send ended exactly
// like a successful one (sending true, then false), so a client could not
// tell them apart. A failed send must report the error before sending clears.
// It reports the failure's kind ("failed", FeedbackSendErrorKindFailed), which
// the app words with its own line: it used to pass the error's text, which the
// Windows and Linux forms showed raw.
func TestFeedbackSendFailureReportsError(t *testing.T) {
	events := sendTestFeedback(t, errors.New("503 Service Unavailable"))
	want := []string{"sending:true", "error:failed", "sending:false"}
	if !equalStrings(events, want) {
		t.Fatalf("events %v, want %v", events, want)
	}
}

// A transport error's text never reaches the form: the kind is the same for
// every failure.
func TestFeedbackSendTransportFailureReportsItsKind(t *testing.T) {
	events := sendTestFeedback(t, errors.New("http request attempts exhausted"))
	want := []string{"sending:true", "error:failed", "sending:false"}
	if !equalStrings(events, want) {
		t.Fatalf("events %v, want %v", events, want)
	}
}

func TestFeedbackSendSuccessReportsSuccess(t *testing.T) {
	events := sendTestFeedback(t, nil)
	want := []string{"sending:true", "success", "sending:false"}
	if !equalStrings(events, want) {
		t.Fatalf("events %v, want %v", events, want)
	}
}

// A controller whose api answers each send with the next of results (nil =
// ok) without leaving the goroutine, and the email reasons the sends carried.
func newEmailReasonTestFeedbackViewController(t *testing.T, results ...error) (*FeedbackViewController, *[]string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vc := newFeedbackViewController(ctx, nil)
	t.Cleanup(vc.Close)
	sentEmailReasons := []string{}
	vc.sendFeedbackRequest = func(args *FeedbackSendArgs, callback SendFeedbackCallback) {
		sentEmailReasons = append(sentEmailReasons, args.EmailReason)
		if len(results) == 0 {
			t.Fatalf("send %d has no result", len(sentEmailReasons))
		}
		err := results[0]
		results = results[1:]
		if err != nil {
			callback.Result(nil, err)
		} else {
			callback.Result(&FeedbackSendResult{}, nil)
		}
	}
	return vc, &sentEmailReasons
}

// The root cause: the form's send had no email reason, so the answer of the
// email link that opened it never went with the feedback. The reason goes with
// the first feedback sent after the link, and only with that one.
func TestFeedbackSendCarriesTheEmailReasonOnce(t *testing.T) {
	vc, sentEmailReasons := newEmailReasonTestFeedbackViewController(t, nil, nil)
	vc.SetEmailReason("not_working")
	vc.SendFeedback("it stopped working", 2)
	vc.SendFeedback("one more thing", 4)
	want := []string{"not_working", ""}
	if !equalStrings(*sentEmailReasons, want) {
		t.Fatalf("sent email reasons %q, want %q", *sentEmailReasons, want)
	}
}

// A failed send keeps the reason for the retry, which carries it.
func TestFeedbackSendFailureKeepsTheEmailReason(t *testing.T) {
	vc, sentEmailReasons := newEmailReasonTestFeedbackViewController(t, errors.New("503 Service Unavailable"), nil, nil)
	vc.SetEmailReason("slow")
	vc.SendFeedback("it is slow", 1)
	vc.SendFeedback("it is slow", 1)
	vc.SendFeedback("thanks", 5)
	want := []string{"slow", "slow", ""}
	if !equalStrings(*sentEmailReasons, want) {
		t.Fatalf("sent email reasons %q, want %q", *sentEmailReasons, want)
	}
}

// Only an email's reason id is kept: free text clears it, an older link's
// number becomes its id, and a form no link opened sends none.
func TestFeedbackSetEmailReasonKeepsOnlyReasonIds(t *testing.T) {
	vc, sentEmailReasons := newEmailReasonTestFeedbackViewController(t, nil, nil, nil)
	vc.SendFeedback("no link", 3)
	vc.SetEmailReason("2")
	vc.SendFeedback("an older link", 3)
	vc.SetEmailReason("trust")
	vc.SetEmailReason("I typed this")
	vc.SendFeedback("free text", 3)
	want := []string{"", "not_working", ""}
	if !equalStrings(*sentEmailReasons, want) {
		t.Fatalf("sent email reasons %q, want %q", *sentEmailReasons, want)
	}
}

// A controller whose api records each send's args and holds its callback until
// the test answers it.
type heldFeedbackSends struct {
	args      []*FeedbackSendArgs
	callbacks []SendFeedbackCallback
}

func newHeldFeedbackViewController(t *testing.T) (*FeedbackViewController, *heldFeedbackSends, *feedbackEventRecorder) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	vc := newFeedbackViewController(ctx, nil)
	t.Cleanup(vc.Close)
	held := &heldFeedbackSends{}
	vc.sendFeedbackRequest = func(args *FeedbackSendArgs, callback SendFeedbackCallback) {
		held.args = append(held.args, args)
		held.callbacks = append(held.callbacks, callback)
	}
	recorder := &feedbackEventRecorder{}
	vc.AddIsSendingFeedbackListener(recorder)
	vc.AddFeedbackSendErrorListener(recorder)
	vc.AddFeedbackSendSuccessListener(recorder)
	return vc, held, recorder
}

// The root cause: Send took a form with no text and no rating, and the
// Windows and Linux forms sent such empty feedback. A form with neither, or
// with only whitespace, sends nothing and starts no send.
func TestFeedbackSendEmptyFormSendsNothing(t *testing.T) {
	vc, held, recorder := newHeldFeedbackViewController(t)
	vc.SendFeedback("", 0)
	vc.SendFeedback("", -1)
	vc.SendFeedback(" \n\t ", 0)
	if len(held.args) != 0 {
		t.Fatalf("an empty form sent %d feedbacks", len(held.args))
	}
	if len(recorder.events) != 0 {
		t.Fatalf("an empty form made events %v", recorder.events)
	}
}

// The root cause: a form with text and no rating went out with its rating
// control's value. The Windows and Linux forms sent -1; the server's no
// rating is 0, its column's default. Out of the 1 to 5 scale is no rating too.
func TestFeedbackSendNoRatingSendsStarCountZero(t *testing.T) {
	cases := []struct {
		rating int
		want   int
	}{
		{rating: -1, want: 0},
		{rating: 0, want: 0},
		{rating: 6, want: 0},
		{rating: 1, want: 1},
		{rating: 5, want: 5},
	}
	for _, c := range cases {
		vc, held, _ := newHeldFeedbackViewController(t)
		vc.SendFeedback("it works", c.rating)
		if len(held.args) != 1 {
			t.Fatalf("rating %d: %d sends, want 1", c.rating, len(held.args))
		}
		if got := held.args[0].StarCount; got != c.want {
			t.Errorf("rating %d sent star_count %d, want %d", c.rating, got, c.want)
		}
	}
}

// A rating alone is a feedback: Send needs text or stars, not both.
func TestFeedbackSendRatingAloneSends(t *testing.T) {
	vc, held, _ := newHeldFeedbackViewController(t)
	vc.SendFeedback("", 3)
	if len(held.args) != 1 || held.args[0].StarCount != 3 {
		t.Fatalf("a rating alone sent %d feedbacks %+v, want one with star_count 3", len(held.args), held.args)
	}
}

// An answer with no result and no error is no answer: the server accepted
// nothing, so the send failed. It used to count as a success.
func TestFeedbackSendWithNoAnswerFails(t *testing.T) {
	vc, held, recorder := newHeldFeedbackViewController(t)
	vc.SendFeedback("it works", 4)
	held.callbacks[0].Result(nil, nil)
	want := []string{"sending:true", "error:failed", "sending:false"}
	if !equalStrings(recorder.events, want) {
		t.Fatalf("events %v, want %v", recorder.events, want)
	}
}

// The email reason clears after a sent feedback only if no newer link set
// another while the send was out (the Apple form cleared it unconditionally,
// so the newer link's answer never went out). The newer reason goes with the
// next feedback.
func TestFeedbackSendKeepsANewerLinksEmailReason(t *testing.T) {
	vc, held, _ := newHeldFeedbackViewController(t)
	vc.SetEmailReason("not_working")
	vc.SendFeedback("it stopped working", 2)
	// another email's link opens the form while the send is out
	vc.SetEmailReason("slow")
	held.callbacks[0].Result(&FeedbackSendResult{}, nil)
	vc.SendFeedback("and it is slow", 2)
	held.callbacks[1].Result(&FeedbackSendResult{}, nil)
	vc.SendFeedback("thanks", 5)
	got := []string{}
	for _, args := range held.args {
		got = append(got, args.EmailReason)
	}
	want := []string{"not_working", "slow", ""}
	if !equalStrings(got, want) {
		t.Fatalf("sent email reasons %q, want %q", got, want)
	}
}

// A feedback's log upload is worded by how it ended: the server's answer
// without an error is uploaded, its rate limit refusal is rate limited, and
// any other refusal or a failure to reach it is failed. The device rpc's two
// errors that say the upload started, and its answer was lost, are
// unconfirmed: the upload may have finished.
func TestFeedbackLogUploadOutcomeForEachAnswer(t *testing.T) {
	cases := []struct {
		result       *UploadLogsResult
		errorMessage string
		want         string
	}{
		{result: &UploadLogsResult{}, want: FeedbackLogUploadOutcomeUploaded},
		{
			result: &UploadLogsResult{Error: &UploadLogsError{Message: "Rate limited. One log upload per network per 5m0s."}},
			want:   FeedbackLogUploadOutcomeRateLimited,
		},
		{
			result: &UploadLogsResult{Error: &UploadLogsError{Message: "Log file exceeds the maximum upload size 100mb."}},
			want:   FeedbackLogUploadOutcomeFailed,
		},
		{errorMessage: "503 Log file storage is unavailable.", want: FeedbackLogUploadOutcomeFailed},
		{result: &UploadLogsResult{}, errorMessage: "context canceled", want: FeedbackLogUploadOutcomeFailed},
		{want: FeedbackLogUploadOutcomeFailed},
		{errorMessage: errUploadLogsRpcClosed.Error(), want: FeedbackLogUploadOutcomeUnconfirmed},
		{errorMessage: errUploadLogsUnreported.Error(), want: FeedbackLogUploadOutcomeUnconfirmed},
	}
	for _, c := range cases {
		if got := FeedbackLogUploadOutcomeFor(c.result, c.errorMessage); got != c.want {
			t.Errorf("the outcome of %+v, %q is %q, want %q", c.result, c.errorMessage, got, c.want)
		}
	}
}
