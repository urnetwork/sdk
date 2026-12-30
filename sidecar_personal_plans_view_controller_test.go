//go:build !ios_extension && !js

package sdk

// The page of the person's plans over a source that is not real: no test
// reaches a company. Ported from Android's PlansScreenModelTest,
// PlansPresentationTest, PersonalPlanJsonTest and PhonePlansControllerTest,
// which this replaces.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	testPlanGrokNotice = "xAI decides."
	// 2026-12-16T12:00:00Z
	testPlanMillis = int64(1_797_422_400_000)
)

type testPersonalPlansSource struct {
	stateLock sync.Mutex
	left      bool
	delay     time.Duration
	// what was asked for, in order, "plans" left out
	acts   []string
	counts map[string]int

	logins []sidecarPersonalPlan

	readErr error
	actErr  error
	// runs with the lock held, as an act is made
	acted func(act string)
	// the pages of a sign-in, in order
	pages []*sidecarPersonalPlanPage
	// a sign-in waits for this, nil for none
	company chan struct{}
	// what a sign-in ends with after its pages
	signInErr error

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
	plans := &sidecarPersonalPlans{}
	for _, login := range self.logins {
		next := login
		plans.logins = append(plans.logins, &next)
	}
	return plans, nil
}

func (self *testPersonalPlansSource) acknowledge(ctx context.Context, disclosure *sidecarPlanDisclosure) error {
	return self.act(ctx, fmt.Sprintf("ack %s %d", disclosure.id, disclosure.version))
}

func (self *testPersonalPlansSource) signIn(ctx context.Context, plan string, another bool, show func(ctx context.Context, page *sidecarPersonalPlanPage) (agreed bool, err error)) error {
	name := "connect " + plan
	if another {
		name = "connect another " + plan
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
	if err := ctx.Err(); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.signInErr
}

func (self *testPersonalPlansSource) disconnect(ctx context.Context, plan string) error {
	return self.act(ctx, "disconnect "+plan)
}

func (self *testPersonalPlansSource) setLimitWait(ctx context.Context, plan string, wait bool) error {
	return self.act(ctx, fmt.Sprintf("wait %s %t", plan, wait))
}

func (self *testPersonalPlansSource) setBackground(ctx context.Context, plan string, on bool) error {
	return self.act(ctx, fmt.Sprintf("background %s %t", plan, on))
}

func (self *testPersonalPlansSource) tryAgain(ctx context.Context, plan string) error {
	return self.act(ctx, "try again "+plan)
}

func (self *testPersonalPlansSource) setAllowed(ctx context.Context, plan string, harness string, allowed bool) error {
	return self.act(ctx, fmt.Sprintf("allow %s %s %t", plan, harness, allowed))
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
		connect.AssertEqual(t, names, []string{"chatgpt ChatGPT OpenAI", "grok Grok xAI"})
		connect.AssertEqual(t, vc.GetSnapshot().Read.State, SidecarReadContent)

		for _, test := range []struct {
			state   string
			account string
			known   string
			// connect, sign in again, another, disconnect, background
			can []bool
			// at once, with no step
			tryAgain bool
		}{
			{state: SidecarPersonalPlanNotConnected, can: []bool{true, false, false, false, false}},
			{state: SidecarPersonalPlanNotConnected, known: "@person", can: []bool{true, false, true, false, false}},
			{state: SidecarPersonalPlanActive, account: "@person", can: []bool{false, false, true, true, true}},
			// a plan at its end is no reason to go on with another account
			{state: SidecarPersonalPlanLimited, account: "@person", can: []bool{false, false, false, true, true}, tryAgain: true},
			{state: SidecarPersonalPlanRejected, account: "@person", can: []bool{false, true, true, true, true}},
			{state: SidecarPersonalPlanNotEligible, account: "@person", can: []bool{false, false, true, true, true}, tryAgain: true},
			{state: SidecarPersonalPlanRefused, account: "@person", can: []bool{false, false, true, true, true}, tryAgain: true},
			// no sign-in starts to a plan that is off. A login kept here may still
			// be ended
			{state: SidecarPersonalPlanOff, can: []bool{false, false, false, false, false}},
			{state: SidecarPersonalPlanOff, account: "@person", can: []bool{false, false, false, true, false}},
		} {
			source.setLogin(SidecarPersonalPlanGrok, func(login *sidecarPersonalPlan) {
				login.state, login.account, login.knownAccount = test.state, test.account, test.known
			})
			row := testPlanRow(t, vc, SidecarPersonalPlanGrok)
			connect.AssertEqual(t, []bool{row.CanConnect, row.CanSignInAgain, row.CanUseAnother, row.CanDisconnect, row.CanSetBackground}, test.can)
			connect.AssertEqual(t, []any{row.CanTryAgain, row.KnownAccount, row.CanSetLimitWait}, []any{test.tryAgain, test.known, test.can[4]})
			// an act that is not offered does nothing
			for i, ask := range []func(plan string){vc.Connect, vc.Connect, vc.ConnectAnother, vc.Disconnect, func(plan string) { vc.SetBackground(plan, true) }} {
				ask(SidecarPersonalPlanGrok)
				sidecarViewSettle()
				connect.AssertEqual(t, vc.GetSnapshot().Step != nil, test.can[i] || i < 2 && (test.can[0] || test.can[1]))
				vc.Cancel()
				sidecarViewSettle()
			}
			connect.AssertEqual(t, len(source.taken()), 0)
			vc.TryAgain(SidecarPersonalPlanGrok)
			sidecarViewSettle()
			connect.AssertEqual(t, len(source.taken()) == 1, test.tryAgain)
			source.update(func() { source.acts = nil })
		}

		// where the company's page can't come back to, a login can still be ended
		source.setLogin(SidecarPersonalPlanChatGpt, func(login *sidecarPersonalPlan) {
			login.state, login.account, login.connectError = SidecarPersonalPlanActive, "Personal", SidecarPersonalPlanErrorNoReturn
		})
		row := testPlanRow(t, vc, SidecarPersonalPlanChatGpt)
		connect.AssertEqual(t, []any{row.CanUseAnother, row.CanDisconnect, row.ConnectError}, []any{false, true, SidecarPersonalPlanErrorNoReturn})
	})
}

