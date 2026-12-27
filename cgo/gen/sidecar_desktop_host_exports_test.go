package main

import (
	"go/types"
	"testing"
)

// A Windows or Linux app has its Sidecar from the host, so the host is a handle with everything it does, and what it hands
// out are handles too. As data each would be an empty record, with no error.
func TestSidecarDesktopHostBinds(t *testing.T) {
	g := testingPreferenceGenerator(t)
	exported, _ := testingCoverageReport(t)
	for _, name := range []string{"SidecarDesktopHost", "SidecarDaemon", "Sidecar", "SidecarShellViewController", "SidecarLeftDataViewController", "SidecarDeletedNetworkViewController", "SidecarSignOutViewController"} {
		if kind := g.classify(types.NewPointer(testingPreferenceType(t, g, name).Type())).kind; kind != kindHandle {
			t.Errorf("%s crosses as kind %v, not as a handle", name, kind)
		}
	}
	for _, name := range []string{"SidecarDesktopHostListener", "SidecarPageOpener"} {
		if kind := g.classify(testingPreferenceType(t, g, name).Type()).kind; kind != kindCallback {
			t.Errorf("%s crosses as kind %v, not as a callback", name, kind)
		}
	}
	for _, name := range []string{"SidecarDesktopHost", "SidecarLeftDataViewController", "SidecarDeletedNetworkViewController", "SidecarSignOutViewController"} {
		methods := types.NewMethodSet(types.NewPointer(testingPreferenceType(t, g, name).Type()))
		for i := range methods.Len() {
			if method := methods.At(i).Obj(); method.Exported() && exported[name+"."+method.Name()] == "" {
				t.Errorf("%s.%s is in no generated binding", name, method.Name())
			}
		}
	}
	for _, name := range []string{"NewSidecarDesktopHost", "DefaultSidecarDesktopHostSettings"} {
		if exported[name] == "" {
			t.Errorf("%s is in no generated binding", name)
		}
	}
}
