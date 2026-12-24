//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tuning_source.go -- where a model's page has its tuning from: the
// daemon of a computer with ur, which runs it, or this device's own core, which
// knows the person's settings and runs none.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

type sidecarTuningSource interface {
	// whether a tuning can run where this answers
	runs() bool
	// the model with this name, nil for none
	model(ctx context.Context, name string) (*tuning.ModelView, error)
	// tells the tunings now and after each change, until ctx ends
	watch(ctx context.Context, tell func(status *tuning.StatusView))
	estimate(ctx context.Context, model string) (*tuning.EstimateView, error)
	file(ctx context.Context, id string, withName bool) (*tuning.FileView, error)
	// one act of the person, with params for its method
	act(ctx context.Context, method string, params *tuning.Params) error
	send(ctx context.Context, params *tuning.Params) (*sidecar.SupportSendAnswer, error)
}

type sidecarTuningBackend struct {
	*sidecarNetworkMember
}

func newSidecarTuningSource(owner *Sidecar, api *Api) *sidecarTuningBackend {
	return &sidecarTuningBackend{sidecarNetworkMember: newSidecarNetworkMember(owner, api)}
}

func (self *sidecarTuningBackend) runs() bool {
	return self.remote != nil
}

// Whether name is the model's, with or without an effort after it.
func sidecarTunedModelIs(model string, name string) bool {
	effort, found := strings.CutPrefix(name, model+"-")
	return name == model || found && sidecar.InferEffort(effort).Valid()
}

func (self *sidecarTuningBackend) model(ctx context.Context, name string) (*tuning.ModelView, error) {
	if self.remote != nil {
		views, err := sidecarTuningCall[[]*tuning.ModelView](ctx, self.remote, tuning.MethodModels, false, &tuning.Params{})
		if err != nil {
			return nil, err
		}
		for _, view := range *views {
			if view != nil && sidecarTunedModelIs(view.Model, name) {
				return view, nil
			}
		}
		return nil, nil
	}
	if self.core == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	listing, err := self.core.InferModels(ctx, &sidecar.InferModelsFilter{All: true, Tuned: true}, nil)
	if err != nil {
		return nil, sidecarTuningError(err)
	}
	entry := sidecarModelEntryOf(listing.Entries, name)
	if entry == nil {
		return nil, nil
	}
	view := &tuning.ModelView{Model: entry.Name, Provider: entry.Provider, Tuned: entry.Tuned}
	if entry.Tuned != nil {
		view.Model = entry.Tuned.Model
	} else if model, found := strings.CutSuffix(entry.Name, "-"+string(entry.DefaultEffort)); found {
		view.Model = model
	}
	return view, nil
}

func (self *sidecarTuningBackend) estimate(ctx context.Context, model string) (*tuning.EstimateView, error) {
	view, err := sidecarTuningCall[tuning.EstimateView](ctx, self.remote, tuning.MethodEstimate, false, &tuning.Params{Model: model})
	if err == nil && (view.Subject == nil || view.Estimate == nil) {
		return nil, errSidecarTuningAnswer
	}
	return view, err
}

func (self *sidecarTuningBackend) file(ctx context.Context, id string, withName bool) (*tuning.FileView, error) {
	return sidecarTuningCall[tuning.FileView](ctx, self.remote, tuning.MethodFile, false, &tuning.Params{Id: id, WithName: withName})
}

func (self *sidecarTuningBackend) act(ctx context.Context, method string, params *tuning.Params) error {
	if self.remote == nil && self.core != nil && method == tuning.MethodBack {
		return sidecarTuningError(self.core.SetHarnessTuned(ctx, params.Model, nil, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}))
	}
	if self.remote == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	named := *params
	named.Network = sidecarBackendNetwork(self.remote)
	return sidecarTuningError(self.remote.call(ctx, method, &named, true, nil))
}

func (self *sidecarTuningBackend) send(ctx context.Context, params *tuning.Params) (*sidecar.SupportSendAnswer, error) {
	return sidecarTuningCall[sidecar.SupportSendAnswer](ctx, self.remote, tuning.MethodSend, true, params)
}

var errSidecarTuningAnswer = errors.New("there is no such model or no whole estimate for it")

func sidecarTuningCall[T any](ctx context.Context, remote sidecarBackend, method string, confirmed bool, params *tuning.Params) (*T, error) {
	if remote == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	answer, err := sidecarDaemonCall[T](ctx, remote, method, confirmed, func(network string) any {
		named := *params
		named.Network = network
		return &named
	})
	return answer, sidecarTuningError(err)
}

// What the page tells apart. The rest is a failed read or act.
func sidecarTuningError(err error) error {
	var refusal *sidecarControlError
	switch {
	case errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound:
		// a ur from before the tuning
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarTuningOldUr}
	case errors.Is(err, sidecar.ErrHarnessConfigRefused), errors.Is(err, sidecar.ErrHarnessPersonOnly):
		return &sidecarReadError{state: SidecarReadNotAllowed}
	case errors.Is(err, sidecar.ErrHarnessConfigNoVault):
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	return err
}
