//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The sidecar's screens on ur.io (sidecar DESIGN.md §18.10, owner decision of 2026-12-22): the sdk's shared view
// controllers run here, beside the core, and the page only draws their snapshots.
//
//	view_open {controller, args}          opens and starts a controller, answering its id and its whole snapshot
//	view_act {view, controller, action, args}  one action, whose outcome shows in the snapshot
//	view_read {view}                      the whole snapshot, for a page that missed a change
//	view_show {view, shown}               stops the controller while its page is hidden, and starts it again
//	view_close {view}                     ends it, answering what it still shows once its secrets are cleared
//	view_frame {view, controller, action, args}  one action of the key origin's own frame, which the page can't ask
//	view_frame_open {controller, args}    view_open, of a controller that the frame alone has, which the page can't ask
//
// Each change is pushed, unasked, through the scope's urnetworkSidecarView as {id, from, snapshot}: what changed since
// version from. The controllers tell of their changes at most once a frame. A view the Worker ended itself, as when
// this browser's enrollment changed, pushes {id, ended} once.
//
//   - The page names a controller and an action of the generated table (page_controllers_table_js.go), with exactly its
//     arguments. Nothing it sends names a network, a member, a device or an approval.
//   - Only a full member device has them. The signed admission is read again before each open, act, read and push, and
//     a view opened for another enrollment ends with every other one. A few controllers are what a browser needs to get
//     there (page_views.json's before_admission): they open on the enrollment alone, and nothing else does. One that a
//     browser still has which was removed and keeps the network's storage (after_removal) opens there too, and the sdk
//     then gives it that storage alone.
//   - What must not reach the page is an action of the frame (page_views.json's frame): the frame draws the answer
//     itself, after a person's tap in it, and its loader takes view_frame from no page.
//   - A controller of the frame's own sheet (page_views.json's frame_only) opens by view_frame_open alone, and the loader
//     passes nothing of it to the page: neither its id, nor a snapshot, nor a change. Those open from a Sidecar of their
//     own, which shows the frame what the page's never holds (sdk.NewSidecarOfPageFrame), and what their acts ask of the
//     browser's key goes to the frame.
//   - worker.js takes these from its own frame alone and posts the changes to it alone: they are never relayed.
//   - No action takes a presence proof. WebAuthn stays in the page, with the presence_* operations
//     (page_controller_presence_js.go).
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"sync"
	"syscall/js"

	"github.com/urnetwork/sdk"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The global function worker.js sets for the changes: it takes one change's JSON.
const pageControllerFunctionName = "urnetworkSidecarView"

// More than a page shows at once: a section's list and detail, the shell's lines and a dialog. The Bot's run alone has
// eighteen open, and one more than this is refused, so what it shows would be missing without a word (mmm's
// app-bot-views.test.mjs counts them).
const pageControllerOpenMaxCount = 32

// A page's longest value is a draft, which the loader bounds to less.
const pageControllerRequestMaxByteCount = 2 * 1024 * 1024

// What the network's API answered can be longer: a large Team's own DNS records. The loader bounds its text to 8 MiB, which
// this leaves room for with each quote in it escaped.
const pageNetworkAnswerMaxByteCount = 24 * 1024 * 1024

var pageControllerOperations = []string{"view_open", "view_act", "view_read", "view_show", "view_close", "view_frame", "view_frame_open", pageNetworkAnswerOperation}

var (
	errPageControllerArgs   = errors.New("the controller takes other arguments")
	errPageControllerAbsent = errors.New("no such view")
)

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:       "view_controllers",
		operations: func(op string) bool { return slices.Contains(pageControllerOperations, op) },
		start:      startPageControllers,
	})
}

// How a value crosses.
type pageControllerArgKind int

const (
	pageControllerArgText pageControllerArgKind = iota
	pageControllerArgBool
	pageControllerArgInteger
	pageControllerArgNumber
	// what a person typed or picked in the key origin's own sheet, which is never in the request's JSON (page_frame_bytes_js.go)
	pageControllerArgBytes
)

