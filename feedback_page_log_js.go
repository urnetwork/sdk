//go:build !ios_extension && !sidecar_page && js

package sdk

// Masks the page's log for the feedback that is sent next, and answers it as it goes, for the person to read first.
// An empty log takes it back.
func (vc *FeedbackViewController) SetPageLog(log string) string {
	return vc.setPageLog(log)
}

// What becomes of a sent feedback's log: "uploading", and then a FeedbackLogUploadOutcome* value.
func (vc *FeedbackViewController) AddPageLogListener(listener FeedbackSendErrorListener) Sub {
	callbackId := vc.pageLogListeners.Add(listener)
	return newSub(func() {
		vc.pageLogListeners.Remove(callbackId)
	})
}
