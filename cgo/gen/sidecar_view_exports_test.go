package main

// The shell, storage, cloud, support and settings screens' controllers across
// the C ABI: each is a handle with everything it does, or its methods would be
// lost with no error.

import (
	"go/types"
	"slices"
	"testing"
)

func TestSidecarScreenControllersBind(t *testing.T) {
	g := testingPreferenceGenerator(t)
	exported, _ := testingCoverageReport(t)
	for _, c := range []struct {
		name     string
		openedBy string
		open     string
		// the page has no list that is read in parts, so its snapshot is always read whole
		isWhole bool
	}{
		{name: "SidecarShellViewController", openedBy: "Api", open: "OpenSidecarShellViewController"},
		{name: "SidecarSupportViewController", openedBy: "Sidecar", open: "OpenSupportViewController"},
		{name: "SidecarSupportFormViewController", openedBy: "Api", open: "OpenSidecarSupportFormViewController"},
		{name: "SidecarApprovalsViewController", openedBy: "Sidecar", open: "OpenApprovalsViewController"},
		{name: "SidecarAutoApprovalsViewController", openedBy: "Sidecar", open: "OpenAutoApprovalsViewController"},
		{name: "SidecarAssistantsViewController", openedBy: "Sidecar", open: "OpenAssistantsViewController", isWhole: true},
		{name: "SidecarOtherDevicesViewController", openedBy: "Sidecar", open: "OpenOtherDevicesViewController"},
		{name: "SidecarDisclosuresViewController", openedBy: "Sidecar", open: "OpenDisclosuresViewController"},
		{name: "SidecarConnectionsViewController", openedBy: "Sidecar", open: "OpenConnectionsViewController"},
		{name: "SidecarStorageViewController", openedBy: "Sidecar", open: "OpenStorageViewController"},
		{name: "SidecarStoragePairingViewController", openedBy: "Sidecar", open: "OpenStoragePairingViewController"},
		{name: "SidecarStorageMoveViewController", openedBy: "Sidecar", open: "OpenStorageMoveViewController"},
		{name: "SidecarCloudSetupViewController", openedBy: "Sidecar", open: "OpenCloudSetupViewController"},
		{name: "SidecarCloudMachinesViewController", openedBy: "Sidecar", open: "OpenCloudMachinesViewController"},
	} {
		t.Run(c.name, func(t *testing.T) {
			controller := testingPreferenceType(t, g, c.name)
			if kind := g.classify(types.NewPointer(controller.Type())).kind; kind != kindHandle {
				t.Fatalf("the controller crosses as kind %v, not as a handle", kind)
			}
			identifiers := []string{c.openedBy + "." + c.open}
			// promoted from the base: Start, Stop and Close
			methods := types.NewMethodSet(types.NewPointer(controller.Type()))
			for i := range methods.Len() {
				if method := methods.At(i).Obj(); method.Exported() {
					identifiers = append(identifiers, c.name+"."+method.Name())
				}
			}
			for _, name := range []string{"Start", "Stop", "Close", "AddListener", "GetSnapshot"} {
				identifiers = append(identifiers, c.name+"."+name)
			}
			if since := c.name + ".GetSnapshotSince"; !c.isWhole {
				identifiers = append(identifiers, since)
			} else if slices.Contains(identifiers, since) {
				t.Errorf("%s is there, so the page's snapshot is not only read whole", since)
			}
			for _, identifier := range identifiers {
				if exported[identifier] == "" {
					t.Errorf("%s is in no generated binding", identifier)
				}
			}
		})
	}
}
