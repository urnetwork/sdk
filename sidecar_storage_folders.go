//go:build !ios_extension && !js

// Storage().SetFolders (§18.7's storage hosts; D-SDK-34): the folder the person picked for Export or Import, opened
// through the app's own seam (an iOS security-scoped folder, an Android document tree), which dir names in the app's
// own terms. With none set, dir is a path the core opens, as on a daemon's host.
//
// Incomplete: an export through the seam. The core's folder (storage_folder.go) puts each file under its name whole or
// not at all, its writer's Commit replacing it in place, and a resumed export removes what a killed writer left; the
// seam's three calls (CreateFile, OpenFile, ListFiles) can neither rename nor remove, so an adapter over them would
// leave a killed export's half-written object under its own name, which a resumed export would keep. Until the seam
// gains those two calls (question storage-sdk-folder-seam-commit), Export and Import with a seam set answer
// STORAGE_FOLDER, writing and reading nothing, and the app passes a path where it has one.

package sdk

// What Export and Import answer while a folder seam is set (the file's comment).
const sidecarStorageFoldersNotBuilt = "exporting through the app's folder picker is not built yet"

// The app host's folder seam, at each start: Export writes and Import reads the folder the person picked through it.
// Nil takes dir as a path the core opens.
func (self *SidecarStorage) SetFolders(folders SidecarStorageFolders) {
	trace(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.folders = folders
	})
}
