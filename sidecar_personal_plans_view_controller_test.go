//go:build !ios_extension && !js

package sdk

// The page of the person's plans over a source that is not real: no test
// reaches a company. Ported from Android's PlansScreenModelTest,
// PlansPresentationTest, PersonalPlanJsonTest, PhonePlansControllerTest and
// GoogleMachineFlowTest, which this replaces.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

const (
	testPlanLaptop      = "00000000-0000-4000-8000-000000000001"
	testPlanEnclave     = "00000000-0000-4000-8000-000000000002"
	testPlanIncarnation = "00000000-0000-4000-8000-000000000003"
	testPlanAddress     = "https://accounts.google.com/test?state=first"
	testPlanGrokNotice  = "xAI's page says another name."
	// 2026-12-16T12:00:00Z
	testPlanMillis = int64(1_797_422_400_000)
)

type testPersonalPlansSource struct {
	stateLock sync.Mutex
	left      bool
	delay     time.Duration
	// what was asked for, in order, "plans" and "machines" left out
	acts   []string
	counts map[string]int

	logins   []sidecarPersonalPlan
	google   sidecarPersonalPlan
	offers   []*sidecarPlanOffer
	computer []sidecarPlanMachine

	readErr     error
	machinesErr error
	actErr      error
	// runs with the lock held, as an act is made
	acted func(act string)
	// the pages of a sign-in, in order
	pages []*sidecarPersonalPlanPage
	// a sign-in waits for this, nil for none
	company chan struct{}
	address string

	changed func()
}

func testPlanTerms(plan string, version int64) *sidecarPlanDisclosure {
	return &sidecarPlanDisclosure{
		id: "plan:" + plan, version: version, locale: "en", summary: "Uses your own plan.",
		exposed: []string{"Everything goes to the company."}, private: []string{"Your login."},
	}
}

func newTestPersonalPlansSource() *testPersonalPlansSource {
	return &testPersonalPlansSource{
		counts: map[string]int{},
		logins: []sidecarPersonalPlan{
			{plan: SidecarPersonalPlanChatGpt, state: SidecarPersonalPlanNotConnected, disclosure: testPlanTerms("chatgpt", 1)},
			{plan: SidecarPersonalPlanGrok, state: SidecarPersonalPlanNotConnected, disclosure: testPlanTerms("grok", 1), notice: testPlanGrokNotice},
		},
		google:  sidecarPersonalPlan{plan: SidecarPersonalPlanGoogle, state: SidecarPersonalPlanNotConnected, disclosure: testPlanTerms("google", 1)},
		address: testPlanAddress,
		computer: []sidecarPlanMachine{
			{machineId: testPlanLaptop, name: "Desk", state: SidecarPlanMachineSignedOut, version: "1.5.4", sandbox: true},
			{
				machineId: testPlanEnclave, name: "Desk", enclave: true, incarnation: testPlanIncarnation, state: SidecarPlanMachineRestarted,
				version: "1.5.4",
			},
		},
	}
}

func (self *testPersonalPlansSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testPersonalPlansSource) update(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

// Changes a login, and says so.
func (self *testPersonalPlansSource) setLogin(plan string, change func(login *sidecarPersonalPlan)) {
	self.update(func() {
		for i := range self.logins {
			if self.logins[i].plan == plan {
				change(&self.logins[i])
			}
		}
	})
	self.changed()
	sidecarViewSettle()
}

func (self *testPersonalPlansSource) connect(plan string, state string, account string) {
	self.setLogin(plan, func(login *sidecarPersonalPlan) {
		login.state, login.account = state, account
	})
}

func (self *testPersonalPlansSource) taken() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.acts)
}

func (self *testPersonalPlansSource) counted(name string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.counts[name]
}

func (self *testPersonalPlansSource) reading(ctx context.Context, name string) error {
	self.stateLock.Lock()
	self.counts[name] += 1
	delay := self.delay
	self.stateLock.Unlock()
	return sidecarViewWait(ctx, delay)
}

func (self *testPersonalPlansSource) act(ctx context.Context, act string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	self.acts = append(self.acts, act)
	if self.acted != nil {
		self.acted(act)
	}
	return self.actErr
}

