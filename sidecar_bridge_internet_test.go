//go:build !ios_extension && !js

package sdk

// sidecar_bridge_internet_test.go -- an enclave's internet access on Account › Bridge:
// what the enclave says apart from what was chosen, and a choice from its question to the
// person's answer.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// The part of testBridgeHolds that an enclave's internet access has, under its lock.
type testBridgeInternet struct {
	internet      *sidecarBridgeInternetStatus
	internetErr   error
	internetReads []string
	internetPlans []string
	planErr       error
	warningId     string
	// holds a review back until it is closed, nil for none
	planWaits chan struct{}
	changes   int
	// what the person's answer to a change comes to
	changeEnds func(ctx context.Context) (bool, error)
}

func (self *testBridgeHolds) enclaveInternet(ctx context.Context, enclaveId string) (*sidecarBridgeInternetStatus, error) {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	self.internetReads = append(self.internetReads, enclaveId)
	if self.internetErr != nil {
		return nil, self.internetErr
	}
	status := *self.internet
	return &status, nil
}

func (self *testBridgeHolds) planEnclaveInternet(ctx context.Context, enclaveId string, shown *sidecarBridgeInternetStatus, key string) (*sidecarBridgeInternetPlan, error) {
	waits := func() chan struct{} {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		self.internetPlans = append(self.internetPlans, fmt.Sprintf("%s/%d/%s", enclaveId, shown.incarnation, key))
		return self.planWaits
	}()
	if waits != nil {
		select {
		case <-waits:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	return &sidecarBridgeInternetPlan{warningId: self.warningId}, self.planErr
}

func (self *testBridgeHolds) changeEnclaveInternet(ctx context.Context, plan *sidecarBridgeInternetPlan) (bool, error) {
	ends := func() func(ctx context.Context) (bool, error) {
		self.holdsLock.Lock()
		defer self.holdsLock.Unlock()
		self.changes += 1
		return self.changeEnds
	}()
	return ends(ctx)
}

func (self *testBridgeHolds) internetReadCount() int {
	self.holdsLock.Lock()
	defer self.holdsLock.Unlock()
	return len(self.internetReads)
}

// An enclave that has auto, and may have one exit or none, but not direct.
func testBridgeInternetStatus() *sidecarBridgeInternetStatus {
	return &sidecarBridgeInternetStatus{
		incarnation: 3, name: "build-box", answers: true, modeId: SidecarBridgeInternetAuto, chosenId: SidecarBridgeInternetAuto,
		choices: []SidecarBridgeInternetChoice{
			{Key: "auto", ModeId: SidecarBridgeInternetAuto, IsChosen: true, IsAvailable: true},
			{Key: "x1", ModeId: SidecarBridgeInternetExit, Name: "office", IsAvailable: true},
			{Key: "none", ModeId: SidecarBridgeInternetNone, IsAvailable: true},
			{Key: "direct", ModeId: SidecarBridgeInternetDirect, WhyNotId: SidecarBridgeInternetPolicy},
		},
	}
}

func testBridgeInternetCard() sidecarBridgeCard {
	return sidecarBridgeCard{id: "e1", sidecarId: "s1", incarnation: 3, name: "build-box", stateId: SidecarBridgeEnclaveRunning, providerId: "cathedral", canStop: true, canDelete: true, hasInternet: true}
}

// The page of the enclave e1, open.
func openTestBridgeInternet(t *testing.T, ownerCtx context.Context) (*testBridgeView, *testBridgeSource) {
	t.Helper()
	source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
	source.parts.cards = []sidecarBridgeCard{testBridgeInternetCard()}
	source.internet = testBridgeInternetStatus()
	view := openTestBridgeView(t, ownerCtx, source)
	if source.internetReadCount() != 0 {
		t.Fatal("an enclave is asked though its page is closed")
	}
	view.OpenDevice("enclave:e1")
	sidecarViewSettle()
	return view, source
}

// The way that holds and the chosen one are two things, one that doesn't answer has no way
// of its own, and it is asked for as long as its page is open.
func TestSidecarBridgeInternetTellsWhatHolds(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestBridgeInternet(t, ownerCtx)
		shown := view.GetSnapshot().Enclave
		if internet := shown.Internet; internet == nil || internet.StateId != SidecarBridgeInternetReady || internet.ModeId != SidecarBridgeInternetAuto ||
			internet.ChosenId != SidecarBridgeInternetAuto || internet.ReasonId != "" || !internet.CanChange || internet.Choices.Len() != 4 {
			t.Fatalf("its internet access %+v", internet)
		}
		// an answer that is the same is no other version, so a tap on it counts
		reads := source.internetReadCount()
		time.Sleep(10 * defaultSidecarBridgeSettings().InternetRestInterval)
		synctest.Wait()
		if asked := source.internetReadCount() - reads; asked < 9 || 11 < asked || view.GetSnapshot().Enclave.Version != shown.Version {
			t.Fatalf("asked %d times, version %d after %d", source.internetReadCount()-reads, view.GetSnapshot().Enclave.Version, shown.Version)
		}
		source.hold("", func(holds *testBridgeHolds) {
			holds.internet.modeId, holds.internet.reasonId = SidecarBridgeInternetNone, SidecarBridgeInternetNotApplied
		})
		time.Sleep(defaultSidecarBridgeSettings().InternetRestInterval + time.Second)
		sidecarViewSettle()
		if off := view.GetSnapshot().Enclave; off.Version <= shown.Version || off.Internet.ModeId != SidecarBridgeInternetNone ||
			off.Internet.ChosenId != SidecarBridgeInternetAuto || off.Internet.ReasonId != SidecarBridgeInternetNotApplied {
			t.Fatalf("one that couldn't switch %+v", off.Internet)
		}
		// it is asked often until the choice holds
		source.hold("", func(holds *testBridgeHolds) {
			holds.internet.answers, holds.internet.modeId, holds.internet.reasonId = false, "", ""
		})
		time.Sleep(defaultSidecarBridgeSettings().InternetInterval + time.Second)
		sidecarViewSettle()
		if silent := view.GetSnapshot().Enclave.Internet; silent.StateId != SidecarBridgeInternetUnasked || silent.ModeId != "" ||
			silent.ChosenId != SidecarBridgeInternetAuto || !silent.CanChange {
			t.Fatalf("one that doesn't answer %+v", silent)
		}
		source.hold("", func(holds *testBridgeHolds) { holds.internetErr = errors.New("no core") })
		time.Sleep(defaultSidecarBridgeSettings().InternetInterval + time.Second)
		sidecarViewSettle()
		if unread := view.GetSnapshot().Enclave.Internet; unread.StateId != SidecarBridgeInternetUnavailable || unread.ModeId != "" || unread.ChosenId != "" || unread.CanChange {
			t.Fatalf("one that can't be read %+v", unread)
		}
		view.CloseEndpoints()
		sidecarViewSettle()
		reads = source.internetReadCount()
		time.Sleep(time.Hour)
		sidecarViewSettle()
		if source.internetReadCount() != reads {
			t.Fatalf("asked %d times more though its page is closed", source.internetReadCount()-reads)
		}
	})
}

