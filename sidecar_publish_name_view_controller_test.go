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
	"time"

	"github.com/urnetwork/sidecar"
)

const testPublishNameDevice = "20000000-0000-4000-8000-000000000002"

// A computer that gives its ports public names, as ur does. Safe for concurrent use.
type testPublishNameComputer struct {
	lock sync.Mutex
	// each ask that isn't a read of the names, its method and params
	made      []string
	readCount int
	links     int
	agains    int
	follows   int
	names     []*sidecar.TlsName
	// the programs on its ports
	services map[int]string
	longest  time.Duration
	// what becomes of an ask, by its method
	errs     map[string]error
	problems map[string]string
	// an ask for this method waits until it ends
	holds map[string]chan struct{}
	// the terms that an own address needs, and whether it is from before those
	terms string
	old   bool
}

func newTestPublishNameComputer() *testPublishNameComputer {
	return &testPublishNameComputer{
		services: map[int]string{5173: "vite", 8080: "nginx"}, longest: 7 * 24 * time.Hour,
		errs: map[string]error{}, problems: map[string]string{}, holds: map[string]chan struct{}{},
	}
}

func (self *testPublishNameComputer) set(change func(computer *testPublishNameComputer)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *testPublishNameComputer) take() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	made := self.made
	self.made = nil
	return made
}

func (self *testPublishNameComputer) ask(ctx context.Context, method string, paramsOf func(network string) any, answer any) error {
	content, err := json.Marshal(paramsOf(""))
	if err != nil {
		return err
	}
	hold := func() chan struct{} {
		self.lock.Lock()
		defer self.lock.Unlock()
		if method == sidecar.TlsMethodNames {
			self.readCount += 1
		} else {
			self.made = append(self.made, method+" "+string(content))
		}
		return self.holds[method]
	}()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if err := self.errs[method]; err != nil {
		return err
	}
	reply, err := json.Marshal(self.answerWithLock(method, content))
	if err != nil {
		return err
	}
	return json.Unmarshal(reply, answer)
}

func (self *testPublishNameComputer) answerWithLock(method string, content []byte) any {
	key := &sidecar.TlsNameKeyParams{}
	json.Unmarshal(content, key)
	at := slices.IndexFunc(self.names, func(name *sidecar.TlsName) bool { return name.Key == key.Key })
	switch method {
	case sidecar.TlsMethodNameChoices:
		params := &sidecar.TlsNameChoicesParams{}
		json.Unmarshal(content, params)
		choices := &sidecar.TlsNameChoices{Port: params.Port, Service: self.services[params.Port], Problem: self.problems[method]}
		if choices.Service == "" {
			choices.Problem = sidecar.TlsNameProblemPortClosed
			return choices
		}
		choices.Name, choices.HostSuffix, choices.NetworkHost, choices.ShowsNetwork = params.Name, ".acme.ur.network", "acme.ur.network", true
		if choices.Name == "" {
			choices.Name = choices.Service
		}
		if params.OwnHost != "" && !self.old && choices.Problem == "" {
			choices.OwnHost, choices.Terms, choices.Name = params.OwnHost, self.terms, strings.ReplaceAll(params.OwnHost, ".", "-")
		}
		choices.Host = choices.Name + choices.HostSuffix
		if choices.Problem != sidecar.TlsNameProblemRules {
			choices.Audiences, choices.LongestMs = []string{"members", "link", "public", "of a newer ur"}, self.longest.Milliseconds()
		}
		return choices
	case sidecar.TlsMethodNamePublish:
		if problem := self.problems[method]; problem != "" {
			return &sidecar.TlsNamePublished{Problem: problem}
		}
		params := &sidecar.TlsNamePublishParams{}
		json.Unmarshal(content, params)
		approvalId := sidecar.NewId()
		host := params.Name + ".acme.ur.network"
		name := &sidecar.TlsName{
			Key: fmt.Sprintf("name-%d", len(self.names)), Name: params.Name, Host: host, Url: "https://" + host, Port: params.Port, Service: params.Service,
			Audience: params.Audience, ExpiresMs: params.ExpiresMs, State: sidecar.TlsNameAsking, ApprovalId: &approvalId,
		}
		if params.OwnHost != "" {
			name.Own = &sidecar.TlsNameOwn{Host: params.OwnHost, Domain: params.OwnDomain, Mode: params.OwnMode}
		}
		self.names = slices.Insert(self.names, 0, name)
		return &sidecar.TlsNamePublished{Name: name}
	case sidecar.TlsMethodNameLink:
		self.links += 1
		linked := *self.names[at]
		linked.Link = fmt.Sprintf("%s/.well-known/ur/link?t=%d", linked.Url, self.links)
		self.names[at] = &linked
		return &sidecar.TlsNamePublished{Name: &linked}
	case sidecar.TlsMethodNameStop:
		if strings.HasPrefix(key.Key, "tls/") {
			self.names = slices.Delete(slices.Clone(self.names), at, at+1)
			return &sidecar.TlsNamePublished{}
		}
		stopped := *self.names[at]
		stopped.Link = ""
		stopped.State, stopped.Ended, stopped.ApprovalId = sidecar.TlsNameEnded, sidecar.TlsNameEndStopped, nil
		self.names[at] = &stopped
		return &sidecar.TlsNamePublished{Name: &stopped}
	case sidecar.TlsMethodNameForget:
		self.names = slices.Delete(slices.Clone(self.names), at, at+1)
	}
	return &sidecar.TlsNames{Names: self.names}
}

func (self *testPublishNameComputer) again() {
	self.set(func(computer *testPublishNameComputer) { computer.agains += 1 })
}

func (self *testPublishNameComputer) follow() Sub {
	self.set(func(computer *testPublishNameComputer) { computer.follows += 1 })
	return newSub(func() { self.set(func(computer *testPublishNameComputer) { computer.follows -= 1 }) })
}

func (self *testPublishNameComputer) deviceName(ctx context.Context) string {
	return "desk\ntop"
}

// Has the first name become something else there, as its approval does.
func (self *testPublishNameComputer) become(state string, ended string) {
	self.set(func(computer *testPublishNameComputer) {
		name := *computer.names[0]
		name.State, name.Ended, name.ApprovalId = state, ended, nil
		computer.names = append([]*sidecar.TlsName{&name}, computer.names[1:]...)
	})
}

type testPublishNameListener func()

func (self testPublishNameListener) PublishNameViewChanged() {
	self()
}

