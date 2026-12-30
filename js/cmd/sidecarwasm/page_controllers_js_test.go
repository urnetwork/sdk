//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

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

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk"
)

// One controller of a table of the test's own: a counter with a secret, which Stop clears as the sdk's do.
type testPageController struct {
	// the view's, which ends before the controller is stopped
	ctx     context.Context
	version int64
	secret  string
	calls   []string
	changed func()
	refuses bool
	// the bytes of the last take, as they were handed over
	taken []byte
}

func (self *testPageController) Start() {
	self.calls = append(self.calls, "start")
}

func (self *testPageController) Stop() {
	call := "stop"
	if self.ctx.Err() != nil {
		call = "stop, its view ended"
	}
	self.calls = append(self.calls, call)
	self.secret = ""
	self.version += 1
}

func (self *testPageController) Close() {
	self.calls = append(self.calls, "close")
}

func (self *testPageController) change() {
	self.version += 1
	if self.changed != nil {
		self.changed()
	}
}

type testPageSub func()

func (self testPageSub) Close() {
	self()
}

type testPageSnapshot struct {
	Version int64  `json:"version"`
	Since   int64  `json:"since"`
	Secret  string `json:"secret"`
}

type testPageControllers struct {
	*pageControllers
	identity                                     pageRunIdentity
	isAdmitted, isEnrolled, isDeleted, isRemoved bool
	opened                                       []*testPageController
	posted                                       []string
	framedOwners                                 int
}

func newTestPageControllers(t *testing.T) *testPageControllers {
	t.Helper()
	self := &testPageControllers{
		identity:   pageRunIdentity{network: sidecar.Id{1}, member: sidecar.Id{2}, device: sidecar.Id{3}, generation: 4},
		isAdmitted: true, isEnrolled: true,
	}
	counter := pageControllerOpener{
		params:  pageControllerParams{{"name", pageControllerArgText}},
		actions: pageControllerActions{{"add", pageControllerParams{{"version", pageControllerArgInteger}, {"on", pageControllerArgBool}, {"by", pageControllerArgNumber}}}},
		frame: pageControllerActions{
			{"tell", pageControllerParams{{"times", pageControllerArgInteger}}},
			{"take", pageControllerParams{{"key", pageControllerArgBytes}, {"times", pageControllerArgInteger}}},
		},
		open: func(ctx context.Context, owner *sdk.Sidecar, args pageControllerArgs) *pageControllerCalls {
			if args.text("name") == "" {
				return nil
			}
			controller := &testPageController{ctx: ctx, version: 1, secret: args.text("name")}
			self.opened = append(self.opened, controller)
			return &pageControllerCalls{
				lifecycle: controller,
				listen: func(changed func()) sdk.Sub {
					controller.changed = changed
					return testPageSub(func() { controller.changed = nil })
				},
				since: func(version int64) (any, int64) {
					return &testPageSnapshot{Version: controller.version, Since: version, Secret: controller.secret}, controller.version
				},
				act: func(action string, args pageControllerArgs) (any, error) {
					if controller.refuses {
						return nil, errors.New("withheld")
					}
					if action == "take" {
						controller.taken = args.bytes("key")
						controller.calls = append(controller.calls, fmt.Sprintf("take %d %s", args.integer("times"), controller.taken))
						return nil, nil
					}
					if action == "tell" {
						controller.calls = append(controller.calls, fmt.Sprintf("tell %d", args.integer("times")))
						return []string{"a", "secret"}, nil
					}
					controller.calls = append(controller.calls, fmt.Sprintf("%s %d %t %g", action, args.integer("version"), args.bool("on"), args.number("by")))
					return false, nil
				},
			}
		},
	}
	early := counter
	early.beforeAdmission = true
	last := counter
	last.afterDeletion = true
	kept := counter
	kept.afterRemoval = true
	sheet := counter
	sheet.frameOnly, sheet.actions = true, nil
	openers := map[string]*pageControllerOpener{"counter": &counter, "early": &early, "last": &last, "kept": &kept, "sheet": &sheet}
	self.pageControllers = newPageControllers(t.Context(), openers, func(ctx context.Context) (pageRunIdentity, bool) {
		return self.identity, self.isAdmitted
	}, func(ctx context.Context) (pageRunIdentity, bool) {
		return self.identity, self.isEnrolled
	}, func(ctx context.Context) (pageRunIdentity, bool) {
		return self.identity, self.isDeleted
	}, func(ctx context.Context) (pageRunIdentity, bool) {
		return self.identity, self.isRemoved
	}, func(ctx context.Context, framed bool) *sdk.Sidecar {
		if framed {
			self.framedOwners += 1
			return sdk.NewSidecarOfPageFrame(ctx, nil)
		}
		return sdk.NewSidecarOfPage(ctx, nil)
	}, func(change []byte) { self.posted = append(self.posted, string(change)) })
	t.Cleanup(self.pageControllers.Close)
	return self
}

