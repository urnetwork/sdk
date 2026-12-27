//go:build !ios_extension && !js

// The support skill in the apps (DESIGN-COMPUTE §28): the app process's support log ring (§28.7), opened beside the
// local core under the sidecar's state directory, which the core writes through and which records the app's sidecar
// starting and stopping. The app's support conversation, Support() (§15.3, §28.4), is sidecar_support_conversation.go's.
//
// The ring is the app process's own, as ur daemon's is the daemon's: the VPN component, which runs only forwarding
// (owner decision 197), keeps none. Its public status feeds the app's forwarding counters. A remote Sidecar
// reports connection edges to its daemon's ring on the next status read. A local ring opens deferred and writes
// nothing into the state directory until the instance has opened, so a sidecar whose key store is locked or failed
// creates nothing there, as the key store's rule asks (sidecar_keystore_test.go); what it held meanwhile, the app's
// start among it, goes to disk with its times once the instance opens, and a sidecar closed before that writes none.
// A disk with no room for it is tried again each SupportSettings.OpenRetryInterval, as ur daemon's ring does. One that
// cannot open leaves the app without one: the support log is never a reason to stop work (§28.14).

package sdk

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A local Sidecar's ring, counters and opening time. Safe for concurrent use.
type sidecarSupportLog struct {
	// Counts shared by the app and the forwarding status observer. The writer drains them each flush interval.
	// Serialize the interval drain with the final drain so Close cannot overtake a detached batch.
	flushLock                        sync.Mutex
	stateLock                        sync.Mutex
	taken, dropped, changed, refused int64
	flushInterval                    time.Duration
	openRetryInterval                time.Duration
	closed                           bool
	log                              *sidecar.SupportLog
	clock                            sidecar.Clock
	started                          time.Time
	// closed once the ring writes to disk: what a test waits on
	writing     chan struct{}
	writingOnce sync.Once
}

// The ring under stateDir, deferred, set as coreSettings' support log, with the app's start recorded; nil where
// stateDir is no absolute directory or the ring cannot open.
func openSidecarSupportLog(stateDir string, coreSettings *sidecar.SidecarSettings) *sidecarSupportLog {
	if stateDir == "" || !filepath.IsAbs(stateDir) {
		return nil
	}
	clock := coreSettings.ClockOrReal()
	log, err := sidecar.OpenSupportLog(&sidecar.SupportLogArgs{
		Directory: sidecar.SupportLogDirectory(stateDir),
		Settings:  coreSettings.Support,
		Clock:     clock,
		Log:       coreSettings.Log,
		Deferred:  true,
	})
	if err != nil {
		return nil
	}
	coreSettings.SupportLog = log
	log.Event(sidecar.SupportLogCodeAppStarted, sidecar.SupportLogFieldRelease(Version))
	return &sidecarSupportLog{
		log: log, clock: clock, flushInterval: coreSettings.Support.FlushInterval,
		openRetryInterval: coreSettings.Support.OpenRetryInterval, started: clock.Now(), writing: make(chan struct{}),
	}
}

// Starts the ring's writes once instance is open: at once where it is, else when it opens, until ctx ends. A no-op on
// nil.
func (self *sidecarSupportLog) startWhenOpen(ctx context.Context, instance *sidecar.SidecarInstance) {
	if self == nil {
		return
	}
	state, changed := instance.State()
	self.instanceState(state)
	go connect.HandleError(func() {
		flush := self.clock.After(self.flushInterval)
		retry := self.clock.After(self.openRetryInterval)
		for {
			select {
			case <-ctx.Done():
				return
			case <-flush:
				self.flushCounts()
				flush = self.clock.After(self.flushInterval)
			case <-retry:
				// a ring its disk had no room for when the instance opened holds what the app tells it meanwhile
				if state == sidecar.SidecarInstanceOpen {
					self.start()
				}
				select {
				case <-self.writing:
					retry = nil
				default:
					retry = self.clock.After(self.openRetryInterval)
				}
			case <-changed:
				previous := state
				state, changed = instance.State()
				if state != previous {
					self.instanceState(state)
				}
			}
		}
	})
}

// Starts the ring's writes, telling writing once they do.
func (self *sidecarSupportLog) start() {
	if err := self.log.Start(); err == nil {
		self.writingOnce.Do(func() { close(self.writing) })
	}
}

// Records the app's sidecar stopping, with how long it ran, and closes the ring: after the core has closed, so nothing
// it writes is lost. A no-op on nil.
func (self *sidecarSupportLog) close() {
	if self == nil {
		return
	}
	alreadyClosed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return true
		}
		self.closed = true
		return false
	}()
	if alreadyClosed {
		return
	}
	self.flushCounts()
	self.log.Event(sidecar.SupportLogCodeAppStopped, sidecar.SupportLogFieldUptime(self.clock.Now().Sub(self.started)))
	self.log.Close()
}

// A startup refusal has no provider details in the ring.
func (self *sidecarSupportLog) failedStartup() {
	if self != nil {
		self.log.Event(sidecar.SupportLogCodeAppFailed, sidecar.SupportLogFieldAppFailure(sidecar.SupportLogAppFailureStartup))
	}
}

