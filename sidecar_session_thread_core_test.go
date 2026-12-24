//go:build !ios_extension && !js

package sdk

// sidecar_session_thread_core_test.go -- a thread over the core's own Harness: what
// a real run tells as it goes and what its journal holds after make the same text;
// and how long a word takes from the core to the app while 200 agents write. The
// run's model is a script, and all data is synthetic.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The thread of a Harness, whose record is a test's.
type sidecarTestCoreThreadSource struct {
	*sidecarTestThread
	harness *sidecar.Harness
	// what happens from now on reaches the thread as it goes, and what came before is only in the record
	openedCount atomic.Int32
}

func (self *sidecarTestCoreThreadSource) open(ctx context.Context, agentId string, runId string) (*sidecarThreadStart, func(), error) {
	id, err := sidecar.ParseId(agentId)
	if err != nil {
		return nil, nil, err
	}
	start, end, err := openSidecarHarnessThread(self.harness, id)
	if err == nil {
		self.openedCount.Add(1)
	}
	return start, end, err
}

func (self *sidecarTestCoreThreadSource) events(ctx context.Context, agentId string, after uint64, wait bool) (*sidecarThreadEvents, error) {
	eventWait := time.Duration(0)
	if wait {
		eventWait = time.Hour
	}
	return readSidecarHarnessThread(ctx, self.harness, agentId, after, eventWait)
}

func newSidecarTestCoreThreadApp(t *testing.T, source *sidecarTestCoreThreadSource, agentId string) *sidecarTestThreadApp {
	settings := defaultSidecarThreadSettings()
	view := newSidecarSessionThreadViewController(t.Context(), source, agentId, "", settings, defaultSidecarViewSettings(), defaultSidecarThreadListSettings(), nil)
	t.Cleanup(view.Close)
	return newSidecarTestThreadAppOf(t, view)
}

// Waits until is holds of what the app shows.
func (self *sidecarTestThreadApp) until(t *testing.T, what string, is func() bool) {
	t.Helper()
	for deadline := time.Now().Add(sidecarHarnessTestTimeout); ; time.Sleep(time.Millisecond) {
		if func() bool {
			self.app.lock.Lock()
			defer self.app.lock.Unlock()
			return is()
		}() {
			return
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("%s: %q", what, self.lines())
		}
	}
}

