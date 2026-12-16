//go:build !ios_extension && !js && !ios && !android

// Inbox().Unsubscribe (sidecar_mail_unsubscribe.go) on a test backend and on the remote one against a test daemon:
// the pending approval's id while a person decides, the list's sent or refused once approved, each core refusal by
// its MAIL_UNSUBSCRIBE_ code on both backends, an id out of shape refused before any backend, and the daemon's
// mail.unsubscribe sent confirmed with the message's id alone. Every name is synthetic.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A read backend that unsubscribes, as a test sets it: what it answers, and what it was asked.
type testMailUnsubscribeBackend struct {
	*testMailReadBackend
	stateLock sync.Mutex
	result    *sidecar.MailUnsubscribeResult
	err       error
	refs      []sidecar.MailMessageRef
}

func (self *testMailUnsubscribeBackend) unsubscribe(ctx context.Context, ref sidecar.MailMessageRef) (*sidecar.MailUnsubscribeResult, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refs = append(self.refs, ref)
	return self.result, self.err
}

// Sets what the next unsubscribe answers.
func (self *testMailUnsubscribeBackend) set(result *sidecar.MailUnsubscribeResult, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.result, self.err = result, err
}

// How many unsubscribes it was asked.
func (self *testMailUnsubscribeBackend) calls() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return len(self.refs)
}

var _ sidecarMailUnsubscribeBackend = (*testMailUnsubscribeBackend)(nil)

// Unsubscribe's answer, decoded.
func testMailUnsubscribeAnswerer(t *testing.T) func(answerJson string, err error) *sidecarMailInboxUnsubscribeAnswer {
	return func(answerJson string, err error) *sidecarMailInboxUnsubscribeAnswer {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		answer := &sidecarMailInboxUnsubscribeAnswer{}
		if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
			t.Fatalf("%s: %v", answerJson, err)
		}
		return answer
	}
}

// Pending while a person decides, with the approval's id; sent or refused with the list's status once approved; each
// core refusal by its code; an id out of shape before any backend; a backend with no unsubscribe unavailable.
func TestMailInboxUnsubscribeAnswersEachState(t *testing.T) {
	backend := &testMailUnsubscribeBackend{testMailReadBackend: newTestMailReadBackend()}
	inbox := newTestSidecarMail(t, backend).Inbox()
	message := testMailInboxMessage(1)

	approvalId := sidecar.Id{0xa7}
	backend.set(nil, &sidecar.ApprovalPendingError{ApprovalId: approvalId})
	pending := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id))
	if !pending.Ok || pending.Unsubscribe == nil || pending.Unsubscribe.State != "pending" || pending.Unsubscribe.ApprovalId != approvalId.String() {
		t.Fatalf("pending %+v", pending)
	}
	backend.set(&sidecar.MailUnsubscribeResult{State: sidecar.MailUnsubscribeStateSent, Status: 200}, nil)
	sent := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id))
	if !sent.Ok || sent.Unsubscribe.State != "sent" || sent.Unsubscribe.Status != 200 || sent.Unsubscribe.ApprovalId != "" {
		t.Fatalf("sent %+v", sent)
	}
	backend.set(&sidecar.MailUnsubscribeResult{State: sidecar.MailUnsubscribeStateRefused, Status: 404}, nil)
	if refused := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id)); !refused.Ok || refused.Unsubscribe.State != "refused" || refused.Unsubscribe.Status != 404 {
		t.Fatalf("refused %+v", refused)
	}
	if backend.calls() != 3 || backend.refs[0].String() != message.Id {
		t.Fatalf("the backend was asked %v", backend.refs)
	}

	for err, code := range map[error]string{
		sidecar.ErrMailUnsubscribeScope:     "MAIL_UNSUBSCRIBE_SCOPE",
		sidecar.ErrMailUnsubscribeHeader:    "MAIL_UNSUBSCRIBE_HEADER",
		sidecar.ErrMailUnsubscribeTarget:    "MAIL_UNSUBSCRIBE_TARGET",
		sidecar.ErrMailUnsubscribeSignature: "MAIL_UNSUBSCRIBE_SIGNATURE",
		sidecar.ErrMailUnsubscribeEgress:    "MAIL_UNSUBSCRIBE_EGRESS",
		sidecar.ErrMailUnsubscribeUncertain: "MAIL_UNSUBSCRIBE_UNCERTAIN",
		sidecar.ErrMailViewEntryAbsent:      sidecarMailCodeInvalid,
		sidecar.ErrMailUnbound:              sidecarMailCodeUnavailable,
	} {
		backend.set(nil, errors.Join(err, errors.New("detail")))
		if answer := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id)); answer.Ok || answer.Code != code || answer.Unsubscribe != nil {
			t.Errorf("%v: %+v", err, answer)
		}
	}

	calls := backend.calls()
	for _, id := range []string{"", "not a message", "202611"} {
		if answer := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(id)); answer.Ok || answer.Code != sidecarMailCodeInvalid {
			t.Errorf("%q: %+v", id, answer)
		}
	}
	if backend.calls() != calls {
		t.Error("an id out of shape reached the backend")
	}

	plain := newTestSidecarMail(t, newTestMailReadBackend()).Inbox()
	if answer := testMailUnsubscribeAnswerer(t)(plain.Unsubscribe(message.Id)); answer.Ok || answer.Code != sidecarMailCodeUnavailable {
		t.Errorf("a backend with no unsubscribe: %+v", answer)
	}
	if _, err := (&sidecarMailCoreBackend{}).unsubscribe(t.Context(), sidecar.MailMessageRef{}); !errors.Is(err, sidecar.ErrMailUnbound) {
		t.Errorf("an unbound core: %v", err)
	}
}

