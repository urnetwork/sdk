//go:build !ios_extension

package sdk

// sidecar_view_base.go -- what every sidecar view controller stands on: one
// goroutine of its own, the state its snapshot is made of, and one coalesced
// listener. The shape is advanced_settings_view_controller.go's. Beside it are
// the state of a read (sidecar_view_read.go), the windowed list
// (sidecar_view_list.go) and streamed text (sidecar_view_text.go).
//
// A controller embeds *sidecarView of its state, which gives it Start, Stop
// and Close. Everything of the controller runs on the view's goroutine, in the
// order it was queued (do), so its own fields need no lock. Three things run
// elsewhere: a read (sidecarViewAsk), a write (sidecarViewSend), and an app's
// GetSnapshot, which reads the state.
//
// The state is a value that is never written once it is set: change copies it,
// and what a slice, a map or a pointer in it leads to is replaced, never
// changed in place. So a snapshot is made with no lock held, and the state an
// app already has can be compared with the one it asks for (since), which is
// how a long list or text crosses a binding as what changed alone.
//
// A controller opens from its *Sidecar, not from a device's manager: a desktop
// and the web have a Sidecar and no Device while disconnected.
//
// Go compiles a generic type once for each layout of its type arguments, and all
// pointers have one. So the machinery here is generic over pointers (the
// sidecarShared types, whose S and R are a *state and a *row), and one copy of it
// serves every controller, which counts in ur.io's page Worker. A controller
// writes the names without Shared, over the types themselves.
//
// Nothing here imports the sidecar core, so the js builds have it as well.

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/urnetwork/connect"
)

// The tunables of a view.
type sidecarViewSettings struct {
	// The least time between two calls of the listeners. The first change after
	// a quiet time is told at once, and those that come within this time of a
	// call are told together at its end. 16ms is one frame at 60 a second, the
	// most an app can draw. Non-positive: no wait.
	PublishInterval time.Duration
	// How many versions given to apps are remembered, to tell what changed since
	// one. An app follows with one and moves on from it at each read, so more
	// is for a second window or a widget on the same controller. A version that
	// is not remembered costs that reader a whole window, once. Each holds the
	// rows its window had. Non-positive: none, so every read is whole.
	HeldVersionCount int
}

func defaultSidecarViewSettings() *sidecarViewSettings {
	return &sidecarViewSettings{
		PublishInterval:  16 * time.Millisecond,
		HeldVersionCount: 3,
	}
}

// Whose data a view shows: the member signed in when it opened, still signed in
// and enrolled. Asked before and after every read, before every write and at
// every snapshot, on any goroutine, so it answers from memory at once.
type sidecarViewMember interface {
	current() bool
}

// The keychain that a view's reads and writes need, which the idle time can
// close (sidecar_use.go). Its owner's ctx names it, and none where there is
// none to open. Both calls wait, so neither is for the view's goroutine.
type sidecarViewUser interface {
	// Before what the person asked for: opens the keychain again, and for what
	// sends waits for the client too. The call after it says what is wrong.
	use(ctx context.Context, sends bool)
	// Before what the view reads by itself: waits until the person used it.
	awaitUse(ctx context.Context)
}

type sidecarViewUserKey struct{}

// The keychain that ctx names, nil for none.
func sidecarViewUserOf(ctx context.Context) sidecarViewUser {
	user, _ := ctx.Value(sidecarViewUserKey{}).(sidecarViewUser)
	return user
}

// What a write answers when the member is no longer the one the view opened
// for: nothing was written.
var errSidecarViewLeft = errors.New("the signed in member changed")

// What a controller does as it is shown and hidden, over its state's type.
type sidecarViewHooks[S any] = sidecarSharedViewHooks[*S]

// Each may be nil.
type sidecarSharedViewHooks[S any] struct {
	// Whose data the view shows; nil for a view that shows no member's. Once it
	// is not current the view has left: its state is the one it opened with,
	// for good, and it reads and writes nothing more. The app opens another.
	member sidecarViewMember
	// Set in the state of a view that left what its screen shows then, such as
	// a read that is not allowed. Called with the state's lock held.
	left func(state S)
	// Subscribe to the sources (keep) and read them. On the goroutine, at each
	// Start.
	start func()
	// Undo what start did beyond its subscriptions and asks, which end by
	// themselves. On the goroutine, at Stop, and at Close while shown.
	stop func()
	// Clear what must not outlive the screen, such as a secret: the bytes in
	// place, and the fields. Called with the state's lock held, so it only
	// clears: inside Stop and Close, before they return, and again after the
	// actions made before them have run.
	forget func(state S)
	// Keep on the device what must outlive the app, of the state as an action left it.
	// On the goroutine after each action, until the view has left.
	acted func(state S)
}

