//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_spam_report_ask.go -- a person's report of spam from the lists and
// the message (DESIGN.md §15.9's mail tool 3; DESIGN-UI.md B20), over ReportSpam in
// sidecar_mail_spam_report.go. A report is the person's own tap and nothing else:
//
//	marked as spam   the message moves to Spam, and that alone. Where a report of it
//	                 would tell somebody, the notice of the change offers one
//	                 (SidecarMailNotice.AsksReport)
//	in Spam          the message's menu has Report (SidecarMailActReport), whose
//	                 notice offers it, or says that there is nobody to tell
//	AnswerSpamReport the tap. Before the first report the app shows with it what one
//	                 sends (ReportNoticeSeen), so the answer also says that they read it
//
// A report that was sent is not taken back, neither by Undo nor by Not spam.

import (
	"context"
)

// Who a report of a message tells (SidecarMailNotice.ReportTo). Keep these untyped
// so gomobile exports them on every app platform.
const (
	// our spam controls, of a message that was sent through URnetwork: its headers
	SidecarMailReportToUrnetwork = "network"
	// the sender's provider, of another one, where the person turned that on: the
	// whole message, from their address
	SidecarMailReportToProvider = "provider"
)

// What became of a report (SidecarMailNotice.ReportState). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarMailReportSending = "sending"
	SidecarMailReportSent    = "sent"
	// it waits for the person's approval, ReportApprovalId, as each one to a provider
	// does. Once it is given, Report again sends it
	SidecarMailReportWaiting = "waiting"
	// it did not go, and can be tried again: the notice still asks
	SidecarMailReportFailed = "failed"
	// it was refused, and would be again
	SidecarMailReportRefused = "refused"
	// there is nobody to tell of this message, or the person turned that off
	SidecarMailReportNobody = "nobody"
)

// Who a report of a message would tell, "" for nobody.
type sidecarDeskReportAsk struct {
	to         string
	noticeSeen bool
}

// What became of a report, a SidecarMailReport* state.
type sidecarDeskReport struct {
	stateId    string
	approvalId string
}

// Where the desk reports spam. A test's mailbox need not.
type sidecarMailSpamReportSource interface {
	// Marks and sends nothing.
	asksSpamReport(ctx context.Context, id string) (*sidecarDeskReportAsk, error)
	// The person's tap, who has read what a report sends.
	reportSpam(ctx context.Context, id string) (*sidecarDeskReport, error)
	// The person read what a report sends, and sent none.
	readSpamReportNotice(ctx context.Context) error
}

// Report on a message in Spam: its notice asks, or says that there is nobody to
// tell.
func (self *sidecarMailDesk) tapReport(id string) {
	source, ok := self.source.(sidecarMailSpamReportSource)
	if !ok {
		return
	}
	self.do(func() {
		if notice := self.current().notice; notice != nil && notice.Change == SidecarMailActReport && self.current().reportId == id &&
			(notice.AsksReport || notice.ReportState == SidecarMailReportSending) {
			return
		}
		self.changeNumber += 1
		number := self.changeNumber
		self.change(func(state *sidecarMailDeskState) {
			state.notice = &SidecarMailNotice{Number: number, Change: SidecarMailActReport, State: SidecarMailNoticeDone}
			state.undo = nil
		})
		self.askReport(source, number, id, true)
	})
}

// The notice with number offers a report of the message where it would tell
// somebody. tapped is the person's Report, which is always answered.
func (self *sidecarMailDesk) askReport(source sidecarMailSpamReportSource, number int64, id string, tapped bool) {
	sidecarViewAsk(self.sidecarView, &self.reportAsks, func(ctx context.Context) (*sidecarDeskReportAsk, error) {
		return source.asksSpamReport(ctx, id)
	}, func(ask *sidecarDeskReportAsk, err error) {
		self.changeReport(number, func(state *sidecarMailDeskState, notice *SidecarMailNotice) {
			switch {
			case err != nil || ask == nil:
				if tapped {
					notice.ReportState = SidecarMailReportFailed
				}
			case ask.to != "":
				state.reportId = id
				notice.AsksReport, notice.ReportTo, notice.ReportNoticeSeen = true, ask.to, ask.noticeSeen
			case tapped:
				notice.ReportState = SidecarMailReportNobody
			}
		})
	})
}

// Changes the notice with number. One that no longer shows stays gone.
func (self *sidecarMailDesk) changeReport(number int64, change func(state *sidecarMailDeskState, notice *SidecarMailNotice)) {
	self.change(func(state *sidecarMailDeskState) {
		if state.notice == nil || state.notice.Number != number {
			return
		}
		notice := *state.notice
		state.notice = &notice
		change(state, &notice)
	})
}

// The person's answer on the notice with number.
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
		id, noticeSeen := state.reportId, state.notice.ReportNoticeSeen
		self.changeReport(number, func(state *sidecarMailDeskState, notice *SidecarMailNotice) {
			notice.AsksReport, notice.ReportState = false, ""
			if report {
				// Undo waits: a report makes the message spam again
				notice.ReportState, notice.ReportNoticeSeen, notice.CanUndo = SidecarMailReportSending, true, false
			}
		})
		if !report {
			if !noticeSeen {
				sidecarViewSend(self.sidecarView, &self.reportSends, func(ctx context.Context) (bool, error) {
					return true, source.readSpamReportNotice(ctx)
				}, func(_ bool, err error) {
					// where it was not kept, the next one shows it again
				})
			}
			return
		}
		sidecarViewSend(self.sidecarView, &self.reportSends, func(ctx context.Context) (*sidecarDeskReport, error) {
			return source.reportSpam(ctx, id)
		}, func(made *sidecarDeskReport, err error) {
			if err != nil || made == nil {
				made = &sidecarDeskReport{stateId: SidecarMailReportFailed}
			}
			self.changeReport(number, func(state *sidecarMailDeskState, notice *SidecarMailNotice) {
				notice.ReportState, notice.ReportApprovalId = made.stateId, made.approvalId
				notice.AsksReport = made.stateId == SidecarMailReportFailed
				notice.CanUndo = state.undo != nil
			})
		})
	})
}

// The person's answer on the notice with number (SidecarMailNotice.AsksReport):
// report is their tap on Report, once they have read what a report sends.
func (self *SidecarMailListViewController) AnswerSpamReport(number int64, report bool) {
	self.desk.answerSpamReport(number, report)
}

// The person's answer on the notice with number (SidecarMailNotice.AsksReport):
// report is their tap on Report, once they have read what a report sends.
func (self *SidecarMailMessageViewController) AnswerSpamReport(number int64, report bool) {
	self.desk.answerSpamReport(number, report)
}
