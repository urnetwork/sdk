//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_sign_in_view_controller_test.go -- a public name's sign-in over
// names a test sets: only what may be edited is, a save writes its parts in order
// and once, and an answer that is not a yes is none. These are the Android app's
// BridgeSignInTest, carried over with its code, and its page's.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

const testBridgeNameKey = "tls/443/inbox"

func testBridgeName() *sidecarBridgeName {
	return &sidecarBridgeName{
		Name: testBridgeNameKey, Host: "inbox", Port: 443, Url: "https://inbox.acme.example", Published: true, Granted: true, Agreed: true,
		Audience: SidecarBridgeAudienceDevices, AppMode: "http", VisitorPays: SidecarBridgePayAsk, Routes: []sidecarBridgeNameRoute{}, Invites: []string{},
	}
}

// The names of a network, whose writes change them. Safe for concurrent use.
type testBridgeSignInSource struct {
	t         *testing.T
	stateLock sync.Mutex
	name      *sidecarBridgeName
	writer    bool
	role      bool
	failure   string
	read      bool

	nextId  int
	changed map[int]func()

	acts []string
	// the answers to give, one for each write, before the plain ones
	answers []*sidecarBridgeSignInAnswer
	errs    []error
	// waits before a write
	delay time.Duration
	// the names never have what was written
	stuck bool
}

func newTestBridgeSignInSource(t *testing.T) *testBridgeSignInSource {
	return &testBridgeSignInSource{t: t, name: testBridgeName(), writer: true, read: true, changed: map[int]func(){}}
}

func (self *testBridgeSignInSource) set(change func(source *testBridgeSignInSource)) {
	told := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.name != nil {
			name := *self.name
			self.name = &name
		}
		change(self)
		told := []func(){}
		for _, each := range self.changed {
			told = append(told, each)
		}
		return told
	}()
	for _, each := range told {
		each()
	}
}

func (self *testBridgeSignInSource) did() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return strings.Join(self.acts, " ")
}

func (self *testBridgeSignInSource) names() ([]byte, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	names := []*sidecarBridgeName{}
	if self.name != nil {
		names = append(names, self.name)
	}
	state := map[string]any{"may_edit_rules": self.writer, "role_refused": self.role, "endpoints": names}
	if self.failure != "" {
		state = map[string]any{"may_edit_rules": false, "endpoints": []string{}, "unavailable": map[string]string{"code": self.failure}}
	}
	return []byte(sidecarTestJson(self.t, state)), self.read && self.failure == ""
}

func (self *testBridgeSignInSource) listen(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nextId += 1
	id := self.nextId
	self.changed[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.changed, id)
	})
}

func (self *testBridgeSignInSource) refresh() {
}

func (self *testBridgeSignInSource) write(ctx context.Context, act string, plain *sidecarBridgeSignInAnswer, change func(name *sidecarBridgeName)) (*sidecarBridgeSignInAnswer, error) {
	self.stateLock.Lock()
	delay := self.delay
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return nil, err
		}
	}
	answer, err := plain, error(nil)
	self.set(func(source *testBridgeSignInSource) {
		source.acts = append(source.acts, act)
		if 0 < len(source.answers) {
			answer, source.answers = source.answers[0], source.answers[1:]
		}
		if 0 < len(source.errs) {
			err, source.errs = source.errs[0], source.errs[1:]
		}
		if err == nil && answer.Ok && !source.stuck {
			change(source.name)
		}
	})
	return answer, err
}

func (self *testBridgeSignInSource) setInvites(ctx context.Context, name string, emails []string) (*sidecarBridgeSignInAnswer, error) {
	return self.write(ctx, fmt.Sprintf("invites:%s:%s", name, strings.Join(emails, ",")), &sidecarBridgeSignInAnswer{Ok: true, Rules: "saved"}, func(held *sidecarBridgeName) {
		held.Invites = emails
	})
}

func (self *testBridgeSignInSource) setRoutes(ctx context.Context, name string, routesJson []byte) (*sidecarBridgeSignInAnswer, error) {
	routes := []sidecarBridgeNameRoute{}
	if err := json.Unmarshal(routesJson, &routes); err != nil {
		return nil, err
	}
	return self.write(ctx, fmt.Sprintf("routes:%s:%s", name, routesJson), &sidecarBridgeSignInAnswer{Ok: true, Rules: "saved"}, func(held *sidecarBridgeName) {
		held.Routes = routes
	})
}