func (self *testPersonalPlansSource) plans(ctx context.Context) (*sidecarPersonalPlans, error) {
	if err := self.reading(ctx, "plans"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	plans := &sidecarPersonalPlans{offers: slices.Clone(self.offers)}
	for _, login := range self.logins {
		next := login
		plans.logins = append(plans.logins, &next)
	}
	google := self.google
	plans.google = &google
	return plans, nil
}

func (self *testPersonalPlansSource) machines(ctx context.Context) ([]*sidecarPlanMachine, error) {
	if err := self.reading(ctx, "machines"); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.machinesErr != nil {
		return nil, self.machinesErr
	}
	machines := []*sidecarPlanMachine{}
	for _, machine := range self.computer {
		next := machine
		machines = append(machines, &next)
	}
	return machines, nil
}

func (self *testPersonalPlansSource) acknowledge(ctx context.Context, disclosure *sidecarPlanDisclosure) error {
	err := self.act(ctx, fmt.Sprintf("ack %s %d", disclosure.id, disclosure.version))
	self.update(func() {
		if err == nil && disclosure.id == "plan:google" {
			accepted := *self.google.disclosure
			accepted.accepted = accepted.version == disclosure.version
			self.google.disclosure = &accepted
		}
	})
	return err
}

func (self *testPersonalPlansSource) signIn(ctx context.Context, plan string, replace bool, show func(ctx context.Context, page *sidecarPersonalPlanPage) (agreed bool, err error)) error {
	name := "connect " + plan
	if replace {
		name = "replace " + plan
	}
	if err := self.act(ctx, name); err != nil {
		return err
	}
	for _, page := range self.pages {
		agreed, err := show(ctx, page)
		if err != nil {
			return err
		}
		if !agreed {
			return &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorClosed}
		}
	}
	if self.company != nil {
		select {
		case <-self.company:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func (self *testPersonalPlansSource) disconnect(ctx context.Context, plan string) error {
	return self.act(ctx, "disconnect "+plan)
}

func (self *testPersonalPlansSource) setLimitWait(ctx context.Context, plan string, wait bool) error {
	return self.act(ctx, fmt.Sprintf("wait %s %t", plan, wait))
}

func (self *testPersonalPlansSource) setAllowed(ctx context.Context, plan string, harness string, allowed bool) error {
	return self.act(ctx, fmt.Sprintf("allow %s %s %t", plan, harness, allowed))
}

func (self *testPersonalPlansSource) machineAct(ctx context.Context, act string, machineId string, code string) (string, error) {
	if code != "" {
		return "", self.act(ctx, act+" "+machineId+" with a code")
	}
	if err := self.act(ctx, act+" "+machineId); err != nil {
		return "", err
	}
	switch act {
	case SidecarPlanMachineSignIn, SidecarPlanMachineSetup:
		return self.address, nil
	}
	return "", nil
}

func (self *testPersonalPlansSource) listen(changed func()) Sub {
	self.changed = changed
	return newSub(func() {})
}

type testPersonalPlansApp struct {
	*sidecarTestApp[SidecarPersonalPlansSnapshot]
}

func (self *testPersonalPlansApp) PersonalPlansViewChanged() {
	self.changed()
}

func openTestPersonalPlans(ctx context.Context, t *testing.T, source *testPersonalPlansSource) (*SidecarPersonalPlansViewController, *testPersonalPlansApp) {
	t.Helper()
	vc := newSidecarPersonalPlansViewController(ctx, source, defaultSidecarPersonalPlansViewSettings())
	app := &testPersonalPlansApp{sidecarTestApp: &sidecarTestApp[SidecarPersonalPlansSnapshot]{
		t: t, since: vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarPersonalPlansSnapshot) int64 { return snapshot.Version },
	}}
	sub := vc.AddListener(app)
	t.Cleanup(func() {
		sub.Close()
		vc.Close()
		app.checkGiven()
	})
	vc.Start()
	sidecarViewSettle()
	return vc, app
}

func testPlanRow(t *testing.T, vc *SidecarPersonalPlansViewController, plan string) *SidecarPersonalPlanRow {
	t.Helper()
	for _, row := range vc.GetSnapshot().Plans.getAll() {
		if row.Key == plan {
			return row
		}
	}
	t.Fatalf("no row of %s", plan)
	return nil
}

// Goes on from the open step, as a person who read what it shows.
func testPlanContinue(t *testing.T, vc *SidecarPersonalPlansViewController, kind string) {
	t.Helper()
	step := vc.GetSnapshot().Step
	if step == nil || step.Kind != kind || step.Revision == "" {
		t.Fatalf("the step is not %s: %+v", kind, step)
	}
	vc.Proceed(step.Revision)
	sidecarViewSettle()
}

func testPlanStepKind(vc *SidecarPersonalPlansViewController) string {
	step := vc.GetSnapshot().Step
	if step == nil {
		return ""
	}
	return step.Kind
}

func TestSidecarPersonalPlansOfferWhatFitsEachState(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		names := []string{}
		for _, row := range vc.GetSnapshot().Plans.getAll() {
			names = append(names, row.Key+" "+row.Name+" "+row.Company)
		}
		connect.AssertEqual(t, names, []string{"chatgpt ChatGPT OpenAI", "grok Grok xAI", "google Google AI Google"})
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadContent)
		connect.AssertEqual(t, source.counted("machines"), 0)

		for _, test := range []struct {
			state   string
			account string
			// connect, replace, disconnect
			can []bool
		}{
			{state: SidecarPersonalPlanNotConnected, can: []bool{true, false, false}},
			{state: SidecarPersonalPlanActive, account: "@person", can: []bool{false, true, true}},
			{state: SidecarPersonalPlanLimited, account: "@person", can: []bool{false, true, true}},
			{state: SidecarPersonalPlanRejected, account: "@person", can: []bool{false, true, true}},
			{state: SidecarPersonalPlanWaiting, account: "@person", can: []bool{true, false, false}},
			// no sign-in starts to a plan that is off. A login kept here may still
			// be ended
			{state: SidecarPersonalPlanOff, can: []bool{false, false, false}},
			{state: SidecarPersonalPlanOff, account: "@person", can: []bool{false, false, true}},
		} {
			source.connect(SidecarPersonalPlanGrok, test.state, test.account)
			row := testPlanRow(t, vc, SidecarPersonalPlanGrok)
			connect.AssertEqual(t, []bool{row.CanConnect, row.CanReplace, row.CanDisconnect}, test.can)
			// an act that is not offered does nothing
			for i, ask := range []func(plan string){vc.Connect, vc.Replace, vc.Disconnect} {
				ask(SidecarPersonalPlanGrok)
				sidecarViewSettle()
				connect.AssertEqual(t, vc.GetSnapshot().Step != nil, test.can[i])
				vc.Cancel()
				sidecarViewSettle()
			}
		}
		connect.AssertEqual(t, len(source.taken()), 0)

		// where the company's page can't come back to, a login can still be ended
		source.setLogin(SidecarPersonalPlanChatGpt, func(login *sidecarPersonalPlan) {
			login.state, login.account, login.connectError = SidecarPersonalPlanActive, "Personal", SidecarPersonalPlanErrorNoReturn
		})
		row := testPlanRow(t, vc, SidecarPersonalPlanChatGpt)
		connect.AssertEqual(t, []any{row.CanReplace, row.CanDisconnect, row.ConnectError}, []any{false, true, SidecarPersonalPlanErrorNoReturn})
	})
}