type testPublishNameView struct {
	*SidecarPublishNameViewController
	t        *testing.T
	computer *testPublishNameComputer
	member   *sidecarTestMember
}

func openTestPublishNameView(t *testing.T, ownerCtx context.Context, computer *testPublishNameComputer) *testPublishNameView {
	t.Helper()
	return openTestPublishNameViewBeside(t, ownerCtx, computer, nil)
}

func openTestPublishNameViewBeside(t *testing.T, ownerCtx context.Context, computer *testPublishNameComputer, zone sidecarPublishNameZone) *testPublishNameView {
	t.Helper()
	self := &testPublishNameView{t: t, computer: computer, member: &sidecarTestMember{}}
	self.SidecarPublishNameViewController = newSidecarPublishNameViewController(ownerCtx, computer, zone, "", self.member, defaultSidecarPublishNameSettings())
	self.AddListener(testPublishNameListener(func() {}))
	self.Start()
	sidecarViewSettle()
	return self
}

// The sheet once nothing is asked any more.
func (self *testPublishNameView) form() *SidecarPublishNameForm {
	self.t.Helper()
	sidecarViewSettle()
	form := self.GetSnapshot().Form
	if form == nil {
		self.t.Fatal("no sheet")
	}
	return form
}

// The one name in the list.
func (self *testPublishNameView) name() *SidecarPublishedName {
	self.t.Helper()
	sidecarViewSettle()
	names := self.GetSnapshot().Names
	if names.Len() != 1 {
		self.t.Fatalf("%d names", names.Len())
	}
	return names.Get(0)
}

func (self *testPublishNameView) checkMade(want ...string) {
	self.t.Helper()
	if made := self.computer.take(); !slices.Equal(made, want) {
		self.t.Fatalf("asked %q, want %q", made, want)
	}
}

func TestSidecarPublishNameFromTheSheetToTheStop(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		view := openTestPublishNameView(t, ownerCtx, computer)
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadEmpty || snapshot.DeviceName != "desk top" || snapshot.Form != nil || computer.follows != 1 {
			t.Fatalf("%+v, %+v", snapshot, snapshot.Read)
		}
		view.OpenForm(5173)
		form := view.form()
		day := (24 * time.Hour).Milliseconds()
		if form.PortText != "5173" || !form.PortFixed || form.Service != "vite" || form.Name != "vite" || form.Host != "vite.acme.ur.network" ||
			!form.ShowsNetwork || form.NetworkHost != "acme.ur.network" || form.AudienceId != SidecarBridgeAudienceMembers || form.Strangers ||
			form.DurationMillis != day || !form.CanPublish || form.Digest == "" || form.StepId != "" {
			t.Fatalf("%+v", form)
		}
		if audiences, durations := form.AudienceIds.getAll(), form.DurationsMillis.getAll(); !slices.Equal(audiences, []string{"members", "link", "public"}) ||
			!slices.Equal(durations, []int64{day / 24, day, 7 * day}) {
			t.Fatalf("offers %q for %d", audiences, durations)
		}
		// the port is a fact here
		view.SetPort("8080")
		view.SetName(" Demo")
		view.SetChoice(SidecarBridgeAudiencePublic, 7*day)
		form = view.form()
		if form.PortText != "5173" || form.Name != " Demo" || form.Host != "demo.acme.ur.network" || !form.Strangers || form.DurationMillis != 7*day || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.checkMade(`tls.name_choices {"port":5173}`, `tls.name_choices {"port":5173,"name":"demo"}`)
		view.Publish(form.Digest)
		// a second tap in the same moment
		view.Publish(form.Digest)
		name := view.name()
		view.checkMade(fmt.Sprintf(`tls.name_publish {"port":5173,"service":"vite","name":"demo","audience":"public","expires_ms":%d}`, 7*day))
		if view.GetSnapshot().Form != nil || name.StateId != SidecarPublishNameStateAsking || name.ApprovalId == "" || name.Url != "" || !name.Strangers ||
			!name.CanStop || name.CanAgain || name.CanForget {
			t.Fatalf("%+v", name)
		}

		computer.become(sidecar.TlsNameOpening, "")
		if name := view.name(); name.StateId != SidecarPublishNameStateOpening || name.ApprovalId != "" || name.Url != "" {
			t.Fatalf("%+v", name)
		}
		computer.become(sidecar.TlsNameOpen, "")
		if name := view.name(); name.StateId != SidecarPublishNameStateOpen || name.Url != "https://demo.acme.ur.network" || name.Host != "demo.acme.ur.network" {
			t.Fatalf("%+v", name)
		}
		view.ForgetName(name.Key)
		view.StopName(name.Key)
		if name := view.name(); name.StateId != SidecarPublishNameStateEnded || name.EndedId != SidecarPublishNameEndedStopped || name.Url != "" || name.CanStop || !name.CanAgain || !name.CanForget {
			t.Fatalf("%+v", name)
		}
		view.checkMade(`tls.name_stop {"key":"name-0"}`)

		view.OpenAgain(name.Key)
		form = view.form()
		if form.PortText != "5173" || form.PortFixed || form.Name != "demo" || form.AudienceId != SidecarBridgeAudiencePublic || form.DurationMillis != 7*day || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.CloseForm()
		view.StopName(name.Key)
		view.ForgetName(name.Key)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Names.Len() != 0 || snapshot.Read.State != SidecarReadEmpty || snapshot.Form != nil {
			t.Fatalf("%+v", snapshot)
		}
		view.checkMade(`tls.name_choices {"port":5173,"name":"demo"}`, `tls.name_forget {"key":"name-0"}`)
		view.Stop()
		sidecarViewSettle()
		if computer.follows != 0 {
			t.Fatal("the way to the computer stays open for a page that is hidden")
		}
	})
}

