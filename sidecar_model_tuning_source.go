//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tuning_source.go -- where the tuning's pages have their tunings
// from: the daemon of a computer with ur, the app itself where it hosts its own
// Sidecar, as ur.io's page does too (sidecar_tuning_here.go), another computer of
// the person (sidecar_tuning_there.go), or the core alone, which knows the
// person's settings and runs none.

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

type sidecarTuningSource interface {
	// whether a tuning can run where this answers, and whether it pauses there
	// while the person is out of the app
	runs() bool
	pausesAway() bool
	// every model, those that can't be tuned too
	models(ctx context.Context) ([]*tuning.ModelView, error)
	// the model with this name, nil for none
	model(ctx context.Context, name string) (*tuning.ModelView, error)
	// tells the tunings now and after each change, until ctx ends, and nil once
	// another computer that has them doesn't answer
	watch(ctx context.Context, tell func(status *tuning.StatusView))
	estimate(ctx context.Context, model string) (*tuning.EstimateView, error)
	file(ctx context.Context, id string, withName bool) (*tuning.FileView, error)
	// one act of the person, with params for its method
	act(ctx context.Context, method string, params *tuning.Params) error
	send(ctx context.Context, params *tuning.Params) (*sidecar.SupportSendAnswer, error)
	// the person asks again for what a source has refused by itself since
	again()
}

type sidecarTuningBackend struct {
	*sidecarNetworkMember
	// the app's own, nil where a daemon runs them or nothing does
	here *sidecarTuningHere
}

func newSidecarTuningSource(owner *Sidecar, api *Api) *sidecarTuningBackend {
	source := &sidecarTuningBackend{sidecarNetworkMember: newSidecarNetworkMember(owner, api)}
	if source.remote == nil && source.core != nil {
		source.here = owner.tuningHere()
	}
	return source
}

func (self *sidecarTuningBackend) runs() bool {
	return self.remote != nil || self.here != nil
}

func (self *sidecarTuningBackend) pausesAway() bool {
	return self.here != nil && self.here.pauses
}

// Whether name is the model's, with or without an effort after it.
func sidecarTunedModelIs(model string, name string) bool {
	effort, found := strings.CutPrefix(name, model+"-")
	return name == model || found && sidecar.InferEffort(effort).Valid()
}

func (self *sidecarTuningBackend) models(ctx context.Context) ([]*tuning.ModelView, error) {
	if self.runs() || self.core == nil {
		views, err := sidecarTuningCall[[]*tuning.ModelView](ctx, self, tuning.MethodModels, false, &tuning.Params{})
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(*views, func(view *tuning.ModelView) bool { return view == nil }), nil
	}
	listing, err := self.core.InferModels(ctx, &sidecar.InferModelsFilter{All: true, Tuned: true}, nil)
	if err != nil {
		return nil, sidecarTuningError(err)
	}
	views := []*tuning.ModelView{}
	for _, entry := range listing.Entries {
		if entry == nil {
			continue
		}
		view := &tuning.ModelView{Model: entry.Name, Provider: entry.Provider, Tuned: entry.Tuned}
		if entry.Tuned != nil {
			view.Model = entry.Tuned.Model
		} else if model, found := strings.CutSuffix(entry.Name, "-"+string(entry.DefaultEffort)); found {
			view.Model = model
		}
		views = append(views, view)
	}
	return views, nil
}

func (self *sidecarTuningBackend) model(ctx context.Context, name string) (*tuning.ModelView, error) {
	views, err := self.models(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarTunedModelIn(views, name), nil
}

func (self *sidecarTuningBackend) again() {}

// The one of views that has this name, with or without an effort, nil for none.
func sidecarTunedModelIn(views []*tuning.ModelView, name string) *tuning.ModelView {
	if i := slices.IndexFunc(views, func(view *tuning.ModelView) bool { return sidecarTunedModelIs(view.Model, name) }); 0 <= i {
		return views[i]
	}
	return nil
}

func (self *sidecarTuningBackend) estimate(ctx context.Context, model string) (*tuning.EstimateView, error) {
	view, err := sidecarTuningCall[tuning.EstimateView](ctx, self, tuning.MethodEstimate, false, &tuning.Params{Model: model})
	if err == nil && (view.Subject == nil || view.Estimate == nil) {
		return nil, errSidecarTuningAnswer
	}
	return view, err
}

func (self *sidecarTuningBackend) file(ctx context.Context, id string, withName bool) (*tuning.FileView, error) {
	return sidecarTuningCall[tuning.FileView](ctx, self, tuning.MethodFile, false, &tuning.Params{Id: id, WithName: withName})
}

func (self *sidecarTuningBackend) act(ctx context.Context, method string, params *tuning.Params) error {
	switch {
	case self.here != nil:
		_, err := self.here.call(ctx, method, params)
		return sidecarTuningError(err)
	case self.remote != nil:
		named := *params
		named.Network = sidecarBackendNetwork(self.remote)
		return sidecarTuningError(self.remote.call(ctx, method, &named, true, nil))
	case self.core != nil && method == tuning.MethodUse && params.Row != nil:
		return sidecarTuningError(self.core.SetHarnessTunedElsewhere(ctx, params.Model, params.Row, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}))
	case self.core != nil && method == tuning.MethodBack:
		return sidecarTuningError(self.core.SetHarnessTuned(ctx, params.Model, nil, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}))
	}
	return &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarTuningBackend) send(ctx context.Context, params *tuning.Params) (*sidecar.SupportSendAnswer, error) {
	return sidecarTuningCall[sidecar.SupportSendAnswer](ctx, self, tuning.MethodSend, true, params)
}

var errSidecarTuningAnswer = errors.New("there is no such model or no whole estimate for it")

// One method's answer, from the daemon or from this app.
func sidecarTuningCall[T any](ctx context.Context, source *sidecarTuningBackend, method string, confirmed bool, params *tuning.Params) (*T, error) {
	switch {
	case source.here != nil:
		answer, err := source.here.call(ctx, method, params)
		if err != nil {
			return nil, sidecarTuningError(err)
		}
		switch answer := answer.(type) {
		case *T:
			return answer, nil
		case T:
			return &answer, nil
		}
		return nil, errSidecarTuningAnswer
	case source.remote != nil:
		answer, err := sidecarDaemonCall[T](ctx, source.remote, method, confirmed, func(network string) any {
			named := *params
			named.Network = network
			return &named
		})
		return answer, sidecarTuningError(err)
	}
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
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
		// or one that is only on its way, as the cause says
		return &sidecarReadError{state: SidecarReadUnavailable, cause: err}
	}
	return err
}
