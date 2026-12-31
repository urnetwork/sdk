//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The history a test says, in place of the core's.
type testSessionsHistory struct {
	sidecarHarnessStorage

	runs      []*sidecar.SessionRunSize
	runsErr   error
	found     *sidecar.SessionSearchResult
	planned   *sidecar.SessionContinuePlan
	planErr   error
	continued *sidecar.SessionContinued
	specs     []sidecar.SessionContinueSpec
}

func (self *testSessionsHistory) ContinuePlan(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinuePlan, error) {
	self.specs = append(self.specs, *spec)
	return self.planned, self.planErr
}

func (self *testSessionsHistory) Continue(ctx context.Context, spec *sidecar.SessionContinueSpec) (*sidecar.SessionContinued, error) {
	self.specs = append(self.specs, *spec)
	return self.continued, nil
}

func (self *testSessionsHistory) Runs(ctx context.Context, filter *sidecar.SessionSizesFilter) (*sidecar.SessionSizes, error) {
	return &sidecar.SessionSizes{Runs: self.runs}, self.runsErr
}

func (self *testSessionsHistory) SearchRuns(ctx context.Context, filter *sidecar.SessionSearchFilter) (*sidecar.SessionSearchResult, error) {
	return self.found, nil
}

func newTestSessionsHarnessSource(t *testing.T, history sidecarHarnessHistory) *sidecarSessionsHarnessSource {
	harness := &SidecarHarness{args: &sidecarComputeArgs{ctx: t.Context()}, history: history}
	return &sidecarSessionsHarnessSource{harness: sidecarSessionsHarnessOf(&Sidecar{openedHarness: harness}, nil)}
}

func TestSidecarSessionsSourceNeedsTheBotsHarness(t *testing.T) {
	source := newSidecarSessionsSource(&Sidecar{}, nil)
	_, err := source.read(t.Context())
	var readError *sidecarReadError
	if !errors.As(err, &readError) || readError.state != SidecarReadUnavailable || readError.id != SidecarSessionErrorNoHarness {
		t.Fatalf("with no harness: %v", err)
	}
}

// An app that runs the sidecar itself opens a joined session's files, and one attached to ur daemon does not.
func TestSidecarSessionsSourceSaysWhereJoinedFilesOpen(t *testing.T) {
	if newSidecarSessionsSource(&Sidecar{local: &sidecar.Sidecar{}}, nil).joinedFilesElsewhere() {
		t.Error("an app with its own sidecar says that the files are elsewhere")
	}
	if !newSidecarSessionsSource(&Sidecar{remote: &sidecarRemoteBackend{}}, nil).joinedFilesElsewhere() {
		t.Error("an app attached to ur says that it opens the files")
	}
}

