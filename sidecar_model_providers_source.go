//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_providers_source.go -- the providers' page over the compute
// client: in process or through the daemon (sidecar_compute_providers.go), and on
// ur.io in the page's core (sidecar_model_providers_source_page.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Bound to the network the Sidecar was enrolled in when the page opened.
type sidecarModelProvidersCoreSource struct {
	*sidecarNetworkMember
	calls sidecarModelProvidersCalls
}

// What the source calls. An error is the core's or the daemon's own.
type sidecarModelProvidersCalls interface {
	overrunsView(ctx context.Context, cursor string) (*sidecar.ComputeOverrunsView, error)
	answerOverrun(ctx context.Context, decision sidecar.ComputeProviderDecision) error
	// Calls changed when what a provider charged may have changed.
	listenProviders(changed func()) Sub
}

func newSidecarModelProvidersSource(owner *Sidecar, api *Api) sidecarModelProvidersSource {
	return &sidecarModelProvidersCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api), calls: newSidecarModelProvidersCalls(owner)}
}

func (self *sidecarModelProvidersCoreSource) providers(ctx context.Context) (*sidecarModelProviders, error) {
	view, err := self.view(ctx, "")
	if err != nil {
		return nil, err
	}
	providers, err := sidecarModelProvidersOfView(view)
	if err != nil {
		return nil, err
	}
	tierIds := self.modelTierIds(ctx)
	for i := range providers.providers {
		provider := &providers.providers[i]
		provider.tierId = tierIds.of(sidecarModelTierFamilyProvider, provider.provider)
	}
	return providers, nil
}

func (self *sidecarModelProvidersCoreSource) overruns(ctx context.Context, cursor string) (*sidecarComputeAnswer[SidecarModelOverrunRow], error) {
	view, err := self.view(ctx, cursor)
	if err != nil {
		return nil, err
	}
	return &sidecarComputeAnswer[SidecarModelOverrunRow]{rows: sidecarModelOverrunsOf(view.Overruns), nextCursor: view.NextCursor}, nil
}

