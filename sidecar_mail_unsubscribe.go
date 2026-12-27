//go:build !ios_extension && (!js || sidecar_page)

// Burner's Unsubscribe (DESIGN-UI.md B19; DESIGN.md §15.9's Mail tools item 1, owner decision 918; QD-1753): one call
// on the inbox beside sidecar_mail_inbox.go's, over SidecarMail's read backend, the core's MailClient.Unsubscribe in
// process or ur daemon's mail.unsubscribe, which calls it, so both answer alike.
//
//	Unsubscribe(id)   A confirmed tap on a message in one of the owner's inboxes. The core verifies
//	                  the same recent-list and DKIM evidence as the Block Wizard (§15.9.2). An HTTPS
//	                  request spends the existing kind-30 approval and can retry that exact request
//	                  for 48 hours from the first attempt. A signed mailto request queues one reply.
//	                  Pending approval carries its id. Queued means a request awaits delivery or retry.
//	                  Sent and refused are terminal answers. No choice here blocks a sender.
//	                  On a device whose host installed no approval gate, as in a phone's app, it is
//	                  refused: SidecarMail.UnsubscribeOnApproval waits for the approval in its one
//	                  call and has a gate for that call alone (sidecar_mail_completion.go; QD-2025).
//
// A refusal answers {"ok": false, "code", "message"}. The code belongs to this file's MAIL_UNSUBSCRIBE_
// set or SidecarMail's. An invalid message reference answers MAIL_INVALID.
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

// What the codes of an Unsubscribe's own refusals begin with.
const sidecarMailUnsubscribeCodePrefix = "MAIL_UNSUBSCRIBE_"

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
	Ok          bool                         `json:"ok"`
	Code        string                       `json:"code,omitempty"`
	Message     string                       `json:"message,omitempty"`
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

// UnsubscribeOnApproval's result (sidecar_mail_completion.go): the state, a pending approval's id as every mail act names
// it, or a refusal by its code here.
func sidecarMailUnsubscribeResultOf(result *sidecar.MailUnsubscribeResult, err error) *SidecarResult {
	if err == nil && result == nil {
		err = sidecar.ErrMailUnsubscribeUncertain
	}
	if err == nil {
		return sidecarMailResultOf(result.State, nil)
	}
	answer := sidecarMailResultOf("", err)
	if answer.Code != "" {
		answer.Code = sidecarMailUnsubscribeCodeOf(err)
	}
	return answer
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
	return self.client.Unsubscribe(sidecarMailPersonActs(ctx), ref, &sidecar.MailUnsubscribeArgs{Confirmed: true})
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
// being the person's tap in the app's UI. A reply naming an approval is pending; one naming neither is none. On a session
// of its own, as a send is, since the daemon's request may wait for a key's log.
func (self *sidecarMailRemoteBackend) unsubscribe(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailUnsubscribeResult, error) {
	var reply *sidecarControlMailUnsubscribeReply
	params := &sidecarControlMailUnsubscribeParams{Network: self.network(), Id: ref.String()}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodMailUnsubscribe, params, true, &reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "unsubscribe through its daemon")
	}
	switch {
	case reply == nil:
		return nil, errSidecarMailReadEmpty
	case reply.ApprovalId != nil:
		return nil, &sidecar.ApprovalPendingError{ApprovalId: *reply.ApprovalId}
	case reply.State != sidecar.MailUnsubscribeStateSent && reply.State != sidecar.MailUnsubscribeStateRefused && reply.State != sidecar.MailUnsubscribeStateQueued:
		return nil, errSidecarMailReadEmpty
	}
	return &sidecar.MailUnsubscribeResult{State: reply.State, Status: reply.Status}, nil
}

// See sidecarMailDeskSource: the person's tap, which the daemon takes confirmed.
func (self *sidecarMailOwnerSource) unsubscribe(ctx context.Context, id string) (string, error) {
	ref, err := sidecar.ParseMailMessageRef(id)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	mail, err := self.mail(ctx)
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	callCtx, cancel := context.WithTimeout(ctx, mail.settings.CallTimeout)
	defer cancel()
	backend, err := mail.readBackend()
	if err != nil {
		return "", sidecarMailRefusalOf(err)
	}
	unsubscriber, ok := backend.(sidecarMailUnsubscribeBackend)
	if !ok {
		return "", sidecarMailRefusalOf(errSidecarMailNotLanded("unsubscribe from a list"))
	}
	result, err := unsubscriber.unsubscribe(callCtx, ref)
	if err != nil {
		refusal := sidecarMailRefusalOf(err)
		if code := sidecarMailUnsubscribeCodeOf(err); strings.HasPrefix(code, sidecarMailUnsubscribeCodePrefix) {
			refusal = &sidecarMailRefusal{code: code}
		}
		return "", refusal
	}
	if result == nil {
		return "", &sidecarMailRefusal{code: sidecarMailCodeUnsubscribeUncertain, unknown: true}
	}
	switch result.State {
	case sidecar.MailUnsubscribeStateSent:
		return SidecarMailUnsubscribeSent, nil
	case sidecar.MailUnsubscribeStateQueued:
		return SidecarMailUnsubscribeQueued, nil
	case sidecar.MailUnsubscribeStateRefused:
		return SidecarMailUnsubscribeRefused, nil
	}
	// a state this app does not know is no claim that it went out
	return "", &sidecarMailRefusal{code: sidecarMailCodeUnsubscribeUncertain, unknown: true}
}
