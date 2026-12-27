//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_git_sheet_js.go -- the person's SSH keys for git in the key origin's own sheet,
// where one is made or brought (sidecar owner decision 1449): the apps' controller
// (sidecar_git_view_controller.go) over a Sidecar of its own, so that ur.io's page, which
// has one too, never has a key's file or its passphrase.

// The person's SSH keys for the key origin's own sheet; nil for ur.io's page.
func (self *Sidecar) OpenGitKeySheetViewController(api *Api) *SidecarGitViewController {
	if !self.framed {
		return nil
	}
	return self.openGit(withSidecarFramePresence(self.ctx, self.pagePresence()), api)
}

// Whether this browser holds the passkey that a key's save takes: one that has none is
// told before a key is picked.
func (self *SidecarGitViewController) CanConfirm() bool {
	source, ok := self.source.(*sidecarGitHostsSource)
	if !ok {
		return false
	}
	presence := source.owner.pagePresence()
	return presence != nil && presence.Held()
}
