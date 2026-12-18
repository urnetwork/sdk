//go:build !ios_extension && !js && !ios && !android

// Exercise native calls with one genuinely independent approval for a replaced key.
package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Captures the action crossing the core boundary, without using a real account.
type testMailRecordsBackend struct {
	*testMailReadBackend
	actions []string
}

// Refuse changes not bound to the synthetic previews.
func (self *testMailRecordsBackend) mailRecords(_ context.Context, request *sidecar.MailRecordsRequest) (*sidecar.MailRecords, error) {
	self.actions = append(self.actions, request.Action)
	if request.Action == "apply" && request.Preview != "current" || request.Action == "replace" && request.Preview != "explicit" {
		return nil, sidecar.ErrMailRecordsApproval
	}
	return &sidecar.MailRecords{Preview: "current", Fixes: []string{"restore one key"}, Domains: []*sidecar.MailDomain{{
		Domain: "acct.example", Kind: "label", Prompt: "fix",
		History: []*sidecar.MailRecordChange{{Owner: "_25._tcp.mx.acct.example.", Type: "TLSA", Action: "repair", Time: 100}},
		Records: []*sidecar.MailRecord{{Owner: "_25._tcp.mx.acct.example.", Type: "TLSA", Replacement: "explicit"}},
	}}}, nil
}

// A read cannot authorize an apply. A preview is spent once, never by a key replacement.
func TestMailRecordsNativePreviewAndSeparateApproval(t *testing.T) {
	backend := &testMailRecordsBackend{testMailReadBackend: newTestMailReadBackend()}
	mail := newTestSidecarMail(t, backend)
	read := newTestEvsCallback[*SidecarMailRecords]()
	mail.GetMailRecords(true, read)
	got, err := read.await(t)
	if err != nil || !got.Ok || got.CanApply || !got.ShowPrompt || got.Domains.Get(0).Records.Get(0).Replacement != "explicit" {
		t.Fatalf("read %+v %v", got, err)
	}
	history := got.Domains.Get(0).History
	if history == nil || history.Len() != 1 || history.Get(0).Time != 100 || history.Get(0).Action != "repair" {
		t.Fatal("checked history missing")
	}
	for _, test := range []struct{ preview, ok bool }{{}, {preview: true, ok: true}, {ok: true}, {}} {
		callback := newTestEvsCallback[*SidecarMailRecords]()
		mail.FixMailRecords(test.preview, callback)
		next, err := callback.await(t)
		if err != nil || next.Ok != test.ok || next.Version <= got.Version || next.CanApply != test.preview {
			t.Fatalf("preview %t: %+v %v", test.preview, next, err)
		}
		got = next
	}
	change := newTestEvsCallback[*SidecarMailRecords]()
	mail.ReplaceMailRecordKey("explicit", change)
	if result, err := change.await(t); err != nil || !result.Ok {
		t.Fatalf("replacement %+v %v", result, err)
	}
	if !slices.Equal(backend.actions, []string{"refresh", "preview", "apply", "replace"}) {
		t.Fatalf("calls %v", backend.actions)
	}
}

// Only the captured member may obtain copy records, with no client-token fallback.
func TestMailRecordsTeamDomainConsent(t *testing.T) {
	server := newTeamTestServer()
	jwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}, jwt)
	server.set("POST /network/dns/connect", 200, `{"domain":"team.example","records":[{"owner":"ur._domainkey.team.example.","type":"NS","want":"ns1.root.example."}]}`)
	server.set("POST /network/dns/dmarc-manage", 200, `{"domain":"team.example","records":[{"owner":"_dmarc.team.example.","type":"CNAME","want":"token._dmarc.net.root.example."}]}`)
	for _, action := range []string{`{"domain":"team.example","groups":["delegate"]}`, `{"domain":"team.example","manage":true}`} {
		result, err := team.ChangeMailDomain(teamTestMemberId, action)
		var answer sidecarTeamMailChange
		if err != nil || json.Unmarshal([]byte(result), &answer) != nil || !answer.Ok || len(answer.Records) != 1 {
			t.Fatalf("domain change %s %v", result, err)
		}
	}
	for _, action := range []string{`{"domain":"team.example","groups":["dmarc","managed"]}`, `{"domain":"team.example","groups":["mx"],"manage":true}`} {
		result, err := team.ChangeMailDomain(teamTestMemberId, action)
		var answer sidecarTeamMailChange
		if err != nil || json.Unmarshal([]byte(result), &answer) != nil || answer.Ok {
			t.Fatalf("mixed groups %s %v", result, err)
		}
	}
	if _, err := team.ChangeMailDomain(NewId().String(), `{"domain":"team.example","manage":false}`); err != nil {
		t.Fatal(err)
	}
	seen := server.seen()
	if len(seen) != 2 || seen[0].byJwt != jwt || seen[1].byJwt != jwt {
		t.Fatal("unexpected request count or credential")
	}
}

// Two open screens cannot spend one another's preview, even when the backend still has the same public data.
func TestMailRecordsReviewedScreenCannotSpendAnotherPreview(t *testing.T) {
	backend := &testMailRecordsBackend{testMailReadBackend: newTestMailReadBackend()}
	mail := newTestSidecarMail(t, backend)
	preview := func() int64 {
		callback := newTestEvsCallback[*SidecarMailRecords]()
		mail.FixMailRecords(true, callback)
		result, err := callback.await(t)
		if err != nil || !result.CanApply || result.Version <= 0 {
			t.Fatal("missing preview", err)
		}
		return result.Version
	}
	first, second := preview(), preview()
	for _, step := range []struct {
		version int64
		valid   bool
	}{{0, false}, {-1, false}, {first, false}, {second, true}, {second, false}} {
		callback := newTestEvsCallback[*SidecarMailRecords]()
		mail.ApplyReviewedMailRecords(step.version, callback)
		result, err := callback.await(t)
		if err != nil || result.Ok != step.valid {
			t.Fatal("reviewed version", step.version, err)
		}
	}
	if !slices.Equal(backend.actions, []string{"preview", "preview", "apply"}) {
		t.Fatalf("unreviewed call %v", backend.actions)
	}
}

// Keep the two actions distinguishable in the app without using a network account.
func (self *testMailRecordsBackend) networkMail(ctx context.Context, enable bool) (string, error) {
	if enable {
		self.actions = append(self.actions, "enable")
		return "on", nil
	}
	self.actions = append(self.actions, "status")
	return "off", nil
}

func TestMailRecordsNetworkMailIsSeparateFromReceiving(t *testing.T) {
	if sidecarNetworkMailState(false, false) != "unknown" || sidecarNetworkMailState(false, true) != "off" ||
		sidecarNetworkMailState(true, false) != "on" {
		t.Fatal("unknown network state became an enable action")
	}
	backend := &testMailRecordsBackend{testMailReadBackend: newTestMailReadBackend()}
	mail := newTestSidecarMail(t, backend)
	status := newTestEvsCallback[*SidecarResult]()
	mail.GetNetworkMailState(status)
	if result, err := status.await(t); err != nil || !result.Ok || result.Value != "off" || !slices.Equal(backend.actions, []string{"status"}) {
		t.Fatal("status changed mail", err)
	}
	enable := newTestEvsCallback[*SidecarResult]()
	mail.EnableNetworkMail(enable)
	if result, err := enable.await(t); err != nil || !result.Ok || result.Value != "on" || !slices.Equal(backend.actions, []string{"status", "enable"}) {
		t.Fatal("enable did not take the explicit route", err)
	}
}
