//go:build !ios_extension && js && sidecar_page

package sdk

// Opens "Restore from an export" over the core of ur.io's page Worker, whose store is the browser's own. The picked files
// go with the page: its holder opens them as a folder by the name it gave them.
func (self *Sidecar) OpenStorageRestoreViewController(api *Api) *SidecarStorageRestoreViewController {
	files := self.pageFiles.ofView()
	return newSidecarStorageRestoreViewController(
		self.ctx,
		newSidecarViewMember(self, api),
		&sidecarStorageRestoreCoreSource{owner: self, folderOf: files.openFolder, letFilesGo: files.close},
		defaultSidecarViewSettings(),
	)
}
