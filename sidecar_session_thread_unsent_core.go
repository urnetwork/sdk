//go:build !ios_extension && !js

package sdk

type sidecarThreadUnsentListener func(approvalIds []string)

func (self sidecarThreadUnsentListener) ApprovalsChanged(pending *SidecarApprovalList) {
	if pending == nil {
		return
	}
	approvalIds := []string{}
	for _, item := range pending.getAll() {
		if item.AnswerUnsent && item.ApprovalId != nil {
			approvalIds = append(approvalIds, item.ApprovalId.String())
		}
	}
	self(approvalIds)
}

// See sidecarThreadUnsentAnswers.
func (self *sidecarHarnessThreadSource) unsentAnswers(changed func(approvalIds []string)) func() {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return func() {}
	}
	return approvals.AddPendingListener(sidecarThreadUnsentListener(changed)).Close
}

// See sidecarThreadUnsentAnswers.
func (self *sidecarLinkThreadSource) unsentAnswers(changed func(approvalIds []string)) func() {
	if answers, ok := self.record.(sidecarThreadUnsentAnswers); ok {
		return answers.unsentAnswers(changed)
	}
	return func() {}
}