func TestSidecarPersonalPlansShowWhichAppsMayUseOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		apps := func(here bool, other bool) []*sidecarPlanAllowed {
			return []*sidecarPlanAllowed{
				{here: true, harness: "codex", name: "Codex", allowed: here, warning: "Codex will use your plan."},
				{deviceId: testPlanLaptop, deviceName: "laptop", harness: "claude", name: "Claude Code", allowed: other},
			}
		}
		for _, state := range []string{
			SidecarPersonalPlanNotConnected, SidecarPersonalPlanRejected, SidecarPersonalPlanOff, SidecarPersonalPlanWaiting,
			SidecarPersonalPlanActive, SidecarPersonalPlanLimited,
		} {
			source.setLogin(SidecarPersonalPlanGrok, func(login *sidecarPersonalPlan) {
				login.state, login.account, login.allowed = state, "@person", apps(false, true)
			})
			row := testPlanRow(t, vc, SidecarPersonalPlanGrok)
			works := state == SidecarPersonalPlanActive || state == SidecarPersonalPlanLimited
			connect.AssertEqual(t, []any{0 < row.Apps.Len(), row.AppsWarn}, []any{works, works})
		}
		// off at first: no warning until one is on
		source.setLogin(SidecarPersonalPlanGrok, func(login *sidecarPersonalPlan) { login.allowed = apps(false, false) })
		row := testPlanRow(t, vc, SidecarPersonalPlanGrok)
		connect.AssertEqual(t, []any{row.AppsWarn, row.Apps.Get(0).Here, row.Apps.Get(1).DeviceName}, []any{false, true, "laptop"})

		// on only past its warning, and only the switch of this computer
		vc.SetAllowed(SidecarPersonalPlanGrok, "claude", true)
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), "")
		vc.SetAllowed(SidecarPersonalPlanGrok, "codex", true)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Step.Text, "Codex will use your plan.")
		connect.AssertEqual(t, len(source.taken()), 0)
		testPlanContinue(t, vc, SidecarPersonalPlanStepNotice)
		connect.AssertEqual(t, source.taken(), []string{"allow grok codex true"})

		// off at once
		source.setLogin(SidecarPersonalPlanGrok, func(login *sidecarPersonalPlan) { login.allowed = apps(true, false) })
		connect.AssertEqual(t, testPlanRow(t, vc, SidecarPersonalPlanGrok).AppsWarn, true)
		vc.SetAllowed(SidecarPersonalPlanGrok, "codex", false)
		sidecarViewSettle()
		connect.AssertEqual(t, source.taken(), []string{"allow grok codex true", "allow grok codex false"})

		// the limit's choice, at once and only when it is another
		vc.SetLimitWait(SidecarPersonalPlanGrok, false)
		vc.SetLimitWait(SidecarPersonalPlanGrok, true)
		vc.SetLimitWait(SidecarPersonalPlanChatGpt, true)
		sidecarViewSettle()
		connect.AssertEqual(t, source.taken()[2:], []string{"wait grok true"})
	})
}

func TestSidecarPersonalPlansShowNoticeAndTermsBeforeASignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		vc.Connect(SidecarPersonalPlanGrok)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Step.Text, testPlanGrokNotice)
		// one step at a time
		vc.Connect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Step.Plan, SidecarPersonalPlanGrok)
		testPlanContinue(t, vc, SidecarPersonalPlanStepNotice)
		step := vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{step.Kind, step.Text, step.ExposedLines.Len(), step.PrivateLines.Len()}, []any{SidecarPersonalPlanStepDisclosure, "Uses your own plan.", 1, 1})
		connect.AssertEqual(t, len(source.taken()), 0)
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		connect.AssertEqual(t, source.taken(), []string{"ack plan:grok 1", "connect grok"})
		connect.AssertEqual(t, testPlanStepKind(vc), "")

		// ChatGPT has no notice
		vc.Connect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		connect.AssertEqual(t, source.taken()[2:], []string{"ack plan:chatgpt 1", "connect chatgpt"})

		// left on the way, nothing goes
		vc.Connect(SidecarPersonalPlanGrok)
		vc.Cancel()
		vc.Proceed("")
		vc.Connect(SidecarPersonalPlanGrok)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepNotice)
		vc.Cancel()
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), "")
		connect.AssertEqual(t, len(source.taken()), 4)
	})
}

func TestSidecarPersonalPlansShowChangedTermsAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		vc.Connect(SidecarPersonalPlanGrok)
		sidecarViewSettle()
		shown := vc.GetSnapshot().Step
		source.setLogin(SidecarPersonalPlanGrok, func(login *sidecarPersonalPlan) { login.notice = "Second" })
		vc.Proceed(shown.Revision)
		sidecarViewSettle()
		step := vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{step.Kind, step.Text, step.Changed}, []any{SidecarPersonalPlanStepNotice, "Second", true})
		testPlanContinue(t, vc, SidecarPersonalPlanStepNotice)
		shown = vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{shown.Kind, shown.Changed}, []any{SidecarPersonalPlanStepDisclosure, false})
		source.setLogin(SidecarPersonalPlanGrok, func(login *sidecarPersonalPlan) { login.disclosure = testPlanTerms("grok", 2) })
		vc.Proceed(shown.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Step.Changed, true)
		connect.AssertEqual(t, len(source.taken()), 0)
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		connect.AssertEqual(t, source.taken(), []string{"ack plan:grok 2", "connect grok"})

		// a change that comes as the person's word is kept starts no sign-in
		source.update(func() {
			source.acted = func(act string) {
				if strings.HasPrefix(act, "ack") {
					source.logins[1].disclosure = testPlanTerms("grok", 3)
				}
			}
		})
		vc.Connect(SidecarPersonalPlanGrok)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepNotice)
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		connect.AssertEqual(t, source.taken()[2:], []string{"ack plan:grok 2"})
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Step == nil, snapshot.ErrorPlan, snapshot.ErrorId}, []any{true, SidecarPersonalPlanGrok, SidecarPersonalPlanErrorChanged})
		vc.ClearError()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, "")
	})
}

