//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/bench/paired"
	"github.com/urnetwork/sidecar/tuning"
)

const sidecarTestTunedModel = "engy-glm-5.2"

// A computer's tunings that a test holds and changes. Safe for concurrent use.
type sidecarTestTuning struct {
	lock      sync.Mutex
	elsewhere bool
	away      bool
	view      *tuning.ModelView
	listed    []*tuning.ModelView
	status    *tuning.StatusView
	watches   []chan struct{}
	price     *tuning.EstimateView
	files     map[bool]*tuning.FileView
	answer    *sidecar.SupportSendAnswer
	modelErr  error
	actErr    error
	sendErr   error
	delay     time.Duration
	// each act as its method and params
	acts        []string
	modelCount  int
	modelsCount int
	fileCount   int
}

func newSidecarTestTuning() *sidecarTestTuning {
	return &sidecarTestTuning{
		view:   &tuning.ModelView{Model: sidecarTestTunedModel, Provider: "engy", Pays: SidecarTuningPaysBalance},
		status: &tuning.StatusView{Revision: 1},
		price: &tuning.EstimateView{
			Subject:  &tuning.Subject{Model: sidecarTestTunedModel, Counting: tuning.CountCharged},
			Estimate: &tuning.Estimate{LikelyRuns: 240, MostRuns: 528, LikelyNanoUsd: 5_300_000_000, MostNanoUsd: 11_700_000_000, LikelySeconds: 5400, MostSeconds: 11880, Limit: tuning.Limit{NanoUsd: 8_000_000_000}},
		},
		files: map[bool]*tuning.FileView{false: {Name: "tuning-glm-5.2.json", Text: "{}\n", Sha256: "aa", Summary: "4% better."}},
	}
}

func (self *sidecarTestTuning) set(change func(source *sidecarTestTuning)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

// The computer's tunings from now on, which whoever follows them hears.
func (self *sidecarTestTuning) tell(tunings ...*tuning.View) {
	self.set(func(source *sidecarTestTuning) {
		source.status = &tuning.StatusView{Revision: source.status.Revision + 1, Tunings: tunings}
		for _, watch := range source.watches {
			close(watch)
		}
		source.watches = nil
	})
}

func (self *sidecarTestTuning) runs() bool {
	return !self.elsewhere
}

func (self *sidecarTestTuning) pausesAway() bool {
	return self.away
}

func (self *sidecarTestTuning) again() {}

func (self *sidecarTestTuning) models(ctx context.Context) ([]*tuning.ModelView, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.modelsCount += 1
	return self.listed, self.modelErr
}

func (self *sidecarTestTuning) model(ctx context.Context, name string) (*tuning.ModelView, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.modelCount += 1
	return self.view, self.modelErr
}

func (self *sidecarTestTuning) watch(ctx context.Context, tell func(status *tuning.StatusView)) {
	if self.elsewhere {
		return
	}
	for ctx.Err() == nil {
		changed := make(chan struct{})
		var status *tuning.StatusView
		self.set(func(source *sidecarTestTuning) {
			status = source.status
			source.watches = append(source.watches, changed)
		})
		tell(status)
		select {
		case <-ctx.Done():
		case <-changed:
		}
	}
}

func (self *sidecarTestTuning) estimate(ctx context.Context, model string) (*tuning.EstimateView, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.price, nil
}

func (self *sidecarTestTuning) file(ctx context.Context, id string, withName bool) (*tuning.FileView, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.fileCount += 1
	return self.files[withName], nil
}

func (self *sidecarTestTuning) act(ctx context.Context, method string, params *tuning.Params) error {
	if err := sidecarViewWait(ctx, self.delay); err != nil {
		return err
	}
	content, err := json.Marshal(params)
	if err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.acts = append(self.acts, method+" "+string(content))
	return self.actErr
}

func (self *sidecarTestTuning) send(ctx context.Context, params *tuning.Params) (*sidecar.SupportSendAnswer, error) {
	if err := self.act(ctx, tuning.MethodSend, params); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.answer, self.sendErr
}

func (self *sidecarTestTuning) made() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.acts)
}

