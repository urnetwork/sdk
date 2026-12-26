//go:build !ios_extension && !js && !ios && !android

package sdk

// A person's outward mail acts over the paired daemon (DESIGN.md §5.8): a send, an address made or removed, and an
// unsubscribe. The daemon's own bound stands still while the act's write waits for a repo's key to reach its log
// (sidecar's gkm_pin_wait.go, up to 60 s), and the daemon says so. An app that gave the act up meanwhile would say that
// mail is unavailable for a message the daemon still sends, and the person who sends it again would send it twice; one
// that waited on the session of its other calls would answer nothing else as long.

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// One act as an app's screens call it.
type testMailAct struct {
	name string
	// the daemon's method it is, what the daemon answers it, and what the app then names
	method string
	answer string
	value  string
	run    func(mail *SidecarMail) *SidecarResult
}

// Every way the screens have to each act.
func testMailActs() []*testMailAct {
	const address = "synthetic@net.example"
	sendId, messageId := sidecar.NewId().String(), testMailInboxMessage(1).Id
	draft := func() *SidecarDraft {
		to := NewStringList()
		to.Add("dana@net.example")
		return &SidecarDraft{From: address, To: to, Subject: "Lunch", Body: "synthetic"}
	}
	answered := func(act func(mail *SidecarMail, callback SidecarResultCallback)) func(mail *SidecarMail) *SidecarResult {
		return func(mail *SidecarMail) *SidecarResult {
			callback := newTestEvsCallback[*SidecarResult]()
			act(mail, callback)
			answer := <-callback.answers
			if answer.err != nil {
				return &SidecarResult{Message: answer.err.Error()}
			}
			return answer.result
		}
	}
	// a screen's JSON answer, its value the address or the state it names
	screen := func(act func(mail *SidecarMail) (string, error)) func(mail *SidecarMail) *SidecarResult {
		return func(mail *SidecarMail) *SidecarResult {
			text, err := act(mail)
			answer := struct {
				SidecarResult
				Address     string                      `json:"address"`
				Unsubscribe sidecarMailUnsubscribeState `json:"unsubscribe"`
			}{}
			if err == nil {
				err = json.Unmarshal([]byte(text), &answer)
			}
			if err != nil {
				return &SidecarResult{Message: err.Error()}
			}
			answer.Value = answer.Address + answer.Unsubscribe.State
			return &answer.SidecarResult
		}
	}
	sent := fmt.Sprintf("{\"send_id\":%q,\"recipients\":[{\"address\":\"dana@net.example\",\"outcome\":%q}]}", sendId, sidecar.MailSendDelivered)
	created := fmt.Sprintf("{\"address\":{\"address\":%q,\"kind\":\"id\",\"known\":true}}", address)
	unsubscribed := fmt.Sprintf("{\"state\":%q}", sidecar.MailUnsubscribeStateSent)
	return []*testMailAct{
		{"Send", sidecarControlMethodMailSend, sent, sendId, answered(func(mail *SidecarMail, callback SidecarResultCallback) {
			mail.Send(draft(), callback)
		})},
		{"SendOnApproval", sidecarControlMethodMailSend, sent, sendId, answered(func(mail *SidecarMail, callback SidecarResultCallback) {
			mail.SendOnApproval(draft(), nil, callback)
		})},
		{"CreateAddress", sidecarControlMethodIdCreate, created, address, screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().CreateAddress(`{"local_part":"synthetic"}`)
		})},
		{"CreateAddressOnApproval", sidecarControlMethodIdCreate, created, address, answered(func(mail *SidecarMail, callback SidecarResultCallback) {
			mail.CreateAddressOnApproval("synthetic", nil, callback)
		})},
		{"DeleteAddress", sidecarControlMethodIdRemove, "{}", "", screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().DeleteAddress(`{"local_part":"synthetic"}`)
		})},
		{"Unsubscribe", sidecarControlMethodMailUnsubscribe, unsubscribed, sidecar.MailUnsubscribeStateSent, screen(func(mail *SidecarMail) (string, error) {
			return mail.Inbox().Unsubscribe(messageId)
		})},
		{"UnsubscribeOnApproval", sidecarControlMethodMailUnsubscribe, unsubscribed, sidecar.MailUnsubscribeStateSent,
			answered(func(mail *SidecarMail, callback SidecarResultCallback) {
				mail.UnsubscribeOnApproval(messageId, nil, callback)
			})},
	}
}

