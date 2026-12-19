//go:build !ios_extension && !js && !ios && !android

// Exercise the native records callbacks over a local control connection.
// A paired mailbox and a display label grant no key or repair authority.
package sdk

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Keep all six prompt states in order. Only another_device carries the
// display name. A key held elsewhere never contributes an apply preview.
func TestMailRecordsDevicePromptsOverTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	prompts := []string{"hidden", "fix", "another_device", "ask_admin", "checking", "ours"}
	receiver := &sidecar.MailPlaceReceiver{SidecarId: sidecar.NewId(), ClientId: sidecar.NewId()}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailPlace:
			return &sidecar.MailPlace{Kind: sidecar.MailPlaceRemote, Receiver: receiver, Online: true}, nil, true
		case "mail.records":
			var args sidecar.MailRecordsRequest
			if request.UrConfirmed || json.Unmarshal(request.Params, &args) != nil || args.Preview != "" {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "invalid read"}, true
			}
			answer := &sidecar.MailRecords{Fixes: []string{}}
			for i, prompt := range prompts {
				if args.Action == "preview" && prompt != "another_device" {
					continue
				}
				domain := &sidecar.MailDomain{Domain: string(rune('a'+i)) + ".example", Kind: "label", Prompt: prompt, Records: []*sidecar.MailRecord{}}
				if prompt == "another_device" {
					domain.Device = "sam-laptop"
					domain.Records = append(domain.Records, &sidecar.MailRecord{Owner: "_25._tcp.mx.c.example.", Type: "TLSA", State: "wrong"})
				}
				answer.Domains = append(answer.Domains, domain)
			}
			return answer, nil, true
		case "mail.records.fix":
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "key held elsewhere"}, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	mail := remote.GetMail()
	if place := testMailPlace(t, mail); !place.Ok || place.Mode != SidecarMailPlacePaired {
		t.Fatal("expected a paired mailbox")
	}
	read := newTestEvsCallback[*SidecarMailRecords]()
	mail.GetMailRecords(true, read)
	result, err := read.await(t)
	if err != nil || !result.Ok || !result.ShowPrompt || result.CanApply || result.Domains.Len() != len(prompts) {
		t.Fatal("missing checked prompts", err)
	}
	for i, prompt := range prompts {
		want := ""
		if prompt == "another_device" {
			want = "sam-laptop"
		}
		if domain := result.Domains.Get(i); domain.Prompt != prompt || domain.Device != want {
			t.Fatalf("unexpected device label for %s", prompt)
		}
	}
	preview := newTestEvsCallback[*SidecarMailRecords]()
	mail.FixMailRecords(true, preview)
	status, err := preview.await(t)
	if err != nil || !status.Ok || !status.ShowPrompt || status.CanApply || status.Fixes.Len() != 0 ||
		status.Domains.Get(0).Records.Get(0).Replacement != "" {
		t.Fatal("named a foreign key as a local fix", err)
	}
	apply := newTestEvsCallback[*SidecarMailRecords]()
	mail.ApplyReviewedMailRecords(status.Version, apply)
	if result, err := apply.await(t); err != nil || result.Ok || slices.Contains(daemon.seenMethods(), "mail.records.fix") {
		t.Fatal("a label became a repair approval", err)
	}
	replace := newTestEvsCallback[*SidecarMailRecords]()
	mail.ReplaceMailRecordKey("forged", replace)
	if result, err := replace.await(t); err != nil || result.Ok {
		t.Fatal("daemon refused a replacement but the app reported success", err)
	}
	var actions []string
	for _, request := range daemon.seen() {
		if request.Method != "mail.records" && request.Method != "mail.records.fix" {
			continue
		}
		var args sidecar.MailRecordsRequest
		if json.Unmarshal(request.Params, &args) != nil || request.UrConfirmed != (args.Action == "replace") ||
			(request.Method == "mail.records.fix") != (args.Action == "replace") {
			t.Fatal("incorrect control method or confirmation")
		}
		actions = append(actions, args.Action)
	}
	if !slices.Equal(actions, []string{"refresh", "preview", "replace"}) {
		t.Fatal("unexpected control calls", actions)
	}
}
