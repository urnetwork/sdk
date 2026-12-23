//go:build !ios_extension && !sidecar_page

package sdk

// The sign-up form's optional referral code field, one rule for every app
// (owner 2026-12-08: "Fix now, through the SDK"). Each app kept its own copy of
// the field's rule, and Windows had drifted: it sent the code with network
// create only once its check had passed, so a code pasted and submitted within
// the debounce, or one whose check failed, created a network with no referrer.
// The others sent any typed code the check had not refused.
//
// A typed code is trimmed and upper-cased as the server reads it
// (NormalizeReferralCode), and checked online once it has been left unedited
// for the check delay. Only the answer of the latest edit counts: an edit drops
// the pending check, and an answer for an older edit does nothing.
//
// The check is advisory. Network create checks the code again on the server
// and ignores a bad one, so the code goes with create unless the check said it
// is invalid or capped: a code still unchecked, or whose check failed, goes
// along, and a typed code is never dropped without a word.
//
// ReferralCodeEntry is opened by each create form (the full and the instant
// create screens), with the api that has no session yet. Its methods are safe
// for concurrent use: edits come from the app's thread, timers and answers
// from their own goroutines, and every change is applied under one lock.
// Listeners hear the changes in order, coalesced, from one goroutine.

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// The verdicts of the referral code field (ReferralCodeEntrySnapshot.Verdict).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// the field is empty, or the code waits out the check delay
	ReferralCodeVerdictUnchecked = "unchecked"
	// the code's check is out
	ReferralCodeVerdictChecking = "checking"
	ReferralCodeVerdictValid    = "valid"
	// no network has the code
	ReferralCodeVerdictInvalid = "invalid"
	// the code is valid but has reached its referral cap
	ReferralCodeVerdictCapped = "capped"
	// the check did not answer (no api, a transport error, a refused call): no
	// verdict, so the code still goes with network create
	ReferralCodeVerdictCheckFailed = "check_failed"
)

// The referral code field as the create form draws it.
type ReferralCodeEntrySnapshot struct {
	// the code as the server reads it (NormalizeReferralCode); "" for an empty
	// field
	Code string `json:"code"`
	// ReferralCodeVerdict*, for Code
	Verdict string `json:"verdict"`
	// the code network create carries: Code, unless the check said it is
	// invalid or capped; "" for none
	CreateCode string `json:"create_code"`
}

// Hears each change of the referral code field, coalesced: the latest
// snapshot, on an sdk goroutine. A listener added later hears only later
// changes; read GetSnapshot after adding it.
type ReferralCodeEntryListener interface {
	ReferralCodeEntryChanged(snapshot *ReferralCodeEntrySnapshot)
}

// Tunables of the referral code field (connect/CODESTYLE.md, tunables live in
// settings). Tests change them before the first edit.
type referralCodeEntrySettings struct {
	// How long a typed code stays unedited before its check starts. 400 ms, as
	// every app had it. Non-positive checks at once.
	checkDelay time.Duration
	// Runs the action after the timeout on its own goroutine, and returns the
	// function that cancels it: time.AfterFunc, replaced only by tests.
	afterFunc func(timeout time.Duration, action func()) (cancel func())
}

func defaultReferralCodeEntrySettings() *referralCodeEntrySettings {
	return &referralCodeEntrySettings{
		checkDelay: 400 * time.Millisecond,
		afterFunc: func(timeout time.Duration, action func()) func() {
			timer := time.AfterFunc(timeout, action)
			return func() {
				timer.Stop()
			}
		},
	}
}

// One online check of a code. done gets its answer at most once: ok is false
// when the check did not answer.
type referralCodeCheckFunc func(code string, done func(valid bool, capped bool, ok bool))

// The online check through the api (POST /referral-code/validate). No api is a
// failed check.
func apiReferralCodeCheckFunc(api *Api) referralCodeCheckFunc {
	return func(code string, done func(valid bool, capped bool, ok bool)) {
		if api == nil {
			done(false, false, false)
			return
		}
		api.ValidateReferralCode(
			&ValidateReferralCodeArgs{
				ReferralCode: code,
			},
			ValidateReferralCodeCallback(connect.NewApiCallback[*ValidateReferralCodeResult](
				func(result *ValidateReferralCodeResult, err error) {
					if err != nil || result == nil || result.Error != nil {
						done(false, false, false)
						return
					}
					done(result.IsValid, result.IsCapped, true)
				},
			)),
		)
	}
}

// The verdict of a check's answer.
func referralCodeVerdictOf(valid bool, capped bool, ok bool) string {
	switch {
	case !ok:
		return ReferralCodeVerdictCheckFailed
	case capped:
		return ReferralCodeVerdictCapped
	case valid:
		return ReferralCodeVerdictValid
	default:
		return ReferralCodeVerdictInvalid
	}
}

// The code network create carries for a normalized code and its verdict: ""
// for none.
func referralCodeForCreate(code string, verdict string) string {
	switch verdict {
	case ReferralCodeVerdictInvalid, ReferralCodeVerdictCapped:
		return ""
	default:
		return code
	}
}