func TestSidecarPersonalPlansNeverActOnAnotherLogin(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		source.connect(SidecarPersonalPlanChatGpt, SidecarPersonalPlanActive, "First")
		vc.Disconnect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		shown := vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{shown.Kind, shown.Act, shown.PlanName, shown.Company}, []any{SidecarPersonalPlanStepConfirm, SidecarPersonalPlanDisconnect, "ChatGPT", "OpenAI"})
		// told of it, the question goes
		source.connect(SidecarPersonalPlanChatGpt, SidecarPersonalPlanActive, "Other")
		connect.AssertEqual(t, testPlanStepKind(vc), "")
		vc.Proceed(shown.Revision)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.taken()), 0)

		// not told of it yet, the act finds out
		vc.Disconnect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		source.update(func() { source.logins[0].account = "Third" })
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		connect.AssertEqual(t, len(source.taken()), 0)
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, SidecarPersonalPlanErrorChanged)
		connect.AssertEqual(t, testPlanRow(t, vc, SidecarPersonalPlanChatGpt).Account, "Third")

		vc.Disconnect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		connect.AssertEqual(t, source.taken(), []string{"disconnect chatgpt"})

		// a Replace asks, then goes through the sign-in's steps
		vc.Replace(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		connect.AssertEqual(t, source.taken()[1:], []string{"ack plan:chatgpt 1", "replace chatgpt"})

		// a plan that can't be read any more closes the question about it
		vc.Replace(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		source.update(func() { source.left = true })
		connect.AssertEqual(t, []any{vc.GetSnapshot().Read.State, testPlanStepKind(vc)}, []any{SidecarReadNotAllowed, ""})
	})
}

func TestSidecarPersonalPlansSignInShowsItsPages(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, app := openTestPersonalPlans(ownerCtx, t, source)
		source.company = make(chan struct{})
		source.pages = []*sidecarPersonalPlanPage{{code: "ABCD-EFGH", address: "https://company.example/device", expireMillis: testPlanMillis}}
		start := func(plan string) {
			vc.Connect(plan)
			sidecarViewSettle()
			if plan == SidecarPersonalPlanGrok {
				testPlanContinue(t, vc, SidecarPersonalPlanStepNotice)
			}
			testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		}
		start(SidecarPersonalPlanGrok)
		step := vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{step.Kind, step.Code, step.Address, step.ExpireMillis, step.Revision},
			[]any{SidecarPersonalPlanStepCode, "ABCD-EFGH", "https://company.example/device", testPlanMillis, ""})
		// the person goes to the company's page: the page is hidden, and the
		// sign-in goes on
		vc.Stop()
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), SidecarPersonalPlanStepCode)
		vc.Start()
		sidecarViewSettle()
		source.update(func() { source.logins[1].state, source.logins[1].account = SidecarPersonalPlanActive, "@person" })
		source.company <- struct{}{}
		sidecarViewSettle()
		connect.AssertEqual(t, []any{testPlanStepKind(vc), testPlanRow(t, vc, SidecarPersonalPlanGrok).Account}, []any{"", "@person"})

		// a page that the app opens
		opened := make(chan struct{})
		source.company = nil
		source.pages = []*sidecarPersonalPlanPage{{open: func(ctx context.Context) error {
			select {
			case <-opened:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}}
		start(SidecarPersonalPlanChatGpt)
		connect.AssertEqual(t, testPlanStepKind(vc), SidecarPersonalPlanStepBrowser)
		opened <- struct{}{}
		sidecarViewSettle()
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId}, []any{"", ""})

		// one that a desktop's own browser opens: again while it waits, and never after
		openedCount, opens := 0, false
		source.pages = []*sidecarPersonalPlanPage{{openAgain: func() (ok bool) {
			source.update(func() {
				openedCount += 1
				ok = opens
			})
			return
		}}}
		source.company = make(chan struct{})
		start(SidecarPersonalPlanChatGpt)
		connect.AssertEqual(t, []string{testPlanStepKind(vc), vc.GetSnapshot().Step.SignInPageId}, []string{SidecarPersonalPlanStepBrowser, SidecarSignInPageNotOpened})
		source.update(func() { opens = true })
		vc.OpenPageAgain()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Step.SignInPageId, SidecarSignInPageOpened)
		source.company <- struct{}{}
		sidecarViewSettle()
		vc.OpenPageAgain()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId, openedCount}, []any{"", "", 2})
		source.company = nil
		source.pages = []*sidecarPersonalPlanPage{{open: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}}}

		// left: it ends, its late answer shows nothing, and another can start
		start(SidecarPersonalPlanChatGpt)
		vc.Cancel()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId}, []any{"", ""})
		source.pages = []*sidecarPersonalPlanPage{{account: "Former", newAccount: "Current"}}
		start(SidecarPersonalPlanChatGpt)
		step = vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{step.Kind, step.Account, step.NewAccount}, []any{SidecarPersonalPlanStepAccount, "Former", "Current"})
		testPlanContinue(t, vc, SidecarPersonalPlanStepAccount)
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId}, []any{"", ""})

		// not agreed to: the sign-in ends
		start(SidecarPersonalPlanChatGpt)
		vc.Cancel()
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), "")

		// a refusal says which
		source.actErr = &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorNotReleased}
		vc.Connect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.ErrorAct, snapshot.ErrorPlan, snapshot.ErrorId},
			[]any{SidecarPersonalPlanConnect, SidecarPersonalPlanChatGpt, SidecarPersonalPlanErrorNotReleased})

		// nothing that the app holds names a login's secret
		last, _ := app.lastSnapshot()
		for _, word := range []string{"token", "secret", "password", "cookie"} {
			connect.AssertEqual(t, strings.Contains(strings.ToLower(sidecarTestJson(t, last)), word), false)
		}
	})
}

