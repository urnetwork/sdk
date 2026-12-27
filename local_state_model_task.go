//go:build !sidecar_page

package sdk

// The type of task whose models the person looked at last, which their own model picker opens on (SetTask). No model, program
// or prompt is ever in it. It belongs to the account, so a sign-out removes it with the account's other settings.

import (
	"os"
	"path/filepath"
)

const modelTaskFileName = ".model_task"

func (self *LocalState) modelTask() string {
	data, err := os.ReadFile(filepath.Join(self.localStorageDir, modelTaskFileName))
	if err != nil {
		return ""
	}
	return string(data)
}

// Dropped while the space is signed out, as SetProvideNetworkMode.
func (self *LocalState) setModelTask(task string) error {
	return self.writeSignedIn(func() error {
		return self.writePreferenceBytesWithLock(modelTaskFileName, []byte(task))
	})
}

// "" for none, and where this Api keeps nothing. It is the store of the notice that was closed, the account's settings.
func (self *Api) lastModelTask() string {
	if localState := self.getClosedOtherPlanNoticeStore(); localState != nil {
		return localState.modelTask()
	}
	return ""
}

func (self *Api) keepModelTask(task string) {
	if localState := self.getClosedOtherPlanNoticeStore(); localState != nil {
		// the picker opens on chat then
		_ = localState.setModelTask(task)
	}
}
