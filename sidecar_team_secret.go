//go:build !ios_extension

package sdk

// sidecar_team_secret.go -- a secret in a controller's state: an invitation, a
// key, a token. A snapshot may be made of the state while the screen closes, so
// the bytes are cleared, and read, under a lock of their own.

import (
	"sync"
	"sync/atomic"
)

var sidecarTeamSecretCount atomic.Int64

// Safe for concurrent use. A nil one is none.
type sidecarTeamSecret struct {
	// another for each secret, and the first field: two secrets are told apart
	// by it, and their bytes are not compared
	serial int64

	stateLock sync.Mutex
	value     []byte
}

// The secret of value, which it takes over; nil for an empty one.
func newSidecarTeamSecret(value []byte) *sidecarTeamSecret {
	if len(value) == 0 {
		return nil
	}
	return &sidecarTeamSecret{serial: sidecarTeamSecretCount.Add(1), value: value}
}

// The secret, "" once it was cleared.
func (self *sidecarTeamSecret) text() string {
	if self == nil {
		return ""
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return string(self.value)
}

// Hands use the bytes themselves, so that no copy is made; none once it was cleared. use keeps nothing of them.
func (self *sidecarTeamSecret) use(use func(value []byte)) {
	if self == nil {
		use(nil)
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	use(self.value)
}

// Clears the bytes in place.
func (self *sidecarTeamSecret) clear() {
	if self == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	clear(self.value)
	self.value = nil
}

// The secret, which is cleared: "" from then on.
func (self *sidecarTeamSecret) take() string {
	if self == nil {
		return ""
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	text := string(self.value)
	clear(self.value)
	self.value = nil
	return text
}