func (self *sidecarModelProvidersCoreSource) view(ctx context.Context, cursor string) (*sidecar.ComputeOverrunsView, error) {
	view, err := self.calls.overrunsView(ctx, cursor)
	if errors.Is(err, sidecar.ErrComputeProviderChoice) {
		// a tagged, delegated or suspended device reads none of it
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	if err != nil {
		return nil, sidecarComputePlansReadError(err)
	}
	return view, nil
}

// Only a whole answer is shown: a provider in a state that this build does not
// know is none of the others.
func sidecarModelProvidersOfView(view *sidecar.ComputeOverrunsView) (*sidecarModelProviders, error) {
	overruns := sidecarModelOverrunsOf(view.Overruns)
	providers := &sidecarModelProviders{canAnswer: view.CanAnswer}
	seen := map[string]bool{}
	for _, status := range view.Providers {
		if status == nil || status.Provider == "" || seen[status.Provider] || status.Revision < 0 || status.Count < 0 || status.OverrunNanoUsd < 0 {
			return nil, errSidecarComputeRequest
		}
		seen[status.Provider] = true
		switch status.State {
		case SidecarModelProviderInUse, SidecarModelProviderKept, SidecarModelProviderPaused, SidecarModelProviderStopped:
		default:
			return nil, errSidecarComputeRequest
		}
		if (status.State == SidecarModelProviderPaused) && !status.Open || status.Open && (status.State == SidecarModelProviderKept || status.State == SidecarModelProviderStopped) {
			return nil, errSidecarComputeRequest
		}
		provider := sidecarModelProvider{
			provider: status.Provider, name: sidecarShownText(sidecarModelProviderName(status.Provider)), state: status.State, open: status.Open,
			revision: status.Revision, overrunCount: status.Count, overrunNanoUsd: status.OverrunNanoUsd, sinceAnswer: status.SinceAnswer,
			answerMillis: status.AnswerTimeMs, answeredBy: sidecarComputePlainNameOf(status.AnsweredByName),
		}
		if view.CanAnswer && status.State != SidecarModelProviderStopped && status.StopPreview.Complete(status.Provider) {
			provider.stop = &sidecarModelProviderStop{policyRevision: status.StopPreview.PolicyRevision}
			for _, move := range status.StopPreview.Moves {
				next := sidecarModelProviderMove{model: sidecarModelNameAndEffort(nil, move.Model)}
				if move.Destination != nil {
					next.provider, next.providerName = *move.Destination, sidecarShownText(sidecarModelProviderName(*move.Destination))
				}
				provider.stop.moves = append(provider.stop.moves, next)
			}
		}
		for _, overrun := range overruns {
			if overrun.Provider == status.Provider && (provider.latest == nil || provider.latest.SettleMillis < overrun.SettleMillis) {
				provider.latest = overrun
			}
		}
		providers.providers = append(providers.providers, provider)
	}
	for _, name := range view.VerifiedHardware {
		if name := sidecarShownText(name); name != "" {
			providers.verified = append(providers.verified, name)
		}
	}
	return providers, nil
}

func sidecarModelOverrunsOf(items []*sidecar.ComputeOverrunItem) []*SidecarModelOverrunRow {
	rows := []*SidecarModelOverrunRow{}
	for _, item := range items {
		if item == nil || item.AmountNanoUsd < item.OverrunNanoUsd {
			continue
		}
		row := &SidecarModelOverrunRow{
			Key: item.ChargeId.String(), Provider: item.ProviderSlug, SettleMillis: item.SettleTimeMs,
			AmountNanoUsd: item.AmountNanoUsd, OverrunNanoUsd: item.OverrunNanoUsd, LeftNanoUsd: item.AmountNanoUsd - item.OverrunNanoUsd,
			Budget: item.BindingBudget, AgentName: sidecarComputePlainNameOf(item.AgentName), Model: sidecarModelNameAndEffort(nil, item.CatalogId),
		}
		if item.DeclaredId != item.CatalogId {
			row.AskedModel = sidecarModelNameAndEffort(nil, item.DeclaredId)
		}
		rows = append(rows, row)
	}
	return rows
}

// The name only when nothing about it is in doubt, "" for the rest: a question
// about money names nobody that this device can't vouch for.
func sidecarComputePlainNameOf(name *sidecar.ComputeDisplayName) string {
	if name == nil || name.Trust != sidecar.ComputeNamePlain {
		return ""
	}
	return sidecarShownText(name.Text)
}

func (self *sidecarModelProvidersCoreSource) answer(ctx context.Context, answer sidecarModelProviderAnswer) error {
	err := self.calls.answerOverrun(ctx, sidecar.ComputeProviderDecision{
		Provider: answer.provider, Answer: answer.answer, Revision: answer.revision, PolicyRevision: answer.policyRevision,
	})
	if errors.Is(err, sidecar.ErrComputeProviderChoice) {
		return &sidecarComputeActError{id: SidecarModelProviderErrorChanged, refused: true}
	}
	// ur.io's page asks for the browser's own key before a stop or a resume, and nothing was sent without it
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return &sidecarComputeActError{id: reason, refused: true}
	}
	return sidecarComputePlansActError(err, true)
}

func (self *sidecarModelProvidersCoreSource) listen(changed func(), overrun func(provider string)) Sub {
	listening := &sidecarModelProvidersListening{source: self, overrun: overrun}
	computeSub := self.calls.listenProviders(changed)
	eventSub := self.owner.AddEventListener(listening)
	return newSub(func() {
		computeSub.Close()
		eventSub.Close()
	})
}

type sidecarModelProvidersListening struct {
	source  *sidecarModelProvidersCoreSource
	overrun func(provider string)
}

func (self *sidecarModelProvidersListening) SidecarEventReceived(event *SidecarEvent) {
	// an event names the provider alone. Nothing of another enrollment counts
	if event.Kind == string(sidecar.SidecarEventComputeOverrun) && 0 < event.Generation && event.Generation == self.source.generation() {
		self.overrun(event.Outcome)
	}
}
