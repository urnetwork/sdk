//go:build !ios_extension && !js && !sidecar_http

// Unlock: a desktop app opens this computer's `ur daemon` from its own page (§18.5; owner decisions 1130, 1133, 1134),
// never by sending the person to a terminal. The daemon tries the key store that holds its key, whose own dialog may ask
// the person, and takes a pass only where one is set. It refuses a caller that runs under a harness, and slows wrong
// passes down as it does in a terminal.
//
// The ten idle minutes (§5.9's auto-lock) show nothing by themselves: the next thing the person asks for opens the
// keychain without a question. Where that didn't open it, since its key store was closed meanwhile or only a pass opens
// it, the attached Sidecar stays, with all that its pages hold, and the snapshot says locked and unlock beside State
// ready until it is open. Nothing that runs by itself brings that about, so an app may ask its person there.
//
// A pass goes to the daemon's own socket and into nothing else: no log, error, snapshot or saved state.

package sdk

import (
	"context"
	"encoding/json"
)

// SidecarDaemonSnapshot.Busy while the key store's own dialog waits for the person, after SidecarDaemonActionUnlock.
const SidecarDaemonActionUnlockDialog = "unlock_dialog"

// SidecarDaemonSnapshot.KeyStoreWait.
const (
	// The store that holds the key can't be reached from here.
	SidecarDaemonKeyStoreWaitUnreached = "unreached"
	// The store is there and closed: Unlock has it ask the person.
	SidecarDaemonKeyStoreWaitClosed = "closed"
	// The store answered with an error, or not in time.
	SidecarDaemonKeyStoreWaitFailed = "failed"
	// Nothing says which store holds the key, and none has it.
	SidecarDaemonKeyStoreWaitUnknown = "unknown"
)

// SidecarDaemonSnapshot.ActionError after Unlock.
const (
	SidecarDaemonErrorWrongPass = "wrong_pass"
	// RetryAfterSeconds says how long no other pass is taken.
	SidecarDaemonErrorTooManyTries = "too_many_tries"
	// The store that holds the key was there and stayed closed, as where the person closed its dialog, and no pass is set.
	// Any other trouble with the store is KeyStoreWait's to say, whose sentence tells the person what to do.
	SidecarDaemonErrorStillLocked = "still_locked"
	// The app runs under a harness, where ur takes no word for the person's.
	SidecarDaemonErrorUnlockRefused = "unlock_refused"
)

// The daemon's method, its params, and what it sends when the key store shows its dialog.
const (
	sidecarControlMethodUnlock             = "unlock"
	sidecarControlNotificationUnlockDialog = "unlock.dialog"
)

type sidecarControlUnlockParams struct {
	Pass []byte `json:"pass,omitempty"`
	// the key store may show its dialog
	Dialog bool `json:"dialog,omitempty"`
}

// Opens the daemon's keychain, as the person pressed it. Only while Action is unlock. "" has the key store open it, which
// may ask the person in a dialog of its own; where PassNeeded, pass is what they typed. The app empties its field after
// every try and keeps the pass nowhere.
func (self *SidecarDaemon) Unlock(pass string) {
	self.act(SidecarDaemonActionUnlock, self.tuning.UnlockTimeout, func(ctx context.Context, person sidecarPerson) string {
		return self.unlock(ctx, person, pass)
	})
}