// The view a request answers, or its refusal's code. Nothing of a controller's own error reaches the page.
func (self *testPageControllers) ask(t *testing.T, fields string) (map[string]any, string) {
	t.Helper()
	raw := string(self.HandleJson(t.Context(), []byte(`{"id":"fixture",`+fields+`}`)))
	reply := struct {
		Id   string         `json:"id"`
		Ok   bool           `json:"ok"`
		Code string         `json:"code"`
		View map[string]any `json:"view"`
	}{}
	if err := json.Unmarshal([]byte(raw), &reply); err != nil || reply.Ok == (reply.Code != "") || strings.Contains(raw, "withheld") {
		t.Fatalf("%s answered %s", fields, raw)
	}
	return reply.View, reply.Code
}

func (self *testPageControllers) open(t *testing.T) string {
	t.Helper()
	view, code := self.ask(t, `"op":"view_open","controller":"counter","args":{"name":"n"}`)
	if code != "" {
		t.Fatalf("open: %s", code)
	}
	return view["id"].(string)
}

// Lets the views' goroutines run until they wait again.
func settleTestPageControllers() {
	time.Sleep(5 * time.Millisecond)
}

func TestPageControllersOpenActAndClose(t *testing.T) {
	controllers := newTestPageControllers(t)
	view, _ := controllers.ask(t, `"op":"view_open","controller":"counter","args":{"name":"n"}`)
	id := view["id"].(string)
	controller := controllers.opened[0]
	if snapshot := view["snapshot"].(map[string]any); snapshot["version"] != 1.0 || snapshot["since"] != 0.0 {
		t.Fatalf("opened as %v", view)
	}
	view, code := controllers.ask(t, `"op":"view_act","view":"`+id+`","controller":"counter","action":"add","args":{"version":9007199254740991,"on":true,"by":1.5}`)
	if code != "" || view["value"] != false || !slices.Contains(controller.calls, "add 9007199254740991 true 1.5") {
		t.Fatalf("add answered %v %s, %q", view, code, controller.calls)
	}
	controller.refuses = true
	if _, code := controllers.ask(t, `"op":"view_act","view":"`+id+`","controller":"counter","action":"add","args":{"version":1,"on":true,"by":1}`); code != "refused" {
		t.Fatalf("a refused action answered %q", code)
	}
	view, _ = controllers.ask(t, `"op":"view_close","view":"`+id+`"`)
	if snapshot := view["snapshot"].(map[string]any); snapshot["secret"] != "" {
		t.Fatalf("closed with its secret: %v", view)
	}
	if want := []string{"start", "add 9007199254740991 true 1.5", "stop, its view ended", "close"}; !slices.Equal(controller.calls, want) || controller.changed != nil {
		t.Fatalf("calls %q, wanted %q", controller.calls, want)
	}
	for _, operation := range []string{"view_read", "view_close"} {
		if _, code := controllers.ask(t, `"op":"`+operation+`","view":"`+id+`"`); code != "not_found" {
			t.Fatalf("%s of a closed view answered %q", operation, code)
		}
	}
}

// What an act has asked the person ends with the view, and not with a page that is only out of sight, as one is behind
// the browser's own passkey prompt.
func TestPageControllersViewsContextEndsWithTheViewAlone(t *testing.T) {
	controllers := newTestPageControllers(t)
	id, other := controllers.open(t), controllers.open(t)
	for _, shown := range []string{"false", "true", "false"} {
		if _, code := controllers.ask(t, `"op":"view_show","view":"`+id+`","shown":`+shown); code != "" {
			t.Fatalf("shown %s answered %q", shown, code)
		}
	}
	one, two := controllers.opened[0], controllers.opened[1]
	connect.AssertEqual(t, one.ctx.Err(), nil)
	if _, code := controllers.ask(t, `"op":"view_close","view":"`+id+`"`); code != "" {
		t.Fatalf("close answered %q", code)
	}
	connect.AssertEqual(t, one.ctx.Err(), context.Canceled)
	connect.AssertEqual(t, two.ctx.Err(), nil)
	// the browser is no member's any more
	controllers.isAdmitted = false
	if _, code := controllers.ask(t, `"op":"view_read","view":"`+other+`"`); code != "unavailable" {
		t.Fatalf("a withdrawn member's view answered %q", code)
	}
	connect.AssertEqual(t, two.ctx.Err(), context.Canceled)
}

