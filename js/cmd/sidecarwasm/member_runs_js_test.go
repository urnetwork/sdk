//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Keep the local authority synthetic. Exercise the same page dispatcher,
// identity checks and one-use view snapshots as the member Worker.
type pageRunFixture struct {
	app          *pageViews
	identity     pageRunIdentity
	active       bool
	readonly     bool
	offer, card  map[string]any
	writes       []string
	fail, retire string
}

// An unchanging instant makes both freshness boundaries exact.
type pageRunTestClock struct{ sidecar.RealClock }

// The clock belongs only to the synthetic member.
func (self pageRunTestClock) Now() time.Time { return time.UnixMilli(10000000) }

// One current signed-in member and an exact personal disclosure.
func newPageRunFixture(t *testing.T) *pageRunFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	clock := pageRunTestClock{}
	fixture := &pageRunFixture{
		identity: pageRunIdentity{network: sidecar.Id{1}, member: sidecar.Id{2}, device: sidecar.Id{3}, generation: 4},
		active:   true,
		offer: map[string]any{
			"id": strings.Repeat("b", 64), "binary": "fixture", "model": "test", "harness": "local", "device": "host",
			"session": "session", "project": "project", "permission": "read", "effort": "normal", "when_busy": "queue",
			"updated_ms": clock.Now().UnixMilli(), "name": "withheld", "path": "withheld",
			"disclosure": map[string]any{"id": "harness:fixture", "version": 7, "revision": 4, "locale": "en", "text": "Full notice"},
		},
		card: map[string]any{
			"id": "run", "state": "waiting", "stoppable": true, "steer": "immediate", "device": "host", "session": "session",
			"harness": "local", "future": "withheld",
			"prompt": map[string]any{"id": "question", "text": "Personal question", "device": "host", "personal": true,
				"local": true, "relayed": true, "deadline_ms": clock.Now().UnixMilli() + 1},
		},
	}
	fixture.app = &pageViews{
		member: func(write bool) (sidecar.Id, error) {
			if !write || fixture.readonly {
				return sidecar.Id{}, errPageView
			}
			return fixture.identity.member, nil
		},
		runs: &pageAttachedRuns{
			ctx: ctx, cancel: cancel, clock: clock, offerStale: sidecar.DefaultAttachedHarnessSettings().OfferStale, local: fixture.local,
			current: func() (pageRunIdentity, bool) { return fixture.identity, fixture.active },
		},
	}
	t.Cleanup(fixture.app.Close)
	return fixture
}

// Retire the local identity or lose the reply at the specified boundary.
func (self *pageRunFixture) local(ctx context.Context, method string, input json.RawMessage) (json.RawMessage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if method == self.retire {
		self.identity.generation++
	}
	var result any = true
	switch method {
	case "runs.offers":
		result = []any{self.offer}
	case "runs.list":
		result = []any{self.card}
	default:
		self.writes = append(self.writes, method+" "+string(input))
		if method == "runs.start" {
			result = map[string]any{"run": "run", "future": "withheld"}
		}
	}
	if method == self.fail {
		return nil, errors.New("withheld")
	}
	return json.Marshal(result)
}

// Read the outer wire reply. Backend details never belong to the page.
func (self *pageRunFixture) send(t *testing.T, fields string, want bool) string {
	t.Helper()
	request := fmt.Sprintf(`{"id":"fixture",%s}`, fields)
	raw := self.app.HandleJson(t.Context(), []byte(request))
	var reply pageViewReply
	if json.Unmarshal(raw, &reply) != nil || reply.Ok != want || strings.Contains(string(raw), "withheld") ||
		(!want && reply.View != nil) || (want && reply.Id != "fixture") {
		t.Fatalf("fields %s returned %s, wanted success %t", fields, raw, want)
	}
	return string(raw)
}

// Freeze one exact view before the person's next local decision.
func (self *pageRunFixture) read(t *testing.T, operation string) string {
	t.Helper()
	raw := self.send(t, `"op":"app_runs_`+operation+`"`, true)
	var result struct {
		View struct {
			Id string `json:"view_id"`
		} `json:"view"`
	}
	if json.Unmarshal([]byte(raw), &result) != nil || len(result.View.Id) != 32 {
		t.Fatalf("missing review %s", raw)
	}
	return `"confirmed":true,"view_id":"` + result.View.Id + `",`
}