func (self *testBridgeSignInSource) settle(ctx context.Context, name string, routesJson []byte) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if sidecarTestJson(self.t, self.name.Routes) != string(routesJson) {
		return errors.New("the paths are not read back")
	}
	return nil
}

func (self *testBridgeSignInSource) setSignIn(ctx context.Context, name string, audience string, visitorsPay string) (*sidecarBridgeSignInAnswer, error) {
	return self.write(ctx, fmt.Sprintf("sign_in:%s:%s:%s", name, audience, visitorsPay), &sidecarBridgeSignInAnswer{Ok: true, SignIn: "saved"}, func(held *sidecarBridgeName) {
		held.Audience, held.VisitorPays, held.ChargesPending = audience, visitorsPay, false
	})
}

type testBridgeSignInListener func()

func (self testBridgeSignInListener) BridgeSignInChanged() {
	self()
}

type testBridgeSignInView struct {
	*SidecarBridgeSignInViewController
	t      *testing.T
	source *testBridgeSignInSource
	member *testTeamMember
	app    *sidecarTestApp[SidecarBridgeSignInSnapshot]
}

func openTestBridgeSignInView(t *testing.T, ownerCtx context.Context, source *testBridgeSignInSource) *testBridgeSignInView {
	t.Helper()
	self := &testBridgeSignInView{t: t, source: source, member: &testTeamMember{}}
	self.SidecarBridgeSignInViewController = newSidecarBridgeSignInViewController(ownerCtx, source, self.member, testBridgeNameKey, defaultSidecarBridgeSignInSettings())
	self.app = &sidecarTestApp[SidecarBridgeSignInSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarBridgeSignInSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarBridgeSignInSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testBridgeSignInListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

func (self *testBridgeSignInView) save() *SidecarBridgeSignInSave {
	self.t.Helper()
	self.OpenSave()
	sidecarViewSettle()
	save := self.GetSnapshot().Save
	if save == nil || save.StateId != SidecarBridgeStepConfirm {
		self.t.Fatalf("nothing to confirm: %+v", save)
	}
	self.ConfirmSave(save.Id)
	sidecarViewSettle()
	return self.GetSnapshot().Save
}

// The routes as the app has them, each with its mode, an edited one with a star.
func testBridgeRoutes(snapshot *SidecarBridgeSignInSnapshot) string {
	routes := []string{}
	for _, route := range snapshot.Routes.getAll() {
		text := route.Prefix + "=" + route.ModeId
		if route.Edited {
			text += "*"
		}
		routes = append(routes, text)
	}
	return strings.Join(routes, " ")
}

// The name of the key alone is read, with "/" asking for a sign-in where the table
// does not say.
func TestSidecarBridgeSignInReadsItsOwnName(t *testing.T) {
	row := sidecarTestJson(t, testBridgeName())
	read := func(rows string) (*sidecarBridgeName, error) {
		return sidecarBridgeNameOf([]byte(`{"may_edit_rules":true,"endpoints":[`+rows+`]}`), testBridgeNameKey)
	}
	name, err := read(row + `,{"name":"tls/443/other","host":"other","port":443}`)
	if err != nil || name == nil || !name.writer || len(name.Routes) != 1 || name.Routes[0] != (sidecarBridgeNameRoute{Prefix: "/", Mode: SidecarBridgeRouteRequired}) {
		t.Fatalf("read as %+v, %v", name, err)
	}
	if name, err := read(""); name != nil || err != nil {
		t.Fatalf("a name that is not listed is %+v, %v", name, err)
	}
	for what, rows := range map[string]string{
		"another port under the name": strings.Replace(row, `"port":443`, `"port":444`, 1),
		"another host under the name": strings.Replace(row, `"host":"inbox"`, `"host":"other"`, 1),
		"the name twice":              row + "," + row,
		"a mode that is none":         strings.Replace(row, `"routes":[]`, `"routes":[{"prefix":"/","mode":"unknown"}]`, 1),
		"a path twice":                strings.Replace(row, `"routes":[]`, `"routes":[{"prefix":"/a","mode":"public"},{"prefix":"/a","mode":"required"}]`, 1),
		"a payment that is none":      strings.Replace(row, `"visitor_pays":"ask"`, `"visitor_pays":"always"`, 1),
	} {
		if name, err := read(rows); err == nil {
			t.Fatalf("%s reads as %+v", what, name)
		}
	}
}

// Nothing is said of a name before the names were read, and then what it is.
func TestSidecarBridgeSignInReadStates(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		name := source.name
		source.name, source.read = nil, false
		view := openTestBridgeSignInView(t, ownerCtx, source)
		if read := view.GetSnapshot().Read; read.State != SidecarReadLoading {
			t.Fatalf("read as %+v", read)
		}
		source.set(func(source *testBridgeSignInSource) { source.read = true })
		sidecarViewSettle()
		if read := view.GetSnapshot().Read; read.State != SidecarReadEmpty {
			t.Fatalf("a name that is not listed reads as %+v", read)
		}
		source.set(func(source *testBridgeSignInSource) { source.name = name })
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || !snapshot.SignInOn || snapshot.AudienceId != SidecarBridgeAudienceDevices || snapshot.Url != "https://inbox.acme.example" ||
			testBridgeRoutes(snapshot) != "/=required" || !snapshot.Routes.Get(0).Fixed || snapshot.Edited || snapshot.CanSave {
			t.Fatalf("read as %+v", snapshot)
		}
		source.set(func(source *testBridgeSignInSource) { source.failure = "unavailable" })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.Stale != SidecarStaleRefreshFailed || snapshot.Host != "inbox" {
			t.Fatalf("a failed refresh reads as %+v", snapshot.Read)
		}
		source.set(func(source *testBridgeSignInSource) { source.failure = "unsupported" })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadUnavailable || snapshot.Host != "" {
			t.Fatalf("an older daemon reads as %+v", snapshot.Read)
		}
	})
}

