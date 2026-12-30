//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A page of testProgramPage with change made.
func testProgramPageWith(t *testing.T, change func(page map[string]any)) *SidecarProgramPage {
	t.Helper()
	page := testProgramPage()
	change(page)
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	return newSidecarProgramPage(encoded, testProgramId(1), time.Now())
}

// Each of the core's refusals becomes one sentence and one way out, the same from this
// device and through its daemon. A sentence never lacks what it names, and a code this
// version doesn't know is a run that did not start.
func TestProgramRunRefusalHasASentenceAndAWay(t *testing.T) {
	now := time.Now()
	page := testProgramPageWith(t, func(page map[string]any) {})
	places := []*SidecarProgramRunPlace{{Key: "build-box", Name: "build-box"}}
	refusal := func(reasonId string, wayId string) SidecarProgramRunRefusal {
		return SidecarProgramRunRefusal{ReasonId: reasonId, WayId: wayId}
	}
	with := func(refusal SidecarProgramRunRefusal, set func(refusal *SidecarProgramRunRefusal)) SidecarProgramRunRefusal {
		set(&refusal)
		return refusal
	}
	for _, c := range []struct {
		name    string
		refused sidecar.ProgramRunRefusedError
		places  []*SidecarProgramRunPlace
		want    SidecarProgramRunRefusal
	}{
		{"input", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedInput, Input: "topic"}, nil,
			with(refusal("input", "inputs"), func(refusal *SidecarProgramRunRefusal) { refusal.Input = "topic" })},
		{"an input the page has not", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedInput, Input: "other"}, nil,
			with(refusal("failed", ""), func(refusal *SidecarProgramRunRefusal) { refusal.Input = "other" })},
		{"nothing", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedNothing}, nil, refusal("nothing", "")},
		{"profile with an enclave", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedProfile, Agent: "writer"}, places,
			with(refusal("profile", "place"), func(refusal *SidecarProgramRunRefusal) { refusal.Agent = "writer" })},
		{"profile with none", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedProfile, Agent: "writer"}, nil,
			with(refusal("profile", "enclave"), func(refusal *SidecarProgramRunRefusal) { refusal.Agent = "writer" })},
		{"profile in an enclave", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedProfile, Agent: "writer", Place: "build-box"}, places,
			with(refusal("profile_here", "place"), func(refusal *SidecarProgramRunRefusal) {
				refusal.Agent, refusal.Place = "writer", "build-box"
			})},
		{"model of the first agent", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedModel, Agent: "writer", Model: "large"}, nil,
			with(refusal("model", "model"), func(refusal *SidecarProgramRunRefusal) { refusal.Agent, refusal.Model = "writer", "large" })},
		{"model of another", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedModel, Agent: "reader", Model: "large"}, nil,
			with(refusal("model", "models"), func(refusal *SidecarProgramRunRefusal) { refusal.Agent, refusal.Model = "reader", "large" })},
		{"a model nobody named", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedModel, Agent: "writer"}, nil,
			with(refusal("failed", ""), func(refusal *SidecarProgramRunRefusal) { refusal.Agent = "writer" })},
		{"disclosure", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedDisclosure, Agent: "writer", Model: "large", DisclosureId: "models:tiers"}, nil,
			with(refusal("disclosure", "disclosure"), func(refusal *SidecarProgramRunRefusal) {
				refusal.Agent, refusal.Model, refusal.DisclosureId, refusal.NeedsTiers = "writer", "large", "models:tiers", true
			})},
		{"disclosure of a company", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedDisclosure, Agent: "writer", Model: "large", DisclosureId: "inference:example"}, nil,
			with(refusal("disclosure", "disclosure"), func(refusal *SidecarProgramRunRefusal) {
				refusal.Agent, refusal.Model, refusal.DisclosureId = "writer", "large", "inference:example"
			})},
		{"tools", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedTools, Agent: "writer", Model: "large"}, nil,
			with(refusal("tools", "model"), func(refusal *SidecarProgramRunRefusal) { refusal.Agent, refusal.Model = "writer", "large" })},
		{"limits that don't read", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedCeilings, Agent: "writer"}, nil,
			with(refusal("failed", ""), func(refusal *SidecarProgramRunRefusal) { refusal.Agent = "writer" })},
		{"place", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedPlace, Place: "build-box"}, places,
			with(refusal("place", "place"), func(refusal *SidecarProgramRunRefusal) { refusal.Place = "build-box" })},
		{"a skill's place", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedSkillPlace, Place: "build-box"}, places,
			with(refusal("place_of_skill", "place"), func(refusal *SidecarProgramRunRefusal) { refusal.Place = "build-box" })},
		{"tier", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedTier, Place: "build-box"}, places,
			with(refusal("tier", "place"), func(refusal *SidecarProgramRunRefusal) { refusal.Place = "build-box" })},
		{"changed", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedChanged, Place: "build-box"}, places,
			with(refusal("changed", ""), func(refusal *SidecarProgramRunRefusal) { refusal.Place = "build-box" })},
		{"unsure", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedUnsure, Place: "build-box"}, places,
			with(refusal("unsure", ""), func(refusal *SidecarProgramRunRefusal) { refusal.Place = "build-box" })},
		{"an import on a page that is none", sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedImport, Import: "folding"}, nil, refusal("failed", "")},
		{"a later code", sidecar.ProgramRunRefusedError{Code: "a_later_code", Agent: "writer"}, nil,
			with(refusal("failed", ""), func(refusal *SidecarProgramRunRefusal) { refusal.Agent = "writer" })},
	} {
		refused := c.refused
		crossed := newSidecarControlError(&sidecar.DaemonRpcError{Code: -32000, Message: refused.Error(), Data: &sidecar.DaemonRpcErrorData{ProgramRun: &refused}})
		for from, err := range map[string]error{"here": fmt.Errorf("run: %w", &refused), "the daemon": sidecarProgramRunError(crossed, true)} {
			got := newSidecarProgramRunRefusal(err, page, time.Time{}, c.places, now)
			if got == nil || *got != c.want {
				t.Errorf("%s from %s: %+v", c.name, from, got)
			}
		}
	}
	imported := testProgramPageWith(t, func(page map[string]any) { page["program"].(map[string]any)["kind"] = "import" })
	got := newSidecarProgramRunRefusal(&sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedImport, Import: "Report"}, imported, time.Time{}, nil, now)
	connect.AssertEqual(t, refusal("import", "import"), *got)
}