var (
	sidecarTestTuningId      = sidecar.Id{1}
	sidecarTestOtherTuningId = sidecar.Id{2}
)

func sidecarTestTuningView(id sidecar.Id, state tuning.State, change func(view *tuning.View)) *tuning.View {
	view := &tuning.View{Runs: 120, Tries: 122, SpentNanoUsd: 2_000_000_000, Record: tuning.Record{
		Id:      id,
		Subject: &tuning.Subject{Model: sidecarTestTunedModel, Provider: "engy", Kind: sidecar.InferCatalogKindDirect, Counting: tuning.CountCharged},
		Limit:   tuning.Limit{NanoUsd: 8_000_000_000},
		State:   state,
	}}
	if state != tuning.StateDone {
		view.Left = &tuning.Estimate{LikelyRuns: 120, LikelyNanoUsd: 2_600_000_000, MostNanoUsd: 5_150_000_000, LikelySeconds: 2700, Limit: tuning.Limit{NanoUsd: 4_000_000_000}}
	}
	if change != nil {
		change(view)
	}
	return view
}

// A result that solves as much for less, with the guards off at another effort.
func sidecarTestTuningBetter(view *tuning.View) {
	view.Result = &tuning.Result{
		Verdict: paired.Better,
		Release: &tuning.Side{Arm: tuning.Arm{Effort: "medium"}, Runs: 108, Passed: 80, Cost: 8_000, ElapsedMs: 8_000},
		Tuned: &tuning.Side{
			Arm:  tuning.Arm{Effort: "low", Settings: sidecar.HarnessTunedSettings{Guards: sidecar.HarnessSwitchOff, FreshRetries: sidecar.HarnessSwitchOn}},
			Runs: 108, Passed: 80, Cost: 6_000, ElapsedMs: 9_000,
		},
		Rounds:  3,
		Careful: []*tuning.Careful{{Kinds: []string{"planted", "unknown"}, Runs: 18, Release: 16, Tuned: 16}},
	}
}

// The model's page with an app that follows it.
type sidecarTestTuningPage struct {
	*SidecarModelTuningViewController
	t      *testing.T
	member *sidecarTestMember
	source *sidecarTestTuning
	app    *sidecarTestApp[SidecarModelTuningSnapshot]
}

func newSidecarTestTuningPage(t *testing.T, ownerCtx context.Context, source *sidecarTestTuning) *sidecarTestTuningPage {
	member := &sidecarTestMember{}
	self := &sidecarTestTuningPage{
		SidecarModelTuningViewController: newSidecarModelTuningViewController(ownerCtx, member, source, sidecarTestTunedModel+"-medium", defaultSidecarViewSettings()),
		t:                                t, member: member, source: source,
	}
	self.app = &sidecarTestApp[SidecarModelTuningSnapshot]{t: t, since: self.GetSnapshotSince, versionOf: func(snapshot *SidecarModelTuningSnapshot) int64 { return snapshot.Version }}
	self.AddListener(self)
	return self
}

func (self *sidecarTestTuningPage) ModelTuningChanged() {
	self.app.changed()
}

// The page as the app has it once all is quiet.
func (self *sidecarTestTuningPage) settle() *SidecarModelTuningSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	last, _ := self.app.lastSnapshot()
	return last
}

// The page after a tuning of its model came to this.
func (self *sidecarTestTuningPage) told(tunings ...*tuning.View) *SidecarModelTuningSnapshot {
	self.t.Helper()
	self.source.tell(tunings...)
	return self.settle()
}

func (self *sidecarTestTuningPage) checkActs(want ...string) {
	self.t.Helper()
	if got := self.source.made(); !slices.Equal(got, want) {
		self.t.Fatalf("made %q, want %q", got, want)
	}
}

