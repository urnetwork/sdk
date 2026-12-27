//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_unsent.go -- the person's answers to the approvals that wait in a thread, given on this device
// and not sent yet, as while it is offline. The thread hears of an answer only once it was sent, so until then its card
// says that the answer waits, and doesn't ask again.

import (
	"slices"
)

// What a thread's source has too where the person's own answers can be read.
type sidecarThreadUnsentAnswers interface {
	// calls changed with the ids of the approvals that were answered here and whose answers aren't sent, on any thread,
	// soon and whenever they may have changed, until end is called
	unsentAnswers(changed func(approvalIds []string)) (end func())
}

// Listens while the page shows and an approval waits in the thread. On the view's goroutine.
func (self *SidecarSessionThreadViewController) followUnsentAnswers() {
	source, ok := self.source.(sidecarThreadUnsentAnswers)
	if !ok {
		return
	}
	if !slices.ContainsFunc(self.current().facts.waiting, func(row *SidecarThreadRow) bool { return row.Approval != nil && row.Approval.State == "" }) {
		self.endUnsentAnswers()
		return
	}
	if self.unsentEnd == nil {
		self.unsentEnd = source.unsentAnswers(func(approvalIds []string) {
			self.do(func() {
				if !slices.Equal(self.current().unsentAnswers, approvalIds) {
					self.change(func(state *sidecarThreadState) { state.unsentAnswers = approvalIds })
				}
			})
		})
	}
}

// On the view's goroutine.
func (self *SidecarSessionThreadViewController) endUnsentAnswers() {
	if self.unsentEnd != nil {
		self.unsentEnd()
		self.unsentEnd = nil
	}
}

// Whether the person answered row's approval here and the answer isn't sent.
func (self *sidecarThreadState) isUnsent(row *SidecarThreadRow) bool {
	return row.Approval != nil && row.Approval.State == "" && slices.Contains(self.unsentAnswers, row.Approval.ApprovalId)
}
