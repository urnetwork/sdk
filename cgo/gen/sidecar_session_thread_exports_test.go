// A run's thread crosses the C ABI as a handle, and its snapshot as json.
package main

import "testing"

// The controller is a handle with every action, and its snapshot is data with the
// version to ask from.
func TestSidecarSessionThreadBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range []string{"Sidecar", "SidecarSessionThreadViewController"} {
		g.emitType(testingPreferenceType(t, g, name))
	}
	for _, name := range []string{"OpenSessionThreadViewController", "OpenHarnessThreadViewController"} {
		if testingPreferenceExport(t, g, "Sidecar", name).sig.result.kind != kindHandle {
			t.Errorf("%s returned data in place of a handle", name)
		}
	}
	if testingPreferenceExport(t, g, "SidecarSessionThreadViewController", "GetSnapshotSince").sig.result.kind != kindJson {
		t.Error("GetSnapshotSince returned a handle in place of data")
	}
	exported, _ := testingCoverageReport(t)
	for _, name := range []string{
		"Sidecar.OpenSessionThreadViewController", "Sidecar.OpenHarnessThreadViewController",
		"SidecarSessionThreadViewController.Start", "SidecarSessionThreadViewController.Stop", "SidecarSessionThreadViewController.Close",
		"SidecarSessionThreadViewController.AddListener", "SidecarSessionThreadViewController.GetSnapshot",
		"SidecarSessionThreadViewController.GetSnapshotSince", "SidecarSessionThreadViewController.LoadOlder",
		"SidecarSessionThreadViewController.LoadNewer", "SidecarSessionThreadViewController.SetAtNewest",
		"SidecarSessionThreadViewController.GoToNewest", "SidecarSessionThreadViewController.Refresh",
		"SidecarSessionThreadViewController.ReadOutput", "SidecarSessionThreadViewController.CloseOutput",
		"SidecarSessionThreadViewController.StopAskingAway",
	} {
		if _, ok := exported[name]; !ok {
			t.Errorf("%s absent from generated bindings", name)
		}
	}
}