// An enclave that doesn't run has no internet access to speak of.
func TestSidecarBridgeInternetNeedsARunningEnclave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestBridgeInternet(t, ownerCtx)
		stopped := testBridgeInternetCard()
		stopped.stateId, stopped.canStop, stopped.hasInternet = SidecarBridgeEnclaveStopped, false, false
		source.hold("harnesses", testBridgeCards(stopped))
		sidecarViewSettle()
		reads := source.internetReadCount()
		time.Sleep(time.Hour)
		sidecarViewSettle()
		if enclave := view.GetSnapshot().Enclave; enclave == nil || enclave.Internet != nil || source.internetReadCount() != reads {
			t.Fatalf("a stopped one %+v, asked %d times", enclave, source.internetReadCount()-reads)
		}
	})
	id, sidecarId := sidecar.Id{15: 1}, sidecar.Id{15: 2}
	for _, test := range []struct {
		role        string
		state       string
		unreachable bool
		stops       bool
		has         bool
	}{
		{role: "agents", state: "running", stops: true, has: true},
		{role: "agents", state: "running", unreachable: true, stops: true, has: true},
		{role: "agents", state: "running"},
		{role: "agents", state: "joining", stops: true},
		{role: "agents", state: "stopped", stops: true},
		{role: "indexer", state: "running", stops: true},
	} {
		cards := sidecarBridgeCardsOf([]*sidecar.EnclaveSummary{{EnclaveId: id, SidecarId: &sidecarId, Role: test.role, State: test.state, Unreachable: test.unreachable}}, test.stops)
		if len(cards) != 1 || cards[0].hasInternet != test.has {
			t.Errorf("%+v: %+v", test, cards)
		}
	}
}