// Only an answer says that nothing started. A call that may have left and was not
// answered may have started; one that never left, and one the core refused, did not. The
// browser's key has a sentence of its own.
func TestProgramRunThatWasNotAnswered(t *testing.T) {
	now := time.Now()
	page := testProgramPageWith(t, func(page map[string]any) {})
	for _, c := range []struct {
		name   string
		err    error
		remote bool
		due    time.Time
		want   string
	}{
		{"the session ended", errors.New("read: closed"), true, time.Time{}, "unsure"},
		{"no answer in time", context.DeadlineExceeded, true, time.Time{}, "unsure"},
		{"the daemon gave up waiting", &sidecarControlError{Code: sidecarControlCodeTimeout, Message: "timeout"}, true, time.Time{}, "unsure"},
		{"an answer nobody can read", errSidecarProgramsRequest, true, time.Time{}, "unsure"},
		{"never sent", errSidecarRemoteNotSent, true, time.Time{}, "failed"},
		{"no core", errSidecarProgramsNoCore, true, time.Time{}, "failed"},
		{"refused", &sidecarControlError{Code: -32000, Message: "no"}, true, time.Time{}, "failed"},
		{"here", errors.New("the store is closed"), false, time.Time{}, "failed"},
		{"the time passed", &sidecarControlError{Code: -32000, Message: "no"}, true, now.Add(-time.Second), "due"},
	} {
		got := newSidecarProgramRunRefusal(sidecarProgramRunError(c.err, c.remote), page, c.due, nil, now)
		if got == nil || got.ReasonId != c.want {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if got := newSidecarProgramRunRefusal(sidecarProgramRunError(errSidecarPresenceNoSigner, true), page, time.Time{}, nil, now); got != nil {
		t.Errorf("the browser's key: %+v", got)
	}
}

// The enclaves that a run can be asked for: those that answer now and take work, none
// that a skill has for itself, and never a device.
func TestProgramRunPlacesAreEnclavesThatAnswer(t *testing.T) {
	row := func(key string, kind string, status string) *SidecarHarnessRow {
		return &SidecarHarnessRow{Key: key, Kind: kind, Status: status, Agents: NewSidecarHarnessAgentRowList()}
	}
	off, denied := row("enclave:off", SidecarHarnessEnclave, SidecarHarnessReady), row("enclave:denied", SidecarHarnessEnclave, SidecarHarnessReady)
	off.TierOff, denied.DeniedBy = true, "network"
	places := sidecarProgramRunPlaces([]*SidecarHarnessRow{
		row("enclave:build-box", SidecarHarnessEnclave, SidecarHarnessReady), row("enclave:busy", SidecarHarnessEnclave, SidecarHarnessWorking),
		row("enclave:asleep", SidecarHarnessEnclave, "offline"), row("device:"+testProgramId(30), SidecarHarnessDevice, SidecarHarnessReady),
		row("enclave:../x", SidecarHarnessEnclave, SidecarHarnessReady), row("enclave:Folding", SidecarHarnessEnclave, SidecarHarnessReady), off, denied,
	}, sidecarProgramImportNames([]byte(`{"all":[{"kind":"import","name":"Folding"},{"kind":"import","name":"Folding"},{"kind":"prompt","name":"busy"}]}`)))
	keys := []string{}
	for _, place := range places {
		keys = append(keys, place.Key)
	}
	connect.AssertEqual(t, []string{"build-box", "busy"}, keys)
	for _, c := range []struct{ place, want string }{
		{"", `{"goal":"review"}`},
		{"build-box", `{"enclave":"build-box","inputs":{"goal":"review"}}`},
	} {
		request, err := sidecarProgramRunRequest(map[string]string{"goal": "review"}, c.place)
		if err != nil || request != c.want {
			t.Errorf("%q: %s, %v", c.place, request, err)
		}
		inputs, enclave, err := sidecarProgramRunInputs(request)
		if err != nil || enclave != c.place || len(inputs) != 1 || inputs["goal"] != "review" {
			t.Errorf("%q is read as %v in %q, %v", c.place, inputs, enclave, err)
		}
	}
}

// A run is started where the person chose, once. A refused input is marked until it is
// changed, and a place that can't be reached leaves the form as it was, for another.
func TestProgramRunFormChoosesAPlace(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestProgramSource()
		source.placesNow = []*SidecarProgramRunPlace{{Key: "build-box", Name: "build-box"}}
		app := newTestProgramApp(t, ownerCtx, source)
		defer app.vc.Close()
		app.vc.Start()
		app.settle()
		app.vc.OpenRun()
		app.vc.SetInput("topic", "Rivers")
		app.vc.SetInput("day", "2026-12-24")
		app.vc.SetDueAtMillis(time.Now().Add(time.Hour).UnixMilli())
		snapshot := app.settle()
		connect.AssertEqual(t, 2, snapshot.Form.Places.Len())
		connect.AssertEqual(t, SidecarProgramRunPlace{This: true}, *snapshot.Form.Places.Get(0))
		connect.AssertEqual(t, []bool{true, true}, []bool{snapshot.Form.CanRunBy, snapshot.Form.CanStart})

		app.vc.PickPlace("elsewhere")
		connect.AssertEqual(t, "", app.settle().Form.PlaceKey)
		app.vc.PickPlace("build-box")
		snapshot = app.settle()
		connect.AssertEqual(t, "build-box", snapshot.Form.PlaceKey)
		// an enclave's run has the program's own deadline
		connect.AssertEqual(t, []bool{false, true}, []bool{snapshot.Form.CanRunBy, snapshot.Form.CanStart})
		connect.AssertEqual(t, int64(0), snapshot.Form.DueAtMillis)

		source.set(func(source *testProgramSource) {
			source.actErr = &sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedInput, Input: "topic"}
		})
		app.vc.StartRun()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramActRun, snapshot.Failed)
		connect.AssertEqual(t, SidecarProgramRunRefusedInput, snapshot.Refusal.ReasonId)
		connect.AssertEqual(t, []bool{false, false, true}, []bool{snapshot.Form.CanStart, snapshot.Form.Inputs.Get(0).Fits, snapshot.Form.Inputs.Get(1).Fits})
		app.vc.SetInput("topic", "Lakes")
		snapshot = app.settle()
		connect.AssertEqual(t, true, snapshot.Refusal == nil && snapshot.Failed == "" && snapshot.Form.CanStart)

		source.set(func(source *testProgramSource) {
			source.actErr = &sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedPlace, Place: "build-box"}
		})
		app.vc.StartRun()
		snapshot = app.settle()
		connect.AssertEqual(t, SidecarProgramRunRefusal{ReasonId: SidecarProgramRunRefusedPlace, WayId: SidecarProgramRunWayPlace, Place: "build-box"}, *snapshot.Refusal)
		source.set(func(source *testProgramSource) { source.actErr = nil })
		app.vc.PickPlace("")
		connect.AssertEqual(t, true, app.settle().Refusal == nil)
		app.vc.StartRun()
		snapshot = app.settle()
		connect.AssertEqual(t, testProgramId(77), snapshot.StartedRunId)
		connect.AssertEqual(t, SidecarProgramSheetNone, snapshot.Sheet)
		runs := []string{}
		for _, call := range source.called() {
			if len(call) > 4 && call[:4] == "run " {
				runs = append(runs, call)
			}
		}
		connect.AssertEqual(t, []string{
			`run {"day":"2026-12-24","topic":"Rivers"} in build-box`,
			`run {"day":"2026-12-24","topic":"Lakes"} in build-box`,
			`run {"day":"2026-12-24","topic":"Lakes"}`,
		}, runs)
	})
}

