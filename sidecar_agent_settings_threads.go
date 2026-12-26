//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_settings_threads.go -- the weekly digest and the standing approvals, between the core and Settings >
// Agents.

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/urnetwork/sidecar"
)

var errSidecarThreadsUnavailable = errors.New("open threads unavailable")

// The digest of what is left open; off for nil.
func sidecarAgentDigestOfWeekly(weekly *sidecar.ThreadWeekly) (*sidecarAgentDigest, error) {
	if weekly == nil {
		return &sidecarAgentDigest{}, nil
	}
	digest := &sidecarAgentDigest{on: true, day: int(weekly.Day), hour: weekly.Hour, minute: weekly.Minute}
	if !digest.valid() {
		return nil, errSidecarThreadsUnavailable
	}
	return digest, nil
}

// As the core keeps it: nil for off.
func (self sidecarAgentDigest) weekly() *sidecar.ThreadWeekly {
	if !self.on {
		return nil
	}
	return &sidecar.ThreadWeekly{Day: time.Weekday(self.day), Hour: self.hour, Minute: self.minute}
}

// All of them, or an error: one that can't be shown would be one that nobody sees.
func sidecarAgentApprovalsOfPolicies(policies []sidecar.ThreadFinishPolicy) ([]sidecarAgentApproval, error) {
	approvals := []sidecarAgentApproval{}
	for _, policy := range policies {
		approval := sidecarAgentApproval{
			repository: policy.Repository, target: policy.Target, remote: policy.Remote, destination: policy.Destination,
			practice: policy.Practice, standing: policy.Standing, approvalId: policy.ApprovalId, allowedMs: policy.AllowedMs,
		}
		for _, name := range []string{approval.repository, approval.target, approval.remote, approval.destination} {
			if strings.TrimSpace(name) == "" || strings.ContainsFunc(name, unicode.IsControl) {
				return nil, errSidecarThreadsUnavailable
			}
		}
		if approval.practice != "merge" && approval.practice != "pull_request" || slices.Contains(approvals, approval) {
			return nil, errSidecarThreadsUnavailable
		}
		approvals = append(approvals, approval)
	}
	return approvals, nil
}

// The exact scope that is taken back.
func (self sidecarAgentApproval) policy() *sidecar.ThreadFinishPolicy {
	return &sidecar.ThreadFinishPolicy{
		Repository: self.repository, Target: self.target, Remote: self.remote, Destination: self.destination,
		Practice: self.practice, Standing: self.standing, ApprovalId: self.approvalId, AllowedMs: self.allowedMs,
	}
}
