//go:build !ios_extension && !js

package sdk

// Programs()'s answers the apps decode (testdata/app/programs; AN-4, AN-134): List with each row's status object, and
// the v1 status objects Status answers and Subscribe sends, over the root's ProgramList on fixed sources, so the app's
// decoder (android's ProgramsJson) is tested against the sdk's own bytes. Regenerate with -update-app-goldens.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// An id from its text, failing the test where it is none.
func testAppProgramsId(t *testing.T, text string) sidecar.Id {
	t.Helper()
	id, err := sidecar.ParseId(text)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// The goldens' world: four programs with fixed ids, each showing one of the row's states.
//
//	Repo migration  running on this device, its entry's plan 1 of 2 steps, working, one approval waiting
//	Weekly report   a favorite with no run seen
//	Support mail    its entry on another device, idle since five minutes, no plan reported
//	Nightly review  its last run on this device stopped at 12 of 20
type testAppPrograms struct {
	world     *testProgramsWorld
	migration sidecar.Id
	weekly    sidecar.Id
	support   sidecar.Id
	nightly   sidecar.Id
}

func newTestAppPrograms(t *testing.T) *testAppPrograms {
	world := newTestProgramsWorld()
	world.self = testAppProgramsId(t, "00000000-0000-4000-8000-0000000000a1")
	desk := testAppProgramsId(t, "00000000-0000-4000-8000-0000000000a2")
	programs := &testAppPrograms{
		world:     world,
		migration: testAppProgramsId(t, "00000000-0000-4000-8000-000000000101"),
		weekly:    testAppProgramsId(t, "00000000-0000-4000-8000-000000000102"),
		support:   testAppProgramsId(t, "00000000-0000-4000-8000-000000000103"),
		nightly:   testAppProgramsId(t, "00000000-0000-4000-8000-000000000104"),
	}
	add := func(id sidecar.Id, entryId string, name string, favorite bool, entry string) {
		program := &sidecar.Program{Id: id, Kind: sidecar.ProgramKindPrompt, Name: name, Trusted: true, Favorite: favorite,
			Description: "A program of the goldens.", Entry: entry,
			Agents: []sidecar.ProgramAgent{{Spec: sidecar.HarnessAgentSpec{Name: entry, Model: "example-model",
				Profile: sidecar.HarnessProfileLocal, Instructions: "SECRET-INSTRUCTIONS"}, Role: entry + " role"}}}
		world.versions = append(world.versions, &sidecar.ProgramVersion{Program: program,
			EntryId: testAppProgramsId(t, entryId)})
	}
	add(programs.migration, "00000000-0000-4000-8000-000000000201", "Repo migration", false, "migrator")
	add(programs.weekly, "00000000-0000-4000-8000-000000000202", "Weekly report", true, "writer")
	add(programs.support, "00000000-0000-4000-8000-000000000203", "Support mail", false, "triage")
	add(programs.nightly, "00000000-0000-4000-8000-000000000204", "Nightly review", false, "reviewer")

	steps := func(done int64, open int64, total int64) *sidecar.AgentWorkProgress {
		fraction := float64(done) / float64(total)
		return &sidecar.AgentWorkProgress{Kind: sidecar.AgentWorkProgressSteps, Goal: "Migrate the repos", Done: done,
			Open: open, Total: total, Fraction: &fraction, Source: "agent", Updated: world.now.Add(-time.Minute)}
	}
	measured := func(agentId string, runId string, name string, program sidecar.Id, running bool, busy sidecar.AgentState,
		progress *sidecar.AgentWorkProgress, lastActive time.Time, attention []sidecar.AgentWorkAttention) {
		agent, run := testAppProgramsId(t, agentId), testAppProgramsId(t, runId)
		world.local = append(world.local, &sidecar.ProgramLocalAgent{
			AgentId: agent, Name: name, Program: program, Model: "example-model", Running: running, Abort: func() {},
			RunId: run,
			Measured: &sidecar.AgentWorkMember{AgentId: agent, RunId: run, ScopeRunId: run, DeviceId: world.self,
				Reachable: true, Running: running, Busy: busy, Activity: "running go test", LastActive: lastActive,
				Attention: attention, Progress: progress},
		})
	}
	measured("00000000-0000-4000-8000-000000000301", "00000000-0000-4000-8000-000000000401", "migrator",
		programs.migration, true, sidecar.AgentStateWorking, steps(1, 1, 2), world.now,
		[]sidecar.AgentWorkAttention{{Kind: sidecar.AgentWorkAttentionApproval, Id: "approval:1",
			At: world.now.Add(-2 * time.Minute)}})
	stopped := steps(12, 8, 20)
	stopped.Goal = "Review the night's changes"
	outcome := sidecar.AgentWorkOutcomeStopped
	stopped.Ended = &outcome
	measured("00000000-0000-4000-8000-000000000304", "00000000-0000-4000-8000-000000000404", "reviewer",
		programs.nightly, false, sidecar.AgentStateIdle, stopped, world.now.Add(-time.Hour), nil)
	world.agents = append(world.agents, &sidecar.ProgramListAgent{
		Name: "triage", AgentId: testAppProgramsId(t, "00000000-0000-4000-8000-000000000303"), SidecarId: desk,
		Host: "desk2", Model: "example-model", Program: programs.support, Started: world.now.Add(-time.Hour),
		State: sidecar.AgentStateIdle, StatusTime: world.now.Add(-5 * time.Minute),
		RunId: testAppProgramsId(t, "00000000-0000-4000-8000-000000000403"),
	})
	return programs
}

// List with each row's status, as the app's program list (T13) reads it.
func TestAppProgramsListGolden(t *testing.T) {
	programs := newTestAppPrograms(t)
	wrapper := programs.world.wrapper()
	listJson, err := wrapper.List(`{"status":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Programs List with status", "testdata/app/programs/list-status.json", listJson)
	// without status, no row carries one
	plainJson, err := wrapper.List("")
	if err != nil {
		t.Fatal(err)
	}
	if plainJson == listJson || testAppProgramsRowsCarry(t, plainJson, "status") {
		t.Errorf("List without status answered rows with one: %s", plainJson)
	}
}

// Each program's status object, as Status answers it and Subscribe sends it.
func TestAppProgramsStatusGolden(t *testing.T) {
	programs := newTestAppPrograms(t)
	wrapper := programs.world.wrapper()
	for _, golden := range []struct {
		program sidecar.Id
		file    string
	}{
		{program: programs.migration, file: "testdata/app/programs/status-working.json"},
		{program: programs.weekly, file: "testdata/app/programs/status-no-runs.json"},
		{program: programs.support, file: "testdata/app/programs/status-idle-elsewhere.json"},
		{program: programs.nightly, file: "testdata/app/programs/status-stopped.json"},
	} {
		statusJson, err := wrapper.Status(golden.program.String())
		if err != nil {
			t.Fatal(err)
		}
		checkAppGolden(t, "Programs Status", golden.file, statusJson)
	}
}

// Whether any row of a list answer carries key.
func testAppProgramsRowsCarry(t *testing.T, listJson string, key string) bool {
	t.Helper()
	view := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(listJson), &view); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"running", "scheduled", "favorites", "recent", "all"} {
		rows := []map[string]json.RawMessage{}
		if err := json.Unmarshal(view[part], &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if _, ok := row[key]; ok {
				return true
			}
		}
	}
	return false
}
