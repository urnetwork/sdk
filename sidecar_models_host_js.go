//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_models_host_js.go -- a browser keeps no model files, and its page
// Worker edits no program. Its own screens hear of a change of the settings.

import (
	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

type sidecarPageModelsHost struct {
	changeCallbacks *connect.CallbackList[func()]
}

// One Worker has one core, whose screens share this.
var sidecarPageModels = &sidecarPageModelsHost{changeCallbacks: connect.NewCallbackList[func()]()}

var errSidecarPageModels = &sidecarReadError{state: SidecarReadUnavailable}

func newSidecarModelsHost(owner *Sidecar) sidecarModelsHost {
	return sidecarPageModels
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
	return errSidecarPageModels
}

func (self *sidecarPageModelsHost) changed() {
	for _, changed := range self.changeCallbacks.Get() {
		connect.HandleError(changed)
	}
}

func (self *sidecarPageModelsHost) listen(changed func(), pulled func(status *sidecar.InferPullStatus)) Sub {
	changeId := self.changeCallbacks.Add(changed)
	return newSub(func() {
		self.changeCallbacks.Remove(changeId)
	})
}