func (self *sidecarTestTuningPage) checkFailed(act string, reason string) *SidecarModelTuningSnapshot {
	self.t.Helper()
	snapshot := self.settle()
	if snapshot.Act != "" || snapshot.FailedAct != act || snapshot.FailedReason != reason {
		self.t.Fatalf("act %q failed %q for %q, want %q for %q", snapshot.Act, snapshot.FailedAct, snapshot.FailedReason, act, reason)
	}
	return snapshot
}

// A guess looks no more exact than it is, and is never less than what it stands
// for.
func TestSidecarTuningGuesses(t *testing.T) {
	for amount, want := range map[uint64]int64{
		0: 0, 1: 10_000_000, 234_000_000: 240_000_000, 1_010_000_000: 1_100_000_000, 5_300_000_000: 5_300_000_000, 16_230_000_000: 17_000_000_000, math.MaxUint64: math.MaxInt64,
	} {
		if about := sidecarTuningAboutAmount(amount); about != want {
			t.Errorf("%d reads as %d, want %d", amount, about, want)
		}
	}
	for seconds, want := range map[int64]int64{-1: 0, 0: 0, 61: 120, 601: 1200, 5400: 5400, 7201: 3 * 3600, 48*3600 + 1: 72 * 3600} {
		if about := sidecarTuningAboutSeconds(seconds); about != want {
			t.Errorf("%d s read as %d, want %d", seconds, about, want)
		}
	}
}

// The form shows what a tuning costs before it starts, and starts with the limit
// that the person typed and no other.
func TestSidecarTuningStartsWithTheTypedLimit(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		snapshot := page.settle()
		if snapshot.State != SidecarTuningReady || !snapshot.CanOpenStart || snapshot.Start != nil || snapshot.Pays != SidecarTuningPaysBalance || snapshot.FullName != sidecarTestTunedModel {
			t.Fatalf("%+v", *snapshot)
		}
		// nothing starts before its cost was shown
		page.Begin("8")
		page.settle()
		page.checkActs()
		page.OpenStart()
		start := page.settle().Start
		if start == nil || start.Read.State != SidecarReadContent || !start.Charged || !start.Guess || !start.CanStart || start.Limit != 8_000_000_000 ||
			start.LikelyRuns != 240 || start.MostRuns != 528 || start.LikelyNanoUsd != 5_300_000_000 || start.MostNanoUsd != 12_000_000_000 || start.LikelySeconds != 5400 || start.MostSeconds != 4*3600 || start.LimitText != "8" {
			t.Fatalf("%+v", start)
		}
		for _, limit := range []string{"", "0", "-3", "eight", "1,50"} {
			page.Begin(limit)
			if snapshot := page.checkFailed(SidecarTuningActBegin, SidecarTuningLimitInvalid); snapshot.Start == nil {
				t.Fatal("the form closed over a limit that is none")
			}
		}
		page.checkActs()
		// two presses are one start
		page.source.set(func(source *sidecarTestTuning) { source.delay = time.Second })
		page.Begin("6.50")
		page.Begin("6.50")
		snapshot = page.checkFailed("", "")
		page.checkActs(`tune.start {"model":"engy-glm-5.2","limit":{"nano_usd":6500000000}}`)
		if snapshot.Start != nil {
			t.Fatal("the form is open after the start")
		}
		page.Close()
		page.app.checkGiven()
	})
}

