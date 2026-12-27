//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_provider_keys_sheet_js.go -- the person's own provider keys in the key
// origin's own sheet, where a key is typed (sidecar owner decision 1449): the apps'
// controller (sidecar_provider_keys_view_controller.go) over a Sidecar of its own, so
// that ur.io's page, which has one too, never has the step that a key is typed into.

// The person's provider keys for the key origin's own sheet; nil for ur.io's page.
func (self *Sidecar) OpenProviderKeySheetViewController(api *Api) *SidecarProviderKeysViewController {
	if !self.framed {
		return nil
	}
	return self.openProviderKeys(withSidecarFramePresence(self.ctx, self.pagePresence()), api)
}

// Whether this browser holds the passkey that a key's save takes: one that has none is
// told before a key is typed.
func (self *SidecarProviderKeysViewController) CanConfirm() bool {
	source, ok := self.source.(*sidecarProviderKeysCoreSource)
	if !ok {
		return false
	}
	presence := source.owner.pagePresence()
	return presence != nil && presence.Held()
}
