//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func TestSidecarAttachedSourceReadsTheRuns(t *testing.T) {
	const runsJson = `[
		{"id":"one","device":"laptop","session":"editing","harness":"Codex","state":"queued","sent_ms":5,"acknowledged":true,"position":2,
			"reason":"waiting for the session to finish its turn","reason_id":"session_turn","model":"harness/codex/small","effort":"high",
			"task":"Read\nit\u202e","stoppable":true,"switch_to":"new_session"},
		{"id":"two","device":"laptop","session":"mail","harness":"Codex","state":"waiting","sent_ms":6,"steer":"immediate","tool":"bash",
			"prompt":{"id":"p","text":"Allow\u200c?\n\ttouch a","device":"laptop","personal":true,"local":true,"relayed":true,"deadline_ms":9}},
		{"id":"three","device":"laptop","session":"mail","harness":"Codex","state":"failed","sent_ms":7,"code":"model_refused","reason":"TEE only is on."},
		{"id":"four","device":"laptop","session":"mail","harness":"Codex","state":"paused","sent_ms":8,"stoppable":true,"extra":true}
	]`
	runs, err := sidecarAttachedRunsOf(runsJson)
	if err != nil || len(runs) != 4 {
		t.Fatal(len(runs), err)
	}
	// the core's own line is said by its id, in the app's words
	if run := runs[0]; run.state != SidecarAttachedQueued || run.reasonId != "session_turn" || run.reasonText != "" || run.position != 2 ||
		run.task != "Read\nit" || run.switchTo != SidecarAttachedNewSession || run.effort != "high" {
		t.Errorf("%+v", *run)
	}
	if run := runs[1]; run.state != SidecarAttachedWaiting || run.steer != SidecarAttachedSteerNow || run.tool != "bash" || run.prompt == nil ||
		run.prompt.text != "Allow\\u{200C}?\n\\u{0009}touch a" || run.prompt.deadlineMillis != 9 || !run.prompt.local || !run.prompt.personal || !run.prompt.relayed {
		t.Errorf("%+v", *run)
	}
	if run := runs[2]; run.state != SidecarAttachedFailed || run.code != "model_refused" || run.reasonText != "TEE only is on." {
		t.Errorf("%+v", *run)
	}
	if run := runs[3]; run.state != SidecarAttachedUnknown {
		t.Errorf("%+v", *run)
	}
	for _, refused := range []string{
		`[{}]`, `[null]`, `{}`,
		`[{"id":"one","device":"d","session":"s"},{"id":"one","device":"d","session":"s"}]`,
	} {
		if runs, err := sidecarAttachedRunsOf(refused); err == nil {
			t.Errorf("%s is %d runs", refused, len(runs))
		}
	}
}

func TestSidecarAttachedSourceSends(t *testing.T) {
	const offersJson = `[{"id":"id","model":"small","name":"harness/codex/small","binary":"codex","harness":"Codex","device":"laptop","session":"editing",
		"project":"site","permission":"ask","path":"app-server","effort":"high","when_busy":"auto","busy":true,"closed":false,"updated_ms":4,"device_id":"d",
		"disclosure":{"id":"harness:codex","version":2,"locale":"en","revision":1,"text":"Read these terms.","acknowledged":false}}]`
	daemon := newTestModelsDaemon(map[string][]any{
		"runs.offers": {json.RawMessage(offersJson)}, "runs.start": {map[string]string{"run": "run"}, map[string][]string{"matches": {"id"}}},
		"runs.steer": {true}, "runs.stop": {true}, "runs.answer": {true},
	})
	source := newSidecarAttachedSource(&Sidecar{ctx: t.Context(), remote: daemon})
	offers, err := source.offers(t.Context())
	if err != nil || len(offers) != 1 {
		t.Fatal(len(offers), err)
	}
	offer := offers[0]
	if !offer.isWhole() || !offer.busy || offer.deviceId != "d" || offer.model != "harness/codex/small" || offer.modelName != "small" ||
		*offer.notice != (sidecarAttachedNotice{id: "harness:codex", version: 2, revision: 1, locale: "en", text: "Read these terms."}) {
		t.Fatalf("%+v %+v", *offer, *offer.notice)
	}
	start := &sidecarAttachedStart{offerId: offer.id, task: "Send \"quoted\"\ntext", whenBusy: SidecarAttachedQueue, understood: offer.notice}
	if runId, err := source.start(t.Context(), start); err != nil || runId != "run" {
		t.Fatal(runId, err)
	}
	// the one offer was not taken, and another is not
	start.understood = nil
	if runId, err := source.start(t.Context(), start); runId != "" || !errors.Is(err, errSidecarAttachedChanged) {
		t.Fatal(runId, err)
	}
	runId, promptId := testAttachedId('1'), testAttachedId('a')
	if err := errors.Join(source.answer(t.Context(), runId, promptId, false), source.steer(t.Context(), runId, "wait"),
		source.switchTo(t.Context(), runId, SidecarAttachedQueue), source.stop(t.Context(), runId)); err != nil {
		t.Fatal(err)
	}
	for method, requests := range map[string][]string{
		"runs.start": {
			`{"offer":"id","task":"Send \"quoted\"\ntext","when_busy":"queue","disclosure":{"id":"harness:codex","version":2}}`,
			`{"offer":"id","task":"Send \"quoted\"\ntext","when_busy":"queue"}`,
		},
		"runs.answer": {`{"run":"` + runId + `","prompt":"` + promptId + `","allow":false}`},
		"runs.steer":  {`{"run":"` + runId + `","text":"wait"}`, `{"run":"` + runId + `","when_busy":"queue"}`},
		"runs.stop":   {`{"run":"` + runId + `"}`},
	} {
		calls := daemon.taken(method)
		if len(calls) != len(requests) {
			t.Fatalf("%s was called %d times", method, len(calls))
		}
		for i, call := range calls {
			params := &sidecarControlRunsParams{}
			if err := json.Unmarshal(call.params, params); err != nil || string(params.Request) != requests[i] || !call.confirmed {
				t.Errorf("%s was sent %s, %t", method, call.params, call.confirmed)
			}
		}
	}
}

