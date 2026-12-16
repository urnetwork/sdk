//go:build !ios_extension && !js

// Burner's Unsubscribe (DESIGN-UI.md B19; DESIGN.md §15.9's Mail tools item 1, owner decision 918; QD-1753): one call
// on the inbox beside sidecar_mail_inbox.go's, over SidecarMail's read backend, the core's MailClient.Unsubscribe in
// process or ur daemon's mail.unsubscribe, which calls it, so both answer alike.
//
//	Unsubscribe(id)  a person's tap on a message's Unsubscribe, the message by its id as a list names it. The core
//	                 sends one RFC 8058 one-click POST to the list's https URL, through the network's egress, and only
//	                 for an inbox's or a group's message whose list fields a DKIM signature that passed at reception
//	                 covers (sidecar/mail_unsubscribe.go). The request is an outward action (I-8), so the first tap
//	                 files an approval and answers {"ok": true, "unsubscribe": {"state": "pending", "approval_id"}};
//	                 once a person approves it, the next tap sends it and answers {"ok": true, "unsubscribe":
//	                 {"state": "sent" or "refused", "status"}}, the list's answer kept as nothing more. A refusal
//	                 answers {"ok": false, "code", "message"}, the code one of the MAIL_UNSUBSCRIBE_ codes below or
//	                 SidecarMail's: MAIL_INVALID for an id out of shape or a message this device's view does not hold
//
// Both backends send it as the person's act: the local one calls the core with Confirmed set, and the remote one sends
// the daemon's Confirm method confirmed, the bound call being the person's tap in the app's UI (D-CORE-13). An answer
// names no URL, address or header (I-13). Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The control method the remote backend calls, as cli's daemon_mail_unsubscribe.go names it.
const sidecarControlMethodMailUnsubscribe = "mail.unsubscribe"

// The refusal codes Unsubscribe adds to SidecarMail's. A format value: apps read them.
const (
	// The message is not a received message at one of the network's inbox or group addresses, or it is spam.
	sidecarMailCodeUnsubscribeScope = "MAIL_UNSUBSCRIBE_SCOPE"
	// The message has no single one-click List-Unsubscribe pair the device reads one way.
	sidecarMailCodeUnsubscribeHeader = "MAIL_UNSUBSCRIBE_HEADER"
	// The list's URI is not one https URL the network's egress may reach.
	sidecarMailCodeUnsubscribeTarget = "MAIL_UNSUBSCRIBE_TARGET"
	// No signature that passed at reception covers both list fields.
	sidecarMailCodeUnsubscribeSignature = "MAIL_UNSUBSCRIBE_SIGNATURE"
	// This device has no egress to send it through.
	sidecarMailCodeUnsubscribeEgress = "MAIL_UNSUBSCRIBE_EGRESS"
	// The request may have left with no answer kept: it is never sent again for the same approval.
	sidecarMailCodeUnsubscribeUncertain = "MAIL_UNSUBSCRIBE_UNCERTAIN"
)

// Unsubscribe's state while the approval waits.
const sidecarMailUnsubscribeStatePending = "pending"

// The core's refusals by their codes; the remote backend's arrive as the daemon's text, which holds the error's own.
var sidecarMailUnsubscribeCodes = []struct {
	err  error
	code string
}{
	{err: sidecar.ErrMailUnsubscribeConfirmation, code: sidecarMailCodeRefused},
	{err: sidecar.ErrMailUnsubscribeScope, code: sidecarMailCodeUnsubscribeScope},
	{err: sidecar.ErrMailUnsubscribeHeader, code: sidecarMailCodeUnsubscribeHeader},
	{err: sidecar.ErrMailUnsubscribeTarget, code: sidecarMailCodeUnsubscribeTarget},
	{err: sidecar.ErrMailUnsubscribeSignature, code: sidecarMailCodeUnsubscribeSignature},
	{err: sidecar.ErrMailUnsubscribeEgress, code: sidecarMailCodeUnsubscribeEgress},
	{err: sidecar.ErrMailUnsubscribeUncertain, code: sidecarMailCodeUnsubscribeUncertain},
}

// What a backend that can unsubscribe answers: the list's result, or *sidecar.ApprovalPendingError while a person
// decides.
type sidecarMailUnsubscribeBackend interface {
	unsubscribe(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailUnsubscribeResult, error)
}

// Unsubscribe's answer.
type sidecarMailInboxUnsubscribeAnswer struct {
	Ok          bool                        `json:"ok"`
	Code        string                      `json:"code,omitempty"`
	Message     string                      `json:"message,omitempty"`
	Unsubscribe *sidecarMailUnsubscribeState `json:"unsubscribe,omitempty"`
}

