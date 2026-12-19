//go:build !ios_extension && !js

// The member's native remote harness controller (§7.10 and §15.3).
// The app owns its current sessions. A paired list stays on its original control.
package sdk

import (
	"context"
	"io"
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
	links  map[string]io.Closer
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
	self.closed = true
	links := self.links
	self.links = nil
	self.stateLock.Unlock()
	for _, link := range links {
		link.Close()
	}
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
