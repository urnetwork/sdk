// The page of this computer's approval key, which ur's daemon keeps, crosses the C ABI
// as a handle with every action, and its snapshot as json.
package main

import "testing"

func TestSidecarPresenceKeyBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	const name = "SidecarPresenceKeyViewController"
	for _, typeName := range []string{"Sidecar", name} {
		g.emitType(testingPreferenceType(t, g, typeName))
	}
	exported, _ := testingCoverageReport(t)
	if testingPreferenceExport(t, g, "Sidecar", "OpenPresenceKeyViewController").sig.result.kind != kindHandle {
		t.Error("OpenPresenceKeyViewController returned data in place of a handle")
	}
	if testingPreferenceExport(t, g, name, "GetSnapshot").sig.result.kind != kindJson {
		t.Errorf("%s.GetSnapshot returned a handle in place of data", name)
	}
	for _, export := range []string{
		"Sidecar.OpenPresenceKeyViewController", name + ".AddListener", name + ".GetSnapshot", name + ".Start", name + ".Stop",
		name + ".Close", name + ".Refresh", name + ".Add", name + ".Remove", name + ".DismissOutcome",
	} {
		if _, ok := exported[export]; !ok {
			t.Errorf("%s absent from generated bindings", export)
		}
	}
}
