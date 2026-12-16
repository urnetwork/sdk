//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Reads each committed item, keeping its waiting, approval and not-sent continuations as stubs.
func TestSidecarSupportConversationReadsOnlyCommittedItems(t *testing.T) {
	const networkParams = `{"network":"the paired network"}`
	waiting := &sidecar.SupportItemStub{
		Entry: "100171", Status: "sending", FirstMillis: 8000, UpdatedMillis: 8000,
		Waiting: []string{"01010101010101010101010101010101"},
	}
	approval := &sidecar.SupportItemStub{
		Entry: "100171", Status: "sending", FirstMillis: 7000, UpdatedMillis: 7000,
		Approval: []string{"02020202020202020202020202020202"},
	}
	notSent := &sidecar.SupportItemStub{
		Entry: "100171", Status: "not_sent", FirstMillis: 6000, UpdatedMillis: 6000,
		NotSent: []string{"03030303030303030303030303030303"},
	}
	opener := &sidecar.SupportItemStub{
		Status: "sending", FirstMillis: 5000, UpdatedMillis: 5000,
		Waiting: []string{"04040404040404040404040404040404"},
	}
	committed := &sidecar.SupportItemStub{
		Entry: "100171", Status: "in_progress", FirstMillis: 3000, UpdatedMillis: 4000,
		Senders: []string{"you"}, Messages: 1, Replies: 1, UnreadReplies: 1,
	}
	committedRead := &sidecar.SupportReadResult{
		Entry: committed.Entry, Status: committed.Status,
		Messages: []*sidecar.SupportReadMessage{
			{Seq: 1, From: "you", Tier: sidecar.SupportTierHuman, Millis: 3000, Text: "The VPN drops after sleep."},
			{Seq: 2, From: "support", Millis: 4000, Reply: true, Text: "We are looking at it."},
		},
	}
	statusOnly := &sidecar.SupportItemStub{
		Entry: "100172", Status: "in_progress", FirstMillis: 9000, UpdatedMillis: 9000, Senders: []string{},
	}
	statusRead := &sidecar.SupportReadResult{
		Entry: statusOnly.Entry, Status: statusOnly.Status,
		Messages: []*sidecar.SupportReadMessage{{Seq: 1, From: "support", Millis: 9000, Reply: true}},
	}

	for _, test := range []struct {
		name       string
		request    string
		listParams string
		showParams string
		stubs      []*sidecar.SupportItemStub
		read       *sidecar.SupportReadResult
		items      []*sidecarSupportConversationItem
	}{
		{
			name: "whole conversation", listParams: networkParams,
			showParams: `{"network":"the paired network","entry":"100171"}`,
			stubs:      []*sidecar.SupportItemStub{waiting, nil, approval, notSent, opener, committed},
			read:       committedRead,
			items: []*sidecarSupportConversationItem{
				{Stub: waiting}, {Stub: approval}, {Stub: notSent}, {Stub: opener},
				{Stub: committed, Messages: committedRead.Messages},
			},
		},
		{
			name: "sending filter", request: `{"status":"sending"}`,
			listParams: `{"network":"the paired network","status":"sending"}`,
			stubs:      []*sidecar.SupportItemStub{waiting, approval, opener},
			read:       committedRead,
			items:      []*sidecarSupportConversationItem{{Stub: waiting}, {Stub: approval}, {Stub: opener}},
		},
		{
			name: "zero-count committed item", listParams: networkParams,
			showParams: `{"network":"the paired network","entry":"100172"}`,
			stubs:      []*sidecar.SupportItemStub{statusOnly},
			read:       statusRead,
			items:      []*sidecarSupportConversationItem{{Stub: statusOnly, Messages: statusRead.Messages}},
		},
	} {
		daemon := newTestSupportDaemon(map[string]any{
			"support.ls":   &sidecarControlSupportListReply{Items: test.stubs},
			"support.show": test.read,
		})
		answer, err := (&Sidecar{remote: daemon}).Support().Conversation(test.request)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		want, err := json.Marshal(&sidecarSupportConversation{Items: test.items})
		if err != nil {
			t.Fatalf("%s: encoding the expected conversation: %v", test.name, err)
		}
		if answer != string(want) {
			t.Fatalf("%s: Conversation returned %s, want %s", test.name, answer, want)
		}
		wantCalls := []testSupportDaemonCall{{method: "support.ls", params: json.RawMessage(test.listParams)}}
		if test.showParams != "" {
			wantCalls = append(wantCalls, testSupportDaemonCall{method: "support.show", params: json.RawMessage(test.showParams)})
		}
		if calls := daemon.taken(); !reflect.DeepEqual(calls, wantCalls) {
			t.Fatalf("%s: recorded calls %+v, want %+v", test.name, calls, wantCalls)
		}
	}
}

