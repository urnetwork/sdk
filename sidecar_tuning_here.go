//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_tuning_here.go -- the tunings that this app runs itself, over the
// Sidecar it hosts: a phone and a desktop app without ur
// (sidecar_tuning_here_host.go), and ur.io's page in a browser
// (sidecar_tuning_here_js.go). The core's Service answers what a computer's
// daemon answers.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

// How long a wait for a change takes at most before it answers all the same.
const sidecarTuningHereWait = 10 * time.Second

type sidecarTuningHere struct {
	service *tuning.Service
	target  *sidecar.Sidecar
	// the system stops the app while the person is out of it
	pauses bool
}

// The answer to one method, as a daemon's would be for the person at its
// computer: every call here is the person's own press.
func (self *sidecarTuningHere) call(ctx context.Context, method string, params *tuning.Params) (any, error) {
	answer, err := self.service.Call(ctx, self.target, method, params)
	switch {
	case errors.Is(err, tuning.ErrProgramOffline):
		return nil, &sidecarReadError{offline: true, cause: err}
	case errors.Is(err, tuning.ErrProgramOutdated):
		return nil, &sidecarReadError{state: SidecarReadUnavailable, id: SidecarTuningOldPage, cause: err}
	}
	for _, said := range []error{tuning.ErrBusy, tuning.ErrState, tuning.ErrChanged, tuning.ErrLimitNeeded, tuning.ErrUnknown} {
		if errors.Is(err, said) {
			// the page shows these words, as a daemon's
			return nil, &sidecarControlError{Message: err.Error()}
		}
	}
	return answer, err
}
