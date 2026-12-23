//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk"
)

// One controller of a table of the test's own: a counter with a secret, which Stop clears as the sdk's do.
type testPageController struct {
	version int64
	secret  string
	calls   []string
	changed func()
	refuses bool
}

func (self *testPageController) Start() {
	self.calls = append(self.calls, "start")
}

func (self *testPageController) Stop() {
	self.calls = append(self.calls, "stop")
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
	identity pageRunIdentity
	admitted bool
	opened   []*testPageController
	posted   []string
}

func newTestPageControllers(t *testing.T) *testPageControllers {
	t.Helper()
	self := &testPageControllers{
		identity: pageRunIdentity{network: sidecar.Id{1}, member: sidecar.Id{2}, device: sidecar.Id{3}, generation: 4},
		admitted: true,
	}
	openers := map[string]*pageControllerOpener{"counter": {
		params:  pageControllerParams{{"name", pageControllerArgText}},
		actions: map[string]pageControllerParams{"add": {{"version", pageControllerArgInteger}, {"on", pageControllerArgBool}, {"by", pageControllerArgNumber}}},
		open: func(owner *sdk.Sidecar, args pageControllerArgs) *pageControllerCalls {
			controller := &testPageController{version: 1, secret: args.text("name")}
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
					controller.calls = append(controller.calls, fmt.Sprintf("%s %d %t %g", action, args.integer("version"), args.bool("on"), args.number("by")))
					return false, nil
				},
			}
		},
	}}
	self.pageControllers = newPageControllers(t.Context(), openers, func(ctx context.Context) (pageRunIdentity, bool) {
		return self.identity, self.admitted
	}, func(ctx context.Context) *sdk.Sidecar {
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
	if want := []string{"start", "add 9007199254740991 true 1.5", "stop", "close"}; !slices.Equal(controller.calls, want) || controller.changed != nil {
		t.Fatalf("calls %q, wanted %q", controller.calls, want)
	}
	for _, operation := range []string{"view_read", "view_close"} {
		if _, code := controllers.ask(t, `"op":"`+operation+`","view":"`+id+`"`); code != "not_found" {
			t.Fatalf("%s of a closed view answered %q", operation, code)
		}
	}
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
	} {
		if _, code := controllers.ask(t, fields); code != "invalid" {
			t.Fatalf("%s answered %q", fields, code)
		}
	}
	if want := []string{"start"}; len(controllers.opened) != 1 || !slices.Equal(controllers.opened[0].calls, want) {
		t.Fatalf("a refused request reached a controller: %q", controllers.opened[0].calls)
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
		"no admission":       func(controllers *testPageControllers) { controllers.admitted = false },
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
			if !controllers.admitted {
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

// A run's thread is read from the core in the Worker, with no daemon to ask: over a network that has a Harness and no
// member yet, its record is refused by the core, and is not a thing this build cannot show.
func TestPageControllersSessionThreadReadsTheWorkersCore(t *testing.T) {
	worker := testPageWorker(t)
	testOpenNetwork(t, worker, sidecar.NewId())
	if copied := newPageSettings().Session.LocalCopyByteCount; copied != pageSessionCopyByteCount {
		t.Fatalf("a browser keeps %d bytes of session text", copied)
	}
	owner := sdk.NewSidecarOfPage(t.Context(), worker.current().local)
	defer owner.Close()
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
	deadline := time.After(30 * time.Second)
	for {
		state := thread.GetSnapshot().Read.State
		if state != sdk.SidecarReadLoading {
			if state != sdk.SidecarReadFailed && state != sdk.SidecarReadLocked {
				t.Fatalf("the thread of a network with no member is %q", state)
			}
			return
		}
		select {
		case <-changes:
		case <-deadline:
			t.Fatal("the thread did not answer")
		}
	}
}

// Every controller of the generated table opens over a Sidecar with nothing behind it, and its snapshot crosses.
func TestPageControllersOfTheTableOpen(t *testing.T) {
	values := map[pageControllerArgKind]any{
		pageControllerArgText: "", pageControllerArgBool: false, pageControllerArgInteger: int64(0), pageControllerArgNumber: 0.0,
	}
	for name, opener := range pageControllerOpeners {
		args := pageControllerArgs{}
		for _, param := range opener.params {
			args[param.name] = values[param.kind]
		}
		owner := sdk.NewSidecarOfPage(t.Context(), nil)
		calls := opener.open(owner, args)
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
