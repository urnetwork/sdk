//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_enclaves_internet.go -- an enclave's way to the internet over the core of this
// process, of ur.io's page or of ur daemon: how it stands, a review of a change, and the
// change itself, which waits for the person's approval.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarEnclaveEgressStatusParams struct {
	Network   string     `json:"network,omitempty"`
	EnclaveId sidecar.Id `json:"enclave_id"`
}

// Asks the daemon for what it asks an enclave itself. One that doesn't answer keeps it
// waiting, so this has a session of its own, as an act has: the app's other calls go on.
func (self *SidecarEnclaves) ask(ctx context.Context, method string, params any, result any) error {
	if remote, ok := self.args.remote.(interface {
		callOnOwnSession(ctx context.Context, method string, params any, reply any) error
	}); ok {
		return remote.callOnOwnSession(ctx, method, params, result)
	}
	return self.args.remote.call(ctx, method, params, false, result)
}

func (self *SidecarEnclaves) egressStatus(ctx context.Context, id sidecar.Id) (*sidecar.EnclaveEgressStatus, error) {
	if _, err := self.context(); err != nil {
		return nil, err
	}
	status := &sidecar.EnclaveEgressStatus{}
	if self.args.local != nil {
		choices, err := self.args.local.EnclaveEgressChoices()
		if err != nil {
			return nil, err
		}
		if status, err = choices.Status(ctx, id); err != nil {
			return nil, err
		}
	} else if err := self.ask(ctx, "enclave.egress_status", &sidecarEnclaveEgressStatusParams{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: id}, status); err != nil {
		return nil, err
	}
	if status.EnclaveId != id {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	return status, nil
}

// The review of a change of the enclave of id, whose name is name, to choice.
func (self *SidecarEnclaves) egressReviewOf(ctx context.Context, id sidecar.Id, name string, choice string) (*sidecar.EnclaveEgressReview, error) {
	if _, err := self.context(); err != nil {
		return nil, err
	}
	review := &sidecar.EnclaveEgressReview{}
	if self.args.local != nil {
		choices, err := self.args.local.EnclaveEgressChoices()
		if err != nil {
			return nil, err
		}
		if review, err = choices.Plan(ctx, id, choice); err != nil {
			return nil, err
		}
	} else {
		request := &sidecarEnclaveChoice[sidecar.EnclaveEgressReview]{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: id, Choice: choice}
		if err := self.ask(ctx, "enclave.egress_plan", request, review); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !review.Matches(name, id, choice) {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	return review, nil
}

// Makes the reviewed change. Its request waits for the person's answer, on this device
// or another. Where they say no nothing is changed (sidecar.ErrSidecarGateDenied).
func (self *SidecarEnclaves) egressChange(ctx context.Context, review *sidecar.EnclaveEgressReview) error {
	if _, err := self.context(); err != nil {
		return err
	}
	if self.args.local != nil {
		choices, err := self.args.local.EnclaveEgressChoices()
		if err != nil {
			return err
		}
		return choices.Change(sidecar.WithPersonStart(ctx, sidecar.SidecarActionEgressChange), *review, sidecar.SidecarActConfirmed, self.askPerson)
	}
	request := &sidecarEnclaveChoice[sidecar.EnclaveEgressReview]{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: review.Target.EnclaveId, Choice: review.Choice, Review: review}
	return self.act(ctx, "enclave.egress", request, &struct{}{})
}