// Where nothing is charged a limit is a number of runs, and a price that nobody
// knows starts nothing.
func TestSidecarTuningCountsInRunsOrNotAtAll(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.price = &tuning.EstimateView{Subject: &tuning.Subject{Model: sidecarTestTunedModel, Counting: tuning.CountWeights}, Estimate: &tuning.Estimate{LikelyRuns: 240, MeasuredRuns: 12, Limit: tuning.Limit{Runs: 360}}}
		page := newSidecarTestTuningPage(t, ownerCtx, source)
		page.Start()
		page.settle()
		page.OpenStart()
		if start := page.settle().Start; start.Charged || start.Guess || start.Limit != 360 || !start.CanStart {
			t.Fatalf("%+v", start)
		}
		page.Begin("2.5")
		page.checkFailed(SidecarTuningActBegin, SidecarTuningLimitInvalid)
		page.Begin("300")
		page.checkFailed("", "")
		page.checkActs(`tune.start {"model":"engy-glm-5.2","limit":{"runs":300}}`)
		source.set(func(source *sidecarTestTuning) {
			source.price = &tuning.EstimateView{Subject: &tuning.Subject{Model: sidecarTestTunedModel, Counting: tuning.CountEntered}, Estimate: &tuning.Estimate{LikelyRuns: 240, PriceUnknown: true}}
		})
		page.OpenStart()
		if start := page.settle().Start; start.CanStart {
			t.Fatalf("a tuning without a price can start: %+v", start)
		}
		page.Begin("10")
		page.settle()
		page.checkActs(`tune.start {"model":"engy-glm-5.2","limit":{"runs":300}}`)
		page.Close()
	})
}

// A running tuning shows how far it is, a paused one why, and it goes on with a
// limit above what it used.
func TestSidecarTuningShowsProgressAndPauses(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		id := sidecarTestTuningId.String()
		snapshot := page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, nil))
		if progress := snapshot.Progress; snapshot.State != SidecarTuningRunning || snapshot.CanOpenStart || snapshot.CanGoOn || snapshot.TuningId != id ||
			progress.Runs != 120 || progress.LikelyRuns != 120 || !progress.Charged || progress.Used != 2_000_000_000 || progress.Limit != 8_000_000_000 || progress.LikelyNanoUsd != 2_600_000_000 || progress.MostNanoUsd != 5_200_000_000 {
			t.Fatalf("%+v %+v", *snapshot, progress)
		}
		// a press on what is not there any more does nothing else
		page.StopTuning(sidecarTestOtherTuningId.String())
		page.checkFailed(SidecarTuningActStop, SidecarTuningChanged)
		page.GoOn(id, "")
		page.checkFailed(SidecarTuningActGoOn, SidecarTuningChanged)
		page.StopTuning(id)
		page.checkFailed("", "")
		stop := fmt.Sprintf(`tune.stop {"id":"%s"}`, id)
		page.checkActs(stop)

		snapshot = page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StatePaused, func(view *tuning.View) {
			view.Pause, view.UntilMs = tuning.PausePlanLimit, 1_700_000_000_000
		}))
		if snapshot.State != SidecarTuningPaused || snapshot.PauseId != SidecarTuningPausePlanLimit || snapshot.UntilMillis != 1_700_000_000_000 || !snapshot.CanGoOn || snapshot.NeedsLimit {
			t.Fatalf("%+v", *snapshot)
		}
		page.GoOn(id, "")
		page.checkFailed("", "")
		goOn := fmt.Sprintf(`tune.go {"id":"%s"}`, id)
		page.checkActs(stop, goOn)

		snapshot = page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StatePaused, func(view *tuning.View) {
			view.Pause, view.SpentNanoUsd = tuning.PauseLimit, 7_900_000_000
		}))
		if !snapshot.NeedsLimit || snapshot.GoOnLimit != 11_900_000_000 {
			t.Fatalf("%+v", *snapshot)
		}
		for _, limit := range []string{"", "7.90", "5"} {
			page.GoOn(id, limit)
			page.checkFailed(SidecarTuningActGoOn, SidecarTuningLimitInvalid)
		}
		page.GoOn(id, "12")
		page.checkFailed("", "")
		page.checkActs(stop, goOn, fmt.Sprintf(`tune.go {"id":"%s","limit":{"nano_usd":12000000000}}`, id))
		page.Close()
		page.app.checkGiven()
	})
}

// Another model's tuning keeps this one from starting, and says which it is.
func TestSidecarTuningRunsOneModelAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		snapshot := page.told(sidecarTestTuningView(sidecarTestOtherTuningId, tuning.StateRunning, func(view *tuning.View) {
			view.Subject = &tuning.Subject{Model: "local-small", Provider: "local", Counting: tuning.CountTime}
		}))
		if snapshot.State != SidecarTuningReady || snapshot.BusyName != "small" || snapshot.CanOpenStart || snapshot.TuningId != "" {
			t.Fatalf("%+v", *snapshot)
		}
		page.OpenStart()
		if page.settle().Start != nil {
			t.Fatal("the form opened while another model is tuned")
		}
		page.Close()
	})
}

