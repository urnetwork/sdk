//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// What Sends answers, as an app reads it.
type testMailSendsAnswer struct {
	Ok         bool
	Code       string
	NextCursor string `json:"next_cursor"`
	More       bool
	Untold     bool
	Sends      []struct {
		SendId  *sidecar.Id `json:"send_id"`
		State   string
		Message *sidecar.MailInboxMessage
		Domains []*SidecarSendDomain
	}
}

func testMailSendsOf(t *testing.T, inbox *SidecarMailInbox, request string) *testMailSendsAnswer {
	t.Helper()
	text, err := inbox.Sends(request)
	answer := &testMailSendsAnswer{}
	if err != nil || json.Unmarshal([]byte(text), answer) != nil {
		t.Fatalf("the sends of %s: %s, %v", request, text, err)
	}
	return answer
}

// The inbox's Sends answers each send with where it stands, its copy and each recipient domain's outcome with the copy
// GetSendResult gives it, and a send with no outcome names none; a request out of shape reaches no backend. A daemon's
// app sends the same words to mail.sends, unconfirmed, and reads the same answer from its numbers; a daemon from before
// the method reads MAIL_UNAVAILABLE.
func TestMailInboxSends(t *testing.T) {
	sendId, updateTime := sidecar.NewId(), time.UnixMilli(1_700_000_000_000)
	copyOf := testMailInboxMessage(1)
	copyOf.SendId = &sendId
	backend := newTestMailReadBackend()
	backend.sends = &sidecar.MailSendPage{
		NextCursor: "1794312000010." + sidecar.Id{0x4d, 1}.String(), Untold: true,
		Sends: []*sidecar.MailSendEntry{
			{SendId: &sendId, State: sidecar.MailSendStateAttention, TimeMillis: copyOf.TimeMillis, Message: copyOf, Domains: []*sidecar.SmtpDomainOutcome{
				{Domain: "large.example", Mode: sidecar.SmtpModeData, Outcome: sidecar.SmtpOutcomeTooLarge, ByteCount: 3_000_000, CapByteCount: 1_000_000, UpdateTime: updateTime},
				{Domain: "sent.example", Mode: sidecar.SmtpModeBdat, Outcome: sidecar.SmtpOutcomeSent, TlsLevel: sidecar.SmtpTlsLevelDane, UpdateTime: updateTime},
			}},
			{Message: testMailInboxMessage(2), Domains: []*sidecar.SmtpDomainOutcome{}},
		},
	}
	inbox := newTestSidecarMail(t, backend).Inbox()
	check := func(answer *testMailSendsAnswer) {
		t.Helper()
		if !answer.Ok || !answer.Untold || answer.More || answer.NextCursor != backend.sends.NextCursor || len(answer.Sends) != 2 {
			t.Fatalf("the sends answered %+v", answer)
		}
		first, second := answer.Sends[0], answer.Sends[1]
		if first.SendId == nil || *first.SendId != sendId || first.State != "needs_attention" || first.Message.Id != copyOf.Id ||
			first.Message.SendId == nil || *first.Message.SendId != sendId || len(first.Domains) != 2 {
			t.Fatalf("the first send %+v", first)
		}
		if domain := first.Domains[0]; domain.Outcome != SidecarSendOutcomeTooLarge || domain.CapByteCount != 1_000_000 || !strings.Contains(domain.Copy, "large.example") {
			t.Errorf("the message past its cap reads %+v", domain)
		}
		if domain := first.Domains[1]; domain.Outcome != SidecarSendOutcomeSent || domain.TlsLevel != 1 || domain.UpdateMillis != updateTime.UnixMilli() {
			t.Errorf("the delivered domain reads %+v", domain)
		}
		if second.SendId != nil || second.State != "" || second.Domains == nil || len(second.Domains) != 0 {
			t.Errorf("the send with no outcome %+v", second)
		}
	}
	check(testMailSendsOf(t, inbox, `{"cursor":"1794312000010.`+sidecar.Id{0x4d, 1}.String()+`","limit":9}`))
	if asked := *backend.sendAsks[0]; asked.Open || asked.Limit != 9 || asked.Cursor == "" {
		t.Errorf("the backend was asked %+v", asked)
	}
	for _, bad := range []string{`{"limit":-1}`, `{"cursor":"first"}`, `{"open":true,"cursor":"1794312000010.` + sidecar.Id{0x4d, 1}.String() + `"}`} {
		if refused := testMailSendsOf(t, inbox, bad); refused.Ok || refused.Code != sidecarMailCodeInvalid {
			t.Errorf("%s answered %+v", bad, refused)
		}
	}
	if _, err := inbox.Sends(`{"folder":"sent"}`); err == nil {
		t.Error("sends naming a value it does not hold answered")
	}
	if len(backend.sendAsks) != 1 {
		t.Errorf("a refused request reached the backend: %d", len(backend.sendAsks))
	}

	predates := atomic.Bool{}
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodMailSends || predates.Load() {
			return nil, nil, false
		}
		return map[string]any{
			"next_cursor": backend.sends.NextCursor, "untold": true, "unreadable": 0,
			"sends": []any{
				map[string]any{"send_id": sendId, "state": "needs_attention", "time_millis": copyOf.TimeMillis, "message": copyOf, "domains": []any{
					map[string]any{"domain": "large.example", "mode": 2, "byte_count": 3_000_000, "cap_byte_count": 1_000_000, "outcome": 4, "update_time_ms": updateTime.UnixMilli()},
					map[string]any{"domain": "sent.example", "mode": 1, "outcome": 1, "tls_level": 1, "update_time_ms": updateTime.UnixMilli()},
				}},
				map[string]any{"time_millis": 5, "message": testMailInboxMessage(2), "domains": []any{}},
			},
		}, nil, true
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	check(testMailSendsOf(t, remote.GetMail().Inbox(), `{"limit":20}`))
	asked := 0
	for _, request := range daemon.seen() {
		if request.Method != sidecarControlMethodMailSends {
			continue
		}
		asked += 1
		params := map[string]any{}
		if err := json.Unmarshal(request.Params, &params); err != nil {
			t.Fatal(err)
		}
		delete(params, "network")
		if request.UrConfirmed || len(params) != 1 || params["limit"] != float64(20) {
			t.Errorf("the daemon was asked %s, confirmed %t", request.Params, request.UrConfirmed)
		}
	}
	if asked != 1 {
		t.Errorf("the daemon was asked %d times", asked)
	}
	predates.Store(true)
	if refused := testMailSendsOf(t, remote.GetMail().Inbox(), `{"open":true}`); refused.Ok || refused.Code != sidecarMailCodeUnavailable {
		t.Errorf("a daemon from before the method answered %+v", refused)
	}
}
