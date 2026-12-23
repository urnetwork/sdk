//go:build !ios_extension && !js && !ios && !android

// Check how the mobile binding delivers ordered mail previews and records a reviewed choice.
package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Keep the offered card and the order of actions sent to the local mail reader.
type testMailBlockBackend struct {
	*testMailReadBackend
	calls    []string
	contacts []string
	card     sidecar.MailBlockCard
}

// Return fixed results for the requested operation and reject an unknown review.
func (self *testMailBlockBackend) blockRequest(ctx context.Context, request *sidecar.MailBlockRequest) (*sidecar.MailBlockResult, error) {
	self.calls = append(self.calls, request.Action)
	switch request.Action {
	case "finish_reviewed":
		if request.Review != "offered" {
			return nil, sidecar.ErrMailBlockChoice
		}
		return &sidecar.MailBlockResult{Batch: &sidecar.MailBlockBatch{Done: true}}, nil
	case "contacts":
		self.contacts = request.Contacts
		return &sidecar.MailBlockResult{}, nil
	case "count":
		count := int32(1)
		return &sidecar.MailBlockResult{Count: &count}, nil
	case "sender", "preview_sender":
		if request.MessageId == nil {
			return nil, sidecar.ErrMailBlockChoice
		}
	case "decide":
		if request.Key != self.card.Key || request.Choice != "block" {
			return nil, sidecar.ErrMailBlockChoice
		}
		self.card.Decision = request.Choice
	case "history":
		return &sidecar.MailBlockResult{History: &sidecar.MailBlockHistory{Count: 1, Entries: []*sidecar.MailBlockEntry{{Card: &self.card, State: "blocked", Time: 1710000000000}}}}, nil
	}
	return &sidecar.MailBlockResult{Batch: &sidecar.MailBlockBatch{Review: "offered", Cards: []*sidecar.MailBlockCard{&self.card}, Done: request.Action == "finish"}}, nil
}

// Check the order of callbacks and the subject and reason lists on the reviewed card.
func TestMailBlockWizardCallbackOrderAndLists(t *testing.T) {
	backend := &testMailBlockBackend{testMailReadBackend: newTestMailReadBackend(), card: sidecar.MailBlockCard{Key: "list:weekly.example", Subjects: []string{"Three", "Two", "One"}, Reasons: []string{"mailing_list", "never_opened"}}}
	mail := newTestSidecarMail(t, backend)
	first := newTestEvsCallback[*SidecarBlockBatch]()
	mail.GetBlockBatch(first)
	batch, err := first.await(t)
	if err != nil || !batch.Ok || batch.Done || batch.Cards.Len() != 1 || batch.Cards.Get(0).Subjects.Get(0) != "Three" {
		t.Fatalf("batch %+v %v", batch, err)
	}
	decision := newTestEvsCallback[*SidecarResult]()
	mail.DecideBlock(batch.Cards.Get(0).Key, "block", decision)
	if saved, err := decision.await(t); err != nil || !saved.Ok {
		t.Fatalf("save %+v %v", saved, err)
	}
	finish := newTestEvsCallback[*SidecarBlockBatch]()
	mail.FinishBlockBatch(finish)
	terminal, err := finish.await(t)
	if err != nil || !terminal.Ok || !terminal.Done || terminal.Blocked != 1 || terminal.Version <= batch.Version || terminal.Cards.Get(0).Decision != "block" || batch.Cards.Get(0).Decision != "" {
		t.Fatalf("done %+v %v", terminal, err)
	}
	read := newTestEvsCallback[*SidecarBlockHistory]()
	mail.GetBlockHistory(read)
	history, err := read.await(t)
	if err != nil || !history.Ok || history.Count != 1 || history.Version <= terminal.Version || history.Oldest.Len() != 1 || history.Entries.Len() != 1 || history.Entries.Get(0).State != "blocked" {
		t.Fatalf("history %+v %v", history, err)
	}
	encoded, err := json.Marshal(history)
	var decoded sidecar.MailBlockHistory
	if err != nil || json.Unmarshal(encoded, &decoded) != nil || decoded.Count != 1 || !slices.Equal(decoded.Entries[0].Card.Reasons, backend.card.Reasons) {
		t.Fatalf("wire %s %v", encoded, err)
	}
	unblock := newTestEvsCallback[*SidecarResult]()
	mail.Unblock(backend.card.Key, unblock)
	if result, err := unblock.await(t); err != nil || !result.Ok {
		t.Fatalf("unblock %+v %v", result, err)
	}
	one := newTestEvsCallback[*SidecarBlockBatch]()
	mail.BlockSender(NewId(), one)
	if result, err := one.await(t); err != nil || !result.Ok {
		t.Fatalf("sender %+v %v", result, err)
	}
	if !slices.Equal(backend.calls, []string{"batch", "decide", "finish", "history", "unblock", "sender"}) {
		t.Fatalf("calls %v", backend.calls)
	}
	mail.close()
	closed := newTestEvsCallback[*SidecarBlockBatch]()
	mail.GetBlockBatch(closed)
	if result, err := closed.await(t); err != nil || result.Ok || result.Code != sidecarMailCodeUnavailable || len(backend.calls) != 6 {
		t.Fatalf("closed %+v %v", result, err)
	}
}

