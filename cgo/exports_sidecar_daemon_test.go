// The desktop's hold on ur daemon as Linux and Windows call it: an opener that says by id why there is no sidecar, where
// the one before it answered 0 for every failure.
package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/urnetwork/sdk"
)

// A signed-out app gets a handle, a reason and no sidecar, with no presence signer given; what it may not do does
// nothing; and settings that are no json, or a handle of another type, are refused.
func TestSidecarDaemonThroughTheAbi(t *testing.T) {
	// no daemon and no ur of this computer's may be reached
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	api := sdk.NewApi(t.Context(), nil, "https://daemon.example")
	defer api.Close()
	apiHandle := newHandle(api)
	defer handleRelease(apiHandle)

	open := func(localState uint64, settings string) uint64 {
		json := cString(settings)
		defer cStringFree(json)
		return socketABICall(urnet_api_open_sidecar_daemon, apiHandle, localState, nil, nil, nil, json)[0].Uint()
	}
	if open(apiHandle, "{}") != 0 {
		t.Fatal("an api was taken as local state")
	}
	if open(0, "{") != 0 {
		t.Fatal("broken settings were taken")
	}
	defaults, ok := testingTakeAbiString(socketABICall(urnet_default_sidecar_daemon_settings)[0])
	var settings map[string]any
	if !ok || json.Unmarshal([]byte(defaults), &settings) != nil || settings["instance"] != "default" {
		t.Fatalf("the default settings are %q", defaults)
	}
	settings["no_start"] = true
	settings["ur_path"] = filepath.Join(t.TempDir(), "ur")
	given, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	daemon := open(0, string(given))
	if daemon == 0 {
		t.Fatal("no hold for a signed-out app")
	}
	defer handleRelease(daemon)
	defer socketABICall(urnet_sidecar_daemon_close, daemon)

	snapshot := map[string]any{}
	for deadline := time.Now().Add(10 * time.Second); snapshot["state"] != sdk.SidecarDaemonStateUnavailable; time.Sleep(time.Millisecond) {
		text, ok := testingTakeAbiString(socketABICall(urnet_sidecar_daemon_get_snapshot, daemon)[0])
		snapshot = map[string]any{}
		if !ok || json.Unmarshal([]byte(text), &snapshot) != nil || deadline.Before(time.Now()) {
			t.Fatalf("the snapshot is %q", text)
		}
	}
	if snapshot["reason"] != sdk.SidecarDaemonReasonSignedOut || snapshot["action"] != sdk.SidecarDaemonActionSignIn {
		t.Fatalf("signed out: %v", snapshot)
	}
	socketABICall(urnet_sidecar_daemon_pair, daemon)
	socketABICall(urnet_sidecar_daemon_restart, daemon)
	socketABICall(urnet_sidecar_daemon_retry, daemon)
	if socketABICall(urnet_sidecar_daemon_get_sidecar, daemon)[0].Uint() != 0 {
		t.Fatal("a signed-out app got a sidecar")
	}
}
