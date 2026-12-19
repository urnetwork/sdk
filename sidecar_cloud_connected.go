//go:build !ios_extension && !js && !sidecar_page && !sidecar_http

// QD-2195. A display-only comparison for the local T3 create sheet.
// A connected cloud selection leads to the existing CL1 flow.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// Read a machine and disk price without a provider, account selection,
// timing operation or plan. An absent price must be visible to the app.
func (self *SidecarCloudSetup) EnclaveOffers(spec *SidecarCloudSpec, callback SidecarBytesCallback) {
	if callback == nil {
		return
	}
	var request sidecar.CloudPlanArgs
	if spec != nil && spec.Cloud == "" && spec.Region == "" && spec.Services == nil && !spec.Store &&
		(spec.Kind == sidecar.CloudKindIndexerEnclave || spec.Kind == sidecar.CloudKindAgentsEnclave) && spec.Size != "" {
		if disk, err := sidecarCloudDiskGiB(spec.DiskByteCount); err == nil && disk >= 0 {
			request = sidecar.CloudPlanArgs{Kind: spec.Kind, Shape: spec.Size, DataDiskGiB: disk}
		}
	}
	go func() {
		response, err := traceWithReturnError(func() (*SidecarBytes, error) {
			encoded := self.connectedEnclavePrices(request)
			if len(encoded) == 0 {
				return &SidecarBytes{Code: sidecar.CloudCodeNotOffered, Message: "Connected cloud prices are unavailable on this device."}, nil
			}
			return &SidecarBytes{Ok: true, Data: encoded}, nil
		})
		callback.Result(response, err)
	}()
}

// Keep the same local visit and key host across both reads. A paired
// connection cannot be substituted, even when the first read fails.
func (self *SidecarCloudSetup) connectedEnclavePrices(request sidecar.CloudPlanArgs) []byte {
	if self == nil || self.owner == nil || self.args == nil || self.args.local == nil || self.args.remote != nil ||
		request.Kind == "" || request.Shape == "" || request.Cloud != "" || request.Region != "" || request.DataDiskGiB < 0 {
		return nil
	}
	ctx := self.ctx()
	local := self.args.local
	if self.owner.Core() != local || ctx.Err() != nil {
		return nil
	}
	wizard := self.registeredRegionWizard()
	if wizard == nil {
		return nil
	}
	prices, err := wizard.EnclaveOffers(ctx, request)
	if err != nil || len(prices) == 0 {
		return nil
	}
	encoded, err := json.Marshal(prices)
	if err != nil || ctx.Err() != nil || self.owner.Core() != local {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closed || self.wizard != wizard {
		return nil
	}
	return encoded
}
