//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_cloud_setup_console.go -- what the setup's page offers while AWS's
// console is open, and what it says where nothing can be set up.

// Why no cloud is offered (SidecarCloudSetupSnapshot.MissingId).
const (
	SidecarCloudMissingNone = ""
	// a build that isn't a release: it has none of the names that Google and AWS know
	// the apps by. A release can't be built without them, so nobody with a released
	// app sees this
	SidecarCloudMissingTestVersion = "test_version"
)

// Hands in the link that AWS's console shows in the stack's outputs, for a person
// whose browser didn't open the app with it. Only while CanPasteLink.
func (self *SidecarCloudSetupViewController) SetConsoleLink(link string) {
	self.do(func() {
		if machine := self.current().machine; machine == nil || !machine.waitsForConsole() {
			return
		}
		errorId := ""
		if !self.source.takeConsoleLink(link) {
			errorId = SidecarCloudErrorConsoleLink
		}
		self.change(func(state *sidecarCloudSetupViewState) { state.linkErrorId = errorId })
	})
}

// Opens AWS's console once more, for a person who closed it or whose browser never
// showed it. Only while WaitsForConsole.
func (self *SidecarCloudSetupViewController) OpenConsoleAgain() {
	self.do(func() {
		if machine := self.current().machine; machine != nil && machine.waitsForConsole() {
			go self.source.openConsoleAgain()
		}
	})
}

// The person approves the stack in AWS's console now.
func (self *SidecarCloudMachine) waitsForConsole() bool {
	return self.StateId == SidecarCloudMachineCreating && self.CloudId == SidecarCloudAmazon && self.StepId == SidecarCloudMakeCreate
}
