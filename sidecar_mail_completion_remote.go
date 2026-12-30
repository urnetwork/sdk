//go:build !ios_extension && !sidecar_http && !js

package sdk

// A send or a personal address that finishes on approval through `ur daemon` (owner decision 1099): the daemon holds
// the exact action, and this app the session it belongs to. The app's answers are the ones its own core gives
// (sidecar_mail_completion.go).

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// How long the daemon may take to file the request, or to finish an action that needs none.
	sidecarMailOnApprovalStartTimeout = time.Minute
	// As long for a message with files that needs none, a little more than the daemon gives it.
	sidecarMailOnApprovalFilesTimeout = 21 * time.Minute
	// How long one wait may take in the daemon before it is asked for again.
	sidecarMailOnApprovalWait = 25 * time.Second
	// How long the daemon may take past that, and for a withdrawal.
	sidecarMailOnApprovalAnswerTimeout = 5 * time.Second
)

// The refusals of a held action that the app tells apart, the same errors as from its own core.
var sidecarMailOnApprovalErrors = []error{
	sidecar.ErrApprovalDenied,
	sidecar.ErrApprovalRefused,
	sidecar.ErrApprovalCancelled,
	sidecar.ErrApprovalExpired,
	sidecar.ErrMailSendUncertain,
	sidecar.ErrMailConfigUncertain,
	sidecar.ErrMailOnApprovalUnknown,
	sidecar.ErrMailOnApprovalPersonOnly,
	sidecar.ErrMailOnApprovalNotChosen,
	sidecar.ErrMemberTeamScopeRefused,
}

// What holds memberId's actions, for whom the daemon alone holds them. Nil for no member.
func (self *sidecarMailRemoteBackend) completionFor(memberId sidecar.Id) sidecarMailCompletionBackend {
	if memberId == (sidecar.Id{}) {
		return nil
	}
	return &sidecarMailRemoteCompletion{sidecarMailRemoteBackend: self, memberId: memberId}
}

// Whether the daemon is memberId's own and has the methods. Asking after no action files nothing.
func (self *sidecarMailRemoteBackend) completesOnApproval(ctx context.Context, memberId sidecar.Id) (bool, error) {
	if memberId == (sidecar.Id{}) {
		return false, nil
	}
	_, own, err := (&sidecarMailRemoteCompletion{sidecarMailRemoteBackend: self, memberId: memberId}).scope(ctx)
	if errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		return false, nil
	}
	if err != nil || !own {
		return false, err
	}
	params := &sidecar.DaemonMailOnApprovalActionParams{Network: self.networkSelection().network}
	err = sidecarRemoteCall(ctx, self.remote, sidecar.DaemonMethodMailOnApprovalWait, params, false, nil)
	switch {
	case errors.Is(err, errSidecarRemoteNoMethod):
		return false, nil
	case err == nil, sidecarRemoteRefused(err) && !sidecarRemoteUnanswered(err):
		return true, nil
	}
	return false, err
}

// The daemon's actions for one member of this device.
type sidecarMailRemoteCompletion struct {
	*sidecarMailRemoteBackend
	memberId sidecar.Id
}

// The enrollment and member an action is started for, with the person's choice. Its network is the one the app follows,
// which an app that never paired this daemon knows from the daemon's status alone. That network has several people in a
// team, so nothing is started before the daemon has said that its sidecar is this app's member's: another member's is
// refused, with no ordinary send or address in its place, and so is one whose enrollment changed as it was asked. False
// where the daemon does not say whose it is, or this app knows no enrollment of it, which then keeps the ordinary
// approval.
func (self *sidecarMailRemoteCompletion) scope(ctx context.Context) (*sidecar.DaemonMailOnApprovalParams, bool, error) {
	remote, attached := self.remote.(*sidecarRemoteBackend)
	networkId, err := sidecar.ParseId(self.networkSelection().network)
	if !attached || err != nil {
		return nil, false, nil
	}
	enrollment, _ := sidecarDaemonEnrollmentOf(remote, networkId, self.memberId)
	callCtx, cancel := context.WithTimeout(ctx, sidecarMailOnApprovalAnswerTimeout)
	defer cancel()
	own, err := enrollment.ownedByMember(callCtx)
	if err != nil {
		return nil, false, sidecarMailNotStarted(ctx, err)
	}
	return &sidecar.DaemonMailOnApprovalParams{MemberReviewScope: enrollment.scope(), WhenApproved: true}, own, nil
}

