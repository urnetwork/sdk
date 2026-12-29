//go:build !ios_extension && !js && !ios && !android

// The A6, T23 and T24 controllers under a fake browser and a paired
// backend. No test invokes a company or an installed browser.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The app's presentation and an optional host refusal.
type testPlansHost struct {
	page sidecar.PlanPresentation
	err  error
}

// Record precisely the request that would reach the system browser.
func (self *testPlansHost) Open(raw string) (string, error) {
	if err := json.Unmarshal([]byte(raw), &self.page); err != nil {
		return "", err
	}
	return "app.example:/cb/chatgpt?code=fixture", self.err
}

// Plans never ask the phone for a bearer token.
func (self *testPlansHost) Authorize(string) (string, error) {
	return "", errors.New("unexpected token request")
}

// A paired session capable of showing a fixture login on a separate call.
type testPlansRemote struct {
	*testModelsDaemon
	requests []string
	// whether each was for an account this device does not know
	another []bool
}

// Use the same fixture as an independent control session.
func (self *testPlansRemote) dialOwn(context.Context) (sidecarControlChannel, error) {
	return self, nil
}

// Capture a browser or code request in place of a real daemon.
func (self *testPlansRemote) planSignin(ctx context.Context, method string, args *sidecar.DaemonPlanParams, present sidecar.PlanPresenter) error {
	if args.Network != self.network() || args.Id == "grok" && !args.NoticeAccepted {
		return sidecar.ErrPlanSigninRefused
	}
	self.requests, self.another = append(self.requests, method), append(self.another, args.Another)
	page := &sidecar.PlanPresentation{Id: args.Id, Url: "https://company.example/authorize"}
	if args.Id == "grok" {
		page.UserCode = "FAKE-CODE"
	}
	_, err := present(page)
	return err
}

// Local and remote readers return the same named-field projection.
func TestPlansListJson(t *testing.T) {
	views := []*sidecar.PlanView{{Id: "chatgpt", Account: "Person", State: sidecar.ConnectionStateActive, Exit: "device", UsageUrl: "https://company.example/usage", Harnesses: []string{"codex"}}}
	daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanList: {views}})
	remote := (&Sidecar{remote: daemon}).Plans()
	local := (&Sidecar{}).Plans()
	t.Cleanup(remote.close)
	t.Cleanup(local.close)
	actual, err := remote.List()
	if err != nil {
		t.Fatal(err)
	}
	expected, err := local.listWithRead(func(context.Context) ([]*sidecar.PlanView, error) { return views, nil })
	calls := daemon.taken(sidecar.DaemonMethodPlanList)
	if err != nil || actual != expected || !strings.Contains(actual, "company.example/usage") || len(calls) != 1 || calls[0].confirmed {
		t.Fatalf("list %q, %q, %v", actual, expected, err)
	}
	unopened := newTestSidecarWorld(t).open(t)
	if raw, err := unopened.Plans().List(); err == nil || raw != "" {
		t.Fatalf("unenrolled list %q, %v", raw, err)
	}
}

// Both sign-ins use the same installed system browser, and one says that it is for another account.
func TestPlansConnectThroughFakeHost(t *testing.T) {
	daemon := &testPlansRemote{testModelsDaemon: newTestModelsDaemon(nil)}
	sdk := &Sidecar{remote: daemon}
	host := &testPlansHost{}
	sdk.SetConnectHost(host)
	plans := sdk.Plans()
	t.Cleanup(plans.close)
	if err := plans.Connect("chatgpt"); err != nil || host.page.Id != "chatgpt" {
		t.Fatalf("connect %v, %v", host.page, err)
	}
	if err := plans.ConnectAnother("chatgpt"); err != nil || !slices.Equal(daemon.requests, []string{"plan.connect", "plan.connect"}) || !slices.Equal(daemon.another, []bool{false, true}) {
		t.Fatalf("another account %v %v, %v", daemon.requests, daemon.another, err)
	}
	for _, id := range []string{"google", "claude", ""} {
		if err := plans.Connect(id); !errors.Is(err, sidecar.ErrPlanSigninRefused) || len(daemon.requests) != 2 {
			t.Fatalf("a plan that is none, %q: %v", id, err)
		}
	}
}

