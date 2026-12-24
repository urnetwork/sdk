//go:build !ios_extension && !js && !ios && !android && !sidecar_page && !sidecar_http

// Verify that an unproved cloud or a remote visit cannot synthesize
// timings, issue a plan or turn into a daemon call.
package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// Neither a missing release price nor the existing global catalog API
// gives this device a usable regional reading.
func TestSidecarCloudRegionsUnavailable(t *testing.T) {
	local := newTestEnrolledSidecar(t)
	setup := local.CloudSetup()
	factories := len(sidecarCloudAdapterFactories)
	remote := newTestCloudDaemon(func(string, json.RawMessage, bool) (any, error) {
		return nil, errSidecarCloudRequest
	})
	paired := newSidecarCloudSetup(&sidecarComputeArgs{remote: remote}, local)
	spec := SidecarCloudSpec{Cloud: sidecar.CloudAws, Kind: sidecar.CloudKindAgentsEnclave, Size: "unlisted-test-shape"}
	check := func(cloud *SidecarCloudSetup, request *SidecarCloudSpec) {
		t.Helper()
		callback, answer := testCloudCallback[*SidecarBytes](t)
		cloud.Regions(request, callback)
		reply, err := answer()
		if err != nil || reply == nil || reply.Ok || reply.Code != sidecar.CloudCodeNotOffered || len(reply.Data) != 0 || reply.Message == "" {
			t.Fatal(reply, err)
		}
	}
	check(paired, &spec)
	check(setup, nil)
	check(setup, &spec)
	spec.Cloud = sidecar.CloudGcp
	check(setup, &spec)
	spec.Cloud = sidecar.CloudAws
	spec.Region = "us-east-2"
	check(setup, &spec)
	spec.Region = ""
	spec.Store = true
	check(setup, &spec)
	spec.Store = false
	spec.DiskByteCount = -1
	check(setup, &spec)
	spec.DiskByteCount = 0
	setup.close()
	check(setup, &spec)
	if len(remote.methods()) != 0 || len(paired.plans) > 0 || len(setup.plans) > 0 || len(sidecarCloudAdapterFactories) != factories {
		t.Fatal("changed setup", remote.methods())
	}
}

// Registration must reuse the local wizard and cannot hide a closed
// visit or consult a paired daemon in place of the current device.
func TestSidecarCloudRegionsBoundWizard(t *testing.T) {
	setup := newSidecarCloudSetup(&sidecarComputeArgs{}, nil)
	count := 0
	setup.localWizard = func(hardware sidecar.CloudSigningKeyStore) (*sidecar.CloudWizard, error) {
		count++
		return &sidecar.CloudWizard{}, nil
	}
	first := setup.registeredRegionWizard()
	if first == nil || setup.registeredRegionWizard() != first || count != 1 {
		t.Fatal("duplicated local wizard")
	}
	setup.SetCloudKeyHost(newTestCloudKeyHost())
	if next := setup.registeredRegionWizard(); next == nil || first == next || count != 2 {
		t.Fatal("retained an old wizard across host replacement")
	}
	setup.close()
	if setup.registeredRegionWizard() != nil || count != 2 {
		t.Fatal("revived a closed visit")
	}
	remote := newTestCloudDaemon(func(string, json.RawMessage, bool) (any, error) {
		return nil, errSidecarCloudRequest
	})
	paired := newSidecarCloudSetup(&sidecarComputeArgs{remote: remote}, nil)
	if paired.registeredRegionWizard() != nil || len(remote.methods()) > 0 || len(setup.plans) > 0 {
		t.Fatal("remote or plan access")
	}
}