// A name's address is shown only when it is this name's own.
func TestSidecarBridgeSignInShowsOnlyItsOwnAddress(t *testing.T) {
	for link, shown := range map[string]bool{
		"https://inbox.acme.example": true, "https://inbox": true, "https://inbox.acme.example:8443": true,
		"http://inbox.acme.example": false, "https://other.example": false, "https://inboxes.example": false, "https://inbox.acme.example/a": false,
		"https://user@inbox.acme.example": false, "https://inbox.acme.example?q": false, "": false,
	} {
		name := testBridgeName()
		name.Url = link
		if (name.shownUrl() != "") != shown {
			t.Fatalf("%q is shown as %q", link, name.shownUrl())
		}
	}
}

// Each part is edited by who may save it, and to what the network takes.
func TestSidecarBridgeSignInEditsWhatMayBeEdited(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		source.writer = false
		view := openTestBridgeSignInView(t, ownerCtx, source)
		view.AddRoute("/help")
		view.SetRouteMode("/", SidecarBridgeRoutePublic)
		view.AddInvites("me@inbox.example")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Edited || snapshot.CanEditRules || snapshot.RulesReasonId != SidecarBridgeRulesDevice {
			t.Fatalf("someone who writes no rules edits them: %+v", snapshot)
		}
		source.set(func(source *testBridgeSignInSource) { source.role = true })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.CanEditRules || snapshot.RulesReasonId != SidecarBridgeRulesRole {
			t.Fatalf("a role that sets no rules: %+v", snapshot)
		}
		for what, change := range map[string]func(name *sidecarBridgeName){
			SidecarBridgeFixedNotPublisher: func(name *sidecarBridgeName) { name.Published = false },
			SidecarBridgeFixedNotGranted:   func(name *sidecarBridgeName) { name.Agreed = false },
			SidecarBridgeFixedNotHttp:      func(name *sidecarBridgeName) { name.AppMode = "raw" },
			SidecarBridgeFixedExpired:      func(name *sidecarBridgeName) { name.ExpiresMs = 1 },
		} {
			source.set(func(source *testBridgeSignInSource) {
				source.name = testBridgeName()
				change(source.name)
			})
			sidecarViewSettle()
			view.SetAudience(SidecarBridgeAudienceMembers)
			view.SetVisitorsPay(SidecarBridgePayOff)
			view.SetSignInOn(false)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.FixedId != what || snapshot.Edited {
				t.Fatalf("%s is %+v", what, snapshot)
			}
		}
		source.set(func(source *testBridgeSignInSource) {
			source.name, source.writer, source.role = testBridgeName(), true, false
		})
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); !snapshot.CanEditRules || snapshot.RulesReasonId != "" {
			t.Fatalf("someone who writes the rules: %+v", snapshot)
		}
		// a cloud computer of the person's own publishes it: the sign-in is changed there from here
		source.set(func(source *testBridgeSignInSource) {
			source.name = testBridgeName()
			source.name.Published, source.name.Publisher = false, "0123"
		})
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.FixedId != "" || !snapshot.CanEditRules {
			t.Fatalf("a name of another of the person's own devices: %+v", snapshot)
		}
		for _, audience := range sidecarBridgeSignInAudiences {
			for _, pays := range sidecarBridgePays {
				view.SetAudience(audience)
				view.SetVisitorsPay(pays)
				sidecarViewSettle()
				snapshot := view.GetSnapshot()
				same := audience == SidecarBridgeAudienceDevices && pays == SidecarBridgePayAsk
				if snapshot.AudienceId != audience || snapshot.VisitorsPayId != pays || snapshot.Edited == same || snapshot.CanSave == same {
					t.Fatalf("%s and %s are %+v", audience, pays, snapshot)
				}
			}
		}
		// with no sign-in nobody can pay, and who gets in is chosen anew
		view.SetSignInOn(false)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.SignInOn || snapshot.AudienceId != "" || snapshot.VisitorsPayId != SidecarBridgePayOff || snapshot.CanSave {
			t.Fatalf("turned off is %+v", snapshot)
		}
		view.SetVisitorsPay(SidecarBridgePayAsk)
		view.SetAudience(SidecarBridgeAudienceAccounts)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.AudienceId != "" || snapshot.VisitorsPayId != SidecarBridgePayOff {
			t.Fatalf("a name with no sign-in has %+v", snapshot)
		}
		view.SetAudience(SidecarBridgeAudiencePublic)
		sidecarViewSettle()
		if !view.GetSnapshot().CanSave {
			t.Fatal("a public name cannot be saved")
		}
		view.SetSignInOn(true)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Edited || snapshot.AudienceId != SidecarBridgeAudienceDevices {
			t.Fatalf("turned on again is %+v", snapshot)
		}
	})
}