func TestSidecarPersonalPlansShowWhichAppsMayUseOne(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		apps := func(codex bool, claude bool) []*sidecarPlanAllowed {
			return []*sidecarPlanAllowed{
				{harness: "codex", name: "Codex", allowed: codex, warning: "Codex will use your plan."},
				{harness: "claude", name: "Claude Code", allowed: claude, warning: "Claude Code will use your plan."},
			}
		}
		for _, state := range []string{
			SidecarPersonalPlanNotConnected, SidecarPersonalPlanRejected, SidecarPersonalPlanOff, SidecarPersonalPlanNotEligible, SidecarPersonalPlanRefused,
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
		connect.AssertEqual(t, []any{row.AppsWarn, row.Apps.Get(0).Key, row.Apps.Get(1).Name}, []any{false, "codex", "Claude Code"})

		// on only past its warning, and only an app there is a switch for
		vc.SetAllowed(SidecarPersonalPlanGrok, "another", true)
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

// Runs that nobody started use a plan only once the person answered a question
// about it. Taking that back asks nothing.
func TestSidecarPersonalPlansAskBeforeBackgroundUse(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestPersonalPlansSource()
		vc, _ := openTestPersonalPlans(ownerCtx, t, source)
		source.connect(SidecarPersonalPlanChatGpt, SidecarPersonalPlanActive, "Person")
		connect.AssertEqual(t, testPlanRow(t, vc, SidecarPersonalPlanChatGpt).Background, false)
		vc.SetBackground(SidecarPersonalPlanChatGpt, false)
		vc.SetBackground(SidecarPersonalPlanChatGpt, true)
		sidecarViewSettle()
		step := vc.GetSnapshot().Step
		connect.AssertEqual(t, []any{step.Kind, step.Act, step.PlanName, step.Company}, []any{SidecarPersonalPlanStepConfirm, SidecarPersonalPlanBackground, "ChatGPT", "OpenAI"})
		vc.Cancel()
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.taken()), 0)

		// asked about one account, the answer counts for no other
		vc.SetBackground(SidecarPersonalPlanChatGpt, true)
		sidecarViewSettle()
		source.update(func() { source.logins[0].account = "Other" })
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		connect.AssertEqual(t, []any{len(source.taken()), vc.GetSnapshot().ErrorId}, []any{0, SidecarPersonalPlanErrorChanged})

		vc.SetBackground(SidecarPersonalPlanChatGpt, true)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepConfirm)
		connect.AssertEqual(t, source.taken(), []string{"background chatgpt true"})
		source.setLogin(SidecarPersonalPlanChatGpt, func(login *sidecarPersonalPlan) { login.background = true })
		vc.SetBackground(SidecarPersonalPlanChatGpt, false)
		sidecarViewSettle()
		connect.AssertEqual(t, source.taken()[1:], []string{"background chatgpt false"})
		connect.AssertEqual(t, testPlanStepKind(vc), "")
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
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)
		connect.AssertEqual(t, testPlanStepKind(vc), "")

		// ChatGPT has no notice
		vc.Connect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		connect.AssertEqual(t, source.taken()[2:], []string{"ack plan:chatgpt 1", "connect chatgpt"})
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)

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
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)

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

		// another account goes through the sign-in's steps
		vc.ConnectAnother(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		connect.AssertEqual(t, source.taken()[1:], []string{"ack plan:chatgpt 1", "connect another chatgpt"})
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)

		// a plan that can't be read any more closes the question about it
		vc.Disconnect(SidecarPersonalPlanChatGpt)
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
		connect.AssertEqual(t, []any{testPlanStepKind(vc), testPlanRow(t, vc, SidecarPersonalPlanGrok).Account}, []any{SidecarPersonalPlanStepConnected, "@person"})
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)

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
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)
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
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId, openedCount}, []any{SidecarPersonalPlanStepConnected, "", 2})
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)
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
		testPlanContinue(t, vc, SidecarPersonalPlanStepConnected)
		connect.AssertEqual(t, []any{testPlanStepKind(vc), vc.GetSnapshot().ErrorId}, []any{"", ""})

		// the company could not be told that the former account's login ended: the
		// new one is connected, and what is left to do stands beside it and after it
		for _, leave := range []func(){func() { testPlanContinue(t, vc, SidecarPersonalPlanStepConnected) }, vc.Cancel} {
			source.update(func() { source.signInErr = &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorNotEnded} })
			start(SidecarPersonalPlanChatGpt)
			testPlanContinue(t, vc, SidecarPersonalPlanStepAccount)
			told := []any{SidecarPersonalPlanConnect, SidecarPersonalPlanChatGpt, SidecarPersonalPlanErrorNotEnded}
			snapshot := vc.GetSnapshot()
			connect.AssertEqual(t, append([]any{testPlanStepKind(vc)}, snapshot.ErrorAct, snapshot.ErrorPlan, snapshot.ErrorId), append([]any{SidecarPersonalPlanStepConnected}, told...))
			leave()
			sidecarViewSettle()
			snapshot = vc.GetSnapshot()
			connect.AssertEqual(t, append([]any{testPlanStepKind(vc)}, snapshot.ErrorAct, snapshot.ErrorPlan, snapshot.ErrorId), append([]any{""}, told...))
			source.update(func() { source.signInErr = nil })
		}

		// not agreed to: the sign-in ends
		start(SidecarPersonalPlanChatGpt)
		vc.Cancel()
		sidecarViewSettle()
		connect.AssertEqual(t, testPlanStepKind(vc), "")

		// a refusal says which
		source.actErr = &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorCompanyRefused}
		vc.Connect(SidecarPersonalPlanChatGpt)
		sidecarViewSettle()
		testPlanContinue(t, vc, SidecarPersonalPlanStepDisclosure)
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.ErrorAct, snapshot.ErrorPlan, snapshot.ErrorId},
			[]any{SidecarPersonalPlanConnect, SidecarPersonalPlanChatGpt, SidecarPersonalPlanErrorCompanyRefused})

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
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Read.Stale, snapshot.Plans.Len()}, []any{SidecarReadContent, SidecarStaleOffline, 2})

		// a device that is no person's sees none of it
		source.update(func() { source.readErr = &sidecarReadError{state: SidecarReadNotAllowed} })
		vc.Refresh()
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, []any{snapshot.Read.State, snapshot.Plans.Len()}, []any{SidecarReadNotAllowed, 0})
	})
}

