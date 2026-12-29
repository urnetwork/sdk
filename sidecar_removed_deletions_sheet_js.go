//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_removed_deletions_sheet_js.go -- what a removed device had deleted goes for good in the key origin's own sheet:
// the apps' controller (sidecar_mail_unchecked_view_controller.go) over a Sidecar of its own, with the browser's passkey in
// place of the device's unlock. ur.io's page lists it and can keep it, and no script of the page can delete any of it.

// What removed devices had deleted, for the key origin's own sheet; nil for ur.io's page.
func (self *Sidecar) OpenRemovedDeletionsSheetViewController(api *Api) *SidecarRemovedDeletionsViewController {
	if !self.framed {
		return nil
	}
	return self.OpenRemovedDeletionsViewController(api)
}

// Whether this browser holds a passkey that can confirm a delete.
func (self *SidecarRemovedDeletionsViewController) CanUnlock() bool {
	presence := self.pagePresence()
	return presence != nil && presence.Held()
}

// Asks for the passkey that the snapshot's UnlockNumber waits for, and goes on as Unlocked does.
func (self *SidecarRemovedDeletionsViewController) AskUnlock(number int64) {
	presence := self.pagePresence()
	if presence == nil {
		self.Unlocked(number, false)
		return
	}
	// it ends with the sheet, whose passkey prompt goes with it
	go func() {
		self.Unlocked(number, presence.Unlock(self.ctx) == nil)
	}()
}

// Nil where the controller isn't the key origin's own.
func (self *SidecarRemovedDeletionsViewController) pagePresence() SidecarPagePresence {
	source, ok := self.source.(*sidecarMailOwnerSource)
	if !ok || !source.owner.framed {
		return nil
	}
	return source.owner.pagePresence()
}