// A choice asks first, is made once the person approved it, and is on its way until the
// enclave says the new way itself.
func TestSidecarBridgeInternetChangesWithThePersonsYes(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestBridgeInternet(t, ownerCtx)
		shown := view.GetSnapshot().Enclave
		// nothing is looked at that isn't on the screen, can't be chosen or is chosen already
		view.ConfirmEnclaveInternet("e1")
		view.ChooseEnclaveInternet("e1", shown.Version+1, "none")
		view.ChooseEnclaveInternet("e2", shown.Version, "none")
		view.ChooseEnclaveInternet("e1", shown.Version, "auto")
		view.ChooseEnclaveInternet("e1", shown.Version, "direct")
		view.ChooseEnclaveInternet("e1", shown.Version, "another")
		sidecarViewSettle()
		if still := view.GetSnapshot().Enclave; still.Internet.StepId != "" || still.Version != shown.Version || len(source.internetPlans) != 0 || source.changes != 0 {
			t.Fatalf("not asked for %+v, %q", still.Internet, source.internetPlans)
		}

		waits := make(chan struct{})
		source.hold("", func(holds *testBridgeHolds) {
			holds.planWaits, holds.warningId = waits, SidecarBridgeInternetTookInput
		})
		view.ChooseEnclaveInternet("e1", shown.Version, "x1")
		sidecarViewSettle()
		if checking := view.GetSnapshot().Enclave.Internet; checking.StepId != SidecarBridgeInternetChecking || checking.CanChange || checking.AskedId != SidecarBridgeInternetExit || checking.AskedName != "office" {
			t.Fatalf("while it is looked at %+v", checking)
		}
		close(waits)
		sidecarViewSettle()
		if asked := view.GetSnapshot().Enclave.Internet; asked.StepId != SidecarBridgeStepConfirm || asked.WarningId != SidecarBridgeInternetTookInput || source.changes != 0 ||
			!slices.Equal(source.internetPlans, []string{"e1/3/x1"}) {
			t.Fatalf("asked %+v, %q", asked, source.internetPlans)
		}

		// a no closes the question and changes nothing
		answer := make(chan bool)
		source.hold("", func(holds *testBridgeHolds) {
			holds.changeEnds = func(ctx context.Context) (bool, error) { return <-answer, nil }
		})
		view.ConfirmEnclaveInternet("e1")
		sidecarViewSettle()
		if working := view.GetSnapshot().Enclave.Internet; working.StepId != SidecarBridgeStepWorking || working.CanChange || working.AskedId != SidecarBridgeInternetExit {
			t.Fatalf("while the person is asked %+v", working)
		}
		view.CancelEnclaveInternet("e1")
		answer <- false
		sidecarViewSettle()
		if denied := view.GetSnapshot().Enclave.Internet; denied.StepId != "" || denied.AskedId != "" || denied.WarningId != "" || denied.ErrorId != "" || denied.ChosenId != SidecarBridgeInternetAuto {
			t.Fatalf("after a no %+v", denied)
		}

		view.ChooseEnclaveInternet("e1", view.GetSnapshot().Enclave.Version, "x1")
		sidecarViewSettle()
		view.ConfirmEnclaveInternet("e1")
		sidecarViewSettle()
		source.hold("", func(holds *testBridgeHolds) {
			holds.internet.chosenId, holds.internet.chosenName, holds.internet.reasonId = SidecarBridgeInternetExit, "office", SidecarBridgeInternetChanging
		})
		answer <- true
		sidecarViewSettle()
		if changing := view.GetSnapshot().Enclave.Internet; changing.StepId != "" || changing.ModeId != SidecarBridgeInternetAuto || changing.ChosenId != SidecarBridgeInternetExit ||
			changing.ReasonId != SidecarBridgeInternetChanging || source.changes != 2 {
			t.Fatalf("after a yes %+v", changing)
		}
	})
}

