//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

const sidecarTestTuningDevice = "device:20000000-0000-4000-8000-000000000002"

// Another computer of the person behind the link that this device opens to it.
// Safe for concurrent use.
type sidecarTestTuningThere struct {
	lock sync.Mutex
	// each operation, and for the tuning's its method and params
	made []string
	// by method, as its answer or as the refusal's id
	answers  map[string]string
	refusals map[string]string
	openErr  error
	callErr  error
	revision uint64
	// what the roster says of it
	reach string
	state string
}

func (self *sidecarTestTuningThere) set(change func(there *sidecarTestTuningThere)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *sidecarTestTuningThere) take() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	made := self.made
	self.made = nil
	return made
}

func (self *sidecarTestTuningThere) call(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if operation == "list" {
		// asked only for why a call failed
		return &sidecar.HarnessRemoteReply{List: &sidecar.RemoteHarnessList{Harnesses: []*sidecar.RemoteHarnessListEntry{{Id: sidecarTestTuningDevice, Reach: self.reach, State: self.state}}}}, nil
	}
	if operation != sidecar.HarnessRemoteTune {
		self.made = append(self.made, operation)
		if operation == "manage" {
			if self.openErr != nil {
				return nil, self.openErr
			}
			return &sidecar.HarnessRemoteReply{View: "a-view"}, nil
		}
		return &sidecar.HarnessRemoteReply{}, nil
	}
	call := body.(*sidecar.HarnessTuneCall)
	self.made = append(self.made, fmt.Sprintf("%s %s", call.Method, call.Params))
	if self.callErr != nil {
		return nil, self.callErr
	}
	reply := &sidecar.HarnessTuneReply{Refusal: self.refusals[call.Method]}
	switch {
	case reply.Refusal != "":
	case call.Method == tuning.MethodStatus:
		reply.Answer = json.RawMessage(fmt.Sprintf(`{"revision":%d,"tunings":[]}`, self.revision))
	default:
		reply.Answer = json.RawMessage(self.answers[call.Method])
	}
	return &sidecar.HarnessRemoteReply{Tune: reply}, nil
}

func newSidecarTestTuningThere(ctx context.Context) (*sidecarTestTuningThere, *sidecarTestTuning, *sidecarTuningThere) {
	there := &sidecarTestTuningThere{revision: 1, reach: "allowed", state: "reachable", refusals: map[string]string{}, answers: map[string]string{
		tuning.MethodModels:   `[{"model":"engy-glm-5.2","provider":"engy","pays":"balance"},{"model":"workkey-llama","provider":"workkey","pays":"key"},null]`,
		tuning.MethodEstimate: `{"subject":{"model":"engy-glm-5.2","counting":"charged"},"estimate":{"likely_runs":240,"most_runs":528}}`,
		tuning.MethodStart:    `{}`, tuning.MethodGo: `{}`, tuning.MethodStop: `{}`,
		tuning.MethodRow: `{"model":"engy-glm-5.2","row":{"tuning":"an-id","settings":{"effort":"low","guards":false}}}`,
	}}
	own := newSidecarTestTuning()
	caller := &sidecarHarnessCaller{ctx: ctx, clock: sidecar.RealClock{}, call: there.call, open: there.call}
	source := newSidecarTuningThere(own, sidecarTestTuningDevice, func() (*sidecarHarnessCaller, error) { return caller, nil }, defaultSidecarTuningThereSettings())
	return there, own, source
}

// What a page shows of the tuning that newSidecarTestTuningThere has.
func sidecarTestTuningShown() *tuning.Params {
	return &tuning.Params{Id: "an-id", Model: sidecarTestTunedModel, Row: &sidecar.HarnessTunedRow{
		TuningId: "an-id", Settings: sidecar.HarnessTunedSettings{Effort: "low", Guards: sidecar.HarnessSwitchOff},
	}}
}

func checkSidecarTestMade(t *testing.T, there *sidecarTestTuningThere, want ...string) {
	t.Helper()
	if made := there.take(); !slices.Equal(made, want) {
		t.Fatalf("made %q, want %q", made, want)
	}
}

