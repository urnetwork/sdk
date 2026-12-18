//go:build js && wasm && sidecar_page

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

type pageMailFixture struct {
	sent    int
	current sidecar.Id
	moved   bool
}

func (self *pageMailFixture) Unread(context.Context) (*sidecar.MailInboxUnread, error) {
	return &sidecar.MailInboxUnread{Inboxes: 4, NewestId: "not shared", Complete: true}, nil
}
func (self *pageMailFixture) BurnerCategories(context.Context) (map[string]string, error) {
	return map[string]string{"green-32": "orange-23"}, nil
}
func (self *pageMailFixture) ListSelected(_ context.Context, selection *sidecar.MailInboxSelect, list *sidecar.MailListArgs) (*sidecar.MailInboxPage, error) {
	if list.Limit != 40 || len(selection.BurnerLabels) != 2 || list.Folder != sidecar.MailFolderInbox {
		return nil, errors.New("not shared")
	}
	return &sidecar.MailInboxPage{Messages: []*sidecar.MailInboxMessage{{Subject: "Selected", Code: "not shared"}}}, nil
}
func (self *pageMailFixture) ReadMessage(context.Context, sidecar.MailMessageRef) (*sidecar.MailInboxRead, error) {
	if self.moved {
		self.current = sidecar.Id{2}
	}
	return &sidecar.MailInboxRead{Text: "message body", Headers: []*sidecar.MailInboxHeader{{}}}, nil
}
func (self *pageMailFixture) Search(_ context.Context, args *sidecar.MailSearchArgs) (*sidecar.SearchStream, error) {
	if args.Text != "test" || args.AllowMetered || args.More {
		return nil, errors.New("not shared")
	}
	return sidecar.NewSearchStream(self), nil
}
func (self *pageMailFixture) Next() ([]sidecar.SearchHit, sidecar.SearchProgress, bool, error) {
	return []sidecar.SearchHit{{Snippet: "not shared", Withheld: true}}, sidecar.SearchProgress{Uncovered: 1}, true, nil
}
func (self *pageMailFixture) Close() {}
func (self *pageMailFixture) SubmitSend(_ context.Context, args *sidecar.MailSendArgs) (*sidecar.MailSendResult, error) {
	self.sent++
	if args.From != "me@example.invalid" || len(args.To) != 1 || args.To[0] != "you@example.invalid" || args.Action.Decision != nil || args.Action.AgentId != nil {
		return nil, errors.New("not shared")
	}
	return &sidecar.MailSendResult{Recipients: []*sidecar.MailSendRecipient{{Outcome: sidecar.MailSendQueued}}, EffectKey: []byte("not shared")}, nil
}

func TestPageMemberViews(t *testing.T) {
	fixture := &pageMailFixture{current: sidecar.Id{1}}
	write := true
	app := &pageViews{
		member: func(want bool) (sidecar.Id, error) {
			if want && !write {
				return sidecar.Id{}, errPageView
			}
			return fixture.current, nil
		},
		mail: func() (pageViewMail, error) { return fixture, nil },
		storage: func() *sidecar.SidecarStorageState {
			return &sidecar.SidecarStorageState{HolderAccount: "not shared", Migrations: 2, Queued: 1}
		},
		sessions: func(_ context.Context, member sidecar.Id, query string) (*sidecar.SessionSizes, error) {
			if member != (sidecar.Id{1}) || query != "label" {
				return nil, errors.New("not shared")
			}
			return &sidecar.SessionSizes{Runs: []*sidecar.SessionRunSize{{AgentLabel: "research"}}}, nil
		},
	}
	call := func(fields string, want string) {
		t.Helper()
		reply := app.HandleJson(t.Context(), []byte(`{"id":"x",`+fields+`}`))
		var decoded pageViewReply
		if json.Unmarshal(reply, &decoded) != nil || strings.Contains(string(reply), "not shared") ||
			decoded.Ok != (want != "") || (want != "" && !strings.Contains(string(reply), want)) ||
			(want == "" && decoded.View != nil) {
			t.Errorf("fields %s returned %s, wanted %q", fields, reply, want)
		}
	}
	call(`"op":"app_storage"`, `"migrations":2`)
	call(`"op":"app_sessions","query":"label"`, "research")
	call(`"op":"app_inboxes"`, `"unread":4`)
	call(`"op":"app_messages","category":"orange-23"`, "Selected")
	call(`"op":"app_search","query":"test"`, `"incomplete":true`)
	call(`"op":"app_read","message":"bad"`, "")
	const read = `"op":"app_read","message":"202601/10000000-0000-0000-0000-000000000001"`
	call(read, "message body")
	const draft = `"op":"app_compose","from":"me@example.invalid","to":"you@example.invalid","text":"draft"`
	for _, invalid := range []string{draft, draft + `,"confirmed":"yes"`, draft + `,"confirmed":false`,
		draft + `,"confirmed":true,"network_id":"other"`, draft + `,"confirmed":true,"op":"app_compose"`,
		draft + `,"confirmed":true,"decision":{}`, draft + `,"confirmed":true,"TO":"other"`,
		`"op":"app_search","query":"test","more":true`, `"op":"app_messages","address":"x","category":"x"`} {
		call(invalid, "")
	}
	write = false
	call(draft+`,"confirmed":true`, "")
	write = true
	call(draft+`,"confirmed":true`, `"outcome":"queued"`)
	if fixture.sent != 1 {
		t.Fatalf("submitted %d times", fixture.sent)
	}
	fixture.moved = true
	call(read, "")
	fixture.current = sidecar.Id{}
	call(`"op":"app_storage"`, "")
}

func TestPageMemberViewsNoBurner(t *testing.T) {
	for _, network := range []*pageNetwork{nil, {}, {ephemeral: true, local: &sidecar.Sidecar{}, memberDevice: true}, {local: &sidecar.Sidecar{}}} {
		if _, err := startPageViews(network); err == nil {
			t.Fatal("opened unadmitted page")
		}
	}
}