// Every phone build has the one address its own page goes on to, once the core on
// the phone took the company's answer; no other build has one.
func TestPlansPhoneReturnAddress(t *testing.T) {
	for _, build := range []struct{ goos, scheme string }{
		{"android", "network.ur"}, {"ios", "network.ur"}, {"darwin", ""}, {"windows", ""}, {"linux", ""}, {"js", ""},
	} {
		if scheme := sidecarPlanAppScheme(build.goos); scheme != build.scheme {
			t.Errorf("%s: %q", build.goos, scheme)
		}
	}
}

// Every app that runs its core itself takes the page's answer on its own
// loopback, a phone's too. So the app only has to open the page. Without that
// nothing is offered, nor in a page, which says to connect elsewhere.
func TestPlansReturnToTheirOwnCore(t *testing.T) {
	for goos, want := range map[string]bool{"darwin": true, "windows": true, "linux": true, "ios": true, "android": true, "js": false} {
		if sidecarPlanLoopsBack(goos) != want {
			t.Errorf("%s: %t", goos, !want)
		}
	}
	owner := newTestEnrolledSidecar(t)
	plans := owner.Plans()
	if plans.args.local == nil || plans.args.remote != nil {
		t.Fatal("this app doesn't run its core itself")
	}
	if plans.canReturn() || plans.connectErrorOf("chatgpt") != SidecarPersonalPlanErrorNoReturn || plans.connectErrorOf("grok") != "" {
		t.Fatal("an app that can open no page")
	}
	owner.SetConnectHost(&testPlansHost{})
	for _, goos := range []string{"darwin", "ios", "android"} {
		plans.scheme, plans.loopsBack = sidecarPlanAppScheme(goos), sidecarPlanLoopsBack(goos)
		if !plans.canReturn() || plans.connectErrorOf("chatgpt") != "" {
			t.Fatalf("%s: its own core, whose app opens the page", goos)
		}
	}
	plans.scheme, plans.loopsBack = "", sidecarPlanLoopsBack("js")
	if plans.canReturn() || plans.connectErrorOf("chatgpt") != SidecarPersonalPlanErrorOtherDevice || plans.connectErrorOf("grok") != "" {
		t.Fatal("a page")
	}
}

// Accepting the warning stands for a single attempt.
func TestPlansGrokNoticeRequired(t *testing.T) {
	daemon := &testPlansRemote{testModelsDaemon: newTestModelsDaemon(nil)}
	host := &testPlansHost{}
	plans := (&Sidecar{remote: daemon, connectHost: host}).Plans()
	t.Cleanup(plans.close)
	var notice *sidecar.PlanNoticeRequiredError
	if !errors.As(plans.Connect("grok"), &notice) || plans.GrokNotice() != notice.Text || len(daemon.requests) != 0 {
		t.Fatal("a silent Grok connect")
	}
	plans.AcceptGrokNotice()
	if err := plans.Connect("grok"); err != nil || host.page.UserCode != "FAKE-CODE" {
		t.Fatalf("Grok presentation %v, %v", host.page, err)
	}
	if !errors.As(plans.ConnectAnother("grok"), &notice) || len(daemon.requests) != 1 {
		t.Fatal("reused an acknowledgment")
	}
}

// A listener that reads a limit's choices, and counts ordinary updates.
type testPlanChanges struct {
	changes int
	limits  []string
}

// Count a committed change.
func (self *testPlanChanges) PlansChanged() { self.changes++ }

// Keep one limit payload per reset.
func (self *testPlanChanges) PlanLimit(raw string) { self.limits = append(self.limits, raw) }