type pageControllerParam struct {
	name string
	kind pageControllerArgKind
}

type pageControllerParams []pageControllerParam

// What an action takes, by the actions' names.
type pageControllerActions []struct {
	name   string
	params pageControllerParams
}

func (self pageControllerActions) params(name string) (pageControllerParams, bool) {
	for _, action := range self {
		if action.name == name {
			return action.params, true
		}
	}
	return nil, false
}

// Values the params checked, by name. The table reads a thousand of them, so none of the five is inlined there.
type pageControllerArgs map[string]any

//go:noinline
func (self pageControllerArgs) text(name string) string {
	return self[name].(string)
}

//go:noinline
func (self pageControllerArgs) bool(name string) bool {
	return self[name].(bool)
}

//go:noinline
func (self pageControllerArgs) integer(name string) int64 {
	return self[name].(int64)
}

//go:noinline
func (self pageControllerArgs) number(name string) float64 {
	return self[name].(float64)
}

//go:noinline
func (self pageControllerArgs) bytes(name string) []byte {
	return self[name].([]byte)
}

// Exactly these params, each of its kind. beside is what came beside the JSON.
func (self pageControllerParams) args(raw map[string]json.RawMessage, beside map[string][]byte) (pageControllerArgs, error) {
	if len(raw)+len(beside) != len(self) {
		return nil, errPageControllerArgs
	}
	args := pageControllerArgs{}
	for _, param := range self {
		if param.kind == pageControllerArgBytes {
			value, ok := beside[param.name]
			if !ok {
				return nil, errPageControllerArgs
			}
			args[param.name] = value
			continue
		}
		value, ok := raw[param.name]
		if !ok || bytes.Equal(value, []byte("null")) {
			return nil, errPageControllerArgs
		}
		var err error
		switch param.kind {
		case pageControllerArgText:
			args[param.name], err = pageControllerArg[string](value)
		case pageControllerArgBool:
			args[param.name], err = pageControllerArg[bool](value)
		case pageControllerArgInteger:
			args[param.name], err = pageControllerArg[int64](value)
		case pageControllerArgNumber:
			args[param.name], err = pageControllerArg[float64](value)
		}
		if err != nil {
			return nil, errPageControllerArgs
		}
	}
	return args, nil
}

func pageControllerArg[T any](raw json.RawMessage) (T, error) {
	var value T
	err := json.Unmarshal(raw, &value)
	return value, err
}

// One controller of the generated table.
type pageControllerOpener struct {
	name    string
	params  pageControllerParams
	actions pageControllerActions
	// the key origin's frame alone asks these, none of them an action's name
	frame pageControllerActions
	// the key origin's frame alone opens it
	frameOnly bool
	// it opens in a browser that is enrolled and not admitted
	beforeAdmission bool
	// it opens in a browser whose network was deleted, and in no other
	afterDeletion bool
	// it opens also in a browser that was removed from the network and still keeps its storage
	afterRemoval bool
	// ctx ends as the page closes the view, before the controller does
	open func(ctx context.Context, owner *sdk.Sidecar, args pageControllerArgs) *pageControllerCalls
}

// The generated table by the controllers' names.
var pageControllerOpeners = pageControllersByName(pageControllerTable)

func pageControllersByName(table []pageControllerOpener) map[string]*pageControllerOpener {
	openers := map[string]*pageControllerOpener{}
	for i := range table {
		openers[table[i].name] = &table[i]
	}
	return openers
}

// An open controller's calls, each typed in the table, nil where its args name nothing to open. act takes only an action
// and args its opener checked.
type pageControllerCalls struct {
	lifecycle sdk.ViewController
	listen    func(changed func()) sdk.Sub
	since     func(version int64) (snapshot any, nowVersion int64)
	act       func(action string, args pageControllerArgs) (any, error)
}

// One controller the page opened.
type pageControllerView struct {
	id      string
	name    string
	scope   *pageControllerScope
	calls   *pageControllerCalls
	cancel  context.CancelFunc
	sub     sdk.Sub
	changed chan struct{}
	done    chan struct{}

	// held while a snapshot is read and handed over, so the page gets them in order
	sendLock sync.Mutex
	version  int64
}

