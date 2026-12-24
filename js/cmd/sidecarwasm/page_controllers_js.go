//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The sidecar's screens on ur.io (sidecar DESIGN.md §18.10, owner decision of 2026-12-22): the sdk's shared view
// controllers run here, beside the core, and the page only draws their snapshots.
//
//	view_open {controller, args}          opens and starts a controller, answering its id and its whole snapshot
//	view_act {view, controller, action, args}  one action, whose outcome shows in the snapshot
//	view_read {view}                      the whole snapshot, for a page that missed a change
//	view_show {view, shown}               stops the controller while its page is hidden, and starts it again
//	view_close {view}                     ends it, answering what it still shows once its secrets are cleared
//
// Each change is pushed, unasked, through the scope's urnetworkSidecarView as {id, from, snapshot}: what changed since
// version from. The controllers tell of their changes at most once a frame. A view the Worker ended itself, as when
// this browser's enrollment changed, pushes {id, ended} once.
//
//   - The page names a controller and an action of the generated table (page_controllers_table_js.go), with exactly its
//     arguments. Nothing it sends names a network, a member, a device or an approval.
//   - Only a full member device has them. The signed admission is read again before each open, act, read and push, and
//     a view opened for another enrollment ends with every other one.
//   - worker.js takes these from its own frame alone and posts the changes to it alone: they are never relayed.
//   - No action takes a presence proof. WebAuthn stays in the page, with the presence_* operations.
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

// More than a page shows at once: a section's list and detail, the shell's lines and a dialog.
const pageControllerOpenMaxCount = 16

// A page's longest value is a draft, which the loader bounds to less.
const pageControllerRequestMaxByteCount = 2 * 1024 * 1024

var pageControllerOperations = []string{"view_open", "view_act", "view_read", "view_show", "view_close"}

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
)

type pageControllerParam struct {
	name string
	kind pageControllerArgKind
}

type pageControllerParams []pageControllerParam

// Values the params checked, by name.
type pageControllerArgs map[string]any

func (self pageControllerArgs) text(name string) string {
	return self[name].(string)
}

func (self pageControllerArgs) bool(name string) bool {
	return self[name].(bool)
}

func (self pageControllerArgs) integer(name string) int64 {
	return self[name].(int64)
}

func (self pageControllerArgs) number(name string) float64 {
	return self[name].(float64)
}

// Exactly these params, each of its kind.
func (self pageControllerParams) args(raw map[string]json.RawMessage) (pageControllerArgs, error) {
	if len(raw) != len(self) {
		return nil, errPageControllerArgs
	}
	args := pageControllerArgs{}
	for _, param := range self {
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
	params  pageControllerParams
	actions map[string]pageControllerParams
	open    func(owner *sdk.Sidecar, args pageControllerArgs) *pageControllerCalls
}

// An open controller's calls, each typed in the table, nil where its args name nothing to open. act takes only an action
// and args its opener's actions checked.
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
	calls   *pageControllerCalls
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
	self.sub.Close()
	self.calls.lifecycle.Stop()
	snapshot := self.whole()
	self.calls.lifecycle.Close()
	return snapshot
}

type pageControllers struct {
	ctx     context.Context
	cancel  context.CancelFunc
	openers map[string]*pageControllerOpener
	// the enrolled full member now, and false when there is none
	current func() (pageRunIdentity, bool)
	// the Sidecar the controllers of one enrollment open from. It ends with ctx.
	newOwner func(ctx context.Context) *sdk.Sidecar
	post     func(change []byte)

	stateLock sync.Mutex
	// whose the open views are
	identity    pageRunIdentity
	owner       *sdk.Sidecar
	ownerCancel context.CancelFunc
	views       map[string]*pageControllerView
}

func startPageControllers(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.ctx == nil || network.local == nil || network.ephemeral || !network.memberDevice {
		return nil, errPageView
	}
	return newPageControllers(network.ctx, pageControllerOpeners, network.currentMember, func(ctx context.Context) *sdk.Sidecar {
		owner := sdk.NewSidecarOfPage(ctx, network.local)
		if remote := pageHarnessRemoteOf(network); remote != nil {
			owner.SetHarnesses(remote)
		}
		return owner
	}, postPageController), nil
}

