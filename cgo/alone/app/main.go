//go:build sidecar_alone

// One of our apps without its screens, for the tests of the folder above: a process of its own that starts the sdk as that
// app does (starts.go), with nothing the app doesn't install, and does what a person's screen would ask of it. What the
// platform supplies comes from platform.go: a key store, a presence key that asks the person, files and the network.
//
// It reads one JSON request a line and answers each with one line, in any order. A prompt of the platform's is a line too,
// which the person answers with the request "answer".
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
)

// The variable that holds the app's Config, as JSON.
const configEnv = "URNETWORK_ALONE_APP"

// How long the app waits for the sdk to answer one call.
const callTimeout = 3 * time.Minute

type Config struct {
	App string `json:"app"`
	// the build of it, one of starts
	Start       string `json:"start"`
	Directory   string `json:"directory"`
	HostName    string `json:"host_name"`
	ApiUrl      string `json:"api_url"`
	PlatformUrl string `json:"platform_url"`
	// the app as its store's test build (starts.go)
	Testing bool `json:"testing"`
	// started by the phone's system and not by the person, so nothing of it shows
	Behind bool `json:"behind"`
}

type Request struct {
	Id int64  `json:"id"`
	Op string `json:"op"`
	// what the call is on: sidecar, book, api, app (a phone's host or the desktop's daemon), host (the desktop's), shell, or a
	// view's number
	On   string            `json:"on"`
	View int64             `json:"view"`
	Name string            `json:"name"`
	Args []json.RawMessage `json:"args"`
	// read answers once the snapshot is another one than this, or WaitMillis are over
	After      json.RawMessage `json:"after"`
	WaitMillis int64           `json:"wait_millis"`
	Yes        bool            `json:"yes"`
}

