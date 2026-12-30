//go:build !ios_extension && (!js || sidecar_page)

package sdk

// A status, with what change makes of it.
func testStorageStatus(mode string, change func(status *SidecarStorageStatus)) *SidecarStorageStatus {
	status := &SidecarStorageStatus{Mode: mode}
	switch mode {
	case SidecarStorageStoreIsland:
		status.Holder = "fixture-phone"
		status.HolderThis = true
		status.HolderReachable = true
	case SidecarStorageStoreNetwork:
		status.Holder = "fixture-store"
	}
	if change != nil {
		change(status)
	}
	return status
}
