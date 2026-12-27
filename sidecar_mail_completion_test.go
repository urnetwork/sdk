//go:build !ios_extension && !js && !ios && !android

// The native app boundary of QD-2011. Synthetic backends expose the same two-phase callback contract as
// the real gate and independently exercise the unchanged manual path.
package sdk

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An app waiting for the id before it decides to edit.
type testMailApprovalListener chan string

// The SDK's pending notification.
func (self testMailApprovalListener) OnMailApproval(id string) {
	self <- id
}

// Asserts notification before the terminal result.
func (self testMailApprovalListener) pending(t *testing.T) string {
	t.Helper()
	select {
	case id := <-self:
		return id
	case <-time.After(testSidecarTimeout):
		t.Fatal("no pending callback")
		return ""
	}
}

// One approved or withdrawn operation, alongside the normal test backend's second-press methods.
type testMailCompletionBackend struct {
	*testMailBackend
	id     sidecar.Id
	answer chan bool
	once   sync.Once

	unsubscribeResult *sidecar.MailUnsubscribeResult
	unsubscribeErr    error
	unsubscribed      []sidecar.MailMessageRef
}

// A bounded local wait.
func newTestMailCompletionBackend() *testMailCompletionBackend {
	return &testMailCompletionBackend{testMailBackend: &testMailBackend{}, id: sidecar.NewId(), answer: make(chan bool, 1)}
}

// One pending notification and one terminal answer. Close cancels the wait.
func (self *testMailCompletionBackend) wait(ctx context.Context, pending func(sidecar.Id)) error {
	pending(self.id)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case approved := <-self.answer:
		if !approved {
			return sidecar.ErrApprovalCancelled
		}
		return nil
	}
}

// A withdrawal applies only to the matching id.
func (self *testMailCompletionBackend) withdrawApproval(id sidecar.Id) bool {
	ok := false
	if id == self.id {
		self.once.Do(func() { self.answer <- false; ok = true })
	}
	return ok
}

// Deliver once after approval.
func (self *testMailCompletionBackend) sendOnApproval(ctx context.Context, draft *SidecarDraft, pending func(sidecar.Id)) (string, error) {
	if err := self.wait(ctx, pending); err != nil {
		return "", err
	}
	return self.send(ctx, draft)
}

// The exact personal name in the submitted request.
func (self *testMailCompletionBackend) createAddressOnApproval(ctx context.Context, localPart string, pending func(sidecar.Id)) (string, error) {
	if err := self.wait(ctx, pending); err != nil {
		return "", err
	}
	created, err := self.createAlias(ctx, localPart)
	if err != nil {
		return "", err
	}
	return created.Address, nil
}

// The one request the person approved.
func (self *testMailCompletionBackend) unsubscribeOnApproval(ctx context.Context, ref sidecar.MailMessageRef, pending func(sidecar.Id)) (*sidecar.MailUnsubscribeResult, error) {
	if err := self.wait(ctx, pending); err != nil {
		return nil, err
	}
	self.unsubscribed = append(self.unsubscribed, ref)
	return self.unsubscribeResult, self.unsubscribeErr
}

// An unsubscribe answers its list's state after the pending notice, or its own refusal's code. A withdrawal sends nothing.
func TestSidecarMailUnsubscribeOnApproval(t *testing.T) {
	message := testMailInboxMessage(1).Id
	for _, c := range []struct {
		name     string
		result   *sidecar.MailUnsubscribeResult
		err      error
		withdraw bool
		value    string
		code     string
	}{
		{name: "sent", result: &sidecar.MailUnsubscribeResult{State: sidecar.MailUnsubscribeStateSent, Status: 200}, value: "sent"},
		{name: "refused by the list", result: &sidecar.MailUnsubscribeResult{State: sidecar.MailUnsubscribeStateRefused, Status: 404}, value: "refused"},
		{name: "changed destination", err: sidecar.ErrMailUnsubscribeTarget, code: "MAIL_UNSUBSCRIBE_TARGET"},
		{name: "no answer", code: "MAIL_UNSUBSCRIBE_UNCERTAIN"},
		{name: "withdrawn", withdraw: true},
	} {
		backend := newTestMailCompletionBackend()
		backend.unsubscribeResult, backend.unsubscribeErr = c.result, c.err
		mail := newTestSidecarMail(t, backend)
		listener, callback := make(testMailApprovalListener, 2), newTestEvsCallback[*SidecarResult]()
		mail.UnsubscribeOnApproval(message, listener, callback)
		id := listener.pending(t)
		if c.withdraw {
			if !mail.WithdrawApproval(id) {
				t.Errorf("%s: not withdrawn", c.name)
			}
		} else {
			backend.answer <- true
		}
		result, err := callback.await(t)
		if err != nil || result == nil || result.Ok != (c.value != "") || result.Value != c.value || (c.code != "" && result.Code != c.code) {
			t.Errorf("%s: %+v, %v", c.name, result, err)
		}
		if sent := len(backend.unsubscribed); (sent == 0) != c.withdraw || (sent == 1 && backend.unsubscribed[0].String() != message) {
			t.Errorf("%s: the backend was asked %v", c.name, backend.unsubscribed)
		}
	}

	// an older or remote backend keeps its ordinary pending answer, and an id out of shape reaches none
	id := sidecar.NewId()
	backend := &testMailUnsubscribeBackend{testMailReadBackend: newTestMailReadBackend()}
	backend.set(nil, &sidecar.ApprovalPendingError{ApprovalId: id})
	mail, listener := newTestSidecarMail(t, backend), make(testMailApprovalListener, 2)
	for _, c := range []struct{ message, value, code string }{
		{message: message, value: sidecarApprovalPendingPrefix + id.String()},
		{message: "not a message", code: sidecarMailCodeInvalid},
	} {
		callback := newTestEvsCallback[*SidecarResult]()
		mail.UnsubscribeOnApproval(c.message, listener, callback)
		if result, err := callback.await(t); err != nil || result == nil || result.Ok || result.Value != c.value || result.Code != c.code || len(listener) != 0 {
			t.Errorf("%q through an ordinary backend: %+v, %v", c.message, result, err)
		}
	}
	if backend.calls() != 1 {
		t.Errorf("the ordinary backend was asked %d times", backend.calls())
	}
}

