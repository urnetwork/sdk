// The sidecar screens' controllers cross the C ABI as handles, and their snapshots as json.
package main

import "testing"

// The controller is a handle with every action, and its snapshot is data with
// the version to ask from.
func TestSidecarMemoryBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range []string{"Sidecar", "SidecarMemoryViewController"} {
		g.emitType(testingPreferenceType(t, g, name))
	}
	if testingPreferenceExport(t, g, "Sidecar", "OpenMemoryViewController").sig.result.kind != kindHandle {
		t.Error("OpenMemoryViewController returned data in place of a handle")
	}
	if testingPreferenceExport(t, g, "SidecarMemoryViewController", "GetSnapshotSince").sig.result.kind != kindJson {
		t.Error("GetSnapshotSince returned a handle in place of data")
	}
	exported, _ := testingCoverageReport(t)
	for _, name := range []string{
		"Sidecar.OpenMemoryViewController",
		"SidecarMemoryViewController.Start", "SidecarMemoryViewController.Stop", "SidecarMemoryViewController.Close",
		"SidecarMemoryViewController.AddListener", "SidecarMemoryViewController.GetSnapshot", "SidecarMemoryViewController.GetSnapshotSince",
		"SidecarMemoryViewController.LoadOlder", "SidecarMemoryViewController.LoadNewer", "SidecarMemoryViewController.SetAtNewest",
		"SidecarMemoryViewController.Refresh", "SidecarMemoryViewController.Search", "SidecarMemoryViewController.SetEnabled",
		"SidecarMemoryViewController.ChangePreference", "SidecarMemoryViewController.Erase", "SidecarMemoryViewController.EraseAll",
	} {
		if _, ok := exported[name]; !ok {
			t.Errorf("%s absent from generated bindings", name)
		}
	}
}