// A page that is closed during a sign-in ends it: the harness fails on what is
// left running.
func TestSidecarPersonalPlansCloseEndsASignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		source.company = make(chan struct{})
		for _, pages := range [][]*sidecarPersonalPlanPage{
			{{code: "ABCD", address: "https://company.example/device"}},
			{{account: "Former", newAccount: "Current"}},
		} {
			source.pages = pages
			vc, _ := openTestPersonalPlans(ownerCtx, t, source)
			vc.Connect(SidecarPersonalPlanChatGpt)
			sidecarViewSettle()
			testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
			vc.Close()
			synctest.Wait()
		}
	})
}

func TestSidecarPersonalPlansReadFailuresAndBursts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		source.readErr = errors.New("closed")
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		connect.AssertEqual(t, []any{vc.GetSnapshot().Read.State, vc.GetSnapshot().Read.CanRetry}, []any{SidecarReadFailed, true})
		source.update(func() { source.readErr = nil })
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadContent)

		// a thousand changes are one read, and one more after it
		reads := source.counted("plans")
		source.update(func() { source.delay = time.Second })
		for range 1000 {
			source.changed()
		}
		sidecarViewSettle()
		connect.AssertEqual(t, source.counted("plans")-reads <= 2, true)

		// what was read stays through a failure, and through a network that is
		// not there
		source.update(func() { source.readErr = &sidecarReadError{offline: true} })
		vc.Refresh()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Read.Stale, snapshot.Plans.Len()}, []any{SidecarReadContent, SidecarStaleOffline, 3})

		// a device that is no person's sees none of it
		source.update(func() { source.readErr = &sidecarReadError{state: SidecarReadNotAllowed} })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Plans.Len()}, []any{SidecarReadNotAllowed, 0})
	})
}

func testOpenMachines(t *testing.T, vc *SidecarPersonalPlansViewController) {
	t.Helper()
	vc.Connect(SidecarPersonalPlanGoogle)
	sidecarViewSettle()
	if testPlanStepKind(vc) == SidecarPersonalPlanStepDisclosure {
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
	}
}

func TestSidecarPersonalPlansMachinesWaitForTheirTerms(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		vc.Connect(SidecarPersonalPlanGoogle)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.MachinesOpen, snapshot.Machines.Len(), snapshot.Step.Kind}, []any{true, 0, SidecarPersonalPlanStepDisclosure})
		vc.AskMachine(testPlanLaptop, SidecarPlanMachineSignIn)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.taken()), 0)
		// leaving the terms leaves the page
		vc.Cancel()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{vc.GetSnapshot().MachinesOpen, testPlanStepKind(vc)}, []any{false, ""})

		testOpenMachines(t, vc)
		connect.AssertEqual(t, source.taken(), []string{"ack plan:google 1"})
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.MachineCount, snapshot.MoreMachines, snapshot.Step == nil}, []any{2, false, true})
		// the one that a restart signed out stands before one that never was
		connect.AssertEqual(t, []string{snapshot.Machines.Get(0).State, snapshot.Machines.Get(1).State}, []string{SidecarPlanMachineRestarted, SidecarPlanMachineSignedOut})

		// not part of this version yet: no terms to agree to for nothing
		vc.CloseMachines()
		source.update(func() {
			source.google.disclosure = testPlanTerms("google", 2)
			source.machinesErr = &sidecarReadError{state: SidecarReadUnavailable}
		})
		source.changed()
		sidecarViewSettle()
		vc.Connect(SidecarPersonalPlanGoogle)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.MachinesOpen, snapshot.MachinesRead.State, snapshot.Step == nil}, []any{true, SidecarReadUnavailable, true})
	})
}

func TestSidecarPersonalPlansMachineSignIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		testOpenMachines(t, vc)
		vc.AskMachine(testPlanLaptop, SidecarPlanMachineSignIn)
		sidecarViewSettle()
		step := vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{step.Kind, step.Address, step.MachineName}, []any{SidecarPersonalPlanStepRelay, testPlanAddress, "Desk"})
		connect.AssertEqual(t, source.taken()[1:], []string{"sign_in " + testPlanLaptop})
		// while the person is at Google's page
		vc.Stop()
		sidecarViewSettle()
		vc.Start()
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), SidecarPersonalPlanStepRelay)

		for _, code := range []string{"", "  ", "two words", "a\rb", "a\nb", "a\tb", strings.Repeat("x", 1025), "\U0001f642"} {
			vc.SendCode(code)
			sidecarViewSettle()
			connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId}, []any{SidecarPersonalPlanStepRelay, SidecarPersonalPlanErrorCode})
		}
		connect.AssertEqual(t, len(source.taken()), 2)
		// one code goes once
		vc.SendCode(" " + strings.Repeat("x", 1024) + "\n")
		vc.SendCode("again")
		sidecarViewSettle()
		connect.AssertEqual(t, source.taken()[2:], []string{"sign_in " + testPlanLaptop + " with a code"})
		connect.AssertEqual(t, testPlanStepKind(vc), "")

		// an enclave that started again is another one: its page is gone
		vc.AskMachine(testPlanEnclave, SidecarPlanMachineSignIn)
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), SidecarPersonalPlanStepRelay)
		source.update(func() { source.computer[1].incarnation = testPlanLaptop })
		vc.SendCode("single")
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.taken()), 4)
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, SidecarPersonalPlanErrorChanged)
		vc.AskMachine(testPlanEnclave, SidecarPlanMachineSignIn)
		sidecarViewSettle()
		source.update(func() { source.computer[1].incarnation = testPlanIncarnation })
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId}, []any{"", SidecarPersonalPlanErrorChanged})

		// signed in on another device: there is nothing left to send
		vc.AskMachine(testPlanLaptop, SidecarPlanMachineSignIn)
		sidecarViewSettle()
		source.update(func() { source.computer[0].state, source.computer[0].account = SidecarPlanMachineSignedIn, "A" })
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId}, []any{"", ""})
	})
}