// Events before the first unlock stay in the deferred buffer.
func (self *sidecarSupportLog) instanceState(state sidecar.SidecarInstanceState) {
	switch state {
	case sidecar.SidecarInstanceOpen:
		self.log.Event(sidecar.SupportLogCodeAppOpened)
		self.log.Event(sidecar.SupportLogCodeAppKeyUnlocked)
		self.start()
	case sidecar.SidecarInstanceLocked:
		self.log.Event(sidecar.SupportLogCodeAppLocked)
	case sidecar.SidecarInstanceLost:
		self.log.Event(sidecar.SupportLogCodeAppFailed, sidecar.SupportLogFieldAppFailure(sidecar.SupportLogAppFailureKeyLost))
	case sidecar.SidecarInstanceFailed:
		self.log.Event(sidecar.SupportLogCodeAppFailed, sidecar.SupportLogFieldAppFailure(sidecar.SupportLogAppFailureInstance))
	}
}

// Neither a secret name nor its value goes to the support log.
func (self *sidecarSupportLog) keyStoreResult(status sidecar.SidecarKeyStoreStatus) {
	if self == nil {
		return
	}
	switch status {
	case sidecar.SidecarKeyStoreLocked:
		self.log.Event(sidecar.SupportLogCodeAppKeyRefused, sidecar.SupportLogFieldAppFailure(sidecar.SupportLogAppFailureLocked))
	case sidecar.SidecarKeyStoreFailed:
		self.log.Event(sidecar.SupportLogCodeAppKeyRefused, sidecar.SupportLogFieldAppFailure(sidecar.SupportLogAppFailureKeyStore))
	}
}

// What the ring holds now, as a message carries it.
func (self *sidecarSupportLog) bundle() (*sidecar.SupportLogBundle, error) {
	if self == nil {
		return nil, errors.New("no support log runs in this app")
	}
	return self.log.Bundle(&sidecar.SupportLogBundleArgs{Host: &sidecar.SupportLogBundleHost{Version: Version}})
}

// The result of a push wake, without a vendor token or conversation details.
func (self *sidecarSupportLog) countWake(taken bool) {
	if self == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed {
		return
	}
	if taken {
		self.taken++
	} else {
		self.dropped++
	}
}

// Each nonempty counter yields one bucket per interval, including the last on close.
func (self *sidecarSupportLog) flushCounts() {
	self.flushLock.Lock()
	defer self.flushLock.Unlock()
	taken, dropped, changed, refused := func() (int64, int64, int64, int64) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		taken, dropped, changed, refused := self.taken, self.dropped, self.changed, self.refused
		self.taken, self.dropped, self.changed, self.refused = 0, 0, 0, 0
		return taken, dropped, changed, refused
	}()
	if taken > 0 {
		self.log.Event(sidecar.SupportLogCodeAppWakeTaken, sidecar.SupportLogFieldCount(taken))
	}
	if dropped > 0 {
		self.log.Event(sidecar.SupportLogCodeAppWakeDropped, sidecar.SupportLogFieldCount(dropped))
	}
	if changed > 0 {
		self.log.Event(sidecar.SupportLogCodeVpnRulesChanged, sidecar.SupportLogFieldCount(changed))
	}
	if refused > 0 {
		self.log.Event(sidecar.SupportLogCodeVpnRulesRefused, sidecar.SupportLogFieldCount(refused))
	}
}

// A device binding's previous aggregate counters. Guarded by the app support log's state lock.
// The forwarding extension already reports these to the host. It owns no support ring or compute code.
type sidecarSupportForwarding struct {
	sampled  bool
	on       bool
	known    bool
	compiled int64
	refused  int64
}

// Ignore repeated status snapshots and link activity. A restarted component begins counting from zero.
func (self *sidecarListenersAppHost) observeForwarding() {
	log := self.support
	if log == nil {
		return
	}
	var on bool
	transition := func() bool {
		log.stateLock.Lock()
		defer log.stateLock.Unlock()
		// Read the winning snapshots here. The initial reads may have lost to a refresh.
		report, started := self.report.Load(), self.tunnel.Load()
		if log.closed || report == nil || started == nil {
			return false
		}
		on = report.overlay(*started)
		compiled, refused := report.compiled, report.refused
		previous := &self.supportState
		transition := !previous.sampled || previous.on != on
		previous.sampled = true
		previous.on = on
		// A snapshot with no hosting row says nothing about the previous counters.
		if report.hosting {
			if previous.known {
				if compiled < previous.compiled {
					previous.compiled = 0
				}
				if refused < previous.refused {
					previous.refused = 0
				}
				log.changed += compiled - previous.compiled
				log.refused += refused - previous.refused
			}
			previous.known = true
			previous.compiled, previous.refused = compiled, refused
		}
		return transition
	}()
	if transition {
		if on {
			log.log.Event(sidecar.SupportLogCodeVpnForwardingOn)
		} else {
			log.log.Event(sidecar.SupportLogCodeVpnForwardingOff)
		}
	}
}
