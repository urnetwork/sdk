//go:build !ios_extension && !js

package sdk

// sidecar_tuning_here_host.go -- a phone's own tunings and those of a desktop
// app without ur (sidecar_tuning_here.go). A phone's system stops an app that
// nobody looks at, so there a tuning pauses as the person leaves the app, and
// goes on as they return.

import (
	"context"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

// Has the person's other devices answered for this app's tunings (the core's
// DESIGN-COMPUTE.md, 55.16), from the first call on. Not on a phone, which
// takes no link from them.
func (self *Sidecar) serveTunings(local *sidecar.Sidecar) {
	if self.hostClass != nil && self.hostClass.foregroundOnly {
		return
	}
	local.SetHarnessTune(func(ctx context.Context, call *sidecar.HarnessTuneCall) (*sidecar.HarnessTuneReply, error) {
		here := self.tuningHere()
		if here == nil {
			return &sidecar.HarnessTuneReply{Refusal: sidecar.HarnessTuneRefusalNone}, nil
		}
		return here.service.Remote(ctx, here.target, call)
	})
}

// The app's own tunings, made at the first call. nil where a daemon has them, and
// on a Sidecar that is closed or keeps nothing on a disk.
func (self *Sidecar) tuningHere() *sidecarTuningHere {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.local == nil || self.settings == nil || self.settings.StateDir == "" {
		return nil
	}
	if self.tunings == nil {
		self.tunings = &sidecarTuningHere{
			service: tuning.NewService(&tuning.ServiceArgs{StateDirectory: self.settings.StateDir, Version: sidecar.Version, WatchWait: sidecarTuningHereWait}),
			target:  self.local,
			pauses:  self.hostClass != nil && self.hostClass.foregroundOnly,
		}
	}
	return self.tunings
}

// The app's own tunings, nil while no page has asked for them.
func (self *Sidecar) openTunings() *sidecarTuningHere {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.tunings
}

// Stops what runs, without waiting for its last write. For nil, nothing.
func (self *sidecarTuningHere) cancel() {
	if self != nil {
		self.service.Cancel()
	}
}

// Stops what runs, and waits until its last write is made. What it paid for is
// kept. For nil, nothing.
func (self *sidecarTuningHere) close() {
	if self != nil {
		self.service.Close()
	}
}

// Tells whether the person is in the app, where leaving it stops the app. For
// nil, nothing.
func (self *sidecarTuningHere) setForeground(on bool) {
	switch {
	case self == nil:
	case on:
		self.service.Return()
	default:
		self.service.Leave()
	}
}
