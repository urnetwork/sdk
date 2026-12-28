//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_answer.go -- the devices that can answer the approvals which wait in a thread, read when one
// comes to wait.

import (
	"context"
)

// What a thread's source has too where the member's devices can be read.
type sidecarThreadAnswerDevices interface {
	answerDevices(ctx context.Context) sidecarAnswerDevices
}

// Whether another device may answer row.
func sidecarThreadAnswersOnDevice(row *SidecarThreadRow) bool {
	return row.Approval != nil && row.Approval.State == "" && row.Approval.Evidence.Contains("device")
}

// Reads the devices for the newest approval that waits, once for each. On the view's goroutine.
func (self *SidecarSessionThreadViewController) readAnswerDevices() {
	source, ok := self.source.(sidecarThreadAnswerDevices)
	if !ok {
		return
	}
	approvalId := ""
	for _, row := range self.current().facts.waiting {
		if sidecarThreadAnswersOnDevice(row) {
			approvalId = row.Approval.ApprovalId
		}
	}
	if approvalId == "" || approvalId == self.answersFor {
		return
	}
	self.answersFor = approvalId
	sidecarViewAsk(self.sidecarView, &self.answers, func(ctx context.Context) (sidecarAnswerDevices, error) {
		return source.answerDevices(ctx), nil
	}, func(devices sidecarAnswerDevices, err error) {
		self.change(func(state *sidecarThreadState) { state.answerDevices = devices })
	})
}

// A row that waits, as the snapshot has it.
func (self *sidecarThreadState) waitingRowOf(row *SidecarThreadRow) *SidecarThreadRow {
	isUnsent, namesDevices := self.isUnsent(row), 0 < len(self.answerDevices.names) && sidecarThreadAnswersOnDevice(row)
	if !isUnsent && !namesDevices {
		return row
	}
	shown, approval := row.copied(), *row.Approval
	if approval.AnswerUnsent = isUnsent; namesDevices {
		approval.AnswerDevices, approval.AnswerDevicesMore = self.answerDevices.list(), self.answerDevices.more
	}
	shown.Approval = &approval
	return shown
}
