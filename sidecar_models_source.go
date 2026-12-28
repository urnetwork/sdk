//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_models_source.go -- the model screens' source: the catalog of a task
// type and the person's models settings, from the core in this process or
// through its daemon. What only an app's build has is behind sidecarModelsHost.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The files of this device's models, the programs, and who hears of a change.
type sidecarModelsHost interface {
	pulls() []*sidecar.InferPullStatus
	pull(name string) error
	remove(name string) error
	setProgramPick(programId string, version string, task string, id string, acknowledged bool) error
	// tells every screen that the settings changed
	changed()
	listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub
}

type sidecarModelsSource struct {
	*sidecarNetworkMember
	host sidecarModelsHost
	// nil for none
	api *Api
}

func newSidecarModelsSource(owner *Sidecar, api *Api) *sidecarModelsSource {
	return &sidecarModelsSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api), host: newSidecarModelsHost(owner), api: api}
}

// See sidecarModelTaskKeeper.
func (self *sidecarModelsSource) lastTask() string {
	if self.api == nil {
		return ""
	}
	return self.api.lastModelTask()
}

func (self *sidecarModelsSource) keepTask(task string) {
	if self.api != nil {
		self.api.keepModelTask(task)
	}
}

func (self *sidecarModelsSource) models(ctx context.Context, task string) (*sidecar.InferModelsListing, error) {
	if self.core == nil && self.remote == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return sidecarModelsOfTask(ctx, self.core, self.remote, task)
}

func (self *sidecarModelsSource) settings(ctx context.Context) (*sidecar.InferModelsSettings, error) {
	if self.core == nil && self.remote == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	return sidecarModelsSettingsOf(ctx, self.core, self.remote)
}

// The daemon's answer to models.egresses.
type sidecarModelsExitsReply struct {
	Choices []sidecar.ModelEgressChoice `json:"choices"`
}

func (self *sidecarModelsSource) exits(ctx context.Context) ([]sidecar.ModelEgressChoice, error) {
	if self.core == nil && self.remote == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	if self.remote == nil {
		return self.core.ModelEgresses()
	}
	reply, err := sidecarDaemonCall[sidecarModelsExitsReply](ctx, self.remote, sidecarControlMethodModelsEgresses, false, func(network string) any {
		return &sidecarControlModelsParams{Network: network}
	})
	if err != nil {
		return nil, err
	}
	return reply.Choices, nil
}

// This device's own measurements, which a daemon does not tell. Without them
// the models show without their share.
func (self *sidecarModelsSource) cacheShares(ctx context.Context) []*sidecar.InferCacheShare {
	if self.core == nil || self.remote != nil {
		return nil
	}
	shares, err := self.core.InferCacheShares()
	if err != nil {
		return nil
	}
	return shares
}

func (self *sidecarModelsSource) set(ctx context.Context, change *sidecar.InferModelsChange) error {
	if err := sidecarCheckModelsChange(change); err != nil {
		return err
	}
	if self.core == nil && self.remote == nil {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	if err := sidecarSetModels(ctx, self.core, self.remote, change); err != nil {
		return err
	}
	self.host.changed()
	return nil
}

func (self *sidecarModelsSource) setProgramPick(ctx context.Context, scope *sidecarModelScope, task string, id string, acknowledged bool) error {
	return self.host.setProgramPick(scope.programId, scope.programVersion, task, id, acknowledged)
}

func (self *sidecarModelsSource) pulls() []*sidecar.InferPullStatus {
	return self.host.pulls()
}

func (self *sidecarModelsSource) pull(ctx context.Context, name string) error {
	return self.host.pull(name)
}

func (self *sidecarModelsSource) remove(ctx context.Context, name string) error {
	return self.host.remove(name)
}

func (self *sidecarModelsSource) listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub {
	return self.host.listen(changed, pulled)
}