// A path is what a request's path can be, and an invite an address.
func TestSidecarBridgeSignInRoutesAndInvites(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestBridgeSignInView(t, ownerCtx, newTestBridgeSignInSource(t))
		for _, prefix := range []string{"", "help", "/help/", "//", "/a//b", "/a/../b", "/.", "/a?b", "/a#b", "/a%20", "/a\\b", "/a\x00", "/" + strings.Repeat("a", 256)} {
			view.AddRoute(prefix)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.RouteErrorId != SidecarBridgeFieldInvalid || snapshot.Edited {
				t.Fatalf("%q is added: %s", prefix, testBridgeRoutes(snapshot))
			}
		}
		view.AddRoute(" /help ")
		view.SetRouteMode("/help", SidecarBridgeRoutePublic)
		view.SetRouteMode("/help", "open")
		view.AddRoute("/api/v1")
		view.RemoveRoute("/")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); testBridgeRoutes(snapshot) != "/=required /api/v1=required* /help=public*" || snapshot.RouteErrorId != "" {
			t.Fatalf("the paths are %s", testBridgeRoutes(snapshot))
		}
		view.AddRoute("/help")
		sidecarViewSettle()
		if view.GetSnapshot().RouteErrorId != SidecarBridgeFieldHeld {
			t.Fatal("a path is added twice")
		}
		view.RemoveRoute("/help")
		view.RemoveRoute("/api/v1")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Edited {
			t.Fatalf("what is saved is an edit: %s", testBridgeRoutes(snapshot))
		}
		view.AddInvites("Me@inbox.example, you@inbox.example\nme@inbox.example")
		sidecarViewSettle()
		if invites := view.GetSnapshot().Invites; invites.Len() != 2 || invites.Get(0).Email != "me@inbox.example" || !invites.Get(1).Edited {
			t.Fatalf("invited %s", sidecarTestJson(t, invites))
		}
		view.AddInvites("third@inbox.example, nobody")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.InviteErrorId != SidecarBridgeFieldInvalid || snapshot.Invites.Len() != 2 {
			t.Fatalf("a part of a list is added: %s", sidecarTestJson(t, snapshot.Invites))
		}
		many := []string{}
		for i := range 63 {
			many = append(many, fmt.Sprintf("person-%d@inbox.example", i))
		}
		view.AddInvites(strings.Join(many, "\n"))
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.InviteErrorId != SidecarBridgeFieldFull || snapshot.Invites.Len() != 2 {
			t.Fatalf("%d are invited", snapshot.Invites.Len())
		}
		view.RemoveInvite("me@inbox.example")
		view.RemoveInvite("you@inbox.example")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Edited || snapshot.InviteErrorId != "" {
			t.Fatalf("no invites is an edit: %+v", snapshot)
		}
	})
}