// The whole snapshot, which the next change follows.
func (self *pageControllerView) whole() any {
	self.sendLock.Lock()
	defer self.sendLock.Unlock()
	snapshot, version := self.calls.since(0)
	self.version = version
	return snapshot
}

func (self *pageControllerView) signal() {
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// The controller clears its secrets in Stop, before it returns.
func (self *pageControllerView) end() any {
	close(self.done)
	self.cancel()
	self.sub.Close()
	self.calls.lifecycle.Stop()
	snapshot := self.whole()
	self.calls.lifecycle.Close()
	return snapshot
}

// Whose the open views are. Its owner and identity are under the controllers' stateLock.
type pageControllerScope struct {
	// who may have them now, and false when nobody may
	current     func() (pageRunIdentity, bool)
	identity    pageRunIdentity
	owner       *sdk.Sidecar
	ownerCancel context.CancelFunc
}

type pageControllers struct {
	ctx     context.Context
	cancel  context.CancelFunc
	openers map[string]*pageControllerOpener
	// the Sidecar the controllers of one enrollment open from, the page's or the frame's. It ends with ctx.
	newOwner func(ctx context.Context, framed bool) *sdk.Sidecar
	post     func(change []byte)

	stateLock sync.Mutex
	// the enrolled full member's views, those of a browser that is enrolled, whether or not it is admitted, those of one
	// whose network was deleted, and those of one that was removed and keeps the storage; and the enrolled full member's in
	// the frame's own sheets
	admitted, enrolled, deleted, removed, framed *pageControllerScope
	views                                        map[string]*pageControllerView

	// what the page asks the network's API for with its own sign-in
	networkAsks *pageNetworkAsks
	// the files of a readable copy that wait for the page; nil where no network is opened, as in a test
	takeout func() *pageTakeout
	// ends the page's tunings with the admitted member, nil for none. They open again for the next one
	endTunings func()
}

func startPageControllers(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.ctx == nil || network.local == nil || network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	approvals := func() (pageControllerApprovals, error) { return network.pageApprovals() }
	presence := &pageControllerPresence{approvals: approvals, post: postPageController}
	inputs := startPageInputs(network, presence)
	// one for the page, since a tuning goes on while its screen is closed
	tunings := sdk.NewSidecarPageTunings(network.local, openPageTuningProgram)
	// one for the core, which every owner of a scope shares
	goAppEngines := sync.Once{}
	var controllers *pageControllers
	controllers = newPageControllers(network.ctx, pageControllerOpeners, network.currentMember, network.enrolledMember, network.deletedMember, network.removedMember, func(ctx context.Context, framed bool) *sdk.Sidecar {
		if framed {
			owner := sdk.NewSidecarOfPageFrame(ctx, network.local)
			owner.SetPagePresence(&pageControllerPresence{approvals: approvals, post: postPageController, framed: true})
			owner.SetPageNetwork(&pageFrameNetworkAsks{asks: controllers.networkAsks})
			return owner
		}
		owner := sdk.NewSidecarOfPage(ctx, network.local)
		owner.SetPagePresence(presence)
		owner.SetPageNetwork(controllers.networkAsks)
		owner.SetPageCloudReturn(pageCloudReturn())
		owner.SetPageWhole(pageWholeProgram{})
		owner.SetPageInputs(inputs)
		owner.SetPageTunings(tunings)
		if remote := pageHarnessRemoteOf(network); remote != nil {
			owner.SetHarnesses(remote)
		}
		if takeout := pageTakeoutOf(network); takeout != nil {
			owner.SetPageTakeout(takeout)
		}
		goAppEngines.Do(func() { owner.SetGoAppEngineHost(pageGoAppEngineHost{}) })
		return owner
	}, postPageController)
	controllers.endTunings = tunings.End
	controllers.takeout = func() *pageTakeout { return pageTakeoutOf(network) }
	watchPageWhole(network.ctx, network.local, pageWholeProgram{})
	return controllers, nil
}

func newPageControllers(
	ctx context.Context,
	openers map[string]*pageControllerOpener,
	admitted func(ctx context.Context) (pageRunIdentity, bool),
	enrolled func(ctx context.Context) (pageRunIdentity, bool),
	deleted func(ctx context.Context) (pageRunIdentity, bool),
	removed func(ctx context.Context) (pageRunIdentity, bool),
	newOwner func(ctx context.Context, framed bool) *sdk.Sidecar,
	post func(change []byte),
) *pageControllers {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &pageControllers{
		ctx:      cancelCtx,
		cancel:   cancel,
		openers:  openers,
		admitted: &pageControllerScope{current: func() (pageRunIdentity, bool) { return admitted(cancelCtx) }},
		enrolled: &pageControllerScope{current: func() (pageRunIdentity, bool) { return enrolled(cancelCtx) }},
		deleted:  &pageControllerScope{current: func() (pageRunIdentity, bool) { return deleted(cancelCtx) }},
		removed:  &pageControllerScope{current: func() (pageRunIdentity, bool) { return removed(cancelCtx) }},
		framed:   &pageControllerScope{current: func() (pageRunIdentity, bool) { return admitted(cancelCtx) }},
		newOwner: newOwner,
		post:     post,
		views:    map[string]*pageControllerView{},

		networkAsks: newPageNetworkAsks(post),
	}
}

// The Worker's function, read at each post.
func postPageController(change []byte) {
	post := js.Global().Get(pageControllerFunctionName)
	if post.Type() == js.TypeFunction {
		post.Invoke(string(change))
	}
}

func (self *pageControllers) Close() {
	self.cancel()
	self.endAll()
}

func (self *pageControllers) SignedOut() {
	self.endAll()
}

func (self *pageControllers) endAll() {
	self.end(self.admitted)
	self.end(self.enrolled)
	self.end(self.deleted)
	self.end(self.removed)
	self.end(self.framed)
}

// Ends every view of scope.
func (self *pageControllers) end(scope *pageControllerScope) {
	views := func() []*pageControllerView {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		views := []*pageControllerView{}
		for id, view := range self.views {
			if view.scope == scope {
				views = append(views, view)
				delete(self.views, id)
			}
		}
		if scope.ownerCancel != nil {
			scope.ownerCancel()
		}
		scope.owner, scope.ownerCancel, scope.identity = nil, nil, pageRunIdentity{}
		return views
	}()
	for _, view := range views {
		view.end()
		self.postChange(&pageControllerChange{Id: view.id, Ended: true})
	}
	if scope == self.admitted && self.endTunings != nil {
		self.endTunings()
	}
}

// Whether the one the scope's open views are of may still have them. If not, they end.
func (self *pageControllers) standing(scope *pageControllerScope) (pageRunIdentity, bool) {
	identity, ok := scope.current()
	stale := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return scope.owner != nil && (!ok || identity != scope.identity)
	}()
	if stale {
		self.end(scope)
	}
	return identity, ok && self.ctx.Err() == nil
}