func TestSidecarAttachedSourceSaysWhyAWriteWasNotTaken(t *testing.T) {
	refused := &sidecar.ComputeModelRefusedError{Rule: sidecar.ComputeModelRuleTeeOnly, Reason: "TEE only is on"}
	for name, test := range map[string]struct {
		err     error
		isLocal bool
		reason  string
		code    string
	}{
		"stale":     {errors.New("stale"), true, SidecarAttachedFailedChanged, ""},
		"daemon's":  {&sidecarControlError{Code: -32000, Message: "disclosure_required"}, false, SidecarAttachedFailedChanged, ""},
		"withdrawn": {errors.New("withdrawal_pending"), true, SidecarAttachedFailedUnsure, ""},
		"policy":    {refused, true, SidecarAttachedFailedOther, "tee_only"},
		"timeout":   {&sidecarControlError{Code: sidecarControlCodeTimeout, Message: "timeout"}, false, SidecarAttachedFailedUnsure, ""},
		"not sent":  {errSidecarRemoteNotSent, false, SidecarAttachedFailedOffline, ""},
		"cut off":   {errSidecarRemoteOffline, false, SidecarAttachedFailedUnsure, ""},
		"other":     {errors.New("no"), true, SidecarAttachedFailedOther, ""},
	} {
		if reason, code := sidecarAttachedFailure(sidecarAttachedWriteError(test.err, test.isLocal)); reason != test.reason || code != test.code {
			t.Errorf("%s is %q %q", name, reason, code)
		}
	}
}

// Whatever is left of an offer once one of its facts is missing is not one to send to.
func TestSidecarAttachedOffers(t *testing.T) {
	now := time.Now()
	for name, change := range map[string]func(offer *sidecarAttachedOffer){
		"no permission":        func(offer *sidecarAttachedOffer) { offer.permission = "" },
		"no disclosure":        func(offer *sidecarAttachedOffer) { offer.notice = nil },
		"another's disclosure": func(offer *sidecarAttachedOffer) { offer.notice.id = "harness:other" },
		"an empty disclosure":  func(offer *sidecarAttachedOffer) { offer.notice.text = "\n" },
		"an unknown setting":   func(offer *sidecarAttachedOffer) { offer.whenBusy = "sometimes" },
	} {
		offer := testAttachedOffer("id", "laptop", "high")
		change(offer)
		if offer.isWhole() {
			t.Errorf("%s is an offer", name)
		}
	}
	session := sidecarAttachedSessionsOf([]*sidecarAttachedOffer{
		testAttachedOffer("low", "laptop", "low"), testAttachedOffer("high", "laptop", "High"),
	})[0]
	for effort, id := range map[string]string{"": "high", "max": "high", "min": "low", "HIGH": "high", "low": "low"} {
		if offer := session.at(effort); offer == nil || offer.id != id {
			t.Errorf("effort %q is %v", effort, offer)
		}
	}
	if session.at("medium") != nil {
		t.Error("an effort that no offer has")
	}
	if cut, isCut := sidecarAttachedCut(strings.Repeat("é", 10), 5); cut != "éé" || !isCut {
		t.Error(cut, isCut)
	}
	if run := testAttachedRun('1', SidecarAttachedQueued, now); run.changesAtMillis(now.UnixMilli()) != 0 {
		t.Error("a run that its device has does not become away")
	}
}
