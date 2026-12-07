//go:build !ios_extension && !js

// Covers the SDK conversation's paging refusal and the existing read and unread behavior.
package sdk

import (
	"encoding/json"
	"errors"
	"io"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/sidecartest"
)

// An explicit page is unavailable before the SDK calls either legacy daemon read.
func TestSidecarSupportConversationRefusesPagingBeforeDaemonCalls(t *testing.T) {
	daemon := newTestSupportDaemon(nil)
	support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
	for _, request := range []string{
		`{"after":"synthetic-cursor"}`,
		`{"after":""}`,
		`{"after":null}`,
		`{"limit":20}`,
		`{"limit":0}`,
		`{"limit":null}`,
		`{"after":null,"limit":20,"status":"in_progress"}`,
	} {
		if reply, err := support.Conversation(request); reply != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) {
			t.Fatalf("Conversation(%s) = %q, %v", request, reply, err)
		}
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Fatalf("paging dispatched %d daemon calls", len(calls))
	}
}

// The same stored reply remains unread after an explicit page and is marked read by the existing conversation.
func TestSidecarSupportConversationRefusesPagingWithoutMarkingRead(t *testing.T) {
	world := sidecartest.NewNet(t.Context(), nil)
	t.Cleanup(world.Close)
	device, err := world.AddSidecar("support-page-guard", nil)
	if err != nil {
		t.Fatal(err)
	}
	running := device.Sidecar()
	store, err := running.LocalStore().Directory("support", "support")
	if err != nil {
		t.Fatal(err)
	}
	file, err := store.Create("state.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	const state = `{"items":[{"entry":"100171","status":"in_progress","messages":[{"seq":1,"text":"Synthetic reply.","reply":true}]}],"sends":[]}`
	if _, err := io.WriteString(file, state); err != nil {
		t.Fatal(err)
	}
	if err := file.Commit(); err != nil {
		t.Fatal(err)
	}
	client, err := running.Support()
	if err != nil {
		t.Fatal(err)
	}
	if unread, err := client.UnreadReplies(); unread != 1 || err != nil {
		t.Fatalf("fixture unread = %d, %v", unread, err)
	}
	support := (&Sidecar{ctx: t.Context(), local: running}).Support()
	if reply, err := support.Conversation(`{"limit":1,"status":"in_progress"}`); reply != "" || !errors.Is(err, sidecar.ErrSupportUnavailable) {
		t.Fatalf("paged Conversation = %q, %v", reply, err)
	}
	if unread, err := client.UnreadReplies(); unread != 1 || err != nil {
		t.Fatalf("unread after paging = %d, %v", unread, err)
	}
	reply, err := support.Conversation(`{"status":"in_progress"}`)
	if err != nil {
		t.Fatal(err)
	}
	var conversation sidecarSupportConversation
	if err := json.Unmarshal([]byte(reply), &conversation); err != nil {
		t.Fatal(err)
	}
	if len(conversation.Items) != 1 || conversation.Items[0] == nil || len(conversation.Items[0].Messages) != 1 ||
		conversation.Items[0].Messages[0] == nil || conversation.Items[0].Messages[0].Text != "Synthetic reply." {
		t.Fatalf("legacy Conversation = %s", reply)
	}
	if unread, err := client.UnreadReplies(); unread != 0 || err != nil {
		t.Fatalf("unread after legacy Conversation = %d, %v", unread, err)
	}
}

// The existing forms and unrelated fields still take the same paired, unconfirmed reads.
func TestSidecarSupportConversationKeepsLegacyRequestForms(t *testing.T) {
	for _, test := range []struct {
		request string
		status  string
	}{
		{request: ""},
		{request: `{}`},
		{request: `null`},
		{request: `{"status":"in_progress"}`, status: "in_progress"},
		{request: `{"status":"in_progress","unrelated":{"after":"ignored","limit":1}}`, status: "in_progress"},
	} {
		daemon := newTestSupportDaemon(map[string]any{
			sidecarControlMethodSupportList: &sidecarControlSupportListReply{Items: []*sidecar.SupportItemStub{{Entry: "100171"}}},
			sidecarControlMethodSupportShow: &sidecar.SupportReadResult{Entry: "100171"},
		})
		support := (&Sidecar{ctx: t.Context(), remote: daemon}).Support()
		reply, err := support.Conversation(test.request)
		if err != nil || reply == "" {
			t.Fatalf("Conversation(%q) = %q, %v", test.request, reply, err)
		}
		calls := daemon.taken()
		if len(calls) != 2 || calls[0].method != sidecarControlMethodSupportList || calls[0].confirmed ||
			calls[1].method != sidecarControlMethodSupportShow || calls[1].confirmed {
			t.Fatalf("Conversation(%q) calls = %+v", test.request, calls)
		}
		list, show := testSupportParamsOf(t, calls[0]), testSupportParamsOf(t, calls[1])
		if list.Status != test.status || show.Entry != "100171" ||
			list.Network != daemon.network() || show.Network != daemon.network() {
			t.Fatalf("Conversation(%q) list = %+v, show = %+v", test.request, list, show)
		}
	}
}