func TestSidecarPersonalPlansMachineActs(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		testOpenMachines(t, vc)
		row := func(machineId string) *SidecarPlanMachineRow {
			for _, row := range vc.GetSnapshot().Machines.getAll() {
				if row.Key == machineId {
					return row
				}
			}
			t.Fatal("no row")
			return nil
		}
		for _, test := range []struct {
			state    string
			canSetUp bool
			// sign in, set up, disconnect, the sandbox
			can []bool
		}{
			{state: SidecarPlanMachineNotFound, can: []bool{false, false, false, false}},
			{state: SidecarPlanMachineNotFound, canSetUp: true, can: []bool{false, true, false, false}},
			{state: SidecarPlanMachineTooOld, canSetUp: true, can: []bool{false, true, false, false}},
			{state: SidecarPlanMachineSignedOut, can: []bool{true, false, false, false}},
			{state: SidecarPlanMachineRestarted, can: []bool{true, false, false, false}},
			{state: SidecarPlanMachineSignedIn, can: []bool{false, false, true, true}},
			{state: SidecarPlanMachineStopped, can: []bool{false, false, false, false}},
			{state: SidecarPlanMachineUnavailable, can: []bool{false, false, false, false}},
		} {
			source.update(func() { source.computer[1].state, source.computer[1].canSetUp = test.state, test.canSetUp })
			source.changed()
			sidecarViewSettle()
			shown := row(testPlanEnclave)
			connect.AssertEqual(t, []bool{shown.CanSignIn, shown.CanSetUp, shown.CanDisconnect, shown.CanSetSandbox}, test.can)
		}
		connect.AssertEqual(t, len(source.taken()), 1)

		// set up asks first, and its sign-in follows
		source.update(func() { source.computer[1].state, source.computer[1].canSetUp = SidecarPlanMachineNotFound, true })
		source.changed()
		sidecarViewSettle()
		source.update(func() {
			source.acted = func(act string) {
				source.computer[1].state, source.computer[1].canSetUp = SidecarPlanMachineSignedOut, false
			}
		})
		vc.AskMachine(testPlanEnclave, SidecarPlanMachineSetup)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		connect.AssertEqual(t, source.taken()[1:], []string{"set_up " + testPlanEnclave})
		connect.AssertEqual(t, testPlanStepKind(vc), SidecarPersonalPlanStepRelay)
		vc.Cancel()
		source.update(func() { source.acted = nil })

		source.update(func() { source.computer[0].state, source.computer[0].account = SidecarPlanMachineSignedIn, "A" })
		source.changed()
		vc.AskMachine(testPlanLaptop, SidecarPlanMachineSandboxOn)
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), "")
		vc.AskMachine(testPlanLaptop, SidecarPlanMachineSandboxOff)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		vc.AskMachine(testPlanLaptop, SidecarPlanMachineDisconnect)
		sidecarViewSettle()
		// it moved before the person answered, unseen
		source.update(func() { source.computer[0].account = "B" })
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		connect.AssertEqual(t, source.taken()[2:], []string{"sandbox_off " + testPlanLaptop})
		connect.AssertEqual(t, vc.GetSnapshot().ErrorId, SidecarPersonalPlanErrorChanged)
		vc.AskMachine(testPlanLaptop, SidecarPlanMachineDisconnect)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		connect.AssertEqual(t, source.taken()[3:], []string{"disconnect_machine " + testPlanLaptop})
	})
}

func TestSidecarPersonalPlansJoinOffersByMachine(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		accepted := testPlanTerms("google", 1)
		accepted.accepted = true
		source.google.disclosure, source.google.state = accepted, SidecarPersonalPlanActive
		source.computer[0].state, source.computer[0].account = SidecarPlanMachineSignedIn, "A"
		source.offers = []*sidecarPlanOffer{{
			machineId: testPlanLaptop, machineName: "Desk", version: "1.5.4", account: "A", plan: "Ultra", models: []string{"Alpha"}, sandbox: true,
			credits: true, updatedMillis: testPlanMillis, limits: []sidecarPlanLimit{{group: "flash", window: "day", leftBasisPoints: 2500, resetMillis: testPlanMillis}},
		}}
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		shown := testPlanRow(t, vc, SidecarPersonalPlanGoogle)
		connect.AssertEqual(t, []any{shown.Machines.Len(), shown.Machines.Get(0).Plan, shown.CanDisconnect}, []any{1, "Ultra", false})
		testOpenMachines(t, vc)
		connect.AssertEqual(t, len(source.taken()), 0)
		rows := vc.GetSnapshot().Machines.getAll()
		connect.AssertEqual(t, []any{rows[0].Key, rows[0].Plan, rows[0].Models.getAll(), rows[0].Limits.Get(0).LeftBasisPoints, rows[0].Credits},
			[]any{testPlanLaptop, "Ultra", []string{"Alpha"}, int64(2500), true})
		// the other has the same name, and nothing of it
		connect.AssertEqual(t, []any{rows[1].Models.Len(), rows[1].UpdatedMillis}, []any{0, int64(0)})
		// another login is there now
		source.update(func() { source.computer[0].account = "B" })
		source.changed()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Machines.Get(0).Models.Len(), 0)
	})
}