// A state given to an app, by its version.
type sidecarSharedViewHeld[S any] struct {
	version int64
	state   S
}

// The common part of a sidecar view controller, over its state's type.
type sidecarView[S any] = sidecarSharedView[*S]

// Start, Stop, Close, listen, do, change, current and since are safe for
// concurrent use. The rest is for the view's goroutine.
type sidecarSharedView[S any] struct {
	// the owner's lifetime, a Sidecar's: a write outlives the screen
	ownerCtx context.Context
	// ends at Close
	ctx    context.Context
	cancel context.CancelFunc

	settings *sidecarViewSettings
	hooks    sidecarSharedViewHooks[S]
	user     sidecarViewUser

	listeners *connect.CallbackList[func()]

	workLock    sync.Mutex
	workMonitor *connect.Monitor
	actions     []func()
	started     bool
	closed      bool
	// ends the wait for the owner's end
	stopOwner func() bool

	stateLock    sync.Mutex
	stateMonitor *connect.Monitor
	// 1 at first: 0 is an app that holds nothing
	version int64
	state   S
	held    []sidecarSharedViewHeld[S]
	// the state the view opened with, and whether it is back at it for good
	opening S
	left    bool

	// the goroutine's own
	subs []Sub
	asks map[*sidecarViewAsks]bool
	// it was stopped, and has not started since
	stopped bool
	// what is asked now: by a view that starts, which the person opened, and by
	// news, which nobody asked for
	starting bool
	quiet    bool
}

// A view that runs until it closes or its owner's ctx ends.
func newSidecarView[S any](ownerCtx context.Context, settings *sidecarViewSettings, state S, hooks sidecarViewHooks[S]) *sidecarView[S] {
	return newSidecarSharedView(ownerCtx, settings, &state, hooks)
}

func newSidecarSharedView[S any](ownerCtx context.Context, settings *sidecarViewSettings, state S, hooks sidecarSharedViewHooks[S]) *sidecarSharedView[S] {
	ctx, cancel := context.WithCancel(ownerCtx)
	self := &sidecarSharedView[S]{
		ownerCtx:     ownerCtx,
		ctx:          ctx,
		cancel:       cancel,
		settings:     settings,
		hooks:        hooks,
		user:         sidecarViewUserOf(ownerCtx),
		listeners:    connect.NewCallbackList[func()](),
		workMonitor:  connect.NewMonitor(),
		stateMonitor: connect.NewMonitor(),
		version:      1,
		state:        state,
		opening:      state,
		asks:         map[*sidecarViewAsks]bool{},
	}
	go connect.HandleError(self.run)
	go connect.HandleError(self.runPublish)
	func() {
		self.workLock.Lock()
		defer self.workLock.Unlock()
		self.stopOwner = context.AfterFunc(ownerCtx, self.Close)
	}()
	return self
}

// Follows the sources, from now until Stop or Close. Called again it does
// nothing.
func (self *sidecarSharedView[S]) Start() {
	func() {
		self.workLock.Lock()
		defer self.workLock.Unlock()
		if self.closed || self.started {
			return
		}
		self.started = true
		self.actions = append(self.actions, func() {
			self.stopped = false
			if self.hooks.start != nil {
				self.starting = true
				defer func() { self.starting = false }()
				self.hooks.start()
			}
		})
	}()
	self.workMonitor.NotifyAll()
}

// Stops following, as when the screen is hidden: the subscriptions end and an
// answer still out is dropped. The snapshot stays, less what forget clears.
func (self *sidecarSharedView[S]) Stop() {
	stopped := func() bool {
		self.workLock.Lock()
		defer self.workLock.Unlock()
		if !self.started {
			return false
		}
		self.started = false
		self.actions = append(self.actions, self.stopFollowing)
		return true
	}()
	if stopped {
		self.forgetState()
		self.workMonitor.NotifyAll()
	}
}

// Ends the controller without waiting for its goroutines, so it can be called
// from anywhere, a listener included. The actions made before it still run, and
// their writes finish; reads are canceled. No listener is called after it, save
// one whose call was already being made.
func (self *sidecarSharedView[S]) Close() {
	closed, stopOwner := func() (bool, func() bool) {
		self.workLock.Lock()
		defer self.workLock.Unlock()
		if self.closed {
			return false, nil
		}
		self.closed = true
		self.started = false
		self.actions = append(self.actions, self.stopFollowing)
		return true, self.stopOwner
	}()
	if !closed {
		return
	}
	self.cancel()
	stopOwner()
	self.forgetState()
	self.workMonitor.NotifyAll()
}