func newPageControllers(
	ctx context.Context,
	openers map[string]*pageControllerOpener,
	current func(ctx context.Context) (pageRunIdentity, bool),
	newOwner func(ctx context.Context) *sdk.Sidecar,
	post func(change []byte),
) *pageControllers {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &pageControllers{
		ctx:      cancelCtx,
		cancel:   cancel,
		openers:  openers,
		current:  func() (pageRunIdentity, bool) { return current(cancelCtx) },
		newOwner: newOwner,
		post:     post,
		views:    map[string]*pageControllerView{},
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
	views := func() []*pageControllerView {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		views := []*pageControllerView{}
		for _, view := range self.views {
			views = append(views, view)
		}
		clear(self.views)
		if self.ownerCancel != nil {
			self.ownerCancel()
		}
		self.owner, self.ownerCancel, self.identity = nil, nil, pageRunIdentity{}
		return views
	}()
	for _, view := range views {
		view.end()
		self.postChange(&pageControllerChange{Id: view.id, Ended: true})
	}
}

// Whether the member the open views are of is still this device's. If not, they end.
func (self *pageControllers) admitted() (pageRunIdentity, bool) {
	identity, ok := self.current()
	stale := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.owner != nil && (!ok || identity != self.identity)
	}()
	if stale {
		self.endAll()
	}
	return identity, ok && self.ctx.Err() == nil
}

// The Sidecar of the views of identity, made with the first of them.
func (self *pageControllers) ownerOf(identity pageRunIdentity) (*sdk.Sidecar, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || pageControllerOpenMaxCount <= len(self.views) || self.owner != nil && self.identity != identity {
		return nil, false
	}
	if self.owner == nil {
		ownerCtx, cancel := context.WithCancel(self.ctx)
		self.owner, self.ownerCancel, self.identity = self.newOwner(ownerCtx), cancel, identity
	}
	return self.owner, true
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
}

// What the page gets of a view. A snapshot is what its screen draws.
type pageControllerAnswer struct {
	Id       string `json:"id,omitempty"`
	Snapshot any    `json:"snapshot,omitempty"`
	// what an action answers beside the snapshot, nil where it answers nothing
	Value *any `json:"value,omitempty"`
}

func (self *pageControllers) HandleJson(ctx context.Context, raw []byte) []byte {
	request := &pageControllerRequest{}
	reply := &pageViewReply{}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if pageControllerRequestMaxByteCount < len(raw) || decoder.Decode(request) != nil || decoder.Decode(new(any)) != io.EOF ||
		!pageRequestIdReadable(request.Id) {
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
	identity, ok := self.admitted()
	if !ok {
		return nil, errPageView
	}
	if request.Operation == "view_open" {
		return self.open(identity, request)
	}
	view := self.view(request.View)
	if view == nil {
		return nil, errPageControllerAbsent
	}
	switch request.Operation {
	case "view_act":
		return self.act(view, request)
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

func (self *pageControllers) open(identity pageRunIdentity, request *pageControllerRequest) (*pageControllerAnswer, error) {
	opener := self.openers[request.Controller]
	if opener == nil {
		return nil, errPageControllerArgs
	}
	args, err := opener.params.args(request.Args)
	if err != nil {
		return nil, err
	}
	owner, ok := self.ownerOf(identity)
	if !ok {
		return nil, errPageView
	}
	calls := opener.open(owner, args)
	if calls == nil {
		return nil, errPageControllerArgs
	}
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		calls.lifecycle.Close()
		return nil, err
	}
	view := &pageControllerView{
		id:      hex.EncodeToString(id),
		name:    request.Controller,
		calls:   calls,
		changed: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	view.sub = view.calls.listen(view.signal)
	view.calls.lifecycle.Start()
	added := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.owner != owner {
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

func (self *pageControllers) act(view *pageControllerView, request *pageControllerRequest) (*pageControllerAnswer, error) {
	params, ok := self.openers[view.name].actions[request.Action]
	if !ok || request.Controller != view.name {
		return nil, errPageControllerArgs
	}
	args, err := params.args(request.Args)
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
		if _, ok := self.admitted(); !ok {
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
