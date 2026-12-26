//go:build !ios_extension && !js

// Explicit completion on a person's one-use approval (QD-2011). Only the local gate can hold the exact
// action. Existing backends return their ordinary terminal approval_pending result and never invoke the listener.
package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Tells the requesting app when a live action will complete on approval. It runs once before the result callback
// and only for a supported one-use request. The id is the handle for WithdrawApproval while waiting.
type SidecarMailApprovalListener interface {
	OnMailApproval(approvalId string)
}

// A backend with an installed local gate, reached only by the three opt-in methods.
type sidecarMailCompletionBackend interface {
	sendOnApproval(ctx context.Context, draft *SidecarDraft, pending func(sidecar.Id)) (string, error)
	createAddressOnApproval(ctx context.Context, localPart string, pending func(sidecar.Id)) (string, error)
	unsubscribeOnApproval(ctx context.Context, ref sidecar.MailMessageRef, pending func(sidecar.Id)) (*sidecar.MailUnsubscribeResult, error)
	withdrawApproval(approvalId sidecar.Id) bool
}

// Runs until the gate's own deadline, the requesting mail's close or withdrawal, which can be later than a
// regular read's timeout. The listener and result callback run in order on the same Go thread.
func (self *SidecarMail) completionAnswer(listener SidecarMailApprovalListener, callback SidecarResultCallback,
	run func(context.Context, sidecarMailCompletionBackend, func(sidecar.Id)) *SidecarResult) {
	if callback == nil {
		return
	}
	go func() {
		result, err := traceWithReturnError(func() (*SidecarResult, error) {
			if err := self.callErr(); err != nil {
				return sidecarMailResultOf("", err), nil
			}
			backend, ok := self.backend.(sidecarMailCompletionBackend)
			if !ok || listener == nil {
				ctx, cancel := sidecar.WithRequestTimeout(self.ctx, nil, self.settings.CallTimeout)
				defer cancel()
				return run(ctx, nil, nil), nil
			}
			return run(self.ctx, backend, func(id sidecar.Id) { listener.OnMailApproval(id.String()) }), nil
		})
		callback.Result(result, err)
	}()
}

// Sends a snapshot of draft. Where a person must approve and the local host supports it, listener receives the
// id and that approval sends this exact message once. The result names the send id on success. Without support
// the result is Send's, including an ordinary approval_pending id when a second Send is needed.
func (self *SidecarMail) SendOnApproval(draft *SidecarDraft, listener SidecarMailApprovalListener, callback SidecarResultCallback) {
	trace(func() {
		copied := sidecarMailCopyDraft(draft)
		self.completionAnswer(listener, callback, func(ctx context.Context, backend sidecarMailCompletionBackend, pending func(sidecar.Id)) *SidecarResult {
			if copied == nil || len(copied.recipients()) == 0 || copied.From == "" {
				return sidecarMailInvalid("a message needs a From address and at least one recipient")
			}
			if backend == nil {
				return sidecarMailResultOf(self.backend.send(ctx, copied))
			}
			return sidecarMailResultOf(backend.sendOnApproval(ctx, copied, pending))
		})
	})
}

// Creates a personal address in this member's mailbox, with the same opt-in and fallback as SendOnApproval.
// The result names the address on success and refreshes Book. No group or burner operation uses this path.
func (self *SidecarMail) CreateAddressOnApproval(localPart string, listener SidecarMailApprovalListener, callback SidecarResultCallback) {
	trace(func() {
		self.completionAnswer(listener, callback, func(ctx context.Context, backend sidecarMailCompletionBackend, pending func(sidecar.Id)) *SidecarResult {
			if localPart == "" {
				return sidecarMailInvalid("an address needs a local part")
			}
			var address string
			if backend == nil {
				alias, err := self.backend.createAlias(ctx, localPart)
				if err != nil {
					return sidecarMailResultOf("", err)
				}
				address = alias.Address
			} else {
				created, err := backend.createAddressOnApproval(ctx, localPart, pending)
				if err != nil {
					// A denial also ends the person's wait (AN-58).
					if errors.Is(err, sidecar.ErrApprovalDenied) {
						self.Book().change()
					}
					return sidecarMailResultOf("", err)
				}
				address = created
			}
			self.Book().change()
			return sidecarMailResultOf(address, nil)
		})
	})
}

// Unsubscribes from the list that sent a message, with the same opt-in and fallback as SendOnApproval: the person's tap,
// whose approval sends that one request to the destination the card shows. The result's value is Inbox().Unsubscribe's
// state, sent, queued or refused, and a refusal's code is one of its codes.
func (self *SidecarMail) UnsubscribeOnApproval(messageId string, listener SidecarMailApprovalListener, callback SidecarResultCallback) {
	trace(func() {
		self.completionAnswer(listener, callback, func(ctx context.Context, backend sidecarMailCompletionBackend, pending func(sidecar.Id)) *SidecarResult {
			ref, err := sidecar.ParseMailMessageRef(messageId)
			if err != nil {
				return sidecarMailInvalid(err.Error())
			}
			if backend != nil {
				return sidecarMailUnsubscribeResultOf(backend.unsubscribeOnApproval(ctx, ref, pending))
			}
			unsubscriber, ok := self.backend.(sidecarMailUnsubscribeBackend)
			if !ok {
				return sidecarMailResultOf("", errSidecarMailNotLanded("unsubscribe from a list"))
			}
			return sidecarMailUnsubscribeResultOf(unsubscriber.unsubscribe(ctx, ref))
		})
	})
}

// Withdraws the live action before an edit or discard. False means no such wait remains or the use was already
// claimed. Keep the original action until the result callback then reports what happened.
func (self *SidecarMail) WithdrawApproval(approvalId string) bool {
	ok, _ := traceWithReturn(func() bool {
		id, err := sidecar.ParseId(approvalId)
		backend, supported := self.backend.(sidecarMailCompletionBackend)
		return err == nil && id != (sidecar.Id{}) && supported && backend.withdrawApproval(id)
	})
	return ok
}

// The same accepted-recipient check as Send.
func (self *sidecarMailCoreBackend) sendOnApproval(ctx context.Context, draft *SidecarDraft, pending func(sidecar.Id)) (string, error) {
	if self.client == nil {
		return "", sidecar.ErrMailUnbound
	}
	result, err := self.client.SendOnApproval(ctx, sidecarMailSendArgsOf(draft), pending)
	if err != nil {
		return "", err
	}
	if result == nil {
		return "", errSidecarMailSendEmpty
	}
	return sidecarMailSubmitted(result)
}

// The core constructs the alias request from this one local part and the current personal mailbox.
func (self *sidecarMailCoreBackend) createAddressOnApproval(ctx context.Context, localPart string, pending func(sidecar.Id)) (string, error) {
	if self.client == nil {
		return "", sidecar.ErrMailUnbound
	}
	result, err := self.client.CreateAddressOnApproval(ctx, localPart, pending)
	if err != nil {
		return "", err
	}
	return result.Address, nil
}

// The core reads the message and the list's destination again once the person approved.
func (self *sidecarMailCoreBackend) unsubscribeOnApproval(ctx context.Context, ref sidecar.MailMessageRef, pending func(sidecar.Id)) (*sidecar.MailUnsubscribeResult, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	return self.client.UnsubscribeOnApproval(ctx, ref, &sidecar.MailUnsubscribeArgs{Confirmed: true}, pending)
}

// The local claim lock is the authority on whether a use could still be withdrawn.
func (self *sidecarMailCoreBackend) withdrawApproval(approvalId sidecar.Id) bool {
	return self.client != nil && self.client.WithdrawApproval(approvalId)
}
