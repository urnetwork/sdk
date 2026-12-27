//go:build !ios_extension && !js && !ios && !android

// Inbox().SaveAttachment (sidecar_mail_attachment.go) on a test backend and on the remote one against a test daemon: the
// file the core wrote, each refusal by its code on both backends, an id out of shape refused before any backend, and the
// daemon's mail.attachment sent confirmed. Every name is synthetic.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A read backend that saves attachments, as a test sets it: what it answers, and what it was asked.
type testMailAttachmentBackend struct {
	*testMailReadBackend
	saved       *sidecar.MailAttachmentSaved
	err         error
	args        []*sidecar.MailAttachmentArgs
	directories []string
}

// See sidecarMailAttachmentBackend; it keeps what it was asked.
func (self *testMailAttachmentBackend) saveAttachment(ctx context.Context, args *sidecar.MailAttachmentArgs, directory string) (*sidecar.MailAttachmentSaved, error) {
	self.args, self.directories = append(self.args, args), append(self.directories, directory)
	return self.saved, self.err
}

// SaveAttachment's answer, decoded.
func testMailAttachmentAnswer(t *testing.T, inbox *SidecarMailInbox, messageId string, index int64) *sidecarMailInboxAttachmentAnswer {
	t.Helper()
	text, err := inbox.SaveAttachment(messageId, index, "/synthetic")
	if err != nil {
		t.Fatal(err)
	}
	answer := &sidecarMailInboxAttachmentAnswer{}
	if err := json.Unmarshal([]byte(text), answer); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return answer
}

// An app gets the saved file's place, name, type and size, and a code of its own for each way a save fails.
func TestMailInboxSaveAttachmentAnswersTheFile(t *testing.T) {
	backend := &testMailAttachmentBackend{testMailReadBackend: newTestMailReadBackend(), saved: &sidecar.MailAttachmentSaved{
		Path: "/synthetic/report.pdf", Name: "report.pdf", Type: "application/pdf", ByteCount: 7, Damaged: true,
	}}
	inbox := newTestSidecarMail(t, backend).Inbox()
	message := testMailInboxMessage(1)
	if answer := testMailAttachmentAnswer(t, inbox, message.Id, 3); !answer.Ok || answer.Attachment == nil || *answer.Attachment != *backend.saved {
		t.Fatalf("saved %+v", answer)
	}
	if len(backend.args) != 1 || (sidecar.MailMessageRef{Month: backend.args[0].Month, Id: backend.args[0].Id}).String() != message.Id ||
		backend.args[0].Index != 3 || backend.directories[0] != "/synthetic" {
		t.Fatalf("the backend was asked %+v in %v", backend.args, backend.directories)
	}
	backend.saved = nil
	for err, code := range map[error]string{
		sidecar.ErrMailAttachmentFolder: "MAIL_ATTACHMENT_FOLDER",
		sidecar.ErrMailViewEntryAbsent:  sidecarMailCodeInvalid,
		sidecar.ErrMailClientInvalid:    sidecarMailCodeInvalid,
		sidecar.ErrMailUnbound:          sidecarMailCodeUnavailable,
	} {
		backend.err = errors.Join(err, errors.New("detail"))
		if answer := testMailAttachmentAnswer(t, inbox, message.Id, 0); answer.Ok || answer.Code != code || answer.Attachment != nil {
			t.Errorf("%v: %+v", err, answer)
		}
	}
	asked := len(backend.args)
	if answer := testMailAttachmentAnswer(t, inbox, "202611", 0); answer.Ok || answer.Code != sidecarMailCodeInvalid || len(backend.args) != asked {
		t.Errorf("an id out of shape: %+v, asked %d times", answer, len(backend.args)-asked)
	}
	plain := newTestSidecarMail(t, newTestMailReadBackend()).Inbox()
	if answer := testMailAttachmentAnswer(t, plain, message.Id, 0); answer.Ok || answer.Code != sidecarMailCodeUnavailable {
		t.Errorf("a backend that saves none: %+v", answer)
	}
	if _, err := (&sidecarMailCoreBackend{}).saveAttachment(t.Context(), &sidecar.MailAttachmentArgs{}, "/synthetic"); !errors.Is(err, sidecar.ErrMailUnbound) {
		t.Errorf("an unbound core: %v", err)
	}
}

