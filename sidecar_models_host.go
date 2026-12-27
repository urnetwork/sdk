//go:build !ios_extension && !js

package sdk

// sidecar_models_host.go -- the model files and the programs of an app's build,
// through Models() and Programs(), whose listeners hear what a screen changed.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type sidecarAppModelsHost struct {
	owner  *Sidecar
	models *SidecarModels
}

func newSidecarModelsHost(owner *Sidecar) sidecarModelsHost {
	return &sidecarAppModelsHost{owner: owner, models: owner.Models()}
}

func (self *sidecarAppModelsHost) pulls() []*sidecar.InferPullStatus {
	return self.models.pullStatuses()
}

func (self *sidecarAppModelsHost) pull(name string) error {
	return self.models.Pull(name, nil)
}

func (self *sidecarAppModelsHost) remove(name string) error {
	return self.models.Remove(name)
}

func (self *sidecarAppModelsHost) setProgramPick(programId string, version string, task string, id string, acknowledged bool) error {
	return self.owner.Programs().SetPick(programId, version, task, id, acknowledged)
}

func (self *sidecarAppModelsHost) changed() {
	self.models.changed()
}

func (self *sidecarAppModelsHost) listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub {
	changeId := self.models.changeCallbacks.Add(changed)
	pullId := self.models.pullCallbacks.Add(pulled)
	return newSub(func() {
		self.models.changeCallbacks.Remove(changeId)
		self.models.pullCallbacks.Remove(pullId)
	})
}

// What this device can go on with at a limit, by its own list of models: to wait or to ask the company again where
// that can't be read.
func (self *SidecarPlans) limitChoices() []string {
	models := newSidecarModels(self.args)
	defer models.close()
	defer context.AfterFunc(self.ctx, models.close)()
	listing, _, err := models.listing()
	if err != nil {
		return []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry}
	}
	return listing.PlanLimitChoices()
}
