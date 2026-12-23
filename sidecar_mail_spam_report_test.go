//go:build !ios_extension && !js && !ios && !android

// Inbox().ReportSpam and its settings (sidecar_mail_spam_report.go) on a test backend and on the remote one against a
// test daemon: the states, the notice and a pending approval as the app reads them, each core refusal by its code, an
// id or a request out of shape refused before any backend, and the daemon's Confirm methods sent confirmed with only
// what they name. Every name is synthetic.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A read backend that reports spam, as a test sets it: what it answers, and what it was asked. Used from one goroutine.
type testMailSpamReportBackend struct {
	*testMailReadBackend
	result     *sidecar.MailSpamReportResult
	preference *sidecar.MailSpamReportPreference
	err        error
	refs       []sidecar.MailMessageRef
	notices    []bool
	updates    []*sidecar.MailSpamReportPreferenceUpdate
}

func (self *testMailSpamReportBackend) reportSpam(ctx context.Context, ref sidecar.MailMessageRef, noticeSeen bool) (*sidecar.MailSpamReportResult, error) {
	self.refs, self.notices = append(self.refs, ref), append(self.notices, noticeSeen)
	return self.result, self.err
}

func (self *testMailSpamReportBackend) spamReportPreference(ctx context.Context) (*sidecar.MailSpamReportPreference, error) {
	return self.preference, self.err
}

func (self *testMailSpamReportBackend) setSpamReportPreference(ctx context.Context, update *sidecar.MailSpamReportPreferenceUpdate) error {
	self.updates = append(self.updates, update)
	return self.err
}

var (
	_ sidecarMailSpamReportBackend = (*testMailSpamReportBackend)(nil)
	_ sidecarMailSpamReportBackend = (*sidecarMailCoreBackend)(nil)
	_ sidecarMailSpamReportBackend = (*sidecarMailRemoteBackend)(nil)
)

// A call's answer, decoded.
func testMailSpamReportAnswerer(t *testing.T) func(answerJson string, err error) *sidecarMailInboxSpamReportAnswer {
	return func(answerJson string, err error) *sidecarMailInboxSpamReportAnswer {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		answer := &sidecarMailInboxSpamReportAnswer{}
		if err := json.Unmarshal([]byte(answerJson), answer); err != nil {
			t.Fatalf("%s: %v", answerJson, err)
		}
		return answer
	}
}

// The states, notice and approval reach the app as the core said them, and a refusal by its code; nothing out of shape
// reaches a backend.
func TestMailInboxReportSpamAnswersEachState(t *testing.T) {
	backend := &testMailSpamReportBackend{testMailReadBackend: newTestMailReadBackend()}
	inbox := newTestSidecarMail(t, backend).Inbox()
	message := testMailInboxMessage(1)
	answer := testMailSpamReportAnswerer(t)

	backend.result = &sidecar.MailSpamReportResult{Network: "notice", Provider: "off", Notice: sidecar.MailSpamReportNotice}
	if first := answer(inbox.ReportSpam(message.Id, false)); !first.Ok || first.Report == nil || first.Report.Network != "notice" ||
		first.Report.Provider != "off" || first.Report.Notice != sidecar.MailSpamReportNotice {
		t.Fatalf("before the notice %+v", first)
	}
	approvalId := sidecar.Id{0xa7}
	backend.result = &sidecar.MailSpamReportResult{Network: "not_carried", Provider: "pending", ApprovalId: &approvalId}
	if pending := answer(inbox.ReportSpam(message.Id, true)); !pending.Ok || pending.Report.Provider != "pending" ||
		pending.Report.ApprovalId == nil || *pending.Report.ApprovalId != approvalId {
		t.Fatalf("pending %+v", pending)
	}
	if len(backend.refs) != 2 || backend.refs[1].String() != message.Id || !slices.Equal(backend.notices, []bool{false, true}) {
		t.Fatalf("the backend was asked %v, %v", backend.refs, backend.notices)
	}
	backend.preference = &sidecar.MailSpamReportPreference{ToNetwork: true, Notice: sidecar.MailSpamReportNotice}
	if settings := answer(inbox.SpamReportSettings()); !settings.Ok || settings.Settings == nil || *settings.Settings != *backend.preference {
		t.Fatalf("the settings %+v", settings)
	}
	if set := answer(inbox.SetSpamReportSettings(`{"to_network":false,"notice_seen":true}`)); !set.Ok || len(backend.updates) != 1 ||
		backend.updates[0].ToNetwork == nil || *backend.updates[0].ToNetwork || backend.updates[0].ToProvider != nil || !backend.updates[0].NoticeSeen {
		t.Fatalf("the change %+v, %+v", set, backend.updates)
	}

	for err, code := range map[error]string{
		sidecar.ErrMailSpamReportScope:  "MAIL_REPORT_SCOPE",
		sidecar.ErrMailSpamReportPaired: "MAIL_REPORT_PAIRED",
		sidecar.ErrMailViewEntryAbsent:  sidecarMailCodeInvalid,
		sidecar.ErrMailUnbound:          sidecarMailCodeUnavailable,
	} {
		backend.err = errors.Join(err, errors.New("detail"))
		if refused := answer(inbox.ReportSpam(message.Id, true)); refused.Ok || refused.Code != code || refused.Report != nil {
			t.Errorf("%v: %+v", err, refused)
		}
	}
	asked := len(backend.refs)
	if invalid := answer(inbox.ReportSpam("not a message", true)); invalid.Ok || invalid.Code != sidecarMailCodeInvalid {
		t.Errorf("an id out of shape: %+v", invalid)
	}
	for _, request := range []string{``, `{"to_network":"no"}`, `{"network":false}`} {
		if _, err := inbox.SetSpamReportSettings(request); !errors.Is(err, errSidecarMailBookRequest) {
			t.Errorf("%q: %v", request, err)
		}
	}
	if len(backend.refs) != asked || len(backend.updates) != 1 {
		t.Error("a request out of shape reached the backend")
	}
	plain := newTestSidecarMail(t, newTestMailReadBackend()).Inbox()
	if refused := answer(plain.ReportSpam(message.Id, true)); refused.Ok || refused.Code != sidecarMailCodeUnavailable {
		t.Errorf("a backend with no reports: %+v", refused)
	}
}

