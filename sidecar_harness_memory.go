//go:build !ios_extension && !js

// Private member memory for Settings. Local and daemon calls return the
// same versioned JSON view, and every mutation uses the selected vault.
package sdk

import "github.com/urnetwork/sidecar"

// Lists remembered tasks and preferences, including the original run and
// message id, and whether recording and recall are disabled.
func (self *SidecarHarness) Memory() (string, error) {
	return traceWithReturnError(func() (string, error) { return self.memory(nil) })
}

// Applies a person's confirmed edit or Undo to the version returned by
// Memory. A successful change answers the replacement view.
func (self *SidecarHarness) EditMemory(editJson string, confirmed bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if !confirmed {
			return "", sidecar.ErrHarnessPersonOnly
		}
		edit := &sidecar.HarnessMemoryEdit{}
		if err := sidecarComputeDecode(editJson, edit); err != nil || edit.Vault == (sidecar.Id{}) {
			return "", errSidecarHarnessRequest
		}
		return self.memory(edit)
	})
}

// A remote response is not reusable after a network rebind.
func (self *SidecarHarness) memory(edit *sidecar.HarnessMemoryEdit) (string, error) {
	if self.args == nil {
		return "", errSidecarHarnessNoCore
	}
	if local := self.args.local; local != nil {
		var view *sidecar.HarnessMemory
		var err error
		if edit == nil {
			view, err = local.HarnessMemory(self.ctx())
		} else {
			view, err = local.EditHarnessMemory(self.ctx(), &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}, edit)
		}
		if err != nil {
			return "", err
		}
		return sidecarHarnessJson(view)
	}
	if self.args.remote == nil {
		return "", errSidecarHarnessNoCore
	}
	network := self.network()
	params := &sidecar.HarnessMemoryParams{Network: network, Edit: edit}
	view := &sidecar.HarnessMemory{}
	if err := self.remote().call(self.ctx(), sidecar.HarnessDaemonMethodMemory, params, true, view); err != nil {
		return "", err
	}
	if network != self.network() {
		return "", errSidecarHarnessSearchNetworkChanged
	}
	return sidecarHarnessJson(view)
}