// The parts of a save, each with what became of it.
func testBridgeParts(save *SidecarBridgeSignInSave) string {
	parts := []string{}
	for _, part := range save.Parts.getAll() {
		parts = append(parts, part.Id+"="+part.StateId)
	}
	return strings.Join(parts, " ")
}

// One save writes invites, then paths, then the sign-in, each once.
func TestSidecarBridgeSignInSavesItsPartsInOrder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		view := openTestBridgeSignInView(t, ownerCtx, source)
		view.SetAudience(SidecarBridgeAudienceInvited)
		view.AddRoute("/help")
		view.SetRouteMode("/help", SidecarBridgeRouteOptional)
		view.AddInvites("me@inbox.example")
		view.OpenSave()
		sidecarViewSettle()
		save := view.GetSnapshot().Save
		if testBridgeParts(save) != "invites=left routes=left sign_in=left" || save.EndsCharges || source.did() != "" {
			t.Fatalf("shown as %+v", save)
		}
		view.ConfirmSave(save.Id)
		view.ConfirmSave(save.Id)
		sidecarViewSettle()
		want := `invites:tls/443/inbox:me@inbox.example routes:tls/443/inbox:[{"prefix":"/","mode":"required"},{"prefix":"/help","mode":"optional"}] sign_in:tls/443/inbox:invited:ask`
		if snapshot := view.GetSnapshot(); source.did() != want || snapshot.Save.StateId != SidecarBridgeStepDone || snapshot.Edited || snapshot.AudienceId != SidecarBridgeAudienceInvited ||
			testBridgeParts(snapshot.Save) != "invites=done routes=done sign_in=done" {
			t.Fatalf("did %s: %+v", source.did(), snapshot.Save)
		}
		view.app.checkGiven()
	})
}

// Paths that open need the publication's own word, which the same save asks for.
func TestSidecarBridgeSignInAsksForTheGrantThatPathsNeed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		source.answers = []*sidecarBridgeSignInAnswer{{Ok: true, Rules: "saved", GrantNeeded: true}}
		view := openTestBridgeSignInView(t, ownerCtx, source)
		view.SetRouteMode("/", SidecarBridgeRouteOptional)
		if save := view.save(); testBridgeParts(save) != "routes=done sign_in=done" || !strings.HasSuffix(source.did(), " sign_in:tls/443/inbox:members-device:ask") {
			t.Fatalf("did %s: %+v", source.did(), save)
		}

		// a device that does not publish the name cannot ask for it
		source = newTestBridgeSignInSource(t)
		source.name.Published = false
		source.answers = []*sidecarBridgeSignInAnswer{{Ok: true, Rules: "saved", GrantNeeded: true}}
		view = openTestBridgeSignInView(t, ownerCtx, source)
		view.SetRouteMode("/", SidecarBridgeRouteOptional)
		if save := view.save(); save.StateId != SidecarBridgeStepDone || strings.Contains(source.did(), "sign_in") {
			t.Fatalf("did %s: %+v", source.did(), save)
		}
	})
}