// The Sidecar of the scope's views of identity, made with the first of them.
func (self *pageControllers) ownerOf(scope *pageControllerScope, identity pageRunIdentity) (*sdk.Sidecar, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || pageControllerOpenMaxCount <= len(self.views) || scope.owner != nil && scope.identity != identity {
		return nil, false
	}
	if scope.owner == nil {
		ownerCtx, cancel := context.WithCancel(self.ctx)
		scope.owner, scope.ownerCancel, scope.identity = self.newOwner(ownerCtx, scope == self.framed), cancel, identity
	}
	return scope.owner, true
}

// Whose view request is about: the admitted member's, but for what opens before the admission, after a deletion or in a
// browser that was removed.
func (self *pageControllers) scopeOf(request *pageControllerRequest) *pageControllerScope {
	if request.Operation == "view_frame_open" {
		return self.framed
	} else if request.Operation == "view_open" {
		switch opener := self.openers[request.Controller]; {
		case opener != nil && opener.afterDeletion:
			return self.deleted
		case opener != nil && opener.beforeAdmission:
			return self.enrolled
		case opener != nil && opener.afterRemoval:
			if _, removed := self.standing(self.removed); removed {
				return self.removed
			}
		}
	} else if view := self.view(request.View); view != nil {
		return view.scope
	} else if request.Operation == pageNetworkAnswerOperation {
		// what a removed browser's page asked for with its own sign-in, as its devices' names
		if _, removed := self.standing(self.removed); removed {
			return self.removed
		}
	}
	return self.admitted
}

