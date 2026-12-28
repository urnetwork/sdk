//go:build !ios_extension

package sdk

// sidecar_enclave_launch.go -- starting an enclave (DESIGN-UI T67): what the person
// types and chooses, the sellers side by side, the month set aside, a review of what the
// device itself says it would start, and the start. The rules of an offer are in
// sidecar_compute_plans_enclave.go, the reads and acts in sidecar_enclave_launch_flow.go.
// The plan sheets have it (sidecar_compute_plans_launch.go), and in ur.io's page a
// controller of its own (sidecar_enclave_launch_page_js.go): the plans there are the
// account's, and a start is the page's own core's.
//
// No seller is chosen for the person. What was typed and chosen is kept while a
// payment is made, and over a restart by this device
// (sidecar_compute_plans_kept.go). A start is sent
// once: after a lost answer the enclaves are read, and never started again.

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// Where a start reads and acts. The device checks every term and every right again
// before it acts, and a start needs the person's approval there.
type sidecarComputeEnclaveSource interface {
	sidecarModelTiersNeed
	// The network's prices, and its balance.
	tiers(ctx context.Context) (*sidecarComputeCatalog, error)
	balance(ctx context.Context) (*sidecarComputeAmounts, error)
	// The saved enclaves of the member.
	enclaves(ctx context.Context) ([]sidecarComputeEnclave, error)
	// The shape the network's mail needs now.
	indexerShape(ctx context.Context) (string, error)
	// The verified listing, in its own order.
	machines(ctx context.Context) ([]sidecarComputeMachine, error)
	// Prices of the clouds the person connected, to compare: none for no answer.
	clouds(ctx context.Context, role string, shape string) []sidecarComputeCloudOffer
	// Whether clouds is read only when the person asks, as `ur daemon` has it
	// (owner decision 1100).
	cloudsWait() bool
	// What the device would start. It changes nothing.
	launchPlan(ctx context.Context, spec sidecarComputeLaunchSpec) (*sidecarComputeLaunchPlan, error)
	// Starts exactly the plan, after the person's approval on the device.
	launch(ctx context.Context, plan *sidecarComputeLaunchPlan) error
}

// The device's own terms, and the answer they came in, which alone starts them.
type sidecarComputeLaunchPlan struct {
	terms   *sidecarComputeLaunchTerms
	restart bool
	origin  any
}

// Where a start stands (SidecarComputeLaunch.State). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarComputeLaunchChoosing = ""
	// the device reads the terms
	SidecarComputeLaunchChecking = "checking"
	// the terms are shown
	SidecarComputeLaunchReview = "review"
	// sent, and waiting for the approval
	SidecarComputeLaunchStarting = "starting"
	SidecarComputeLaunchStarted  = "started"
)

// More acts and reasons of the button, for T67.
const (
	// read the terms of what was chosen
	SidecarComputeActReview = "review"
	// start exactly what is shown
	SidecarComputeActStart = "start"

	SidecarComputeReasonNameNeeded   = "name_needed"
	SidecarComputeReasonChooseSeller = "choose_seller"
	// no seller has the shape at a price that agrees with itself
	SidecarComputeReasonNoSellers = "no_sellers"
	// this network keeps its settings and files on its own devices, so we rent it
	// no cloud computer: one in the person's own cloud is what it can have
	SidecarComputeReasonNoRoom = "no_room"
)

// The listing's answer to a network that is rented no cloud computer of ours. It is
// no failed read.
var errSidecarComputeNoRoom = errors.New("compute: this network is rented no cloud computer")

// The sellers shown before MoreSellers: what one page holds in T67's large
// layout.
const sidecarComputeSellerPageCount = 100

// What the person typed and chose. It survives a payment and a restart.
type sidecarComputeLaunchDraft struct {
	Name     string `json:"name"`
	Shape    string `json:"shape"`
	Provider string `json:"provider"`
	// the saved enclave to start again, "" for a new one
	RestartId string `json:"restart_id"`
	Reserve   bool   `json:"reserve"`
	// the person set the reserve; else it follows the enclave's kind
	ReserveSet bool `json:"reserve_set"`
	// the person chose a new enclave over the saved one
	New bool `json:"new"`
}