const testPlansTerms = `{"policy_version":4,"locale":"en","disclosures":[
	{"id":"plan:chatgpt","version":1,"locale":"en","summary":"Plan one","exposed":["All turns"]},
	{"id":"plan:grok","version":3,"revision":1,"locale":"en","summary":"Plan two","private":["Login"],"acknowledged":3}
]}`

const (
	testPlansLogin = `{"id":"chatgpt","account":"Personal","state":"limited","exit":"device","harnesses":["claude"],"wait_at_limit":true,"background":true,
	"usage_url":"https://company.example/usage","limit":{"plan":"chatgpt","reset_at_ms":12345,"retry_at_ms":12345}}`
	testPlansNone = `{"id":"grok","account":"","known_account":"@person","state":"none","exit":"device","harnesses":[]}`
)

func testPersonalPlansOf(views string, terms string, notice string) (*sidecarPersonalPlans, error) {
	list, disclosures := []*sidecar.PlanView{}, &sidecar.ComputeDisclosureList{}
	if err := errors.Join(json.Unmarshal([]byte(views), &list), json.Unmarshal([]byte(terms), disclosures)); err != nil {
		return nil, err
	}
	return sidecarPersonalPlansOf(list, disclosures, notice)
}

func TestSidecarPersonalPlansOfTheCoresAnswer(t *testing.T) {
	plans, err := testPersonalPlansOf("["+testPlansLogin+","+testPlansNone+"]", testPlansTerms, "Notice")
	connect.AssertEqual(t, err, nil)
	login, grok := plans.logins[0], plans.logins[1]
	connect.AssertEqual(t, []any{login.state, login.resetMillis, login.retryMillis, login.account, login.waitAtLimit, login.background, login.usageUrl},
		[]any{SidecarPersonalPlanLimited, int64(12345), int64(12345), "Personal", true, true, "https://company.example/usage"})
	connect.AssertEqual(t, []any{grok.state, grok.knownAccount, grok.notice, grok.disclosure.accepted, grok.disclosure.revision},
		[]any{SidecarPersonalPlanNotConnected, "@person", "Notice", true, int64(1)})

	// a company that gives no reset time: only when Sidecar asks again is known
	plans, err = testPersonalPlansOf("["+strings.Replace(testPlansLogin, `"reset_at_ms":12345`, `"reset_at_ms":0`, 1)+"]", testPlansTerms, "Notice")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []any{len(plans.logins), plans.logins[0].resetMillis, plans.logins[0].retryMillis}, []any{1, int64(0), int64(12345)})

	// a plan that the signed list doesn't offer isn't on the page
	plans, err = testPersonalPlansOf("[]", testPlansTerms, "Notice")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(plans.logins), 0)

	// each reason for a login that is off is another state, and one with no terms can only be ended
	for _, test := range []struct{ words, state string }{
		{words: `"state":"off","reason":"not_allowed"`, state: SidecarPersonalPlanNotEligible},
		{words: `"state":"off","reason":"client_refused"`, state: SidecarPersonalPlanRefused},
		{words: `"state":"off"`, state: SidecarPersonalPlanOff},
		{words: `"state":"rejected"`, state: SidecarPersonalPlanRejected},
		{words: `"state":"active"`, state: SidecarPersonalPlanActive},
	} {
		plans, err := testPersonalPlansOf(`[{"id":"chatgpt","account":"Personal",`+test.words+`}]`, testPlansTerms, "Notice")
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, plans.logins[0].state, test.state)
	}
	plans, err = testPersonalPlansOf("["+testPlansLogin+","+testPlansNone+"]", `{"policy_version":4}`, "Notice")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, []any{len(plans.logins), plans.logins[0].connectError, plans.logins[0].takes(SidecarPersonalPlanConnect), plans.logins[0].takes(SidecarPersonalPlanDisconnect)},
		[]any{1, SidecarPersonalPlanErrorOff, false, true})

	for _, test := range []struct {
		old string
		new string
	}{
		{old: "limited", new: "unknown"}, {old: `"reset_at_ms":12345`, new: `"reset_at_ms":-1`}, {old: `"retry_at_ms":12345`, new: `"retry_at_ms":0`},
		{old: `"plan":"chatgpt"`, new: `"plan":"grok"`}, {old: `"id":"chatgpt"`, new: `"id":"google"`}, {old: `"limited"`, new: `"active"`},
	} {
		if _, err := testPersonalPlansOf("["+strings.Replace(testPlansLogin, test.old, test.new, 1)+"]", testPlansTerms, "Notice"); err == nil {
			t.Errorf("%s was taken for %s", test.new, test.old)
		}
	}
	for _, words := range [][]string{
		{"[" + testPlansLogin + "," + testPlansLogin + "]", testPlansTerms, "Notice"},
		{"[null]", testPlansTerms, "Notice"},
		{"[]", testPlansTerms, ""},
		{"[]", strings.Replace(testPlansTerms, `"plan:grok"`, `"plan:chatgpt"`, 1), "Notice"},
		{"[]", strings.Replace(testPlansTerms, `"Plan two"`, `""`, 1), "Notice"},
	} {
		if _, err := testPersonalPlansOf(words[0], words[1], words[2]); err == nil {
			t.Errorf("taken: %v", words)
		}
	}
}

