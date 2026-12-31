//go:build cgo

// The Top 200 screen and the convert screen through the real c abi, as Windows and Linux
// use them: a handle with actions, and a snapshot that crosses as json with the sdk's
// names. The stores' callbacks need a host to implement them, so a port's own tests carry
// those.
package main

import (
	"encoding/json"
	"reflect"
	"testing"
	"unsafe"

	"github.com/urnetwork/sdk/v2026"
)

func testingScreenSpace(t *testing.T) uint64 {
	t.Helper()
	manager := sdk.NewNetworkSpaceManager(t.TempDir())
	t.Cleanup(manager.Close)
	space := manager.UpdateNetworkSpaceValues(sdk.NewNetworkSpaceKey("screens.test", "test"), &sdk.NetworkSpaceValues{ApiUrl: "http://127.0.0.1:1", PlatformUrl: "ws://127.0.0.1:1"})
	handle := newHandle(space)
	t.Cleanup(func() { handleRelease(handle) })
	return handle
}

func testingScreenSnapshot(t *testing.T, result reflect.Value, snapshot any) {
	t.Helper()
	text := goStringAt(result.UnsafePointer())
	socketABICall(urnet_free_string, result)
	if err := json.Unmarshal([]byte(text), snapshot); err != nil {
		t.Fatalf("%s: %v", text, err)
	}
}

func TestTop200AndConvertScreensThroughTheAbi(t *testing.T) {
	space := testingScreenSpace(t)
	nothing := unsafe.Pointer(nil)

	claim := socketABICall(urnet_new_sn_fleet_claim_view_controller_for_network_space, space, nil, nil, nil, nothing)[0]
	if claim.Uint() == 0 {
		t.Fatal("no claim")
	}
	defer socketABICall(urnet_release, claim)
	defer socketABICall(urnet_sn_fleet_claim_view_controller_close, claim)
	socketABICall(urnet_sn_fleet_claim_view_controller_tap, claim)
	spot := struct {
		Screen          *string `json:"screen"`
		TileTaps        *bool   `json:"tile_taps"`
		RemindKnown     *bool   `json:"remind_known"`
		FundsDisclaimer string  `json:"funds_disclaimer"`
	}{}
	testingScreenSnapshot(t, socketABICall(urnet_sn_fleet_claim_view_controller_get_snapshot, claim)[0], &spot)
	if spot.Screen == nil || *spot.Screen != sdk.SnFleetClaimScreenLoading || spot.TileTaps == nil || *spot.TileTaps || spot.RemindKnown == nil || spot.FundsDisclaimer == "" {
		t.Fatalf("%+v", spot)
	}

	convert := socketABICall(urnet_new_bittensor_convert_view_controller_for_network_space, space, nil, nil, nil, nil, nil, nil, nothing)[0]
	if convert.Uint() == 0 {
		t.Fatal("no convert screen")
	}
	defer socketABICall(urnet_release, convert)
	defer socketABICall(urnet_bittensor_convert_view_controller_close, convert)
	amount := cString("2.5")
	defer cStringFree(amount)
	socketABICall(urnet_bittensor_convert_view_controller_set_amount, convert, amount)
	socketABICall(urnet_bittensor_convert_view_controller_confirm, convert)
	form := struct {
		Screen           *string `json:"screen"`
		AmountGeneration *int64  `json:"amount_generation"`
		ActionEnabled    *bool   `json:"action_enabled"`
	}{}
	testingScreenSnapshot(t, socketABICall(urnet_bittensor_convert_view_controller_get_snapshot, convert)[0], &form)
	if form.Screen == nil || *form.Screen == sdk.BittensorConvertScreenForm || form.AmountGeneration == nil || form.ActionEnabled == nil || *form.ActionEnabled {
		t.Fatalf("%+v", form)
	}
}