func TestSidecarPersonalPlansManyMachines(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		source.google.disclosure.accepted = true
		source.computer = nil
		for i := range 1000 {
			source.computer = append(source.computer, sidecarPlanMachine{machineId: fmt.Sprintf("machine-%04d", i), name: fmt.Sprintf("Box %d", i), state: SidecarPlanMachineSignedOut})
		}
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		testOpenMachines(t, vc)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Machines.Len(), snapshot.MachineCount, snapshot.MoreMachines}, []any{100, 1000, true})
		vc.LoadMoreMachines()
		sidecarViewSettle()
		connect.AssertEqual(t, vc.GetSnapshot().Machines.Len(), 200)
		reads := source.counted("machines")
		vc.SetMachineQuery("BOX 77")
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		// each word is found anywhere: 77, 177 to 977 and 770 to 779
		connect.AssertEqual(t, []any{snapshot.MachineCount, snapshot.MoreMachines}, []any{19, false})
		connect.AssertEqual(t, source.counted("machines"), reads)
	})
}

const testPlansTerms = `{"policy_version":4,"locale":"en","disclosures":[
	{"id":"plan:chatgpt","version":1,"locale":"en","summary":"Plan one","exposed":["All turns"]},
	{"id":"plan:grok","version":3,"revision":1,"locale":"en","summary":"Plan two","private":["Login"],"acknowledged":3}
]}`

const testPlansLogin = `{"id":"chatgpt","account":"Personal","state":"limited","reports":[{"device_id":"` + testPlanLaptop + `","harnesses":["claude"]}],
	"limit":{"plan":"chatgpt","reset_at_ms":12345}}`

func testPersonalPlansOf(views string, terms string, notice string) (*sidecarPersonalPlans, error) {
	list, disclosures := []*sidecar.PlanView{}, &sidecar.ComputeDisclosureList{}
	if err := errors.Join(json.Unmarshal([]byte(views), &list), json.Unmarshal([]byte(terms), disclosures)); err != nil {
		return nil, err
	}
	return sidecarPersonalPlansOf(list, disclosures, notice)
}

func TestSidecarPersonalPlansOfTheCoresAnswer(t *testing.T) {
	plans, err := testPersonalPlansOf("["+testPlansLogin+"]", testPlansTerms, "Notice")
	connect.AssertEqual(t, err, nil)
	login, grok := plans.logins[0], plans.logins[1]
	connect.AssertEqual(t, []any{login.state, login.resetMillis, login.account}, []any{SidecarPersonalPlanLimited, int64(12345), "Personal"})
	connect.AssertEqual(t, len(login.allowed), 2)
	connect.AssertEqual(t, []sidecarPlanAllowed{*login.allowed[0], *login.allowed[1]}, []sidecarPlanAllowed{
		{deviceId: testPlanLaptop, harness: "codex", name: "Codex"},
		{deviceId: testPlanLaptop, harness: "claude", name: "Claude Code", allowed: true},
	})
	connect.AssertEqual(t, []any{grok.state, grok.notice, grok.disclosure.accepted, grok.disclosure.revision}, []any{SidecarPersonalPlanNotConnected, "Notice", true, int64(1)})
	// the policy says nothing of Google: no sign-in to it starts
	connect.AssertEqual(t, []any{plans.google.state, plans.google.connectError, plans.google.takes(SidecarPersonalPlanConnect)},
		[]any{SidecarPersonalPlanOff, SidecarPersonalPlanErrorOff, false})

	waiting := strings.Replace(testPlansLogin, `{"id"`, `{"waiting":"Waiting for another of your devices","id"`, 1)
	plans, err = testPersonalPlansOf("["+waiting+"]", testPlansTerms, "Notice")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []any{plans.logins[0].state, plans.logins[0].takes(SidecarPersonalPlanConnect), plans.logins[0].takes(SidecarPersonalPlanDisconnect)},
		[]any{SidecarPersonalPlanWaiting, true, false})

	for _, test := range []struct {
		old string
		new string
	}{
		{old: "limited", new: "unknown"}, {old: "12345", new: "-1"}, {old: `"plan":"chatgpt"`, new: `"plan":"grok"`}, {old: `"claude"`, new: `"unknown"`},
		{old: testPlanLaptop, new: "00000000-0000-0000-0000-000000000000"}, {old: `"id":"chatgpt"`, new: `"id":"another"`},
		{old: `"limited"`, new: `"active"`},
	} {
		if _, err := testPersonalPlansOf("["+strings.Replace(testPlansLogin, test.old, test.new, 1)+"]", testPlansTerms, "Notice"); err == nil {
			t.Errorf("%s was taken for %s", test.new, test.old)
		}
	}
	for _, words := range [][]string{
		{"[" + testPlansLogin + "," + testPlansLogin + "]", testPlansTerms, "Notice"},
		{"[]", testPlansTerms, ""},
		{"[]", strings.Replace(testPlansTerms, `"plan:grok"`, `"plan:chatgpt"`, 1), "Notice"},
		{"[]", strings.Replace(testPlansTerms, `"Plan two"`, `""`, 1), "Notice"},
	} {
		if _, err := testPersonalPlansOf(words[0], words[1], words[2]); err == nil {
			t.Errorf("taken: %v", words)
		}
	}
}

const testPlansOffer = `{"id":"google","state":"active","managed":{"session":"plan:google","harness":"agy","kind":"managed",
	"machine_id":"` + testPlanLaptop + `","host":"Desk","version":"1.5.4","updated_at_ms":1797465600000,"account":"A","plan":"Ultra",
	"credits":true,"sandbox_enabled":true,"models":[{"id":"alpha","name":"Alpha"}],
	"limits":[{"group":"flash","window":"day","left":0.25,"resets":"2026-12-18T07:00:00Z"}]}}`

