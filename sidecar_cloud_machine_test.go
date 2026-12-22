//go:build !ios_extension && !js

// Make a synthetic paired wizard offer both kinds of confidential VM.
package sdk

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The app preserves the actual family and shows the label the wizard's policy gives, never one of its own.
func TestWizardListsAmdFirst(t *testing.T) {
	spec := testCloudSpec()
	spec.Kind = sidecar.CloudKindAgentsEnclave
	daemon := newTestCloudDaemon(func(method string, params json.RawMessage, confirmed bool) (any, error) {
		if confirmed {
			return nil, errors.New("unexpected confirmation")
		}
		switch method {
		case sidecarControlMethodCloudClouds:
			return []*sidecar.CloudOffer{{Cloud: sidecar.CloudGcp, Kinds: []string{spec.Kind}, Shapes: []string{"cpu-4", "cpu-2"},
				MachineTypes: map[string]string{"cpu-4": "c3-standard-4", "cpu-2": "n2d-standard-2"}}}, nil
		case sidecarControlMethodCloudPlan:
			return &sidecar.CloudPlan{Cloud: spec.Cloud, Kind: spec.Kind, Shape: spec.Size, Region: spec.Region, MachineType: "n2d-standard-2", DataDiskGiB: 20,
				Label: sidecar.ComputeLabelAp, Holder: "Google Cloud", Disclosure: "a synthetic line"}, nil
		}
		return nil, errors.New("unexpected action")
	})
	setup := newSidecarCloudSetup(&sidecarComputeArgs{remote: daemon}, nil)
	raw, err := setup.clouds()
	if err != nil {
		t.Fatal(err)
	}
	var offers []*sidecar.CloudOffer
	if err := json.Unmarshal(raw, &offers); err != nil || len(offers) != 1 || !slices.Equal(offers[0].Shapes, []string{"cpu-2", "cpu-4"}) {
		t.Fatal("machine order", string(raw), err)
	}
	plan := testCloudPlan(t, setup, spec)
	if plan.Confidential != "sev-snp" || plan.MachineType != "n2d-standard-2" || plan.Label != string(sidecar.ComputeLabelAp) ||
		plan.Holder != "Google Cloud" || plan.Disclosure != "a synthetic line" {
		t.Fatal(plan)
	}
}