// The first part that is refused ends a save, and what was not written stays an
// edit.
func TestSidecarBridgeSignInStopsAtARefusal(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		source.answers = []*sidecarBridgeSignInAnswer{{Ok: true, Rules: "saved"}, {Code: "not_config_writer"}}
		view := openTestBridgeSignInView(t, ownerCtx, source)
		view.SetAudience(SidecarBridgeAudienceAccounts)
		view.AddRoute("/help")
		view.AddInvites("me@inbox.example")
		save := view.save()
		snapshot := view.GetSnapshot()
		if save.StateId != SidecarBridgeStepFailed || save.PartId != SidecarBridgePartRoutes || save.ErrorId != "not_config_writer" || strings.Contains(source.did(), "sign_in") ||
			testBridgeParts(save) != "invites=done routes=failed sign_in=left" {
			t.Fatalf("did %s: %+v", source.did(), save)
		}
		if !snapshot.Edited || snapshot.AudienceId != SidecarBridgeAudienceAccounts || testBridgeRoutes(snapshot) != "/=required /help=required*" || snapshot.Invites.Get(0).Edited {
			t.Fatalf("left as %+v", snapshot)
		}
		// paths that never read back write no sign-in
		source.set(func(source *testBridgeSignInSource) { source.stuck, source.acts = true, nil })
		if save := view.save(); save.StateId != SidecarBridgeStepFailed || strings.Contains(source.did(), "sign_in") {
			t.Fatalf("did %s: %+v", source.did(), save)
		}
	})
}

// A change that waits for an approval is made again only when the person asks, and
// payment is off once the charges have ended.
func TestSidecarBridgeSignInApprovalAndCharges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		source.answers = []*sidecarBridgeSignInAnswer{{Code: "approval_pending", ApprovalId: "example"}, {Code: "charges_pending"}, {Ok: true, SignIn: "saved", ChargesEnded: true}}
		view := openTestBridgeSignInView(t, ownerCtx, source)
		view.SetVisitorsPay(SidecarBridgePayOff)
		save := view.save()
		if save.StateId != SidecarBridgeSaveApproval || save.ApprovalId != "example" || !save.EndsCharges || testBridgeParts(save) != "sign_in=approval" || strings.Count(source.did(), "sign_in") != 1 {
			t.Fatalf("did %s: %+v", source.did(), save)
		}
		// another read of the names is no word to go on
		source.set(func(source *testBridgeSignInSource) {})
		sidecarViewSettle()
		view.ConfirmSave(save.Id)
		sidecarViewSettle()
		if save := view.GetSnapshot().Save; save.StateId != SidecarBridgeSaveCharges || strings.Count(source.did(), "sign_in") != 2 {
			t.Fatalf("did %s: %+v", source.did(), save)
		}
		// the publication says off already, and the save still stands
		source.set(func(source *testBridgeSignInSource) {
			source.name.VisitorPays, source.name.ChargesPending = SidecarBridgePayOff, true
		})
		sidecarViewSettle()
		view.ConfirmSave(save.Id)
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Save.StateId != SidecarBridgeStepDone || strings.Count(source.did(), "sign_in") != 3 || snapshot.VisitorsPayId != SidecarBridgePayOff || snapshot.Edited {
			t.Fatalf("did %s: %+v", source.did(), snapshot.Save)
		}
	})
}

