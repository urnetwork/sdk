//go:build !ios_extension && !sidecar_http && ((js && sidecar_page) || (sidecar_testhooks && linux && !android && !sdk_mobile_bind))

package sdk

// sidecar_enclave_launch_page.go -- starting an enclave from ur.io (DESIGN-UI T3, T67):
// the machines and their prices, who holds each, the month set aside, a review of what
// this browser's core would start, and the start, which the person approves with their
// passkey as every request of this browser. The rules are those of the apps' sheet
// (sidecar_enclave_launch.go).
//
// The plans that ur.io sells are the account's (sidecar_compute_plans_source_api.go), and
// not this page's. When the balance doesn't have the month to set aside, the start is
// unfunded: the page opens its plans, and says Refresh once they closed. What was chosen
// is kept. An app has none of this: natively only its tests build it.

import (
	"context"
	"time"
)

// The balance doesn't have the month to set aside (SidecarComputeLaunch.State).
const SidecarComputeLaunchUnfunded = "unfunded"

// Immutable once set.
type sidecarEnclaveLaunchState struct {
	// the kind of enclave to start, as the plan sheets name it, "" while closed
	sheet   string
	catalog *sidecarComputeCatalog
	launch  sidecarComputeLaunchState
}

type SidecarEnclaveLaunchListener interface {
	// The snapshot changed. Called on a Go thread.
	EnclaveLaunchChanged()
}

type sidecarEnclaveLaunchSource interface {
	sidecarViewMember
	sidecarComputeEnclaveSource
}

// The start of an enclave without the plans. It is safe for concurrent use.
type SidecarEnclaveLaunchViewController struct {
	*sidecarView[sidecarEnclaveLaunchState]

	flow *sidecarEnclaveLaunchFlow[sidecarEnclaveLaunchState]
}

