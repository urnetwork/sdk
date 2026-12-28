//go:build !ios_extension && !js && !sidecar_page && !sidecar_http

// QD-2195. A display-only comparison for the T3 create sheet, on this
// device's core or its daemon's (owner decision 1100).
// A connected cloud selection leads to the existing CL1 flow.
package sdk

import (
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
			encoded, err := self.connectedEnclavePrices(request)
			return sidecarCloudComparisonBytes(encoded, err, "Connected cloud prices are unavailable on this device."), nil
		})
		callback.Result(response, err)
	}()
}

// Keep the same visit and key host across both reads. Neither the local
// nor the paired one is substituted for the other when a read fails.
func (self *SidecarCloudSetup) connectedEnclavePrices(request sidecar.CloudPlanArgs) ([]byte, error) {
	if request.Kind == "" || request.Shape == "" || request.Cloud != "" || request.Region != "" || request.DataDiskGiB < 0 {
		return nil, nil
	}
	visit := self.comparisonVisit()
	if visit == nil {
		return nil, nil
	}
	prices, err := visit.EnclaveOffers(self.ctx(), request)
	return sidecarCloudRows(visit, prices, err)
}