// The outbox's acts on the remote backend (AN-41, AN-42): Resend and Discard are the daemon's Confirm methods, sent
// confirmed, naming the paired network and the message's client_ref; Resend answers Send's reply; Logs with an entry
// asks support.logs for the follow-up's bundle, unconfirmed, and keeps its manifest beside the document.
func TestSidecarSupportRemoteOutboxActsAreConfirmed(t *testing.T) {
	const clientRef = "01010101010101010101010101010101"
	daemon := newTestSupportDaemon(map[string]any{
		sidecarControlMethodSupportResend: &sidecarSupportSendAnswer{Result: &sidecar.SupportSendResult{
			Outcome: sidecar.SupportOutcomeQueued, ClientRef: clientRef,
		}},
		sidecarControlMethodSupportDiscard: nil,
		sidecarControlMethodSupportLogs: &sidecarControlSupportLogsReply{
			Manifest: &sidecar.SupportLogManifest{Events: 2, First: 10, Last: 20, ByteCount: 300},
			Document: &sidecar.SupportLogBundleDocument{Format: sidecar.SupportLogBundleFormat, Header: &sidecar.SupportLogBundleHeader{}},
		},
	})
	support := (&Sidecar{remote: daemon}).Support()

	answerJson, err := support.Resend(clientRef)
	if err != nil || answerJson != `{"result":{"outcome":"queued","client_ref":"`+clientRef+`"}}` {
		t.Fatalf("Resend answered %s, %v", answerJson, err)
	}
	resent := daemon.last(t)
	if params := testSupportParamsOf(t, resent); resent.method != "support.resend" || !resent.confirmed ||
		params.ClientRef != clientRef || params.Network != "the paired network" {
		t.Fatalf("support.resend took %+v confirmed %v", params, resent.confirmed)
	}

	if err := support.Discard(clientRef); err != nil {
		t.Fatal(err)
	}
	discarded := daemon.last(t)
	if params := testSupportParamsOf(t, discarded); discarded.method != "support.discard" || !discarded.confirmed ||
		params.ClientRef != clientRef || params.Network != "the paired network" {
		t.Fatalf("support.discard took %+v confirmed %v", params, discarded.confirmed)
	}

	logsJson, err := support.Logs(`{"entry":"100171"}`)
	if err != nil || !strings.Contains(logsJson, `"manifest":{"events":2,"first":10,"last":20,"bytes":300`) {
		t.Fatalf("Logs of a follow-up answered %s, %v", logsJson, err)
	}
	logs := daemon.last(t)
	logsParams := &sidecarControlSupportLogsParams{}
	if err := json.Unmarshal(logs.params, logsParams); err != nil || logs.method != "support.logs" || logs.confirmed ||
		*logsParams != (sidecarControlSupportLogsParams{Network: "the paired network", Entry: "100171"}) {
		t.Fatalf("support.logs took %+v confirmed %v", logsParams, logs.confirmed)
	}
}

// A line of the outbox carries each message its stub names whole, from support.ls's outbox; a committed item's line
// carries none, and a daemon that sends no outbox leaves the lines as they were.
func TestSidecarSupportConversationCarriesTheOutboxWhole(t *testing.T) {
	waiting := &sidecar.SupportItemStub{
		Status: "sending", FirstMillis: 8000, UpdatedMillis: 8000, Waiting: []string{"01010101010101010101010101010101"},
	}
	continuing := &sidecar.SupportItemStub{
		Entry: "100171", Status: "not_sent", FirstMillis: 7000, UpdatedMillis: 7000, NotSent: []string{"02020202020202020202020202020202"},
	}
	committed := &sidecar.SupportItemStub{Entry: "100171", Status: "in_progress", FirstMillis: 3000, UpdatedMillis: 4000, Senders: []string{"you"}, Messages: 1}
	read := &sidecar.SupportReadResult{Entry: "100171", Status: "in_progress", Messages: []*sidecar.SupportReadMessage{
		{Seq: 1, From: "you", Tier: sidecar.SupportTierHuman, Millis: 3000, Text: "The VPN drops after sleep."},
	}}
	outbox := []*sidecar.SupportPageOutbox{
		{
			ClientRef: "01010101010101010101010101010101", State: "sending", CreatedMillis: 8000, Text: "It drops on Wi-Fi too.",
			Files: []*sidecar.SupportPageFile{{Name: "vpn.log", Type: "text", Bytes: 14}},
			Logs:  &sidecar.SupportPageBundle{Events: 3, First: 1, Last: 2, Bytes: 400, Kept: true},
		},
		{ClientRef: "02020202020202020202020202020202", Entry: "100171", State: "not_sent", CreatedMillis: 7000, Text: "Still drops."},
	}
	for _, test := range []struct {
		name   string
		outbox []*sidecar.SupportPageOutbox
		items  []*sidecarSupportConversationItem
	}{
		{
			name: "with the outbox", outbox: outbox,
			items: []*sidecarSupportConversationItem{
				{Stub: waiting, Outbox: outbox[:1]}, {Stub: continuing, Outbox: outbox[1:]}, {Stub: committed, Messages: read.Messages},
			},
		},
		{
			name:  "from a daemon before AN-41",
			items: []*sidecarSupportConversationItem{{Stub: waiting}, {Stub: continuing}, {Stub: committed, Messages: read.Messages}},
		},
	} {
		daemon := newTestSupportDaemon(map[string]any{
			"support.ls":   &sidecarControlSupportListReply{Items: []*sidecar.SupportItemStub{waiting, continuing, committed}, Outbox: test.outbox},
			"support.show": read,
		})
		answer, err := (&Sidecar{remote: daemon}).Support().Conversation("")
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		want, err := json.Marshal(&sidecarSupportConversation{Items: test.items})
		if err != nil {
			t.Fatal(err)
		}
		if answer != string(want) {
			t.Fatalf("%s: Conversation returned %s, want %s", test.name, answer, want)
		}
	}
}