// What can't be published is said where it lies, and nothing is asked for then.
func TestSidecarPublishNameSheetSaysWhatIsWrong(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		view := openTestPublishNameView(t, ownerCtx, computer)
		view.OpenForm(0)
		if form := view.form(); form.PortFixed || form.PortErrorId != "" || form.CanPublish || form.Reading {
			t.Fatalf("%+v", form)
		}
		for _, text := range []string{"web", "0", "70000", "-1", "80.5"} {
			view.SetPort(text)
			if form := view.form(); form.PortText != text || form.PortErrorId != SidecarPublishNameErrorInvalid || form.CanPublish {
				t.Fatalf("%q: %+v", text, form)
			}
		}
		view.checkMade()
		view.SetPort(" 9 ")
		if form := view.form(); form.PortErrorId != SidecarPublishNameErrorPortClosed || form.CanPublish || form.Digest != "" {
			t.Fatalf("%+v", form)
		}
		view.SetPort("8080")
		form := view.form()
		if form.PortErrorId != "" || form.Name != "nginx" || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.SetName("")
		if form := view.form(); form.Name != "" || form.NameErrorId != "" || form.CanPublish {
			t.Fatalf("a name taken away comes back: %+v", form)
		}
		computer.take()
		for problem, want := range map[string]*SidecarPublishNameForm{
			sidecar.TlsNameProblemPortClosed: {PortErrorId: SidecarPublishNameErrorPortClosed},
			sidecar.TlsNameProblemPortOwn:    {PortErrorId: SidecarPublishNameErrorPortOwn},
			sidecar.TlsNameProblemPort:       {PortErrorId: SidecarPublishNameErrorInvalid},
			sidecar.TlsNameProblemName:       {NameErrorId: SidecarPublishNameErrorInvalid},
			sidecar.TlsNameProblemTaken:      {NameErrorId: SidecarPublishNameErrorTaken},
			sidecar.TlsNameProblemRules:      {StepId: SidecarPublishNameStepFailed, ErrorId: SidecarPublishNameErrorRules},
			sidecar.TlsNameProblemLimit:      {StepId: SidecarPublishNameStepFailed, ErrorId: SidecarPublishNameErrorLimit},
			"of a newer ur":                  {StepId: SidecarPublishNameStepFailed, ErrorId: SidecarPublishNameErrorFailed},
		} {
			check := func(when string) {
				t.Helper()
				if form := view.form(); form.PortErrorId != want.PortErrorId || form.NameErrorId != want.NameErrorId || form.StepId != want.StepId || form.ErrorId != want.ErrorId {
					t.Fatalf("%s, %s: %+v", problem, when, form)
				}
			}
			// as it is typed
			computer.set(func(computer *testPublishNameComputer) { computer.problems[sidecar.TlsMethodNameChoices] = problem })
			view.SetName("as-typed")
			check("typed")
			view.Publish(view.form().Digest)
			view.Publish(form.Digest)
			sidecarViewSettle()
			if made := computer.take(); len(made) != 1 {
				t.Fatalf("%s: asked %q", problem, made)
			}
			// as it is asked for, when it was all right before
			computer.set(func(computer *testPublishNameComputer) {
				computer.problems = map[string]string{sidecar.TlsMethodNamePublish: problem}
				computer.names = nil
			})
			view.CloseForm()
			view.OpenForm(8080)
			view.Publish(view.form().Digest)
			check("asked for")
			if view.GetSnapshot().Names.Len() != 0 {
				t.Fatalf("%s: a name in the list", problem)
			}
			computer.set(func(computer *testPublishNameComputer) { computer.problems = map[string]string{} })
			computer.take()
		}
	})
}

// Publish is for what the sheet showed as it was pressed.
func TestSidecarPublishNameIsForWhatWasShown(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		view := openTestPublishNameView(t, ownerCtx, computer)
		view.OpenForm(5173)
		before := view.form()
		view.SetChoice(SidecarBridgeAudienceLink, before.DurationMillis)
		view.SetChoice("of a newer ur", before.DurationMillis)
		view.SetChoice(SidecarBridgeAudiencePublic, before.DurationMillis+1)
		if form := view.form(); form.AudienceId != SidecarBridgeAudienceLink || form.Digest == before.Digest {
			t.Fatalf("%+v", form)
		}
		computer.take()
		view.Publish(before.Digest)
		view.Publish("")
		sidecarViewSettle()
		view.checkMade()

		// another program took the port since
		computer.set(func(computer *testPublishNameComputer) {
			computer.services[5173] = "caddy"
			computer.problems[sidecar.TlsMethodNamePublish] = sidecar.TlsNameProblemChanged
		})
		shown := view.form()
		view.Publish(shown.Digest)
		form := view.form()
		if form.StepId != SidecarPublishNameStepChanged || form.Service != "caddy" || form.Digest == shown.Digest || !form.CanPublish || form.AudienceId != SidecarBridgeAudienceLink {
			t.Fatalf("%+v", form)
		}
		computer.set(func(computer *testPublishNameComputer) { computer.problems = map[string]string{} })
		computer.take()
		view.Publish(shown.Digest)
		sidecarViewSettle()
		view.checkMade()
		view.Publish(form.Digest)
		if name := view.name(); name.Service != "caddy" || name.StateId != SidecarPublishNameStateAsking {
			t.Fatalf("%+v", name)
		}
	})
}

// An answer to what the sheet showed before is no answer to what it shows.
func TestSidecarPublishNameDropsLateAnswers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		view := openTestPublishNameView(t, ownerCtx, computer)
		hold := make(chan struct{})
		computer.set(func(computer *testPublishNameComputer) { computer.holds[sidecar.TlsMethodNameChoices] = hold })
		view.OpenForm(5173)
		if form := view.form(); !form.Reading || form.CanPublish || form.Service != "" {
			t.Fatalf("%+v", form)
		}
		view.CloseForm()
		view.OpenForm(0)
		computer.set(func(computer *testPublishNameComputer) { delete(computer.holds, sidecar.TlsMethodNameChoices) })
		close(hold)
		if form := view.form(); form.Service != "" || form.PortText != "" || form.Reading {
			t.Fatalf("%+v", form)
		}

		// the sheet was closed as its request was on the way: the list has it, and no sheet opens
		view.SetPort("8080")
		digest := view.form().Digest
		hold = make(chan struct{})
		computer.set(func(computer *testPublishNameComputer) { computer.holds[sidecar.TlsMethodNamePublish] = hold })
		view.Publish(digest)
		if form := view.form(); form.StepId != SidecarPublishNameStepWorking || form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.SetName("other")
		if form := view.form(); form.Name != "nginx" {
			t.Fatalf("changed as it was sent: %+v", form)
		}
		view.CloseForm()
		view.OpenForm(5173)
		sidecarViewSettle()
		close(hold)
		if form, name := view.form(), view.name(); form.PortText != "5173" || form.StepId != "" || name.Port != 8080 {
			t.Fatalf("%+v, %+v", form, name)
		}
	})
}

