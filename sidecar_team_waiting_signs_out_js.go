//go:build !ios_extension && js && !sidecar_page

package sdk

// Never one: a page without a core lets nobody in.
func (self *SidecarTeamWaitingRequest) setSignsOut(admission *sidecarTeamAdmission) {
	self.SignsOutBrowsers = &SidecarTeamSignedOutBrowserList{}
}
