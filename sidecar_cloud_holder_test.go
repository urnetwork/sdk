//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// The card of a machine in the person's cloud says what the wizard said of it, the label and the holder together, and
// neither where the wizard said neither: a machine whose evidence no device has verified has nobody named (D-TEE-2). It
// offers an image update where the wizard does, and nowhere else. One whose last update was refused still runs, the
// refusal beside its state.
func TestSidecarCloudMachineShowsItsHolderWithItsLabel(t *testing.T) {
	verified, unverified := sidecar.NewId(), sidecar.NewId()
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		asked := &sidecarControlCloudStackParams{}
		if err := json.Unmarshal(params, asked); err != nil {
			return nil, err
		}
		if method != sidecarControlMethodCloudStatus || confirmed || asked.StackId == nil {
			return nil, errors.New("a card needs a status read alone")
		}
		status := &sidecar.CloudStackStatus{StackId: *asked.StackId, Record: &sidecar.CloudStackRecord{
			StackId: *asked.StackId, Cloud: sidecar.CloudGcp, Kind: sidecar.CloudKindAgentsEnclave, Region: "us-central1", Step: sidecar.CloudStepEnroll,
		}}
		if *asked.StackId == verified {
			status.Record.Step, status.Label, status.Holder = sidecar.CloudStepDesignate, sidecar.ComputeLabelA1, "Google Cloud"
			status.Update = true
			status.Code, status.Message = sidecar.CloudCodeDenied, "synthetic refusal"
			status.Vm = &sidecar.CloudVmStatus{State: "running"}
		}
		return status, nil
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	defer setup.close()
	for stackId, want := range map[sidecar.Id][2]string{verified: {string(sidecar.ComputeLabelA1), "Google Cloud"}, unverified: {}} {
		callback, answered := testCloudCallback[*SidecarCloudResource](t)
		setup.Resource(sidecarIdOfValue(stackId), connect.ApiCallback[*SidecarCloudResource](callback))
		resource, err := answered()
		if err != nil || resource == nil || resource.Region != "us-central1" || resource.Label != want[0] || resource.Holder != want[1] {
			t.Errorf("the card reads %+v, %v, wanted %q held by %q", resource, err, want[0], want[1])
		}
		if resource != nil && resource.UpdateOffered != (stackId == verified) {
			t.Errorf("the card of %s offers an update: %t", stackId, resource.UpdateOffered)
		}
		if resource != nil && stackId == verified && (resource.State != sidecarCloudStateRunning || resource.Code != sidecar.CloudCodeDenied || resource.Message == "") {
			t.Errorf("the card after a refused update reads %+v", resource)
		}
	}
}
