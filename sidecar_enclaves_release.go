//go:build !ios_extension && !js

// One sponsor-only display and an explicit choice of immutable held refs.
// The approval card is a separate decision built by the sponsor's device.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// A paired daemon accepts no supplied approval text or decision.
type sidecarEnclaveRelease struct {
	Network   string                      `json:"network,omitempty"`
	EnclaveId sidecar.Id                  `json:"enclave_id"`
	List      *sidecar.HarnessReleaseList `json:"list,omitempty"`
	Refs      []string                    `json:"refs,omitempty"`
}

// Return metadata and opaque refs without fetching any file contents.
func (self *SidecarEnclaves) Held(name string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.held.plan(name, "", self.heldVersions, nil)
	})
}

// Resolve on the selected network and reject a mismatched inventory.
func (self *SidecarEnclaves) heldVersions(name string, _ string) (*sidecar.HarnessReleaseList, error) {
	ctx, err := self.context()
	if err != nil {
		return nil, err
	}
	id, err := self.resolve(ctx, name)
	if err != nil {
		return nil, err
	}
	list := &sidecar.HarnessReleaseList{}
	if self.args.local != nil {
		controller, err := self.args.local.HarnessRelease()
		if err != nil {
			return nil, err
		}
		list, err = controller.Held(ctx, id)
		if err != nil {
			return nil, err
		}
	} else {
		request := &sidecarEnclaveRelease{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: id}
		if err := self.args.remote.call(ctx, "enclave.held", request, false, list); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !list.Matches(name, id) {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	return list, nil
}

// Consume a personal confirmation of the displayed selection. The JSON
// must be a nonempty array of distinct refs for one verified writer run.
func (self *SidecarEnclaves) Release(name string, refsJson string) error {
	return traceWithError(func() error {
		list := self.held.take(name, "")
		if list == nil {
			return sidecar.ErrEnclaveSettingsConflict
		}
		var refs []string
		if err := json.Unmarshal([]byte(refsJson), &refs); err != nil {
			return sidecar.ErrHarnessHoldUnavailable
		}
		if _, err := list.Select(refs); err != nil {
			return err
		}
		ctx, err := self.context()
		if err != nil {
			return err
		}
		if self.args.local != nil {
			controller, err := self.args.local.HarnessRelease()
			if err != nil {
				return err
			}
			return controller.Release(ctx, list, refs, sidecar.SidecarActConfirmed)
		}
		request := &sidecarEnclaveRelease{Network: sidecarSupportNetwork(self.args.remote), EnclaveId: list.EnclaveId, List: list, Refs: refs}
		// it waits for the person's approval for as long as they take, which the daemon ends with this session alone
		return sidecarCallApart(ctx, self.args.remote, "enclave.release", request, true, &struct{}{})
	})
}