// Each ask goes over a link of its own where no page follows the tunings, and is
// made once. A start names its tuning, so that one whose answer was lost is found
// again. What was found there is put into use here.
func TestSidecarTuningThereCalls(t *testing.T) {
	ctx := t.Context()
	there, own, source := newSidecarTestTuningThere(ctx)
	estimate, err := source.estimate(ctx, sidecarTestTunedModel)
	if err != nil || estimate.Estimate.MostRuns != 528 {
		t.Fatalf("%+v, %v", estimate, err)
	}
	checkSidecarTestMade(t, there, "manage", `tune.estimate {"model":"engy-glm-5.2"}`, "unmanage")
	limits := &tuning.Params{Model: sidecarTestTunedModel, Limit: &tuning.Limit{NanoUsd: 8}, Shown: &tuning.Limit{NanoUsd: 9, Runs: 528}}
	there.set(func(there *sidecarTestTuningThere) { there.callErr = errors.New("the link ended") })
	var readError *sidecarReadError
	if err := source.act(ctx, tuning.MethodStart, limits); !errors.As(err, &readError) || readError.id != SidecarThreadLinkNotAnswering {
		t.Fatal(err)
	}
	made := there.take()
	if len(made) != 3 || made[2] != "unmanage" {
		t.Fatalf("a start whose answer was lost: %q", made)
	}
	started := &tuning.Params{}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(made[1], "tune.start ")), started); err != nil {
		t.Fatal(err)
	}
	if id, err := sidecar.ParseId(started.Id); err != nil || id == (sidecar.Id{}) || *started.Limit != *limits.Limit || *started.Shown != *limits.Shown || limits.Id != "" {
		t.Fatalf("%+v, %v", started, err)
	}
	there.set(func(there *sidecarTestTuningThere) { there.callErr = nil })
	if err := source.act(ctx, tuning.MethodUse, sidecarTestTuningShown()); err != nil {
		t.Fatal(err)
	}
	checkSidecarTestMade(t, there, "manage", `tune.row {"id":"an-id"}`, "unmanage")
	if err := source.act(ctx, tuning.MethodBack, &tuning.Params{Model: sidecarTestTunedModel}); err != nil {
		t.Fatal(err)
	}
	acts := own.made()
	if len(acts) != 2 || !strings.HasPrefix(acts[0], `tune.use {"model":"engy-glm-5.2","row":{`) || !strings.Contains(acts[0], `"tuning":"an-id"`) || !strings.Contains(acts[0], `"settings":{"effort":"low","guards":false}`) || acts[1] != `tune.back {"model":"engy-glm-5.2"}` {
		t.Fatalf("%q", acts)
	}
	// these stay on the computer that ran it
	if err := source.act(ctx, tuning.MethodForget, &tuning.Params{Id: "an-id"}); err == nil {
		t.Fatal("a tuning of another computer was removed")
	}
	if answer, err := source.send(ctx, &tuning.Params{Id: "an-id"}); err == nil {
		t.Fatalf("%+v", answer)
	}
	if file, err := source.file(ctx, "an-id", false); err == nil {
		t.Fatalf("%+v", file)
	}
	checkSidecarTestMade(t, there)
	if len(own.made()) != 2 {
		t.Fatalf("%q", own.made())
	}
}

// Only what the person was shown is put into use, whatever that computer answers.
func TestSidecarTuningThereUsesOnlyWhatWasShown(t *testing.T) {
	ctx := t.Context()
	there, own, source := newSidecarTestTuningThere(ctx)
	refused := func(params *tuning.Params, answer string) {
		t.Helper()
		there.set(func(there *sidecarTestTuningThere) { there.answers[tuning.MethodRow] = answer })
		var refusal *sidecarTuningRefusal
		if err := source.act(ctx, tuning.MethodUse, params); !errors.As(err, &refusal) || refusal.reason != SidecarTuningChanged || refusal.detail == "" {
			t.Fatalf("%s: %v", answer, err)
		}
		if acts := own.made(); len(acts) != 0 {
			t.Fatalf("%s: %q", answer, acts)
		}
	}
	shown := `{"model":"engy-glm-5.2","row":{"tuning":"an-id","settings":{"effort":"low","guards":false}}}`
	for _, answer := range []string{
		`{}`,
		`{"model":"engy-glm-5.2"}`,
		strings.Replace(shown, "engy-glm-5.2", "engy-kimi-k3", 1),
		strings.Replace(shown, "an-id", "another-id", 1),
		strings.Replace(shown, "low", "high", 1),
		strings.Replace(shown, `"effort":"low",`, "", 1),
		strings.Replace(shown, "false", "true", 1),
		strings.Replace(shown, "}}}", `,"fresh_retries":true}}}`, 1),
	} {
		if answer == shown {
			t.Fatal("an answer is as shown")
		}
		refused(sidecarTestTuningShown(), answer)
	}
	refused(&tuning.Params{Id: "an-id"}, shown)
	if err := source.act(ctx, tuning.MethodUse, sidecarTestTuningShown()); err != nil || len(own.made()) != 1 {
		t.Fatalf("%v, %q", err, own.made())
	}
}

