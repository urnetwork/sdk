//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_models_host_js.go -- a browser keeps no model files. The programs are
// those of the page Worker's core. Its own screens hear of a change of the
// settings.

import (
	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

type sidecarPageModelsHost struct {
	owner *Sidecar
}

// One Worker has one core, whose screens share this.
var sidecarPageModelsChanged = connect.NewCallbackList[func()]()

var errSidecarPageModels = &sidecarReadError{state: SidecarReadUnavailable}

func newSidecarModelsHost(owner *Sidecar) sidecarModelsHost {
	return &sidecarPageModelsHost{owner: owner}
}

func (self *sidecarPageModelsHost) pulls() []*sidecar.InferPullStatus {
	return nil
}

func (self *sidecarPageModelsHost) pull(name string) error {
	return errSidecarPageModels
}

func (self *sidecarPageModelsHost) remove(name string) error {
	return errSidecarPageModels
}

func (self *sidecarPageModelsHost) setProgramPick(programId string, version string, task string, id string, acknowledged bool) error {
	return self.owner.Programs().SetPick(programId, version, task, id, acknowledged)
}

func (self *sidecarPageModelsHost) changed() {
	for _, changed := range sidecarPageModelsChanged.Get() {
		connect.HandleError(changed)
	}
}

func (self *sidecarPageModelsHost) listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub {
	changeId := sidecarPageModelsChanged.Add(changed)
	return newSub(func() {
		sidecarPageModelsChanged.Remove(changeId)
	})
}

// What this browser can go on with at a limit, by the list of models of the core in the page's Worker: to wait or
// to ask the company again where that can't be read.
func (self *SidecarPlans) limitChoices() []string {
	if self.args.local == nil {
		return []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry}
	}
	listing, err := self.args.local.InferModels(self.ctx, nil, nil)
	if err != nil {
		return []string{sidecar.PlanLimitWait, sidecar.PlanLimitRetry}
	}
	return listing.PlanLimitChoices()
}
