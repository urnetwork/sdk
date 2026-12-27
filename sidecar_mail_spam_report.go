//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_spam_report.go -- the question before the first spam report
// (DESIGN.md §15.9's mail tool 3; DESIGN-UI.md B20): once a message that was sent
// through URnetwork is marked as spam, the notice of that change says that a report
// would go out (SidecarMailNotice.AsksReport), and the person reads what one sends
// and answers. Unanswered, nothing is sent, and the next such message asks again.

import (
	"context"
)

// Where the desk asks about reports. A test's mailbox need not.
type sidecarMailSpamReportSource interface {
	// Whether the person has to read what a report sends before the message, just
	// marked as spam, is reported.
	asksSpamReport(ctx context.Context, id string) bool
	// Turns the reports to URnetwork on, this message's among them, or off.
	answerSpamReport(ctx context.Context, id string, report bool) error
}

// The notice of change also asks, where its message would be reported.
func (self *sidecarMailDesk) askSpamReport(change *sidecarMailChange) {
	source, ok := self.source.(sidecarMailSpamReportSource)
	if !ok {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.reportAsks, func(ctx context.Context) (bool, error) {
		return source.asksSpamReport(ctx, change.mail.id), nil
	}, func(asks bool, err error) {
		if err == nil && asks {
			self.setAsksReport(change.number, change.mail.id, true)
		}
	})
}

// Has the notice with number ask, or no longer. One that no longer shows asks
// nothing.
func (self *sidecarMailDesk) setAsksReport(number int64, id string, asks bool) {
	self.change(func(state *sidecarMailDeskState) {
		if state.notice == nil || state.notice.Number != number || state.notice.AsksReport == asks {
			return
		}
		notice := *state.notice
		notice.AsksReport = asks
		state.notice = &notice
		state.reportId = id
	})
}

// The person read what a report sends, on the notice with number: report tells
// URnetwork of this message and of the spam to come, and otherwise nothing is
// reported.
func (self *sidecarMailDesk) answerSpamReport(number int64, report bool) {
	source, ok := self.source.(sidecarMailSpamReportSource)
	if !ok {
		return
	}
	self.do(func() {
		state := self.current()
		if state.notice == nil || state.notice.Number != number || !state.notice.AsksReport {
			return
		}
		id := state.reportId
		self.setAsksReport(number, id, false)
		sidecarViewSend(self.sidecarView, &self.reportSends, func(ctx context.Context) (bool, error) {
			return true, source.answerSpamReport(ctx, id, report)
		}, func(_ bool, err error) {
			if err != nil {
				// it does not stand: the same notice asks again
				self.setAsksReport(number, id, true)
			}
		})
	})
}

// The person read what a spam report sends, on the notice with number
// (SidecarMailNotice.AsksReport), and answered.
func (self *SidecarMailListViewController) AnswerSpamReport(number int64, report bool) {
	self.desk.answerSpamReport(number, report)
}

// The person read what a spam report sends, on the notice with number
// (SidecarMailNotice.AsksReport), and answered.
func (self *SidecarMailMessageViewController) AnswerSpamReport(number int64, report bool) {
	self.desk.answerSpamReport(number, report)
}
