//go:build !ios_extension && !js

package sdk

// Whether a phone whose app is closed is woken for an approval and for mail (sidecar.HoldWakeLeases; owner decision 88).
// evs wakes a phone only for what its own Sidecar leased, so the host has the app's Sidecar lease it each time one has
// come online for this sign-in, and has it end those leases while the person has the app's notifications off. Signing out
// ends them in the core. An app that doesn't say whether it may show notifications holds none, and a desktop's holds none:
// it hears of everything as it runs.

import (
	"time"
)

const (
	// How long the next try waits after one that did not hold all of it, twice as long after each. It is counted while the
	// app is in front, so it wakes no phone and keeps none awake.
	sidecarAppWakesAgainMin = time.Minute
	sidecarAppWakesAgainMax = 30 * time.Minute
)

// Where one session's leases stand.
type sidecarAppWakes struct {
	// one ask is out
	asking bool
	// what the core did last, nil while it is still to be asked
	held *bool
	// how long the next try waits, 0 for the first, and what ends the wait, nil while none runs
	againIn     time.Duration
	againCancel func()
}

func (self *sidecarAppWakes) endWait() {
	if self.againCancel != nil {
		self.againCancel()
		self.againCancel = nil
	}
}

// Whether the app may show notifications on this phone, as the OS says it. The app reports it as it starts, each time it
// comes to the front, and in each wake. Without them nothing wakes the closed app.
func (self *SidecarAppHost) SetNotificationsAllowed(allowed bool) {
	self.update(func() {
		if self.notificationsAllowed != nil && *self.notificationsAllowed == allowed {
			return
		}
		self.notificationsAllowed = &allowed
		if session := self.session; session != nil {
			session.wakes.endWait()
			session.wakes.againIn = 0
		}
	})
}

// Has the open Sidecar hold what wakes this phone, or end it. The app is in front.
func (self *SidecarAppHost) followWakesWithLock(session *sidecarAppSession) {
	wakes := &session.wakes
	if self.keepRunning || self.notificationsAllowed == nil || self.signOutWithLock() != nil || !session.shown {
		return
	}
	if session.core.start != "" || session.core.waiting || session.enrolling || !self.enrolledHereWithLock() {
		// it has yet to become this sign-in's own in its network, and what it held before that was another client's
		wakes.held = nil
		return
	}
	if session.idle || session.core.stateId != SidecarAppHostOnline || wakes.asking || wakes.againCancel != nil {
		return
	}
	allowed := *self.notificationsAllowed
	if wakes.held != nil && *wakes.held == allowed {
		return
	}
	wakes.asking = true
	role := session.role
	self.step(func() {
		role.holdWakes(allowed, func(whole bool) {
			self.update(func() {
				wakes.asking = false
				if self.session != session {
					return
				}
				if whole {
					wakes.held, wakes.againIn = &allowed, 0
					return
				}
				wakes.held = nil
				if allowed == *self.notificationsAllowed {
					self.wakesLaterWithLock(session)
				}
			})
		})
	})
}

func (self *SidecarAppHost) wakesLaterWithLock(session *sidecarAppSession) {
	wakes := &session.wakes
	wakes.againIn = min(max(2*wakes.againIn, sidecarAppWakesAgainMin), sidecarAppWakesAgainMax)
	ended := false
	cancel := self.platform.after(wakes.againIn, func() {
		self.update(func() {
			if !ended {
				wakes.againCancel = nil
			}
		})
	})
	wakes.againCancel = func() {
		ended = true
		cancel()
	}
}