// Adds the listener of a controller's AddListener, by its one method.
func (self *sidecarSharedView[S]) listen(changed func()) Sub {
	callbackId := self.listeners.Add(changed)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Queues an action, or what a source said, for the goroutine. After Close it
// does nothing.
func (self *sidecarSharedView[S]) do(action func()) {
	queued := func() bool {
		self.workLock.Lock()
		defer self.workLock.Unlock()
		if self.closed {
			return false
		}
		self.actions = append(self.actions, action)
		return true
	}()
	if queued {
		self.workMonitor.NotifyAll()
	}
}

// The goroutine: the actions in the order made. It ends once the view closed
// and the actions made before that have run.
func (self *sidecarSharedView[S]) run() {
	for {
		notify := self.workMonitor.NotifyChannel()
		actions, closed := func() ([]func(), bool) {
			self.workLock.Lock()
			defer self.workLock.Unlock()
			actions := self.actions
			self.actions = nil
			return actions, self.closed
		}()
		for _, action := range actions {
			connect.HandleError(action)
			self.actionDone()
		}
		if 0 < len(actions) {
			continue
		}
		if closed {
			return
		}
		// Close notifies, and the owner's end closes
		<-notify
	}
}

func (self *sidecarSharedView[S]) actionDone() {
	if self.hooks.acted == nil {
		return
	}
	state, left := func() (S, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.state, self.left
	}()
	if !left {
		connect.HandleError(func() { self.hooks.acted(state) })
	}
}

// The goroutine's part of Stop, and the last action of a closed view.
func (self *sidecarSharedView[S]) stopFollowing() {
	self.stopped = true
	subs := self.subs
	self.subs = nil
	for _, sub := range subs {
		sub.Close()
	}
	for asks := range self.asks {
		asks.drop()
	}
	clear(self.asks)
	if self.hooks.stop != nil {
		connect.HandleError(self.hooks.stop)
	}
	// an action made before the stop may have set again what it cleared
	self.forgetState()
}

// Clears what forget clears, and the states remembered for the apps with it.
func (self *sidecarSharedView[S]) forgetState() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.held = nil
	if self.hooks.forget != nil {
		self.changeWithLock(self.hooks.forget)
	}
}

// Clears what forget clears, in a change that hides what is held: no app sees the
// reason with what it hides. forgetState lets go of the states remembered.
func (self *sidecarSharedView[S]) forgetIn(state S) {
	if self.hooks.forget != nil {
		self.hooks.forget(state)
	}
}

// Keeps a subscription until Stop or Close.
func (self *sidecarSharedView[S]) keep(sub Sub) {
	self.subs = append(self.subs, sub)
}

// Changes the state: change is given a copy to set fields of, with the lock
// held, so it computes nothing long and calls nothing outside. The listeners
// hear of it when the copy differs from the state before.
func (self *sidecarSharedView[S]) change(change func(state S)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.changeWithLock(change)
}

func (self *sidecarSharedView[S]) changeWithLock(change func(state S)) {
	if self.left {
		return
	}
	next := sidecarCopyOf(self.state)
	change(next)
	if sidecarViewEqual(next, self.state) {
		return
	}
	self.state = next
	self.version += 1
	self.stateMonitor.NotifyAll()
}