// An app beside ur daemon has the daemon save it, through the confirmed method.
func TestMailInboxSaveAttachmentRemoteCallsTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	message := testMailInboxMessage(1)
	var answerLock sync.Mutex
	replies := []func() (any, *sidecar.DaemonRpcError){
		func() (any, *sidecar.DaemonRpcError) {
			return &sidecar.MailAttachmentSaved{Path: "/synthetic/report.pdf", Name: "report.pdf", Type: "application/pdf", ByteCount: 7}, nil
		},
		func() (any, *sidecar.DaemonRpcError) {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailAttachmentFolder.Error() + ": no space left on device"}
		},
		func() (any, *sidecar.DaemonRpcError) { return map[string]any{}, nil },
	}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailAttachment {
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
	if answer := testMailAttachmentAnswer(t, inbox, message.Id, 1); !answer.Ok || answer.Attachment == nil || answer.Attachment.Path != "/synthetic/report.pdf" ||
		answer.Attachment.ByteCount != 7 {
		t.Fatalf("saved %+v", answer)
	}
	if answer := testMailAttachmentAnswer(t, inbox, message.Id, 1); answer.Ok || answer.Code != sidecarMailCodeAttachmentFolder || !strings.Contains(answer.Message, "no space left") {
		t.Errorf("a full folder %+v", answer)
	}
	if answer := testMailAttachmentAnswer(t, inbox, message.Id, 1); answer.Ok || answer.Code != sidecarMailCodeUnavailable {
		t.Errorf("a reply naming no file %+v", answer)
	}
	calls := 0
	for _, request := range daemon.seen() {
		if request.Method != sidecarControlMethodMailAttachment {
			continue
		}
		calls += 1
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		if !request.UrConfirmed || params["id"] != message.Id || params["index"] != float64(1) || params["directory"] != "/synthetic" {
			t.Errorf("the daemon was asked %+v with %v", request, params)
		}
	}
	if calls != 3 {
		t.Errorf("the daemon was asked %d times", calls)
	}
}

// An attachment takes as long as its bytes do: neither the inbox's bound nor that of the app's other calls to its daemon,
// which here every one of them passes at once, ends a save, and the app does not read its daemon as offline meanwhile. The
// app's close ends one.
func TestMailInboxSaveAttachmentHasNoCallBound(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailAttachment {
			return nil, nil, false
		}
		return &sidecar.MailAttachmentSaved{Path: "/synthetic/film.mov", Name: "film.mov", ByteCount: 7}, nil, true
	}
	daemon.start()
	remoteSettings := defaultSidecarRemoteSettings()
	remoteSettings.CallTimeout = time.Nanosecond
	remote, err := newSidecarRemote(context.Background(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial: sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion), remoteSettings: remoteSettings, noStatusPoll: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote", remote) })
	settings := defaultSidecarMailSettings()
	settings.CallTimeout = time.Nanosecond
	mail := newSidecarMail(context.Background(), &sidecarMailRemoteBackend{remote: remote.remote}, settings)
	t.Cleanup(mail.close)
	message := testMailInboxMessage(1)
	if answer := testMailAttachmentAnswer(t, mail.Inbox(), message.Id, 0); !answer.Ok || answer.Attachment == nil || answer.Attachment.Path != "/synthetic/film.mov" {
		t.Fatalf("through the daemon: %+v", answer)
	}

	waiting := &testMailAttachmentWaiting{testMailReadBackend: newTestMailReadBackend(), asked: make(chan struct{})}
	core := newSidecarMail(context.Background(), waiting, settings)
	t.Cleanup(core.close)
	inbox := core.Inbox()
	go func() {
		<-waiting.asked
		core.close()
	}()
	if answer := testMailAttachmentAnswer(t, inbox, message.Id, 0); answer.Ok || answer.Code != sidecarMailCodeUnavailable || waiting.bounded {
		t.Fatalf("in process, until the app closes: %+v, bounded %t", answer, waiting.bounded)
	}
	if answer := testMailAttachmentAnswer(t, inbox, message.Id, 0); answer.Ok || answer.Code != sidecarMailCodeUnavailable {
		t.Fatalf("once it closed: %+v", answer)
	}
}

// A read backend whose save goes on until its context ends, and which notes whether that has a deadline.
type testMailAttachmentWaiting struct {
	*testMailReadBackend
	asked   chan struct{}
	bounded bool
}

func (self *testMailAttachmentWaiting) saveAttachment(ctx context.Context, args *sidecar.MailAttachmentArgs, directory string) (*sidecar.MailAttachmentSaved, error) {
	_, self.bounded = ctx.Deadline()
	close(self.asked)
	<-ctx.Done()
	return nil, ctx.Err()
}
