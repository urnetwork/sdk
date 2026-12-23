//go:build !ios_extension && !js

// What a run's live text costs from the core's Emit to an app's listener, and what is lost on the way: with a listener that
// stands still while two hundred agents write, with sessions of 100 to 50,000 entries behind one delta, and the delay of
// each letter. The counts are asserted. The times are logged, and asserted against one event tick and one 60 Hz frame
// where SIDECAR_PERF_IDLE=1 says that nothing else runs. All data is synthetic.

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The delta of text, as the loop emits one.
func sidecarHarnessPerfDelta(text string) *sidecar.HarnessEvent {
	return sidecar.NewHarnessMessageUpdateEvent(nil, &sidecar.HarnessAssistantMessageEvent{
		Type:  sidecar.HarnessAssistantEventTextDelta,
		Delta: text,
	})
}

// A finished answer, as the loop emits one.
func sidecarHarnessPerfEnd(text string) *sidecar.HarnessEvent {
	return sidecar.NewHarnessMessageEndEvent(sidecar.NewHarnessPiAssistantMessage(&sidecar.HarnessPiAssistant{
		Content:     []*sidecar.HarnessPiBlock{sidecar.NewHarnessPiTextBlock(text)},
		Api:         sidecar.HarnessPiApi,
		Provider:    "local",
		Model:       "local-test-model-high",
		StopReason:  sidecar.HarnessPiStopStop,
		TimestampMs: 1_800_000_000_000,
	}))
}

// Calls on with each event it hears.
type sidecarHarnessPerfListener struct {
	on func(agentId string, eventType string, delta string)
}

func (self *sidecarHarnessPerfListener) OnEvent(eventJson string) {
	event := struct {
		Type                  string `json:"type"`
		Agent                 string `json:"agent"`
		AssistantMessageEvent struct {
			Delta string `json:"delta"`
		} `json:"assistantMessageEvent"`
	}{}
	if json.Unmarshal([]byte(eventJson), &event) == nil {
		self.on(event.Agent, event.Type, event.AssistantMessageEvent.Delta)
	}
}

// A view on the real clock over a harness whose settings change edits first.
func newSidecarHarnessPerfView(t *testing.T, change func(settings *sidecar.HarnessSettings)) (*sidecar.Harness, *SidecarHarness) {
	t.Helper()
	settings := sidecar.DefaultHarnessSettings()
	if change != nil {
		change(settings)
	}
	world := newSidecarHarnessTestWorld(t, &sidecar.HarnessArgs{Settings: settings}, true)
	host := &sidecarHarnessHost{workspaceDirectory: world.directory, foreground: true}
	return world.harness, newSidecarHarnessOver(&sidecarComputeArgs{ctx: context.Background()}, world.harness, host, nil)
}

func sidecarHarnessPerfEmit(t testing.TB, harness *sidecar.Harness, agentId sidecar.Id, event *sidecar.HarnessEvent) {
	if err := harness.Emit(agentId, event); err != nil {
		t.Fatal(err)
	}
}

// Two hundred agents write while the app's listener stands still: when it goes on it hears every letter of each, in order.
func TestSidecarHarnessPerfAHeldListenerLosesNoText(t *testing.T) {
	const agentCount, deltaCount = 200, 64
	// every delta reaches the queue, as a longer hold would bring as many
	harness, view := newSidecarHarnessPerfView(t, func(settings *sidecar.HarnessSettings) { settings.EventRate = 0 })
	gate := make(chan struct{})
	settled := make(chan struct{})
	agentTexts := map[string]*strings.Builder{}
	once := sync.Once{}
	settledCount, calls := 0, 0
	sub := view.AddListener(&sidecarHarnessPerfListener{on: func(agentId string, eventType string, delta string) {
		once.Do(func() { <-gate })
		calls += 1
		if agentTexts[agentId] == nil {
			agentTexts[agentId] = &strings.Builder{}
		}
		agentTexts[agentId].WriteString(delta)
		if eventType == string(sidecar.HarnessEventAgentSettled) {
			if settledCount += 1; settledCount == agentCount {
				close(settled)
			}
		}
	}})
	defer sub.Close()
	agentIds := []sidecar.Id{}
	for range agentCount {
		agentIds = append(agentIds, sidecar.NewId())
	}
	want := &strings.Builder{}
	for i := range deltaCount {
		text := fmt.Sprintf("word %d ", i)
		want.WriteString(text)
		for _, agentId := range agentIds {
			sidecarHarnessPerfEmit(t, harness, agentId, sidecarHarnessPerfDelta(text))
		}
		// a subscriber of the core takes them as they come
		time.Sleep(time.Millisecond)
	}
	for _, agentId := range agentIds {
		sidecarHarnessPerfEmit(t, harness, agentId, sidecar.NewHarnessEvent(sidecar.HarnessEventAgentSettled))
	}
	close(gate)
	select {
	case <-settled:
	case <-time.After(sidecarHarnessTestTimeout):
		t.Fatal("the agents did not settle")
	}
	lostBytes, wrongCount := 0, 0
	for _, agentId := range agentIds {
		if text := agentTexts[agentId.String()].String(); text != want.String() {
			wrongCount += 1
			lostBytes += want.Len() - len(text)
		}
	}
	t.Logf("%d agents, %d deltas, %d calls: %d bytes lost of %d", agentCount, agentCount*deltaCount, calls, lostBytes, agentCount*want.Len())
	if wrongCount != 0 {
		t.Errorf("%d agents' texts are not whole", wrongCount)
	}
}