// Opens the daemon's keychain for person, who pressed Unlock, if nobody else is signed in by now. The answer is an
// ActionError.
func (self *SidecarDaemon) unlock(ctx context.Context, person sidecarPerson, pass string) string {
	identity, reason := self.identity()
	if reason != "" || identity.sidecarPerson != person {
		return SidecarDaemonErrorFailed
	}
	owner, backend, err := self.open(identity)
	if err != nil {
		return SidecarDaemonErrorFailed
	}
	defer owner.Close()
	dialed, err := backend.dialOwn(ctx)
	if err != nil {
		return SidecarDaemonErrorDaemonLost
	}
	// takes the dialog away too, where the hold is closed meanwhile
	defer dialed.close()
	channel, ok := dialed.(sidecarNotifiedChannel)
	if !ok {
		return SidecarDaemonErrorFailed
	}
	params := &sidecarControlUnlockParams{Pass: []byte(pass), Dialog: pass == ""}
	defer clear(params.Pass)
	err = channel.callNotified(ctx, sidecarControlMethodUnlock, params, false, nil, func(method string, _ json.RawMessage) {
		if method != sidecarControlNotificationUnlockDialog {
			return
		}
		self.change(func(snapshot *SidecarDaemonSnapshot) bool {
			if snapshot.Busy != SidecarDaemonActionUnlock {
				// another person signed in and reads no more than that the computer is busy
				return false
			}
			snapshot.Busy = SidecarDaemonActionUnlockDialog
			return true
		})
	})
	if err == nil {
		self.forgetShut(person)
		return ""
	}
	errorId := self.host.unlockErrorOf(err)
	status := &sidecarControlStatus{}
	if dialed.call(ctx, sidecarControlMethodStatus, nil, false, status) != nil {
		return errorId
	}
	// with the error, not a look later: how long to wait belongs beside it
	lock := sidecarDaemonLockOf(status)
	self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if self.person() != person {
			return false
		}
		lock.show(snapshot)
		return true
	})
	if errorId == SidecarDaemonErrorStillLocked && (lock.passNeeded || lock.keyStoreWait != "" && lock.keyStoreWait != SidecarDaemonKeyStoreWaitClosed) {
		// the page asks for the pass now, or says what keeps the store away
		return ""
	}
	return errorId
}

// How a locked keychain stands: the store that holds its key, what keeps it away, whether a pass opens it, and the seconds
// until one is taken.
type sidecarDaemonLock struct {
	keyStore          string
	keyStoreWait      string
	passNeeded        bool
	retryAfterSeconds int64
}

func sidecarDaemonLockOf(status *sidecarControlStatus) sidecarDaemonLock {
	lock := sidecarDaemonLock{keyStore: status.KeyStore, keyStoreWait: status.KeyStoreWait, passNeeded: status.PassOpens}
	if lock.passNeeded && 0 < status.PassRetryAfterMs {
		lock.retryAfterSeconds = (status.PassRetryAfterMs + 999) / 1000
	}
	return lock
}

func (self sidecarDaemonLock) show(snapshot *SidecarDaemonSnapshot) {
	snapshot.KeyStore, snapshot.KeyStoreWait = self.keyStore, self.keyStoreWait
	snapshot.PassNeeded, snapshot.RetryAfterSeconds = self.passNeeded, self.retryAfterSeconds
}

// Has snapshot say that the idle lock stayed shut for what the person asked for. State keeps its value, and one that
// reconnects says why itself.
func (self *sidecarDaemonAttached) showShut(snapshot *SidecarDaemonSnapshot) {
	if snapshot.State == SidecarDaemonStateReady && self.backend.idleShutNow() != nil {
		snapshot.Reason, snapshot.Action = SidecarDaemonReasonLocked, SidecarDaemonActionUnlock
	}
}

// Whether the attached Sidecar's idle lock stayed shut for what the person asked for.
func (self *SidecarDaemon) attachedShut() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.attached != nil && self.attached.backend.idleShutNow() != nil
}

// Tells of attached's idle lock until its Sidecar closes: that it stayed shut, and that it is open again.
func (self *SidecarDaemon) followShut(attached *sidecarDaemonAttached) {
	for {
		changed := attached.backend.idleMonitor.NotifyChannel()
		self.tellShut(attached)
		select {
		case <-attached.backend.ctx.Done():
			return
		case <-changed:
		}
	}
}

func (self *SidecarDaemon) tellShut(attached *sidecarDaemonAttached) {
	self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if self.attached != attached || snapshot.State != SidecarDaemonStateReady {
			return false
		}
		status, told := attached.backend.idleShutNow(), snapshot.Reason == SidecarDaemonReasonLocked
		switch {
		case status != nil && !told:
			attached.showShut(snapshot)
			sidecarDaemonLockOf(status).show(snapshot)
		case status == nil && told:
			snapshot.Reason, snapshot.Action = "", ""
			sidecarDaemonLock{}.show(snapshot)
		default:
			return false
		}
		return true
	})
}

// The keychain that person opened is told of before Unlock's end is.
func (self *SidecarDaemon) forgetShut(person sidecarPerson) {
	attached := func() *sidecarDaemonAttached {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.attached
	}()
	if attached != nil && attached.identity.sidecarPerson == person {
		attached.backend.forgetIdleShut()
		self.tellShut(attached)
	}
}
