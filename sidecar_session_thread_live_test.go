//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_live_test.go -- what a run's events make of a thread. The
// events are those of the core's fixtures (testdata/harness), as its json is.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A thread's live end, told the events as they come.
func foldSidecarThread(lines ...string) *sidecarThreadLive {
	live := newSidecarThreadLive(defaultSidecarThreadSettings())
	live.begin(&sidecarThreadStart{agentId: sidecarTestThreadAgentId, runId: sidecarTestThreadRunId})
	foldSidecarThreadOn(live, lines...)
	return live
}

func foldSidecarThreadOn(live *sidecarThreadLive, lines ...string) *sidecarThreadChanges {
	events := []*sidecarThreadEvent{}
	for _, line := range lines {
		if event := sidecarThreadEventOf([]byte(line)); event != nil {
			events = append(events, event)
		}
	}
	return live.apply(events)
}

func sidecarThreadLinesOf(live *sidecarThreadLive) []string {
	lines := []string{}
	for _, row := range live.view().rows {
		lines = append(lines, sidecarTestThreadLine(row, row.text.from(0)))
	}
	return lines
}

func sidecarThreadRowsOf(live *sidecarThreadLive, kind string) []*SidecarThreadRow {
	return slices.DeleteFunc(live.view().rows, func(row *SidecarThreadRow) bool { return row.Kind != kind })
}

// An app keeps the words of an approval by its row's key and version, and the
// person approves those words: no two approvals may share both, whatever run or
// start of the events they are of.
func TestSidecarThreadNoTwoWaitingRowsShareAKeyAndAVersion(t *testing.T) {
	live := newSidecarThreadLive(defaultSidecarThreadSettings())
	texts := map[string]string{}
	for i, runId := range []string{sidecarTestThreadRunId, sidecarTestThreadRunId, "another run"} {
		start := &sidecarThreadStart{agentId: sidecarTestThreadAgentId, runId: runId}
		start.standing = append(start.standing, sidecarThreadEventOf(fmt.Appendf(nil, `{"type":"approval_pending","approvalId":"p%d","kind":"send","text":"send %d"}`, i, i)))
		live.begin(start)
		waiting := foldSidecarThreadOn(live, fmt.Sprintf(`{"type":"approval_pending","approvalId":"q%d","kind":"send","text":"send more %d"}`, i, i)).facts.waiting
		if len(waiting) != 2 {
			t.Fatalf("%d wait in start %d", len(waiting), i)
		}
		for _, row := range waiting {
			held := fmt.Sprintf("%s at %d", row.Key, row.Version)
			if text, ok := texts[held]; ok || row.Version == 0 {
				t.Errorf("%s is of %q and of %q", held, text, row.Approval.Text)
			}
			texts[held] = row.Approval.Text
		}
	}
}

func TestSidecarThreadOneAnswerIsItsTextAndItsStatus(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"agent_start","agent":"a1"}`,
		`{"type":"message_start","message":{"role":"user","content":"Fix the flaky limiter test","personMessage":true}}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"Look at "}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":"I'll run "}}`,
		`{"type":"attestation","model":"chutes-qwen3.8-27b-medium","label":"AP"}`,
		`{"type":"usage","model":"chutes-qwen3.8-27b-medium","chargeNanoUsd":1200000,"runNanoUsd":40000000}`,
		// what message_end holds is what stays
		`{"type":"message_end","message":{"role":"assistant","model":"chutes-qwen3.8-27b-medium","content":[
			{"type":"thinking","thinking":"Look at the test"},{"type":"text","text":"I'll run the test first."}]}}`,
	)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{
		"user Fix the flaky limiter test",
		"thinking Look at the test",
		"answer I'll run the test first.",
		"status chutes-qwen3.8-27b-medium AP 1200000 40000000",
	})
	if rows := live.view().rows; !rows[0].Person || rows[0].Untrusted || rows[1].Writing || rows[2].Writing {
		t.Error("the person's message is not marked, or the answer is still being written")
	}
	if facts := foldSidecarThreadOn(live).facts; !facts.running || facts.runNanoUsd != 40000000 {
		t.Errorf("the run is %+v", *facts)
	}
}

// An answer names its files once it is written, for the person to open: a path in the agent's folder only where there is
// an agent. What the person wrote and what the model thought name none.
func TestSidecarThreadAnAnswerNamesItsFiles(t *testing.T) {
	const answer = "See `notes/one.md` and ur://network/repo/file.txt, then notes/one.md again."
	begun := []string{
		`{"type":"message_start","message":{"role":"user","content":"Read notes/two.md","personMessage":true}}`,
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"thinking_delta","contentIndex":0,"delta":"notes/three.md"}}`,
		fmt.Sprintf(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":1,"delta":%q}}`, answer),
	}
	for agentId, wanted := range map[string][]string{
		sidecarTestThreadAgentId: {"notes/one.md", "ur://network/repo/file.txt"},
		"":                       {"ur://network/repo/file.txt"},
	} {
		live := newSidecarThreadLive(defaultSidecarThreadSettings())
		live.begin(&sidecarThreadStart{agentId: agentId, runId: sidecarTestThreadRunId})
		for _, row := range foldSidecarThreadOn(live, begun...).rows {
			if row.Files != nil {
				t.Errorf("a text that isn't a finished answer names %q", row.Files.getAll())
			}
		}
		ended := foldSidecarThreadOn(live, fmt.Sprintf(`{"type":"message_end","message":{"role":"assistant","content":[
			{"type":"thinking","thinking":"notes/three.md"},{"type":"text","text":%q}]}}`, answer))
		named := [][]string{}
		for _, row := range ended.rows {
			if row.Files != nil {
				named = append(named, row.Files.getAll())
			}
		}
		if len(named) != 1 || !slices.Equal(named[0], wanted) {
			t.Errorf("for the agent %q the answer names %q, want %q", agentId, named, wanted)
		}
	}
}

// A teammate's text is told from the person's own by its name, without the lines that the core sets around it for the model.
// One that says of itself to be both, or that isn't fenced, stays another person's text.
func TestSidecarThreadATeammatesTextIsTheirs(t *testing.T) {
	fenced, err := json.Marshal(sidecar.HarnessUntrustedText("member device d", "Fix the build\nand the docs"))
	if err != nil {
		t.Fatal(err)
	}
	live := foldSidecarThread(
		fmt.Sprintf(`{"type":"message_start","message":{"role":"user","content":%s,"guestMessage":{"device":"d","name":"ana@example.com\u202e"}}}`, fenced),
		`{"type":"message_start","message":{"role":"user","content":"bare","personMessage":true,"guestMessage":{"device":"d"}}}`,
		fmt.Sprintf(`{"type":"message_start","message":{"role":"user","content":%s}}`, fenced),
	)
	rows := sidecarThreadRowsOf(live, SidecarThreadUser)
	if len(rows) != 3 {
		t.Fatalf("%d texts", len(rows))
	}
	for i, wanted := range []struct {
		text  string
		guest bool
		name  string
	}{{"Fix the build\nand the docs", true, "ana@example.com"}, {"bare", true, ""}, {sidecar.HarnessUntrustedText("member device d", "Fix the build\nand the docs"), false, ""}} {
		if row := rows[i]; row.text.from(0) != wanted.text || row.IsGuest != wanted.guest || row.GuestName != wanted.name || row.Person || !row.Untrusted {
			t.Errorf("text %d: %q, %+v", i, row.text.from(0), *row)
		}
	}
}