// On the enrolled core, alike through both backends (AN-41): a message that waits is listed whole in its line; the
// person's Resend tries it again under its client_ref; Discard removes it; then Resend and Discard both refuse it
// not_found. Logs with an entry answers the follow-up's bundle and its manifest locally. The policy names no host, so
// nothing leaves the process.
func TestSidecarSupportOutboxActsOnBothBackends(t *testing.T) {
	local := newTestSupportSendingSidecarWith(t, testSupportServiceOn)
	client, backends := newTestSupportBackends(t, local)
	client.SetSources(&sidecar.SupportSources{
		Disclosures: testSupportStateDisclosure{current: 2, acknowledged: 2},
		Network:     &testSidecarSupportNetwork{Egress: sidecar.SupportEgressOn, Agents: true, Logs: true},
	})
	sentJson, err := backends["local"].Send(`{"text":"The VPN drops after sleep."}`)
	sent := &sidecarSupportSendAnswer{}
	if err != nil || json.Unmarshal([]byte(sentJson), sent) != nil || sent.Result == nil || sent.Result.ClientRef == "" {
		t.Fatalf("Send answered %s, %v", sentJson, err)
	}
	clientRef := sent.Result.ClientRef

	answers := map[string][2]string{}
	for name, support := range backends {
		conversationJson, err := support.Conversation("")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		conversation := &sidecarSupportConversation{}
		if err := json.Unmarshal([]byte(conversationJson), conversation); err != nil || len(conversation.Items) != 1 {
			t.Fatalf("%s: Conversation %s, %v", name, conversationJson, err)
		}
		line := conversation.Items[0]
		if len(line.Outbox) != 1 || line.Outbox[0].ClientRef != clientRef || line.Outbox[0].State != "sending" ||
			line.Outbox[0].Text != "The VPN drops after sleep." || len(line.Stub.Waiting) != 1 {
			t.Fatalf("%s: the waiting line is %s", name, conversationJson)
		}
		resentJson, err := support.Resend(clientRef)
		if err != nil || resentJson != `{"result":{"outcome":"queued","client_ref":"`+clientRef+`"}}` {
			t.Fatalf("%s: Resend answered %s, %v", name, resentJson, err)
		}
		answers[name] = [2]string{conversationJson, resentJson}
	}
	if answers["local"] != answers["remote"] {
		t.Fatalf("the backends answer %v and %v", answers["local"], answers["remote"])
	}

	if err := backends["remote"].Discard(clientRef); err != nil {
		t.Fatal(err)
	}
	refusals := map[string]string{}
	for name, support := range backends {
		if conversationJson, err := support.Conversation(""); err != nil || conversationJson != `{"items":[]}` {
			t.Fatalf("%s: after the discard Conversation answered %s, %v", name, conversationJson, err)
		}
		if err := support.Discard(clientRef); err == nil || !strings.Contains(err.Error(), "not_found") {
			t.Fatalf("%s: a second Discard answered %v", name, err)
		}
		resentJson, err := support.Resend(clientRef)
		if err != nil || !strings.Contains(resentJson, `"refusal":"not_found"`) {
			t.Fatalf("%s: Resend of a discarded message answered %s, %v", name, resentJson, err)
		}
		refusals[name] = resentJson
	}
	if refusals["local"] != refusals["remote"] {
		t.Fatalf("the backends refuse %s and %s", refusals["local"], refusals["remote"])
	}

	logsJson, err := backends["local"].Logs(`{"entry":"100171"}`)
	logs := &sidecarSupportLogsAnswer{}
	if err != nil || json.Unmarshal([]byte(logsJson), logs) != nil || logs.SupportLogBundleDocument == nil || logs.Manifest == nil ||
		logs.Format != sidecar.SupportLogBundleFormat || logs.Manifest.Events != len(logs.Events) {
		t.Fatalf("Logs of a follow-up answered %s, %v", logsJson, err)
	}
}
