//go:build !ios_extension

package sdk

import (
	"archive/zip"
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"
)

type pageLogUpload struct {
	feedbackId string
	entries    map[string]string
}

// A controller whose sends and log uploads end as told: sends with err, the upload with result.
func newPageLogTestFeedback(t *testing.T, sendErr func() error, result *UploadLogsResult) (*FeedbackViewController, *[]pageLogUpload, *feedbackEventRecorder) {
	vc := newFeedbackViewController(t.Context(), nil)
	uploads := &[]pageLogUpload{}
	vc.sendFeedbackRequest = func(args *FeedbackSendArgs, callback SendFeedbackCallback) {
		if err := sendErr(); err != nil {
			callback.Result(nil, err)
			return
		}
		callback.Result(&FeedbackSendResult{FeedbackId: NewId()}, nil)
	}
	vc.uploadPageLogRequest = func(feedbackId string, body io.Reader, callback UploadLogsCallback) {
		data, err := io.ReadAll(body)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		upload := pageLogUpload{feedbackId: feedbackId, entries: map[string]string{}}
		for _, file := range reader.File {
			entry, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			text, _ := io.ReadAll(entry)
			upload.entries[file.Name] = string(text)
		}
		*uploads = append(*uploads, upload)
		callback.Result(result, nil)
	}
	states := &feedbackEventRecorder{}
	vc.pageLogListeners.Add(states)
	return vc, uploads, states
}

// What goes is what the person was shown, masked, once, and with the feedback alone that it was given for.
func TestFeedbackPageLogGoesAsItWasShown(t *testing.T) {
	failing := true
	sendErr := func() error {
		if failing {
			return io.ErrUnexpectedEOF
		}
		return nil
	}
	vc, uploads, states := newPageLogTestFeedback(t, sendErr, &UploadLogsResult{})
	defer vc.Close()
	shown := vc.setPageLog("I1226 11:00:00 main.go:1] sign in as sam@example.com from 203.0.113.9\nI1226 11:00:01 main.go:2] ok\n")
	for _, secret := range []string{"sam@example.com", "203.0.113.9"} {
		if strings.Contains(shown, secret) {
			t.Errorf("%q is shown and would go: %s", secret, shown)
		}
	}
	if !strings.Contains(shown, "main.go:2] ok") {
		t.Errorf("the log is %q", shown)
	}
	vc.SendFeedback("it stops", 0)
	if len(*uploads) != 0 {
		t.Fatal("a log went without its feedback")
	}
	failing = false
	vc.SendFeedback("it stops", 0)
	if len(*uploads) != 1 || (*uploads)[0].entries[pageLogEntryName] != shown || len((*uploads)[0].entries) != 1 {
		t.Fatalf("uploads %+v, shown %q", *uploads, shown)
	}
	vc.SendFeedback("one more", 0)
	if len(*uploads) != 1 {
		t.Error("the log went with a feedback that it wasn't given for")
	}
	if got := states.events; !slices.Equal(got, []string{"error:" + feedbackPageLogUploading, "error:" + FeedbackLogUploadOutcomeUploaded}) {
		t.Errorf("heard %q", got)
	}
}

func TestFeedbackPageLogIsTakenBack(t *testing.T) {
	vc, uploads, states := newPageLogTestFeedback(t, func() error { return nil }, &UploadLogsResult{})
	defer vc.Close()
	vc.setPageLog("I1226 11:00:00 main.go:1] ok\n")
	if shown := vc.setPageLog(""); shown != "" {
		t.Errorf("no log is %q", shown)
	}
	vc.SendFeedback("it stops", 0)
	if len(*uploads) != 0 || len(states.events) != 0 {
		t.Errorf("uploads %+v, heard %q", *uploads, states.events)
	}
}

func TestFeedbackPageLogSaysThatItWasRefused(t *testing.T) {
	refused := &UploadLogsResult{Error: &UploadLogsError{Message: "Rate limited. One log upload per network per 5m0s."}}
	vc, _, states := newPageLogTestFeedback(t, func() error { return nil }, refused)
	defer vc.Close()
	vc.setPageLog("I1226 11:00:00 main.go:1] ok\n")
	vc.SendFeedback("it stops", 0)
	if !slices.Contains(states.events, "error:"+FeedbackLogUploadOutcomeRateLimited) {
		t.Errorf("heard %q", states.events)
	}
}

// The newest whole lines are kept, and a private key whose start was cut off stays masked.
func TestPageLogKeepsItsNewestWholeLines(t *testing.T) {
	line := "I1226 11:00:00 main.go:1] a line of the page\n"
	masked, err := maskPageLog("first\n" + strings.Repeat(line, 2*pageLogMaxByteCount/len(line)) + "last\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(masked, "first") || !strings.HasSuffix(masked, "last\n") || !strings.HasPrefix(masked, "I1226") {
		t.Errorf("%d bytes from %q to %q", len(masked), masked[:20], masked[len(masked)-20:])
	}
	key := strings.Repeat("QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo0NTY3ODk=\n", 3)
	masked, err = maskPageLog(key + "-----END PRIVATE KEY-----\nafter\n")
	if err != nil || strings.Contains(masked, "QUJDREVG") || !strings.Contains(masked, "after") {
		t.Errorf("a cut key is %q, %v", masked, err)
	}
}