func TestPageControllersRefuseWhatTheirTableDoesNotName(t *testing.T) {
	controllers := newTestPageControllers(t)
	id := controllers.open(t)
	act := `"op":"view_act","view":"` + id + `","controller":"counter","action":"add","args":`
	for _, fields := range []string{
		`"op":"view_open","controller":"other","args":{}`,
		`"op":"view_open","controller":"counter","args":{}`,
		`"op":"view_open","controller":"counter","args":{"name":"n","network_id":"x"}`,
		`"op":"view_open","controller":"counter","args":{"name":null}`,
		`"op":"view_open","controller":"counter","args":{"name":""}`,
		`"op":"view_open","controller":"counter","args":{"name":"n"},"member":"x"`,
		act + `{}`,
		act + `{"version":1,"on":true}`,
		act + `{"version":"1","on":true,"by":1}`,
		act + `{"version":1.5,"on":true,"by":1}`,
		act + `{"version":1,"on":1,"by":1}`,
		`"op":"view_act","view":"` + id + `","controller":"counter","action":"Close","args":{}`,
		`"op":"view_act","view":"` + id + `","controller":"other","action":"add","args":{"version":1,"on":true,"by":1}`,
		`"op":"view_show","view":"` + id + `"`,
		`"op":"view_other","view":"` + id + `"`,
		`"op":"view_act","view":"` + id + `","controller":"counter","action":"tell","args":{"times":1}`,
	} {
		if _, code := controllers.ask(t, fields); code != "invalid" {
			t.Fatalf("%s answered %q", fields, code)
		}
	}
	if want := []string{"start"}; len(controllers.opened) != 1 || !slices.Equal(controllers.opened[0].calls, want) {
		t.Fatalf("a refused request reached a controller: %q", controllers.opened[0].calls)
	}
}

// What the frame draws itself is asked by its own operation, and the page's asks for it are refused.
func TestPageControllersKeepTheFramesActionsFromThePage(t *testing.T) {
	controllers := newTestPageControllers(t)
	id := controllers.open(t)
	view, code := controllers.ask(t, `"op":"view_frame","view":"`+id+`","controller":"counter","action":"tell","args":{"times":2}`)
	if texts, ok := view["value"].([]any); code != "" || !ok || len(texts) != 2 || texts[1] != "secret" {
		t.Fatalf("the frame was answered %v %q", view, code)
	}
	for fields, want := range map[string]string{
		`"op":"view_act","view":"` + id + `","controller":"counter","action":"tell","args":{"times":2}`:                         "invalid",
		`"op":"view_frame","view":"` + id + `","controller":"counter","action":"add","args":{"version":1,"on":true,"by":1}`:     "invalid",
		`"op":"view_frame","view":"` + id + `","controller":"early","action":"tell","args":{"times":2}`:                         "invalid",
		`"op":"view_frame","view":"` + id + `","controller":"counter","action":"tell","args":{}`:                                "invalid",
		`"op":"view_frame","view":"00000000000000000000000000000000","controller":"counter","action":"tell","args":{"times":2}`: "not_found",
	} {
		if view, code := controllers.ask(t, fields); code != want || view != nil {
			t.Fatalf("%s answered %v %q", fields, view, code)
		}
	}
	if want := []string{"start", "tell 2"}; !slices.Equal(controllers.opened[0].calls, want) {
		t.Fatalf("calls %q", controllers.opened[0].calls)
	}
}

// An enrolled browser that isn't admitted has the marked controller alone. The admission leaves it open, and the end of
// the admission ends the others alone.
func TestPageControllersOpenBeforeTheAdmissionOnlyWhatIsMarked(t *testing.T) {
	controllers := newTestPageControllers(t)
	controllers.isAdmitted = false
	if _, code := controllers.ask(t, `"op":"view_open","controller":"counter","args":{"name":"n"}`); code != "unavailable" {
		t.Fatalf("before the admission an unmarked controller answered %q", code)
	}
	view, code := controllers.ask(t, `"op":"view_open","controller":"early","args":{"name":"n"}`)
	if code != "" || len(controllers.opened) != 1 {
		t.Fatalf("the marked one answered %q", code)
	}
	early := view["id"].(string)
	add := `"op":"view_act","view":"` + early + `","controller":"early","action":"add","args":{"version":1,"on":true,"by":1}`
	controllers.isAdmitted = true
	controllers.open(t)
	controllers.isAdmitted = false
	controllers.opened[1].change()
	controllers.opened[0].change()
	settleTestPageControllers()
	if _, code := controllers.ask(t, add); code != "" || len(controllers.posted) != 2 || controllers.opened[0].secret == "" || controllers.opened[1].secret != "" {
		t.Fatalf("the admission's end left %q, posted %q", code, controllers.posted)
	}
	controllers.isEnrolled = false
	if _, code := controllers.ask(t, add); code != "unavailable" || controllers.opened[0].secret != "" {
		t.Fatalf("without an enrollment it answered %q", code)
	}
	if _, code := controllers.ask(t, `"op":"view_open","controller":"early","args":{"name":"n"}`); code != "unavailable" {
		t.Fatalf("without an enrollment it opened: %q", code)
	}
}

