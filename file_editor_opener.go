//go:build !ios_extension && !js && !sidecar_page

package sdk

// Open a view with this device's lifetime. The sidecar supplies the enrollment.
func (self *viewControllerManager) OpenFileEditorViewController() *FileEditorViewController {
	view := newFileEditorViewController(self.ctx)
	self.openViewController(view)
	return view
}