// A repeated list cannot duplicate a limit event or select a paid model.
func TestPlansLimitChoices(t *testing.T) {
	views := []*sidecar.PlanView{{Id: "grok", Limit: &sidecar.PlanLimit{Plan: "grok", RetryAtMs: 42}}}
	daemon := newTestModelsDaemon(map[string][]any{
		sidecar.DaemonMethodPlanList: {views}, sidecar.DaemonMethodPlanWait: {struct{}{}}, sidecar.DaemonMethodPlanBackground: {struct{}{}},
		sidecar.DaemonMethodPlanRetry: {struct{}{}}, sidecarControlMethodModelsList: {testModelsListing()},
	})
	plans := (&Sidecar{remote: daemon}).Plans()
	t.Cleanup(plans.close)
	changes := &testPlanChanges{}
	defer plans.AddListener(changes).Close()
	for range 2 {
		if _, err := plans.List(); err != nil {
			t.Fatal(err)
		}
	}
	var event struct {
		Choices []string `json:"choices"`
	}
	if len(changes.limits) != 1 || json.Unmarshal([]byte(changes.limits[0]), &event) != nil ||
		!slices.Equal(event.Choices, []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry, sidecar.PlanLimitLocal, sidecar.PlanLimitPaid}) {
		t.Fatalf("limits %v", changes.limits)
	}
	if err := plans.SetLimitWait("grok", true); err != nil || changes.changes != 1 || len(daemon.taken("models.set")) != 0 {
		t.Fatalf("wait %v, %v", err, changes)
	}
	// the person's other answers are confirmed calls that name the plan
	if err := errors.Join(plans.SetBackground("grok", true), plans.TryAgain("grok")); err != nil || changes.changes != 3 {
		t.Fatalf("background and again: %v, %v", err, changes)
	}
	for method, on := range map[string]bool{sidecar.DaemonMethodPlanBackground: true, sidecar.DaemonMethodPlanRetry: false} {
		params := &sidecar.DaemonPlanParams{}
		if calls := daemon.taken(method); len(calls) != 1 || !calls[0].confirmed || json.Unmarshal(calls[0].params, params) != nil || params.Id != "grok" || params.On != on {
			t.Fatalf("%s: %v %+v", method, calls, params)
		}
	}
	if err := plans.SetBackground("google", true); !errors.Is(err, sidecar.ErrPlanSigninRefused) {
		t.Fatalf("a plan that is none: %v", err)
	}
}

// A choice the device can't carry out isn't offered (DESIGN-COMPUTE 30.9): no local model where it runs none, no paid one
// where none is priced and available, and to wait or to ask the company again where its models can't be read.
func TestPlansLimitOffersOnlyWhatTheDeviceHas(t *testing.T) {
	remoteOnly, localOnly, neither := testModelsListing(), testModelsListing(), testModelsListing()
	remoteOnly.Recommended = ""
	localOnly.Entries[1].Unavailable = "model_refused"
	neither.Recommended, neither.Entries[1].Remote = "", nil
	for _, test := range []struct {
		name   string
		models any
		want   []string
	}{
		{name: "no local model", models: remoteOnly, want: []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry, sidecar.PlanLimitPaid}},
		{name: "no paid model", models: localOnly, want: []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry, sidecar.PlanLimitLocal}},
		{name: "neither", models: neither, want: []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry}},
		{name: "no list of models", models: errors.New("the daemon has no list of models"), want: []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry}},
	} {
		views := []*sidecar.PlanView{{Id: "grok", Limit: &sidecar.PlanLimit{Plan: "grok", ResetAtMs: 42, RetryAtMs: 42}}}
		daemon := newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanList: {views}, sidecarControlMethodModelsList: {test.models}})
		plans := (&Sidecar{remote: daemon}).Plans()
		t.Cleanup(plans.close)
		changes := &testPlanChanges{}
		subscription := plans.AddListener(changes)
		if _, err := plans.List(); err != nil {
			t.Fatal(err)
		}
		subscription.Close()
		event := struct {
			Choices []string `json:"choices"`
		}{}
		if len(changes.limits) != 1 || json.Unmarshal([]byte(changes.limits[0]), &event) != nil || !slices.Equal(event.Choices, test.want) {
			t.Errorf("%s: the limit offers %q, want %q", test.name, changes.limits, test.want)
		}
	}
}

// A daemon beside whose answer about the models something else happens.
type testPlansReadBeside struct {
	*testModelsDaemon
	during func()
}

func (self *testPlansReadBeside) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if during := self.during; method == sidecarControlMethodModelsList && during != nil {
		self.during = nil
		during()
	}
	return self.testModelsDaemon.call(ctx, method, params, confirmed, result)
}