// A browser whose network was deleted has the controller marked for that alone, and no other browser has it.
func TestPageControllersOpenAfterADeletionOnlyWhatIsMarked(t *testing.T) {
	controllers := newTestPageControllers(t)
	open := func(name string) (map[string]any, string) {
		return controllers.ask(t, `"op":"view_open","controller":"`+name+`","args":{"name":"n"}`)
	}
	if _, code := open("last"); code != "unavailable" || len(controllers.opened) != 0 {
		t.Fatalf("a standing network's browser answered %q", code)
	}
	controllers.isAdmitted, controllers.isEnrolled, controllers.isDeleted = false, false, true
	for _, name := range []string{"counter", "early"} {
		if _, code := open(name); code != "unavailable" {
			t.Fatalf("after the deletion %s answered %q", name, code)
		}
	}
	view, code := open("last")
	if code != "" || len(controllers.opened) != 1 {
		t.Fatalf("the marked one answered %q", code)
	}
	id := view["id"].(string)
	if _, code := controllers.ask(t, `"op":"view_act","view":"`+id+`","controller":"last","action":"add","args":{"version":1,"on":true,"by":1}`); code != "" {
		t.Fatalf("its action answered %q", code)
	}
	controllers.SignedOut()
	if controllers.opened[0].secret != "" {
		t.Fatal("the sign-out left it open")
	}
}

// A browser that was removed and still keeps the network's storage has the controller marked for that, and nothing else.
// The same one is an admitted browser's too, and each ends with the state it opened in.
func TestPageControllersOpenAfterARemovalOnlyWhatIsMarked(t *testing.T) {
	controllers := newTestPageControllers(t)
	open := func(name string) (map[string]any, string) {
		return controllers.ask(t, `"op":"view_open","controller":"`+name+`","args":{"name":"n"}`)
	}
	if _, code := open("kept"); code != "" || len(controllers.opened) != 1 {
		t.Fatalf("an admitted browser's answered %q", code)
	}
	controllers.isAdmitted, controllers.isEnrolled = false, false
	if _, code := open("kept"); code != "unavailable" || controllers.opened[0].secret != "" {
		t.Fatalf("a browser that keeps nothing answered %q", code)
	}
	controllers.isRemoved = true
	for _, name := range []string{"counter", "early", "last"} {
		if _, code := open(name); code != "unavailable" {
			t.Fatalf("after the removal %s answered %q", name, code)
		}
	}
	view, code := open("kept")
	if code != "" || len(controllers.opened) != 2 {
		t.Fatalf("the marked one answered %q", code)
	}
	add := `"op":"view_act","view":"` + view["id"].(string) + `","controller":"kept","action":"add","args":{"version":1,"on":true,"by":1}`
	if _, code := controllers.ask(t, add); code != "" {
		t.Fatalf("its action answered %q", code)
	}
	// signed out, or in again
	controllers.isRemoved = false
	if _, code := controllers.ask(t, add); code != "unavailable" || controllers.opened[1].secret != "" {
		t.Fatalf("once the storage is gone it answered %q", code)
	}
}

// Many changes while a page is busy are one push, and each push follows the one before.
func TestPageControllersPushEachChangeOnce(t *testing.T) {
	controllers := newTestPageControllers(t)
	id := controllers.open(t)
	controller := controllers.opened[0]
	for range 1000 {
		controller.change()
	}
	settleTestPageControllers()
	controller.changed()
	settleTestPageControllers()
	controller.change()
	settleTestPageControllers()
	want := []string{
		`{"id":"` + id + `","from":1,"snapshot":{"version":1001,"since":1,"secret":"n"}}`,
		`{"id":"` + id + `","from":1001,"snapshot":{"version":1002,"since":1001,"secret":"n"}}`,
	}
	if !slices.Equal(controllers.posted, want) {
		t.Fatalf("posted %q", controllers.posted)
	}
	controllers.ask(t, `"op":"view_show","view":"`+id+`","shown":false`)
	settleTestPageControllers()
	if last := controllers.posted[len(controllers.posted)-1]; !strings.Contains(last, `"secret":""`) || controller.calls[1] != "stop" {
		t.Fatalf("hidden, it posted %s", last)
	}
	controllers.ask(t, `"op":"view_show","view":"`+id+`","shown":true`)
	if controller.calls[2] != "start" {
		t.Fatalf("shown again: %q", controller.calls)
	}
}

