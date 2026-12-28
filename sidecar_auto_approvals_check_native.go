//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_auto_approvals_check_native.go -- the check on this device and the person's mark, over the app's own core or, in
// remote mode, the daemon's approvals.check* and approvals.mark (sidecar's safety_check_daemon.go).

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

const (
	sidecarControlMethodApprovalsCheck       = "approvals.check"
	sidecarControlMethodApprovalsCheckGet    = "approvals.check_get"
	sidecarControlMethodApprovalsCheckCancel = "approvals.check_cancel"
	sidecarControlMethodApprovalsMark        = "approvals.mark"
)

// approvals.mark's params: the paired network and the approval.
type sidecarControlApprovalsMarkParams struct {
	Network    string `json:"network,omitempty"`
	ApprovalId string `json:"approval_id"`
}

// The network that the check and a mark name, as the settings do: an app that is not paired asks nothing, since the daemon
// takes a call that names none for the network it hosts.
func sidecarAutoApprovalsPairedNetwork(remote sidecarBackend) (string, error) {
	scope := sidecarAutoApprovalsRemoteScopeOf(remote)
	if scope.closed {
		return "", sidecar.ErrSidecarClosed
	}
	if scope.network == "" || scope.generation <= 0 {
		return "", errSidecarAutoApprovalsUnpaired
	}
	return scope.network, nil
}

// Where the check stands once method, one of approvals.check*, is done: what it does is the same on the core.
func (self *SidecarAutoApprovals) check(ctx context.Context, method string) (sidecarSafetyCheck, error) {
	local, remote, err := self.backend()
	if err != nil {
		return sidecarSafetyCheck{}, err
	}
	if remote != nil {
		network, err := sidecarAutoApprovalsPairedNetwork(remote)
		if err != nil {
			return sidecarSafetyCheck{}, err
		}
		check := &sidecar.SafetyCheck{}
		if err := remote.call(ctx, method, &sidecarControlApprovalsParams{Network: network}, false, check); err != nil {
			return sidecarSafetyCheck{}, err
		}
		return sidecarSafetyCheckOf(check), nil
	}
	switch method {
	case sidecarControlMethodApprovalsCheckGet:
		err = local.GetSafetyCheck(ctx)
	case sidecarControlMethodApprovalsCheckCancel:
		err = local.CancelSafetyCheck()
	}
	if err != nil {
		return sidecarSafetyCheck{}, err
	}
	check, err := local.SafetyCheck(ctx)
	if err != nil {
		return sidecarSafetyCheck{}, err
	}
	return sidecarSafetyCheckOf(check), nil
}

// Saves the person's word that approvalId, which the check approved, should have been asked.
func (self *SidecarAutoApprovals) mark(ctx context.Context, approvalId string) error {
	local, remote, err := self.backend()
	if err != nil {
		return err
	}
	if remote != nil {
		network, err := sidecarAutoApprovalsPairedNetwork(remote)
		if err != nil {
			return err
		}
		var result json.RawMessage
		return remote.call(ctx, sidecarControlMethodApprovalsMark,
			&sidecarControlApprovalsMarkParams{Network: network, ApprovalId: approvalId}, true, &result)
	}
	id, err := sidecar.ParseId(approvalId)
	if err != nil {
		return err
	}
	return local.MarkSafetyApproval(ctx, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}, id)
}
