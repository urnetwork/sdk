//go:build !ios_extension && !sidecar_page

// The feedback form: its rules, which every app's form follows, and the
// controller that sends it.
//
// The rules (owner, 2026-12-08: "Fix now, through the SDK"):
//   - Send is enabled for some text or a rating (FeedbackSendEnabled). The
//     Windows and Linux forms sent empty feedback, with no text and no stars.
//   - a rating is 1 to 5 stars, and anything else goes out as star_count 0,
//     the server's no rating (FeedbackSendArgsForForm). The Windows and Linux
//     forms sent their rating control's -1.
//   - a failed send has a kind, which each app words with its own line
//     (FeedbackSendErrorKindFor), never the error's text. The Windows and
//     Linux forms showed the raw transport error.
//   - the email reason clears after a sent feedback only if no newer link set
//     another (FeedbackEmailReasonAfterSend). The Apple form cleared it
//     unconditionally.
//
// The apps that send through the api themselves (Api.SendFeedback, for the
// feedback id their log upload needs) call the same functions the controller
// sends with.

package sdk

import (
	"context"
	"io"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
)

// The star rating's scale: a rating is 1 to 5 stars.
const (
	feedbackRatingMin = 1
	feedbackRatingMax = 5
)

// The kinds of a failed feedback send (FeedbackSendErrorKindFor), each worded
// by the app with its own line.
const (
	// URnetwork refused the send or did not answer. The form keeps its text,
	// so Send is the retry. Every failure is this kind today, and an app
	// words a kind it does not know as this one.
	FeedbackSendErrorKindFailed = "failed"
)

// How a feedback's log upload ended (FeedbackLogUploadOutcomeFor), each worded
// by the app with its own line beside the feedback's id (owner 2026-12-17).
const (
	// The server took the logs.
	FeedbackLogUploadOutcomeUploaded = "uploaded"
	// The server takes one log upload per network per 5 minutes and refused
	// this one (server log_file_controller.go). The feedback itself was sent;
	// a later feedback's logs can go.
	FeedbackLogUploadOutcomeRateLimited = "rate_limited"
	// The upload did not reach the server, or the server refused it for
	// another reason, such as its size. An app words a kind it does not know
	// as this one.
	FeedbackLogUploadOutcomeFailed = "failed"
	// The device's process started the upload, but its answer could not come
	// back over the device rpc: the upload may still have finished.
	FeedbackLogUploadOutcomeUnconfirmed = "unconfirmed"
)

// The server's answer to a log upload it refused for its rate limit begins
// with this (server log_file_controller.go: "Rate limited. One log upload per
// network per 5m0s.").
const feedbackLogUploadRateLimitedMessagePrefix = "Rate limited"

// The outcome of a feedback's log upload (FeedbackLogUploadOutcome*) from the
// answer its callback got (Api.UploadLogs, Device.UploadLogs): the result, and
// the error's text, "" for none. The server answers a refusal in the result
// rather than as an error, so an error is a failure to reach it, but for the
// device rpc's two errors that say the upload started and its answer was lost.
// Exported to gomobile and the c abi.
func FeedbackLogUploadOutcomeFor(result *UploadLogsResult, errorMessage string) string {
	switch {
	case errorMessage == errUploadLogsRpcClosed.Error() || errorMessage == errUploadLogsUnreported.Error():
		return FeedbackLogUploadOutcomeUnconfirmed
	case errorMessage != "" || result == nil:
		return FeedbackLogUploadOutcomeFailed
	case result.Error == nil:
		return FeedbackLogUploadOutcomeUploaded
	case strings.HasPrefix(result.Error.Message, feedbackLogUploadRateLimitedMessagePrefix):
		return FeedbackLogUploadOutcomeRateLimited
	default:
		return FeedbackLogUploadOutcomeFailed
	}
}

// The star_count a feedback carries for the form's rating: 1 to 5 stars as
// they are, and anything else, such as a cleared rating control's -1, as 0.
// The server stores star_count as sent, and 0 is its no rating: the column's
// default, which every feedback sent before the rating existed carries
// (account_feedback.star_count). The feedback.submitted event reads 0 as none
// too.
func feedbackStarCount(rating int) int {
	if rating < feedbackRatingMin || feedbackRatingMax < rating {
		return 0
	}
	return rating
}

// Whether the feedback form's Send is enabled for its text and rating: some
// text that is not only whitespace, or a rating of 1 to 5 stars. A form with
// neither has nothing to send. The form also disables Send while a send is
// out.
// Exported to gomobile and the c abi.
func FeedbackSendEnabled(message string, rating int) bool {
	return strings.TrimSpace(message) != "" || feedbackStarCount(rating) != 0
}