// A result says what changed against the release's settings, and always how the
// careful tasks went. Using it and going back name what the person saw.
func TestSidecarTuningResultIsUsedAndTakenBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		id := sidecarTestTuningId.String()
		done := sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter)
		snapshot := page.told(done)
		result := snapshot.Result
		if snapshot.State != SidecarTuningBetter || result == nil || result.TuningId != id || !result.CanUse || !result.CanSend || !result.HasChange ||
			result.CostPercent != -25 || result.TimePercent != 13 || result.Runs != 108 || result.Solved != 80 || result.ByBefore != 80 {
			t.Fatalf("%+v %+v", *snapshot, result)
		}
		if careful := result.Careful; careful == nil || careful.Runs != 18 || careful.Solved != 16 || careful.ByBefore != 16 || !result.CarefulIsRough {
			t.Fatalf("%+v", result.Careful)
		}
		settings := []SidecarTuningSetting{}
		for _, setting := range result.Settings.getAll() {
			settings = append(settings, *setting)
		}
		if want := []SidecarTuningSetting{{Name: "effort", Effort: "low"}, {Name: "fresh_retries", On: true}, {Name: "guards"}}; !slices.Equal(settings, want) {
			t.Fatalf("%+v, want %+v", settings, want)
		}
		page.Use(sidecarTestOtherTuningId.String())
		page.checkFailed(SidecarTuningActUse, SidecarTuningChanged)
		page.source.set(func(source *sidecarTestTuning) {
			used := *source.view
			used.Tuned = &sidecar.HarnessTunedView{Model: used.Model, HarnessTunedRow: &sidecar.HarnessTunedRow{TuningId: id, MeasuredOn: "2026-12-24", Settings: done.Result.Tuned.Settings}}
			source.view = &used
		})
		page.Use(id)
		snapshot = page.checkFailed("", "")
		if inUse := snapshot.InUse; inUse == nil || inUse.TuningId != id || inUse.MeasuredDay != "2026-12-24" || inUse.StaleId != SidecarTuningStaleNone || inUse.Settings.Len() != 2 || snapshot.Result.CanUse {
			t.Fatalf("%+v %+v", *snapshot, inUse)
		}
		page.GoBack(sidecarTestOtherTuningId.String())
		page.checkFailed(SidecarTuningActGoBack, SidecarTuningChanged)
		page.GoBack(id)
		page.checkFailed("", "")
		page.checkActs(fmt.Sprintf(`tune.use {"id":"%s"}`, id), `tune.back {"model":"engy-glm-5.2"}`)
		page.Close()
		page.app.checkGiven()
	})
}

// What came out as no better, or not sure, can be sent and not used. A paused
// tuning shows its newest look and offers neither.
func TestSidecarTuningOffersOnlyWhatHolds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		for _, one := range []struct {
			state   tuning.State
			verdict paired.Verdict
			reason  paired.Reason
			page    string
			sends   bool
			careful bool
			nothing bool
		}{
			{tuning.StateDone, paired.NoBetter, tuning.ReasonNothingFound, SidecarTuningNoBetter, true, false, true},
			{tuning.StateDone, paired.NoBetter, tuning.ReasonCareful, SidecarTuningNoBetter, true, true, false},
			{tuning.StateDone, paired.CantTell, "", SidecarTuningCantTell, true, false, false},
			{tuning.StatePaused, paired.CantTell, "", SidecarTuningPaused, false, false, false},
			{tuning.StateEnded, paired.CantTell, "", SidecarTuningEnded, false, false, false},
		} {
			snapshot := page.told(sidecarTestTuningView(sidecarTestTuningId, one.state, func(view *tuning.View) {
				sidecarTestTuningBetter(view)
				view.Result.Verdict, view.Result.Reason = one.verdict, one.reason
			}))
			if result := snapshot.Result; snapshot.State != one.page || result == nil || result.Verdict != string(one.verdict) || result.CanUse || result.CanSend != one.sends || result.CarefulIsRough ||
				result.CarefulLost != one.careful || result.NothingFound != one.nothing {
				t.Errorf("%+v: %+v %+v", one, *snapshot, result)
			}
		}
		page.Close()
	})
}

