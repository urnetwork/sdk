//go:build !ios_extension && !js && !sidecar_page && !sidecar_http

// CL5, QD-2178. A regional price and timing read cannot become a plan.
// No daemon operation, credential, invite or change to CL1 is involved.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Compare regions only on the device the person asked to compare from.
// The app explains the selected cloud will see a connection first.
func (self *SidecarCloudSetup) Regions(spec *SidecarCloudSpec, callback SidecarBytesCallback) {
	if callback == nil {
		return
	}
	var requested SidecarCloudSpec
	if spec != nil && !spec.Store && (spec.Services == nil || spec.Services.Len() == 0) {
		requested = *spec
		requested.Services = nil
	}
	go func() {
		reply, err := traceWithReturnError(func() (*SidecarBytes, error) {
			data := self.regionPrices(requested)
			if len(data) == 0 {
				return &SidecarBytes{Code: sidecar.CloudCodeNotOffered, Message: "Regional prices and times are unavailable on this device."}, nil
			}
			return &SidecarBytes{Ok: true, Data: data}, nil
		})
		callback.Result(reply, err)
	}()
}

// Make a read-only visit through this device's registered adapter.
// No cached timing, key, plan or account results from the request.
func (self *SidecarCloudSetup) regionPrices(spec SidecarCloudSpec) []byte {
	if self == nil || self.owner == nil || self.args == nil || self.args.local == nil || self.args.remote != nil ||
		spec.Region != "" || spec.Size == "" || spec.Cloud != sidecar.CloudAws || spec.Kind != sidecar.CloudKindAgentsEnclave && spec.Kind != sidecar.CloudKindIndexerEnclave {
		return nil
	}
	local := self.args.local
	ctx := self.ctx()
	var bound *sidecar.CloudWizard
	valid := func() bool {
		if self.owner.Core() != local || ctx.Err() != nil {
			return false
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return !self.closed && (bound == nil || self.wizard == bound)
	}
	disk, err := sidecarCloudDiskGiB(spec.DiskByteCount)
	if err != nil || !valid() {
		return nil
	}
	if sidecarCloudAdapterFactories[spec.Cloud] == nil {
		return nil
	}
	wizard := self.registeredRegionWizard()
	bound = wizard
	if wizard == nil || !valid() {
		return nil
	}
	regions, err := wizard.Regions(ctx, sidecar.CloudPlanArgs{Cloud: spec.Cloud, Kind: spec.Kind, Shape: spec.Size, DataDiskGiB: disk})
	if err != nil || len(regions) == 0 {
		return nil
	}
	data, err := json.Marshal(regions)
	if err != nil || !valid() {
		return nil
	}
	return data
}

// A registered adapter must come from this same visit. Never retry a
// refused local setup with a different credential source or a daemon.
func (self *SidecarCloudSetup) registeredRegionWizard() *sidecar.CloudWizard {
	wizard, remote, err := self.backend()
	if err != nil || remote != nil {
		return nil
	}
	return wizard
}
