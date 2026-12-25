//go:build !ios_extension && !js

package sdk

// sidecar_tuning_here.go -- the tunings that this app runs itself, over the
// Sidecar it hosts: a phone, and a desktop app without ur. The core's Service
// answers what a computer's daemon answers. A phone's system stops an app that
// nobody looks at, so there a tuning pauses as the person leaves the app, and
// goes on as they return.

import (
	"context"
	"errors"
	"time"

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

// How long a wait for a change takes at most before it answers all the same.
const sidecarTuningHereWait = 10 * time.Second

type sidecarTuningHere struct {
	service *tuning.Service
	target  *sidecar.Sidecar
	// the system stops the app while the person is out of it
	pauses bool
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

// The answer to one method, as a daemon's would be for the person at its
// computer: every call here is the person's own press.
func (self *sidecarTuningHere) call(ctx context.Context, method string, params *tuning.Params) (any, error) {
	answer, err := self.service.Call(ctx, self.target, method, params)
	for _, said := range []error{tuning.ErrBusy, tuning.ErrState, tuning.ErrChanged, tuning.ErrLimitNeeded, tuning.ErrUnknown} {
		if errors.Is(err, said) {
			// the page shows these words, as a daemon's
			return nil, &sidecarControlError{Message: err.Error()}
		}
	}
	return answer, err
}