// The page that sends shows the whole file, and a name that may be the person's
// own word by itself. It goes only once they say so, and as it was shown.
func TestSidecarTuningSendsWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.files = map[bool]*tuning.FileView{
			false: {Name: "tuning-unlisted.json", Text: `{"model":"unlisted"}`, Sha256: "aa", Summary: "This model did better.", OwnName: "ft-my-shop"},
			true:  {Name: "tuning-unlisted.json", Text: `{"model":"ft-my-shop"}`, Sha256: "bb", Summary: "ft-my-shop did better.", OwnName: "ft-my-shop"},
		}
		source.answer = &sidecar.SupportSendAnswer{Result: &sidecar.SupportSendResult{}}
		page := newSidecarTestTuningPage(t, ownerCtx, source)
		page.Start()
		page.settle()
		id := sidecarTestTuningId.String()
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter))
		page.OpenSend(id)
		send := page.settle().Send
		if send == nil || send.FileText != `{"model":"unlisted"}` || send.OwnName != "ft-my-shop" || send.WithName || !send.CanSend || send.Digest != "aa" || send.Message != "Tuning result. This model did better." {
			t.Fatalf("%+v", send)
		}
		page.SetWithName(true)
		if send = page.settle().Send; !send.WithName || send.FileText != `{"model":"ft-my-shop"}` || send.Digest != "bb" || !send.CanSend {
			t.Fatalf("%+v", send)
		}
		// the file as it was before the name went in
		page.Send("aa")
		page.checkFailed(SidecarTuningActSend, SidecarTuningChanged)
		page.checkActs()
		page.SetSendText("  Runs well here.  ")
		page.settle()
		page.Send("bb")
		page.Send("bb")
		if snapshot := page.checkFailed("", ""); snapshot.Send != nil {
			t.Fatalf("%+v", snapshot.Send)
		}
		page.checkActs(fmt.Sprintf(`tune.send {"id":"%s","with_name":true,"text":"Runs well here.","sha256":"bb"}`, id))
		page.Close()
		page.app.checkGiven()
	})
}

// A tuning that an update paused goes on from its runs or sends them, and one that
// a change ended sends them. Neither shows a verdict to send, and one that goes on
// by itself has nothing to send.
func TestSidecarTuningSendsWhatAnUpdateLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		page := newSidecarTestTuningPage(t, ownerCtx, source)
		page.Start()
		page.settle()
		id := sidecarTestTuningId.String()
		stands := func(state tuning.State, runs int, updated bool) *SidecarModelTuningSnapshot {
			return page.told(sidecarTestTuningView(sidecarTestTuningId, state, func(view *tuning.View) {
				view.Runs, view.Updated, view.SentDay = runs, updated, "2026-12-26"
			}))
		}
		for _, one := range []struct {
			state   tuning.State
			runs    int
			updated bool
			sends   bool
		}{
			{tuning.StatePaused, 7, true, true}, {tuning.StateEnded, 7, false, true}, {tuning.StatePaused, 7, false, false}, {tuning.StatePaused, 0, true, false},
			{tuning.StateEnded, 0, false, false}, {tuning.StateRunning, 7, true, false},
		} {
			snapshot := stands(one.state, one.runs, one.updated)
			if left := snapshot.Unfinished; (left != nil) != one.sends || one.sends && (left.Runs != one.runs || !left.CanSend || left.SentDay != "2026-12-26") ||
				snapshot.Updated != (one.updated && one.state == tuning.StatePaused) || snapshot.CanGoOn != (one.state == tuning.StatePaused) {
				t.Fatalf("%+v: %+v, %+v", one, *snapshot, snapshot.Unfinished)
			}
			page.OpenSend(id)
			if !one.sends {
				page.checkFailed(SidecarTuningActSend, SidecarTuningChanged)
				continue
			}
			if send := page.settle().Send; send == nil || !send.CanSend || send.Digest != "aa" {
				t.Fatalf("%+v: %+v", one, send)
			}
			page.CloseSend()
			page.settle()
		}
		page.Close()
	})
}