func TestSidecarPersonalPlansOffers(t *testing.T) {
	plans, err := testPersonalPlansOf("["+testPlansOffer+"]", testPlansTerms, "Notice")
	connect.AssertEqual(t, err, nil)
	offer := plans.offers[0]
	connect.AssertEqual(t, []any{offer.machineId, offer.account, offer.plan, offer.models, offer.credits, offer.limits[0].leftBasisPoints},
		[]any{testPlanLaptop, "A", "Ultra", []string{"Alpha"}, true, int64(2500)})
	connect.AssertEqual(t, plans.google.state, SidecarPersonalPlanActive)
	// one that is not whole says nothing, and hides no other plan
	for _, test := range [][]string{{`"managed"`, `"changed"`}, {"0.25", "1.25"}, {`"active"`, `"off"`}, {`"Alpha"`, `""`}, {`"account":"A"`, `"account":""`}} {
		plans, err := testPersonalPlansOf("["+strings.Replace(testPlansOffer, test[0], test[1], 1)+"]", testPlansTerms, "Notice")
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, []any{len(plans.offers), len(plans.logins)}, []any{0, 2})
	}
	machine := &sidecarPlanMachine{machineId: testPlanLaptop, name: "Desk", state: SidecarPlanMachineSignedIn, version: "1.5.4", account: "A", sandbox: true}
	connect.AssertEqual(t, offer.of(machine), true)
	for _, change := range []func(machine *sidecarPlanMachine){
		func(machine *sidecarPlanMachine) { machine.machineId = testPlanEnclave },
		func(machine *sidecarPlanMachine) { machine.version = "1.9.0" },
		func(machine *sidecarPlanMachine) { machine.account = "B" },
		func(machine *sidecarPlanMachine) { machine.sandbox = false },
		func(machine *sidecarPlanMachine) { machine.plan = "Pro" },
		func(machine *sidecarPlanMachine) { machine.incarnation, machine.enclave = testPlanIncarnation, true },
		func(machine *sidecarPlanMachine) { machine.state = SidecarPlanMachineSignedOut },
	} {
		other := *machine
		change(&other)
		connect.AssertEqual(t, offer.of(&other), false)
	}
	for _, test := range []struct {
		left        float64
		basisPoints int64
	}{{left: 0, basisPoints: 0}, {left: 1, basisPoints: 10000}, {left: 0.57, basisPoints: 5700}, {left: 0.29, basisPoints: 2900}, {left: 0.99999, basisPoints: 9999}, {left: 0.00005, basisPoints: 0}} {
		connect.AssertEqual(t, sidecarPlanLeftOf(test.left), test.basisPoints)
	}
	connect.AssertEqual(t, sidecarPlanOfferOf(&sidecar.PlanView{State: sidecar.ConnectionStateActive, Managed: &sidecar.GooglePlanOffer{
		Session: "plan:google", Harness: "agy", Kind: "managed", MachineId: sidecar.NewId(), Account: "A", UpdatedAtMs: 1,
		Limits: []sidecar.GooglePlanLimit{{Group: "flash", Window: "day", Left: math.NaN()}},
	}}) == nil, true)
}

// The errors that sidecar.PlanControlError passes on, less those that name
// something of the call's.
var sidecarPlanControlErrors = []error{
	sidecar.ErrPlanSigninDark, sidecar.ErrPlanNotConnected, sidecar.ErrPlanNotRevoked, sidecar.ErrPlanWaitingForDevice, sidecar.ErrPlanEndNoCopy,
	sidecar.ErrPlanOff, sidecar.ErrConnectDeclined, sidecar.ErrConnectReplaced, sidecar.ErrSidecarOtherMember, sidecar.ErrPlanSigninExpired,
	sidecar.ErrPlanSigninPlatform, sidecar.ErrPlanSigninDenied,
	sidecar.ErrPlanSigninLapsed, sidecar.ErrPlanSigninFailed, sidecar.ErrGooglePlanGateway, sidecar.ErrGooglePlanVersion,
	sidecar.ErrGooglePlanMachine, sidecar.ErrGooglePlanRestart, sidecar.ErrGooglePlanStopped,
	sidecar.ErrPlanTierRefused, sidecar.ErrPlanLoginStands, sidecar.ErrPlanLoginChanged, sidecar.ErrPlanSigninSpent,
	sidecar.ErrPlanDiscovery, sidecar.ErrPlanSigninRedirect, sidecar.ErrPlanAccountMismatch,
}

// Every error of the core is told by an id that the apps have words for, and
// one that a daemon tells by its words is the same one.
func TestSidecarPersonalPlansErrors(t *testing.T) {
	for _, err := range sidecarPlanControlErrors {
		var planError *sidecarPersonalPlanError
		if errors.Is(err, sidecar.ErrGooglePlanGateway) {
			// no act of this page makes it
			continue
		}
		if !errors.As(sidecarPersonalPlanActError(err), &planError) || planError.id == "" {
			t.Errorf("%v has no id", err)
		}
		connect.AssertEqual(t, sidecarPlanControlError(&sidecarControlError{Message: err.Error()}), err)
	}
	connect.AssertEqual(t, sidecarPlanControlError(errSidecarRemoteOffline), errSidecarRemoteOffline)
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(sidecarPersonalPlanActError(errSidecarRemoteOffline)), SidecarPersonalPlanErrorOffline)
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(errors.New("a word of the company's")), SidecarPersonalPlanErrorFailed)
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(context.Canceled), "")
	connect.AssertEqual(t, sidecarPlanControlError(&sidecarControlError{Message: "anything else"}), sidecar.ErrPlanSigninRefused)
}