// Another enrollment, or none, ends every view before anything more of it is told.
func TestPageControllersEndWithTheirMember(t *testing.T) {
	for name, retire := range map[string]func(*testPageControllers){
		"another enrollment": func(controllers *testPageControllers) { controllers.identity.generation += 1 },
		"another member":     func(controllers *testPageControllers) { controllers.identity.member = sidecar.Id{9} },
		"no admission":       func(controllers *testPageControllers) { controllers.isAdmitted = false },
	} {
		t.Run(name, func(t *testing.T) {
			controllers := newTestPageControllers(t)
			first, second := controllers.open(t), controllers.open(t)
			retire(controllers)
			controllers.opened[0].change()
			settleTestPageControllers()
			slices.Sort(controllers.posted)
			want := []string{`{"id":"` + first + `","from":0,"ended":true}`, `{"id":"` + second + `","from":0,"ended":true}`}
			slices.Sort(want)
			if !slices.Equal(controllers.posted, want) {
				t.Fatalf("posted %q", controllers.posted)
			}
			for _, controller := range controllers.opened {
				if controller.secret != "" || controller.calls[len(controller.calls)-1] != "close" {
					t.Fatalf("left as %+v", controller)
				}
			}
			wantCode := "not_found"
			if !controllers.isAdmitted {
				wantCode = "unavailable"
			}
			if _, code := controllers.ask(t, `"op":"view_read","view":"`+first+`"`); code != wantCode {
				t.Fatalf("a retired view answered %q", code)
			}
		})
	}
}

func TestPageControllersAreBoundedAndEndAtSignOut(t *testing.T) {
	controllers := newTestPageControllers(t)
	for range pageControllerOpenMaxCount {
		controllers.open(t)
	}
	if _, code := controllers.ask(t, `"op":"view_open","controller":"counter","args":{"name":"n"}`); code != "unavailable" {
		t.Fatalf("one too many answered %q", code)
	}
	controllers.SignedOut()
	if len(controllers.posted) != pageControllerOpenMaxCount || len(controllers.views) != 0 {
		t.Fatalf("%d ended, %d left", len(controllers.posted), len(controllers.views))
	}
	controllers.open(t)
	controllers.Close()
	if _, code := controllers.ask(t, `"op":"view_open","controller":"counter","args":{"name":"n"}`); code != "unavailable" {
		t.Fatalf("a closed Worker opened a view: %q", code)
	}
}

// The page's Sidecar over a network that worker opened and enrolled: what a view shows is a member's, and one that opens
// before the enrollment shows nothing of it for good.
func testPageMember(t *testing.T, ctx context.Context, worker *pageWorker) *sdk.Sidecar {
	t.Helper()
	installTestPageWebSocket(t)
	testEnrollNetwork(t, worker, sidecar.NewId())
	local := worker.current().local
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		state := local.Status().State
		if state == sidecar.SidecarStateOnline || state == sidecar.SidecarStateOffline {
			break
		}
		if deadline.Before(time.Now()) {
			t.Fatalf("the enrolled network is %s", state)
		}
	}
	owner := sdk.NewSidecarOfPage(ctx, local)
	t.Cleanup(owner.Close)
	return owner
}

// A run's thread is read from the core in the Worker, with no daemon to ask. A network with no member shows none. For its
// member the core answers that it has no such run, which is not a thing this build cannot show.
func TestPageControllersSessionThreadReadsTheWorkersCore(t *testing.T) {
	if copied := newPageSettings().Session.LocalCopyByteCount; copied != pageSessionCopyByteCount {
		t.Fatalf("a browser keeps %d bytes of session text", copied)
	}
	deadline := time.After(2 * time.Minute)
	answer := func(owner *sdk.Sidecar) string {
		thread := owner.OpenSessionThreadViewController(nil, sidecar.NewId().String(), sidecar.NewId().String())
		defer thread.Close()
		changes := make(chan struct{}, 1)
		defer thread.AddListener(pageControllerListener(func() {
			select {
			case changes <- struct{}{}:
			default:
			}
		})).Close()
		thread.Start()
		for {
			if state := thread.GetSnapshot().Read.State; state != sdk.SidecarReadLoading {
				return state
			}
			select {
			case <-changes:
			case <-deadline:
				t.Fatal("the thread did not answer")
			}
		}
	}
	noMember := testPageWorker(t)
	testOpenNetwork(t, noMember, sidecar.NewId())
	nobody := sdk.NewSidecarOfPage(t.Context(), noMember.current().local)
	defer nobody.Close()
	if state := answer(nobody); state != sdk.SidecarReadNotAllowed {
		t.Fatalf("the thread of a network with no member is %q", state)
	}
	owner := testPageMember(t, t.Context(), testPageWorker(t))
	if state := answer(owner); state != sdk.SidecarReadFailed && state != sdk.SidecarReadEmpty {
		t.Fatalf("the thread of a run that isn't here is %q", state)
	}

	// one of another device is opened by its run alone: a record, with nothing to tell its agent
	record := owner.OpenSessionThreadViewController(nil, "", sidecar.NewId().String())
	defer record.Close()
	record.Start()
	for record.GetSnapshot().Follow != sdk.SidecarThreadRecorded {
		select {
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatalf("a run of another device is %q", record.GetSnapshot().Follow)
		}
	}
	if can := *record.GetSnapshot().Can; can != (sdk.SidecarThreadCan{}) {
		t.Fatalf("a record offers %+v", can)
	}
}

