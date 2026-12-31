//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_launch.go -- starting an enclave from its sheet (DESIGN-UI T67),
// with the plans beside it that pay for the month it sets aside. The start itself is in
// sidecar_enclave_launch.go and sidecar_enclave_launch_flow.go.

func newSidecarComputePlansLaunch(self *SidecarComputePlansViewController) *sidecarEnclaveLaunchFlow[sidecarComputePlansState] {
	return &sidecarEnclaveLaunchFlow[sidecarComputePlansState]{
		view:          self.sidecarView,
		source:        self.source,
		launchOf:      func(state *sidecarComputePlansState) *sidecarComputeLaunchState { return &state.launch },
		catalogOf:     func(state *sidecarComputePlansState) *sidecarComputeCatalog { return state.catalog },
		setCatalog:    self.setCatalog,
		isOpen:        func(state *sidecarComputePlansState) bool { return state.sheet != SidecarComputeSheetNone },
		unfunded:      self.payForReserve,
		unfundedAfter: func() { self.readStore(false) },
	}
}

// Opens T67, for the network's mail and search (SidecarComputeSheetIndexer) or
// for agents (SidecarComputeSheetTask), as the person's tap asks. It compares
// the clouds they connected too.
func (self *SidecarComputePlansViewController) OpenEnclave(sheet string) {
	self.do(func() {
		self.openEnclave(sheet, true)
	})
}

// asked is false where no tap of the person's opens it.
func (self *SidecarComputePlansViewController) openEnclave(sheet string, asked bool) {
	role := sidecarComputeRoleOf(sheet)
	if role == "" || self.current().purchase.running() || self.current().launch.state == SidecarComputeLaunchStarting {
		return
	}
	self.change(func(state *sidecarComputePlansState) {
		state.closeSheet()
		state.sheet = sheet
		state.action = "enclave"
		state.launch.open(role, asked)
	})
	self.launch.read(false)
}

func (self *SidecarComputePlansViewController) SetEnclaveName(name string) {
	self.launch.setName(name)
}

func (self *SidecarComputePlansViewController) SetEnclaveShape(shape string) {
	self.launch.setShape(shape)
}

// Chooses the seller of a row (SidecarComputeSellerRow.Provider).
func (self *SidecarComputePlansViewController) ChooseSeller(provider string) {
	self.launch.chooseSeller(provider)
}

func (self *SidecarComputePlansViewController) SetReserve(reserve bool) {
	self.launch.setReserve(reserve)
}

// Chooses the saved enclave to start again, or a new one with "".
func (self *SidecarComputePlansViewController) ChooseEnclave(enclaveId string) {
	enclaveId = idTextOf(enclaveId)
	self.launch.chooseEnclave(enclaveId)
}

// Shows only the sellers whose name has the text.
func (self *SidecarComputePlansViewController) SearchSellers(text string) {
	self.launch.searchSellers(text)
}

func (self *SidecarComputePlansViewController) MoreSellers() {
	self.launch.moreSellers()
}

// Leaves a review or a start that waits for the page of the privacy tiers. What was
// chosen stays, and the terms where they were shown.
func (self *SidecarComputePlansViewController) CancelStart() {
	self.launch.cancelStart()
}

// Opens what pays for the month. The choice is kept, and its sheet comes back
// once it is paid for. Called in a change.
func (self *SidecarComputePlansViewController) payForReserve(state *sidecarComputePlansState) {
	sheet := state.sheet
	state.closeSheet()
	state.launch.returnSheet = sheet
	state.sheet = SidecarComputeSheetPlans
	state.action = "enclave"
	state.byAction = true
	state.resolving = true
	self.resolve(state)
}
