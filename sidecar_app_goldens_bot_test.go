//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestAppListenersListGolden(t *testing.T) {
	const request = `{"include_own_view":false}`
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 2))
	deviceId, err := sidecar.ParseId("019a7c2e-5b1d-7f3a-9c4e-0d2b8a6f1e30")
	if err != nil {
		t.Fatal(err)
	}
	// Pin the viewer and the configured device before the first read.
	world.sidecarId = deviceId
	world.viewNetwork.config.Devices[0].SidecarId = deviceId
	local := world.wrapper()
	localJSON, err := local.List(request)
	if err != nil {
		t.Fatalf("list local Listeners: %v", err)
	}
	var list sidecar.ListenersAppList
	if err := json.Unmarshal([]byte(localJSON), &list); err != nil {
		t.Fatal(err)
	}
	if list.V != sidecar.ListenersAppListVersion || list.Disclosure != sidecar.ListenersAppDisclosureAcknowledged ||
		len(list.Devices) != 1 || list.Devices[0] == nil || list.Devices[0].Sidecar != deviceId.String() ||
		list.Devices[0].Whose != string(sidecar.ListenersGroupThisDevice) {
		t.Fatalf("want the acknowledged list for the configured device, got %s", localJSON)
	}

	methods := sidecar.NewDaemonListeners(&sidecar.DaemonListenersArgs{
		Component: func(*sidecar.DaemonCall) (*sidecar.ListenersComponent, error) {
			return world.component, nil
		},
	}).Methods()
	view := slices.IndexFunc(methods, func(method *sidecar.DaemonMethod) bool {
		return method.Name == sidecar.DaemonMethodListenersView
	})
	if view < 0 {
		t.Fatal("the daemon did not register its Listeners view")
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		if name != sidecar.DaemonMethodListenersView || confirmed {
			return nil, fmt.Errorf("unexpected daemon call %s with confirmation %t", name, confirmed)
		}
		return methods[view].Handler(ctx, &sidecar.DaemonCall{
			Hello:  &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params,
		})
	}
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	remoteJSON, err := remote.List(request)
	if err != nil {
		t.Fatalf("list Listeners through the daemon: %v", err)
	}
	if remoteJSON != localJSON {
		t.Fatalf("the daemon list differs from the local list\ngot\n%s\nwant\n%s", remoteJSON, localJSON)
	}
	if answer, err := remote.List(`{"include_own_view":"yes"}`); answer != "" || !errors.Is(err, errSidecarListenersRequest) {
		t.Fatalf("invalid List options answered %q and %v", answer, err)
	}
	if calls := daemon.taken(); len(calls) != 1 {
		t.Fatalf("want one daemon view call, got %d", len(calls))
	}
	checkAppGolden(t, "Listeners list", "testdata/app/listeners/list-this-device.json", localJSON)
}