// While the device's models are read for a limit's choices, another list shows that limit moved to a later reset, or
// gone. The person is told of the limit as it stands and not, after it, of the one that no longer does.
func TestPlansLimitIsNotToldOnceANewerListMovedIt(t *testing.T) {
	limited := func(resetAtMs int64) []*sidecar.PlanView {
		return []*sidecar.PlanView{{Id: "grok", Limit: &sidecar.PlanLimit{Plan: "grok", ResetAtMs: resetAtMs, RetryAtMs: resetAtMs}}}
	}
	for _, test := range []struct {
		name  string
		newer []*sidecar.PlanView
		want  []int64
	}{
		{name: "a later reset", newer: limited(84), want: []int64{84}},
		{name: "no limit", newer: []*sidecar.PlanView{{Id: "grok"}}, want: []int64{}},
		{name: "the same limit", newer: limited(42), want: []int64{42}},
	} {
		daemon := &testPlansReadBeside{testModelsDaemon: newTestModelsDaemon(map[string][]any{
			sidecar.DaemonMethodPlanList: {limited(42), test.newer}, sidecarControlMethodModelsList: {testModelsListing()},
		})}
		plans := (&Sidecar{remote: daemon}).Plans()
		t.Cleanup(plans.close)
		changes := &testPlanChanges{}
		subscription := plans.AddListener(changes)
		daemon.during = func() {
			if _, err := plans.List(); err != nil {
				t.Errorf("%s: the list beside: %v", test.name, err)
			}
		}
		if _, err := plans.List(); err != nil {
			t.Fatal(err)
		}
		subscription.Close()
		told := []int64{}
		for _, raw := range changes.limits {
			event := &sidecar.PlanLimit{}
			if err := json.Unmarshal([]byte(raw), event); err != nil {
				t.Fatal(err)
			}
			told = append(told, event.ResetAtMs)
		}
		if !slices.Equal(told, test.want) {
			t.Errorf("%s: the person was told of the resets %v, want %v", test.name, told, test.want)
		}
	}
}

// Plans that close while the device's models are read tell nobody that waiting is all there is. Where nobody listens the
// models aren't read at all, so a list doesn't wait on them.
func TestPlansLimitIsToldToNobodyOnceClosedOrUnheard(t *testing.T) {
	views := []*sidecar.PlanView{{Id: "grok", Limit: &sidecar.PlanLimit{Plan: "grok", ResetAtMs: 42, RetryAtMs: 42}}}
	scripts := func() map[string][]any {
		return map[string][]any{sidecar.DaemonMethodPlanList: {views}, sidecarControlMethodModelsList: {errors.New("the call was canceled")}}
	}
	daemon := &testPlansReadBeside{testModelsDaemon: newTestModelsDaemon(scripts())}
	plans := (&Sidecar{remote: daemon}).Plans()
	t.Cleanup(plans.close)
	daemon.during = plans.close
	changes := &testPlanChanges{}
	defer plans.AddListener(changes).Close()
	if _, err := plans.List(); err != nil {
		t.Fatal(err)
	}
	if len(daemon.taken(sidecarControlMethodModelsList)) != 1 || len(changes.limits) != 0 {
		t.Errorf("closed plans told of %q", changes.limits)
	}
	unheard := newTestModelsDaemon(scripts())
	quiet := (&Sidecar{remote: unheard}).Plans()
	t.Cleanup(quiet.close)
	if _, err := quiet.List(); err != nil {
		t.Fatal(err)
	}
	if calls := unheard.taken(sidecarControlMethodModelsList); len(calls) != 0 {
		t.Errorf("a list nobody listens to read the models %d times", len(calls))
	}
}

// Exit choice and the company's view remain together, including refusals.
func TestModelEgressesJson(t *testing.T) {
	answer := map[string]any{"choices": []sidecar.ModelEgressChoice{{Egress: "auto:ca", AddressKind: sidecar.ModelEgressAddressNetworkExit, Refusal: "team policy"}}}
	daemon := newTestModelsDaemon(map[string][]any{"models.egresses": {answer}})
	sdk := &Sidecar{remote: daemon}
	defer sdk.Models().close()
	expected, _ := json.Marshal(answer)
	if actual := sdk.ModelEgresses(); actual != string(expected) {
		t.Fatalf("choices %s, want %s", actual, expected)
	}
}