// A failure says so and may be tried again at once, a question can be closed, and a choice
// that was being looked at as the screen went isn't any more.
func TestSidecarBridgeInternetFailureAndLeaving(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, source := openTestBridgeInternet(t, ownerCtx)
		choose := func() *SidecarBridgeInternet {
			view.ChooseEnclaveInternet("e1", view.GetSnapshot().Enclave.Version, "none")
			sidecarViewSettle()
			return view.GetSnapshot().Enclave.Internet
		}
		source.hold("", func(holds *testBridgeHolds) { holds.planErr = sidecar.ErrEnclaveEgressRefused })
		if failed := choose(); failed.StepId != SidecarBridgeStepFailed || failed.ErrorId != SidecarComputeErrorFailed || !failed.CanChange || failed.AskedId != SidecarBridgeInternetNone {
			t.Fatalf("a review that failed %+v", failed)
		}
		source.hold("", func(holds *testBridgeHolds) {
			holds.planErr = nil
			holds.changeEnds = func(ctx context.Context) (bool, error) { return false, errors.New("nobody answers") }
		})
		if again := choose(); again.StepId != SidecarBridgeStepConfirm || again.ErrorId != "" {
			t.Fatalf("the next tap %+v", again)
		}
		view.ConfirmEnclaveInternet("e1")
		sidecarViewSettle()
		if failed := view.GetSnapshot().Enclave.Internet; failed.StepId != SidecarBridgeStepFailed || failed.ErrorId != SidecarComputeErrorFailed {
			t.Fatalf("a change that failed %+v", failed)
		}
		view.CancelEnclaveInternet("e1")
		sidecarViewSettle()
		if closed := view.GetSnapshot().Enclave.Internet; closed.StepId != "" || closed.ErrorId != "" || closed.AskedId != "" {
			t.Fatalf("a failure that was closed %+v", closed)
		}

		waits := make(chan struct{})
		source.hold("", func(holds *testBridgeHolds) { holds.planWaits = waits })
		if checking := choose(); checking.StepId != SidecarBridgeInternetChecking {
			t.Fatalf("while it is looked at %+v", checking)
		}
		view.CancelEnclaveInternet("e1")
		close(waits)
		sidecarViewSettle()
		if closed := view.GetSnapshot().Enclave.Internet; closed.StepId != "" || source.changes != 1 {
			t.Fatalf("a review that was closed %+v", closed)
		}
		source.hold("", func(holds *testBridgeHolds) { holds.planWaits = make(chan struct{}) })
		choose()
		view.Stop()
		view.Start()
		sidecarViewSettle()
		if after := view.GetSnapshot().Enclave; after == nil || after.Internet == nil || after.Internet.StepId != "" || !after.Internet.CanChange {
			t.Fatalf("once the screen is back %+v", after)
		}
	})
}

