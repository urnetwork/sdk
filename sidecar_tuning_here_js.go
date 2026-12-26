//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_tuning_here_js.go -- the tunings of ur.io's page (the core's
// DESIGN-COMPUTE.md, 55.17). A second program has them, which is loaded once
// there is something for it (sidecar_tuning_program_js.go in the page's Worker).
// The page's Worker plays each run with the person's own credentials. A tab that
// nobody looks at goes on. One that is closed or loaded again pauses its tuning,
// and the person goes on with it.

import (
	"context"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

// The tunings of one page, which all of its Sidecar's screens share. Safe for
// concurrent use.
type SidecarPageTunings struct {
	here *sidecarTuningHere
}

// The tunings of core's network. open loads their program and answers the way to
// it.
func NewSidecarPageTunings(core *sidecar.Sidecar, open func(ctx context.Context) (tuning.ProgramPort, error)) *SidecarPageTunings {
	return &SidecarPageTunings{here: &sidecarTuningHere{
		// the page's store has the files, so no folder is ever made
		service: tuning.NewService(&tuning.ServiceArgs{StateDirectory: "page", Version: sidecar.Version, WatchWait: sidecarTuningHereWait, Program: open}),
		target:  core,
	}}
}

// Stops what runs, waits until what it paid for is kept, and ends the program. A
// screen that asks after this opens them again.
func (self *SidecarPageTunings) End() {
	self.here.service.Release(self.here.target)
}

// Gives the screens the page's tunings. Set them before the first of them opens.
func (self *Sidecar) SetPageTunings(tunings *SidecarPageTunings) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.tunings = tunings
}

// nil where the page was given none.
func (self *Sidecar) tuningHere() *sidecarTuningHere {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.tunings == nil {
		return nil
	}
	return self.tunings.here
}