func TestSidecarThreadUsageAfterTheAnswerIsItsOwn(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"message_end","message":{"role":"assistant","model":"m","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"usage","model":"m","chargeNanoUsd":500,"runNanoUsd":900,"turnMeter":{"attempt":2,"mentorConsults":1,"mentorNanoUsd":7}}`,
		`{"type":"attestation","model":"m","label":"local"}`,
	)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{"answer done", "status m local 500 900"})
	if status := sidecarThreadRowsOf(live, SidecarThreadStatus)[0].Status; status.Attempt != 2 || status.MentorCount != 1 || status.MentorNanoUsd != 7 {
		t.Errorf("the meter is %+v", *status)
	}
}

func TestSidecarThreadToolsShowTheEndOfTheirOutputAndTheirDiff(t *testing.T) {
	output := strings.Builder{}
	for i := range 203 {
		fmt.Fprintf(&output, `line %d\n`, i)
	}
	live := foldSidecarThread(
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"go test ./limiter","timeout":60}}`,
		`{"type":"tool_execution_update","toolCallId":"c1","partialResult":{"content":[{"type":"text","text":"=== RUN"}]}}`,
		`{"type":"tool_execution_end","toolCallId":"c1","toolName":"bash","result":{"content":[{"type":"text","text":"`+output.String()+`"}]},"isError":true,"durationMs":2100}`,
		`{"type":"tool_execution_start","toolCallId":"c2","toolName":"edit","args":{"path":"limiter_test.go"}}`,
		`{"type":"tool_execution_end","toolCallId":"c2","toolName":"edit","result":{"content":[{"type":"text","text":"Replaced."}],
			"details":{"diff":"-41 time.Sleep(10)\n+41 clock.Advance(10)","firstChangedLine":41}},"isError":false,"durationMs":12}`,
	)
	rows := sidecarThreadRowsOf(live, SidecarThreadTool)
	if len(rows) != 2 {
		t.Fatalf("%d calls", len(rows))
	}
	bash, edit := rows[0], rows[1].Tool
	text := bash.text.from(0)
	if bash.Tool.Summary != "go test ./limiter" || bash.Tool.State != SidecarThreadToolFailed || bash.Tool.DurationMillis != 2100 ||
		bash.Tool.OmittedLineCount != 3 || !strings.HasPrefix(text, "line 3\n") || !strings.HasSuffix(text, "line 202") {
		t.Errorf("the command is %+v with %.20q", *bash.Tool, text)
	}
	if edit.Summary != "limiter_test.go" || edit.State != SidecarThreadToolDone || edit.Diff.AddedCount != 1 || edit.Diff.RemovedCount != 1 ||
		!edit.Diff.Lines.Get(0).Removed || !edit.Diff.Lines.Get(1).Added || edit.Diff.Lines.Get(1).Text != "+41 clock.Advance(10)" {
		t.Errorf("the edit is %+v", *edit)
	}
}

// The core's own command tool can write a whole file: the thread names what runs,
// and never the command.
func TestSidecarThreadOwnCommandsNameTheirHandlerAlone(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"ur","commandTool":"evs_write","args":{"command":"ur evs write file","stdin":"content"}}`,
		`{"type":"tool_execution_start","toolCallId":"c2","toolName":"ur","args":{"command":"unknown"}}`,
		`{"type":"tool_execution_start","toolCallId":"c3","toolName":"read","commandTool":"other","args":{"path":"file"}}`,
	)
	names := []string{}
	for _, row := range sidecarThreadRowsOf(live, SidecarThreadTool) {
		names = append(names, row.Tool.Name+" "+row.Tool.Summary)
	}
	checkSidecarTestLines(t, "the calls", names, []string{"evs_write ", "ur ", "read file"})
}

// T12: what a page says it is and when it was written are shown, and its link is
// one the app may open.
func TestSidecarThreadSearchShowsItsResults(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"tool_execution_start","toolCallId":"s1","toolName":"web_search","args":{"objective":"limiter flakes"}}`,
		`{"type":"tool_execution_end","toolCallId":"s1","toolName":"web_search","result":{"content":[{"type":"text","text":"3 results"}],"details":{
			"kind":"web_search","objective":"limiter flakes","queries":["go limiter flaky"],"results":[
			{"title":"Flaky tests","url":"https://example.com/a","site":"example.com","date":"2026-11-02","excerpt":"Use a fake\u202e clock"},
			{"title":"Script","url":"javascript:alert(1)","site":"example.com"},
			{"title":"User","url":"https://bank.example@evil.example/"}],
			"price_nano_usd":12000000,"disclosure":{"id":"search:parallel","version":3,"summary":"words from the event"}}},"isError":false}`,
	)
	search := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool.Search
	if search == nil || search.Objective != "limiter flakes" || search.Queries.Get(0) != "go limiter flaky" || search.NanoUsd != 12000000 ||
		search.DisclosureId != "search:parallel" || search.DisclosureVersion != 3 || search.Results.Len() != 3 {
		t.Fatalf("the search is %+v", search)
	}
	if first := search.Results.Get(0); *first != (SidecarThreadSearchResult{Title: "Flaky tests", Url: "https://example.com/a", Site: "example.com",
		Date: "2026-11-02", Excerpt: "Use a fake clock"}) {
		t.Errorf("the first result is %+v", *first)
	}
	if search.Results.Get(1).Url != "" || search.Results.Get(2).Url != "" {
		t.Error("a link that is not https to a host can be opened")
	}
	// a daemon from before the engines says who answered by the disclosure alone
	if search.EngineId != SidecarModelSearchEngineParallel || search.ProviderName != "Parallel" || search.PassedOver.Len() != 0 {
		t.Errorf("answered by %q, %q, after %d", search.EngineId, search.ProviderName, search.PassedOver.Len())
	}
}

// A search says which company answered and which it left first and why (decision 1498); a company or a reason of a newer
// daemon stands as it came.
func TestSidecarThreadSearchNamesItsEngines(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"tool_execution_start","toolCallId":"s1","toolName":"web_search","args":{"queries":["limiter flakes"]}}`,
		`{"type":"tool_execution_end","toolCallId":"s1","toolName":"web_search","result":{"content":[{"type":"text","text":"1 result"}],"details":{
			"kind":"web_search","queries":["limiter flakes"],"engine":"parallel","engine_name":"Parallel",
			"passed_over":[{"engine":"brave","reason":"payee"},{"engine":"other","reason":"later"},{"engine":"","reason":"price"}],
			"results":[{"title":"Flaky tests","url":"https://example.com/a","site":"example.com"}],
			"price_nano_usd":12000000}},"isError":false}`,
	)
	search := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool.Search
	if search == nil || search.EngineId != SidecarModelSearchEngineParallel || search.ProviderName != "Parallel" || search.PassedOver.Len() != 2 {
		t.Fatalf("the search is %+v", search)
	}
	if first := search.PassedOver.Get(0); *first != (SidecarThreadSearchPassed{EngineId: SidecarModelSearchEngineBrave, ProviderName: "Brave", ReasonId: SidecarThreadSearchPassedPayee}) {
		t.Errorf("the first left is %+v", *first)
	}
	if second := search.PassedOver.Get(1); second.EngineId != "other" || second.ReasonId != "later" {
		t.Errorf("the second left is %+v", *second)
	}
}