// Each answer of Support's is one thing on the page, and only a person sends what
// looks like a secret.
func TestSidecarTuningSendAnswers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		page := newSidecarTestTuningPage(t, ownerCtx, source)
		page.Start()
		page.settle()
		id := sidecarTestTuningId.String()
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter))
		page.OpenSend(id)
		page.settle()
		send := func(answer *sidecar.SupportSendAnswer, err error) *SidecarTuningSend {
			source.set(func(source *sidecarTestTuning) { source.answer, source.sendErr = answer, err })
			page.Send("aa")
			return page.settle().Send
		}
		retryAfterMillis := int64(5000)
		if shown := send(&sidecar.SupportSendAnswer{Refusal: "rate_limited", Refused: &sidecar.SupportRefusalView{RetryAfterMillis: &retryAfterMillis}}, nil); shown.RefusalId != SidecarSupportRefusedRate || shown.RetryAtMillis == 0 || !shown.CanSend {
			t.Fatalf("%+v", shown)
		}
		if shown := send(&sidecar.SupportSendAnswer{Refusal: "disclosure_required"}, nil); !shown.AsksNotice || shown.RefusalId != "" {
			t.Fatalf("%+v", shown)
		}
		// an answer that never came: it may have gone
		if shown := send(nil, context.DeadlineExceeded); shown.RefusalId != SidecarSupportRefusedUnknown || shown.AsksNotice {
			t.Fatalf("%+v", shown)
		}
		// ur refused the call: nothing went, and why is told
		send(nil, &sidecarControlError{Message: "the file is another one than was shown. Look at it again"})
		if snapshot := page.checkFailed(SidecarTuningActSend, SidecarTuningFailed); !strings.HasPrefix(snapshot.FailedDetail, "the file is another one") || snapshot.Send == nil {
			t.Fatalf("%+v", *snapshot)
		}
		page.SendAnyway("aa")
		page.settle()
		if shown := send(&sidecar.SupportSendAnswer{Refusal: "secret_warned", Refused: &sidecar.SupportRefusalView{SecretClass: "api_key"}}, nil); !shown.AsksSecret || shown.SecretClass != "api_key" || shown.CanSend {
			t.Fatalf("%+v", shown)
		}
		count := len(source.made())
		page.Send("aa")
		page.settle()
		if len(source.made()) != count {
			t.Fatal("what looks like a secret was sent again without a word from the person")
		}
		source.set(func(source *sidecarTestTuning) {
			source.answer = &sidecar.SupportSendAnswer{Result: &sidecar.SupportSendResult{}}
		})
		page.SendAnyway("aa")
		if snapshot := page.settle(); snapshot.Send != nil {
			t.Fatalf("%+v", snapshot.Send)
		}
		if made := source.made(); !strings.Contains(made[len(made)-1], `"secret_confirmed":true`) || strings.Contains(strings.Join(made[:len(made)-1], ""), "secret_confirmed") {
			t.Fatalf("%q", made)
		}
		page.Close()
	})
}