// A list in each header.
func testMailApprovalDraft() *SidecarDraft {
	draft := &SidecarDraft{From: "sender@net.example", To: NewStringList(), Cc: NewStringList(), Bcc: NewStringList(), Subject: "plan", Body: "text"}
	draft.To.Add("to@outside.example")
	draft.Cc.Add("copy@outside.example")
	draft.Bcc.Add("blind@outside.example")
	draft.InReplyTo, draft.References, draft.ReplySubject = "2@outside.example", NewStringList(), "the plan"
	draft.References.Add("1@outside.example")
	draft.key = newSidecarMailSendKey()
	draft.files = []*sidecar.MailDraftFile{{Id: sidecar.NewId(), Name: "plan.pdf", Type: "application/pdf", ByteCount: 4, Sha256: []byte("hash")}}
	return draft
}

// A success names the effect. A withdrawal, refusal or close keeps the caller's draft and creates nothing.
func TestSidecarMailCompletion(t *testing.T) {
	for _, address := range []bool{false, true} {
		name := "send"
		if address {
			name = "address"
		}
		for _, step := range []string{"approve", "withdraw", "close", "denied", "copy failed"} {
			t.Run(name+"/"+step, func(t *testing.T) {
				backend := newTestMailCompletionBackend()
				mail := newTestSidecarMail(t, backend)
				book := mail.Book()
				listener := make(testMailApprovalListener, 2)
				callback := newTestEvsCallback[*SidecarResult]()
				draft := testMailApprovalDraft()
				if address {
					mail.CreateAddressOnApproval("letters", listener, callback)
				} else {
					mail.SendOnApproval(draft, listener, callback)
					draft.To.Add("late@outside.example")
					draft.Cc.Add("late@outside.example")
					draft.Bcc.Add("late@outside.example")
					draft.From, draft.Subject, draft.Body = "changed@net.example", "edit", "edit"
				}
				id := listener.pending(t)
				if id != backend.id.String() || mail.WithdrawApproval("bad") || mail.WithdrawApproval(sidecar.NewId().String()) {
					t.Fatal("wrong approval identity")
				}
				switch step {
				case "approve":
					backend.answer <- true
				case "withdraw":
					if !mail.WithdrawApproval(id) || mail.WithdrawApproval(id) {
						t.Fatal("wrong withdrawal result")
					}
				case "close":
					mail.close()
				case "denied":
					backend.sendErr = sidecar.ErrApprovalDenied
					backend.actionErr = sidecar.ErrApprovalDenied
					backend.answer <- true
				case "copy failed":
					backend.sendErr = sidecar.ErrEvsHolderOffline
					backend.actionErr = sidecar.ErrEvsHolderOffline
					backend.answer <- true
				}
				result, err := callback.await(t)
				if err != nil || result == nil || result.Ok != (step == "approve") || len(listener) != 0 {
					t.Fatal("terminal result", result, err)
				}
				if step == "copy failed" && result.Code != sidecarMailCodeHolderOffline {
					t.Fatal("lost retryable failure", result)
				}
				if step != "approve" {
					refreshes := 0
					if address && step == "denied" {
						refreshes = 1
					}
					if len(book.changed) != refreshes || len(backend.createdAliases) != 0 || (step != "copy failed" && step != "denied" && len(backend.sentDrafts) != 0) {
						t.Fatal("effect after unsuccessful action")
					}
					return
				}
				if address {
					if result.Value != "letters@net.example" || len(backend.createdAliases) != 1 || len(book.changed) != 1 {
						t.Fatal("address result or refresh", result)
					}
				} else {
					if result.Value != "send-1" || len(backend.sentDrafts) != 1 {
						t.Fatal("send count or id", result)
					}
					sent := backend.sentDrafts[0]
					if sent.To.Len() != 1 || sent.Cc.Len() != 1 || sent.Bcc.Len() != 1 || sent.From != "sender@net.example" || sent.Subject != "plan" || sent.Body != "text" {
						t.Fatal("draft changed after submission")
					}
				}
			})
		}
	}
}

// Old backends and ordinary calls return the same pending id, with no new pending callback or implicit second try.
func TestSidecarMailCompletionLegacy(t *testing.T) {
	id := sidecar.NewId()
	pending := &sidecar.ApprovalPendingError{ApprovalId: id}
	backend := &testMailBackend{sendErr: pending, actionErr: pending}
	mail := newTestSidecarMail(t, backend)
	listener := make(testMailApprovalListener, 2)
	for _, step := range []string{"send", "address", "original"} {
		callback := newTestEvsCallback[*SidecarResult]()
		switch step {
		case "send":
			mail.SendOnApproval(testMailApprovalDraft(), listener, callback)
		case "address":
			mail.CreateAddressOnApproval("letters", listener, callback)
		case "original":
			mail.Send(testMailApprovalDraft(), callback)
		}
		result, err := callback.await(t)
		if err != nil || result == nil || result.Ok || result.Value != sidecarApprovalPendingPrefix+id.String() || len(listener) != 0 || mail.WithdrawApproval(id.String()) {
			t.Fatal("legacy path changed", result, err)
		}
	}
	if len(backend.sentDrafts) != 2 || len(backend.createdAliases) != 0 {
		t.Fatal("automatic second request")
	}
}