// The error of a session that failed before an action was started: a daemon that does not answer, and not an action
// whose outcome nobody knows.
func sidecarMailNotStarted(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if sidecarRemoteRefused(err) && !sidecarRemoteUnanswered(err) || errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		return err
	}
	return fmt.Errorf("%w: %v", errSidecarRemoteNotSent, err)
}

// See sidecarMailCompletionBackend.
func (self *sidecarMailRemoteCompletion) sendOnApproval(ctx context.Context, draft *SidecarDraft, pending func(sidecar.Id)) (string, error) {
	scope, own, err := self.scope(ctx)
	if err != nil {
		return "", err
	}
	if !own {
		return self.send(ctx, draft)
	}
	drafted := sidecarControlMailDraftOf("", draft)
	startTimeout := sidecarMailOnApprovalStartTimeout
	if 0 < len(drafted.Files) {
		startTimeout = sidecarMailOnApprovalFilesTimeout
	}
	reply, err := self.completeOnApproval(ctx, scope.Network, sidecar.DaemonMethodMailOnApprovalSend, startTimeout, &sidecar.DaemonMailOnApprovalSendParams{
		DaemonMailOnApprovalParams: *scope,
		From:                       drafted.From, To: drafted.To, Cc: drafted.Cc, Bcc: drafted.Bcc, Subject: drafted.Subject, Text: drafted.Text,
		InReplyTo: drafted.InReplyTo, References: drafted.References, ReplySubject: drafted.ReplySubject, DraftId: drafted.DraftId, Files: drafted.Files,
		AgainMillis: drafted.AgainMillis,
	}, sidecar.ErrMailSendUncertain, pending)
	if errors.Is(err, errSidecarRemoteNoMethod) {
		return self.send(ctx, draft)
	}
	if err != nil {
		return "", err
	}
	if reply.Send == nil {
		return "", errSidecarMailSendEmpty
	}
	result := &sidecar.MailSendResult{SendId: reply.Send.SendId, SentBefore: sidecarControlSentBefore(reply.Send.SentBeforeMillis)}
	for _, recipient := range reply.Send.Recipients {
		if recipient != nil {
			result.Recipients = append(result.Recipients, &sidecar.MailSendRecipient{Address: recipient.Address, Outcome: sidecar.MailSendOutcome(recipient.Outcome), Limit: recipient.Limit})
		}
	}
	return sidecarMailSubmitted(result)
}

// See sidecarMailCompletionBackend.
func (self *sidecarMailRemoteCompletion) createAddressOnApproval(ctx context.Context, localPart string, pending func(sidecar.Id)) (string, error) {
	ordinary := func() (string, error) {
		alias, err := self.createAlias(ctx, localPart)
		if err != nil {
			return "", err
		}
		return alias.Address, nil
	}
	scope, own, err := self.scope(ctx)
	if err != nil {
		return "", err
	}
	if !own {
		return ordinary()
	}
	reply, err := self.completeOnApproval(ctx, scope.Network, sidecar.DaemonMethodMailOnApprovalAddress, sidecarMailOnApprovalStartTimeout,
		&sidecar.DaemonMailOnApprovalAddressParams{DaemonMailOnApprovalParams: *scope, LocalPart: localPart},
		sidecar.ErrMailConfigUncertain, pending)
	if errors.Is(err, errSidecarRemoteNoMethod) {
		return ordinary()
	}
	if err != nil {
		return "", err
	}
	if reply.Address == "" {
		return "", errSidecarMailNotLanded("make addresses through its daemon (it answered no address)")
	}
	return reply.Address, nil
}