// Where an unsubscribe stands: sent or refused, with the list's status, or pending with its approval's id.
type sidecarMailUnsubscribeState struct {
	State      string `json:"state"`
	Status     int    `json:"status,omitempty"`
	ApprovalId string `json:"approval_id,omitempty"`
}

// The code of an unsubscribe's refusal: its own, else SidecarMail's.
func sidecarMailUnsubscribeCodeOf(err error) string {
	var refusal *sidecarControlError
	remote := errors.As(err, &refusal)
	for _, named := range sidecarMailUnsubscribeCodes {
		if errors.Is(err, named.err) || (remote && strings.Contains(refusal.Message, named.err.Error())) {
			return named.code
		}
	}
	return sidecarMailCodeOf(err)
}

// One unsubscribe from the list that sent the message (the file's comment). Changes nothing the inbox shows, so
// tells no listener.
func (self *SidecarMailInbox) Unsubscribe(messageId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		ref, err := sidecar.ParseMailMessageRef(messageId)
		if err != nil {
			return sidecarMailBookJson(&sidecarMailInboxUnsubscribeAnswer{Code: sidecarMailCodeInvalid, Message: err.Error()})
		}
		return self.answer(false, func(ctx context.Context, backend sidecarMailReadBackend) (any, bool) {
			unsubscriber, ok := backend.(sidecarMailUnsubscribeBackend)
			if !ok {
				err := errSidecarMailNotLanded("unsubscribe from a list")
				return &sidecarMailInboxUnsubscribeAnswer{Code: sidecarMailCodeOf(err), Message: err.Error()}, false
			}
			result, err := unsubscriber.unsubscribe(ctx, ref)
			var pending *sidecar.ApprovalPendingError
			switch {
			case errors.As(err, &pending):
				return &sidecarMailInboxUnsubscribeAnswer{Ok: true, Unsubscribe: &sidecarMailUnsubscribeState{
					State: sidecarMailUnsubscribeStatePending, ApprovalId: pending.ApprovalId.String(),
				}}, true
			case err != nil:
				return &sidecarMailInboxUnsubscribeAnswer{Code: sidecarMailUnsubscribeCodeOf(err), Message: err.Error()}, false
			case result == nil:
				return &sidecarMailInboxUnsubscribeAnswer{Code: sidecarMailCodeUnsubscribeUncertain, Message: sidecar.ErrMailUnsubscribeUncertain.Error()}, false
			}
			return &sidecarMailInboxUnsubscribeAnswer{Ok: true, Unsubscribe: &sidecarMailUnsubscribeState{
				State: result.State, Status: result.Status,
			}}, true
		})
	})
}

// See sidecarMailUnsubscribeBackend: the person's tap in the app's UI, which reaches the core confirmed.
func (self *sidecarMailCoreBackend) unsubscribe(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailUnsubscribeResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.Unsubscribe(ctx, ref, &sidecar.MailUnsubscribeArgs{Confirmed: true})
}

// mail.unsubscribe's params and reply, as cli's daemon_mail_unsubscribe.go names them.
type sidecarControlMailUnsubscribeParams struct {
	Network string `json:"network,omitempty"`
	Id      string `json:"id"`
}

type sidecarControlMailUnsubscribeReply struct {
	State      string      `json:"state,omitempty"`
	Status     int         `json:"status,omitempty"`
	ApprovalId *sidecar.Id `json:"approval_id,omitempty"`
}

// See sidecarMailUnsubscribeBackend: the daemon's mail.unsubscribe, a Confirm method sent confirmed, the bound call
// being the person's tap in the app's UI. A reply naming an approval is pending; one naming neither is none.
func (self *sidecarMailRemoteBackend) unsubscribe(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailUnsubscribeResult, error) {
	var reply *sidecarControlMailUnsubscribeReply
	params := &sidecarControlMailUnsubscribeParams{Network: self.network(), Id: ref.String()}
	if err := self.remote.call(ctx, sidecarControlMethodMailUnsubscribe, params, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "unsubscribe through its daemon")
	}
	switch {
	case reply == nil:
		return nil, errSidecarMailReadEmpty
	case reply.ApprovalId != nil:
		return nil, &sidecar.ApprovalPendingError{ApprovalId: *reply.ApprovalId}
	case reply.State != sidecar.MailUnsubscribeStateSent && reply.State != sidecar.MailUnsubscribeStateRefused:
		return nil, errSidecarMailReadEmpty
	}
	return &sidecar.MailUnsubscribeResult{State: reply.State, Status: reply.Status}, nil
}