func TestSidecarThreadLinesOfARun(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"compaction_start","reason":"manual"}`,
		`{"type":"compaction_end","entry":"0000000a","result":{"tokensBefore":79000,"estimatedTokensAfter":12000},"aborted":false}`,
		`{"type":"auto_retry_start","attempt":1,"maxAttempts":3}`,
		`{"type":"auto_retry_start","attempt":2,"maxAttempts":3}`,
		`{"type":"agent_spawned","child":"c","name":"reviewer"}`,
		`{"type":"agent_exited","child":"c","name":"reviewer"}`,
		`{"type":"plan_cut","cut":{"step":"Update docs","why":"no time left"}}`,
		`{"type":"plan_limit","plan":"Pro","resetAtMs":1700000000000,"wait":true}`,
		`{"type":"provider_once","provider":"engy/deepseek-r2","model":"deepseek-r2"}`,
		`{"type":"provider_once","withheld":true}`,
		`{"type":"agent_settled","aborted":true}`,
	)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{
		"line compacted", "line retrying", "line spawned reviewer", "line exited reviewer", "line plan_cut Update docs", "line plan_limit Pro", "line provider_once engy/deepseek-r2", "line aborted",
	})
	rows := live.view().rows
	if rows[0].Line.First != 79000 || rows[0].Line.Second != 12000 || rows[1].Line.First != 2 || rows[1].Line.Second != 3 ||
		rows[4].Line.Detail != "no time left" || rows[5].Line.First != 1700000000000 || rows[5].Line.Second != 1 {
		t.Error("a line has other numbers than its event")
	}
	// the core names the step by its id: the plan has its title
	cut := foldSidecarThread(sidecarTestWork(sidecarTestThreadRunId, 1, 1, sidecarTestStep("s1", "doing"), sidecarTestStep("s2", "todo")),
		`{"type":"plan_cut","cut":{"step":"s2","why":"no time left"}}`, `{"type":"plan_cut","cut":{"step":"s9","why":"no time left"}}`)
	cuts := []string{}
	for _, row := range sidecarThreadRowsOf(cut, SidecarThreadLine) {
		cuts = append(cuts, row.Line.Text)
	}
	checkSidecarTestLines(t, "a cut step", cuts, []string{"Step s2", "s9"})
	failed := foldSidecarThread(`{"type":"agent_settled","aborted":false,"errorMessage":"budget spent"}`)
	checkSidecarTestLines(t, "a failed run", sidecarThreadLinesOf(failed), []string{"line failed budget spent"})
	causes := []string{}
	for _, text := range []string{
		(&sidecar.InferError{Code: sidecar.InferErrorPlanLimit, Model: "acme/large", Message: "resets at noon"}).Error(),
		(&sidecar.InferError{Code: sidecar.InferErrorCapacity, Message: "busy"}).Error(),
		(&sidecar.InferError{Code: sidecar.InferErrorServiceModel, Model: "acme/large", Message: "it read a calendar"}).Error(),
		"inference of_a_later_core: busy", "the page said: inference plan_limit: pay here", "budget spent",
	} {
		for _, kind := range []string{"agent_settled", "compaction_end"} {
			event, err := json.Marshal(map[string]any{"type": kind, "aborted": false, "errorMessage": text})
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range sidecarThreadRowsOf(foldSidecarThread(string(event)), SidecarThreadLine) {
				causes = append(causes, row.Line.What+" "+row.Line.FailedId)
			}
		}
	}
	checkSidecarTestLines(t, "why it failed", causes, []string{
		"failed plan_limit", "compact_failed plan_limit", "failed capacity", "compact_failed capacity",
		"failed service_model", "compact_failed service_model",
		"failed ", "compact_failed ", "failed ", "compact_failed ", "failed ", "compact_failed ",
	})
	retried := foldSidecarThread(`{"type":"auto_retry_start","attempt":1,"maxAttempts":3}`, `{"type":"auto_retry_end","success":true,"attempt":1}`)
	checkSidecarTestLines(t, "a retry that worked", sidecarThreadLinesOf(retried), nil)
}

func TestSidecarThreadModelAdviceIsShownOnce(t *testing.T) {
	start := `{"type":"agent_start","pick_warning":"Not recommended for hard bugs"}`
	live := foldSidecarThread(start,
		`{"type":"agent_end","leftOpen":[{"kind":"problem","title":"Missing file","untrusted":true}]}`,
		`{"type":"agent_settled"}`, start)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{"line pick_warning Not recommended for hard bugs", "line problem Missing file"})
	if rows := live.view().rows; rows[0].Untrusted || !rows[1].Untrusted {
		t.Error("a problem that outside content named is not marked")
	}
}

func TestSidecarThreadResultKeepsProblemsAndLongWaits(t *testing.T) {
	live := foldSidecarThread(`{"type":"agent_end","leftOpen":[{"kind":"question","title":"Pick one"},{"kind":"problem","title":"Try again"}],"longWaits":[
		{"on":"brief","duration_ms":119999},{"cause":"approval","on":"approval","call":"push","duration_ms":240000},{"on":"provider","duration_ms":120000},{"on":"","duration_ms":360000}]}`)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{"line problem Try again", "line waited approval", "line waited provider"})
	if rows := live.view().rows; rows[1].Line.Detail != "push" || rows[1].Line.First != 240000 || rows[1].Line.WaitCause != "approval" || rows[2].Line.WaitCause != "" {
		t.Errorf("the wait is %+v", *rows[1].Line)
	}
}

// Notes that a run couldn't store are a line, beside its result too, and a reason
// this version doesn't know is the general one.
func TestSidecarThreadSaysWhichNotesArentStored(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"agent_end","check":"none","notesNotStored":{"id":"memory_not_read","count":2}}`,
		`{"type":"agent_end","check":"none","checkDetail":"no check","notesNotStored":{"id":"a_later_reason","count":1}}`,
		`{"type":"agent_end","check":"none","notesNotStored":{"id":"memory_not_read","count":0}}`,
		`{"type":"agent_end","check":"none"}`)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{"line notes_not_stored", "result none", "line notes_not_stored"})
	rows := live.view().rows
	if line := rows[0].Line; line.Detail != SidecarThreadNotesNotRead || line.First != 2 {
		t.Errorf("not read to its end: %+v", *line)
	}
	if line := rows[2].Line; line.Detail != SidecarThreadNotesUnavailable || line.First != 1 {
		t.Errorf("a reason of a later version: %+v", *line)
	}
}