// The person's settings are what this device has, which wrote them, for the
// models it knows. The others are as that computer has them.
func TestSidecarTuningThereShowsTheSettingsInUse(t *testing.T) {
	_, own, source := newSidecarTestTuningThere(t.Context())
	own.listed = []*tuning.ModelView{{Model: sidecarTestTunedModel, Tuned: sidecarTestTunedRow(sidecarTestTunedModel, "2026-12-24", "")}}
	views, err := source.models(t.Context())
	if err != nil || len(views) != 2 || views[0].Tuned == nil || views[0].Tuned.MeasuredOn != "2026-12-24" || views[0].Provider != "engy" || views[1].Tuned != nil {
		t.Fatalf("%+v, %v", views, err)
	}
	own.set(func(own *sidecarTestTuning) { own.listed, own.modelErr = nil, errors.New("locked") })
	if views, err := source.models(t.Context()); err != nil || len(views) != 2 {
		t.Fatalf("%+v, %v", views, err)
	}
}

// Why nothing came of it is told apart, and a person who declined to open their
// computer isn't asked again until they do something.
func TestSidecarTuningThereRefusals(t *testing.T) {
	ctx := t.Context()
	there, _, source := newSidecarTestTuningThere(ctx)
	for id, reason := range map[string]string{
		"busy": SidecarTuningBusy, "limit": SidecarTuningLimitInvalid, "estimate": SidecarTuningChanged, "state": SidecarTuningChanged,
		"unavailable": SidecarTuningFailed, "from_later": SidecarTuningChanged,
	} {
		there.set(func(there *sidecarTestTuningThere) { there.refusals[tuning.MethodGo] = id })
		var refusal *sidecarTuningRefusal
		if err := source.act(ctx, tuning.MethodGo, &tuning.Params{Id: "an-id"}); !errors.As(err, &refusal) || refusal.reason != reason || refusal.detail == "" {
			t.Fatalf("%s: %v", id, err)
		}
	}
	readAs := func(state string, id string) {
		t.Helper()
		var readError *sidecarReadError
		if _, err := source.models(ctx); !errors.As(err, &readError) || readError.state != state || readError.id != id {
			t.Fatalf("%+v, want %q %q", readError, state, id)
		}
	}
	there.set(func(there *sidecarTestTuningThere) {
		there.refusals[tuning.MethodModels] = sidecar.HarnessTuneRefusalNone
	})
	readAs(SidecarReadUnavailable, "")
	there.set(func(there *sidecarTestTuningThere) { there.callErr = sidecar.ErrHarnessTuneOutdated })
	readAs(SidecarReadUnavailable, SidecarTuningOldDevice)
	// as a daemon passes it on
	there.set(func(there *sidecarTestTuningThere) {
		there.callErr = &sidecarControlError{Message: sidecar.ErrHarnessTuneOutdated.Error()}
	})
	readAs(SidecarReadUnavailable, SidecarTuningOldDevice)
	there.set(func(there *sidecarTestTuningThere) {
		there.callErr, there.reach = sidecar.ErrHarnessRpcRefused, "denied"
	})
	readAs("", SidecarThreadLinkDenied)
	there.set(func(there *sidecarTestTuningThere) {
		there.callErr, there.reach, there.openErr = nil, "allowed", &sidecarReadError{id: SidecarThreadLinkDenied}
	})
	there.take()
	readAs("", SidecarThreadLinkDenied)
	readAs("", SidecarThreadLinkDenied)
	checkSidecarTestMade(t, there, "manage")
	source.again()
	readAs("", SidecarThreadLinkDenied)
	checkSidecarTestMade(t, there, "manage")
}