// Every controller of the generated table opens over a Sidecar with nothing behind it, and its snapshot crosses. The file
// screen alone says no there: it is of the member whom the browser is enrolled as.
func TestPageControllersOfTheTableOpen(t *testing.T) {
	for name, opener := range pageControllerOpeners {
		for _, text := range []string{"", sidecar.NewId().String()} {
			values := map[pageControllerArgKind]any{
				pageControllerArgText: text, pageControllerArgBool: false, pageControllerArgInteger: int64(0), pageControllerArgNumber: 0.0,
			}
			args := pageControllerArgs{}
			for _, param := range opener.params {
				args[param.name] = values[param.kind]
			}
			owner := sdk.NewSidecarOfPage(t.Context(), nil)
			if opener.frameOnly {
				if opener.open(t.Context(), owner, args) != nil {
					t.Fatalf("%s opens for ur.io's page", name)
				}
				owner.Close()
				owner = sdk.NewSidecarOfPageFrame(t.Context(), nil)
			}
			calls := opener.open(t.Context(), owner, args)
			if name == "fileEditor" {
				if calls != nil {
					t.Fatalf("%s opens for nobody", name)
				}
				owner.Close()
				continue
			}
			if calls == nil && text == "" {
				owner.Close()
				continue
			}
			sub := calls.listen(func() {})
			calls.lifecycle.Start()
			snapshot, version := calls.since(0)
			encoded, err := json.Marshal(snapshot)
			if err != nil || version < 1 || !strings.Contains(string(encoded), `"version":`) {
				t.Fatalf("%s: version %d, %s, %v", name, version, encoded, err)
			}
			sub.Close()
			calls.lifecycle.Close()
			owner.Close()
		}
	}
}

// What starts a network, and the recovery words, shown or typed, are the frame's alone. Only the set-up, a restore from
// an export, which the person can stop and take off this browser again, asking to be let in with the wait for an
// approver, what a clock that is wrong and a page that is too old say open before the admission, and only the erase after a
// deletion. After
// the admission the frame has what the page must not hold: what a person types for an agent, what reaches a calendar
// (B18) and a link to a file (decision 1433).
func TestPageControllersSetUpStartsInTheFrameAlone(t *testing.T) {
	early := map[string][2][]string{
		// a clock that is wrong can be why this browser isn't let in, and the page asks nothing of it
		"deviceClock": {nil, nil},
		"setUp":       {{"later", "setUp", "words", "wroteDown"}, {"createCode", "setOffline"}},
		// the page answers the question about another device that has the storage. A yes counts only for the device that the
		// question names, and only after the words that the frame took
		"storageRestore": {{"goOn", "restore"}, {"cancel", "cancelHolderLost", "check", "confirmHolderLost", "giveUp", "refresh"}},
		"teamAsk":        {nil, {"ask", "refresh", "setInvite"}},
		"update":         {nil, {"refresh"}},
		"waiting":        {{"enterWords"}, {"lookAgain", "setOffline"}},
	}
	names := func(actions pageControllerActions) []string {
		var names []string // nil for none
		for _, action := range actions {
			names = append(names, action.name)
		}
		slices.Sort(names)
		return names
	}
	// what else the frame's sheets alone ask of a controller that the page has open
	framed := map[string][]string{
		"calendars": {"enter"},
		// the yes to losing what may be the last copy: a page's word erases nothing
		"deletedNetwork": {"erase"},
		"fileLinks":      {"getMadeLink", "openLink"},
		// what the person types for an agent
		"humanInput": {"decline", "enter"},
		// an invite's code (decision 1434)
		"networkShares": {"inviteCode", "look"},
		"publishName":   {"getNameLink"},
		// an export that is brought back is opened with the recovery words
		"storageBringBack": {"open"},
	}
	for name, opener := range pageControllerOpeners {
		frame := names(opener.frame)
		want, opensEarly := early[name]
		connect.AssertEqual(t, opener.beforeAdmission, opensEarly)
		connect.AssertEqual(t, opener.afterDeletion, name == "deletedNetwork")
		connect.AssertEqual(t, opener.afterRemoval, name == "storage")
		if !opensEarly {
			if opener.frameOnly {
				// the key origin's own, of which the page has nothing
				connect.AssertEqual(t, len(opener.actions), 0)
				continue
			}
			connect.AssertEqual(t, frame, slices.Sorted(slices.Values(framed[name])))
			continue
		}
		connect.AssertEqual(t, frame, want[0])
		connect.AssertEqual(t, names(opener.actions), want[1])
	}
}

