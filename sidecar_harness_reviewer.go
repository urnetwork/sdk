//go:build !ios_extension && !js

// The native delivery reviewer sheet. A model or price change cancels
// the displayed quote. Neither a worker nor a mentor can update the switch.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The network a reviewer call is bound to: the paired one, else the one the
// daemon's status named, as an app opened on a daemon that `ur` enrolled
// follows it.
func (self *SidecarHarness) reviewerNetwork() string {
	if backend, ok := self.args.remote.(*sidecarRemoteBackend); ok {
		return backend.computeSelection().network
	}
	return self.network()
}

// Every daemon operation is restricted to this member on a confirmed
// native path. A remote rebinding invalidates any returned preview.
func (self *SidecarHarness) reviewerCall(request *sidecar.HarnessReviewerParams, reply any) error {
	if self.args == nil || self.args.remote == nil {
		return errSidecarHarnessNoCore
	}
	network := self.reviewerNetwork()
	if backend, ok := self.args.remote.(*sidecarRemoteBackend); ok && network == "" {
		// the app may ask before its first read of the status
		if err := backend.refresh(self.ctx()); err != nil {
			return err
		}
		network = self.reviewerNetwork()
	}
	if network == "" {
		return errSidecarHarnessRequest
	}
	request.Network = network
	if err := self.remote().call(self.ctx(), sidecar.HarnessDaemonMethodReviewer, request, true, reply); err != nil {
		return err
	}
	if self.reviewerNetwork() != network {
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
	program = idTextOf(program)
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
		if view.Template || view.Quote == "" || view.Summary == "" {
			return "", errSidecarHarnessRequest
		}
		return sidecarHarnessJson(view)
	})
}

// The person is considering a template. An older daemon may silently
// read the unattended default instead, so require an explicit reply for
// this scope. Never call SetReviewer with the resulting quote.
func (self *SidecarHarness) ReviewerTemplatePreview(model string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if model == "" {
			return "", errSidecarHarnessRequest
		}
		if self.args != nil && self.args.local != nil {
			view, err := self.args.local.HarnessReviewerTemplatePreview(self.ctx(), model)
			if err != nil {
				return "", err
			}
			return sidecarHarnessJson(view)
		}
		request := &sidecar.HarnessReviewerParams{Model: model, Inspect: true, Template: true}
		view := &sidecar.HarnessReviewerPreview{}
		if err := self.reviewerCall(request, view); err != nil {
			return "", err
		}
		if !view.Template || view.Quote == "" || view.Summary == "" {
			return "", errSidecarHarnessRequest
		}
		return sidecarHarnessJson(view)
	})
}

// Save the exact reviewed choice after an explicit confirmation. The
// daemon or local store rechecks the disclosure and predecessor.
func (self *SidecarHarness) SetReviewer(agent string, program string, model string, quote string, confirmed bool) error {
	program = idTextOf(program)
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
