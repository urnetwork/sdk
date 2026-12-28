//go:build !ios_extension && !js && !ios && !android

package sdk

// A person's mail acts over the paired daemon (DESIGN.md §5.8): a send, an address made or removed, an unsubscribe, and
// every change to burners, blocks, flags, spam reports, settings, vault entries and passkeys. The daemon's own bound stands still while the act's write waits for a repo's key to reach its log
// (sidecar's gkm_pin_wait.go, up to 60 s), and the daemon says so. An app that gave the act up meanwhile would say that
// mail is unavailable for a message the daemon still sends, and the person who sends it again would send it twice, as one
// who makes a burner again would make a second; one
// that waited on the session of its other calls would answer nothing else as long.

import (
	"encoding/base64"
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

// Whether ur asks the person at the computer first, for which the app gives them longer than a call.
func (self *testMailAct) asks() bool {
	return self.method == sidecarControlMethodMailPasskeyCreate
}

// What an act's callback is told, as a result.
func testMailActAnswered[T any](act func(mail *SidecarMail, callback *testEvsCallback[T]), resultOf func(answer T) *SidecarResult) func(mail *SidecarMail) *SidecarResult {
	return func(mail *SidecarMail) *SidecarResult {
		callback := newTestEvsCallback[T]()
		act(mail, callback)
		answer := <-callback.answers
		if answer.err != nil {
			return &SidecarResult{Message: answer.err.Error()}
		}
		return resultOf(answer.result)
	}
}

// Every way the screens have to each act.
func testMailWaitingActs() []*testMailAct {
	const address = "synthetic@net.example"
	sendId, messageId, entryId, credentialId := sidecar.NewId().String(), testMailInboxMessage(1).Id, sidecar.NewId().String(), sidecar.NewId()
	draft := func() *SidecarDraft {
		to := NewStringList()
		to.Add("dana@net.example")
		return &SidecarDraft{From: address, To: to, Subject: "Lunch", Body: "synthetic"}
	}
	answered := func(act func(mail *SidecarMail, callback SidecarResultCallback)) func(mail *SidecarMail) *SidecarResult {
		return testMailActAnswered(func(mail *SidecarMail, callback *testEvsCallback[*SidecarResult]) {
			act(mail, callback)
		}, func(answer *SidecarResult) *SidecarResult { return answer })
	}
	// a batch's answer, its value the review it names
	batched := func(act func(mail *SidecarMail, callback SidecarBlockBatchCallback)) func(mail *SidecarMail) *SidecarResult {
		return testMailActAnswered(func(mail *SidecarMail, callback *testEvsCallback[*SidecarBlockBatch]) {
			act(mail, callback)
		}, func(answer *SidecarBlockBatch) *SidecarResult {
			return &SidecarResult{Ok: answer.Ok, Value: answer.Review, Code: answer.Code, Message: answer.Message}
		})
	}
	// a screen's JSON answer, its value the address, the state or the id it names
	screen := func(act func(mail *SidecarMail) (string, error)) func(mail *SidecarMail) *SidecarResult {
		return func(mail *SidecarMail) *SidecarResult {
			text, err := act(mail)
			answer := struct {
				SidecarResult
				Address      string                           `json:"address"`
				Unsubscribe  sidecarMailUnsubscribeState      `json:"unsubscribe"`
				EntryId      string                           `json:"entry_id"`
				Report       sidecar.MailSpamReportResult     `json:"report"`
				Registration sidecarMailBookPasskeyCredential `json:"registration"`
			}{}
			if err == nil {
				err = json.Unmarshal([]byte(text), &answer)
			}
			if err != nil {
				return &SidecarResult{Message: err.Error()}
			}
			answer.Value = answer.Address + answer.Unsubscribe.State + answer.EntryId + answer.Report.Network + answer.Registration.Id
			return &answer.SidecarResult
		}
	}
	sent := fmt.Sprintf("{\"send_id\":%q,\"recipients\":[{\"address\":\"dana@net.example\",\"outcome\":%q}]}", sendId, sidecar.MailSendDelivered)
	created := fmt.Sprintf("{\"address\":{\"address\":%q,\"kind\":\"id\",\"known\":true}}", address)
	unsubscribed := fmt.Sprintf("{\"state\":%q}", sidecar.MailUnsubscribeStateSent)
	burner := fmt.Sprintf("{\"address\":%q,\"label\":\"synthetic\"}", address)
	reported := fmt.Sprintf("{\"network\":%q,\"provider\":%q}", sidecar.MailSpamReportStateReported, sidecar.MailSpamReportStateOff)
	entry := fmt.Sprintf("{\"entry\":{\"entry_id\":%q,\"state\":\"live\"}}", entryId)
	registered := fmt.Sprintf("{\"credential_id\":%q,\"authenticator_data\":\"c3lu\",\"attestation_object\":\"c3lu\",\"public_key\":\"c3lu\"}",
		base64.StdEncoding.EncodeToString(credentialId[:]))
	messageIds := func() *StringList {
		ids := NewStringList()
		ids.Add(messageId)
		return ids
	}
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
		{"CreateBurner", sidecarControlMethodBurnerCreate, burner, address,
			testMailActAnswered(func(mail *SidecarMail, callback *testEvsCallback[*SidecarBurner]) {
				mail.CreateBurner("shop.example", callback)
			}, func(answer *SidecarBurner) *SidecarResult {
				return &SidecarResult{Ok: answer.Ok, Value: answer.Address, Code: answer.Code, Message: answer.Message}
			})},
		{"CreateCategory", sidecarControlMethodBurnerCreate, burner, address, screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().CreateCategory(`{"site":"shop.example"}`)
		})},
		{"RotateAddress", sidecarControlMethodBurnerRotate, burner, address, screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().RotateAddress(`{"address":"synthetic"}`)
		})},
		{"Burn", sidecarControlMethodBurnerBurn, "{}", "", answered(func(mail *SidecarMail, callback SidecarResultCallback) {
			mail.Burn(address, callback)
		})},
		{"BurnCategory", sidecarControlMethodBurnerBurn, "{}", "", screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().BurnCategory(`{"address":"synthetic"}`)
		})},
		{"PauseCategory", sidecarControlMethodBurnerPause, "{}", "", screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().PauseCategory(`{"address":"synthetic","paused":true}`)
		})},
		{"DecideBlock", "mail.block", "{}", "", answered(func(mail *SidecarMail, callback SidecarResultCallback) {
			mail.DecideBlock("synthetic", "block", callback)
		})},
		{"Unblock", "mail.block", "{}", "", answered(func(mail *SidecarMail, callback SidecarResultCallback) {
			mail.Unblock("synthetic", callback)
		})},
		{"BlockSender", "mail.block", `{"batch":{"review":"synthetic"}}`, "synthetic", batched(func(mail *SidecarMail, callback SidecarBlockBatchCallback) {
			mail.BlockSender(NewId(), callback)
		})},
		{"FinishBlockBatch", "mail.block", `{"batch":{"review":"synthetic"}}`, "synthetic", batched(func(mail *SidecarMail, callback SidecarBlockBatchCallback) {
			mail.FinishBlockBatch(callback)
		})},
		{"FinishReviewedBlockBatch", "mail.block", `{"batch":{"review":"synthetic"}}`, "synthetic", batched(func(mail *SidecarMail, callback SidecarBlockBatchCallback) {
			mail.FinishReviewedBlockBatch("synthetic", callback)
		})},
		{"ReportSpam", sidecarControlMethodMailReportSpam, reported, sidecar.MailSpamReportStateReported, screen(func(mail *SidecarMail) (string, error) {
			return mail.Inbox().ReportSpam(messageId, true)
		})},
		{"SetSpamReportSettings", sidecarControlMethodMailReportSettingsSet, "{}", "", screen(func(mail *SidecarMail) (string, error) {
			return mail.Inbox().SetSpamReportSettings(`{"to_network":true}`)
		})},
		{"Flag", sidecarControlMethodMailFlags, "{}", "", screen(func(mail *SidecarMail) (string, error) {
			return mail.Inbox().Flag(fmt.Sprintf("{\"ids\":[%q],\"seen\":true}", messageId))
		})},
		{"MarkSeen", sidecarControlMethodMailFlags, "{}", "", answered(func(mail *SidecarMail, callback SidecarResultCallback) {
			mail.MarkSeen(messageIds(), callback)
		})},
		{name: "turnOffMail", method: sidecarControlMethodMailDisable, answer: `{"permission_stands":false}`, run: func(mail *SidecarMail) *SidecarResult {
			ctx, cancel := sidecar.WithRequestTimeout(mail.ctx, nil, mail.settings.CallTimeout)
			defer cancel()
			return sidecarMailResultOf("", mail.backend.(sidecarMailOffBackend).turnOffMail(ctx))
		}},
		{"SetInboxSettings", sidecarControlMethodInboxSettingsSet, "{}", "", screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().SetInboxSettings(`{"address":"synthetic@net.example","notify":false}`)
		})},
		{"PutEntry", sidecarControlMethodMailVaultPut, entry, entryId, screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().PutEntry(`{"title":"synthetic"}`)
		})},
		{"DeleteEntry", sidecarControlMethodMailVaultRemove, "{}", "", screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().DeleteEntry(entryId)
		})},
		{"CreatePasskey", sidecarControlMethodMailPasskeyCreate, registered, sidecarMailPasskeyText(credentialId[:]), screen(func(mail *SidecarMail) (string, error) {
			return mail.Book().CreatePasskey(fmt.Sprintf("{\"entry_id\":%q,\"member_id\":%q,\"rp_id\":\"shop.example\",\"user_handle\":\"c3lu\",\"client_data_hash\":\"c3lu\"}",
				entryId, sidecar.NewId()))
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
	// the network the app follows, which the settings' changes name
	remote.applyStatusAt(&sidecarControlStatus{Networks: []sidecarControlNetworkStatus{{NetworkId: NewId(), SidecarId: NewId(),
		State: sidecarRemoteStateOnline, Generation: 1}}}, false, false, remote.revision())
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
	for _, act := range testMailWaitingActs() {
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
	for _, act := range testMailWaitingActs() {
		runs = append(runs, startTestMailAct(t, act, testingScaled(200*time.Millisecond), true))
	}
	guard := time.After(testingWaitGuard(t, 30*time.Second))
	for _, run := range runs {
		if run.act.asks() {
			continue
		}
		select {
		case result := <-run.ended:
			if result.Ok || result.Code != sidecarMailCodeUnavailable {
				t.Errorf("%s over a daemon that hangs: %+v", run.act.name, *result)
			}
		case <-guard:
			t.Fatalf("%s waits for a daemon that hangs", run.act.name)
		}
	}
	for _, run := range runs {
		if !run.act.asks() {
			continue
		}
		select {
		case result := <-run.ended:
			t.Errorf("%s was given up while ur may still ask the person: %+v", run.act.name, *result)
		default:
		}
	}
}