// The remote control of a harness with one session, which says what the agent was asked.
type testPageHarnesses struct {
	lock       sync.Mutex
	agent      sidecar.HarnessManageAgent
	view       string
	isWatched  bool
	isSent     bool
	operations []string
}

func (self *testPageHarnesses) Call(ctx context.Context, raw json.RawMessage) (any, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	request := &struct {
		Operation, Harness, View string
		Body                     map[string]any
	}{}
	if ctx.Err() != nil || json.Unmarshal(raw, request) != nil || request.Operation != "list" && request.Harness != "enclave:studio" {
		return nil, sidecar.ErrHarnessSpecInvalid
	}
	reply := &sidecar.HarnessRemoteReply{}
	isView := self.view != "" && request.View == self.view
	switch {
	case request.Operation == "attach" && request.View == "" && request.Body["session"] == self.agent.Run.String():
		self.view = sidecar.NewId().String()
		reply.View, reply.Agent, reply.Agents = self.view, self.agent.Id.String(), []sidecar.HarnessManageAgent{self.agent}
	case request.Operation == "watch" && isView:
		self.isWatched = true
		reply.Starts = map[string]uint64{self.agent.Id.String(): 0}
	case request.Operation == "events" && isView:
		if self.isWatched && !self.isSent {
			self.isSent = true
			for i, event := range []*sidecar.HarnessEvent{
				sidecar.NewHarnessAgentStartEvent(),
				sidecar.NewHarnessUiRequestEvent(&sidecar.HarnessUiRequest{Id: "ask", Method: "confirm", Title: "Go on?"}),
			} {
				event.Agent, event.Seq, event.Enclave = self.agent.Id.String(), uint64(i+1), "enclave:studio"
				encoded, err := event.Json()
				if err != nil {
					return nil, err
				}
				reply.Events = append(reply.Events, encoded)
			}
		}
		return reply, nil
	case request.Operation == "command" && isView, request.Operation == "respond_ui" && isView:
	case request.Operation == "unmanage" && isView:
		self.view = ""
	default:
		return nil, sidecar.ErrHarnessRpcRefused
	}
	said := []string{request.Operation}
	for _, name := range []string{"mode", "text", "id"} {
		if text, ok := request.Body[name].(string); ok {
			said = append(said, text)
		}
	}
	self.operations = append(self.operations, strings.Join(said, " "))
	return reply, nil
}

func (self *testPageHarnesses) Close() {}

func (self *testPageHarnesses) said() []string {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.operations)
}