// The answer for another port than the one asked about.
type testPublishNameElsewhere struct {
	*testPublishNameComputer
}

func (self *testPublishNameElsewhere) ask(ctx context.Context, method string, paramsOf func(network string) any, answer any) error {
	err := self.testPublishNameComputer.ask(ctx, method, paramsOf, answer)
	if choices, ok := answer.(*sidecar.TlsNameChoices); ok {
		choices.Port += 1
	}
	if published, ok := answer.(*sidecar.TlsNamePublished); ok {
		published.Name = nil
	}
	return err
}

func TestSidecarPublishNameTakesNoAnswerFromElsewhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := &testPublishNameElsewhere{newTestPublishNameComputer()}
		view := newSidecarPublishNameViewController(ownerCtx, computer, nil, "", &sidecarTestMember{}, defaultSidecarPublishNameSettings())
		view.Start()
		view.OpenForm(5173)
		sidecarViewSettle()
		if form := view.GetSnapshot().Form; form == nil || form.CanPublish || form.Service != "" || form.ErrorId != SidecarPublishNameErrorNotReached {
			t.Fatalf("%+v", form)
		}
		if _, err := view.act(ownerCtx, sidecar.TlsMethodNamePublish, func(network string) any { return &sidecar.TlsNamePublishParams{} }); !errors.Is(err, errSidecarPublishNameAnswer) {
			t.Fatal(err)
		}
	})
	const host = "demo.acme.ur.network"
	for _, address := range []string{
		"http://demo.acme.ur.network", "https://other.example", "https://demo.acme.ur.network@other.example", "https://demo.acme.ur.network:8443",
		"https://a@demo.acme.ur.network", "javascript:alert(1)", "https://demo.acme.ur.network/\n", "", "%",
	} {
		if opened := sidecarPublishNameUrl(host, address); opened != "" {
			t.Errorf("%q opens %q", address, opened)
		}
	}
	for _, address := range []string{"https://demo.acme.ur.network", "https://demo.acme.ur.network:443/", "https://demo.acme.ur.network/.well-known/ur/link?t=abc"} {
		if sidecarPublishNameUrl(host, address) != address {
			t.Errorf("%q doesn't open", address)
		}
	}
}

// The computer goes away, or refuses: what was sent isn't sent again, and what
// isn't known isn't said.
func TestSidecarPublishNameWhereTheAnswerIsLost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		view := openTestPublishNameView(t, ownerCtx, computer)
		away := &sidecarReadError{id: SidecarThreadLinkNotAnswering}
		fail := func(err error, methods ...string) {
			computer.set(func(computer *testPublishNameComputer) {
				clear(computer.errs)
				for _, method := range methods {
					computer.errs[method] = err
				}
			})
		}
		view.OpenForm(5173)
		view.form()
		for err, want := range map[error]string{
			away:                         SidecarPublishNameErrorNotReached,
			errSidecarPublishNameAnswer:  SidecarPublishNameErrorNotReached,
			errSidecarPublishNameRefused: SidecarPublishNameErrorFailed,
			&sidecarControlError{Code: sidecar.DaemonRpcFailed, Message: "no"}: SidecarPublishNameErrorFailed,
		} {
			fail(err, sidecar.TlsMethodNamePublish)
			computer.take()
			view.Publish(view.form().Digest)
			if form := view.form(); form.StepId != SidecarPublishNameStepFailed || form.ErrorId != want || !form.CanPublish {
				t.Fatalf("%v: %+v", err, form)
			}
			if made := computer.take(); len(made) != 1 {
				t.Fatalf("%v: asked %q", err, made)
			}
		}

		// it can't be asked about a port either, and is asked again once it answers
		fail(away, sidecar.TlsMethodNames, sidecar.TlsMethodNameChoices)
		view.SetName("demo")
		if form, read := view.form(), view.GetSnapshot().Read; form.ErrorId != SidecarPublishNameErrorNotReached || form.CanPublish ||
			read.ErrorId != SidecarThreadLinkNotAnswering || read.Stale != SidecarStaleRefreshFailed || !read.CanRetry {
			t.Fatalf("%+v, %+v", form, read)
		}
		fail(nil)
		form := view.form()
		if form.ErrorId != "" || form.Name != "demo" || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		view.Publish(form.Digest)
		key := view.name().Key
		computer.become(sidecar.TlsNameOpen, "")
		sidecarViewSettle()

		// a stop that didn't come through leaves the name as it is, and says so
		fail(away, sidecar.TlsMethodNameStop)
		computer.take()
		view.StopName(key)
		if name := view.name(); name.StateId != SidecarPublishNameStateOpen || name.ErrorId != SidecarPublishNameErrorNotReached || !name.CanStop || name.Working {
			t.Fatalf("%+v", name)
		}
		view.checkMade(`tls.name_stop {"key":"name-0"}`)
		fail(nil)
		view.StopName(key)
		if name := view.name(); name.StateId != SidecarPublishNameStateEnded || name.ErrorId != "" {
			t.Fatalf("%+v", name)
		}
	})
}

