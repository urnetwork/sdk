//go:build !ios_extension && !js && !sidecar_page && !sidecar_http && !ios && !android && !sdk_mobile_bind

// The enrolled local comparison refuses a disconnected device, a
// selected provider and a stale visit, and never asks a daemon.
package sdk

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The wizard must remain free of plans and sign-ins. Even the real
// local factories must never contact a provider for this read.
func TestSidecarCloudConnectedOfferRefusals(t *testing.T) {
	local := newTestEnrolledSidecar(t)
	host := &testCloudConnectHost{}
	local.SetConnectHost(host)
	setup := local.CloudSetup()
	remote := newTestCloudDaemon(func(string, json.RawMessage, bool) (any, error) { return nil, errSidecarCloudRequest })
	paired := newSidecarCloudSetup(&sidecarComputeArgs{remote: remote}, local)
	check := func(visit *SidecarCloudSetup, spec *SidecarCloudSpec) {
		t.Helper()
		callback, answer := testCloudCallback[*SidecarBytes](t)
		visit.EnclaveOffers(spec, callback)
		result, err := answer()
		if err != nil || result == nil || result.Ok || result.Code != sidecar.CloudCodeNotOffered || result.Message == "" || len(result.Data) > 0 {
			t.Fatal("unavailable price", err)
		}
	}
	valid := SidecarCloudSpec{Kind: sidecar.CloudKindAgentsEnclave, Size: "cpu-2"}
	// a desktop app's visit is its daemon's alone, and its refusal stands
	check(paired, &valid)
	if methods := remote.methods(); len(methods) != 1 || methods[0] != sidecar.DaemonMethodCloudEnclaveOffers {
		t.Fatal("the paired visit called", methods)
	}
	check(paired, nil)
	check(setup, nil)
	for _, change := range []string{"disconnected", "size", "store", "region", "disk", "overflow", "cloud", "kind", "services"} {
		t.Log(change)
		spec := valid
		switch change {
		case "size":
			spec.Size = ""
		case "store":
			spec.Store = true
		case "region":
			spec.Region = "us-east-2"
		case "disk":
			spec.DiskByteCount = -1
		case "overflow":
			spec.DiskByteCount = math.MaxInt64
		case "cloud":
			spec.Cloud = sidecar.CloudAws
		case "kind":
			spec.Kind = sidecar.CloudKindIndexer
		case "services":
			spec.Services = NewStringList()
		}
		check(setup, &spec)
	}
	setup.close()
	check(setup, &valid)
	if len(remote.methods()) > 1 || len(setup.plans) > 0 || len(paired.plans) > 0 || len(host.opened) > 0 {
		t.Fatal("unexpected cloud setup or daemon effect")
	}
}