// No personal origin, agent identity or authority travels from the frame.
func TestPageMemberViewsAttachedOperations(t *testing.T) {
	offer := strings.Repeat("b", 64)
	for _, example := range []struct{ op, fields, write string }{
		{"offers", `"op":"app_runs_start","offer":"` + offer + `","text":"seed","when_busy":"queue","disclosure":"harness:fixture","version":"7"`,
			`runs.start {"disclosure":{"id":"harness:fixture","version":7},"offer":"` + offer + `","task":"seed","when_busy":"queue"}`},
		{"list", `"op":"app_runs_steer","run":"run","text":"update"`, `runs.steer {"run":"run","text":"update"}`},
		{"list", `"op":"app_runs_steer","run":"run","when_busy":"new_session"`, `runs.steer {"run":"run","when_busy":"new_session"}`},
		{"list", `"op":"app_runs_stop","run":"run"`, `runs.stop {"run":"run"}`},
		{"list", `"op":"app_runs_answer","run":"run","prompt":"question","decision":"deny"`, `runs.answer {"allow":false,"prompt":"question","run":"run"}`},
		{"list", `"op":"app_runs_answer","run":"run","prompt":"question","decision":"allow"`, `runs.answer {"allow":true,"prompt":"question","run":"run"}`},
	} {
		fixture := newPageRunFixture(t)
		if strings.Contains(example.fields, "new_session") {
			fixture.card["switch_to"] = "new_session"
			fixture.card["state"] = "queued"
		}
		action := fixture.read(t, example.op) + example.fields
		fixture.send(t, action, true)
		fixture.send(t, action, false)
		if len(fixture.writes) != 1 || fixture.writes[0] != example.write {
			t.Fatalf("wrong writes %v, wanted %s", fixture.writes, example.write)
		}
	}
}

// The page shows what a run waits on that nobody here can end, in the card's own words (DESIGN-COMPUTE §34.5).
func TestPageMemberViewsAttachedWaits(t *testing.T) {
	fixture := newPageRunFixture(t)
	fixture.card["waits"] = "host, which is away"
	if raw := fixture.send(t, `"op":"app_runs_list"`, true); !strings.Contains(raw, `"waits":"host, which is away"`) {
		t.Fatalf("the page was not told what the run waits on: %s", raw)
	}
}

// A current list cannot be replaced by page-supplied authority or stale review data.
func TestPageMemberViewsAttachedReview(t *testing.T) {
	start := `"op":"app_runs_start","offer":"` + strings.Repeat("b", 64) + `","text":"seed","when_busy":"queue","disclosure":"harness:fixture","version":"7"`
	fixture := newPageRunFixture(t)
	valid := fixture.read(t, "offers") + start
	for _, key := range []string{"agent", "member", "network_id", "sender", "credential", "file", "approval", "method", "confirmed", "op"} {
		fixture.send(t, valid+`,"`+key+`":"extra"`, false)
	}
	fixture.send(t, start, false)
	fixture.send(t, strings.Replace(valid, `"confirmed":true,`, "", 1), false)
	for _, pair := range [][2]string{{`"7"`, `"8"`}, {"harness:fixture", "harness:changed"}, {"queue", "automatic"}, {"seed", " "}} {
		fixture.send(t, fixture.read(t, "offers")+strings.Replace(start, pair[0], pair[1], 1), false)
	}
	for _, key := range []string{"revision", "locale", "text"} {
		prior := fixture.read(t, "offers") + start
		notice := fixture.offer["disclosure"].(map[string]any)
		if key == "revision" {
			notice[key] = 5
		} else {
			notice[key] = "changed"
		}
		fixture.send(t, prior, false)
	}
	for _, change := range []map[string]any{{"updated_ms": fixture.app.runs.clock.Now().Add(-fixture.app.runs.offerStale).UnixMilli()}, {"updated_ms": 10000001}, {"closed": true, "updated_ms": 10000000}, {"disclosure": nil, "closed": false, "updated_ms": 10000000}} {
		for key, value := range change {
			fixture.offer[key] = value
		}
		fixture.send(t, fixture.read(t, "offers")+start, false)
	}
	if len(fixture.writes) != 0 {
		t.Fatal(fixture.writes)
	}
}

// A private prompt outside the original asking device is an indicator only.
func TestPageMemberViewsAttachedPrompt(t *testing.T) {
	answer := `"op":"app_runs_answer","run":"run","prompt":"question","decision":"allow"`
	for _, key := range []string{"personal", "local", "relayed", "deadline_ms", "finished", "changed", "replaced"} {
		fixture := newPageRunFixture(t)
		prior := fixture.read(t, "list") + answer
		prompt := fixture.card["prompt"].(map[string]any)
		switch key {
		case "deadline_ms":
			prompt[key] = 10000000
		case "finished":
			fixture.card["state"] = "finished"
		case "changed":
			prompt["text"] = "Replacement"
		case "replaced":
			prompt["id"] = "replacement"
		default:
			prompt[key] = false
		}
		fixture.send(t, prior, false)
		if key != "changed" && key != "replaced" {
			raw := fixture.send(t, `"op":"app_runs_list"`, true)
			if strings.Contains(raw, "question") {
				t.Fatalf("exposed prompt %s", raw)
			}
			fixture.send(t, fixture.read(t, "list")+answer, false)
		}
		if len(fixture.writes) != 0 {
			t.Fatalf("accepted %s: %v", key, fixture.writes)
		}
	}
}