// A store that takes no block set yet has a code of its own, from this app's core and from a daemon.
func TestMailBlockFormatCode(t *testing.T) {
	if code := sidecarMailCodeOf(sidecar.ErrMailBlockFormat); code != "MAIL_BLOCK_FORMAT" {
		t.Errorf("the core's refusal reads %s", code)
	}
	if code := sidecarMailRemoteCodeOf(&sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailBlockFormat.Error()}); code != "MAIL_BLOCK_FORMAT" {
		t.Errorf("the daemon's refusal reads %s", code)
	}
}

// Hand the wizard the person's contacts, and none of them once she no longer lets the app read them.
func TestMailBlockContactsCallback(t *testing.T) {
	backend := &testMailBlockBackend{testMailReadBackend: newTestMailReadBackend()}
	mail := newTestSidecarMail(t, backend)
	contacts := NewStringList()
	contacts.Add("Vera@Choir.example")
	for _, test := range []struct {
		addresses *StringList
		want      []string
	}{
		{addresses: contacts, want: []string{"Vera@Choir.example"}},
		{addresses: NewStringList()},
		{addresses: contacts, want: []string{"Vera@Choir.example"}},
		{},
	} {
		callback := newTestEvsCallback[*SidecarResult]()
		mail.SetContactAddresses(test.addresses, callback)
		if result, err := callback.await(t); err != nil || !result.Ok || !slices.Equal(backend.contacts, test.want) {
			t.Fatalf("the wizard holds %q, not %q: %+v %v", backend.contacts, test.want, result, err)
		}
	}
	if !slices.Equal(backend.calls, []string{"contacts", "contacts", "contacts", "contacts"}) {
		t.Fatalf("calls %v", backend.calls)
	}
}

// Exercise a single sender preview and the spam action through the mobile callbacks.
func TestMailBlockPreviewAndSpamCallbacks(t *testing.T) {
	backend := &testMailBlockBackend{testMailReadBackend: newTestMailReadBackend(), card: sidecar.MailBlockCard{Key: "address:sender@example.com", Kind: "spam"}}
	mail := newTestSidecarMail(t, backend)
	count := newTestEvsCallback[*SidecarResult]()
	mail.GetBlockPreviewCount(count)
	value, err := count.await(t)
	if err != nil || value == nil || !value.Ok || value.Value != "1" {
		t.Fatal("preview count", err)
	}
	preview := newTestEvsCallback[*SidecarBlockBatch]()
	mail.PreviewBlockSender(NewId(), preview)
	if one, err := preview.await(t); err != nil || !one.Ok || one.Cards.Len() != 1 {
		t.Fatal("sender preview", err)
	}
	spam := newTestEvsCallback[*SidecarBlockBatch]()
	mail.GetSpamBlockBatch(spam)
	batch, err := spam.await(t)
	if err != nil || !batch.Ok || !slices.Equal(backend.calls, []string{"count", "preview_sender", "spam"}) {
		t.Fatal("preview opened or replaced a batch", err)
	}
	done := newTestEvsCallback[*SidecarBlockBatch]()
	mail.FinishReviewedBlockBatch(batch.Review, done)
	if result, err := done.await(t); err != nil || !result.Ok || !result.Done {
		t.Fatal("review missing", err)
	}
}