// The address of a name for whoever has the link is its link, a secret. The person makes a new one, once for a tap, and
// also where the computer could make none. Another audience's name has none.
func TestSidecarPublishNameLink(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		const address = "https://demo.acme.ur.network"
		name := &sidecar.TlsName{Key: "name-0", Name: "demo", Host: "demo.acme.ur.network", Url: address, Port: 5173, Audience: SidecarBridgeAudienceLink, State: sidecar.TlsNameOpen}
		computer.names = []*sidecar.TlsName{name}
		view := openTestPublishNameView(t, ownerCtx, computer)
		if name := view.name(); name.Url != "" || name.UrlSecret || !name.CanNewLink || !name.CanStop {
			t.Fatalf("no link yet: %+v", name)
		}
		hold := make(chan struct{})
		computer.set(func(computer *testPublishNameComputer) { computer.holds[sidecar.TlsMethodNameLink] = hold })
		view.NewLink("name-0")
		view.NewLink("name-0")
		if name := view.name(); !name.Working || name.CanNewLink || name.CanStop {
			t.Fatalf("while it is made: %+v", name)
		}
		close(hold)
		if name := view.name(); name.Url != address+"/.well-known/ur/link?t=1" || !name.UrlSecret || !name.CanNewLink || name.Working || name.ErrorId != "" {
			t.Fatalf("%+v", name)
		}
		view.checkMade(`tls.name_link {"key":"name-0"}`)
		computer.set(func(computer *testPublishNameComputer) {
			computer.errs[sidecar.TlsMethodNameLink] = &sidecarReadError{id: SidecarThreadLinkNotAnswering}
		})
		view.NewLink("name-0")
		if name := view.name(); name.Url != address+"/.well-known/ur/link?t=1" || name.ErrorId != SidecarPublishNameErrorNotReached || !name.CanNewLink {
			t.Fatalf("one that is lost: %+v", name)
		}
		computer.take()
		// a link to another host opens nothing, and a name of another audience has none, whatever the computer says
		for audience, link := range map[string]string{
			SidecarBridgeAudienceLink:   "https://demo.acme.ur.network.example/.well-known/ur/link?t=1",
			SidecarBridgeAudiencePublic: address + "/.well-known/ur/link?t=1",
		} {
			computer.set(func(computer *testPublishNameComputer) {
				other := *name
				other.Audience, other.Link = audience, link
				computer.names = []*sidecar.TlsName{&other}
			})
			view.Refresh()
			shown := view.name()
			if public := audience == SidecarBridgeAudiencePublic; shown.UrlSecret || shown.CanNewLink == public || (shown.Url == address) != public || !public && shown.Url != "" {
				t.Fatalf("%s: %+v", audience, shown)
			}
		}
	})
}

// A name that was opened at the terminal is stopped from here too, and leaves nothing on the list.
func TestSidecarPublishNameStopsTheTerminals(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		computer.names = []*sidecar.TlsName{{Key: "tls/443/blog", Name: "blog", Host: "blog.acme.ur.network", Url: "https://blog.acme.ur.network", Port: 8080,
			Audience: SidecarBridgeAudienceMembers, State: sidecar.TlsNameOpen}}
		view := openTestPublishNameView(t, ownerCtx, computer)
		view.StopName(view.name().Key)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Names.Len() != 0 || snapshot.Read.State != SidecarReadEmpty {
			t.Fatalf("%+v, %+v", snapshot, snapshot.Read)
		}
		view.checkMade(`tls.name_stop {"key":"tls/443/blog"}`)
	})
}

// A computer whose ur ended the name says why, in words of this version's.
func TestSidecarPublishNameSaysWhyANameEnded(t *testing.T) {
	for _, ended := range []string{
		sidecar.TlsNameEndRestarted, sidecar.TlsNameEndTime, sidecar.TlsNameEndStopped, sidecar.TlsNameEndRefused, sidecar.TlsNameEndUnanswered, sidecar.TlsNameEndChanged,
		sidecar.TlsNameEndPortClosed, sidecar.TlsNameEndRules, sidecar.TlsNameEndTaken, sidecar.TlsNameEndCertificate, sidecar.TlsNameEndLimit, sidecar.TlsNameEndNoInternet,
		sidecar.TlsNameEndFailed, "of a newer ur", "",
	} {
		want := ended
		if !slices.Contains(sidecarPublishNameEnds, ended) {
			want = SidecarPublishNameEndedFailed
		}
		state := &sidecarPublishNameState{}
		if name := state.nameOf(&sidecar.TlsName{Key: "a", State: sidecar.TlsNameEnded, Ended: ended}); name.StateId != SidecarPublishNameStateEnded || name.EndedId != want {
			t.Errorf("%q: %+v", ended, name)
		}
	}
	if len(sidecarPublishNameEnds) != 13 ||
		!slices.Equal(sidecarPublishNameStates, []string{sidecar.TlsNameAsking, sidecar.TlsNameOpening, sidecar.TlsNameOpen, sidecar.TlsNameWaiting, sidecar.TlsNameEnded}) {
		t.Fatal("the core's states and ends are others")
	}
	state := &sidecarPublishNameState{}
	if name := state.nameOf(&sidecar.TlsName{Key: "a", State: "of a newer ur", Host: "a.example", Url: "https://a.example"}); name.StateId != SidecarPublishNameStateOpening || name.Url != "" || !name.CanStop {
		t.Fatalf("%+v", name)
	}
}

// Another member signed in: nothing of the first one's is shown, or sent.
func TestSidecarPublishNameIsTheMembersAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		view := openTestPublishNameView(t, ownerCtx, computer)
		view.OpenForm(5173)
		digest := view.form().Digest
		computer.take()
		view.member.gone.Store(true)
		view.Publish(digest)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Names.Len() != 0 || snapshot.Form != nil {
			t.Fatalf("%+v", snapshot)
		}
		view.checkMade()
	})
}

// Where a page's script would read it, the address that opens a name for whoever has it is in no snapshot, and is
// answered for an open name of this member's alone.
func TestSidecarPublishNameKeepsALinkApart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		computer := newTestPublishNameComputer()
		nameOf := func(key string, audience string, state string) *sidecar.TlsName {
			host := key + ".home.ur.network"
			return &sidecar.TlsName{Key: key, Name: key, Host: host, Url: "https://" + host, Port: 5173, Audience: audience, State: state}
		}
		link := nameOf("link", SidecarBridgeAudienceLink, sidecar.TlsNameOpen)
		link.Link = link.Url + "/.well-known/ur/link?t=1"
		computer.names = []*sidecar.TlsName{
			link,
			nameOf("unmade", SidecarBridgeAudienceLink, sidecar.TlsNameOpen),
			nameOf("newer", "of a newer ur", sidecar.TlsNameOpen),
			nameOf("members", SidecarBridgeAudienceMembers, sidecar.TlsNameOpen),
			nameOf("opening", SidecarBridgeAudienceLink, sidecar.TlsNameOpening),
		}
		settings := defaultSidecarPublishNameSettings()
		settings.LinkApart = true
		member := &sidecarTestMember{}
		view := newSidecarPublishNameViewController(ownerCtx, computer, nil, "", member, settings)
		view.Start()
		sidecarViewSettle()
		names := view.GetSnapshot().Names
		// whether the snapshot has the address, whether it says that there is a secret one, and what is answered for it
		wants := []struct {
			key      string
			isShown  bool
			isSecret bool
			answered string
			canRenew bool
		}{
			{"link", false, true, "https://link.home.ur.network/.well-known/ur/link?t=1", true},
			{"unmade", false, false, "", true},
			{"newer", false, true, "https://newer.home.ur.network", false},
			{"members", true, false, "https://members.home.ur.network", false},
			{"opening", false, false, "", false},
		}
		if names.Len() != len(wants) {
			t.Fatalf("%d names", names.Len())
		}
		for i, want := range wants {
			name := names.Get(i)
			if name.Key != want.key || (name.Url != "") != want.isShown || name.UrlSecret != want.isSecret || name.CanNewLink != want.canRenew {
				t.Fatalf("%s: %+v", want.key, name)
			}
			if link := view.nameLink(name.Key); link != want.answered {
				t.Fatalf("%s: %q answered", name.Key, link)
			}
		}
		if link := view.nameLink("other"); link != "" {
			t.Fatalf("%q for no name", link)
		}
		member.gone.Store(true)
		if link := view.nameLink("link"); link != "" {
			t.Fatalf("%q for who signed out", link)
		}
	})
}