// The errors that sidecar.PlanControlError passes on, less those that name
// something of the call's.
var sidecarPlanControlErrors = []error{
	sidecar.ErrPlanNotConnected, sidecar.ErrPlanNotRevoked, sidecar.ErrPlanOff, sidecar.ErrPlanCompanyRefused, sidecar.ErrPlanNotEligible,
	sidecar.ErrPlanNoPermission, sidecar.ErrPlanAnotherAtLimit, sidecar.ErrConnectDeclined, sidecar.ErrConnectReplaced, sidecar.ErrSidecarOtherMember,
	sidecar.ErrPlanSigninExpired, sidecar.ErrPlanSigninPlatform, sidecar.ErrPlanSigninDenied, sidecar.ErrPlanSigninLapsed, sidecar.ErrPlanSigninFailed,
	sidecar.ErrPlanLoginStands, sidecar.ErrPlanLoginChanged, sidecar.ErrPlanSigninSpent,
	sidecar.ErrPlanDiscovery, sidecar.ErrPlanSigninRedirect, sidecar.ErrPlanAccountMismatch,
}

// Every error of the core is told by an id that the apps have words for, and
// one that a daemon tells by its words is the same one.
func TestSidecarPersonalPlansErrors(t *testing.T) {
	for _, err := range sidecarPlanControlErrors {
		var planError *sidecarPersonalPlanError
		if !errors.As(sidecarPersonalPlanActError(err), &planError) || planError.id == "" {
			t.Errorf("%v has no id", err)
		}
		connect.AssertEqual(t, sidecarPlanControlError(&sidecarControlError{Message: err.Error()}), err)
	}
	connect.AssertEqual(t, sidecarPlanControlError(errSidecarRemoteOffline), errSidecarRemoteOffline)
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(sidecarPersonalPlanActError(errSidecarRemoteOffline)), SidecarPersonalPlanErrorOffline)
	// a refusal under way, by the signed list and by the company
	for code, id := range map[sidecar.PlanRefusalCode]string{sidecar.PlanCodeOff: SidecarPersonalPlanErrorOff, sidecar.PlanCodeNotAllowed: SidecarPersonalPlanErrorNotEligible} {
		connect.AssertEqual(t, sidecarPersonalPlanErrorOf(sidecarPersonalPlanActError(&sidecar.PlanRefusal{Code: code})), id)
	}
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(errors.New("a word of the company's")), SidecarPersonalPlanErrorFailed)
	connect.AssertEqual(t, sidecarPersonalPlanErrorOf(context.Canceled), "")
	connect.AssertEqual(t, sidecarPlanControlError(&sidecarControlError{Message: "anything else"}), sidecar.ErrPlanSigninRefused)
}