// A session in an enclave is followed in the Worker by the page's own remote control: it is attached to, never joined, the
// person tells its agent by the thread, and it is let go of once the views of an enrollment end.
func TestPageControllersHarnessThread(t *testing.T) {
	harnesses := &testPageHarnesses{agent: sidecar.HarnessManageAgent{Id: sidecar.NewId(), Run: sidecar.NewId(), Status: sidecar.AgentStateWorking}}
	ownerCtx, endOwner := context.WithCancel(t.Context())
	defer endOwner()
	owner := testPageMember(t, ownerCtx, testPageWorker(t))
	owner.SetHarnesses(harnesses)
	opener := pageControllerOpeners["harnessThread"]
	calls := opener.open(t.Context(), owner, pageControllerArgs{"harness_id": "enclave:studio", "agent_id": "", "run_id": harnesses.agent.Run.String()})
	calls.lifecycle.Start()
	wait := func(what string, isDone func(snapshot *sdk.SidecarThreadSnapshot) bool) *sdk.SidecarThreadSnapshot {
		t.Helper()
		deadline := time.After(30 * time.Second)
		for {
			value, _ := calls.since(0)
			snapshot := value.(*sdk.SidecarThreadSnapshot)
			if isDone(snapshot) {
				return snapshot
			}
			select {
			case <-time.After(20 * time.Millisecond):
			case <-deadline:
				t.Fatalf("%s: %s, %s, %q, %v", what, snapshot.Follow, snapshot.Read.State, snapshot.LinkErrorId, harnesses.said())
			}
		}
	}
	snapshot := wait("the dialog", func(snapshot *sdk.SidecarThreadSnapshot) bool { return snapshot.Waiting.Len() == 1 })
	if snapshot.Follow != sdk.SidecarThreadLive || !snapshot.Running || *snapshot.Can != (sdk.SidecarThreadCan{Prompt: true, Steer: true, Stop: true, Answer: true, StopJob: true, TakeBack: true}) {
		t.Fatalf("the thread is %s, running %t, and can %+v", snapshot.Follow, snapshot.Running, *snapshot.Can)
	}
	act := func(action string, args pageControllerArgs) {
		t.Helper()
		if _, err := calls.act(action, args); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	for i, say := range []pageControllerArgs{
		{"how": sdk.SidecarThreadSayPrompt, "text": "one"},
		{"how": sdk.SidecarThreadSaySteer, "text": "two"},
		{"how": sdk.SidecarThreadSayFollowUp, "text": "three"},
	} {
		act("say", say)
		wait("a text there", func(snapshot *sdk.SidecarThreadSnapshot) bool { return snapshot.Told.SentCount == int64(i+1) })
	}
	act("stopTurn", nil)
	wait("the stop there", func(snapshot *sdk.SidecarThreadSnapshot) bool {
		return !snapshot.Told.Stopping && slices.Contains(harnesses.said(), "command abort")
	})
	answer := pageControllerArgs{"request_id": "ask", "response_json": `{"confirmed":true}`}
	act("answerDialog", answer)
	answered := wait("the answer there", func(snapshot *sdk.SidecarThreadSnapshot) bool {
		return snapshot.Told.AnsweringId == "" && slices.Contains(harnesses.said(), "respond_ui ask")
	})
	if answered.Told.Failed != "" {
		t.Fatalf("told %+v", *answered.Told)
	}
	// a dialog is answered once, and nothing is told without words
	act("answerDialog", answer)
	wait("the second answer refused", func(snapshot *sdk.SidecarThreadSnapshot) bool {
		return snapshot.Told.Failed == sdk.SidecarThreadToldAnswer && snapshot.Told.FailedId == sdk.SidecarThreadTellNotSent && snapshot.Told.RequestId == "ask"
	})
	act("say", pageControllerArgs{"how": sdk.SidecarThreadSayPrompt, "text": ""})

	// the Worker ends the owner before its views (pageControllers.endAll)
	endOwner()
	calls.lifecycle.Stop()
	calls.lifecycle.Close()
	want := []string{"attach", "watch", "command prompt one", "command steer two", "command follow_up three", "command abort", "respond_ui ask", "unmanage"}
	for deadline := time.Now().Add(20 * time.Second); !slices.Equal(harnesses.said(), want); {
		if deadline.Before(time.Now()) {
			t.Fatalf("the harness was asked %q", harnesses.said())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A controller of the frame's own sheet opens by the frame's operation alone, from a Sidecar of its own, and has no
// action of the page's. It ends with the admission, as every other.
func TestPageControllersOfTheFramesOwnSheet(t *testing.T) {
	controllers := newTestPageControllers(t)
	if _, code := controllers.ask(t, `"op":"view_open","controller":"sheet","args":{"name":"n"}`); code != "invalid" {
		t.Fatalf("the page opened it: %q", code)
	}
	for _, name := range []string{"counter", "early", "last"} {
		if _, code := controllers.ask(t, `"op":"view_frame_open","controller":"`+name+`","args":{"name":"n"}`); code != "invalid" {
			t.Fatalf("the frame opened the page's %s: %q", name, code)
		}
	}
	controllers.ask(t, `"op":"view_open","controller":"counter","args":{"name":"n"}`)
	view, code := controllers.ask(t, `"op":"view_frame_open","controller":"sheet","args":{"name":"n"}`)
	if code != "" || controllers.framedOwners != 1 {
		t.Fatalf("the frame's open: %q, %d owners", code, controllers.framedOwners)
	}
	id := view["id"].(string)
	if _, code := controllers.ask(t, `"op":"view_act","view":"`+id+`","controller":"sheet","action":"tell","args":{"times":2}`); code != "invalid" {
		t.Errorf("the page's act: %q", code)
	}
	if view, code := controllers.ask(t, `"op":"view_frame","view":"`+id+`","controller":"sheet","action":"tell","args":{"times":2}`); code != "" || view["value"] == nil {
		t.Errorf("the frame's act: %q %v", code, view)
	}
	controllers.isAdmitted = false
	if _, code := controllers.ask(t, `"op":"view_read","view":"`+id+`"`); code != "unavailable" {
		t.Errorf("read once the browser is let in no more: %q", code)
	}
	if calls := controllers.opened[len(controllers.opened)-1].calls; !slices.Contains(calls, "close") {
		t.Errorf("it stayed open: %v", calls)
	}
}

// Automatic approvals are turned on in the frame's own sheet alone: the page has no action for it, and can't open the
// sheet's controller.
func TestPageControllersTurnApprovalsOnInTheFrameAlone(t *testing.T) {
	page, sheet := pageControllerOpeners["autoApprovals"], pageControllerOpeners["autoApprovalsSheet"]
	if _, has := page.actions.params("turnOn"); has || page.frame != nil || page.frameOnly {
		t.Fatalf("the page's own: %v, the frame's %v", page.actions, page.frame)
	}
	names := []string{}
	for _, action := range sheet.frame {
		names = append(names, action.name)
	}
	if slices.Sort(names); !sheet.frameOnly || len(sheet.actions) != 0 || !slices.Equal(names, []string{"refresh", "setMode", "turnOn"}) {
		t.Fatalf("the sheet's: %v, the page's %v", names, sheet.actions)
	}
}