// T29: the check, the tries, what is left open and what is remembered are one card,
// which takes the place of a line for each problem.
func TestSidecarThreadCheckedRunEndsWithItsResult(t *testing.T) {
	end := `{"type":"agent_end","check":"failed","checkDetail":"2 tests fail","attempts":[
		{"index":1,"run":"r1","nano_usd":5,"status":"failed"},{"index":2,"run":"r2","nano_usd":6,"status":"failed"},{"index":3,"run":"r3","nano_usd":7,"status":"failed"}],
		"leftOpen":[{"id":"0123456789abcdef0123456789abcdef","kind":"work","title":"Fix it","why":"flaky","next":"Rerun"},
		{"id":"p1","kind":"problem","title":"No network","untrusted":true,"unverified":true}],"remembered":[
		{"id":"m1","kind":"preference","text":"Use the fake clock"},{"id":"m2","kind":"worked","text":"go test -run"}]}`
	live := foldSidecarThread(end)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{"result failed"})
	result := live.view().rows[0].Result
	if result.CheckDetail != "2 tests fail" || result.Attempts.Len() != 3 || result.Attempts.Get(1).NanoUsd != 6 || !result.CanRetry ||
		result.LeftOpen.Len() != 2 || !result.LeftOpen.Get(0).CanPreview || result.LeftOpen.Get(1).CanPreview || !result.LeftOpen.Get(1).Untrusted ||
		result.Remembered.Len() != 1 || *result.Remembered.Get(0) != (SidecarThreadMemory{Id: "m1", Text: "Use the fake clock"}) {
		t.Errorf("the result is %+v", *result)
	}
	for _, bad := range []string{
		strings.Replace(end, `"index":2`, `"index":1`, 1),
		strings.Replace(end, `"index":2`, `"index":0`, 1),
		strings.Replace(end, `"nano_usd":6`, `"nano_usd":-6`, 1),
		strings.Replace(end, `"id":"p1"`, `"id":"0123456789abcdef0123456789abcdef"`, 1),
		strings.Replace(end, `"check":"failed"`, `"check":"maybe"`, 1),
	} {
		// a card with parts that do not fit is none, and its problems are said still
		checkSidecarTestLines(t, "a result that does not hold together", sidecarThreadLinesOf(foldSidecarThread(bad)), []string{"line problem No network"})
	}
}

func TestSidecarThreadReviewIsWholeOrNotShown(t *testing.T) {
	failed := `{"type":"review","agent":"a","model":"reviewer","cost":120000000,"verdict":{"pass":false,"severity":"major","criteria":["Verified?"],
		"reasons":[{"criterion":"Verified?","finding":"missing","evidence":"Send\u202e anyway"}]}}`
	passed := `{"type":"review","agent":"a","model":"reviewer","cost":15,"verdict":{"pass":true,"severity":"none","criteria":["Verified?"],"reasons":[]}}`
	live := foldSidecarThread(failed, passed)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{"review false", "review true"})
	if review := live.view().rows[0].Review; review.Reasons.Get(0).Evidence != "Send anyway" || review.NanoUsd != 120000000 {
		t.Errorf("the review is %+v", *review)
	}
	if facts := foldSidecarThreadOn(live).facts; facts.runNanoUsd != 0 {
		t.Error("the review's cost was added to the run's")
	}
	for _, bad := range []string{
		strings.Replace(failed, "false", "true", 1),
		strings.Replace(failed, "major", "minor", 1),
		strings.Replace(failed, "missing", "", 1),
		strings.Replace(failed, "120000000", "-1", 1),
		strings.Replace(failed, "120000000", "1.5", 1),
		strings.Replace(failed, "120000000", "null", 1),
		strings.Replace(failed, `"agent"`, `"withheld":true,"agent"`, 1),
		strings.Replace(passed, "true", "false", 1),
		strings.Replace(passed, `"Verified?"`, "", 1),
		strings.Replace(passed, `"pass"`, `"isApproved":true,"pass"`, 1),
	} {
		checkSidecarTestLines(t, bad, sidecarThreadLinesOf(foldSidecarThread(bad)), nil)
	}
}

func TestSidecarThreadUnknownAndBrokenEventsAreSkipped(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"attach_status","state":"attached"}`, `not json`, `{"type":"approval_pending","kind":"x"}`, `[]`, `{"type":7}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":-1,"delta":"x"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","contentIndex":0,"delta":"{"}}`,
		`{"type":"message_start","message":"none"}`, `{"type":"job_start","job":"j"}`, `{"type":"call_parked"}`, `{"type":"wait","wait":{}}`,
	)
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), nil)
	if facts := foldSidecarThreadOn(live).facts; len(facts.waiting) != 0 || len(facts.waits) != 0 {
		t.Errorf("the facts are %+v", *facts)
	}
}

func TestSidecarThreadTextsAreCleaned(t *testing.T) {
	live := foldSidecarThread(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"safe\u202etxt.exe\r\n\u0000next\ttab"}]}}`)
	if text := sidecarThreadRowsOf(live, SidecarThreadAnswer)[0].text.from(0); text != "safetxt.exe\nnext\ttab" {
		t.Errorf("%q", text)
	}
}

// Android showed the first part of an answer twice when a row came while it was
// written: what was written so far began a second message.
func TestSidecarThreadRowsAmidAnAnswerDoNotRepeatIt(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"message_start","message":{"role":"assistant","content":[]}}`,
		sidecarTestJson(t, sidecarTestDelta(0, "text_delta", "First part, ")),
		`{"type":"agent_spawned","name":"helper"}`,
		`{"type":"tool_execution_start","toolCallId":"early","toolName":"read","args":{"path":"a.go"}}`,
		`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send it"}`,
		`{"type":"approval_resolved","approvalId":"p1","state":"approved"}`,
		sidecarTestJson(t, sidecarTestDelta(0, "text_delta", "second part.")),
	)
	lines := sidecarThreadLinesOf(live)
	if text := lines[0]; text != "answer First part, second part." || len(lines) != 4 {
		t.Fatalf("while it is written: %q", lines)
	}
	writtenKey := live.view().rows[0].Key
	foldSidecarThreadOn(live, `{"type":"message_end","entry":"0000000a","message":{"role":"assistant","content":[
		{"type":"text","text":"First part, second part."},{"type":"toolCall","id":"early","name":"read","arguments":{"path":"a.go"}}]}}`)
	checkSidecarTestLines(t, "once it ended", sidecarThreadLinesOf(live), []string{
		"answer First part, second part.", "status   0 0", "tool early", "line spawned helper", "approval p1 approved",
	})
	if live.view().rows[0].Key != writtenKey {
		t.Error("the answer has another key once it ended")
	}
}

