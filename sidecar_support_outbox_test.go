//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"reflect"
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