// A computer that can give none, and one that can again once it is updated.
func TestSidecarPublishNameWhereNothingCanBePublished(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for id, want := range map[string]string{
			SidecarPublishNameUnavailableOldDevice: SidecarPublishNameUnavailableOldDevice, SidecarPublishNameUnavailableNone: SidecarPublishNameUnavailableNone,
			"": SidecarPublishNameUnavailableNone,
		} {
			computer := newTestPublishNameComputer()
			computer.errs[sidecar.TlsMethodNames] = sidecarPublishNameUnavailable(id, nil)
			view := openTestPublishNameView(t, ownerCtx, computer)
			view.OpenForm(5173)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.UnavailableId != want || snapshot.Read.State != SidecarReadUnavailable || snapshot.Form != nil {
				t.Fatalf("%q: %+v", id, snapshot)
			}
			computer.lock.Lock()
			readCount := computer.readCount
			delete(computer.errs, sidecar.TlsMethodNames)
			computer.lock.Unlock()
			sidecarViewSettle()
			if readCount != 1 || computer.readCount != 1 {
				t.Fatalf("asked %d times by itself", computer.readCount)
			}
			view.Refresh()
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.UnavailableId != "" || snapshot.Read.State != SidecarReadEmpty {
				t.Fatalf("%q, updated: %+v", id, snapshot)
			}
			view.Close()
		}
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := newSidecarPublishNameViewController(ownerCtx, nil, nil, SidecarPublishNameUnavailableNone, &sidecarTestMember{}, defaultSidecarPublishNameSettings())
		view.Start()
		view.OpenForm(80)
		view.Refresh()
		view.Publish("")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.UnavailableId != SidecarPublishNameUnavailableNone || snapshot.Read.State != SidecarReadUnavailable || snapshot.Form != nil {
			t.Fatalf("%+v", snapshot)
		}
	})
}

// Another computer behind its link, as the tuning's tests have one.
func newTestPublishNameThere(ctx context.Context, answer func(call *sidecar.HarnessNamesCall) (*sidecar.HarnessNamesReply, error)) (*sidecarTestTuningThere, *sidecarPublishNameThere) {
	there := &sidecarTestTuningThere{reach: "allowed", state: "reachable"}
	call := func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
		if operation == "list" {
			return &sidecar.HarnessRemoteReply{List: &sidecar.RemoteHarnessList{Harnesses: []*sidecar.RemoteHarnessListEntry{{RemoteHarnessView: sidecar.RemoteHarnessView{
				Id: SidecarHarnessDevice + ":" + testPublishNameDevice, Name: "desktop", Reach: there.reach, State: there.state,
			}}}}}, nil
		}
		names, ok := body.(*sidecar.HarnessNamesCall)
		if !ok {
			return there.call(ctx, view, operation, body)
		}
		there.set(func(there *sidecarTestTuningThere) {
			there.made = append(there.made, names.Method+" "+string(names.Params))
		})
		reply, err := answer(names)
		if err != nil {
			return nil, err
		}
		return &sidecar.HarnessRemoteReply{Names: reply}, nil
	}
	caller := &sidecarHarnessCaller{ctx: ctx, clock: sidecar.RealClock{}, call: call, open: call}
	return there, newSidecarPublishNameThere(testPublishNameDevice, func() (*sidecarHarnessCaller, error) { return caller, nil })
}

// A page can name any device. No link is opened, and nobody is asked, for one that
// the person's own list doesn't hold, nor for the Sidecar in an enclave of theirs.
func TestSidecarPublishNameOpensOnlyTheirOwnComputers(t *testing.T) {
	inEnclave := sidecar.Id{7}.String()
	made := []string{}
	var listErr error
	call := func(ctx context.Context, view *sidecarManagedHarness, operation string, body any) (*sidecar.HarnessRemoteReply, error) {
		made = append(made, operation)
		if operation != "list" {
			return nil, errors.New("a link was opened")
		}
		return &sidecar.HarnessRemoteReply{List: &sidecar.RemoteHarnessList{Harnesses: []*sidecar.RemoteHarnessListEntry{
			{RemoteHarnessView: sidecar.RemoteHarnessView{Id: SidecarHarnessDevice + ":" + testPublishNameDevice}},
			{RemoteHarnessView: sidecar.RemoteHarnessView{Id: SidecarHarnessEnclave + ":an-id", SidecarId: inEnclave}},
		}}}, listErr
	}
	caller := &sidecarHarnessCaller{ctx: t.Context(), clock: sidecar.RealClock{}, call: call, open: call}
	ask := func(deviceId string) (string, []string) {
		made = []string{}
		source := newSidecarPublishNameThere(deviceId, func() (*sidecarHarnessCaller, error) { return caller, nil })
		err := source.ask(t.Context(), sidecar.TlsMethodNames, func(network string) any { return &sidecar.TlsNamesParams{Network: network} }, &sidecar.TlsNames{})
		var readError *sidecarReadError
		if !errors.As(err, &readError) {
			t.Fatalf("%q: %v", deviceId, err)
		}
		return readError.id, slices.DeleteFunc(made, func(operation string) bool { return operation == "list" })
	}
	for _, deviceId := range []string{sidecar.Id{9}.String(), inEnclave, "", "an-id", testPublishNameDevice + " "} {
		if id, made := ask(deviceId); id != SidecarPublishNameUnavailableNone || len(made) != 0 {
			t.Errorf("%q: %s, asked %q", deviceId, id, made)
		}
	}
	if _, made := ask(testPublishNameDevice); !slices.Equal(made, []string{"manage"}) {
		t.Errorf("their own computer: asked %q", made)
	}
	listErr = errors.New("the list isn't read")
	if _, made := ask(testPublishNameDevice); len(made) != 0 {
		t.Errorf("without the list: asked %q", made)
	}
}

