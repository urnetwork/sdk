//go:build !ios_extension && !js

package sdk

// sidecar_compute_plans_launch_source.go -- the prices of the clouds that the person
// connected (sidecar_cloud_connected.go), beside the sellers of T67. The rest of a start
// is in sidecar_enclave_launch_source.go.

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

func (self *sidecarComputePlansCoreSource) cloudsWait() bool {
	return self.core == nil
}

func (self *sidecarComputePlansCoreSource) clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer {
	kind := sidecar.CloudKindAgentsEnclave
	if role == sidecarComputeRoleIndexer {
		kind = sidecar.CloudKindIndexerEnclave
	}
	encoded, err := self.owner.CloudSetup().connectedEnclavePrices(sidecar.CloudPlanArgs{Kind: kind, Shape: shape})
	if err != nil {
		return nil
	}
	return sidecarComputeCloudOffersOf(encoded)
}

// Reads the priced rows. A row with anything more in it is not one this version
// can say all of, so none is shown.
func sidecarComputeCloudOffersOf(encoded []byte) []sidecarComputeCloudOffer {
	if len(encoded) == 0 {
		return nil
	}
	rows := []*sidecar.CloudEnclaveOffer{}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&rows) != nil {
		return nil
	}
	offers := []sidecarComputeCloudOffer{}
	for _, row := range rows {
		if row == nil {
			return nil
		}
		offers = append(offers, sidecarComputeCloudOffer{
			cloud: row.Cloud, regionClaim: row.Region, shape: row.Shape, label: string(row.Label), holder: row.Holder,
			disclosure: row.Disclosure, hourNanoUsd: int64(row.HourNanoUsd),
		})
	}
	return offers
}