// Payment that is off and still costs visitors says so with every save closed, on a
// page that is opened anew too, and can be saved again with nothing edited. Once
// it has ended by itself the page says nothing of it, and a save that waited for it
// is done.
func TestSidecarBridgeSignInSaysThatChargesAreStillEnding(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		source.answers = []*sidecarBridgeSignInAnswer{{Code: "charges_pending"}, {Code: "charges_pending"}}
		first := openTestBridgeSignInView(t, ownerCtx, source)
		first.SetVisitorsPay(SidecarBridgePayOff)
		save := first.save()
		source.set(func(source *testBridgeSignInSource) {
			source.name.VisitorPays, source.name.ChargesPending = SidecarBridgePayOff, true
		})
		first.CloseSave(save.Id)
		sidecarViewSettle()
		second := openTestBridgeSignInView(t, ownerCtx, source)
		for _, view := range []*testBridgeSignInView{first, second} {
			if snapshot := view.GetSnapshot(); !snapshot.ChargesPending || !snapshot.CanSave || snapshot.Edited || snapshot.Save != nil || snapshot.VisitorsPayId != SidecarBridgePayOff {
				t.Fatalf("with the charges still ending: %+v", snapshot)
			}
		}

		// the save is the one that waited, and asks again
		second.OpenSave()
		sidecarViewSettle()
		save = second.GetSnapshot().Save
		if save == nil || save.StateId != SidecarBridgeSaveCharges || !save.EndsCharges || testBridgeParts(save) != "sign_in=charges" {
			t.Fatalf("shown as %+v", save)
		}
		second.ConfirmSave(save.Id)
		sidecarViewSettle()
		if save := second.GetSnapshot().Save; save.StateId != SidecarBridgeSaveCharges || strings.Count(source.did(), "sign_in:tls/443/inbox:members-device:off") != 2 {
			t.Fatalf("did %s: %+v", source.did(), save)
		}

		// another edit is saved with it, and still says that it ends them
		first.SetAudience(SidecarBridgeAudienceAccounts)
		first.OpenSave()
		sidecarViewSettle()
		if save := first.GetSnapshot().Save; save == nil || save.StateId != SidecarBridgeStepConfirm || !save.EndsCharges {
			t.Fatalf("shown as %+v", save)
		}
		first.RevertEdits()

		// the device ended them by itself
		source.set(func(source *testBridgeSignInSource) { source.name.ChargesPending = false })
		sidecarViewSettle()
		if snapshot := second.GetSnapshot(); snapshot.ChargesPending || snapshot.CanSave || snapshot.Save.StateId != SidecarBridgeStepDone || testBridgeParts(snapshot.Save) != "sign_in=done" {
			t.Fatalf("once they have ended: %+v, %+v", snapshot, snapshot.Save)
		}
		if snapshot := first.GetSnapshot(); snapshot.ChargesPending || snapshot.CanSave || snapshot.Save != nil || strings.Count(source.did(), "sign_in") != 2 {
			t.Fatalf("did %s: %+v", source.did(), snapshot)
		}
	})
}

// Only a whole yes is one.
func TestSidecarBridgeSignInAnswers(t *testing.T) {
	for _, each := range []struct {
		part   string
		ends   bool
		answer *sidecarBridgeSignInAnswer
		err    error
		step   string
		id     string
	}{
		{SidecarBridgePartRoutes, false, &sidecarBridgeSignInAnswer{Ok: true, Rules: "saved"}, nil, SidecarBridgeStepDone, ""},
		{SidecarBridgePartInvites, false, &sidecarBridgeSignInAnswer{Ok: true, Rules: "unchanged"}, nil, SidecarBridgeStepDone, ""},
		{SidecarBridgePartInvites, false, &sidecarBridgeSignInAnswer{Ok: true}, nil, SidecarBridgeStepFailed, ""},
		{SidecarBridgePartRoutes, false, &sidecarBridgeSignInAnswer{Ok: true, Rules: "saved", Code: "odd"}, nil, SidecarBridgeStepFailed, "odd"},
		{SidecarBridgePartSignIn, false, &sidecarBridgeSignInAnswer{Ok: true, SignIn: "saved"}, nil, SidecarBridgeStepDone, ""},
		{SidecarBridgePartSignIn, false, &sidecarBridgeSignInAnswer{Ok: true}, nil, SidecarBridgeStepFailed, ""},
		{SidecarBridgePartSignIn, true, &sidecarBridgeSignInAnswer{Ok: true, SignIn: "saved"}, nil, SidecarBridgeSaveCharges, ""},
		{SidecarBridgePartSignIn, true, &sidecarBridgeSignInAnswer{Ok: true, SignIn: "saved", ChargesEnded: true}, nil, SidecarBridgeStepDone, ""},
		{SidecarBridgePartSignIn, true, &sidecarBridgeSignInAnswer{Code: "charges_pending"}, nil, SidecarBridgeSaveCharges, ""},
		{SidecarBridgePartSignIn, false, &sidecarBridgeSignInAnswer{Code: "approval_pending"}, nil, SidecarBridgeStepFailed, ""},
		{SidecarBridgePartSignIn, false, &sidecarBridgeSignInAnswer{Code: "wrong_network"}, nil, SidecarBridgeStepChanged, "wrong_network"},
		{SidecarBridgePartSignIn, false, &sidecarBridgeSignInAnswer{Code: "not_publisher"}, nil, SidecarBridgeStepFailed, "not_publisher"},
		{SidecarBridgePartSignIn, false, nil, errors.New("no answer"), SidecarBridgeStepFailed, ""},
	} {
		if step, id := sidecarBridgeSaveStep(each.part, each.ends, each.answer, each.err); step != each.step || id != each.id {
			t.Fatalf("%s with %+v is %s %s", each.part, each.answer, step, id)
		}
	}
}