func (self *pageControllers) view(id string) *pageControllerView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.views[id]
}

type pageControllerRequest struct {
	Id         string                     `json:"id"`
	Operation  string                     `json:"op"`
	Controller string                     `json:"controller"`
	View       string                     `json:"view"`
	Action     string                     `json:"action"`
	Args       map[string]json.RawMessage `json:"args"`
	Shown      *bool                      `json:"shown"`
	// network_answer's (page_network_asks_js.go)
	Ask    string  `json:"ask"`
	Status *int    `json:"status"`
	Answer *string `json:"answer"`

	// what came beside a view_frame, and never in its JSON
	beside map[string][]byte
}

// What the page gets of a view. A snapshot is what its screen draws.
type pageControllerAnswer struct {
	Id       string `json:"id,omitempty"`
	Snapshot any    `json:"snapshot,omitempty"`
	// what an action answers beside the snapshot, nil where it answers nothing
	Value *any `json:"value,omitempty"`
}

func (self *pageControllers) HandleJson(ctx context.Context, raw []byte) []byte {
	return self.handleJson(raw, nil)
}

// beside is what crosses with a view_frame of the key origin's own sheet, by its params' names, and is the caller's to clear.
func (self *pageControllers) handleJson(raw []byte, beside map[string][]byte) []byte {
	request := &pageControllerRequest{beside: beside}
	reply := &pageViewReply{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if pageNetworkAnswerMaxByteCount < len(raw) || decoder.Decode(request) != nil || decoder.Decode(new(any)) != io.EOF ||
		pageControllerRequestMaxByteCount < len(raw) && request.Operation != pageNetworkAnswerOperation ||
		!pageRequestIdReadable(request.Id) || 0 < len(beside) && request.Operation != "view_frame" {
		reply.Code = sidecarworker.CodeInvalid
	} else {
		reply.Id = request.Id
		answer, err := self.answer(request)
		switch {
		case err == nil:
			reply.Ok, reply.View = true, answer
		case errors.Is(err, errPageControllerArgs):
			reply.Code = sidecarworker.CodeInvalid
		case errors.Is(err, errPageView):
			reply.Code = sidecarworker.CodeUnavailable
		case errors.Is(err, errPageControllerAbsent):
			reply.Code = sidecarworker.CodeNotFound
		default:
			// the controller refused; why is not the page's (I-13)
			reply.Code = sidecarworker.CodeRefused
		}
	}
	encoded, err := json.Marshal(reply)
	if err != nil {
		encoded, _ = json.Marshal(&pageViewReply{Id: reply.Id, Code: sidecarworker.CodeFailed})
	}
	return encoded
}

func (self *pageControllers) answer(request *pageControllerRequest) (*pageControllerAnswer, error) {
	scope := self.scopeOf(request)
	identity, ok := self.standing(scope)
	if !ok {
		return nil, errPageView
	}
	switch request.Operation {
	case "view_open", "view_frame_open":
		return self.open(scope, identity, request)
	case pageNetworkAnswerOperation:
		if request.Status == nil || request.Answer == nil {
			return nil, errPageControllerArgs
		}
		if !self.networkAsks.answer(request.Ask, *request.Status, []byte(*request.Answer)) {
			return nil, errPageControllerAbsent
		}
		return &pageControllerAnswer{}, nil
	}
	view := self.view(request.View)
	if view == nil {
		return nil, errPageControllerAbsent
	}
	switch request.Operation {
	case "view_act":
		return self.act(view, self.openers[view.name].actions, request)
	case "view_frame":
		return self.act(view, self.openers[view.name].frame, request)
	case "view_read":
		return &pageControllerAnswer{Snapshot: view.whole()}, nil
	case "view_show":
		if request.Shown == nil {
			return nil, errPageControllerArgs
		}
		if *request.Shown {
			view.calls.lifecycle.Start()
		} else {
			view.calls.lifecycle.Stop()
			view.signal()
		}
		return &pageControllerAnswer{}, nil
	case "view_close":
		if !self.remove(view) {
			return nil, errPageControllerAbsent
		}
		return &pageControllerAnswer{Snapshot: view.end()}, nil
	}
	return nil, errPageControllerArgs
}

func (self *pageControllers) open(scope *pageControllerScope, identity pageRunIdentity, request *pageControllerRequest) (*pageControllerAnswer, error) {
	opener := self.openers[request.Controller]
	if opener == nil || opener.frameOnly != (scope == self.framed) {
		return nil, errPageControllerArgs
	}
	args, err := opener.params.args(request.Args, nil)
	if err != nil {
		return nil, err
	}
	owner, ok := self.ownerOf(scope, identity)
	if !ok {
		return nil, errPageView
	}
	ctx, cancel := context.WithCancel(self.ctx)
	calls := opener.open(ctx, owner, args)
	if calls == nil {
		cancel()
		return nil, errPageControllerArgs
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		cancel()
		calls.lifecycle.Close()
		return nil, err
	}
	view := &pageControllerView{
		id:      hex.EncodeToString(id),
		name:    request.Controller,
		scope:   scope,
		calls:   calls,
		cancel:  cancel,
		changed: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	view.sub = view.calls.listen(view.signal)
	view.calls.lifecycle.Start()
	added := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if scope.owner != owner {
			return false
		}
		self.views[view.id] = view
		return true
	}()
	if !added {
		view.end()
		return nil, errPageView
	}
	snapshot := view.whole()
	go self.follow(view)
	return &pageControllerAnswer{Id: view.id, Snapshot: snapshot}, nil
}

func (self *pageControllers) act(view *pageControllerView, actions pageControllerActions, request *pageControllerRequest) (*pageControllerAnswer, error) {
	params, ok := actions.params(request.Action)
	if !ok || request.Controller != view.name {
		return nil, errPageControllerArgs
	}
	args, err := params.args(request.Args, request.beside)
	if err != nil {
		return nil, err
	}
	value, err := view.calls.act(request.Action, args)
	if err != nil {
		return nil, err
	}
	answer := &pageControllerAnswer{}
	if value != nil {
		answer.Value = &value
	}
	return answer, nil
}

func (self *pageControllers) remove(view *pageControllerView) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.views[view.id] != view {
		return false
	}
	delete(self.views, view.id)
	return true
}

type pageControllerChange struct {
	Id       string `json:"id"`
	From     int64  `json:"from"`
	Snapshot any    `json:"snapshot,omitempty"`
	Ended    bool   `json:"ended,omitempty"`
}

func (self *pageControllers) postChange(change *pageControllerChange) {
	if encoded, err := json.Marshal(change); err == nil {
		self.post(encoded)
	}
}

// Pushes each change of the view until it ends.
func (self *pageControllers) follow(view *pageControllerView) {
	for {
		select {
		case <-view.done:
			return
		case <-view.changed:
		}
		if _, ok := self.standing(view.scope); !ok {
			return
		}
		self.push(view)
	}
}

func (self *pageControllers) push(view *pageControllerView) {
	view.sendLock.Lock()
	defer view.sendLock.Unlock()
	select {
	case <-view.done:
		return
	default:
	}
	snapshot, version := view.calls.since(view.version)
	if version <= view.version {
		return
	}
	self.postChange(&pageControllerChange{Id: view.id, From: view.version, Snapshot: snapshot})
	view.version = version
}