type Answer struct {
	Id    int64           `json:"id,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
	Error string          `json:"error,omitempty"`
	Ask   *Ask            `json:"ask,omitempty"`
}

// A prompt of the platform's, open until it is answered.
type Ask struct {
	Id int64 `json:"id"`
	// presence, for the presence key, unlock, or browser, for a page in the person's browser (connect.go)
	Kind    string `json:"kind"`
	Act     string `json:"act"`
	Subject string `json:"subject"`
}

type app struct {
	config *Config
	start  *start
	// what the start set for the whole process (process.go), before anything of the sdk opened
	atStart *processSettings

	writeLock sync.Mutex

	// Windows' or Linux's (desktop_host.go), from the app's start to its end, nil on the others
	desktop *sdk.SidecarDesktopHost
	// one sign-in or sign-out at a time
	signInLock sync.Mutex
	// the last sign-out that the desktop's host asked for
	signOutAsked int64

	stateLock sync.Mutex
	space     *sdk.NetworkSpace
	device    sdk.Device
	running   runningSidecar
	// a phone's or the Mac's, from its first sign-in to the app's end
	host *sdk.SidecarAppHost
	// what an iPhone and a Mac have for filling in other apps (fill.go)
	autoFill   *fillHost
	views      map[int64]reflect.Value
	lastViewId int64
	// one look at the shell at a time
	followLock sync.Mutex
	asks       map[int64]chan *Request
	lastAskId  int64
	ended      teamEnd
	// the account's plan (buy.go), and the device that it was opened on
	balance   *sdk.SubscriptionBalanceViewController
	balanceOf sdk.Device
}

func main() {
	servesBrowser()
	// the log's own flags: -v=2 says each attempt of a request
	flag.Parse()
	config := &Config{}
	if err := json.Unmarshal([]byte(os.Getenv(configEnv)), config); err != nil {
		fmt.Fprintln(os.Stderr, configEnv+":", err)
		os.Exit(2)
	}
	start := starts[config.Start]
	if start == nil {
		fmt.Fprintln(os.Stderr, "no start for the app", config.App, config.Start)
		os.Exit(2)
	}
	if config.Testing {
		testing, err := start.testing()
		if err != nil {
			fmt.Fprintln(os.Stderr, "start:", err)
			os.Exit(2)
		}
		start = testing
	}
	app := &app{config: config, start: start, views: map[int64]reflect.Value{}, asks: map[int64]chan *Request{}, ended: make(teamEnd, 1)}
	if err := app.open(); err != nil {
		fmt.Fprintln(os.Stderr, "start:", err)
		os.Exit(2)
	}
	requests := bufio.NewReader(os.Stdin)
	for {
		line, err := requests.ReadBytes('\n')
		if err != nil {
			// the test is gone, and nobody quit the app
			os.Exit(3)
		}
		request := &Request{}
		if err := json.Unmarshal(line, request); err != nil {
			fmt.Fprintln(os.Stderr, "request:", err)
			os.Exit(2)
		}
		if request.Op == "quit" {
			err := app.quit()
			app.answer(request.Id, true, err)
			if err != nil {
				os.Exit(1)
			}
			return
		}
		go func() {
			value, err := app.do(request)
			app.answer(request.Id, value, err)
		}()
	}
}

func (self *app) write(answer *Answer) {
	line, err := json.Marshal(answer)
	if err != nil {
		line, _ = json.Marshal(&Answer{Id: answer.Id, Error: err.Error()})
	}
	self.writeLock.Lock()
	defer self.writeLock.Unlock()
	os.Stdout.Write(append(line, '\n'))
}

// An error with the causes of its attempts, which a request that used them all up leaves out of its own words.
func said(err error) string {
	message := err.Error()
	var exhausted *connect.HttpRequestExhaustedError
	if errors.As(err, &exhausted) {
		causes := []string{}
		for _, cause := range exhausted.Unwrap() {
			if text := cause.Error(); !slices.Contains(causes, text) {
				causes = append(causes, text)
			}
		}
		message += ": " + strings.Join(causes, "; ")
	}
	return message
}

func (self *app) answer(id int64, value any, err error) {
	if err != nil {
		self.write(&Answer{Id: id, Error: said(err)})
		return
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		self.write(&Answer{Id: id, Error: err.Error()})
		return
	}
	self.write(&Answer{Id: id, Value: encoded})
}

// Shows a prompt of the platform's, and waits for the person's yes or no.
func (self *app) ask(kind string, act string, subject string) bool {
	return self.prompt(kind, act, subject).Yes
}

// Shows a prompt, and waits for the request that answers it.
func (self *app) prompt(kind string, act string, subject string) *Request {
	answered := make(chan *Request, 1)
	self.stateLock.Lock()
	self.lastAskId += 1
	id := self.lastAskId
	self.asks[id] = answered
	self.stateLock.Unlock()
	self.write(&Answer{Ask: &Ask{Id: id, Kind: kind, Act: act, Subject: subject}})
	return <-answered
}

func (self *app) do(request *Request) (any, error) {
	switch request.Op {
	case "answer":
		self.stateLock.Lock()
		answered := self.asks[request.View]
		delete(self.asks, request.View)
		self.stateLock.Unlock()
		if answered == nil {
			return nil, errors.New("no such prompt")
		}
		answered <- request
		return true, nil
	case "process":
		return self.processSettings(), nil
	case "sign_up":
		return self.signUp(request.Args)
	case "verify":
		return true, self.verify(request.Args)
	case "sign_in":
		return true, self.signIn(request.Args)
	case "account_sign_in":
		return self.signInToAccount(request.Args)
	case "signed_out":
		return true, self.signedOut()
	case "left_data":
		return self.leftData()
	case "erase_left_data":
		return self.eraseLeftData(request.Args)
	case "enter":
		// another of the person's networks, with the sign-in that its page gave
		byJwt, err := argument[string](request.Args)
		if err != nil {
			return nil, err
		}
		return true, self.enter(*byJwt)
	case "network_name":
		return self.networkName()
	case "rename_network":
		return self.renameNetwork(request.Args)
	case "standing":
		return self.waitChange(request, func() (any, error) { return self.standing(), nil })
	case "device_id":
		target, err := self.target(&Request{On: "sidecar"})
		if err != nil {
			return nil, err
		}
		return target.Interface().(*sdk.Sidecar).GetSidecarId(), nil
	case "sign_in_ended":
		// why the server ended the sign-in, which the sign-in page then says; "" while it stands. android SignInNotice.kt,
		// apple SignedOutNotice.swift
		self.stateLock.Lock()
		device := self.device
		self.stateLock.Unlock()
		if device == nil {
			return nil, errors.New("nobody is signed in")
		}
		return device.GetAuthLogoutCause(), nil
	case "open":
		return self.openView(request)
	case "read":
		target, err := self.target(request)
		if err != nil {
			return nil, err
		}
		name := request.Name
		if name == "" {
			name = "GetSnapshot"
		}
		return self.waitChange(request, func() (any, error) { return self.call(target, name, request.Args) })
	case "act":
		target, err := self.target(request)
		if err != nil {
			return nil, err
		}
		return self.call(target, request.Name, request.Args)
	case "submit_private":
		return self.submitPrivate(request)
	case "close":
		target, err := self.target(request)
		if err != nil {
			return nil, err
		}
		self.stateLock.Lock()
		delete(self.views, request.View)
		self.stateLock.Unlock()
		return self.call(target, "Close", nil)
	case "send_feedback":
		return self.sendFeedback(request.Args)
	case "is_taken":
		return self.isTaken(request.Args)
	case "delete_account":
		return self.deleteAccount()
	case "team_ended":
		return self.ended.take()
	case "create_api_key":
		return self.createApiKey(request.Args)
	case "api_keys":
		return self.apiKeys()
	case "delete_api_key":
		return self.deleteApiKey(request.Args)
	case "buy_pro":
		return self.buyPro()
	case "report_purchase":
		return self.reportPurchase(request.Args)
	case "plan":
		return self.shownPlan(request)
	case "manage_plan":
		return self.managePlan()
	case "leave":
		// the person puts the app behind another one, and back
		self.foreground(request.Yes)
		return true, nil
	case "wake":
		return self.wake(request.Args)
	case "fill":
		return self.fill(request.Args)
	case "fill_suggestions":
		return self.fillSuggestions()
	}
	return nil, fmt.Errorf("no operation %q", request.Op)
}

// The value of read, once it is another one than the request's After or its wait is over.
func (self *app) waitChange(request *Request, read func() (any, error)) (any, error) {
	end := time.Now().Add(time.Duration(request.WaitMillis) * time.Millisecond)
	for {
		value, err := read()
		if err != nil {
			return nil, err
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, err
		}
		if string(encoded) != string(request.After) || !time.Now().Before(end) {
			return json.RawMessage(encoded), nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (self *app) target(request *Request) (reflect.Value, error) {
	if request.On == "" {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if view, ok := self.views[request.View]; ok {
			return view, nil
		}
		return reflect.Value{}, fmt.Errorf("no view %d", request.View)
	}
	self.stateLock.Lock()
	space, running := self.space, self.running
	self.stateLock.Unlock()
	switch request.On {
	case "api":
		return reflect.ValueOf(space.GetApi()), nil
	case "host":
		if self.desktop != nil {
			return reflect.ValueOf(self.desktop), nil
		}
	case "shell":
		if shell := self.shell(); shell != nil {
			return reflect.ValueOf(shell), nil
		}
	case "app":
		if running != nil {
			if handle := running.handle(); handle != nil {
				return reflect.ValueOf(handle), nil
			}
		}
	case "sidecar", "book":
		if running != nil {
			if owner := running.sidecar(); owner != nil {
				if request.On == "book" {
					return self.book(owner)
				}
				return reflect.ValueOf(owner), nil
			}
		}
	default:
		return reflect.Value{}, fmt.Errorf("nothing is called %q", request.On)
	}
	return reflect.Value{}, fmt.Errorf("the app has no %s now", request.On)
}

// Whether owner's device is a member's by now.
func isMembers(owner *sdk.Sidecar) bool {
	enrollment := struct {
		MemberId string `json:"member_id"`
	}{}
	return json.Unmarshal([]byte(owner.GetEnrollment()), &enrollment) == nil && enrollment.MemberId != ""
}

// Opens the controller Open<Name>ViewController of request.On, or of the first that has it, and starts it as a screen does.
func (self *app) openView(request *Request) (any, error) {
	if request.Name == "NetworkMenu" {
		menu, err := self.openMenu()
		if err != nil {
			return nil, err
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.lastViewId += 1
		self.views[self.lastViewId] = reflect.ValueOf(menu)
		return self.lastViewId, nil
	}
	places := []string{"host", "sidecar", "app", "api"}
	if request.On != "" {
		places = []string{request.On}
	}
	missing := []string{}
	for _, place := range places {
		target, err := self.target(&Request{On: place})
		if err != nil {
			missing = append(missing, err.Error())
			continue
		}
		method := target.MethodByName("Open" + request.Name + "ViewController")
		if owner, ok := target.Interface().(*sdk.Sidecar); ok && request.Name == "ComputePlans" && !isMembers(owner) {
			// the plans stand on the person's account until the device is their network's: android PlansViewModel.kt openForAccount,
			// apple ComputePlansController.swift, windows and linux Plans.cpp OpenAlone
			missing = append(missing, "the app's sidecar is nobody's yet")
			continue
		}
		if !method.IsValid() && place == "api" {
			method = target.MethodByName("OpenSidecar" + request.Name + "ViewController")
		}
		if !method.IsValid() {
			continue
		}
		if self.start.documents && (request.Name == "Storage" || request.Name == "StorageRestore" || request.Name == "StorageBringBack" || request.Name == "Takeout") {
			// android StorageViewModel.kt, export, RestoreUi.kt and the page of a takeout
			if owner, ok := target.Interface().(*sdk.Sidecar); ok {
				owner.SetStorageFolders(documentFolders{})
			}
		}
		out, err := self.invoke(method, request.Args)
		if err != nil {
			return nil, err
		}
		if len(out) != 1 || out[0].IsNil() {
			return nil, fmt.Errorf("%s has no screen %s now", place, request.Name)
		}
		if support, ok := out[0].Interface().(*sdk.SidecarSupportViewController); ok {
			// android SupportViewModel.kt, apple SupportController.swift, windows and linux SupportScreen.cpp
			support.SetDeviceLogsHost(ownLogs{})
			if self.start.hostClass == "" {
				self.stateLock.Lock()
				device := self.device
				self.stateLock.Unlock()
				support.SetDeviceLogsDevice(device)
			}
		}
		if rows, ok := out[0].Interface().(*sdk.SidecarAccountRowsViewController); ok {
			// android AccountRowValues.kt, apple SidecarAccountList.swift, windows and linux AccountList.cpp
			if owner, err := self.target(&Request{On: "sidecar"}); err == nil {
				rows.AttachSidecar(owner.Interface().(*sdk.Sidecar))
			}
		}
		if plan, ok := out[0].Interface().(*sdk.SidecarTeamPlanViewController); ok {
			// android TeamPlanUi.kt, apple TeamPlanController.swift, windows and linux TeamPlanScreen.cpp
			plan.SetBuild(self.start.distribution, self.start.testChannel)
			plan.SetGuest(sdk.SidecarComputeGuestNo)
		}
		if plans, ok := out[0].Interface().(*sdk.SidecarComputePlansViewController); ok {
			// android PlansViewModel.kt, apple ComputePlansController.swift, windows and linux Plans.cpp
			plans.SetBuild(self.start.distribution, self.start.testChannel)
			plans.SetGuest(sdk.SidecarComputeGuestNo)
		}
		if compute, ok := out[0].Interface().(*sdk.SidecarComputeViewController); ok {
			// android BalanceViewModel.kt, apple ComputeBalanceController.swift, windows BalanceScreen.cpp, linux ComputeScreen.cpp
			compute.SetBuild(self.start.distribution, self.start.testChannel)
		}
		if begin := out[0].MethodByName("Start"); begin.IsValid() && begin.Type().NumIn() == 0 {
			begin.Call(nil)
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.lastViewId += 1
		self.views[self.lastViewId] = out[0]
		// one that shows with the shell alone is told of it now
		self.ShellChanged()
		return self.lastViewId, nil
	}
	return nil, fmt.Errorf("this app can't open %s (%s)", request.Name, strings.Join(missing, "; "))
}

// Calls name of target, and waits for the answer of one that takes a callback.
func (self *app) call(target reflect.Value, name string, args []json.RawMessage) (any, error) {
	method := target.MethodByName(name)
	if !method.IsValid() {
		return nil, fmt.Errorf("%s has no %s", target.Type(), name)
	}
	out, err := self.invoke(method, args)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	if out[0].Kind() == reflect.Pointer && out[0].IsNil() {
		return nil, nil
	}
	return out[0].Interface(), nil
}

type resultCallback chan *sdk.SidecarResult

func (self resultCallback) Result(result *sdk.SidecarResult, err error) {
	if err != nil {
		result = &sdk.SidecarResult{Message: err.Error()}
	}
	self <- result
}

type fileCallback chan *sdk.SidecarMailFileCopy

func (self fileCallback) Result(file *sdk.SidecarMailFileCopy, err error) {
	if err != nil {
		file = &sdk.SidecarMailFileCopy{ErrorId: err.Error()}
	}
	self <- file
}

// Calls method with args, in order. The app's own Api and device, which no screen's person chooses, are given where asked for.
func (self *app) invoke(method reflect.Value, args []json.RawMessage) ([]reflect.Value, error) {
	self.stateLock.Lock()
	space, device := self.space, self.device
	self.stateLock.Unlock()
	methodType := method.Type()
	in := []reflect.Value{}
	var answered resultCallback
	var saved fileCallback
	for i := range methodType.NumIn() {
		switch wants := methodType.In(i); {
		case wants == reflect.TypeFor[*sdk.Api]():
			in = append(in, reflect.ValueOf(space.GetApi()))
		case wants == reflect.TypeFor[sdk.SidecarResultCallback]():
			answered = make(resultCallback, 1)
			in = append(in, reflect.ValueOf(answered))
		case wants == reflect.TypeFor[sdk.SidecarMailFileCallback]():
			saved = make(fileCallback, 1)
			in = append(in, reflect.ValueOf(saved))
		case wants == reflect.TypeFor[sdk.SidecarTeamLeftListener](), wants == reflect.TypeFor[sdk.SidecarTeamDeletedListener]():
			in = append(in, self.teamListener(wants))
		case device != nil && wants.Kind() != reflect.String && reflect.TypeOf(device).AssignableTo(wants):
			in = append(in, reflect.ValueOf(device))
		default:
			if len(args) == 0 {
				return nil, fmt.Errorf("argument %d, a %s, is missing", i+1, wants)
			}
			value := reflect.New(wants)
			if err := json.Unmarshal(args[0], value.Interface()); err != nil {
				return nil, fmt.Errorf("argument %d, a %s: %w", i+1, wants, err)
			}
			in, args = append(in, value.Elem()), args[1:]
		}
	}
	if len(args) != 0 {
		return nil, fmt.Errorf("%d arguments too many", len(args))
	}
	out := method.Call(in)
	if n := len(out); 0 < n && methodType.Out(n-1) == reflect.TypeFor[error]() {
		if err, _ := out[n-1].Interface().(error); err != nil {
			return nil, err
		}
		out = out[:n-1]
	}
	if answered != nil || saved != nil {
		select {
		case result := <-answered:
			return []reflect.Value{reflect.ValueOf(result)}, nil
		case file := <-saved:
			return []reflect.Value{reflect.ValueOf(file)}, nil
		case <-time.After(callTimeout):
			return nil, errors.New("the call has not answered")
		}
	}
	return out, nil
}

func argument[T any](args []json.RawMessage) (*T, error) {
	value := new(T)
	if len(args) != 1 {
		return nil, fmt.Errorf("%d arguments, not one", len(args))
	}
	return value, json.Unmarshal(args[0], value)
}

func awaitApi[R any](call func(callback connect.ApiCallback[R])) (R, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
	defer cancel()
	callback, results := connect.NewBlockingApiCallback[R](ctx)
	call(callback)
	select {
	case reply := <-results:
		return reply.Result, reply.Error
	case <-ctx.Done():
		var none R
		return none, ctx.Err()
	}
}
