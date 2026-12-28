//go:build js && !ios_extension && !sidecar_page

package sdk

// The extension has no core of its own: its daemon answers, or none does.
func sidecarVaultWaitingOfCore(err error) string {
	return ""
}

func sidecarStorageHolderIdOfCore(err error) string {
	return ""
}
