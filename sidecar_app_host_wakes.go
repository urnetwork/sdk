//go:build !ios_extension && !js

package sdk

// Whether a phone whose app is closed is woken for an approval and for mail (sidecar.HoldWakeLeases; owner decision 88).
// evs wakes a phone only for what its own Sidecar leased, so the host has the app's Sidecar lease it once it is online for
// this sign-in, each time the app comes to the front, and has it end the lease of what the person wants no notifications
// for. Signing out ends both in the core. An app that doesn't say what it may show holds none, and a desktop's holds none:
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

// What the app may show notifications for.
type sidecarAppNotifications struct {
	approvals bool
	mail      bool
}

// Where one session's leases stand.
type sidecarAppWakes struct {
	// one ask is out
	asking bool
	// what the core holds, nil while it is still to be asked
	held *sidecarAppNotifications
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

// Whether the app may show notifications on this phone for approvals, and for mail, as the OS says it: where it has a
// switch for each, both have to be on. The app reports it as it starts, each time it comes to the front, and in each wake.
// What it may not show doesn't wake the closed app. The member's own switches, one for each address, are the core's to read.
func (self *SidecarAppHost) SetNotificationsAllowed(approvals bool, mail bool) {
	allowed := sidecarAppNotifications{approvals: approvals, mail: mail}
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
