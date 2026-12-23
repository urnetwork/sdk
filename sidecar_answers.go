//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_answers.go -- what the answers of a Sidecar's calls are written with.

import (
	"errors"
	"fmt"
	"time"

	"github.com/urnetwork/sidecar"
)

// The prefix of a result's Value while an outward action waits for a decision, before the approval's id (§18.5's
// gate). A format value: apps read it.
const sidecarApprovalPendingPrefix = "approval_pending:"

// Unix milliseconds, 0 for the zero time.
func sidecarMillisOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// A call's result from what the core answered: value on success; approval_pending:<id> when the core's gate
// (Sidecar.Authorize) holds the action for a person, so no wrapper adds a second check; a refusal's code where it
// has one. A pending action is not Ok: it has not happened.
func sidecarResultOf(value string, err error) *SidecarResult {
	if err == nil {
		return &SidecarResult{Ok: true, Value: value}
	}
	var pending *sidecar.ApprovalPendingError
	if errors.As(err, &pending) {
		return &SidecarResult{
			Value:   sidecarApprovalPendingPrefix + pending.ApprovalId.String(),
			Message: fmt.Sprintf("approval %s is pending", pending.ApprovalId),
		}
	}
	var revokeErr *sidecar.DeviceRevokeError
	if errors.As(err, &revokeErr) {
		return &SidecarResult{Code: revokeErr.Code, Message: revokeErr.Error()}
	}
	var mintRefusal *sidecarChildMintRefusal
	if errors.As(err, &mintRefusal) {
		return &SidecarResult{Code: mintRefusal.code, Message: mintRefusal.message}
	}
	return &SidecarResult{Message: err.Error()}
}

// An API refusal, including the stable code an app uses to distinguish it.
type sidecarChildMintRefusal struct {
	code    string
	message string
}

func (self *sidecarChildMintRefusal) Error() string {
	return self.message
}