// One act under way, over a paired daemon of its own.
type testMailActRun struct {
	act    *testMailAct
	daemon *testWaitingDaemon
	remote *sidecarRemoteBackend
	ended  chan *SidecarResult
}

// Starts act over a daemon that answers it once released, and says that it waits unless silent.
func startTestMailAct(t *testing.T, act *testMailAct, callTimeout time.Duration, silent bool) *testMailActRun {
	t.Helper()
	daemon := startTestWaitingDaemon(t)
	daemon.silent, daemon.results = silent, map[string]string{act.method: act.answer}
	remoteSettings, settings := defaultSidecarRemoteSettings(), defaultSidecarMailSettings()
	remoteSettings.CallTimeout, settings.CallTimeout = callTimeout, callTimeout
	remote := newSidecarRemoteBackend(t.Context(), sidecarDaemonSocketDial(daemon.socketPath, testRemoteDaemonVersion), remoteSettings, nil, nil)
	mail := newSidecarMail(t.Context(), &sidecarMailRemoteBackend{remote: remote}, settings)
	t.Cleanup(func() {
		mail.close()
		remote.close()
		select {
		case <-daemon.release:
		default:
			close(daemon.release)
		}
		daemon.stop()
	})
	run := &testMailActRun{act: act, daemon: daemon, remote: remote, ended: make(chan *SidecarResult, 1)}
	go func() { run.ended <- act.run(mail) }()
	return run
}

// While the daemon says that an act waits, past CallTimeout, the app gives the act up in none of the ways its screens call
// it, and still answers its other calls. The act then ends with what the daemon did, asked once for it.
func TestMailActsOutlastTheCallTimeoutWhileTheDaemonWaits(t *testing.T) {
	callTimeout := testingScaled(2 * time.Second)
	runs := []*testMailActRun{}
	for _, act := range testMailActs() {
		runs = append(runs, startTestMailAct(t, act, callTimeout, false))
	}
	reads := map[*testMailActRun]chan error{}
	for _, run := range runs {
		if method := <-run.daemon.began; method != run.act.method {
			t.Fatalf("%s asked the daemon %s", run.act.name, method)
		}
		read := make(chan error, 1)
		reads[run] = read
		go func() { read <- run.remote.call(t.Context(), "synthetic.read", nil, false, &struct{}{}) }()
	}
	<-time.After(callTimeout + callTimeout/2)
	for _, run := range runs {
		select {
		case err := <-reads[run]:
			if err != nil {
				t.Errorf("a read while %s waits: %v", run.act.name, err)
			}
		default:
			t.Errorf("%s holds the app's other calls back while its request waits", run.act.name)
		}
		select {
		case result := <-run.ended:
			t.Errorf("%s was given up while its request waited: %+v", run.act.name, *result)
			continue
		default:
		}
		close(run.daemon.release)
		if result := <-run.ended; !result.Ok || result.Value != run.act.value {
			t.Errorf("%s, whose request waited past CallTimeout: %+v, not %q", run.act.name, *result, run.act.value)
		}
		if 0 < len(run.daemon.began) {
			t.Errorf("%s asked the daemon again", run.act.name)
		}
	}
}

// A daemon that neither answers nor says that it waits has CallTimeout, and the act then reads unavailable.
func TestMailActsEndAtTheCallTimeoutWhenTheDaemonHangs(t *testing.T) {
	runs := []*testMailActRun{}
	for _, act := range testMailActs() {
		runs = append(runs, startTestMailAct(t, act, testingScaled(200*time.Millisecond), true))
	}
	guard := time.After(testingWaitGuard(t, 30*time.Second))
	for _, run := range runs {
		select {
		case result := <-run.ended:
			if result.Ok || result.Code != sidecarMailCodeUnavailable {
				t.Errorf("%s over a daemon that hangs: %+v", run.act.name, *result)
			}
		case <-guard:
			t.Fatalf("%s waits for a daemon that hangs", run.act.name)
		}
	}
}