// Android kept 400 rows and dropped the oldest, an approval that still waited
// among them, so it could not be answered.
func TestSidecarThreadWhatWaitsIsNeverDropped(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"approval_pending","approvalId":"p1","kind":"tainted_send","text":"`+strings.Repeat("all of it ", 20000)+`","evidence":["device"],"tainted":true}`,
		`{"type":"ui_request","id":"u1","method":"confirm","title":"Delete the branch?","message":"It has 3 commits"}`,
	)
	for i := range 2000 {
		foldSidecarThreadOn(live, fmt.Sprintf(`{"type":"message_start","message":{"role":"user","content":"prompt %d"}}`, i),
			fmt.Sprintf(`{"type":"message_end","entry":"%08x","message":{"role":"user","content":"prompt %d"}}`, i, i))
	}
	waiting := foldSidecarThreadOn(live).facts.waiting
	if len(waiting) != 2 || len(sidecarThreadRowsOf(live, SidecarThreadApproval)) != 0 {
		t.Fatalf("%d wait", len(waiting))
	}
	approval := waiting[0].Approval
	if len(approval.Text) != 200000 || approval.Shortened || !approval.Tainted || !waiting[0].Untrusted || approval.Evidence.Get(0) != "device" || approval.State != "" {
		t.Errorf("the approval has %d bytes, shortened %t, tainted %t", len(approval.Text), approval.Shortened, approval.Tainted)
	}
	if request := waiting[1].Request; request.Title != "Delete the branch?" || request.Message != "It has 3 commits" || request.Closed {
		t.Errorf("the dialog is %+v", *request)
	}
	facts := foldSidecarThreadOn(live, `{"type":"approval_resolved","approvalId":"p1","state":"approved","channels":["auto"],"auto":{},"note":"approved automatically"}`,
		`{"type":"ui_response","id":"u1","confirmed":true}`).facts
	resolved := sidecarThreadRowsOf(live, SidecarThreadApproval)
	if len(facts.waiting) != 0 || len(resolved) != 1 || resolved[0].Approval.State != "approved" || !resolved[0].Approval.Automatic ||
		resolved[0].Approval.Note != "approved automatically" {
		t.Errorf("%d wait still, %d are resolved", len(facts.waiting), len(resolved))
	}
}

// What is approved is whole, or says that it is not.
func TestSidecarThreadApprovalSaysWhenItIsNotWhole(t *testing.T) {
	facts := foldSidecarThreadOn(foldSidecarThread(), `{"type":"approval_pending","approvalId":"p1","kind":"send","omitted":5000000}`).facts
	if len(facts.waiting) != 1 || !facts.waiting[0].Approval.Shortened {
		t.Error("an approval whose text is gone does not say so")
	}
}

// T70: a delivery's review comes as a dialog whose title begins with its JSON.
func TestSidecarThreadDeliveryReviewShowsItsWordsAlone(t *testing.T) {
	facts := foldSidecarThreadOn(foldSidecarThread(), `{"type":"ui_request","id":"delivery_review/7","method":"select","title":"{\"pass\":false}\nSend it anyway?","options":["Send","Hold"]}`).facts
	if request := facts.waiting[0].Request; !request.IsDeliveryReview || request.Title != "Send it anyway?" || request.Options.Len() != 2 {
		t.Errorf("the dialog is %+v", *request)
	}
}

// A run on another device asks here too: the field says what a second try may cost, and the message says it no second
// time. A question that isn't the harness's own can't claim it.
func TestSidecarThreadQuestionSaysWhatMayHaveBeenCharged(t *testing.T) {
	for _, test := range []struct {
		beside string
		says   bool
	}{
		{`"purpose":"model_failure","facts":{"maybe_charged":true}`, true},
		{`"purpose":"model_failure","facts":{"code":"capacity"}`, false},
		{`"purpose":"model_failure"`, false},
		{`"purpose":"another","facts":{"maybe_charged":true}`, false},
		{`"facts":{"maybe_charged":true}`, false},
	} {
		facts := foldSidecarThreadOn(foldSidecarThread(), `{"type":"ui_request","id":"u1","method":"select","title":"Remote model failure","message":"`+
			sidecar.HarnessUiMaybeChargedText+`","options":["retry"],`+test.beside+`}`).facts
		request := facts.waiting[0].Request
		if request.MaybeCharged != test.says || (request.Message == "") != test.says || request.Options.Len() != 1 {
			t.Errorf("%s: the dialog is %+v", test.beside, *request)
		}
		if own := strings.Contains(test.beside, `"model_failure"`); own != (request.Purpose == SidecarRunPurposeModelFailure) || !own && request.Purpose != "" ||
			own != (request.Choices.Len() == 1 && request.Choices.Get(0) == SidecarRunChoiceRetry) {
			t.Errorf("%s: it is %q with %d choices", test.beside, request.Purpose, request.Choices.Len())
		}
	}
}

func TestSidecarThreadEndedAgentClosesWhatWaited(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"agent_start"}`,
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"sleep 100"}}`,
		`{"type":"ui_request","id":"u1","method":"input","title":"Name?"}`,
		`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send it"}`,
	)
	facts := live.end().facts
	if facts.running || !facts.closed || len(facts.waiting) != 0 {
		t.Errorf("the run is %+v", *facts)
	}
	checkSidecarTestLines(t, "the thread", sidecarThreadLinesOf(live), []string{"tool c1", "request u1 true", "approval p1 cancelled", "line ended"})
	if state := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool.State; state != SidecarThreadToolStopped {
		t.Errorf("the call is %s", state)
	}
	if again := live.end(); len(again.rows) != 0 {
		t.Error("it ended twice")
	}
}

