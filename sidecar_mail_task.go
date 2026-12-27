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
	"github.com/urnetwork/sidecar"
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

// ctx of what the person presses for where this is what it came to before: a no
// to the request that it waits for answers this press. An earlier no answers no
// press: it ended one request, and this one files its own.
func (self *sidecarMailTask) pressed(ctx context.Context) context.Context {
	return sidecarMailPressed(ctx, self.approvalId)
}

// pressed, for a screen that keeps the request it waits for by itself, "" for
// none.
func sidecarMailPressed(ctx context.Context, approvalId string) context.Context {
	if id, err := sidecar.ParseId(approvalId); err == nil {
		return sidecar.WithPersonWaits(ctx, id)
	}
	return sidecar.WithPersonWaits(ctx)
}

// ctx of a mail act for the core: the person asked for it, on a page of this app
// that shows them the button.
func sidecarMailPersonActs(ctx context.Context) context.Context {
	return sidecar.WithPersonStart(ctx, sidecar.SidecarActionMail, sidecar.SidecarActionAliasCreate, sidecar.SidecarActionAliasDelete,
		sidecar.SidecarActionMailUnsubscribe)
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
	return &sidecarMailRefusal{code: sidecarMailErrorIdOf(err), cause: err}
}

// What a person's approval would do, and may be told not to.
type sidecarMailApprovals interface {
	// Whether the approval does nothing any more. False: it was used already, or
	// none waits. The answer may take seconds, since another process may hold the
	// approval: never on a view's goroutine
	withdrawApproval(approvalId string) bool
}

// Withdraws an approval whose answer nobody waits for.
func sidecarMailWithdraw(approvals sidecarMailApprovals, approvalId string) {
	go connect.HandleError(func() {
		approvals.withdrawApproval(approvalId)
	})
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