func TestSidecarPublishNameThere(t *testing.T) {
	ctx := t.Context()
	reply, replyErr := &sidecar.HarnessNamesReply{Answer: json.RawMessage(`{"names":[{"key":"a"}]}`)}, error(nil)
	there, source := newTestPublishNameThere(ctx, func(call *sidecar.HarnessNamesCall) (*sidecar.HarnessNamesReply, error) { return reply, replyErr })
	ask := func() (*sidecar.TlsNames, error) {
		answer := &sidecar.TlsNames{}
		return answer, source.ask(ctx, sidecar.TlsMethodNames, func(network string) any { return &sidecar.TlsNamesParams{Network: network} }, answer)
	}
	sub := source.follow()
	for range 2 {
		if names, err := ask(); err != nil || len(names.Names) != 1 || source.deviceName(ctx) != "desktop" {
			t.Fatalf("%+v, %v", names, err)
		}
	}
	// one link for all that the page asks, and no network named on it
	checkSidecarTestMade(t, there, "manage", "tls.names {}", "tls.names {}")
	sub.Close()
	checkSidecarTestMade(t, there, "unmanage")

	idOf := func(want string, state string) {
		t.Helper()
		_, err := ask()
		var readError *sidecarReadError
		if !errors.As(err, &readError) || readError.id != want || readError.state != state {
			t.Fatalf("%v, want %s", err, want)
		}
		if made := there.take(); len(made) != 3 || made[2] != "unmanage" {
			t.Fatalf("asked %q", made)
		}
	}
	reply = &sidecar.HarnessNamesReply{Refusal: sidecar.HarnessNamesRefusalNone}
	idOf(SidecarPublishNameUnavailableNone, SidecarReadUnavailable)
	replyErr = sidecar.ErrHarnessNamesOutdated
	idOf(SidecarPublishNameUnavailableOldDevice, SidecarReadUnavailable)
	replyErr = errors.New("the link ended")
	idOf(SidecarThreadLinkNotAnswering, "")
	there.set(func(there *sidecarTestTuningThere) { there.reach = "denied" })
	idOf(SidecarThreadLinkDenied, "")

	replyErr = nil
	for _, refusal := range []string{sidecar.HarnessNamesRefusalRefused, sidecar.HarnessNamesRefusalInvalid, sidecar.HarnessNamesRefusalAbsent, sidecar.HarnessNamesRefusalUnavailable} {
		reply = &sidecar.HarnessNamesReply{Refusal: refusal}
		if _, err := ask(); !errors.Is(err, errSidecarPublishNameRefused) {
			t.Fatalf("%s: %v", refusal, err)
		}
	}
	reply = &sidecar.HarnessNamesReply{Answer: json.RawMessage(`"no"`)}
	if _, err := ask(); !errors.Is(err, errSidecarPublishNameAnswer) {
		t.Fatal(err)
	}
	there.take()

	// the person declined that computer's unlock: nothing asks them again until they do
	there.set(func(there *sidecarTestTuningThere) { there.openErr = &sidecarReadError{id: "declined"} })
	for range 2 {
		if _, err := ask(); err == nil {
			t.Fatal("a link that was refused")
		}
	}
	checkSidecarTestMade(t, there, "manage")
	source.again()
	if _, err := ask(); err == nil {
		t.Fatal("a link that was refused")
	}
	checkSidecarTestMade(t, there, "manage")
}

func TestSidecarBridgeRowsOfferPublicNames(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		port := testBridgeEntry("socket", 8080, "")
		source := newTestBridgeSource(testBridgeList(
			testBridgeOwn("", port, testBridgeEntry("ssh", 22, "")), testBridgeOther("home", "own", port), testBridgeOther("phone", "own", port),
			testBridgeOther("cloud", "tagged", port), testBridgeOther("theirs", "member", port),
		))
		source.parts = sidecarBridgeHoldings{
			harnesses: []sidecarBridgeHarness{
				{deviceKey: "home", key: sidecarBridgeOwnHarness, statusId: SidecarHarnessReady}, {deviceKey: "theirs", key: sidecarBridgeOwnHarness, statusId: SidecarHarnessReady},
			},
			attached: []sidecarBridgeHarness{{deviceKey: "phone", key: "a", name: "Codex", statusId: SidecarHarnessReady}},
			cards: []sidecarBridgeCard{
				{id: "an-id", name: "cloud", sidecarId: "cloud", stateId: SidecarBridgeEnclaveRunning, forAgents: true},
				// the network's mail alone, and one for agents that doesn't run
				{id: "mail-id", name: "mail", stateId: SidecarBridgeEnclaveRunning},
				{id: "off-id", name: "off", stateId: SidecarBridgeEnclaveStopped, forAgents: true},
			},
		}
		view := openTestBridgeView(t, ownerCtx, source)
		offers := func() string {
			sidecarViewSettle()
			texts := []string{}
			for _, row := range view.GetSnapshot().DeviceRows.getAll() {
				texts = append(texts, row.Key+"="+row.PublishNameId)
			}
			return strings.Join(texts, " ")
		}
		if offered := offers(); offered != testBridgeDeviceId+"= home=can phone= enclave:an-id=can enclave:mail-id= enclave:off-id=enclave theirs=" {
			t.Fatalf("%q", offered)
		}
		// ur runs here too
		view.publishesHere(true)
		source.hold("harnesses", func(holds *testBridgeHolds) {
			holds.parts.harnesses = append(holds.parts.harnesses, sidecarBridgeHarness{deviceKey: testBridgeDeviceId, key: sidecarBridgeOwnHarness, statusId: SidecarHarnessReady})
		})
		if offered := offers(); !strings.HasPrefix(offered, testBridgeDeviceId+"=can home=can phone= ") {
			t.Fatalf("%q", offered)
		}
		answer := view.current().answer
		for deviceId, want := range map[string][]bool{testBridgeDeviceId: {true, false}, "home": {true}, "phone": {false}, "cloud": {true}, "theirs": {false}} {
			device := answer.device(deviceId)
			can := []bool{}
			for i := range device.shown {
				can = append(can, device.shown[i].row(device).CanPublishName)
			}
			slices.SortFunc(can, func(a bool, b bool) int { return strings.Compare(fmt.Sprint(b), fmt.Sprint(a)) })
			if !slices.Equal(can, want) {
				t.Errorf("%s: %v", deviceId, can)
			}
		}
	})
}