// Two turns with a call between, told as they go to one thread, and read by another
// from the run's journal: both show the same text and nothing of what is the
// model's alone.
func TestSidecarThreadOfARealRunIsItsJournals(t *testing.T) {
	tool := sidecarHarnessTestKeepFalseTool{}
	world := newSidecarHarnessTestWorld(t, &sidecar.HarnessArgs{Tools: map[string]*sidecar.HarnessToolSpec{
		tool.Name(): {Name: tool.Name(), Profiles: []sidecar.HarnessProfile{sidecar.HarnessProfileLocal}, BuiltIn: true,
			New: func(harness *sidecar.Harness) (sidecar.HarnessTool, error) { return tool, nil }},
	}}, true)
	agentId, err := world.view.NewAgent(`{"model":"` + sidecarHarnessTestModel + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	source := &sidecarTestCoreThreadSource{sidecarTestThread: newSidecarTestThread(t), harness: world.harness}
	live := newSidecarTestCoreThreadApp(t, source, agentId)
	live.Start()
	// this record is filled only later, so a prompt sent before that is in neither
	live.until(t, "the thread is open", func() bool { return source.openedCount.Load() == 1 })
	want := []string{}
	turn := func(prompt string, answers ...string) {
		t.Helper()
		if err := world.view.Prompt(agentId, prompt); err != nil {
			t.Fatal(err)
		}
		want = append(append(want, "user "+prompt), answers...)
		live.until(t, "the live thread", func() bool { return slices.Equal(live.messages(), want) && !live.GetSnapshot().Running })
	}
	world.router.script(sidecarHarnessTestToolCall("call_1", tool.Name(), `{"query":"limiter"}`), sidecarHarnessTestText("Found ", "three."),
		sidecarHarnessTestText("Gladly."))
	turn("search", "tool call_1", "answer Found three.")
	turn("thanks", "answer Gladly.")

	runId := live.GetSnapshot().RunId
	func() {
		world.journal.stateLock.Lock()
		defer world.journal.stateLock.Unlock()
		for i, node := range world.journal.nodes {
			item, err := node.Entry.Json()
			if err != nil {
				t.Fatal(err)
			}
			seq := uint64(i + 1)
			source.runNodes[runId] = append(source.runNodes[runId], &sidecarThreadNode{seq: seq, entryId: fmt.Sprintf("entry-%d", i), partsSeq: seq,
				nodeId: fmt.Sprintf("node-%d", i), untrusted: node.Untrusted, item: item, parts: map[string]*sidecarThreadNodePart{}})
		}
	}()
	later := newSidecarTestCoreThreadApp(t, source, agentId)
	later.Start()
	later.until(t, "the thread opened later", func() bool { return slices.Equal(later.messages(), want) })
	// the controllers go on telling while this reads: a row itself is never written to
	rowOf := func(app *sidecarTestThreadApp, kind string) (*SidecarThreadRow, string) {
		app.app.lock.Lock()
		defer app.app.lock.Unlock()
		row := app.holder.rows[slices.IndexFunc(app.holder.rows, func(row *SidecarThreadRow) bool { return row.Kind == kind })]
		return row, app.holder.texts[row.Key]
	}
	for _, app := range []*sidecarTestThreadApp{live, later} {
		prompt, _ := rowOf(app, SidecarThreadUser)
		if call, text := rowOf(app, SidecarThreadTool); !prompt.Person || prompt.Untrusted || !call.Untrusted ||
			call.Tool.State != SidecarThreadToolDone || call.Tool.Summary != "limiter" || !call.Tool.CanReadOutput || text != "3 results" {
			t.Errorf("the prompt is %+v and the call %+v with %q", *prompt, *call.Tool, text)
		}
	}
	// both go on with the next turn, the one from the record and the one from the events
	world.router.script(sidecarHarnessTestText("Bye."))
	turn("bye", "answer Bye.")
	later.until(t, "the later thread goes on", func() bool { return slices.Equal(later.messages(), want) })
}

// An app that notes when each letter reached it.
type sidecarTestThreadClockApp struct {
	view    *SidecarSessionThreadViewController
	version int64
	onText  func(byteCount int)
}

func (self *sidecarTestThreadClockApp) ThreadChanged() {
	snapshot := self.view.GetSnapshotSince(self.version)
	self.version = snapshot.Version
	for _, edit := range snapshot.Texts.getAll() {
		// one row, whose text only grows
		if !edit.Drop {
			self.onText(len(edit.Text))
		}
	}
}

// How long a letter takes from the core's Emit to the thread's listener while 200
// agents write and one is watched: 300 deltas a second in it, 30 in each other. All
// of it arrives. The time is asserted where SIDECAR_PERF_IDLE=1 says that nothing
// else runs.
func TestSidecarThreadPerfDeltaDelay(t *testing.T) {
	const agentCount, deltaCount, digits = 200, 900, 8
	world := newSidecarHarnessTestWorld(t, nil, true)
	agentId, err := world.view.NewAgent(`{"model":"` + sidecarHarnessTestModel + `"}`)
	if err != nil {
		t.Fatal(err)
	}
	watched, err := sidecar.ParseId(agentId)
	if err != nil {
		t.Fatal(err)
	}
	source := &sidecarTestCoreThreadSource{sidecarTestThread: newSidecarTestThread(t), harness: world.harness}
	view := newSidecarSessionThreadViewController(t.Context(), source, agentId, "", defaultSidecarThreadSettings(), defaultSidecarViewSettings(),
		defaultSidecarThreadListSettings(), nil)
	defer view.Close()
	stateLock := sync.Mutex{}
	sent := make([]time.Time, deltaCount)
	delays := []time.Duration{}
	calls, seen := 0, 0
	done := make(chan struct{})
	app := &sidecarTestThreadClockApp{view: view, onText: func(byteCount int) {
		now := time.Now()
		stateLock.Lock()
		defer stateLock.Unlock()
		calls += 1
		for range byteCount / digits {
			delays = append(delays, now.Sub(sent[seen]))
			seen += 1
		}
		if seen == deltaCount {
			close(done)
		}
	}}
	defer view.AddListener(app).Close()
	// as each answer does, this one comes in a turn, which a thread that opens a moment late begins with
	sidecarHarnessPerfEmit(t, world.harness, watched, sidecar.NewHarnessEvent(sidecar.HarnessEventTurnStart))
	view.Start()
	others := []sidecar.Id{}
	for range agentCount - 1 {
		others = append(others, sidecar.NewId())
	}
	before := runtime.MemStats{}
	runtime.ReadMemStats(&before)
	started := time.Now()
	for i := range deltaCount {
		time.Sleep(time.Until(started.Add(time.Duration(i) * time.Second / 300)))
		func() {
			stateLock.Lock()
			defer stateLock.Unlock()
			sent[i] = time.Now()
		}()
		sidecarHarnessPerfEmit(t, world.harness, watched, sidecarHarnessPerfDelta(fmt.Sprintf("%0*d", digits, i)))
		for j := i % 10; j < len(others); j += 10 {
			sidecarHarnessPerfEmit(t, world.harness, others[j], sidecarHarnessPerfDelta("some words of text "))
		}
	}
	select {
	case <-done:
	case <-time.After(sidecarHarnessTestTimeout):
		t.Fatalf("%d of %d deltas are shown", seen, deltaCount)
	}
	after := runtime.MemStats{}
	runtime.ReadMemStats(&after)
	slices.Sort(delays)
	at := func(share float64) time.Duration { return delays[int(share*float64(len(delays)-1))] }
	bound := time.Second/time.Duration(sidecar.DefaultHarnessSettings().EventRate) + time.Second/60
	t.Logf("delay p50 %s, p95 %s, p99 %s, most %s, bound %s; %d calls, %d allocations, %d bytes for %d deltas", at(0.5), at(0.95), at(0.99), at(1), bound,
		calls, after.Mallocs-before.Mallocs, after.TotalAlloc-before.TotalAlloc, deltaCount+deltaCount*(agentCount-1)/10)
	if os.Getenv("SIDECAR_PERF_IDLE") == "1" && bound < at(0.99) {
		t.Errorf("the 99th percentile %s is over %s", at(0.99), bound)
	}
	text := strings.Builder{}
	for _, edit := range view.GetSnapshot().Texts.getAll() {
		text.WriteString(edit.Text)
	}
	for i := range deltaCount {
		if !strings.HasPrefix(text.String()[i*digits:], fmt.Sprintf("%0*d", digits, i)) {
			t.Fatalf("letter %d is out of its place", i)
		}
	}
}

// The shapes the core gives its events, read back: an id that the core nests, or a
// member it names otherwise, would be missed in silence.
func TestSidecarThreadReadsTheCoresOwnEvents(t *testing.T) {
	approvalId, agentId, runId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	reset := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	live := foldSidecarThread(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"send_mail"}`)
	for _, event := range []*sidecar.HarnessEvent{
		sidecar.NewHarnessApprovalPendingEvent(&sidecar.HarnessApprovalPending{ApprovalId: approvalId, Kind: "send", Text: "send it", Tainted: true}),
		sidecar.NewHarnessWaitEvent(&sidecar.HarnessWaitRecord{Id: 3, Phase: sidecar.HarnessWaitPhaseStart, Row: "K-1", Cause: "provider", On: "model-a",
			RunId: runId, CallId: "c1", Started: reset, Deadline: reset.Add(time.Minute)}),
		sidecar.NewHarnessUiRequestEvent(&sidecar.HarnessUiRequest{Id: "u1", Method: sidecar.HarnessUiConfirm, Message: "Continue?", TimeoutMs: 5000}),
	} {
		event.Agent, event.Seq = agentId.String(), 1
		encoded, err := event.Json()
		if err != nil {
			t.Fatal(err)
		}
		foldSidecarThreadOn(live, string(encoded))
	}
	parked, err := json.Marshal(map[string]any{"type": sidecar.HarnessEventCallParked,
		"parked": &sidecar.HarnessParkedCall{Id: sidecar.NewId(), RunId: runId, AgentId: agentId, CallId: "c1", ToolName: "send_mail", ApprovalId: approvalId, WaitingOn: "the person"}})
	if err != nil {
		t.Fatal(err)
	}
	facts := foldSidecarThreadOn(live, string(parked)).facts
	if len(facts.waiting) != 2 || facts.waiting[0].Approval.Text != "send it" || !facts.waiting[0].Approval.Parked || facts.waiting[0].Approval.CallId != "c1" ||
		facts.waiting[1].Request.Message != "Continue?" || facts.waiting[1].Request.TimeoutMillis != 5000 {
		t.Errorf("%d wait", len(facts.waiting))
	}
	if len(facts.waits) != 1 || facts.waits[0].On != "model-a" || facts.waits[0].CallId != "c1" || facts.waits[0].DeadlineMillis != reset.Add(time.Minute).UnixMilli() {
		t.Errorf("%d waits", len(facts.waits))
	}
	if tool := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool; tool.State != SidecarThreadToolParked || tool.ParkedOn != "the person" || tool.ApprovalId != approvalId.String() {
		t.Errorf("the call is %+v", *tool)
	}
}

// A call that a person refused says so on a thread that opens later too: the core's own words for it are in the call's
// result, live and in the record. Words that only look like them, or that came with success, are the tool's.
func TestSidecarThreadRefusedCallSaysSo(t *testing.T) {
	approvalId := sidecar.NewId().String()
	refused := sidecar.ErrHarnessApprovalRefused.Error()
	for _, test := range []struct {
		text       string
		isError    bool
		untrusted  bool
		outcome    string
		approvalId string
	}{
		{text: refused + ": approval " + approvalId + " is " + string(sidecar.ApprovalStatusDenied), isError: true, outcome: "denied", approvalId: approvalId},
		// the same words from outside, as a tool that isn't the harness's own fails with
		{text: refused + ": approval " + approvalId + " is " + string(sidecar.ApprovalStatusDenied), isError: true, untrusted: true},
		{text: refused + ": approval " + approvalId + " is " + string(sidecar.ApprovalStatusExpired), isError: true, outcome: "expired", approvalId: approvalId},
		{text: refused + ": approval " + approvalId + " is " + string(sidecar.ApprovalStatusCancelled), isError: true, outcome: "withdrawn", approvalId: approvalId},
		{text: fmt.Errorf("%w: %w", sidecar.ErrHarnessApprovalRefused, sidecar.ErrApprovalDenied).Error(), isError: true, outcome: "denied"},
		{text: fmt.Errorf("%w: %w", sidecar.ErrHarnessApprovalRefused, sidecar.ErrApprovalCancelled).Error(), isError: true, outcome: "withdrawn"},
		{text: refused + ": approval " + approvalId + " is " + string(sidecar.ApprovalStatusDenied)},
		{text: "exit 1\n" + refused + ": approval " + approvalId + " is denied", isError: true},
		{text: refused + ": approval " + approvalId + " is denied\nand more", isError: true},
	} {
		content, err := json.Marshal([]map[string]string{{"type": "text", "text": test.text}})
		if err != nil {
			t.Fatal(err)
		}
		live := foldSidecarThread(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"send_mail"}`,
			fmt.Sprintf(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"send_mail","isError":%t,"result":{"content":%s}}`, test.isError, content))
		if tool := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool; tool.ParkedOutcome != "" || tool.ApprovalId != "" {
			t.Errorf("before it is known who said %q it is %+v", test.text, *tool)
		}
		foldSidecarThreadOn(live, fmt.Sprintf(`{"type":"message_end","entry":"0000000a","untrusted":%t,"message":{"role":"toolResult","toolCallId":"c1",
			"toolName":"send_mail","isError":%t,"content":%s}}`, test.untrusted, test.isError, content))
		if tool := sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool; tool.ParkedOutcome != test.outcome || tool.ApprovalId != test.approvalId {
			t.Errorf("%q, untrusted %t, is %+v", test.text, test.untrusted, *tool)
		}
	}
}
