//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

// The remote SDK reports success only for recipients accepted by the daemon.
package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The daemon may return individual failures, partial success, or just the id of a previously committed approval. A
// send whose every recipient waits, internet mail on a daemon with no outbox for it, queued nothing (§15.10's step 4
// queues at o/) and so names no send to follow.
func TestSidecarMailRemoteSubmissionRequiresAnAcceptedRecipient(t *testing.T) {
	path := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, path)
	replies := make(chan *sidecar.DaemonMailSendReply, 1)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecarControlMethodMailSend {
			return <-replies, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, path)
	id, zero := sidecar.NewId(), sidecar.Id{}
	accepted := &sidecar.DaemonMailSendRecipient{Outcome: string(sidecar.MailSendQueued)}
	refused := &sidecar.DaemonMailSendRecipient{Outcome: string(sidecar.MailSendInternetRefused)}
	waits := &sidecar.DaemonMailSendRecipient{Outcome: string(sidecar.MailSendInternetWaits)}
	for _, test := range []struct {
		id         *sidecar.Id
		recipients []*sidecar.DaemonMailSendRecipient
		want       bool
	}{
		{id: &zero, recipients: nil, want: false},
		{id: &id, recipients: []*sidecar.DaemonMailSendRecipient{refused}, want: false},
		{id: &id, recipients: []*sidecar.DaemonMailSendRecipient{waits}, want: false},
		{id: &id, recipients: []*sidecar.DaemonMailSendRecipient{waits, accepted}, want: true},
		{id: &id, recipients: []*sidecar.DaemonMailSendRecipient{refused, accepted}, want: true},
		{id: &id, recipients: nil, want: true},
	} {
		replies <- &sidecar.DaemonMailSendReply{SendId: test.id, Recipients: test.recipients}
		callback := newTestEvsCallback[*SidecarResult]()
		remote.GetMail().Send(testSendDraft("outside.example"), callback)
		result, err := callback.await(t)
		if err != nil || result.Ok != test.want || test.want && result.Value != id.String() || !test.want && result.Value != "" {
			t.Errorf("send: %+v, %v", result, err)
		}
	}
}