type ReferralCodeEntry struct {
	ctx      context.Context
	cancel   context.CancelFunc
	settings *referralCodeEntrySettings
	check    referralCodeCheckFunc

	stateLock sync.Mutex
	// the code the verdict is for, normalized
	code    string
	verdict string
	// Numbers the attempts. Every edit starts a new one, so a timer or an
	// answer that belongs to an earlier attempt does nothing.
	attempt uint64
	// cancels the pending check delay
	cancelTimer func()

	// the snapshot, set with each change inside stateLock; run emits it
	snapshot  *connect.MonitorValue[ReferralCodeEntrySnapshot]
	listeners *connect.CallbackList[ReferralCodeEntryListener]
}

// Opens the referral code field of a create form, checking codes through the
// api; the caller owns Close.
func NewReferralCodeEntry(api *Api) *ReferralCodeEntry {
	return newReferralCodeEntry(
		context.Background(),
		defaultReferralCodeEntrySettings(),
		apiReferralCodeCheckFunc(api),
	)
}

func newReferralCodeEntry(
	ctx context.Context,
	settings *referralCodeEntrySettings,
	check referralCodeCheckFunc,
) *ReferralCodeEntry {
	cancelCtx, cancel := context.WithCancel(ctx)
	initial := ReferralCodeEntrySnapshot{
		Verdict: ReferralCodeVerdictUnchecked,
	}
	self := &ReferralCodeEntry{
		ctx:       cancelCtx,
		cancel:    cancel,
		settings:  settings,
		check:     check,
		verdict:   ReferralCodeVerdictUnchecked,
		snapshot:  connect.NewMonitorValue(initial),
		listeners: connect.NewCallbackList[ReferralCodeEntryListener](),
	}
	go connect.HandleError(func() {
		self.run(initial)
	})
	return self
}

// Emits each change after `emitted` to the listeners, in order and coalesced,
// until closed.
func (self *ReferralCodeEntry) run(emitted ReferralCodeEntrySnapshot) {
	for {
		snapshot, update := self.snapshot.Get()
		if snapshot != emitted {
			emitted = snapshot
			for _, listener := range self.listeners.Get() {
				listenerSnapshot := snapshot
				connect.HandleError(func() {
					listener.ReferralCodeEntryChanged(&listenerSnapshot)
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

func (self *ReferralCodeEntry) AddListener(listener ReferralCodeEntryListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// The field as the form draws it now.
func (self *ReferralCodeEntry) GetSnapshot() *ReferralCodeEntrySnapshot {
	snapshot := self.snapshot.Value()
	return &snapshot
}

// The text of the field changed, or the form set it (a code from a link, or ""
// for a fresh form). Call it on every edit. An unchanged code (once
// normalized) keeps its verdict and any check out; a changed one drops both,
// and is checked after the check delay unless it is empty.
func (self *ReferralCodeEntry) SetCode(code string) {
	code = NormalizeReferralCode(code)

	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.ctx.Err() != nil || code == self.code {
		return
	}
	self.code = code
	self.attempt += 1
	self.cancelTimerWithLock()
	self.setVerdictWithLock(ReferralCodeVerdictUnchecked)
	if code == "" {
		return
	}
	delayAttempt := self.attempt
	self.cancelTimer = self.settings.afterFunc(max(0, self.settings.checkDelay), func() {
		self.startCheck(delayAttempt)
	})
}

// Checks the code now, without waiting out the check delay: Done on the
// keyboard, or a code a link filled in. A check that failed is asked again.
// Does nothing for an empty field, or while the code's check is out.
func (self *ReferralCodeEntry) CheckNow() {
	attempt := func() uint64 {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.code == "" || self.verdict == ReferralCodeVerdictChecking {
			return 0
		}
		self.cancelTimerWithLock()
		return self.attempt
	}()
	if attempt != 0 {
		self.startCheck(attempt)
	}
}

// The check delay of `attempt` ended, or CheckNow asked for it: runs one
// online check of the code.
func (self *ReferralCodeEntry) startCheck(attempt uint64) {
	code := ""
	checkAttempt := uint64(0)
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || attempt != self.attempt || self.code == "" ||
			self.verdict == ReferralCodeVerdictChecking {
			return false
		}
		self.cancelTimerWithLock()
		self.attempt += 1
		checkAttempt = self.attempt
		code = self.code
		self.setVerdictWithLock(ReferralCodeVerdictChecking)
		return true
	}()
	if !start {
		return
	}
	// the check runs outside the lock: it may answer at once
	self.check(code, func(valid bool, capped bool, ok bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || checkAttempt != self.attempt {
			// the code changed while the check was out: its answer is stale
			return
		}
		self.setVerdictWithLock(referralCodeVerdictOf(valid, capped, ok))
	})
}

func (self *ReferralCodeEntry) setVerdictWithLock(verdict string) {
	self.verdict = verdict
	self.snapshot.Set(ReferralCodeEntrySnapshot{
		Code:       self.code,
		Verdict:    verdict,
		CreateCode: referralCodeForCreate(self.code, verdict),
	})
}

func (self *ReferralCodeEntry) cancelTimerWithLock() {
	if self.cancelTimer != nil {
		self.cancelTimer()
		self.cancelTimer = nil
	}
}

// Closes the field: the pending check delay is cancelled, and a late answer
// does nothing.
func (self *ReferralCodeEntry) Close() {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.attempt += 1
		self.cancelTimerWithLock()
	}()
	self.cancel()
}