// Until I end it is offered last, only where the computer says that the rules and the
// plan allow it, and is never chosen by itself. The name then says no time.
func TestSidecarPublishNameUntilThePersonEndsIt(t *testing.T) {
	if SidecarPublishNameUntilEndedMillis != sidecar.TlsNameNoEndMs {
		t.Fatalf("the choice is %d, and a computer takes %d", SidecarPublishNameUntilEndedMillis, sidecar.TlsNameNoEndMs)
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		day := (24 * time.Hour).Milliseconds()
		computer := newTestPublishNameComputer()
		view := openTestPublishNameView(t, ownerCtx, computer)
		// Community, and a network's first days
		for _, longest := range []time.Duration{7 * 24 * time.Hour, 24 * time.Hour} {
			computer.set(func(computer *testPublishNameComputer) { computer.longest = longest })
			view.OpenForm(5173)
			view.form()
			view.SetChoice(SidecarBridgeAudienceMembers, SidecarPublishNameUntilEndedMillis)
			if form := view.form(); slices.Contains(form.DurationsMillis.getAll(), SidecarPublishNameUntilEndedMillis) || form.DurationMillis != day {
				t.Fatalf("with %s at most: %d of %d", longest, form.DurationMillis, form.DurationsMillis.getAll())
			}
			view.CloseForm()
		}

		computer.set(func(computer *testPublishNameComputer) { computer.longest = sidecar.AclMaxExpiryNone })
		view.OpenForm(5173)
		form := view.form()
		if durations := form.DurationsMillis.getAll(); !slices.Equal(durations, []int64{day / 24, day, 7 * day, 30 * day, SidecarPublishNameUntilEndedMillis}) || form.DurationMillis != day {
			t.Fatalf("%d of %d", form.DurationMillis, durations)
		}
		view.SetChoice(SidecarBridgeAudienceMembers, SidecarPublishNameUntilEndedMillis)
		if form = view.form(); form.DurationMillis != SidecarPublishNameUntilEndedMillis || !form.CanPublish {
			t.Fatalf("%+v", form)
		}
		computer.take()
		view.Publish(form.Digest)
		name := view.name()
		view.checkMade(fmt.Sprintf(`tls.name_publish {"port":5173,"service":"vite","name":"vite","audience":"members","expires_ms":%d}`, sidecar.TlsNameNoEndMs))
		if !name.UntilEnded || name.UntilMillis != 0 {
			t.Fatalf("%+v", name)
		}
		computer.become(sidecar.TlsNameOpen, "")
		if name = view.name(); name.StateId != SidecarPublishNameStateOpen || !name.UntilEnded || name.UntilMillis != 0 {
			t.Fatalf("%+v", name)
		}
		// one with an end says it
		computer.set(func(computer *testPublishNameComputer) { computer.names[0].UntilMs = 1772600000000 })
		view.Refresh()
		if name = view.name(); name.UntilEnded || name.UntilMillis != 1772600000000 {
			t.Fatalf("%+v", name)
		}
		computer.set(func(computer *testPublishNameComputer) { computer.names[0].UntilMs = 0 })
		view.StopName(name.Key)
		if name = view.name(); name.StateId != SidecarPublishNameStateEnded || name.UntilEnded {
			t.Fatalf("%+v", name)
		}

		// once more: as before, and the longest there is where the plan ended meanwhile
		view.OpenAgain(name.Key)
		if form = view.form(); form.DurationMillis != SidecarPublishNameUntilEndedMillis {
			t.Fatalf("%+v", form)
		}
		view.CloseForm()
		computer.set(func(computer *testPublishNameComputer) { computer.longest = 7 * 24 * time.Hour })
		view.OpenAgain(name.Key)
		if form = view.form(); form.DurationMillis != 7*day {
			t.Fatalf("%+v", form)
		}
	})
}

// A name that waits after a start of the computer's ur is not open, can be stopped, says what it waits for, and isn't
// read again as often as one that opens.
func TestSidecarPublishNameSaysWhatANameWaitsFor(t *testing.T) {
	state := &sidecarPublishNameState{}
	for waits, want := range map[string]string{
		sidecar.TlsNameWaitsNetwork: SidecarPublishNameWaitsNetwork, sidecar.TlsNameWaitsPortClosed: SidecarPublishNameWaitsPortClosed,
		sidecar.TlsNameWaitsChanged: SidecarPublishNameWaitsChanged, sidecar.TlsNameWaitsPlan: SidecarPublishNameWaitsPlan,
		sidecar.TlsNameWaitsRules: SidecarPublishNameWaitsRules, sidecar.TlsNameWaitsTaken: SidecarPublishNameWaitsTaken,
		sidecar.TlsNameWaitsCertificate: SidecarPublishNameWaitsFailed, sidecar.TlsNameWaitsFailed: SidecarPublishNameWaitsFailed,
		"a newer one": SidecarPublishNameWaitsFailed, "": SidecarPublishNameWaitsFailed,
	} {
		waiting := &sidecar.TlsName{Key: "a", Host: "demo.acme.example", Url: "https://demo.acme.example", State: sidecar.TlsNameWaiting, Waits: waits}
		name := state.nameOf(waiting)
		if name.StateId != SidecarPublishNameStateWaiting || name.WaitsId != want || name.EndedId != "" || name.Url != "" || name.Limit != nil ||
			!name.CanStop || name.CanAgain || name.CanForget || !name.UntilEnded {
			t.Errorf("%q: %+v", waits, name)
		}
		if moving := (&sidecarPublishNameState{names: []*sidecar.TlsName{waiting}}).moves(); moving {
			t.Errorf("%q is read as often as one that opens", waits)
		}
	}
	limited := &sidecar.TlsName{Key: "a", State: sidecar.TlsNameWaiting, Waits: sidecar.TlsNameWaitsPlan, Limit: &sidecar.QuotaRefusal{Limit: 1, Used: 1}}
	if name := state.nameOf(limited); name.Limit == nil {
		t.Errorf("%+v", name)
	}
	if name := state.nameOf(&sidecar.TlsName{Key: "a", State: sidecar.TlsNameOpen}); name.WaitsId != "" {
		t.Errorf("%+v", name)
	}
}
