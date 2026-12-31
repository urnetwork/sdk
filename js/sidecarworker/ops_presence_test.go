//go:build !sidecar_http && !js

package sidecarworker

// The browser presence operations' shapes (page-member-presence; sidecar's page_member_presence.go): each is a
// protected member page's operation alone, takes its own fields and no other, and a well-shaped one reaches the
// page's approval channel, here refused for want of standing; a session id is one id in its canonical text, an
// enrollment's confirmation a digest, and an answer names its credential and client data.

import (
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestPresenceOperationsKeepToTheirShapes(t *testing.T) {
	reached := 0
	world := newTestWorkerWorld(t, func(args *WorkerArgs) {
		args.PageApprovals = func() (*sidecar.PageApprovalChannel, error) {
			reached += 1
			return nil, sidecar.ErrSidecarApprovalNotEligible
		}
	})
	sessionId := sidecar.NewId().String()
	digest := strings.Repeat("ab", 32)
	answer := func(request *Request) *Request {
		request.PresenceSessionId = sessionId
		request.CredentialId = []byte("credential")
		request.ClientDataJson = []byte(`{"type":"webauthn.get"}`)
		request.AuthenticatorData = make([]byte, 37)
		request.Signature = make([]byte, 70)
		return request
	}
	shaped := []*Request{
		{Id: "status", Operation: OperationPresenceStatus},
		{Id: "enroll", Operation: OperationPresenceEnroll, Confirmation: digest},
		answer(&Request{Id: "answer", Operation: OperationPresenceAnswer}),
		{Id: "press", Operation: OperationPresenceAnswer, PresenceSessionId: sessionId, Pressed: true},
		{Id: "cancel", Operation: OperationPresenceCancel, PresenceSessionId: sessionId},
		{Id: "cancel-upper", Operation: OperationPresenceCancel, PresenceSessionId: strings.ToUpper(sessionId)},
		{Id: "cancel-digits", Operation: OperationPresenceCancel, PresenceSessionId: strings.ReplaceAll(sessionId, "-", "")},
	}
	for _, request := range shaped {
		if reply := testReplyOf(t, world.worker, request); reply.Ok || reply.Code != CodeRefused {
			t.Errorf("%s: %+v", request.Operation, reply)
		}
	}
	if reached != len(shaped) {
		t.Fatalf("%d of %d well-shaped requests reached the channel", reached, len(shaped))
	}
	misshaped := []*Request{
		{Id: "status-field", Operation: OperationPresenceStatus, Confirmation: digest},
		{Id: "enroll-bare", Operation: OperationPresenceEnroll},
		{Id: "enroll-text", Operation: OperationPresenceEnroll, Confirmation: "yes"},
		{Id: "enroll-safety", Operation: OperationPresenceEnroll, Confirmation: digest, SafetyNumber: "12345"},
		{Id: "enroll-session", Operation: OperationPresenceEnroll, Confirmation: digest, PresenceSessionId: sessionId},
		answer(&Request{Id: "answer-approval", Operation: OperationPresenceAnswer, ApprovalId: sidecar.NewId().String()}),
		answer(&Request{Id: "press-answer", Operation: OperationPresenceAnswer, Pressed: true}),
		{Id: "press-bare", Operation: OperationPresenceAnswer, Pressed: true},
		{Id: "cancel-press", Operation: OperationPresenceCancel, PresenceSessionId: sessionId, Pressed: true},
		{Id: "enroll-press", Operation: OperationPresenceEnroll, Confirmation: digest, Pressed: true},
		{Id: "decide-press", Operation: OperationApprovalDecide, ApprovalId: sidecar.NewId().String(), Decision: sidecar.SidecarDecisionApprove,
			Confirmation: digest, Pressed: true},
		{Id: "answer-empty", Operation: OperationPresenceAnswer, PresenceSessionId: sessionId},
		{Id: "answer-session", Operation: OperationPresenceAnswer, PresenceSessionId: "not-an-id", CredentialId: []byte("c"),
			ClientDataJson: []byte("{}")},
		answer(&Request{Id: "cancel-answer", Operation: OperationPresenceCancel}),
		{Id: "cancel-bare", Operation: OperationPresenceCancel},
		{Id: "decide-answer", Operation: OperationApprovalDecide, ApprovalId: sidecar.NewId().String(),
			Decision: sidecar.SidecarDecisionApprove, Confirmation: digest, CredentialId: []byte("c")},
	}
	for _, request := range misshaped {
		if reply := testReplyOf(t, world.worker, request); reply.Ok || reply.Code != CodeInvalid {
			t.Errorf("%s: %+v", request.Id, reply)
		}
	}
	if reached != len(shaped) {
		t.Fatal("a misshaped request reached the channel")
	}
	// without a protected member page's channel the operations are unknown
	plain := newTestWorkerWorld(t, nil)
	if reply := testReplyOf(t, plain.worker, &Request{Id: "plain", Operation: OperationPresenceStatus}); reply.Code != CodeUnknownOperation {
		t.Fatalf("presence_status off the member page: %+v", reply)
	}
}

// A passkey that is asked for something else already is no missing right: the page says to finish that first.
func TestABusyPasskeyIsNoRefusal(t *testing.T) {
	for _, one := range []struct {
		err  error
		code string
	}{
		{sidecar.ErrPagePresenceBusy, CodePresenceBusy},
		{sidecar.ErrPagePresenceAnswer, CodeRefused},
		{sidecar.ErrSidecarApprovalNotEligible, CodeRefused},
		{sidecar.ErrSidecarApprovalUnknown, CodeNotFound},
	} {
		if reply := pageApprovalRefusal("a", fmt.Errorf("deciding: %w", one.err)); reply.Ok || reply.Code != one.code {
			t.Errorf("%v answers %+v", one.err, reply)
		}
	}
}