// The tunings are read over one link for as long as a page follows them, told
// once for each change, and once that the computer doesn't answer.
func TestSidecarTuningThereFollows(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		there, _, source := newSidecarTestTuningThere(ownerCtx)
		ctx, cancel := context.WithCancel(ownerCtx)
		told := []string{}
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			source.watch(ctx, func(status *tuning.StatusView) {
				if status == nil {
					told = append(told, "away")
					return
				}
				told = append(told, fmt.Sprint(status.Revision))
			})
		}()
		sidecarViewSettle()
		made := there.take()
		if len(made) < 1+6 || 1+8 < len(made) || made[0] != "manage" || made[1] != "tune.status {}" || made[2] != `tune.status {"after":1}` {
			t.Fatalf("in a minute: %q", made)
		}
		there.set(func(there *sidecarTestTuningThere) { there.revision = 2 })
		sidecarViewSettle()
		there.set(func(there *sidecarTestTuningThere) { there.callErr = errors.New("the link ended") })
		sidecarViewSettle()
		there.take()
		// it began again meanwhile, and counts its changes anew
		there.set(func(there *sidecarTestTuningThere) { there.callErr, there.revision = nil, 2 })
		sidecarViewSettle()
		if made := there.take(); len(made) < 2 || made[0] != "manage" || made[1] != "tune.status {}" {
			t.Fatalf("%q", made)
		}
		cancel()
		<-ended
		if made := there.take(); len(made) != 1 || made[0] != "unmanage" {
			t.Fatalf("as the page closed: %q", made)
		}
		if !slices.Equal(told, []string{"1", "2", "away", "2"}) {
			t.Fatalf("told %q", told)
		}
	})
}

// The person's other computers as a test holds them. Safe for concurrent use.
type sidecarTestTuningDevices struct {
	lock    sync.Mutex
	devices []*SidecarTuningDevice
	sources map[string]*sidecarTestTuning
}

func (self *sidecarTestTuningDevices) list(ctx context.Context) (*sidecarTuningDevicesAnswer, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return &sidecarTuningDevicesAnswer{devices: self.devices}, nil
}

func (self *sidecarTestTuningDevices) watch(changed func()) Sub {
	return newSub(func() {})
}

func (self *sidecarTestTuningDevices) source(deviceKey string) sidecarTuningSource {
	return self.sources[deviceKey]
}

func newSidecarTestTuningDevices() (*sidecarTestTuningDevices, *sidecarTestTuning) {
	desk := newSidecarTestTuning()
	return &sidecarTestTuningDevices{
		devices: []*SidecarTuningDevice{{Key: sidecarTestTuningDevice, Name: "desk"}},
		sources: map[string]*sidecarTestTuning{sidecarTestTuningDevice: desk},
	}, desk
}