// Starts one action of network on a session of its own and follows it to its end. The session is what the daemon holds the action
// for: ctx's end closes it, which takes back an action whose use is not claimed. uncertain is the error of an action
// that may have been done where no answer came.
func (self *sidecarMailRemoteCompletion) completeOnApproval(ctx context.Context, network string, method string, startTimeout time.Duration, params any, uncertain error,
	pending func(sidecar.Id)) (*sidecar.DaemonMailOnApprovalReply, error) {
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	call := func(timeout time.Duration, method string, params any, confirmed bool) (*sidecar.DaemonMailOnApprovalReply, error) {
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		if err := session.open(callCtx); err != nil {
			return nil, sidecarMailNotStarted(ctx, err)
		}
		reply := &sidecar.DaemonMailOnApprovalReply{}
		err := sidecarRemoteKnown(session.call(callCtx, method, params, confirmed, reply), sidecarMailOnApprovalErrors...)
		if ctx.Err() == nil && sidecarRemoteUnanswered(err) {
			return nil, fmt.Errorf("%w: %w", uncertain, err)
		}
		if err != nil {
			return nil, err
		}
		return reply, nil
	}
	reply, err := call(startTimeout, method, params, true)
	if err != nil {
		return nil, err
	}
	if reply.Done || reply.Action == nil || reply.ApprovalId == nil {
		return sidecarMailOnApprovalEnd(reply)
	}
	approvalId := *reply.ApprovalId
	held := &sidecarMailHeldAction{network: network, actionId: *reply.Action}
	self.setHeldAction(approvalId, held)
	defer self.setHeldAction(approvalId, nil)
	pending(approvalId)

	waiting := held.params()
	waiting.WaitMs = sidecarMailOnApprovalWait.Milliseconds()
	var lost error
	for {
		reply, err = call(sidecarMailOnApprovalWait+sidecarMailOnApprovalAnswerTimeout, sidecar.DaemonMethodMailOnApprovalWait, waiting, false)
		switch {
		case err == nil && reply.Done:
			return sidecarMailOnApprovalEnd(reply)
		case err == nil:
			lost = nil
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case lost != nil && (!sidecarRemoteRefused(err) || errors.Is(err, sidecar.ErrMailOnApprovalUnknown)):
			// no daemon, or another one, which knows nothing of it
			return nil, lost
		case sidecarRemoteRefused(err) && !sidecarRemoteUnanswered(err):
			return nil, err
		default:
			// The session is gone, so the daemon took the action back unless its use was claimed. Ask once how it ended.
			lost = fmt.Errorf("%w: %w", uncertain, err)
		}
	}
}

// An ended action's reply. An ordinary approval finishes nothing by itself: it is the error it is in process.
func sidecarMailOnApprovalEnd(reply *sidecar.DaemonMailOnApprovalReply) (*sidecar.DaemonMailOnApprovalReply, error) {
	if reply.Send == nil && reply.Address == "" && reply.ApprovalId != nil {
		return nil, &sidecar.ApprovalPendingError{ApprovalId: *reply.ApprovalId}
	}
	return reply, nil
}

// The action as the daemon's methods take it.
func (self *sidecarMailHeldAction) params() *sidecar.DaemonMailOnApprovalActionParams {
	return &sidecar.DaemonMailOnApprovalActionParams{Network: self.network, Action: self.actionId}
}

// Keeps which action waits for approvalId, or with none forgets it.
func (self *sidecarMailRemoteBackend) setHeldAction(approvalId sidecar.Id, held *sidecarMailHeldAction) {
	self.heldLock.Lock()
	defer self.heldLock.Unlock()
	if held == nil {
		delete(self.approvalIdActions, approvalId)
		return
	}
	if self.approvalIdActions == nil {
		self.approvalIdActions = map[sidecar.Id]*sidecarMailHeldAction{}
	}
	self.approvalIdActions[approvalId] = held
}

// See sidecarMailWithdrawBackend. A session of its own, since the action's waits in the daemon and the app's one may be
// behind another call. A daemon that does not answer took nothing back that this app knows of: the action's own result
// says how it ended.
func (self *sidecarMailRemoteBackend) withdrawApproval(approvalId sidecar.Id) bool {
	held := func() *sidecarMailHeldAction {
		self.heldLock.Lock()
		defer self.heldLock.Unlock()
		return self.approvalIdActions[approvalId]
	}()
	if held == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), sidecarMailOnApprovalAnswerTimeout)
	defer cancel()
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	reply := &sidecar.DaemonMailOnApprovalWithdrawReply{}
	err := session.call(ctx, sidecar.DaemonMethodMailOnApprovalWithdraw, held.params(), false, reply)
	return err == nil && reply.Withdrawn
}
