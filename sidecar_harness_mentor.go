//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Reads the current member's default mentor and the overrides by agent
// name. A program's pairing is part of the program page instead.
func (self *SidecarHarness) Mentors() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args == nil {
			return "", errSidecarHarnessNoCore
		}
		if local := self.args.local; local != nil {
			view, err := local.HarnessMentors(self.ctx())
			if err != nil {
				return "", err
			}
			return sidecarHarnessJson(view)
		}
		if self.args.remote == nil {
			return "", errSidecarHarnessNoCore
		}
		network := self.network()
		request := &sidecar.HarnessMentorParams{Network: network, Read: true}
		view := &sidecar.HarnessMentors{}
		if err := self.remote().call(self.ctx(), sidecar.HarnessDaemonMethodMentor, request, true, view); err != nil {
			return "", err
		}
		if network != self.network() {
			return "", errSidecarHarnessSearchNetworkChanged
		}
		return sidecarHarnessJson(view)
	})
}

// A named agent can have a separate mentor after any required disclosure.
// An empty agent changes the same-label default. The model "none" opts out.
func (self *SidecarHarness) SetMentor(agent string, model string, acknowledged bool, confirmed bool) error {
	return traceWithError(func() error {
		if !confirmed {
			return sidecar.ErrHarnessPersonOnly
		}
		if model == "" || agent == "" && acknowledged {
			return errSidecarHarnessRequest
		}
		if self.args == nil {
			return errSidecarHarnessNoCore
		}
		request := &sidecar.HarnessMentorParams{Agent: agent, Model: model, AcknowledgeLabel: acknowledged}
		if local := self.args.local; local != nil {
			return local.SetHarnessMentor(self.ctx(), request, true)
		}
		if self.args.remote == nil {
			return errSidecarHarnessNoCore
		}
		request.Network = self.network()
		return self.remote().call(self.ctx(), sidecar.HarnessDaemonMethodMentor, request, true, &json.RawMessage{})
	})
}
