//go:build !ios_extension && !js && !ios && !android

// Exercise native calls with one genuinely independent approval for a replaced key.
package sdk

import (
	"context"
	"encoding/json"
	"reflect"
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
func (self *testMailRecordsBackend) networkMail(ctx context.Context) (*sidecarNetworkMail, error) {
	self.actions = append(self.actions, "status")
	return &sidecarNetworkMail{state: "off"}, nil
}

func (self *testMailRecordsBackend) enableNetworkMail(ctx context.Context, over string) error {
	self.actions = append(self.actions, "enable"+over)
	return nil
}

// The app's choice of its device as the receiver reaches its own call.
func (self *testMailRecordsBackend) receiveMailHere(ctx context.Context) error {
	self.actions = append(self.actions, "receive here")
	return nil
}

// Changing the network mail service must leave the local receiver setting alone.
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
	here := newTestEvsCallback[*SidecarResult]()
	mail.ReceiveNetworkMailHere(here)
	if result, err := here.await(t); err != nil || !result.Ok || result.Value != "on" || backend.actions[len(backend.actions)-1] != "receive here" {
		t.Fatal("the receiver's choice did not take the explicit route", err)
	}
}

// A personal owner uses the network sign-in on the current network, never a Team or client credential.
func TestMailRecordsPersonalDomainConsent(t *testing.T) {
	domain := `{"domain":"personal.example","groups":["delegate"]}`
	network := credentialTestNetworkId
	user := credentialTestUserId
	for _, trial := range []struct {
		name      string
		networkId string
		member    string
		expected  string
		personal  bool
		allowed   bool
	}{
		{"personal", network, "", user, true, true},
		{"personal-as-team", network, "", user, false, false},
		{"wrong-network", NewId().String(), "", user, true, false},
		{"wrong-user", network, "", NewId().String(), true, false},
		{"team-as-personal", network, teamTestMemberId, user, true, false},
		{"malformed-team", network, "bad", user, true, false},
		{"missing-user", network, "", "", true, false},
	} {
		t.Run(trial.name, func(t *testing.T) {
			server := newTeamTestServer()
			jwt := teamTestNetworkJwt(t, trial.networkId, trial.member)
			team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{network: teamTestConnectId(t, network), networkKnown: true}, jwt)
			server.set("POST /network/dns/connect", 200, `{"domain":"personal.example","records":[{"owner":"ur._domainkey.personal.example.","type":"NS","want":"ns1.root.example."}]}`)
			call := team.ChangePersonalMailDomain
			if !trial.personal {
				call = team.ChangeMailDomain
			}
			result, err := call(trial.expected, domain)
			var answer sidecarTeamMailChange
			if err != nil || json.Unmarshal([]byte(result), &answer) != nil || answer.Ok != trial.allowed {
				t.Fatal("incorrect personal authorization", err)
			}
			seen := server.seen()
			if trial.allowed {
				if len(seen) != 1 || seen[0].byJwt != jwt || len(answer.Records) != 1 {
					t.Fatal("missing personal response or wrong transport")
				}
			} else if len(seen) != 0 || len(answer.Records) != 0 {
				t.Fatal("an ineligible identity reached mail setup")
			}
		})
	}
}

// A browser receives only the exact groups and one signature. Copy-only
// hosts can still be named but cannot smuggle an extra consent action.
func TestMailRecordsSynchronousProviderConsent(t *testing.T) {
	server := newTeamTestServer()
	jwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	team, _, _ := newTestTeamWithApi(t, server, &testTeamCore{network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true}, jwt)
	request := `{"domain":"team.example","groups":["mx","delegate"]}`
	link := "https://consent.example/v2/domainTemplates/providers/bringyour.com/services/mail/apply?domain=team.example&groupId=delegate%2Cmx&sig=signed"
	copyRow := `[{"owner":"team.example.","type":"MX","state":"missing","want":"10 mx.root.example."}]`
	for _, entry := range []struct {
		link, records string
		allowed       bool
	}{
		{link, "[]", true},
		{"", copyRow, true},
		{link, copyRow, false},
		{link + "&sig=again", "[]", false},
		{link + "&%67roupId=managed", "[]", false},
		{link + "&domain=other.example", "[]", false},
		{"", "[]", false},
	} {
		server.set("POST /network/dns/connect", 200, `{"domain":"team.example","provider":"Example DNS","apply_url":"`+entry.link+`","records":`+entry.records+`}`)
		text, err := team.ChangeMailDomain(teamTestMemberId, request)
		var answer sidecarTeamMailChange
		if err != nil || json.Unmarshal([]byte(text), &answer) != nil || answer.Ok != entry.allowed {
			t.Fatal("unexpected consent decision", err)
		}
		if answer.Ok && (answer.Provider != "Example DNS" || answer.ApplyUrl != entry.link) {
			t.Fatal("provider or authorized URL changed")
		}
		if !answer.Ok && (answer.Provider != "" || answer.ApplyUrl != "" || len(answer.Records) != 0) {
			t.Fatal("refusal retained provider data")
		}
	}
}

// Over ur daemon, what another device left comes with the network's status, and turning mail on names it only where the
// person said to start again. A daemon that says nothing of it left nothing.
func TestMailRecordsUnfinishedOverTheDaemon(t *testing.T) {
	status, asked := "", []string{}
	backend := &sidecarMailRemoteBackend{remote: &testMailDraftDaemon{answer: func(method string, params any, reply any) error {
		encoded, err := json.Marshal(params)
		if err != nil {
			return err
		}
		asked = append(asked, method+string(encoded))
		if method == "mail.status" {
			return json.Unmarshal([]byte(status), reply)
		}
		return json.Unmarshal([]byte(`{"enabled_time_ms":1710000000000}`), reply)
	}}}
	for _, each := range []struct {
		status string
		want   *sidecarDeskMailUnfinished
	}{
		{status: `{"enabled":false,"network_known":true}`},
		{status: `{"enabled":false,"network_known":true,"unfinished":{"repo_id":"r1","device":"a phone","may_replace":true}}`,
			want: &sidecarDeskMailUnfinished{id: "r1", device: "a phone", mayReplace: true}},
		{status: `{"enabled":false,"network_known":true,"unfinished":{"repo_id":"r1"}}`, want: &sidecarDeskMailUnfinished{id: "r1"}},
		{status: `{"enabled":false,"network_known":true,"unfinished":{}}`},
	} {
		status = each.status
		mail, err := backend.networkMail(t.Context())
		if err != nil || mail.state != SidecarNetworkMailOff || !reflect.DeepEqual(mail.unfinished, each.want) {
			t.Errorf("%s: %+v, left %+v, %v", each.status, mail, mail.unfinished, err)
		}
	}
	asked = nil
	for _, over := range []string{"", "r1"} {
		if err := backend.enableNetworkMail(t.Context(), over); err != nil {
			t.Fatal(err)
		}
	}
	if err := backend.receiveMailHere(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []string{
		`mail.enable{"network":"a-network"}`, `mail.enable{"network":"a-network","over":"r1"}`, `mail.enable{"network":"a-network","receive_here":true}`,
	}) {
		t.Errorf("it asked %q", asked)
	}
}