func newSidecarEnclaveLaunchViewController(
	ctx context.Context,
	source sidecarEnclaveLaunchSource,
	settings *sidecarViewSettings,
) *SidecarEnclaveLaunchViewController {
	self := &SidecarEnclaveLaunchViewController{}
	self.sidecarView = newSidecarView(ctx, settings, sidecarEnclaveLaunchState{}, sidecarViewHooks[sidecarEnclaveLaunchState]{
		member: source,
		left: func(state *sidecarEnclaveLaunchState) {
			state.launch.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop: func() {
			self.change(func(state *sidecarEnclaveLaunchState) { state.launch.stop() })
		},
	})
	self.flow = &sidecarEnclaveLaunchFlow[sidecarEnclaveLaunchState]{
		view:      self.sidecarView,
		source:    source,
		launchOf:  func(state *sidecarEnclaveLaunchState) *sidecarComputeLaunchState { return &state.launch },
		catalogOf: func(state *sidecarEnclaveLaunchState) *sidecarComputeCatalog { return state.catalog },
		setCatalog: func(catalog *sidecarComputeCatalog) {
			self.change(func(state *sidecarEnclaveLaunchState) { state.catalog = catalog })
		},
		isOpen:   func(state *sidecarEnclaveLaunchState) bool { return state.sheet != SidecarComputeSheetNone },
		unfunded: func(state *sidecarEnclaveLaunchState) { state.launch.state = SidecarComputeLaunchUnfunded },
	}
	return self
}

func (self *SidecarEnclaveLaunchViewController) AddListener(listener SidecarEnclaveLaunchListener) Sub {
	return self.listen(listener.EnclaveLaunchChanged)
}

func (self *SidecarEnclaveLaunchViewController) start() {
	self.flow.waitTiers()
	if self.flow.isOpen(self.current()) {
		self.flow.read(false)
	}
}

// Shows the start of an enclave for agents (SidecarComputeSheetTask), or for the network's
// mail and search (SidecarComputeSheetIndexer), as it was left.
func (self *SidecarEnclaveLaunchViewController) Open(sheet string) {
	self.do(func() {
		role := sidecarComputeRoleOf(sheet)
		if role == "" || self.current().launch.state == SidecarComputeLaunchStarting {
			return
		}
		self.change(func(state *sidecarEnclaveLaunchState) {
			state.sheet = sheet
			state.launch.open(role, true)
		})
		self.flow.read(false)
	})
}

// Leaves the start. One that was sent goes on, and Open shows where it stands.
func (self *SidecarEnclaveLaunchViewController) Dismiss() {
	self.do(func() {
		self.flow.tierWaits.drop()
		self.change(func(state *sidecarEnclaveLaunchState) {
			state.sheet = SidecarComputeSheetNone
			if state.launch.state != SidecarComputeLaunchStarting {
				state.launch.clearReview()
			}
		})
	})
}

// Reads everything again, for the person's Retry and once they added credits.
func (self *SidecarEnclaveLaunchViewController) Refresh() {
	self.do(func() {
		state := self.current()
		if !self.flow.isOpen(state) {
			return
		}
		if state.launch.state == SidecarComputeLaunchUnfunded {
			self.change(func(state *sidecarEnclaveLaunchState) { state.launch.clearReview() })
		}
		self.flow.read(true)
	})
}

func (self *SidecarEnclaveLaunchViewController) SetEnclaveName(name string) {
	self.flow.setName(name)
}

func (self *SidecarEnclaveLaunchViewController) SetEnclaveShape(shape string) {
	self.flow.setShape(shape)
}

// Chooses the seller of a row (SidecarComputeSellerRow.Provider).
func (self *SidecarEnclaveLaunchViewController) ChooseSeller(provider string) {
	self.flow.chooseSeller(provider)
}

func (self *SidecarEnclaveLaunchViewController) SetReserve(reserve bool) {
	self.flow.setReserve(reserve)
}

// Chooses the saved enclave to start again, or a new one with "".
func (self *SidecarEnclaveLaunchViewController) ChooseEnclave(enclaveId string) {
	enclaveId = idTextOf(enclaveId)
	self.flow.chooseEnclave(enclaveId)
}

// Shows only the sellers whose name has the text.
func (self *SidecarEnclaveLaunchViewController) SearchSellers(text string) {
	self.flow.searchSellers(text)
}

func (self *SidecarEnclaveLaunchViewController) MoreSellers() {
	self.flow.moreSellers()
}

// Does what the button says, for exactly what is on the screen: offerId is the button's
// own as it was shown, and another starts nothing.
func (self *SidecarEnclaveLaunchViewController) Proceed(offerId string) {
	self.do(func() {
		if self.flow.isOpen(self.current()) {
			self.flow.proceed(offerId)
		}
	})
}

// Leaves a review or a start that waits for the page of the privacy tiers. What was
// chosen stays, and the terms where they were shown.
func (self *SidecarEnclaveLaunchViewController) CancelStart() {
	self.flow.cancelStart()
}

// The start at one moment. Immutable.
type SidecarEnclaveLaunchSnapshot struct {
	// Rises at every change, and is never 0.
	Version int64 `json:"version"`

	// SidecarComputeSheetTask or SidecarComputeSheetIndexer, "" while closed: then the
	// rest is empty.
	Sheet  string                `json:"sheet"`
	Button *SidecarComputeButton `json:"button"`
	Launch *SidecarComputeLaunch `json:"launch"`
	// The saved enclaves of the kind, to start again.
	Enclaves *SidecarComputeEnclaveRowList `json:"enclaves"`
	// The shapes to choose from, and the sellers of the one shown.
	Shapes  *StringList                  `json:"shapes"`
	Sellers *SidecarComputeSellerRowList `json:"sellers"`
}

func (self *SidecarEnclaveLaunchViewController) GetSnapshot() *SidecarEnclaveLaunchSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarEnclaveLaunchSnapshot{
		Version: version, Sheet: state.sheet, Button: &SidecarComputeButton{},
		Enclaves: NewSidecarComputeEnclaveRowList(), Shapes: NewStringList(), Sellers: NewSidecarComputeSellerRowList(),
	}
	if self.flow.isOpen(state) {
		button := state.launch.button(state.catalog)
		snapshot.Button = button.snapshot()
		snapshot.Launch = state.launch.show(state.catalog, snapshot.Enclaves, snapshot.Shapes, snapshot.Sellers)
	}
	return snapshot
}
