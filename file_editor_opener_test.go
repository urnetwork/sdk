//go:build !ios_extension && !js && !sidecar_page

package sdk

import "testing"

// Leave no editor or worker reachable from the device after a screen
// closes, even if the native host reports its disposal twice.
func TestCloseConcreteFileEditorViewControllerReleasesOwnership(t *testing.T) {
	manager := newViewControllerManager(t.Context(), nil)
	defer manager.Close()
	view := manager.OpenFileEditorViewController()
	if !manager.openedViewControllers[view] {
		t.Fatal("editor never registered")
	}
	manager.CloseFileEditorViewController(view)
	manager.CloseFileEditorViewController(view)
	manager.CloseFileEditorViewController(nil)
	if len(manager.openedViewControllers) != 0 || view.ctx.Err() == nil {
		t.Fatal("closed editor remained owned")
	}
}