// A provider detail in an app error and unknown reply fields are withheld.
func TestPlansNoTokenInAnyAnswer(t *testing.T) {
	daemon := &testPlansRemote{testModelsDaemon: newTestModelsDaemon(map[string][]any{sidecar.DaemonMethodPlanList: {[]map[string]string{{"id": "grok", "refresh_token": "fixture-secret"}}, errors.New("fixture-secret")}})}
	plans := (&Sidecar{remote: daemon, connectHost: &testPlansHost{err: errors.New("fixture-secret")}}).Plans()
	t.Cleanup(plans.close)
	if raw, err := plans.List(); err != nil || strings.Contains(raw, "fixture-secret") {
		t.Fatalf("extra fields passed %s, %v", raw, err)
	}
	if raw, err := plans.List(); raw != "" || err == nil || strings.Contains(err.Error(), "fixture-secret") {
		t.Fatalf("daemon error passed %s, %v", raw, err)
	}
	if err := plans.Connect("chatgpt"); err == nil || strings.Contains(err.Error(), "fixture-secret") {
		t.Fatalf("host error passed %v", err)
	}
}

// A daemon that has shown its page and is waiting on the company's answer.
type testPlansPolling struct {
	*testPlansRemote
	started chan struct{}
}

// Give each request its own cancellable wait.
func (self *testPlansPolling) dialOwn(context.Context) (sidecarControlChannel, error) {
	return self, nil
}

// Cancellation after Open has returned must reach the daemon as well.
func (self *testPlansPolling) planSignin(ctx context.Context, method string, args *sidecar.DaemonPlanParams, present sidecar.PlanPresenter) error {
	if err := self.testPlansRemote.planSignin(ctx, method, args, present); err != nil {
		return err
	}
	self.started <- struct{}{}
	<-ctx.Done()
	return ctx.Err()
}

// One controller has one active attempt. Dismissing a different provider
// cannot interrupt it. Closing the controller reaches its next attempt.
func TestPlansCancelSignIn(t *testing.T) {
	daemon := &testPlansPolling{testPlansRemote: &testPlansRemote{testModelsDaemon: newTestModelsDaemon(nil)}, started: make(chan struct{}, 1)}
	plans := (&Sidecar{remote: daemon, connectHost: &testPlansHost{}}).Plans()
	t.Cleanup(plans.close)
	if err := plans.CancelSignIn("wrong"); !errors.Is(err, sidecar.ErrPlanSigninRefused) {
		t.Fatalf("foreign provider %v", err)
	}
	result := make(chan error, 1)
	plans.AcceptGrokNotice()
	go func() { result <- plans.Connect("grok") }()
	select {
	case <-daemon.started:
	case err := <-result:
		t.Fatalf("first start %v", err)
	}
	if err := plans.CancelSignIn("chatgpt"); err != nil {
		t.Fatal(err)
	}
	if err := plans.ConnectAnother("chatgpt"); !errors.Is(err, sidecar.ErrPlanSigninRefused) {
		t.Fatalf("overlapping sign-in %v", err)
	}
	if err := plans.CancelSignIn("grok"); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("poll did not cancel %v", err)
	}
	var notice *sidecar.PlanNoticeRequiredError
	if !errors.As(plans.Connect("grok"), &notice) {
		t.Fatal("reused a cancelled notice")
	}
	go func() { result <- plans.ConnectAnother("chatgpt") }()
	select {
	case <-daemon.started:
	case err := <-result:
		t.Fatalf("second start %v", err)
	}
	plans.close()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("poll survived close %v", err)
	}
}

// A host can withdraw its own approval while dismissing the browser.
type testPlansDismiss struct {
	testPlansHost
	plans *SidecarPlans
}

// Return a late callback to exercise dismissal of an in-flight browser.
func (self *testPlansDismiss) Open(raw string) (string, error) {
	if err := self.plans.CancelSignIn("chatgpt"); err != nil {
		return "", err
	}
	return self.testPlansHost.Open(raw)
}

// Dismissing an active browser prevents it returning a late code.
func TestPlansCancelBrowser(t *testing.T) {
	daemon := &testPlansRemote{testModelsDaemon: newTestModelsDaemon(nil)}
	host := &testPlansDismiss{}
	plans := (&Sidecar{remote: daemon, connectHost: host}).Plans()
	host.plans = plans
	t.Cleanup(plans.close)
	if err := plans.Connect("chatgpt"); !errors.Is(err, context.Canceled) {
		t.Fatalf("late callback %v", err)
	}
}