// A phone or a page in a browser shows the settings in use and goes back. It
// starts nothing.
func TestSidecarTuningElsewhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.elsewhere = true
		source.view.Tuned = &sidecar.HarnessTunedView{Model: sidecarTestTunedModel, Stale: sidecar.HarnessTunedStaleRelease, HarnessTunedRow: &sidecar.HarnessTunedRow{TuningId: "one", Settings: sidecar.HarnessTunedSettings{Effort: "low"}}}
		page := newSidecarTestTuningPage(t, ownerCtx, source)
		page.Start()
		snapshot := page.settle()
		if snapshot.State != SidecarTuningElsewhere || snapshot.CanOpenStart || snapshot.InUse == nil || snapshot.InUse.StaleId != SidecarTuningStaleRelease {
			t.Fatalf("%+v", *snapshot)
		}
		page.OpenStart()
		if page.settle().Start != nil {
			t.Fatal("a tuning can start on a device that runs none")
		}
		page.GoBack("one")
		page.checkFailed("", "")
		page.checkActs(`tune.back {"model":"engy-glm-5.2"}`)
		page.Close()
	})
}

// What the page tells apart when it can't read, act or show any more.
func TestSidecarTuningFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarTestTuning()
		source.modelErr = sidecarTuningError(&sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"})
		page := newSidecarTestTuningPage(t, ownerCtx, source)
		page.Start()
		if snapshot := page.settle(); snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != SidecarTuningOldUr || snapshot.CanOpenStart {
			t.Fatalf("%+v", *snapshot)
		}
		source.set(func(source *sidecarTestTuning) { source.modelErr, source.actErr = nil, errSidecarRemoteOffline })
		page.Refresh()
		page.settle()
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, nil))
		page.StopTuning(sidecarTestTuningId.String())
		page.checkFailed(SidecarTuningActStop, SidecarTuningOffline)
		page.ClearFailed()
		page.checkFailed("", "")
		// another member signs in: nothing of the first is shown or written
		page.member.gone.Store(true)
		page.StopTuning(sidecarTestTuningId.String())
		if snapshot := page.settle(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.FullName != "" || snapshot.TuningId != "" {
			t.Fatalf("%+v", *snapshot)
		}
		if made := source.made(); len(made) != 1 {
			t.Fatalf("%q", made)
		}
		page.Close()
	})
}

// An act that was not done ends and says so in one step, so that no app sees it end as
// one that was.
func TestSidecarTuningEndsAFailedActInOneStep(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		stateCount := int64(0)
		page.do(func() {
			page.begin(SidecarTuningActStop)
			// the read that follows an act is out already
			page.modelReader.ask(false)
			before := page.GetSnapshot().Version
			page.failed(SidecarTuningActStop, errSidecarRemoteOffline)
			stateCount = page.GetSnapshot().Version - before
		})
		page.checkFailed(SidecarTuningActStop, SidecarTuningOffline)
		if stateCount != 1 {
			t.Fatalf("it ends in %d states", stateCount)
		}
	})
}

// A page that is hidden follows nothing, and has the tunings again when it is
// back.
func TestSidecarTuningStopsFollowing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := newSidecarTestTuningPage(t, ownerCtx, newSidecarTestTuning())
		page.Start()
		page.settle()
		page.Stop()
		synctest.Wait()
		calls := page.app.calls()
		if page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateRunning, nil)); page.app.calls() != calls {
			t.Fatal("a hidden page was told of a tuning")
		}
		page.Start()
		if snapshot := page.settle(); snapshot.State != SidecarTuningRunning {
			t.Fatalf("%+v", *snapshot)
		}
		// what the person typed is there when they come back
		page.told(sidecarTestTuningView(sidecarTestTuningId, tuning.StateDone, sidecarTestTuningBetter))
		page.OpenSend(sidecarTestTuningId.String())
		page.SetSendText("Runs well here.")
		page.settle()
		page.Stop()
		page.Start()
		if send := page.settle().Send; send == nil || send.Text != "Runs well here." || !send.CanSend {
			t.Fatalf("%+v", send)
		}
		page.Close()
	})
}

func TestSidecarTunedModelName(t *testing.T) {
	for name, want := range map[string]bool{
		"engy-glm-5.2": true, "engy-glm-5.2-medium": true, "engy-glm-5.2-high": true,
		"engy-glm-5.2-air": false, "engy-glm-5": false, "": false, "engy-glm-5.2-": false,
	} {
		if got := sidecarTunedModelIs(sidecarTestTunedModel, name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}