// One delta costs the same after 100 entries and after 50,000, from Emit to the listener.
func TestSidecarHarnessPerfDeltaCostIsFlat(t *testing.T) {
	entryAllocs := map[int]int64{}
	for _, entryCount := range []int{100, 5000, 50000} {
		harness, view := newSidecarHarnessPerfView(t, func(settings *sidecar.HarnessSettings) { settings.EventRate = 0 })
		agentId := sidecar.NewId()
		heard := make(chan struct{}, 1)
		sub := view.AddListener(&sidecarHarnessPerfListener{on: func(string, string, string) { heard <- struct{}{} }})
		for range entryCount {
			sidecarHarnessPerfEmit(t, harness, agentId, sidecarHarnessPerfEnd("an earlier answer of the session"))
			<-heard
		}
		result := testing.Benchmark(func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				sidecarHarnessPerfEmit(b, harness, agentId, sidecarHarnessPerfDelta("some words of text "))
				<-heard
			}
		})
		entryAllocs[entryCount] = result.AllocsPerOp()
		t.Logf("entries=%d %s %s", entryCount, result, result.MemString())
		sub.Close()
	}
	if entryAllocs[100]*11 < entryAllocs[50000]*10 {
		t.Errorf("allocations of a delta by entries before it: %v", entryAllocs)
	}
}

// How long a letter takes from Emit to the listener while two hundred agents write and one is read: 300 deltas a second
// in it, 30 in each other.
func TestSidecarHarnessPerfDeltaDelay(t *testing.T) {
	const agentCount, deltaCount, digits = 200, 900, 8
	harness, view := newSidecarHarnessPerfView(t, nil)
	watched := sidecar.NewId()
	stateLock := sync.Mutex{}
	sent := make([]time.Time, deltaCount)
	delays := []time.Duration{}
	seen := 0
	done := make(chan struct{})
	sub := view.AddListener(&sidecarHarnessPerfListener{on: func(agentId string, eventType string, delta string) {
		if agentId != watched.String() {
			return
		}
		now := time.Now()
		stateLock.Lock()
		defer stateLock.Unlock()
		for range len(delta) / digits {
			delays = append(delays, now.Sub(sent[seen]))
			seen += 1
		}
		if seen == deltaCount {
			close(done)
		}
	}})
	defer sub.Close()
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
		sidecarHarnessPerfEmit(t, harness, watched, sidecarHarnessPerfDelta(fmt.Sprintf("%0*d", digits, i)))
		for j := i % 10; j < len(others); j += 10 {
			sidecarHarnessPerfEmit(t, harness, others[j], sidecarHarnessPerfDelta("some words of text "))
		}
	}
	select {
	case <-done:
	case <-time.After(sidecarHarnessTestTimeout):
		t.Fatalf("%d of %d deltas heard", seen, deltaCount)
	}
	after := runtime.MemStats{}
	runtime.ReadMemStats(&after)
	slices.Sort(delays)
	at := func(share float64) time.Duration { return delays[int(share*float64(len(delays)-1))] }
	bound := time.Second/time.Duration(sidecar.DefaultHarnessSettings().EventRate) + time.Second/60
	t.Logf("delay p50 %s, p95 %s, p99 %s, most %s, bound %s; %d allocations, %d bytes for %d deltas", at(0.5), at(0.95), at(0.99), at(1), bound,
		after.Mallocs-before.Mallocs, after.TotalAlloc-before.TotalAlloc, deltaCount+deltaCount*(agentCount-1)/10)
	if os.Getenv("SIDECAR_PERF_IDLE") == "1" && bound < at(0.99) {
		t.Errorf("the 99th percentile %s is over %s", at(0.99), bound)
	}
}
