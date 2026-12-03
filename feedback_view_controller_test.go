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
func TestFeedbackSendFailureReportsError(t *testing.T) {
	events := sendTestFeedback(t, errors.New("503 Service Unavailable"))
	want := []string{"sending:true", "error:503 Service Unavailable", "sending:false"}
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