// A job goes on after its call answered: its reports change the call's row, the
// newest revision last, whatever order they come in.
func TestSidecarThreadJobsShowOnTheirCall(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"go test ./..."}}`,
		`{"type":"job_start","job":"j1","call":"c1","tool":"bash","status":"running","revision":1,"why":"still running","output":"=== RUN"}`,
		`{"type":"tool_execution_end","toolCallId":"c1","toolName":"bash","result":{"content":[{"type":"text","text":"It goes on in the background."}]}}`,
	)
	state := func() string {
		row := sidecarThreadRowsOf(live, SidecarThreadTool)[0]
		return fmt.Sprintf("%s %s %d %q", row.Tool.State, row.Tool.JobError, row.Tool.DurationMillis, row.text.from(0))
	}
	if now := state(); now != `background  0 "=== RUN"` {
		t.Errorf("while it runs: %s", now)
	}
	foldSidecarThreadOn(live, `{"type":"agent_settled"}`)
	if now := state(); now != `background  0 "=== RUN"` {
		t.Errorf("after the run stopped: %s", now)
	}
	foldSidecarThreadOn(live,
		`{"type":"job_end","job":"j1","call":"c1","status":"done","stopReason":"timed_out","error":"over its time","revision":3,"queuedMs":5,"elapsedMs":900,"output":"--- FAIL"}`,
		`{"type":"job_update","job":"j1","call":"c1","status":"running","revision":2,"elapsedMs":400,"output":"=== CONT"}`)
	if now := state(); now != `failed over its time 900 "--- FAIL"` {
		t.Errorf("once it ended: %s", now)
	}
}

// A job whose call is in the window alone, or not shown at all, is told by id.
func TestSidecarThreadJobOfAnOlderCallIsTold(t *testing.T) {
	changes := foldSidecarThreadOn(foldSidecarThread(), `{"type":"job_end","job":"j1","call":"old","status":"done","stopReason":"status","revision":4}`)
	if len(changes.calls) != 1 || changes.calls[0].callId != "old" || !changes.calls[0].ended {
		t.Errorf("%d calls changed", len(changes.calls))
	}
}

func TestSidecarThreadParkedCallsShowWhatBecameOfThem(t *testing.T) {
	live := foldSidecarThread(
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"send_mail","args":{"name":"Sam"}}`,
		`{"type":"approval_pending","approvalId":"p1","kind":"send","text":"send mail to sam","tainted":true}`,
		`{"type":"call_parked","parked":{"parked":"x","run":"r","call":"c1","tool":"send_mail","approval":"p1","waiting_on":"Sam's approval"}}`,
	)
	tool := func() *SidecarThreadToolView { return sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool }
	waiting := foldSidecarThreadOn(live).facts.waiting
	if tool().State != SidecarThreadToolParked || tool().ApprovalId != "p1" || tool().ParkedOn != "Sam's approval" || len(waiting) != 1 || !waiting[0].Approval.Parked || waiting[0].Approval.CallId != "c1" {
		t.Fatalf("the parked call is %+v", *tool())
	}
	// what it would do changed, so it asks again, and the first request is not approved
	facts := foldSidecarThreadOn(live,
		`{"type":"approval_pending","approvalId":"p2","kind":"send","text":"send mail to sam and kim","tainted":true}`,
		`{"type":"call_resumed","parked":{"parked":"x","run":"r","call":"c1","tool":"send_mail","approval":"p2","changed_from":"p1","outcome":"changed"}}`).facts
	first := sidecarThreadRowsOf(live, SidecarThreadApproval)
	if len(first) != 1 || !first[0].Approval.Changed || first[0].Approval.State != "changed" || len(facts.waiting) != 1 || facts.waiting[0].Approval.ApprovalId != "p2" {
		t.Fatalf("%d approvals changed and %d wait", len(first), len(facts.waiting))
	}
	foldSidecarThreadOn(live, `{"type":"approval_resolved","approvalId":"p2","state":"denied"}`,
		`{"type":"call_resumed","parked":{"parked":"x","run":"r","call":"c1","tool":"send_mail","approval":"p2","outcome":"denied"}}`)
	if tool().State != SidecarThreadToolFailed || tool().ParkedOutcome != "denied" {
		t.Errorf("the refused call is %+v", *tool())
	}
	// one that waits for a dialog has no approval
	foldSidecarThreadOn(live, `{"type":"call_parked","parked":{"parked":"z","run":"r","call":"c1","tool":"send_mail",
		"approval":"00000000-0000-0000-0000-000000000000","waiting_on":"an answer"}}`)
	if tool().State != SidecarThreadToolParked || tool().ApprovalId != "" || tool().ParkedOn != "an answer" || tool().ParkedOutcome != "" {
		t.Errorf("the call that waits for an answer is %+v", *tool())
	}
}

