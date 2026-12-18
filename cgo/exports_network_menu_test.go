// The desktop menu and its app destination use different handles at the
// c boundary. A signed-out read may draw the initial empty menu but must
// never inherit the daemon's first enrolled account.
package main

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/sdk"
)

// Call the exported functions as Linux does. Missing local state is valid
// on startup, but a handle of another type must fail before use.
func TestDesktopNetworkMenuThroughTheAbi(t *testing.T) {
	api := sdk.NewApi(t.Context(), nil, "https://menu.example")
	defer api.Close()
	apiHandle := newHandle(api)
	defer handleRelease(apiHandle)

	openMenu := urnet_api_open_network_menu_view_controller_with_daemon
	if got := socketABICall(openMenu, apiHandle, apiHandle)[0].Uint(); got != 0 {
		t.Fatal("the menu accepted an api as local state")
	}
	if got := socketABICall(urnet_api_open_desktop_sidecar, apiHandle, nil)[0].Uint(); got != 0 {
		t.Fatal("a signed-out app acquired a sidecar")
	}
	menu := socketABICall(openMenu, apiHandle, nil)[0].Uint()
	if menu == 0 {
		t.Fatal("the menu needs a handle for its initial read")
	}
	defer handleRelease(menu)
	defer socketABICall(urnet_network_menu_view_controller_close, menu)

	text, ok := testingTakeAbiString(socketABICall(urnet_network_menu_view_controller_get_snapshot, menu)[0])
	var snapshot map[string]any
	if !ok || json.Unmarshal([]byte(text), &snapshot) != nil {
		t.Fatal("no desktop snapshot")
	}
	for name, want := range map[string]any{
		"ShowPairDevice":   false,
		"ShowSyncStatus":   false,
		"SyncHolder":       "",
		"SyncOffline":      false,
		"SyncWaitingCount": float64(0),
		"ProgramsState":    sdk.NetworkMenuProgramsUnavailable,
		"ListenersState":   sdk.NetworkMenuListenersUnavailable,
	} {
		if got := snapshot[name]; got != want {
			t.Errorf("%s: got %v, want %v", name, got, want)
		}
	}
}