// A start in its view's state. Immutable once set.
type sidecarComputeLaunchState struct {
	role         string
	read         sidecarRead
	enclaves     []sidecarComputeEnclave
	reserves     []sidecarComputeReserve
	indexerShape string
	machines     []sidecarComputeMachine
	// the listing did not answer, which is not the same as no seller
	machinesFailed bool
	// none is rented to this network
	noRoom bool
	clouds []sidecarComputeCloudOffer
	// the person asked for clouds, and no read has answered since; and none was
	// read, for want of that
	cloudsAsked bool
	cloudsWait  bool

	drafts      map[string]sidecarComputeLaunchDraft
	search      string
	sellerCount int

	state   string
	errorId string
	// with SidecarComputeErrorDeviceLimit: how many devices the plan lets connect at once
	deviceLimit int64
	terms       *sidecarComputeLaunchTerms
	restart     bool
	// the start waits for the page of the privacy tiers
	needsTiers bool
	// the sheet to come back to after a payment for the reserve, "" for none, which
	// only the plan sheets have
	returnSheet string
}

// The kind of enclave that a sheet starts, "" for another sheet.
func sidecarComputeRoleOf(sheet string) string {
	switch sheet {
	case SidecarComputeSheetIndexer:
		return sidecarComputeRoleIndexer
	case SidecarComputeSheetTask:
		return sidecarComputeRoleTask
	}
	return ""
}

func (self *sidecarComputeLaunchState) draft() sidecarComputeLaunchDraft {
	draft, held := self.drafts[self.role]
	if !held && self.role == sidecarComputeRoleIndexer {
		draft.Name = "mail-indexer"
	}
	return draft
}

func (self *sidecarComputeLaunchState) setDraft(draft sidecarComputeLaunchDraft) {
	drafts := map[string]sidecarComputeLaunchDraft{self.role: draft}
	for role, other := range self.drafts {
		if role != self.role {
			drafts[role] = other
		}
	}
	self.drafts = drafts
	self.clearReview()
}

func (self *sidecarComputeLaunchState) clearReview() {
	self.state = SidecarComputeLaunchChoosing
	self.fail(nil)
	self.terms = nil
	self.restart = false
	self.needsTiers = false
}

// Says why nothing was started, or nothing for no error.
func (self *sidecarComputeLaunchState) fail(err error) {
	self.errorId, self.deviceLimit = SidecarComputeErrorNone, 0
	if err != nil {
		self.errorId, _ = sidecarComputeActErrorOf(err)
	}
	if refusal := (*sidecarComputeActError)(nil); errors.As(err, &refusal) {
		self.deviceLimit = refusal.deviceLimit
	}
}

// The saved enclave to start again, nil for a new one. An indexer that is there
// already goes on where it was, unless the person chose a new one.
func (self *sidecarComputeLaunchState) restarting() *sidecarComputeEnclave {
	draft := self.draft()
	for i := range self.enclaves {
		enclave := &self.enclaves[i]
		if !enclave.restartable() || enclave.role != self.role {
			continue
		}
		if enclave.enclaveId == draft.RestartId || draft.RestartId == "" && !draft.New && self.role == sidecarComputeRoleIndexer {
			return enclave
		}
	}
	return nil
}

// The shapes to choose from, the ones with an offer. An indexer has the one its
// mail needs.
func (self *sidecarComputeLaunchState) shapes(catalog *sidecarComputeCatalog) []string {
	if self.role == sidecarComputeRoleIndexer {
		if self.indexerShape == "" {
			return nil
		}
		return []string{self.indexerShape}
	}
	market := self.market(catalog)
	shapes := []string{}
	add := func(shape string) {
		if shape != "" && !slices.Contains(shapes, shape) && 0 < len(market.offers(shape, nil)) {
			shapes = append(shapes, shape)
		}
	}
	for _, seller := range market.sellers {
		add(seller.shape)
	}
	for _, cloud := range market.clouds {
		add(cloud.shape)
	}
	return shapes
}

func (self *sidecarComputeLaunchState) market(catalog *sidecarComputeCatalog) *sidecarComputeEnclaveMarket {
	market := &sidecarComputeEnclaveMarket{machines: self.machines, clouds: self.clouds}
	if catalog != nil {
		market.sellers = catalog.sellers
	}
	return market
}

// The privacy tier of a seller, "" where nothing says one.
func (self *sidecarComputeLaunchState) tierId(catalog *sidecarComputeCatalog, provider string) string {
	if catalog == nil {
		return ""
	}
	return catalog.tierIds.of(sidecarModelTierFamilyEnclave, provider)
}

// Whether the privacy tier of a seller is off, so that no enclave of its is started.
func (self *sidecarComputeLaunchState) tierOff(catalog *sidecarComputeCatalog, provider string) bool {
	return catalog != nil && catalog.tierIds.isOff(sidecarModelTierFamilyEnclave, provider)
}