// What was changed elsewhere is not written over, and a save that was shown before
// is not made.
func TestSidecarBridgeSignInDropsAnEditOfWhatChanged(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		view := openTestBridgeSignInView(t, ownerCtx, source)
		view.SetAudience(SidecarBridgeAudienceAccounts)
		view.AddInvites("me@inbox.example")
		view.OpenSave()
		sidecarViewSettle()
		save := view.GetSnapshot().Save
		source.set(func(source *testBridgeSignInSource) { source.name.Audience = SidecarBridgeAudienceMembers })
		sidecarViewSettle()
		view.ConfirmSave(save.Id)
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Save != nil || !snapshot.EditDropped || snapshot.AudienceId != SidecarBridgeAudienceMembers || !snapshot.Edited || snapshot.Invites.Len() != 1 || source.did() != "" {
			t.Fatalf("did %s: %+v", source.did(), snapshot)
		}
		// someone else made the same edit
		source.set(func(source *testBridgeSignInSource) { source.name.Invites = []string{"me@inbox.example"} })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Edited || snapshot.Invites.Get(0).Edited {
			t.Fatalf("an edit that is saved is one still: %+v", snapshot)
		}
		view.RevertEdits()
		sidecarViewSettle()
		if view.GetSnapshot().EditDropped {
			t.Fatal("still says that an edit was dropped")
		}
	})
}

// Nothing is written for someone who has left, and a write that is out ends the
// save it was of alone.
func TestSidecarBridgeSignInEndsWithThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		source.delay = time.Second
		view := openTestBridgeSignInView(t, ownerCtx, source)
		view.AddInvites("me@inbox.example")
		view.SetAudience(SidecarBridgeAudienceInvited)
		view.OpenSave()
		sidecarViewSettle()
		view.ConfirmSave(view.GetSnapshot().Save.Id)
		time.Sleep(500 * time.Millisecond)
		view.member.leave()
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if strings.Contains(source.did(), "sign_in") || snapshot.Read.State != SidecarReadUnavailable || snapshot.Save != nil || snapshot.Host != "" || snapshot.Invites.Len() != 0 {
			t.Fatalf("did %s: %+v", source.did(), snapshot)
		}
	})
}

// The names are read from memory: an edit reads nothing and costs the same with
// one path as with all that fit, and a burst of changes is a few calls.
func TestSidecarBridgeSignInCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestBridgeSignInSource(t)
		view := openTestBridgeSignInView(t, ownerCtx, source)
		calls := view.app.calls()
		for i := range 1000 {
			source.set(func(source *testBridgeSignInSource) { source.name.ExpiresMs = int64(1<<62) + int64(i) })
		}
		sidecarViewSettle()
		if burst := view.app.calls() - calls; 8 < burst || view.GetSnapshot().ExpiresMillis != int64(1<<62)+999 {
			t.Fatalf("%d calls for a burst", burst)
		}
		for i := range 63 {
			view.AddRoute(fmt.Sprintf("/%s%02d", strings.Repeat("a", 250), i))
		}
		sidecarViewSettle()
		_, byteCount := view.app.lastSnapshot()
		if routes := view.GetSnapshot().Routes.Len(); routes != 64 || 32*1024 < byteCount {
			t.Fatalf("%d paths cross as %d B", routes, byteCount)
		}
		view.AddRoute("/one-more")
		sidecarViewSettle()
		if view.GetSnapshot().RouteErrorId != SidecarBridgeFieldFull {
			t.Fatal("more paths are added than fit")
		}
	})
}
