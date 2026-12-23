//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_task.go -- what became of one thing a person asked of their mail,
// for the screens of Burner that change more than a message: a category, a group,
// the senders and the settings. It is asked once, and only the person asks it
// again.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/connect"
)

// What became of it (SidecarMailTask.State). Keep these untyped so gomobile
// exports them on every app platform.
const (
	// nothing was asked, or the answer was seen
	SidecarMailTaskNone    = ""
	SidecarMailTaskRunning = "running"
	SidecarMailTaskDone    = "done"
	// a person must approve it first: ApprovalId. Nothing was done, and it is
	// asked again after
	SidecarMailTaskWaiting = "waiting"
	// it was not done: ErrorId
	SidecarMailTaskRefused = "refused"
	// no answer came, so it may have been done: what stands is read again
	SidecarMailTaskUnknown = "unknown"
)

// Something a person asked for.
type SidecarMailTask struct {
	// a SidecarMailTask* value
	State string `json:"state"`
	// the approval it waits for, "" for none
	ApprovalId string `json:"approval_id"`
	// the refusal's code, "" for none
	ErrorId string `json:"error_id"`
}

// A task in a controller's state. The zero value is none.
type sidecarMailTask struct {
	state      string
	approvalId string
	errorId    string
}

func (self *sidecarMailTask) running() bool {
	return self.state == SidecarMailTaskRunning
}

func (self *sidecarMailTask) snapshot() *SidecarMailTask {
	return &SidecarMailTask{State: self.state, ApprovalId: self.approvalId, ErrorId: self.errorId}
}

// The task that ended with err.
func sidecarMailTaskOf(err error) sidecarMailTask {
	if err == nil {
		return sidecarMailTask{state: SidecarMailTaskDone}
	}
	var refusal *sidecarMailRefusal
	switch {
	case !errors.As(err, &refusal) || refusal.unknown:
		return sidecarMailTask{state: SidecarMailTaskUnknown, errorId: sidecarMailErrorIdOf(err)}
	case refusal.approvalId != "":
		return sidecarMailTask{state: SidecarMailTaskWaiting, approvalId: refusal.approvalId}
	}
	return sidecarMailTask{state: SidecarMailTaskRefused, errorId: refusal.code}
}

// Why a step before the one that counts ended an act: what the person asked for
// was not done, whatever is known of the step itself.
func sidecarMailNotDone(err error) error {
	var refusal *sidecarMailRefusal
	if errors.As(err, &refusal) && refusal.approvalId != "" {
		return err
	}
	return &sidecarMailRefusal{code: sidecarMailErrorIdOf(err)}
}

// Withdraws an approval that waits once its member is not signed in any more:
// what they had asked for is not done then. The screen they asked on may have
// closed by then, so this asks by itself, until ctx ends with the wait. withdraw
// is nil for a view that never closes, whose left hook does it.
func sidecarMailWatchApproval(ctx context.Context, interval time.Duration, checkMember func() bool, withdraw func()) {
	go connect.HandleError(func() {
		for sidecarViewWait(ctx, interval) == nil {
			if checkMember() {
				continue
			}
			if withdraw != nil {
				withdraw()
			}
			return
		}
	})
}