// The remote backend's method names and params are the daemon's own.
func TestMailInboxReportSpamWireMatchesDaemon(t *testing.T) {
	declarations := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "cli", "daemon_mail_spam_report.go"))
	for method, declaration := range map[string]string{
		sidecarControlMethodMailReportSpam:        "urMethodMailReportSpam",
		sidecarControlMethodMailReportSettings:    "urMethodMailReportSettings",
		sidecarControlMethodMailReportSettingsSet: "urMethodMailReportSettingsSet",
	} {
		if !strings.Contains(declarations[declaration], strconv.Quote(method)) {
			t.Errorf("daemon method %s does not match %q", declaration, method)
		}
	}
	for _, field := range []string{`json:"network,omitempty"`, `json:"id"`, `json:"notice_seen,omitempty"`} {
		if !strings.Contains(declarations["urMailReportSpamParams"], field) {
			t.Errorf("the daemon's report takes no %s", field)
		}
	}
	if !strings.Contains(declarations["urMailReportSettingsParams"], "sidecar.MailSpamReportPreferenceUpdate") {
		t.Error("the daemon's settings take another change")
	}
}

// On the remote backend each call is a Confirm method sent confirmed, naming the message or the switches alone, and the
// daemon's refusal text maps back to the local backend's code.
func TestMailInboxReportSpamRemoteCallsTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 2)
	daemon.statusExtra = map[string]any{"networks": testMailSettingsNetworks(daemon.networkId, sidecar.Id{2})}
	message := testMailInboxMessage(1)
	refused := testMailInboxMessage(2)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMailReportSpam:
			if strings.Contains(string(request.Params), refused.Id) {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrMailSpamReportScope.Error()}, true
			}
			return &sidecar.MailSpamReportResult{Network: "reported", Provider: "off"}, nil, true
		case sidecarControlMethodMailReportSettings:
			return &sidecar.MailSpamReportPreference{ToNetwork: true, NoticeSeen: true, Notice: sidecar.MailSpamReportNotice}, nil, true
		case sidecarControlMethodMailReportSettingsSet:
			return map[string]any{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	inbox := remote.GetMail().Inbox()
	answer := testMailSpamReportAnswerer(t)

	if reported := answer(inbox.ReportSpam(message.Id, true)); !reported.Ok || reported.Report.Network != "reported" || reported.Report.ApprovalId != nil {
		t.Fatalf("a report %+v", reported)
	}
	if scope := answer(inbox.ReportSpam(refused.Id, false)); scope.Ok || scope.Code != sidecarMailCodeReportScope {
		t.Fatalf("a refusal %+v", scope)
	}
	if settings := answer(inbox.SpamReportSettings()); !settings.Ok || !settings.Settings.ToNetwork || !settings.Settings.NoticeSeen {
		t.Fatalf("the settings %+v", settings)
	}
	if set := answer(inbox.SetSpamReportSettings(`{"to_provider":true}`)); !set.Ok {
		t.Fatalf("a change %+v", set)
	}
	wantKeys := map[string][][]string{
		sidecarControlMethodMailReportSpam:        {{"id", "notice_seen"}, {"id"}},
		sidecarControlMethodMailReportSettings:    {{}},
		sidecarControlMethodMailReportSettingsSet: {{"to_provider"}},
	}
	for _, request := range daemon.seen() {
		want, ok := wantKeys[request.Method]
		if !ok {
			continue
		}
		if !request.UrConfirmed || len(want) == 0 {
			t.Errorf("%s: confirmed %t, %d more expected", request.Method, request.UrConfirmed, len(want))
			continue
		}
		wantKeys[request.Method] = want[1:]
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		delete(params, "network")
		if keys := slices.Sorted(maps.Keys(params)); !slices.Equal(keys, want[0]) {
			t.Errorf("%s was sent %v, want %v", request.Method, keys, want[0])
		}
	}
	for method, want := range wantKeys {
		if len(want) != 0 {
			t.Errorf("%s was not called", method)
		}
	}
}