// On the remote backend the tap goes to the daemon's mail.unsubscribe confirmed, with the message's id alone; its
// pending reply, its result and its refusal by the core's text map back as the local backend's do.
func TestMailInboxUnsubscribeRemoteCallsTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	message := testMailInboxMessage(1)
	approvalId := sidecar.Id{0xa7}
	var answerLock sync.Mutex
	replies := []func() (any, *sidecar.DaemonRpcError){
		func() (any, *sidecar.DaemonRpcError) { return map[string]any{"approval_id": approvalId}, nil },
		func() (any, *sidecar.DaemonRpcError) { return map[string]any{"state": "sent", "status": 200}, nil },
		func() (any, *sidecar.DaemonRpcError) {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailUnsubscribeSignature.Error()}
		},
		func() (any, *sidecar.DaemonRpcError) { return map[string]any{}, nil },
	}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailUnsubscribe {
			return nil, nil, false
		}
		answerLock.Lock()
		defer answerLock.Unlock()
		reply := replies[0]
		replies = replies[1:]
		value, refusal := reply()
		return value, refusal, true
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	inbox := remote.GetMail().Inbox()

	if pending := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id)); !pending.Ok || pending.Unsubscribe.State != "pending" ||
		pending.Unsubscribe.ApprovalId != approvalId.String() {
		t.Fatalf("pending %+v", pending)
	}
	if sent := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id)); !sent.Ok || sent.Unsubscribe.State != "sent" || sent.Unsubscribe.Status != 200 {
		t.Fatalf("sent %+v", sent)
	}
	if refused := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id)); refused.Ok || refused.Code != sidecarMailCodeUnsubscribeSignature {
		t.Fatalf("a signature refusal %+v", refused)
	}
	if empty := testMailUnsubscribeAnswerer(t)(inbox.Unsubscribe(message.Id)); empty.Ok || empty.Code != sidecarMailCodeUnavailable {
		t.Fatalf("a reply naming nothing %+v", empty)
	}

	seen := 0
	for _, request := range daemon.seen() {
		if request.Method != sidecarControlMethodMailUnsubscribe {
			continue
		}
		seen += 1
		if !request.UrConfirmed {
			t.Errorf("%s went unconfirmed", request.Method)
		}
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		delete(params, "network")
		if len(params) != 1 || params["id"] != message.Id || strings.Contains(string(request.Params), "https") {
			t.Errorf("the params %s", request.Params)
		}
	}
	if seen != 4 {
		t.Errorf("the daemon saw %d unsubscribes", seen)
	}
}
