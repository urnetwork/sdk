//go:build !ios_extension && !sidecar_http && !js

package sdk

// Opens "Restore from an export", for the person signed in to api. It works before this device is in its network. A desktop
// app whose own process runs the services has it too. Where a person's own `ur daemon` has the store it says that nothing can
// be restored here: `ur storage restore` is the way there.
func (self *Sidecar) OpenStorageRestoreViewController(api *Api) *SidecarStorageRestoreViewController {
	return newSidecarStorageRestoreViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		self.storageRestoreSource(),
		defaultSidecarViewSettings(),
	)
}

func (self *Sidecar) storageRestoreSource() sidecarStorageRestoreSource {
	if _, remote := self.backends(); remote != nil {
		return newSidecarStorageRestoreDaemonSource(self, remote, IsSidecarInApp)
	}
	return &sidecarStorageRestoreCoreSource{owner: self, folderOf: self.pickedStorageFolder}
}
