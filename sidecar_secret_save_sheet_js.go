//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import "time"

// sidecar_secret_save_sheet_js.go -- saving a private value in the key origin's own sheet,
// where it is typed and its service is chosen: the apps' controller
// (sidecar_secret_save_view_controller.go) over a Sidecar of its own, so that no script of
// ur.io's page, which only opens the sheet, has the value or a word in where it may go.

// How long the person has at the passkey, which the core waits for within the save.
const sidecarSecretSavePresenceTimeout = 2 * time.Minute

// One private value for the key origin's own sheet; nil for ur.io's page.
func (self *Sidecar) OpenSecretSaveSheetViewController(api *Api) *SidecarSecretSaveViewController {
	if !self.framed {
		return nil
	}
	settings := defaultSidecarSecretSaveSettings()
	settings.SaveTimeout += sidecarSecretSavePresenceTimeout
	return self.openSecretSave(withSidecarFramePresence(self.ctx, self.pagePresence()), api, settings)
}

// Whether this browser holds the passkey that a save takes: one that has none is told
// before anything is typed.
func (self *SidecarSecretSaveViewController) CanConfirm() bool {
	source, ok := self.source.(*sidecarSecretSaveNetworkSource)
	if !ok {
		return false
	}
	presence := source.owner.pagePresence()
	return presence != nil && presence.Held()
}