// The feedback the form sends for its text, its rating and the why= of the
// email link that opened it: the text as written, the rating's star_count (0
// for no rating), and only an email's reason id (feedback_email_reason.go).
// nil when Send is not enabled for the form (FeedbackSendEnabled), since
// there is nothing to send.
// Exported to gomobile and the c abi.
func FeedbackSendArgsForForm(message string, rating int, emailReason string) *FeedbackSendArgs {
	if !FeedbackSendEnabled(message, rating) {
		return nil
	}
	return &FeedbackSendArgs{
		Needs: &FeedbackSendNeeds{
			Other: message,
		},
		StarCount:   feedbackStarCount(rating),
		EmailReason: feedbackEmailReason(emailReason),
	}
}

// The kind of a feedback send's answer (Api.SendFeedback): "" when the server
// accepted it, which is a result and no error (FeedbackSendResult carries no
// error of its own, only the feedback id), else a FeedbackSendErrorKind*. The
// error's text is never the line a person reads: a transport error or an http
// status says nothing they can act on.
// Exported to gomobile and the c abi.
func FeedbackSendErrorKindFor(result *FeedbackSendResult, errorMessage string) string {
	if result == nil || errorMessage != "" {
		return FeedbackSendErrorKindFailed
	}
	return ""
}

// The email reason the form keeps once a feedback that carried
// `sentEmailReason` was sent: none when the form's reason is still that one,
// since the email's one answer went with that feedback, else the newer link's,
// which goes with the next feedback. A failed send keeps the reason for the
// retry.
// Exported to gomobile and the c abi.
func FeedbackEmailReasonAfterSend(emailReason string, sentEmailReason string) string {
	if emailReason == sentEmailReason {
		return ""
	}
	return emailReason
}

type IsSendingFeedbackListener interface {
	StateChanged(bool)
}

// The send failed; the argument is its FeedbackSendErrorKind*, which the app
// words with its own line. The form keeps its text so the user can send
// again.
type FeedbackSendErrorListener interface {
	Message(string)
}

// The server accepted the feedback.
type FeedbackSendSuccessListener interface {
	Success()
}

type FeedbackViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device
	// api-only (NewFeedbackViewControllerWithApi): no device, the same
	// controller over the network space api. Exactly one of device / api.
	api *Api
	// replaces the api call when set (tests drive the result without a network)
	sendFeedbackRequest func(args *FeedbackSendArgs, callback SendFeedbackCallback)
	// the same for ur.io's log upload
	uploadPageLogRequest func(feedbackId string, body io.Reader, callback UploadLogsCallback)

	stateLock sync.Mutex

	isSendingFeedback bool
	// the email reason the next feedback carries (SetEmailReason)
	emailReason string
	// ur.io's log for the next feedback, masked, "" for none (feedback_page_log.go)
	pageLog string

	pageLogListeners             *connect.CallbackList[FeedbackSendErrorListener]
	isSendingFeedbackListeners   *connect.CallbackList[IsSendingFeedbackListener]
	feedbackSendErrorListeners   *connect.CallbackList[FeedbackSendErrorListener]
	feedbackSendSuccessListeners *connect.CallbackList[FeedbackSendSuccessListener]
}

func newFeedbackViewController(ctx context.Context, device Device) *FeedbackViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &FeedbackViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		pageLogListeners:             connect.NewCallbackList[FeedbackSendErrorListener](),
		isSendingFeedbackListeners:   connect.NewCallbackList[IsSendingFeedbackListener](),
		feedbackSendErrorListeners:   connect.NewCallbackList[FeedbackSendErrorListener](),
		feedbackSendSuccessListeners: connect.NewCallbackList[FeedbackSendSuccessListener](),
	}
	return vc
}

// NewFeedbackViewControllerWithApi opens the feedback controller over an api
// with no device; the caller owns Close.
func NewFeedbackViewControllerWithApi(ctx context.Context, api *Api) *FeedbackViewController {
	vc := newFeedbackViewController(ctx, nil)
	vc.api = api
	return vc
}

func (vc *FeedbackViewController) getApi() *Api {
	if vc.api != nil {
		return vc.api
	}
	return vc.device.GetApi()
}

func (vc *FeedbackViewController) requestSendFeedback(args *FeedbackSendArgs, callback SendFeedbackCallback) {
	if vc.sendFeedbackRequest != nil {
		vc.sendFeedbackRequest(args, callback)
		return
	}
	vc.getApi().SendFeedback(args, callback)
}

func (vc *FeedbackViewController) Start() {}

func (vc *FeedbackViewController) Stop() {}

func (vc *FeedbackViewController) Close() {
	deviceLog(vc.device).Info("[fbvc]close")

	vc.cancel()
}