// Whether the member the view opened for is current. When not, the view leaves:
// what it holds is cleared, and nothing sets its state again.
func (self *sidecarSharedView[S]) checkMember() bool {
	if self.hooks.member == nil || self.hooks.member.current() {
		return true
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.left {
		return false
	}
	self.left = true
	self.held = nil
	if self.hooks.forget != nil {
		self.hooks.forget(sidecarCopyOf(self.state))
	}
	next := sidecarCopyOf(self.opening)
	if self.hooks.left != nil {
		self.hooks.left(next)
	}
	self.state = next
	self.version += 1
	self.stateMonitor.NotifyAll()
	return false
}

// A copy of what pointer leads to: its fields, not what is behind them.
func sidecarCopyOf[P any](pointer P) P {
	value := reflect.ValueOf(pointer).Elem()
	copied := reflect.New(value.Type())
	copied.Elem().Set(value)
	return copied.Interface().(P)
}

// Whether what two pointers lead to is equal, two states or two rows, as
// reflect.DeepEqual says. That remembers every pair of pointers it meets, also
// when both are the same one, which for a window of rows was most of what a
// change cost. So the fields are compared here, and it is asked only about what
// does not lead to the same place.
func sidecarViewEqual[P any](a P, b P) bool {
	return sidecarViewFieldEqual(reflect.ValueOf(a).Elem(), reflect.ValueOf(b).Elem())
}

// The two are fields or elements of what a pointer leads to.
func sidecarViewFieldEqual(a reflect.Value, b reflect.Value) bool {
	switch kind := a.Kind(); {
	case kind == reflect.Struct:
		for i := range a.NumField() {
			if !sidecarViewFieldEqual(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case kind == reflect.Pointer || kind == reflect.Map:
		if a.UnsafePointer() == b.UnsafePointer() {
			return true
		}
	case kind == reflect.Slice:
		if a.Len() != b.Len() || a.IsNil() != b.IsNil() {
			return false
		}
		if a.UnsafePointer() == b.UnsafePointer() {
			return true
		}
		if a.Type().Elem().Kind() == reflect.Pointer {
			for i := range a.Len() {
				if !sidecarViewFieldEqual(a.Index(i), b.Index(i)) {
					return false
				}
			}
			return true
		}
	case kind == reflect.String || kind <= reflect.Complex128:
		return a.Equal(b)
	}
	return reflect.DeepEqual(sidecarViewFieldValue(a), sidecarViewFieldValue(b))
}

// What value holds. By its address, since reflect gives out no field that is not
// exported.
func sidecarViewFieldValue(value reflect.Value) any {
	return reflect.NewAt(value.Type(), unsafe.Pointer(value.UnsafeAddr())).Elem().Interface()
}

// The state now, only to be read.
func (self *sidecarSharedView[S]) current() S {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.state
}

// The state now and its version, for a snapshot, and the state the app has at
// version, nil when that is not remembered. The state now is remembered until
// the app asks from a later one.
func (self *sidecarSharedView[S]) since(version int64) (now S, nowVersion int64, held S) {
	self.checkMember()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	kept := self.held[:0]
	for _, given := range self.held {
		if given.version == version {
			held = given.state
		}
		if version <= given.version {
			kept = append(kept, given)
		}
	}
	clear(self.held[len(kept):])
	self.held = kept
	remembered := 0 < len(self.held) && self.held[len(self.held)-1].version == self.version
	if !remembered && 0 < self.settings.HeldVersionCount {
		if self.settings.HeldVersionCount <= len(self.held) {
			self.held = slices.Delete(self.held, 0, len(self.held)-self.settings.HeldVersionCount+1)
		}
		self.held = append(self.held, sidecarSharedViewHeld[S]{version: self.version, state: self.state})
	}
	return self.state, self.version, held
}

// Tells the listeners of each change, coalesced, never with a lock held.
func (self *sidecarSharedView[S]) runPublish() {
	toldVersion := int64(1)
	for {
		notify, version := func() (chan struct{}, int64) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.stateMonitor.NotifyChannel(), self.version
		}()
		if version == toldVersion {
			select {
			case <-self.ctx.Done():
				return
			case <-notify:
			}
			continue
		}
		toldVersion = version
		for _, changed := range self.listeners.Get() {
			if self.ctx.Err() != nil {
				return
			}
			connect.HandleError(changed)
		}
		if 0 < self.settings.PublishInterval {
			select {
			case <-self.ctx.Done():
				return
			case <-time.After(self.settings.PublishInterval):
			}
		}
	}
}

// The reads of one kind, of which the last one made counts. The zero value is
// ready. For the view's goroutine alone.
type sidecarViewAsks struct {
	generation uint64
	cancel     context.CancelFunc
}

// Cancels the read that is out, and drops its answer.
func (self *sidecarViewAsks) drop() {
	self.generation += 1
	if self.cancel != nil {
		self.cancel()
		self.cancel = nil
	}
}

// Whether a read is out.
func (self *sidecarViewAsks) asking() bool {
	return self.cancel != nil
}

// Runs ask, whose reads are the view's own when quiet, and the person's
// otherwise (sidecarViewUser).
func (self *sidecarSharedView[S]) asking(quiet bool, ask func()) {
	last := self.quiet
	self.quiet = quiet && !self.starting
	defer func() { self.quiet = last }()
	ask()
}

// Reads a source off the view's goroutine, then runs done with the answer on
// it. A later ask of asks, a Stop or a Close cancels the read's ctx and drops
// its answer: done is not run for it, nor for one that was read before or after
// the member changed. A read must end when its ctx does. While the view is
// stopped, as when a write ends then, nothing is read: start asks for all that
// the screen shows. While the device still starts, a read that fails is made again
// and done is not run for it (sidecar_view_starting.go). Called on the view's
// goroutine.
func sidecarViewAsk[S any, T any](
	view *sidecarSharedView[S],
	asks *sidecarViewAsks,
	read func(ctx context.Context) (T, error),
	done func(answer T, err error),
) {
	sidecarViewAskFor(view, asks, sidecarViewAskHeld, read, done)
}

// sidecarViewAsk, for what a screen shows as long as it is open: where the device's start
// is held up, done is run with the failure, and once more when the read, made again by
// itself, has answered.
func sidecarViewAskShown[S any, T any](
	view *sidecarSharedView[S],
	asks *sidecarViewAsks,
	read func(ctx context.Context) (T, error),
	done func(answer T, err error),
) {
	sidecarViewAskFor(view, asks, sidecarViewAskAgain, read, done)
}

// sidecarViewAsk, for what the person asked to see at that moment alone, as a password, or
// may be asked to confirm: it is read once, however far the device is.
func sidecarViewAskOnce[S any, T any](
	view *sidecarSharedView[S],
	asks *sidecarViewAsks,
	read func(ctx context.Context) (T, error),
	done func(answer T, err error),
) {
	sidecarViewAskFor(view, asks, sidecarViewAskSingle, read, done)
}

// What becomes of a read that failed since the device still starts.
type sidecarViewAskKind int

const (
	sidecarViewAskHeld sidecarViewAskKind = iota
	sidecarViewAskAgain
	sidecarViewAskSingle
)

func sidecarViewAskFor[S any, T any](
	view *sidecarSharedView[S],
	asks *sidecarViewAsks,
	kind sidecarViewAskKind,
	read func(ctx context.Context) (T, error),
	done func(answer T, err error),
) {
	var answer T
	view.askSource(asks, kind, func(ctx context.Context) (err error) {
		answer, err = read(ctx)
		return
	}, func(err error) { done(answer, err) })
}

// sidecarViewAskFor without the answer's type, once for all of them: Go compiles a generic
// function again for each type. done is run after read, or without it.
func (self *sidecarSharedView[S]) askSource(asks *sidecarViewAsks, kind sidecarViewAskKind, read func(ctx context.Context) error, done func(err error)) {
	asks.drop()
	if self.stopped || !self.checkMember() {
		return
	}
	generation := asks.generation
	ctx, cancel := context.WithCancel(self.ctx)
	asks.cancel = cancel
	self.asks[asks] = true
	quiet := self.quiet
	go func() {
		defer cancel()
		var err error
		var start *sidecarViewStart
		for again := true; again; again = kind != sidecarViewAskSingle && start.again(ctx) {
			start = newSidecarViewStart(ctx)
			err = sidecarViewRun(start.in(ctx), func(ctx context.Context) error {
				switch {
				case self.user == nil:
				case quiet:
					self.user.awaitUse(ctx)
					if ctx.Err() != nil {
						// the person asked meanwhile, or closed the page
						return ctx.Err()
					}
					ctx = sidecarQuiet(ctx)
				default:
					self.user.use(ctx, false)
				}
				return read(ctx)
			})
			// what the person asked for opened the keychain once
			quiet = true
		}
		self.do(func() {
			if generation != asks.generation {
				// a later ask replaced it, or the view stopped
				if !asks.asking() {
					delete(self.asks, asks)
				}
				return
			}
			asks.cancel = nil
			delete(self.asks, asks)
			if self.checkMember() {
				done(err)
			}
			if kind == sidecarViewAskAgain && start.waits() && generation == asks.generation {
				go self.askStarted(asks, generation, start, read, done)
			}
		})
	}()
}

// Makes a read again that failed since the device's start didn't get on: once that may
// have ended, quietly, and unless another was asked for or the view stopped meanwhile.
func (self *sidecarSharedView[S]) askStarted(
	asks *sidecarViewAsks,
	generation uint64,
	start *sidecarViewStart,
	read func(ctx context.Context) error,
	done func(err error),
) {
	if !start.wait(self.ctx, sidecarViewStartWaitsInterval) {
		return
	}
	self.do(func() {
		if generation == asks.generation {
			self.asking(true, func() {
				self.askSource(asks, sidecarViewAskAgain, read, done)
			})
		}
	})
}

// In the ctx of an owner that can tell more of a failure than the call that met
// it, the func that tells it: a func(err error) error, whose answer wraps err. It
// waits for no network and for no lock that a read holds, since a screen waits for
// it.
type sidecarViewFailureKey struct{}

// The answer of call, with a panic as its error, so what waits for it hears.
// Every read and write of a controller runs through here, so what the owner's ctx
// tells of a failure reaches each of them (sidecarViewFailureKey).
func sidecarViewCall[T any](ctx context.Context, call func(ctx context.Context) (T, error)) (answer T, err error) {
	err = sidecarViewRun(ctx, func(ctx context.Context) (err error) {
		answer, err = call(ctx)
		return
	})
	return
}

func sidecarViewRun(ctx context.Context, call func(ctx context.Context) error) (err error) {
	connect.HandleError(func() {
		err = call(ctx)
	}, func(panicErr error) {
		err = panicErr
	})
	if err != nil {
		err = sidecarViewFailureOf(ctx, err)
	}
	return
}

// failure as what ctx has for it tells it, and as it was after a panic there.
func sidecarViewFailureOf(ctx context.Context, failure error) (err error) {
	err = failure
	if tell, ok := ctx.Value(sidecarViewFailureKey{}).(func(err error) error); ok {
		connect.HandleError(func() {
			err = tell(failure)
		})
	}
	sidecarViewStartOf(ctx).note(err)
	return
}

// Waits inside a read or a write, as a debounce at its top does; ctx's error
// when that ends first.
func sidecarViewWait(ctx context.Context, wait time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return nil
	}
}

// The writes of one kind: one at a time, in the order made, none left out. The
// zero value is ready. Safe for concurrent use.
type sidecarViewSends struct {
	stateLock sync.Mutex
	sends     []func()
	running   bool
}

func (self *sidecarViewSends) add(send func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.sends = append(self.sends, send)
	if !self.running {
		self.running = true
		go self.run()
	}
}

// Sends what is queued, and ends when nothing is.
func (self *sidecarViewSends) run() {
	for {
		send := func() func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if len(self.sends) == 0 {
				self.running = false
				return nil
			}
			send := self.sends[0]
			self.sends = slices.Delete(self.sends, 0, 1)
			return send
		}()
		if send == nil {
			return
		}
		send()
	}
}

