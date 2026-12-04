package main

import "sync"

// Owns a native listener's user data until registration ends and admitted calls return.
type retainedListener struct {
	stateLock     sync.Mutex
	changed       func()
	release       func()
	inFlightCount int
}

// Admits one call before exposing its user data to foreign code.
func (self *retainedListener) notify() {
	self.stateLock.Lock()
	changed := self.changed
	if changed == nil {
		self.stateLock.Unlock()
		return
	}
	self.inFlightCount++
	self.stateLock.Unlock()

	defer self.finish()
	changed()
}

// Rejects new calls without joining a caller that can be inside its callback.
func (self *retainedListener) retire() {
	self.stateLock.Lock()
	self.changed = nil
	release := self.takeReleaseWithLock()
	self.stateLock.Unlock()
	if release != nil {
		release()
	}
}

// An admitted call has returned and no longer needs the native capture.
func (self *retainedListener) finish() {
	self.stateLock.Lock()
	self.inFlightCount--
	release := self.takeReleaseWithLock()
	self.stateLock.Unlock()
	if release != nil {
		release()
	}
}

// Takes ownership of the final cleanup once, after retirement and the last call.
func (self *retainedListener) takeReleaseWithLock() func() {
	if self.changed != nil || self.inFlightCount != 0 {
		return nil
	}
	release := self.release
	self.release = nil
	return release
}
