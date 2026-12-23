//go:build !ios_extension && !sidecar_page

package sdk

// The create network form's network name check, one rule for every app
// (owner 2026-12-08: "Fix now, through the SDK"). Each app used to run its own
// state machine over NetworkNameValidationViewController.NetworkCheck, and the
// copies had drifted apart: the debounce was 500, 250, 300 or 250 ms, a failed
// check was re-run 3 s apart or 2, 4 and 6 s apart, only the mobile apps timed
// a check out, and Android held Continue disabled while it re-ran a failed
// check, up to 45 s.
//
// A checkable name shows checking from the edit on, and is checked online once
// it has been left unedited for the debounce. Only the answer of the latest
// attempt counts: an edit drops the check in flight and any pending re-check.
//
// The check is advisory. Network create checks the name again on the server
// and refuses a taken one with its own error. So a check that errored, or did
// not answer within the timeout, is failed and not unavailable: it is no
// verdict on the name, and it still allows create. A failed check is re-run a
// bounded number of times while the state stays failed, so create stays
// allowed meanwhile and the line can still turn into a real answer.
//
// networkNameCheck is a piece the create form's controller owns:
// NetworkNameValidationViewController today, the sign-in controller later.
// Its methods are safe for concurrent use: edits come from the app's thread,
// timers and answers from their own goroutines, and every change is applied
// under one lock. Listeners hear the changes in order, from one goroutine.

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/connect"
)

// The states of a network name check (NetworkNameCheckSnapshot.State). Keep
// these untyped so gomobile exports them on every app platform.
const (
	// the field is empty, or holds only whitespace
	NetworkNameCheckStateEmpty = "empty"
	// shorter than the form's minimum length: not checked
	NetworkNameCheckStateTooShort = "too_short"
	// waiting out the debounce, or the name's first check is in flight
	NetworkNameCheckStateChecking  = "checking"
	NetworkNameCheckStateAvailable = "available"
	// the check answered that the name is taken, or is not a network name
	NetworkNameCheckStateUnavailable = "unavailable"
	// the check errored or did not answer in time: no verdict on the name, so
	// create is allowed, and the check is re-run a bounded number of times
	NetworkNameCheckStateFailed = "failed"
)

// The network name check as the create form draws it.
type NetworkNameCheckSnapshot struct {
	// the name the state is for: the field's text, its surrounding whitespace
	// trimmed, as network create sends it
	NetworkName string `json:"network_name"`
	// NetworkNameCheckState*
	State string `json:"state"`
	// the name may go to network create: it is available, or its check failed
	// (network create checks the name again on the server)
	AllowsCreate bool `json:"allows_create"`
}

// Hears each change of a network name check, coalesced: the latest snapshot,
// on an sdk goroutine. A listener added later hears only later changes.
type NetworkNameCheckListener interface {
	NetworkNameCheckChanged(snapshot *NetworkNameCheckSnapshot)
}

// Tunables of the network name check (connect/CODESTYLE.md, tunables live in
// settings). Tests change them before the first edit.
type networkNameCheckSettings struct {
	// The least length, in characters of the name with its surrounding
	// whitespace trimmed, that is checked online; a shorter name is too short.
	// 6, every app's form minimum (the api's own is 5).
	minNameLength int
	// How long a checkable name stays unedited before its check starts.
	// 250 ms, as most apps had it. Non-positive checks at once.
	debounceTimeout time.Duration
	// A check with no answer by then failed. 15 s, as the mobile apps had it.
	// Non-positive waits for the answer.
	checkTimeout time.Duration
	// The re-runs of a failed check of the same name, per edit. 3.
	// Non-positive never re-runs one.
	retryCount int
	// From a failed check to its re-run. 3 s. Non-positive re-runs at once.
	retryTimeout time.Duration
	// Runs the action after the timeout on its own goroutine, and returns the
	// function that cancels it: time.AfterFunc, replaced only by tests.
	afterFunc func(timeout time.Duration, action func()) (cancel func())
}

func defaultNetworkNameCheckSettings() *networkNameCheckSettings {
	return &networkNameCheckSettings{
		minNameLength:   6,
		debounceTimeout: 250 * time.Millisecond,
		checkTimeout:    15 * time.Second,
		retryCount:      3,
		retryTimeout:    3 * time.Second,
		afterFunc: func(timeout time.Duration, action func()) func() {
			timer := time.AfterFunc(timeout, action)
			return func() {
				timer.Stop()
			}
		},
	}
}

// One online check of a name. done gets its answer at most once: whether the
// name is available, with ok false when the check failed (an error, or no
// result).
type networkNameCheckFunc func(networkName string, done func(available bool, ok bool))

// The online check through the api (POST /auth/network-check). No api is a
// failed check, re-run like any other.
func apiNetworkNameCheckFunc(api *Api) networkNameCheckFunc {
	return func(networkName string, done func(available bool, ok bool)) {
		if api == nil {
			done(false, false)
			return
		}
		api.NetworkCheck(
			&NetworkCheckArgs{
				NetworkName: networkName,
			},
			connect.NewApiCallback[*NetworkCheckResult](func(result *NetworkCheckResult, err error) {
				if err != nil || result == nil {
					done(false, false)
					return
				}
				done(result.Available, true)
			}),
		)
	}
}