func TestSidecarSessionsSourceReadsRuns(t *testing.T) {
	id := func(n int) sidecar.Id {
		return sidecar.Id{15: byte(n)}
	}
	before := id(8)
	held := "device:" + id(3).String()
	history := &testSessionsHistory{runs: []*sidecar.SessionRunSize{
		{RunId: id(1), WriterSidecarId: id(2), AgentLabel: "limiter\u202e-fix\nnow", LastMillis: 5, ContinuesRunId: &before, ClaimKnown: true},
		{RunId: id(4), WriterSidecarId: id(2), ClaimKnown: true, ClaimedBy: []string{"device:" + idDigitsOf(id(3).String())}},
		// none of these proves anything
		{RunId: id(5), ClaimedBy: []string{held}},
		{RunId: id(6), ClaimKnown: true, ClaimedBy: []string{held, held}},
		{RunId: id(7), ClaimKnown: true, ClaimedBy: []string{"studio"}, HelperOfRunId: &before},
		// nothing is left of the one, and something of the other
		{RunId: id(9), NodeCount: 2, BlobCount: 1, ErasedCount: 3},
		{RunId: id(10), NodeCount: 2, BlobCount: 1, ErasedCount: 2},
		{},
		nil,
	}}
	runs, err := sidecarSessionRunsOf(&sidecar.SessionSizes{Runs: history.runs}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 6 || runs[5].runId != id(10).String() {
		t.Fatalf("%d runs of nine are named", len(runs))
	}
	first := runs[0]
	if first.runId != id(1).String() || first.deviceId != id(2).String() || first.continuesRunId != before.String() || first.lastMillis != 5 ||
		!first.claimKnown || first.holder != "" || strings.ContainsAny(first.label, "\n\u202e") {
		t.Errorf("the first run: %+v", first)
	}
	// 0 is only what the record does not list
	if second := runs[1]; !second.claimKnown || second.holder != held || second.lastMillis != 1 {
		t.Errorf("a held run: %+v", second)
	}
	if first.helper || !runs[4].helper {
		t.Errorf("whose helper a run is: %t, %t", first.helper, runs[4].helper)
	}
	for _, run := range runs[2:] {
		if run.claimKnown || run.holder != "" {
			t.Errorf("a claim that proves nothing: %+v", run)
		}
	}
}

func TestSidecarSessionsSourceReadsASearch(t *testing.T) {
	agentId := sidecar.Id{1}
	result := &sidecar.SessionSearchResult{Runs: []*sidecar.SessionRunSize{
		{RunId: sidecar.Id{2}, AgentId: &agentId, FilePaths: []string{"notes/a", "/etc/a", "../x", "ur://net/repo@topic/b"}},
		{RunId: sidecar.Id{3}, FilePaths: []string{"notes/a", "ur://net/repo/a"}},
	}}
	found := sidecarSessionsFoundOf(result)
	if found.partial || found.unavailable || len(found.matches) != 2 ||
		!slices.Equal(found.matches[0].files, []SidecarSessionFile{{Path: "notes/a", AgentId: agentId.String()}, {Path: "ur://net/repo@topic/b"}}) ||
		!slices.Equal(found.matches[1].files, []SidecarSessionFile{{Path: "ur://net/repo/a"}}) {
		t.Fatalf("the search: %+v", *found)
	}
	for _, incomplete := range []*sidecar.SessionSearchIncomplete{
		{StoppedEarly: true}, {NotSearched: []sidecar.Id{{2}}}, {PartiallySearched: []sidecar.Id{{2}}},
	} {
		result.Incomplete = incomplete
		if found := sidecarSessionsFoundOf(result); !found.partial || found.unavailable {
			t.Errorf("%+v is read as %+v", *incomplete, *found)
		}
	}
	result.Incomplete = &sidecar.SessionSearchIncomplete{HistoryUnavailable: true}
	if !sidecarSessionsFoundOf(result).unavailable {
		t.Error("a history that cannot be searched is not said")
	}
	result.Incomplete = nil
	result.Runs = append(result.Runs, &sidecar.SessionRunSize{})
	if !sidecarSessionsFoundOf(result).partial {
		t.Error("a result that cannot be read is said to be complete")
	}
}

func TestSidecarSessionsSourcePlansAndContinues(t *testing.T) {
	runId, writerId := sidecar.Id{1}, sidecar.Id{2}
	history := &testSessionsHistory{
		planned: &sidecar.SessionContinuePlan{RunId: runId, WriterSidecarId: writerId, Model: "m2\n", PreviousModel: "m1", PreviousModelHere: true,
			Tainted: true, PrunedPartCount: 1, LiveUnknown: "in English"},
		continued: &sidecar.SessionContinued{AgentId: sidecar.Id{3}, NewRunId: sidecar.Id{4}},
	}
	source := newTestSessionsHarnessSource(t, history)
	plan, err := source.plan(t.Context(), sidecarSessionStart{runId: runId.String()}, "m2")
	if err != nil {
		t.Fatal(err)
	}
	expected := sidecarSessionPlan{runId: runId.String(), deviceId: writerId.String(), model: "m2", oldModel: "m1", oldModelHere: true,
		tainted: true, cut: true, liveUnknown: true}
	if *plan != expected {
		t.Errorf("the plan is %+v", *plan)
	}
	if agentId, err := source.continueRun(t.Context(), sidecarSessionStart{runId: runId.String()}, "m2"); err != nil || agentId != (sidecar.Id{3}).String() {
		t.Errorf("it goes on as %q, %v", agentId, err)
	}
	for _, spec := range history.specs {
		if spec.RunId != runId || spec.Act != sidecar.SessionContinueActContinue || spec.Model != "m2" || spec.At != "" || spec.Enclave != "" || spec.Confirmed != nil {
			t.Errorf("the core was asked %+v", spec)
		}
	}
	for _, runId := range []string{"", "not an id", (sidecar.Id{}).String()} {
		if _, err := source.plan(t.Context(), sidecarSessionStart{runId: runId}, ""); err == nil {
			t.Errorf("run %q is planned", runId)
		}
	}
	for coreErr, id := range map[error]string{
		sidecar.ErrSessionContinueLive: SidecarSessionErrorLive, sidecar.ErrSessionContinueUnheld: SidecarSessionErrorNotHeld,
		sidecar.ErrSessionContinueRefused: SidecarSessionErrorContext, sidecar.ErrSessionContinueInvalid: "",
	} {
		history.planErr = fmt.Errorf("around: %w", coreErr)
		if _, err := source.plan(t.Context(), sidecarSessionStart{runId: runId.String()}, ""); err == nil || sidecarErrorIdOf(err) != id {
			t.Errorf("%v is %q", coreErr, sidecarErrorIdOf(err))
		}
	}
}

// Of all that the harness says, only the messages of the one agent on the one device are read.
func TestSidecarSessionHarnessListener(t *testing.T) {
	const holder, agentId = "device:x", "agent"
	said := []string{}
	listener := &sidecarSessionHarnessListener{
		holder:           holder,
		agentId:          agentId,
		messageCharCount: 8,
		receive: func(message *sidecarSessionMessage) {
			if message == nil {
				said = append(said, "end")
				return
			}
			said = append(said, fmt.Sprintf("%d %t %s", message.sequence, message.person, message.text))
		},
	}
	say := func(from string, agent string, eventType string, seq int, rest string) {
		if !json.Valid([]byte("{" + rest + "}")) {
			t.Fatalf("not json: %s", rest)
		}
		listener.OnEvent(fmt.Sprintf(`{"type":%q,"agent":%q,"seq":%d,"enclave":%q,%s}`, eventType, agent, seq, from, rest))
	}
	const user = `"message":{"role":"user","content":"hello"}`
	const answer = `"message":{"role":"assistant","content":[{"type":"thinking","thinking":"no","text":"no"},{"type":"text","text":"on"},{"type":"text","text":"e"}]}`
	say(holder, agentId, "message_start", 1, user)
	say(holder, agentId, "message_end", 2, answer)
	say(holder, agentId, "message_end", 3, `"message":{"role":"assistant","content":"012345678\u202e9é"}`)
	// not whole yet, or twice
	say(holder, agentId, "message_start", 4, answer)
	say(holder, agentId, "message_end", 4, user)
	say(holder, agentId, "message_update", 4, `"assistantMessageEvent":{"type":"text_delta","delta":"x"}`)
	// others
	say(holder, "other", "message_start", 5, user)
	say("device:y", agentId, "message_start", 5, user)
	say("", agentId, "message_start", 5, user)
	say(holder, agentId, "message_start", 0, user)
	listener.OnEvent("not json")
	const detached = `"mode":"session","harness":"device:x","state":"detached"`
	say("device:y", agentId, "attach_status", 0, detached)
	say(holder, "other", "attach_status", 0, detached)
	say(holder, agentId, "attach_status", 0, `"mode":"session","harness":"device:x","state":"reconnecting"`)
	say(holder, agentId, "attach_status", 0, detached)
	expected := []string{"1 true hello", "2 false one", "3 false 3456789é", "end"}
	for i := range said {
		// what a direction mark is drawn as is the core's to say
		said[i] = strings.ReplaceAll(said[i], "\u202e", "")
	}
	if len(said) != len(expected) || said[0] != expected[0] || said[1] != expected[1] || said[3] != expected[3] {
		t.Fatalf("it said %q", said)
	}
	if text := strings.TrimPrefix(said[2], "3 false "); len([]rune(text)) != 8 || !strings.HasSuffix(text, "9é") {
		t.Errorf("a long message ends with %q", text)
	}
}