// Another computer's page starts and goes on with what the person was shown of
// it, once it says which computer that is. It sends and removes nothing there.
func TestSidecarTuningPageOfAnotherComputer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		devices, desk := newSidecarTestTuningDevices()
		listed := devices.devices
		devices.devices = nil
		page := newSidecarTestTuningPage(t, ownerCtx, desk)
		page.showDevice(sidecarTestTuningDevice, devices)
		page.Start()
		page.settle()
		page.OpenStart()
		snapshot := page.settle()
		if snapshot.DeviceKey != sidecarTestTuningDevice || snapshot.CanOpenStart || snapshot.Start != nil {
			t.Fatalf("a start on a computer that the person can't tell: %+v", *snapshot)
		}
		page.Begin("6.50")
		page.settle()
		page.checkActs()
		devices.lock.Lock()
		devices.devices = listed
		devices.lock.Unlock()
		page.Refresh()
		page.settle()
		page.OpenStart()
		if snapshot = page.settle(); snapshot.DeviceName != "desk" || snapshot.Start == nil || !snapshot.Start.CanStart {
			t.Fatalf("%+v", *snapshot)
		}
		page.Begin("6.50")
		page.checkFailed("", "")
		start := `tune.start {"model":"engy-glm-5.2","limit":{"nano_usd":6500000000},"shown":{"nano_usd":11700000000,"runs":528}}`
		page.checkActs(start)
		id := sidecarTestTuningId.String()
		paused := sidecarTestTuningView(sidecarTestTuningId, tuning.StatePaused, func(view *tuning.View) {
			view.Pause, view.Left.MostNanoUsd, view.Left.MostRuns = tuning.PauseLimit, 3_000_000_000, 200
		})
		if snapshot = page.told(paused); snapshot.CanForget || !snapshot.CanGoOn {
			t.Fatalf("%+v", *snapshot)
		}
		// while it doesn't answer, nothing is agreed to
		page.do(func() { page.SidecarModelTuningViewController.told(nil) })
		if snapshot = page.settle(); !snapshot.Unreachable || snapshot.CanGoOn || snapshot.State != SidecarTuningPaused {
			t.Fatalf("%+v", *snapshot)
		}
		page.GoOn(id, "9")
		page.settle()
		page.checkActs(start)
		if snapshot = page.told(paused); snapshot.Unreachable || !snapshot.CanGoOn {
			t.Fatalf("%+v", *snapshot)
		}
		page.GoOn(id, "9")
		page.checkFailed("", "")
		page.Forget(id)
		goOn := `tune.go {"id":"` + id + `","limit":{"nano_usd":9000000000},"shown":{"nano_usd":3000000000,"runs":200}}`
		page.settle()
		page.checkActs(start, goOn)
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter))
		page.OpenSend(id)
		if snapshot = page.settle(); snapshot.Send != nil || snapshot.Result == nil || snapshot.Result.CanSend || snapshot.CanForget {
			t.Fatalf("%+v", *snapshot)
		}
		desk.set(func(desk *sidecarTestTuning) { desk.actErr = sidecarTuningRefusalOf("busy") })
		page.Use(id)
		page.checkFailed(SidecarTuningActUse, SidecarTuningBusy)
		desk.set(func(desk *sidecarTestTuning) {
			desk.actErr = &sidecarReadError{id: SidecarThreadLinkNotAnswering, cause: &sidecarControlError{Message: "refused"}}
		})
		page.Use(id)
		if snapshot = page.checkFailed(SidecarTuningActUse, SidecarTuningUnreachable); snapshot.FailedDetail != "" {
			t.Fatalf("%q", snapshot.FailedDetail)
		}
		// each time with the settings that the page shows
		used := &tuning.Params{}
		acts := desk.made()
		if err := json.Unmarshal([]byte(strings.TrimPrefix(acts[len(acts)-1], "tune.use ")), used); err != nil {
			t.Fatal(err)
		}
		shown := sidecar.HarnessTunedSettings{Effort: "low", Guards: sidecar.HarnessSwitchOff, FreshRetries: sidecar.HarnessSwitchOn}
		if len(acts) != 4 || used.Id != id || used.Model != sidecarTestTunedModel || used.Row == nil || used.Row.TuningId != id || used.Row.Settings != shown {
			t.Fatalf("%q", acts)
		}
		page.Close()
		page.app.checkGiven()
	})
}

// The list shows the models and tunings of the computer that was chosen, and of
// this device again after it.
func TestSidecarTuningListOfAnotherComputer(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.elsewhere = true
		source.listed = []*tuning.ModelView{{Model: "engy-glm-5.2", Provider: "engy", Pays: SidecarTuningPaysBalance, Tuned: sidecarTestTunedRow("engy-glm-5.2", "2026-12-20", "")}}
		devices, desk := newSidecarTestTuningDevices()
		desk.listed = []*tuning.ModelView{{Model: "local-small", Provider: "local", Pays: SidecarTuningPaysComputer}}
		page := newSidecarTestTuningList(t, ownerCtx, source, 50)
		page.offerDevices(devices)
		page.Start()
		snapshot := page.settle()
		if snapshot.RunsHere || snapshot.DeviceKey != "" || snapshot.Devices.Len() != 1 || snapshot.Devices.Get(0).Name != "desk" {
			t.Fatalf("%+v", *snapshot)
		}
		page.SetDevice("device:other")
		if snapshot = page.settle(); snapshot.DeviceKey != "" {
			t.Fatal("a computer that isn't listed was chosen")
		}
		page.SetDevice(sidecarTestTuningDevice)
		snapshot = page.settle()
		if !snapshot.RunsHere || snapshot.DeviceKey != sidecarTestTuningDevice || snapshot.DeviceName != "desk" || snapshot.Unreachable || len(page.rows) != 1 || page.rows[0].Key != "local-small" {
			t.Fatalf("%+v, %+v", *snapshot, page.rows)
		}
		page.SetDevice("")
		if snapshot = page.settle(); snapshot.RunsHere || snapshot.DeviceKey != "" || len(page.rows) != 1 || page.rows[0].Key != "engy-glm-5.2" {
			t.Fatalf("%+v, %+v", *snapshot, page.rows)
		}
		page.Close()
		page.app.checkGiven()
	})
}