type networkNameCheck struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *networkNameCheckSettings
	check    networkNameCheckFunc

	stateLock sync.Mutex
	// the name the state is for, trimmed
	networkName string
	// re-runs of a failed check since the name was last edited
	retries int
	// Numbers the attempts. Every change starts a new one, so a timer or an
	// answer that belongs to an earlier attempt does nothing.
	attempt uint64
	// cancels the one pending timer: the debounce, the check's timeout or the
	// re-run of a failed check
	cancelTimer func()

	// the snapshot, set with each change inside stateLock; run emits it
	snapshot  *connect.MonitorValue[NetworkNameCheckSnapshot]
	listeners *connect.CallbackList[NetworkNameCheckListener]
}

func newNetworkNameCheck(
	ctx context.Context,
	settings *networkNameCheckSettings,
	check networkNameCheckFunc,
) *networkNameCheck {
	cancelCtx, cancel := context.WithCancel(ctx)
	initial := NetworkNameCheckSnapshot{
		State: NetworkNameCheckStateEmpty,
	}
	self := &networkNameCheck{
		ctx:       cancelCtx,
		cancel:    cancel,
		settings:  settings,
		check:     check,
		snapshot:  connect.NewMonitorValue(initial),
		listeners: connect.NewCallbackList[NetworkNameCheckListener](),
	}
	go connect.HandleError(func() {
		self.run(initial)
	})
	return self
}

// Emits each change after `emitted` to the listeners, in order and coalesced,
// until closed. `emitted` is the initial snapshot: an edit made before this
// goroutine first reads the snapshot is still a change.
func (self *networkNameCheck) run(emitted NetworkNameCheckSnapshot) {
	for {
		snapshot, update := self.snapshot.Get()
		if snapshot != emitted {
			emitted = snapshot
			for _, listener := range self.listeners.Get() {
				listenerSnapshot := snapshot
				connect.HandleError(func() {
					listener.NetworkNameCheckChanged(&listenerSnapshot)
				})
			}
		}
		select {
		case <-self.ctx.Done():
			return
		case <-update:
		}
	}
}

func (self *networkNameCheck) addListener(listener NetworkNameCheckListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *networkNameCheck) getSnapshot() *NetworkNameCheckSnapshot {
	snapshot := self.snapshot.Value()
	return &snapshot
}

// The name in the field changed. An unchanged name (after trimming) keeps its
// state and any check in flight; a changed one drops both and starts over.
func (self *networkNameCheck) setNetworkName(networkName string) {
	networkName = strings.TrimSpace(networkName)

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || networkName == self.networkName {
		return
	}
	self.networkName = networkName
	self.retries = 0
	self.attempt += 1
	self.cancelTimerWithLock()

	switch {
	case networkName == "":
		self.setStateWithLock(NetworkNameCheckStateEmpty)
	case utf8.RuneCountInString(networkName) < self.settings.minNameLength:
		self.setStateWithLock(NetworkNameCheckStateTooShort)
	default:
		self.setStateWithLock(NetworkNameCheckStateChecking)
		debounceAttempt := self.attempt
		self.startTimerWithLock(self.settings.debounceTimeout, func() {
			self.startCheck(debounceAttempt)
		})
	}
}

// The debounce, or the wait before a re-run, of `attempt` ended: runs one
// online check. The state stays as it is (checking after an edit, failed for
// a re-run) until the check answers or times out.
func (self *networkNameCheck) startCheck(attempt uint64) {
	networkName := ""
	checkAttempt := uint64(0)
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || attempt != self.attempt {
			return false
		}
		self.attempt += 1
		checkAttempt = self.attempt
		networkName = self.networkName
		if 0 < self.settings.checkTimeout {
			self.startTimerWithLock(self.settings.checkTimeout, func() {
				self.finish(checkAttempt, false, false)
			})
		}
		return true
	}()
	if !start {
		return
	}
	// the check runs outside the lock: it may answer at once
	self.check(networkName, func(available bool, ok bool) {
		self.finish(checkAttempt, available, ok)
	})
}

// The check of `attempt` answered, or timed out (ok false). A failed check is
// re-run while re-runs are left; an answer for an earlier attempt does nothing.
func (self *networkNameCheck) finish(attempt uint64, available bool, ok bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || attempt != self.attempt {
		return
	}
	// a late answer, or the timeout, of this check does nothing
	self.attempt += 1
	self.cancelTimerWithLock()

	switch {
	case !ok:
		self.setStateWithLock(NetworkNameCheckStateFailed)
	case available:
		self.setStateWithLock(NetworkNameCheckStateAvailable)
	default:
		self.setStateWithLock(NetworkNameCheckStateUnavailable)
	}

	if !ok && self.retries < self.settings.retryCount {
		self.retries += 1
		retryAttempt := self.attempt
		self.startTimerWithLock(self.settings.retryTimeout, func() {
			self.startCheck(retryAttempt)
		})
	}
}

func (self *networkNameCheck) setStateWithLock(state string) {
	self.snapshot.Set(NetworkNameCheckSnapshot{
		NetworkName: self.networkName,
		State:       state,
		AllowsCreate: state == NetworkNameCheckStateAvailable ||
			state == NetworkNameCheckStateFailed,
	})
}

// replaces the pending timer with one that runs the action after the timeout
func (self *networkNameCheck) startTimerWithLock(timeout time.Duration, action func()) {
	self.cancelTimerWithLock()
	self.cancelTimer = self.settings.afterFunc(max(0, timeout), action)
}

func (self *networkNameCheck) cancelTimerWithLock() {
	if self.cancelTimer != nil {
		self.cancelTimer()
		self.cancelTimer = nil
	}
}

// Stops the check: the pending timer is cancelled, and a late answer does
// nothing.
func (self *networkNameCheck) close() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.attempt += 1
		self.cancelTimerWithLock()
	}()
	self.cancel()
}
