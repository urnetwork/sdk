//go:build !ios_extension && !js

// The native delivery reviewer sheet. A model or price change cancels
// the displayed quote. Neither a worker nor a mentor can update the switch.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Every daemon operation is restricted to this member on a confirmed
// native path. A remote rebinding invalidates any returned preview.
func (self *SidecarHarness) reviewerCall(request *sidecar.HarnessReviewerParams, reply any) error {
	if self.args == nil || self.args.remote == nil {
		return errSidecarHarnessNoCore
	}
	network := self.network()
	if network == "" {
		return errSidecarHarnessRequest
	}
	request.Network = network
	if err := self.remote().call(self.ctx(), sidecar.HarnessDaemonMethodReviewer, request, true, reply); err != nil {
		return err
	}
	if self.network() != network {
		return errSidecarHarnessSearchNetworkChanged
	}
	return nil
}

// The unattended default and switches for named agents on this member.
// A program's explicit override lives in its own signed definition.
func (self *SidecarHarness) Reviewers() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self.args != nil && self.args.local != nil {
			current, err := self.args.local.HarnessReviewers(self.ctx())
			if err != nil {
				return "", err
			}
			return sidecarHarnessJson(current)
		}
		result := &sidecar.HarnessReviewers{}
		if err := self.reviewerCall(&sidecar.HarnessReviewerParams{Read: true}, result); err != nil {
			return "", err
		}
		return sidecarHarnessJson(result)
	})
}

// Select one agent, one program or neither for the member default. The
// model is "auto", "none" or a catalog name. Show the summary and cost
// before passing the returned quote to SetReviewer from the person's tap.
func (self *SidecarHarness) ReviewerPreview(agent string, program string, model string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if model == "" || agent != "" && program != "" {
			return "", errSidecarHarnessRequest
		}
		request := &sidecar.HarnessReviewerParams{Agent: agent, Program: program, Model: model, Inspect: true}
		if self.args != nil && self.args.local != nil {
			view, err := self.args.local.HarnessReviewerPreview(self.ctx(), request)
			if err != nil {
				return "", err
			}
			return sidecarHarnessJson(view)
		}
		view := &sidecar.HarnessReviewerPreview{}
		if err := self.reviewerCall(request, view); err != nil {
			return "", err
		}
		if view.Quote == "" || view.Summary == "" {
			return "", errSidecarHarnessRequest
		}
		return sidecarHarnessJson(view)
	})
}

// Save the exact reviewed choice after an explicit confirmation. The
// daemon or local store rechecks the disclosure and predecessor.
func (self *SidecarHarness) SetReviewer(agent string, program string, model string, quote string, confirmed bool) error {
	return traceWithError(func() error {
		if !confirmed {
			return sidecar.ErrHarnessReviewPersonOnly
		}
		if model == "" || quote == "" || agent != "" && program != "" {
			return errSidecarHarnessRequest
		}
		request := &sidecar.HarnessReviewerParams{Agent: agent, Program: program, Model: model, Quote: quote}
		if self.args != nil && self.args.local != nil {
			return self.args.local.SetHarnessReviewer(self.ctx(), request, true)
		}
		return self.reviewerCall(request, &json.RawMessage{})
	})
}
