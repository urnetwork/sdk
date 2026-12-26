//go:build !ios_extension && !sidecar_page

package sdk

// The log that goes with a feedback from ur.io. A web page has no log files: its program's lines are in the page's
// memory alone (ur.io's pageLog.js). They are masked here as every app's upload is (log_upload.go), the person sees
// the masked text, and what they saw is what goes.

import (
	"archive/zip"
	"bufio"
	"bytes"
	"io"
	"strings"

	"github.com/urnetwork/connect"
)

// The most of a page's log that goes with a feedback, its newest lines.
const pageLogMaxByteCount = 256 * 1024

// The entry's name in the upload's zip.
const pageLogEntryName = "ur.io.log.INFO"

// The newest whole lines of text, masked. An error when nothing can be masked, and then nothing may go.
func maskPageLog(text string) (string, error) {
	redactor, err := newLogRedactor()
	if err != nil {
		return "", err
	}
	if pageLogMaxByteCount < len(text) {
		text = text[len(text)-pageLogMaxByteCount:]
		// the first line may be cut, and a cut secret is not known for one
		_, text, _ = strings.Cut(text, "\n")
	}
	log, err := io.ReadAll(redactor.withoutCutPrivateKey(bufio.NewReader(strings.NewReader(text))))
	if err != nil {
		return "", err
	}
	mask := redactor.linesOf(redactor.maskLogLine)
	masked := &strings.Builder{}
	for line := range strings.Lines(string(log)) {
		masked.WriteString(mask(strings.ToValidUTF8(line, "\uFFFD")))
	}
	return masked.String(), nil
}

// Masks log, which goes with the feedback that is sent next, and answers it as it goes: "" for none, and then none
// goes. A sent feedback takes it along, and a failed one keeps it.
func (vc *FeedbackViewController) setPageLog(log string) string {
	masked, err := maskPageLog(log)
	if err != nil {
		deviceLog(vc.device).Infof("[fbvc]the log can't be masked, so none goes: %v", err)
		masked = ""
	}
	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	vc.pageLog = masked
	return masked
}

func (vc *FeedbackViewController) takePageLog() string {
	vc.stateLock.Lock()
	defer vc.stateLock.Unlock()
	log := vc.pageLog
	vc.pageLog = ""
	return log
}

// Uploads the log to the feedback that was just sent. The listeners hear feedbackPageLogUploading, and then a
// FeedbackLogUploadOutcome* value.
func (vc *FeedbackViewController) uploadPageLog(feedbackId *Id) {
	log := vc.takePageLog()
	if log == "" {
		return
	}
	if feedbackId == nil {
		vc.pageLogChanged(FeedbackLogUploadOutcomeFailed)
		return
	}
	body, err := pageLogZip(log)
	if err != nil {
		vc.pageLogChanged(FeedbackLogUploadOutcomeFailed)
		return
	}
	vc.pageLogChanged(feedbackPageLogUploading)
	callback := connect.NewApiCallback[*UploadLogsResult](func(result *UploadLogsResult, err error) {
		errorMessage := ""
		if err != nil {
			errorMessage = err.Error()
		}
		vc.pageLogChanged(FeedbackLogUploadOutcomeFor(result, errorMessage))
	})
	if vc.uploadPageLogRequest != nil {
		vc.uploadPageLogRequest(feedbackId.String(), body, callback)
		return
	}
	vc.getApi().postLogsZip(feedbackId.String(), body, nil, callback)
}

// The log is on its way.
const feedbackPageLogUploading = "uploading"

func (vc *FeedbackViewController) pageLogChanged(state string) {
	for _, listener := range vc.pageLogListeners.Get() {
		connect.HandleError(func() {
			listener.Message(state)
		})
	}
}

func pageLogZip(log string) (io.Reader, error) {
	body := &bytes.Buffer{}
	zipWriter := zip.NewWriter(body)
	entry, err := zipWriter.Create(pageLogEntryName)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(entry, log); err != nil {
		return nil, err
	}
	if err := zipWriter.Close(); err != nil {
		return nil, err
	}
	return body, nil
}