func (vc *FeedbackViewController) AddIsSendingFeedbackListener(listener IsSendingFeedbackListener) Sub {
	callbackId := vc.isSendingFeedbackListeners.Add(listener)
	return newSub(func() {
		vc.isSendingFeedbackListeners.Remove(callbackId)
	})
}

// Each send ends with exactly one result, delivered before the sending state
// returns to false, so a listener on both sees the result first.
func (vc *FeedbackViewController) AddFeedbackSendErrorListener(listener FeedbackSendErrorListener) Sub {
	callbackId := vc.feedbackSendErrorListeners.Add(listener)
	return newSub(func() {
		vc.feedbackSendErrorListeners.Remove(callbackId)
	})
}

func (vc *FeedbackViewController) AddFeedbackSendSuccessListener(listener FeedbackSendSuccessListener) Sub {
	callbackId := vc.feedbackSendSuccessListeners.Add(listener)
	return newSub(func() {
		vc.feedbackSendSuccessListeners.Remove(callbackId)
	})
}

func (vc *FeedbackViewController) feedbackSendFailed(kind string) {
	for _, listener := range vc.feedbackSendErrorListeners.Get() {
		connect.HandleError(func() {
			listener.Message(kind)
		})
	}
}

func (vc *FeedbackViewController) feedbackSendSucceeded() {
	for _, listener := range vc.feedbackSendSuccessListeners.Get() {
		connect.HandleError(func() {
			listener.Success()
		})
	}
}

func (vc *FeedbackViewController) isSendingFeedbackChanged(isSending bool) {
	for _, listener := range vc.isSendingFeedbackListeners.Get() {
		connect.HandleError(func() {
			listener.StateChanged(isSending)
		})
	}
}

func (vc *FeedbackViewController) setIsSendingFeedback(isSending bool) {
	func() {
		vc.stateLock.Lock()
		defer vc.stateLock.Unlock()
		vc.isSendingFeedback = isSending
	}()
	vc.isSendingFeedbackChanged(isSending)
}

// Records the why= of the campaign email's feedback link that opened the
// form. The next feedback this controller sends carries it as its email
// reason (FeedbackSendArgs.EmailReason), and a sent feedback clears it unless
// another link set a newer one meanwhile (FeedbackEmailReasonAfterSend): the
// email's one answer goes with the first feedback sent after the link, and a
// failed send keeps it for the retry. Only an email's reason id is kept
// (feedback_email_reason.go); anything else clears it.
func (vc *FeedbackViewController) SetEmailReason(why string) {
	emailReason := feedbackEmailReason(why)
	func() {
		vc.stateLock.Lock()
		defer vc.stateLock.Unlock()
		vc.emailReason = emailReason
	}()
}

// Sends the form's text and rating (FeedbackSendArgsForForm) with the email
// reason. A form Send is not enabled for (FeedbackSendEnabled) sends nothing,
// as does a call while a send is out. Each send ends with one result: a
// success, or a failure's kind (FeedbackSendErrorKindFor).
func (vc *FeedbackViewController) SendFeedback(
	msg string,
	starCount int,
) {
	if !FeedbackSendEnabled(msg, starCount) {
		return
	}

	// check-and-set under the lock so concurrent callers don't both proceed
	enter := false
	emailReason := ""
	func() {
		vc.stateLock.Lock()
		defer vc.stateLock.Unlock()
		if !vc.isSendingFeedback {
			vc.isSendingFeedback = true
			enter = true
			emailReason = vc.emailReason
		}
	}()
	if !enter {
		return
	}
	vc.isSendingFeedbackChanged(true)

	args := FeedbackSendArgsForForm(msg, starCount, emailReason)

	vc.requestSendFeedback(args, SendFeedbackCallback(connect.NewApiCallback[*FeedbackSendResult](
		func(result *FeedbackSendResult, err error) {
			errorMessage := ""
			if err != nil {
				// a call that failed has no answer, whatever it returned
				result = nil
				errorMessage = err.Error()
			}
			// the result goes out before the sending state clears
			if kind := FeedbackSendErrorKindFor(result, errorMessage); kind != "" {
				deviceLog(vc.device).Infof("[fbvc]error sending feedback: %s (%s)", kind, errorMessage)
				vc.feedbackSendFailed(kind)
			} else {
				// the email's answer went with this feedback; a reason set by
				// another link meanwhile stays for the next one
				func() {
					vc.stateLock.Lock()
					defer vc.stateLock.Unlock()
					vc.emailReason = FeedbackEmailReasonAfterSend(vc.emailReason, emailReason)
				}()
				vc.feedbackSendSucceeded()
				vc.uploadPageLog(result.FeedbackId)
			}
			vc.setIsSendingFeedback(false)
		},
	)))
}
