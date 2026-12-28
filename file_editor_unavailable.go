//go:build !ios_extension && js && !sidecar_page

package sdk

// ur.io's site and the browser extension load no core with the sdk, and the core reads and changes the files. Only ur.io's
// page has the editor there, in its Worker.
type FileEditorViewController struct {
	ViewController
}

// None is opened on this build.
func (self *viewControllerManager) OpenFileEditorViewController() *FileEditorViewController {
	return nil
}