// The context key of the lifetime of the view that a send was made in.
type sidecarViewOpenKey struct{}

// ctx, ended also by the close of the view whose send it is: for what the person
// does on the view's screen while the send is under way, and nothing else of it.
func sidecarViewOpenCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	openCtx, cancel := context.WithCancel(ctx)
	view, ok := ctx.Value(sidecarViewOpenKey{}).(context.Context)
	if !ok {
		return openCtx, cancel
	}
	stop := context.AfterFunc(view, cancel)
	// AfterFunc ends openCtx on a goroutine of its own, later than a caller that asks at once whether the view closed
	if view.Err() != nil {
		cancel()
	}
	return openCtx, func() {
		stop()
		cancel()
	}
}

// Writes to a source off the view's goroutine, after the writes of sends made
// before it, then runs done with the answer on the goroutine. The person asked
// for it, so Stop and Close do not cancel it: ctx ends with the owner alone,
// and done is not run once the view closed. It is run while the view is stopped,
// when it keeps nothing that stop let go of (view.stopped). Once the member
// changed nothing is written, and done has errSidecarViewLeft; the answer of a
// write already made still reaches it.
func sidecarViewSend[S any, T any](
	view *sidecarSharedView[S],
	sends *sidecarViewSends,
	write func(ctx context.Context) (T, error),
	done func(answer T, err error),
) {
	var answer T
	view.sendSource(sends, func(ctx context.Context) (err error) {
		answer, err = write(ctx)
		return
	}, func(err error) { done(answer, err) })
}

// sidecarViewSend without the answer's type, as askSource.
func (self *sidecarSharedView[S]) sendSource(sends *sidecarViewSends, write func(ctx context.Context) error, done func(err error)) {
	sends.add(func() {
		sendCtx := context.WithValue(self.ownerCtx, sidecarViewOpenKey{}, self.ctx)
		err := sidecarViewRun(sendCtx, func(ctx context.Context) error {
			if self.user != nil && self.checkMember() {
				self.user.use(ctx, true)
			}
			if !self.checkMember() {
				return errSidecarViewLeft
			}
			return write(ctx)
		})
		self.do(func() { done(err) })
	})
}
