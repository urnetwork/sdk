//go:build !sidecar_page

package sdk

import (
	"slices"
	"strings"
)

// The answer a campaign email's feedback link carries (ur.io/f/<token>?why=x),
// sent with the feedback that link opened (FeedbackSendArgs.EmailReason) so
// the server stores it with the feedback row. Before, the why= reached only
// the client events and the server's own events.
//
// The value set is the emails' reason ids, as the server names them: the
// onboarding feedback email's four "what got in the way" buttons
// (onboarding.Reason*) and the re-engagement R2 email's five (the
// ReengageReason* answers, reengagement.R2Reasons). The ur.io landing page
// forwards the reason it resolved to the app, which is one of the onboarding
// four; when the landing could not resolve the link in time it forwards the
// link's own value. Older onboarding links carried 1..4.
//
// Only these ids ever leave the device as an email reason: anything else, free
// text included, is no reason.

// The onboarding feedback email's reasons ("not_needed" and "other" are the
// R2 email's too).
const (
	feedbackEmailReasonNotNeeded  = "not_needed"
	feedbackEmailReasonNotWorking = "not_working"
	feedbackEmailReasonTrust      = "trust"
	feedbackEmailReasonOther      = "other"
)

// Every reason id an email's feedback link carries.
var feedbackEmailReasons = []string{
	feedbackEmailReasonNotNeeded,
	feedbackEmailReasonNotWorking,
	feedbackEmailReasonTrust,
	feedbackEmailReasonOther,
	ReengageReasonStopped,
	ReengageReasonSlow,
	ReengageReasonSwitched,
}

// The email reason for the why= of the link that opened the feedback form:
// one of feedbackEmailReasons, an older onboarding link's 1..4 named as its
// id, or "" for anything else.
func feedbackEmailReason(why string) string {
	why = strings.TrimSpace(why)
	switch why {
	case "1":
		return feedbackEmailReasonNotNeeded
	case "2":
		return feedbackEmailReasonNotWorking
	case "3":
		return feedbackEmailReasonTrust
	case "4":
		return feedbackEmailReasonOther
	}
	if slices.Contains(feedbackEmailReasons, why) {
		return why
	}
	return ""
}