// The shape shown: the saved enclave's, the chosen one, or the first.
func (self *sidecarComputeLaunchState) shape(catalog *sidecarComputeCatalog) string {
	if restart := self.restarting(); restart != nil {
		return restart.shape
	}
	shapes := self.shapes(catalog)
	if shape := self.draft().Shape; slices.Contains(shapes, shape) {
		return shape
	}
	if 0 < len(shapes) {
		return shapes[0]
	}
	return ""
}

// Whether the month is set aside: as the person set it, else on for an indexer
// and an enclave with a keeper, and off for a task's.
func (self *sidecarComputeLaunchState) reserve() bool {
	draft := self.draft()
	if draft.ReserveSet {
		return draft.Reserve
	}
	restart := self.restarting()
	return self.role == sidecarComputeRoleIndexer || restart != nil && restart.keeper
}

// What is chosen now, nil while no seller is. A saved enclave keeps the seller
// it was made with, which is no choice of a new one.
func (self *sidecarComputeLaunchState) choice(catalog *sidecarComputeCatalog) *sidecarComputeLaunchChoice {
	restart := self.restarting()
	draft := self.draft()
	provider, name := draft.Provider, strings.TrimSpace(draft.Name)
	if restart != nil {
		provider, name = restart.provider, restart.name
	}
	for _, offer := range self.market(catalog).offers(self.shape(catalog), restart) {
		if offer.cloud == nil && provider != "" && offer.seller.provider == provider && !self.tierOff(catalog, provider) {
			return &sidecarComputeLaunchChoice{
				name: name, role: self.role, indexerShape: self.indexerShape,
				reserve: self.reserve(), offer: offer, restart: restart,
			}
		}
	}
	return nil
}

func (self *sidecarComputeLaunchChoice) offerId() string {
	machine, restart := sidecarComputeMachine{}, sidecarComputeEnclave{}
	if self.offer.machine != nil {
		machine = *self.offer.machine
	}
	if self.restart != nil {
		restart = *self.restart
	}
	return sidecarDigestOf("enclave", self.name, self.role, self.reserve, self.offer.seller, machine, restart)
}

// What the button of a start does, or why it does nothing.
func (self *sidecarComputeLaunchState) button(catalog *sidecarComputeCatalog) sidecarComputeButton {
	off := func(act string, reason string) sidecarComputeButton {
		return sidecarComputeButton{act: act, state: SidecarComputeButtonOff, reason: reason}
	}
	switch self.state {
	case SidecarComputeLaunchChecking:
		return sidecarComputeButton{act: SidecarComputeActReview, state: SidecarComputeButtonBusy}
	case SidecarComputeLaunchStarting:
		return sidecarComputeButton{act: SidecarComputeActStart, state: SidecarComputeButtonBusy}
	case SidecarComputeLaunchStarted:
		return sidecarComputeButton{}
	case SidecarComputeLaunchReview:
		if self.needsTiers {
			return sidecarComputeButton{act: SidecarComputeActStart, state: SidecarComputeButtonBusy}
		}
		return sidecarComputeButton{
			act: SidecarComputeActStart, state: SidecarComputeButtonReady, nanoUsd: self.terms.reserveNanoUsd,
			offerId: sidecarDigestOf("terms", *self.terms),
		}
	}
	if self.needsTiers {
		return sidecarComputeButton{act: SidecarComputeActReview, state: SidecarComputeButtonBusy}
	}
	retry := sidecarComputeButton{act: SidecarComputeActRetry, state: SidecarComputeButtonReady}
	if !self.read.answered {
		if self.read.failed || self.read.offline || self.read.hidden != "" {
			return retry
		}
		return off(SidecarComputeActReview, SidecarComputeReasonLoading)
	}
	choice := self.choice(catalog)
	switch {
	case choice != nil && (choice.name == "" || !sidecarComputeLine(choice.name)):
		return off(SidecarComputeActReview, SidecarComputeReasonNameNeeded)
	case choice != nil:
		return sidecarComputeButton{
			act: SidecarComputeActReview, state: SidecarComputeButtonReady, offerId: choice.offerId(),
		}
	case self.machinesFailed:
		return retry
	case len(self.market(catalog).offers(self.shape(catalog), self.restarting())) == 0:
		return off(SidecarComputeActReview, self.sellersReason())
	}
	return off(SidecarComputeActReview, SidecarComputeReasonChooseSeller)
}

// Why no seller has the shape.
func (self *sidecarComputeLaunchState) sellersReason() string {
	if self.noRoom {
		return SidecarComputeReasonNoRoom
	}
	return SidecarComputeReasonNoSellers
}