// A skill's import is talked to on its own page: this one offers no run, no stop, no
// schedule and no trust, whatever the core's answer says.
func TestProgramPageOfAnImportLeadsToItsOwn(t *testing.T) {
	page := testProgramPageWith(t, func(page map[string]any) {
		page["program"].(map[string]any)["kind"] = "import"
		page["program"].(map[string]any)["name"] = "Folding"
	})
	connect.AssertEqual(t, "Folding", page.ImportName)
	connect.AssertEqual(t, []bool{false, false, false, false, false, false, false},
		[]bool{page.CanRun, page.CanStop, page.CanSchedule, page.CanTrust, page.CanRefine, page.CanRunBy, page.Row.CanStop})
	connect.AssertEqual(t, "", testProgramPageWith(t, func(page map[string]any) {}).ImportName)
}

// A run that waits for the page of the privacy tiers: its refusal goes once the page is
// accepted, also while the program's page was hidden. What the person gave stays, and
// the run starts only as they ask again.
func TestProgramRunRefusalEndsWithTheTiersPage(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestProgramSource()
			source.tiers = make(chan struct{})
			source.actErr = &sidecar.ProgramRunRefusedError{Code: sidecar.ProgramRunRefusedDisclosure, Agent: "writer", Model: "large", DisclosureId: sidecar.ComputeDisclosureIdModelTiers}
			app := newTestProgramApp(t, ownerCtx, source)
			defer app.vc.Close()
			app.vc.Start()
			app.settle()
			app.vc.OpenRun()
			app.vc.SetInput("topic", "Rivers")
			app.vc.SetInput("day", "2026-12-24")
			app.vc.StartRun()
			snapshot := app.settle()
			connect.AssertEqual(t, true, snapshot.Refusal != nil && snapshot.Refusal.NeedsTiers && snapshot.Failed == SidecarProgramActRun)

			if hidden {
				app.vc.Stop()
				app.settle()
			}
			source.set(func(source *testProgramSource) { source.actErr = nil })
			close(source.tiers)
			app.settle()
			if hidden {
				app.vc.Start()
			}
			snapshot = app.settle()
			connect.AssertEqual(t, true, snapshot.Refusal == nil && snapshot.Failed == "" && snapshot.Sheet == SidecarProgramSheetRun && snapshot.Form.CanStart)
			connect.AssertEqual(t, "Rivers", snapshot.Form.Inputs.Get(0).Value)
			run := `run {"day":"2026-12-24","topic":"Rivers"}`
			runs := func() (count int) {
				for _, call := range source.called() {
					if call == run {
						count += 1
					}
				}
				return count
			}
			connect.AssertEqual(t, []any{1, ""}, []any{runs(), snapshot.StartedRunId})
			app.vc.StartRun()
			connect.AssertEqual(t, testProgramId(77), app.settle().StartedRunId)
			connect.AssertEqual(t, 2, runs())
		})
	}
}