// The core's words, each as the page has it, and a word this version doesn't know is one
// that can't be chosen.
func TestSidecarBridgeInternetInTheCoresWords(t *testing.T) {
	exit := "sidecar:0000"
	for _, test := range []struct {
		name     string
		chosen   sidecar.EnclaveEgressMode
		held     *sidecar.EnclaveEgressReport
		modeId   string
		reasonId string
	}{
		{name: "no answer", chosen: sidecar.EnclaveEgressAuto},
		{name: "settled", chosen: sidecar.EnclaveEgressAuto, held: &sidecar.EnclaveEgressReport{Mode: sidecar.EnclaveEgressAuto}, modeId: SidecarBridgeInternetAuto},
		{name: "between two", chosen: sidecar.EnclaveEgressAuto, held: &sidecar.EnclaveEgressReport{}, reasonId: SidecarBridgeInternetChanging},
		{name: "still the last one", chosen: sidecar.EnclaveEgressNone, held: &sidecar.EnclaveEgressReport{Mode: sidecar.EnclaveEgressDirect},
			modeId: SidecarBridgeInternetDirect, reasonId: SidecarBridgeInternetChanging},
		{name: "another exit", chosen: sidecar.EnclaveEgressExits, held: &sidecar.EnclaveEgressReport{Mode: sidecar.EnclaveEgressExits, Exit: "sidecar:1111"},
			modeId: SidecarBridgeInternetExit, reasonId: SidecarBridgeInternetChanging},
		{name: "unread", chosen: sidecar.EnclaveEgressAuto, held: &sidecar.EnclaveEgressReport{Mode: sidecar.EnclaveEgressNone, Reason: sidecar.EnclaveEgressReasonUnread},
			modeId: SidecarBridgeInternetNone, reasonId: SidecarBridgeInternetUnread},
		{name: "not applied", chosen: sidecar.EnclaveEgressAuto, held: &sidecar.EnclaveEgressReport{Mode: sidecar.EnclaveEgressNone, Reason: sidecar.EnclaveEgressReasonNotApplied},
			modeId: SidecarBridgeInternetNone, reasonId: SidecarBridgeInternetNotApplied},
		{name: "none was chosen", chosen: sidecar.EnclaveEgressNone, held: &sidecar.EnclaveEgressReport{Mode: sidecar.EnclaveEgressNone, Reason: sidecar.EnclaveEgressReasonUnread},
			modeId: SidecarBridgeInternetNone},
	} {
		answer := &sidecar.EnclaveEgressStatus{Incarnation: 3, Chosen: test.chosen, Held: test.held}
		if test.chosen == sidecar.EnclaveEgressExits {
			answer.ChosenExit = exit
		}
		if status := sidecarBridgeInternetStatusOf(answer); status.answers != (test.held != nil) || status.modeId != test.modeId || status.reasonId != test.reasonId {
			t.Errorf("%s: %+v", test.name, status)
		}
	}
	status := sidecarBridgeInternetStatusOf(&sidecar.EnclaveEgressStatus{Chosen: sidecar.EnclaveEgressNone, Options: []*sidecar.EnclaveEgressOption{
		{Choice: "auto", Mode: sidecar.EnclaveEgressAuto, Bar: sidecar.EnclaveEgressBarUnasked},
		{Choice: "x1", Mode: sidecar.EnclaveEgressExits, ExitName: "office"},
		{Choice: "none", Mode: sidecar.EnclaveEgressNone, Chosen: true, Bar: sidecar.EnclaveEgressBarPolicy},
		{Choice: "direct", Mode: sidecar.EnclaveEgressDirect, Bar: "a new word"},
		{Choice: "new", Mode: "a new way"},
	}})
	want := []SidecarBridgeInternetChoice{
		{Key: "auto", ModeId: SidecarBridgeInternetAuto, WhyNotId: SidecarBridgeInternetUnasked},
		{Key: "x1", ModeId: SidecarBridgeInternetExit, Name: "office", IsAvailable: true},
		{Key: "none", ModeId: SidecarBridgeInternetNone, IsChosen: true, IsAvailable: true},
		{Key: "direct", ModeId: SidecarBridgeInternetDirect, WhyNotId: SidecarBridgeInternetPolicy},
	}
	if !slices.Equal(status.choices, want) {
		t.Errorf("the choices %+v", status.choices)
	}
}

// The review that the person read is what is sent, of the machine that was shown and no
// other, and their no is no failure.
func TestSidecarBridgeInternetActsOverTheDaemon(t *testing.T) {
	_, parent := testKeeperController(t)
	backend := &testEgressBackend{testKeeperBackend: parent}
	enclaves := newSidecarEnclaves(&sidecarComputeArgs{ctx: t.Context(), remote: backend})
	acts := &sidecarBridgeEnclaveActs{enclaves: func(context.Context) *SidecarEnclaves { return enclaves }}
	id := parent.id.String()
	status, err := acts.enclaveInternet(t.Context(), id)
	if err != nil || !status.answers || status.name != "studio" || status.incarnation != 1 || status.modeId != SidecarBridgeInternetAuto {
		t.Fatalf("read %+v, %v", status, err)
	}
	plan, err := acts.planEnclaveInternet(t.Context(), id, status, "direct")
	if err != nil || plan.warningId != SidecarBridgeInternetProviderSees || backend.changes != 0 {
		t.Fatalf("reviewed %+v, %v", plan, err)
	}
	if approved, err := acts.changeEnclaveInternet(t.Context(), plan); err != nil || !approved || backend.changes != 1 {
		t.Fatalf("changed %t, %v, %d times", approved, err, backend.changes)
	}
	later := *status
	later.incarnation = 2
	if _, err := acts.planEnclaveInternet(t.Context(), id, &later, "direct"); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) {
		t.Errorf("another machine's review was taken: %v", err)
	}
	for _, denied := range []error{sidecar.ErrSidecarGateDenied, &sidecarControlError{Message: sidecar.ErrSidecarGateDenied.Error()}, errors.Join(sidecar.ErrSidecarGateDenied, errSidecarPresenceRefused)} {
		backend.changeErr = denied
		if approved, err := acts.changeEnclaveInternet(t.Context(), plan); err != nil || approved {
			t.Errorf("a no (%v) came back as %t, %v", denied, approved, err)
		}
	}
	backend.changeErr = errors.New("nobody answers")
	if _, err := acts.changeEnclaveInternet(t.Context(), plan); err == nil {
		t.Error("a failure came back as none")
	}
}
