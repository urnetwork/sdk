//go:build !ios_extension && js && sidecar_page

package sdk

// Everything, whatever version the page has: a list of decisions is short, and
// changes only when the person does something.
func (self *SidecarPrivacyViewController) GetSnapshotSince(version int64) *sidecarPrivacyPageSnapshot {
	return newSidecarPrivacyPageSnapshot(self.GetSnapshot())
}
