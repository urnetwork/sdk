//go:build !ios_extension && !js

// The native controller for the member's remote harnesses (DESIGN-COMPUTE §7.10 and §15.3, CSURF-M14-01, HARN-M14-09).
// ListForMember reads the member's other devices from the native core's signed roster
// (sidecar_remote_harnesses_member.go, off the http leg). List, AddListener's notifications, Attach and Manage are not
// built: List and the remote backend wait for a daemon method, the notifications for a roster watch, and Attach and
// Manage for HARN-M14-03's attach.

package sdk

import (
	"context"
	"sync"
	"time"
)

// The member's remote harnesses. Safe for concurrent use.
type SidecarRemoteHarnesses struct {
	args     *sidecarComputeArgs
	settings *sidecarRemoteHarnessesSettings

	stateLock sync.Mutex
	// Set by the owning Sidecar's Close, before its context ends.
	closed bool
}

// Changes to the list or a harness's state, as JSON.
type SidecarRemoteHarnessesListener interface {
	OnChange(changeJson string)
}

// The bounds of a remote harness read.
type sidecarRemoteHarnessesSettings struct {
	// How long a list waits for a keychain write in flight before the core refuses it.
	ReadTimeout time.Duration
}

// A list waits briefly for a write in flight rather than refusing at once.
func defaultSidecarRemoteHarnessesSettings() *sidecarRemoteHarnessesSettings {
	return &sidecarRemoteHarnessesSettings{
		ReadTimeout: 10 * time.Second,
	}
}

// Builds the wrapper under the owning Sidecar's state lock.
func newSidecarRemoteHarnesses(args *sidecarComputeArgs) *SidecarRemoteHarnesses {
	return &SidecarRemoteHarnesses{args: args, settings: defaultSidecarRemoteHarnessesSettings()}
}

// Called by the owning Sidecar's Close: a list read after it answers closed, and one in flight publishes nothing.
func (self *SidecarRemoteHarnesses) close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
}

// Whether the owning Sidecar has closed.
func (self *SidecarRemoteHarnesses) isClosed() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.closed
}

// The Sidecar's context, which its Close ends. A Sidecar a test makes with none never ends.
func (self *SidecarRemoteHarnesses) ctx() context.Context {
	if self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// Not built: answers ErrSidecarComputeNotBuilt. A native app reads its member's list with ListForMember.
func (self *SidecarRemoteHarnesses) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return "", ErrSidecarComputeNotBuilt
	})
}

// Change notifications are not built: returns an inert subscription without retaining the listener. A screen reads
// ListForMember again when it shows.
func (self *SidecarRemoteHarnesses) AddListener(listener SidecarRemoteHarnessesListener) Sub {
	sub, _ := traceWithReturn(func() Sub {
		return newSub(func() {})
	})
	return sub
}

// Attaches to a remote session once the controller is available.
func (self *SidecarRemoteHarnesses) Attach(harness string, sessionId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return "", ErrSidecarComputeNotBuilt
	})
}

// Opens the management link once the controller is available.
func (self *SidecarRemoteHarnesses) Manage(harness string) error {
	return traceWithError(func() error {
		return ErrSidecarComputeNotBuilt
	})
}
