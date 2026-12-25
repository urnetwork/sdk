// The controllers of Go apps cross the C ABI as handles with every action a
// screen has, and their snapshots as json.
package main

import "testing"

func TestSidecarGoAppsBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	exported, _ := testingCoverageReport(t)
	for _, binding := range []*botProgramsBinding{
		{
			name:    "SidecarGoAppsViewController",
			openers: []string{"OpenGoAppsViewController"},
			actions: []string{"GetSnapshotSince", "SetSearch", "LoadOlder", "Refresh"},
		},
		{
			name:    "SidecarGoAppViewController",
			openers: []string{"OpenGoAppViewController"},
			actions: []string{
				"GetSnapshotSince", "Refresh", "DismissError", "Build", "AddModules", "CancelBuild", "Run", "KeepPermission",
				"OpenChange", "ConfirmRun", "CancelRun", "SetPublish", "Answer", "Publish", "StopGoApp", "KeepRunning",
				"Withdraw", "SetDayBudget", "OpenPlaces", "PickPlace", "RunOn", "FindFaults", "LoadMoreFaults",
			},
		},
		{
			name:    "SidecarGoAppLogViewController",
			openers: []string{"OpenGoAppLogViewController"},
			actions: []string{
				"GetSnapshotSince", "Refresh", "SetDevice", "SetSearch", "OpenNewest", "LoadOlder", "LoadNewer", "SetAtNewest",
			},
		},
	} {
		g.emitType(testingPreferenceType(t, g, binding.name))
		for _, opener := range binding.openers {
			if testingPreferenceExport(t, g, "Sidecar", opener).sig.result.kind != kindHandle {
				t.Errorf("%s returned data in place of a handle", opener)
			}
			if _, ok := exported["Sidecar."+opener]; !ok {
				t.Errorf("Sidecar.%s absent from generated bindings", opener)
			}
		}
		if testingPreferenceExport(t, g, binding.name, "GetSnapshot").sig.result.kind != kindJson {
			t.Errorf("%s.GetSnapshot returned a handle in place of data", binding.name)
		}
		for _, method := range append([]string{"Start", "Stop", "Close", "AddListener", "GetSnapshot"}, binding.actions...) {
			if _, ok := exported[binding.name+"."+method]; !ok {
				t.Errorf("%s.%s absent from generated bindings", binding.name, method)
			}
		}
	}
}