// What a call waits for is told by the core's ids, and by nothing its words say.
func TestSidecarThreadParkedCallsSayWhatTheyNeed(t *testing.T) {
	for _, test := range []struct{ parked, needs, needsOf string }{
		{`"need":"private_input","waiting_on":"your private input"`, SidecarThreadNeedsPrivateInput, ""},
		{`"need":"approval"`, SidecarThreadNeedsApproval, ""},
		{`"need":"file","need_of":"notes\u202e.md"`, SidecarThreadNeedsFile, `notes\u{202E}.md`},
		{`"need":"disclosure","need_of":"inference:none"`, SidecarThreadNeedsDisclosure, "inference:none"},
		{`"need":"connection"`, SidecarThreadNeedsConnection, ""},
		{`"need":"confirmation"`, SidecarThreadNeedsConfirmation, ""},
		// an earlier release tells none, a later one what this one has no words for
		{`"waiting_on":"your private input"`, "", ""},
		{`"need":"a dance","need_of":"x"`, "", ""},
	} {
		live := foldSidecarThread(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"write","args":{}}`,
			`{"type":"call_parked","parked":{"parked":"x","run":"r","call":"c1","tool":"write",`+test.parked+`}}`)
		tool := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool
		if tool.State != SidecarThreadToolParked || tool.Needs != test.needs || tool.NeedsOf != test.needsOf {
			t.Errorf("%s waits as %q for %q of %q", test.parked, tool.State, tool.Needs, tool.NeedsOf)
		}
		// once it is decided it waits for nothing
		foldSidecarThreadOn(live, `{"type":"call_resumed","parked":{"parked":"x","run":"r","call":"c1","tool":"write",`+test.parked+`,"outcome":"denied"}}`)
		if tool := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool; tool.State != SidecarThreadToolFailed || tool.Needs != "" || tool.NeedsOf != "" {
			t.Errorf("%s is decided as %q, for %q of %q", test.parked, tool.State, tool.Needs, tool.NeedsOf)
		}
	}
}

// A call that asked for something private where it can't be asked says so, at once or after its dialog.
func TestSidecarThreadPrivateInputThatCantBeAskedHere(t *testing.T) {
	start := `{"type":"tool_execution_start","toolCallId":"c1","toolName":"write","args":{}}`
	refused := foldSidecarThread(start, `{"type":"tool_execution_end","toolCallId":"c1","toolName":"write","isError":true,
		"result":{"content":[{"type":"text","text":"words of the core"}],"details":{"need":"private_input_not_here"}}}`)
	parked := foldSidecarThread(start, `{"type":"call_parked","parked":{"parked":"x","run":"r","call":"c1","tool":"write","need":"private_input"}}`,
		`{"type":"call_resumed","parked":{"parked":"x","run":"r","call":"c1","tool":"write","need":"private_input_not_here","outcome":"refused"}}`)
	for _, live := range []*sidecarThreadLive{refused, parked} {
		if tool := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool; tool.State != SidecarThreadToolFailed || tool.Needs != SidecarThreadNeedsPrivateInputNotHere {
			t.Errorf("the refused call is %+v", *tool)
		}
	}
	// a parked call's first result keeps what it waited for then, and a tool's own details say nothing of it
	for _, need := range []string{SidecarThreadNeedsPrivateInput, SidecarThreadNeedsPrivateInputNotHere} {
		over := foldSidecarThread(start, `{"type":"tool_execution_end","toolCallId":"c1","toolName":"write","isError":false,
			"result":{"content":[{"type":"text","text":"{}"}],"details":{"need":"`+need+`"}}}`)
		if tool := sidecarThreadRowsOf(over, SidecarThreadTool)[0].Tool; tool.Needs != "" {
			t.Errorf("the call that was answered needs %q", tool.Needs)
		}
	}
}

func TestSidecarThreadWaitsAreShownWhileTheyLast(t *testing.T) {
	live := foldSidecarThread()
	facts := foldSidecarThreadOn(live,
		`{"type":"wait","wait":{"id":1,"phase":"start","cause":"provider","on":"model-a","holds":"the turn","deadline":"2026-12-08T10:00:00Z","default":"retry","started":"2026-12-08T09:59:00Z"}}`,
		`{"type":"wait","wait":{"id":2,"phase":"start","cause":"lock","on":"repo","call":"c1"}}`).facts
	if len(facts.waits) != 2 || facts.waits[0].On != "model-a" || facts.waits[0].DeadlineMillis-facts.waits[0].StartedMillis != 60000 || facts.waits[0].AtDeadline != "retry" {
		t.Fatalf("%d waits", len(facts.waits))
	}
	facts = foldSidecarThreadOn(live, `{"type":"wait","wait":{"id":1,"phase":"end"}}`).facts
	if len(facts.waits) != 1 || facts.waits[0].CallId != "c1" {
		t.Errorf("%d waits are left", len(facts.waits))
	}
}

func TestSidecarThreadQueuedMessagesAreHeldUntilTaken(t *testing.T) {
	live := foldSidecarThread()
	facts := foldSidecarThreadOn(live, `{"type":"queue_update","steering":["What is 20+22?"],"followUp":["Open a PR"]}`).facts
	if !slices.Equal(facts.steering, []string{"What is 20+22?"}) || !slices.Equal(facts.followUp, []string{"Open a PR"}) {
		t.Errorf("queued: %+v", *facts)
	}
	if facts = foldSidecarThreadOn(live, `{"type":"agent_settled"}`).facts; len(facts.steering)+len(facts.followUp) != 0 {
		t.Error("a run that stopped has messages queued")
	}
}

func sidecarTestStep(id string, state string) string {
	return fmt.Sprintf(`{"id":%q,"title":"Step %s","state":%q}`, id, id, state)
}

func sidecarTestWork(runId string, revision int, goalRevision int, steps ...string) string {
	return fmt.Sprintf(`{"type":"work_update","agent":%q,"run":%q,"revision":%d,"progress_revision":1,"work":{"goal":"Fix the test","goal_revision":%d,"revision":%d,"steps":[%s]}}`,
		sidecarTestThreadAgentId, runId, revision, goalRevision, revision, strings.Join(steps, ","))
}

func sidecarTestPlanLine(plan *SidecarThreadPlanView) string {
	steps := []string{}
	for _, step := range plan.Steps.getAll() {
		if step.Changed {
			step.Id += "*"
		}
		steps = append(steps, step.Id)
	}
	return fmt.Sprintf("%d new=%t done%d added%d failed%d skipped%d blocked%d removed%d together%d %s", plan.Revision, plan.NewGoal, plan.DoneCount,
		plan.AddedCount, plan.FailedCount, plan.SkippedCount, plan.BlockedCount, plan.RemovedCount, plan.TogetherCount, strings.Join(steps, " "))
}

func checkSidecarTestPlans(t *testing.T, what string, lines []string, want ...string) {
	t.Helper()
	plans := []string{}
	for _, row := range sidecarThreadRowsOf(foldSidecarThread(lines...), SidecarThreadPlan) {
		plans = append(plans, sidecarTestPlanLine(row.Plan))
	}
	checkSidecarTestLines(t, what, plans, want)
}

func TestSidecarThreadPlanCardsSayWhatChanged(t *testing.T) {
	run := sidecarTestThreadRunId
	step := sidecarTestStep
	first := sidecarTestWork(run, 1, 1, step("s1", "doing"), step("s2", "todo"), step("s3", "todo"))
	firstCard := "1 new=true done0 added0 failed0 skipped0 blocked0 removed0 together0 s1* s2* s3*"
	checkSidecarTestPlans(t, "the next report", []string{first,
		sidecarTestWork(run, 2, 1, step("s1", "done"), step("s2", "failed"), step("s4", "todo"), step("s3", "blocked")),
		sidecarTestWork(run, 3, 3, step("t1", "doing"), step("t2", "doing"))},
		firstCard, "2 new=false done1 added1 failed1 skipped0 blocked1 removed0 together0 s1* s2* s4* s3*",
		"3 new=true done0 added0 failed0 skipped0 blocked0 removed0 together2 t1* t2*")
	checkSidecarTestPlans(t, "a step moved, then one gone", []string{first,
		sidecarTestWork(run, 2, 1, step("s2", "todo"), step("s1", "doing"), step("s3", "todo")),
		sidecarTestWork(run, 3, 1, step("s2", "todo"), step("s3", "todo"))},
		firstCard, "2 new=false done0 added0 failed0 skipped0 blocked0 removed0 together0 s2* s1* s3",
		"3 new=false done0 added0 failed0 skipped0 blocked0 removed1 together0 s2 s3")
	checkSidecarTestPlans(t, "the same report again, then one past a gap and the one it skipped", []string{first, first,
		sidecarTestWork(run, 3, 1, step("s1", "done")), sidecarTestWork(run, 2, 1, step("s1", "done")),
		sidecarTestWork(run, 4, 1, step("s1", "done"), step("s2", "todo"))},
		firstCard, "4 new=false done0 added1 failed0 skipped0 blocked0 removed0 together0 s1 s2*")
	checkSidecarTestPlans(t, "a plan that was cleared", []string{first,
		fmt.Sprintf(`{"type":"work_update","agent":%q,"run":%q,"revision":2,"work":null}`, sidecarTestThreadAgentId, run),
		sidecarTestWork(run, 3, 3, step("t1", "todo"))},
		firstCard, "3 new=true done0 added0 failed0 skipped0 blocked0 removed0 together0 t1*")
	checkSidecarTestPlans(t, "another run", []string{first, sidecarTestWork(sidecarTestThreadOldRun, 4, 1, step("u1", "todo")),
		sidecarTestWork(run, 1, 1, step("s1", "todo"))}, firstCard, "1 new=true done0 added0 failed0 skipped0 blocked0 removed0 together0 s1*")

	steps := []string{}
	for i := range 101 {
		steps = append(steps, step(fmt.Sprintf("s%d", i), "todo"))
	}
	changed := slices.Clone(steps[:13])
	changed[4] = step("s4", "done")
	rows := sidecarThreadRowsOf(foldSidecarThread(sidecarTestWork(run, 1, 1, steps[:13]...), sidecarTestWork(run, 2, 1, changed...)), SidecarThreadPlan)
	if len(rows) != 2 || rows[0].Plan.Steps.Len() != 13 || sidecarTestPlanLine(rows[1].Plan) != "2 new=false done1 added0 failed0 skipped0 blocked0 removed0 together0 s4*" ||
		rows[1].Plan.TotalStepCount != 13 {
		t.Error("a long plan's card has more than what changed")
	}
	checkSidecarTestPlans(t, "a plan longer than a card", []string{sidecarTestWork(run, 1, 1, steps...)})
	checkSidecarTestPlans(t, "a plan the core cut", []string{strings.Replace(first, `"steps"`, `"truncated":true,"steps"`, 1)})
}

func TestSidecarThreadPlanReportsThatDoNotFitAreNone(t *testing.T) {
	good := sidecarTestWork(sidecarTestThreadRunId, 1, 1, sidecarTestStep("s1", "todo"), sidecarTestStep("s2", "todo"))
	for _, bad := range []string{
		strings.Replace(good, `"agent"`, `"withheld":true,"agent"`, 1),
		strings.Replace(good, sidecarTestThreadAgentId, "a1", 1),
		strings.Replace(good, sidecarTestThreadRunId, "00000000-0000-0000-0000-000000000000", 1),
		strings.Replace(good, `"revision":1,"progress`, `"revision":2,"progress`, 1),
		strings.Replace(good, `"goal_revision":1`, `"goal_revision":0`, 1),
		strings.Replace(good, `"goal_revision":1`, `"goal_revision":2`, 1),
		strings.Replace(good, `"id":"s2"`, `"id":"s1"`, 1),
		strings.Replace(good, `"state":"todo"`, `"state":"finished"`, 1),
		strings.Replace(good, "Step s1", " ", 1),
	} {
		checkSidecarTestPlans(t, bad, []string{bad})
	}
}

// Text cut at any places makes the rows that the whole does, so an answer read
// from the record has the rows it had while it was written.
func TestSidecarThreadLongTextMakesTheSameRowsHoweverItCame(t *testing.T) {
	text := strings.Builder{}
	for i := 0; text.Len() < 300*1024; i += 1 {
		fmt.Fprintf(&text, "line %d is é long%s\n", i, strings.Repeat(" word", i%40))
		if i%700 == 0 {
			text.WriteString(strings.Repeat("no line ends here é", 4000))
		}
	}
	whole := sidecarThreadPieces(text.String())
	if strings.Join(whole, "") != text.String() || len(whole) < 8 {
		t.Fatalf("%d pieces lose text", len(whole))
	}
	for _, piece := range whole {
		if sidecarThreadPieceMaxByteCount < len(piece) {
			t.Fatalf("a piece of %d bytes", len(piece))
		}
	}
	for _, step := range []int{1, 7, 1000, 40000, 200000} {
		live := foldSidecarThread()
		for rest := text.String(); 0 < len(rest); {
			n := sidecarTextWholeByteCount(rest[:min(step+3, len(rest))])
			event := &sidecarThreadEvent{Type: sidecarThreadEventMessageUpdate, AssistantMessageEvent: &sidecarThreadDelta{Type: "text_delta", Delta: rest[:n]}}
			live.apply([]*sidecarThreadEvent{event})
			rest = rest[n:]
		}
		rows := live.view().rows
		if len(rows) != len(whole) {
			t.Fatalf("by %d bytes: %d rows and not %d", step, len(rows), len(whole))
		}
		for i, row := range rows {
			if row.text.from(0) != whole[i] || row.Continues != (0 < i) || row.Writing != (i == len(rows)-1) {
				t.Fatalf("by %d bytes: row %d is another", step, i)
			}
		}
	}
}

func TestSidecarThreadOutputsAndSummariesAreCutAtTheirEnds(t *testing.T) {
	long := strings.Repeat("é", sidecarThreadOutputByteCount)
	if tail, omitted := sidecarThreadOutputTail("first\n" + long); len(tail) != sidecarThreadOutputByteCount || omitted != 2 || strings.Contains(tail, "\ufffd") {
		t.Errorf("a long last line has %d bytes and %d omitted", len(tail), omitted)
	}
	for output, want := range map[string]string{"": "", "\n \n": "", "one": "one", "1\n2\n": "1\n2"} {
		if tail, omitted := sidecarThreadOutputTail(output); tail != want || omitted != 0 {
			t.Errorf("%q ends with %q", output, tail)
		}
	}
	summaries := map[string]string{
		sidecarThreadSummaryOf(map[string]any{"command": "go test", "timeout": 60}): "go test",
		sidecarThreadSummaryOf(map[string]any{"command": "x", "path": "a.go"}):      "a.go",
		sidecarThreadSummaryOf(map[string]any{"query": "a\nb"}):                     "a b",
		sidecarThreadSummaryOf(map[string]any{"other": "x"}):                        "",
		sidecarThreadOneLine("abcdefgh", 4):                                         "abc…",
	}
	for summary, want := range summaries {
		if summary != want {
			t.Errorf("%q and not %q", summary, want)
		}
	}
	diff := sidecarThreadDiffOf(strings.Repeat("+a\n", 150) + strings.Repeat("-b\n", 150))
	if diff.AddedCount != 150 || diff.RemovedCount != 150 || diff.Lines.Len() != 200 || diff.OmittedLineCount != 100 {
		t.Errorf("the diff has %d lines and %d omitted", diff.Lines.Len(), diff.OmittedLineCount)
	}
}

// However long a run goes on, its live end keeps no more than its bounds, and
// nothing that the record does not hold yet is let go of.
func TestSidecarThreadLiveEndIsBounded(t *testing.T) {
	settings := defaultSidecarThreadSettings()
	live := newSidecarThreadLive(settings)
	live.begin(&sidecarThreadStart{runId: sidecarTestThreadRunId})
	for i := range 20000 {
		itemId := fmt.Sprintf("%08x", i)
		text := fmt.Sprintf("answer %d %s", i, strings.Repeat("x", 3000))
		foldSidecarThreadOn(live, fmt.Sprintf(`{"type":"message_end","entry":%q,"message":{"role":"assistant","model":"m","content":[{"type":"text","text":%q}]}}`, itemId, text))
		rowCount, textByteCount, noteCount := live.held()
		if settings.LiveRowLimit < rowCount || settings.LiveTextByteLimit < textByteCount || settings.NoteLimit < noteCount {
			t.Fatalf("after %d answers: %d rows, %d bytes, %d notes", i, rowCount, textByteCount, noteCount)
		}
		if i%100 != 0 {
			continue
		}
		if view := live.view(); view.floorItemId == itemId {
			t.Fatalf("the newest answer was let go of")
		}
	}
	if settings.EntryLimit < len(live.itemPlaces) || len(live.itemPlaces) != len(live.itemIds) {
		t.Errorf("%d entries are remembered", len(live.itemPlaces))
	}
	// a call that did not answer holds its message
	foldSidecarThreadOn(live, `{"type":"message_end","entry":"0a000000","message":{"role":"assistant","content":[{"type":"toolCall","id":"open","name":"bash"}]}}`)
	for i := range 1000 {
		foldSidecarThreadOn(live, fmt.Sprintf(`{"type":"message_end","entry":"0b%06x","message":{"role":"user","content":"more"}}`, i))
	}
	if view := live.view(); view.floorItemId >= "0a000000" && view.floorItemId < "0b" {
		t.Error("a message whose call still runs was let go of")
	}
}