// A changed owner, generation, local policy, cancellation or lost reply can
// never lead to an automatic second invocation.
func TestPageMemberViewsAttachedRetirement(t *testing.T) {
	const stop = `"op":"app_runs_stop","run":"run"`
	for _, reason := range []string{"member", "network", "device", "generation", "active", "readonly", "close", "policy", "during_read", "during_stop", "lost", "superseded"} {
		fixture := newPageRunFixture(t)
		action := fixture.read(t, "list") + stop
		want := 0
		switch reason {
		case "member":
			fixture.identity.member = sidecar.Id{8}
		case "network":
			fixture.identity.network = sidecar.Id{8}
		case "device":
			fixture.identity.device = sidecar.Id{8}
		case "generation":
			fixture.identity.generation++
		case "active":
			fixture.active = false
		case "readonly":
			fixture.readonly = true
		case "close":
			fixture.app.Close()
		case "policy":
			fixture.fail = "runs.list"
		case "during_read":
			fixture.retire = "runs.list"
		case "during_stop":
			fixture.retire = "runs.stop"
			want = 1
		case "lost":
			fixture.fail = "runs.stop"
			want = 1
		case "superseded":
			fixture.read(t, "list")
		}
		fixture.send(t, action, false)
		fixture.readonly = false
		fixture.active = true
		fixture.send(t, action, false)
		if len(fixture.writes) != want {
			t.Fatalf("unexpected %s writes %v", reason, fixture.writes)
		}
	}
}

// The page observes the injected limit, including expiry between review and use.
func TestPageMemberViewsAttachedOfferAge(t *testing.T) {
	fixture := newPageRunFixture(t)
	runs := fixture.app.runs
	runs.offerStale = 10 * time.Second
	start := `"op":"app_runs_start","offer":"` + strings.Repeat("b", 64) + `","text":"seed","when_busy":"queue","disclosure":"harness:fixture","version":"7"`
	fixture.offer["updated_ms"] = runs.clock.Now().Add(-runs.offerStale + time.Millisecond).UnixMilli()
	fixture.send(t, fixture.read(t, "offers")+start, true)
	fixture.offer["updated_ms"] = runs.clock.Now().Add(-runs.offerStale).UnixMilli()
	fixture.send(t, fixture.read(t, "offers")+start, false)
	if len(fixture.writes) != 1 {
		t.Fatal(fixture.writes)
	}
}

// A run, its prompt and the view of them are one in both spellings of their ids, and are sent on in the harness's own.
func TestPageRunIsOneInEitherSpelling(t *testing.T) {
	const dashed, digits = "0a9f1c22-3b4d-4e5f-8a6b-7c8d9e0f1a2b", "0a9f1c223b4d4e5f8a6b7c8d9e0f1a2b"
	row := json.RawMessage(`{"id":"` + digits + `","state":"waiting","stoppable":true,"prompt":{"id":"` + digits + `","text":"Allow once?",` +
		`"deadline_ms":10,"local":true,"personal":true,"relayed":true}}`)
	for _, spelling := range []string{digits, dashed, strings.ToUpper(dashed), strings.ToUpper(digits)} {
		if pageRunId(spelling) != digits {
			t.Fatalf("%s names %s", spelling, pageRunId(spelling))
		}
		_, input, err := pageRunMutation(map[string]string{"op": "app_runs_answer", "confirmed": "yes", "run": spelling, "prompt": spelling, "decision": "deny"}, row, 1, 0)
		if err != nil || string(input) != `{"allow":false,"prompt":"`+digits+`","run":"`+digits+`"}` {
			t.Fatalf("%s: %s, %v", spelling, input, err)
		}
	}
	fixture := newPageRunFixture(t)
	fixture.card["id"] = digits
	review := fixture.read(t, "list")
	view := strings.Split(review, `"view_id":"`)[1][:32]
	respelled := strings.ToUpper(view[:8] + "-" + view[8:12] + "-" + view[12:16] + "-" + view[16:20] + "-" + view[20:])
	stop := strings.Replace(review, view, respelled, 1) + `"op":"app_runs_stop","run":"` + dashed + `"`
	fixture.send(t, stop, true)
	fixture.send(t, stop, false)
	if want := `runs.stop {"run":"` + digits + `"}`; len(fixture.writes) != 1 || fixture.writes[0] != want {
		t.Fatalf("stopped once in the other spelling: %v", fixture.writes)
	}
	for _, other := range []string{"", "run", digits[1:], strings.Replace(dashed, "-", "", 1)} {
		if pageRunId(other) != other {
			t.Fatalf("%q was changed", other)
		}
	}
}
