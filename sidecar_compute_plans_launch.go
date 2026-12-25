//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_plans_launch.go -- starting an enclave from its sheet
// (DESIGN-UI T67): the sellers side by side, the month set aside, a review of
// what the device itself says it would start, its signed disclosure, and the
// start. The rules are in sidecar_compute_plans_enclave.go.
//
// No seller is chosen for the person. What was typed and chosen is kept while a
// payment is made, and over a restart by the app (SavedState). A start is sent
// once: after a lost answer the enclaves are read, and never started again.

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

// Where T67 reads and acts. The device checks every term and every right again
// before it acts, and a start needs the person's approval there.
type sidecarComputeEnclaveSource interface {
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
	// The signed disclosure of the provider at the version, as the member signed
	// in here must acknowledge it, in the locale of Sidecar.SetDisclosureLocale.
	disclosure(ctx context.Context, provider string, version int64) (*sidecarComputeDisclosure, error)
	// Records that the text was shown, and then that the person acknowledged it.
	markDisclosure(ctx context.Context, disclosure *sidecarComputeDisclosure, acknowledged bool) error
}

// The device's own terms, and the answer they came in, which alone starts them.
type sidecarComputeLaunchPlan struct {
	terms   *sidecarComputeLaunchTerms
	restart bool
	origin  any
}

// A disclosure's signed text.
type sidecarComputeDisclosure struct {
	id      string
	version int64
	label   string
	asks    string
	summary string
	exposed []string
	private []string
	// the source's own review, which marks it
	origin any
}

// Where a start stands (SidecarComputeLaunch.State). Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarComputeLaunchChoosing = ""
	// the device reads the terms
	SidecarComputeLaunchChecking = "checking"
	// the terms are shown, and with a disclosure its text first
	SidecarComputeLaunchReview = "review"
	// sent, and waiting for the approval
	SidecarComputeLaunchStarting = "starting"
	SidecarComputeLaunchStarted  = "started"
)

// More acts and reasons of the button, for T67.
const (
	// read the terms of what was chosen
	SidecarComputeActReview = "review"
	// the disclosure was read and is accepted
	SidecarComputeActAcknowledge = "acknowledge"
	// start exactly what is shown
	SidecarComputeActStart = "start"

	SidecarComputeReasonNameNeeded   = "name_needed"
	SidecarComputeReasonChooseSeller = "choose_seller"
	// no seller has the shape at a price that agrees with itself
	SidecarComputeReasonNoSellers = "no_sellers"
	// this network keeps its settings and files on its own devices, so we rent it
	// no cloud computer: one in the person's own cloud is what it can have
	SidecarComputeReasonNoRoom = "no_room"
	// the disclosure is not on the screen yet (DisclosureShown)
	SidecarComputeReasonDisclosure = "disclosure"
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

// T67 in the controller's state. Immutable once set.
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

	state           string
	errorId         string
	terms           *sidecarComputeLaunchTerms
	restart         bool
	disclosure      *sidecarComputeDisclosure
	disclosureShown bool
	// the start waits for the page of the privacy tiers
	needsTiers bool
	// the sheet to come back to after a payment for the reserve, "" for none
	returnSheet string
}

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
	self.errorId = SidecarComputeErrorNone
	self.terms = nil
	self.restart = false
	self.disclosure = nil
	self.disclosureShown = false
	self.needsTiers = false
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
func (self *sidecarComputePlansState) launchShapes() []string {
	launch := &self.launch
	if launch.role == sidecarComputeRoleIndexer {
		if launch.indexerShape == "" {
			return nil
		}
		return []string{launch.indexerShape}
	}
	market := self.launchMarket()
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

func (self *sidecarComputePlansState) launchMarket() *sidecarComputeEnclaveMarket {
	market := &sidecarComputeEnclaveMarket{machines: self.launch.machines, clouds: self.launch.clouds}
	if self.catalog != nil {
		market.sellers = self.catalog.sellers
	}
	return market
}

// The privacy tier of a seller, "" where nothing says one.
func (self *sidecarComputePlansState) launchTierId(provider string) string {
	if self.catalog == nil {
		return ""
	}
	return self.catalog.tierIds.of(sidecarModelTierFamilyEnclave, provider)
}

// Whether the privacy tier of a seller is off, so that no enclave of its is started.
func (self *sidecarComputePlansState) launchTierOff(provider string) bool {
	return self.catalog != nil && self.catalog.tierIds.isOff(sidecarModelTierFamilyEnclave, provider)
}

// The shape shown: the saved enclave's, the chosen one, or the first.
func (self *sidecarComputePlansState) launchShape() string {
	if restart := self.launch.restarting(); restart != nil {
		return restart.shape
	}
	shapes := self.launchShapes()
	if shape := self.launch.draft().Shape; slices.Contains(shapes, shape) {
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
func (self *sidecarComputePlansState) launchChoice() *sidecarComputeLaunchChoice {
	restart := self.launch.restarting()
	draft := self.launch.draft()
	provider, name := draft.Provider, strings.TrimSpace(draft.Name)
	if restart != nil {
		provider, name = restart.provider, restart.name
	}
	for _, offer := range self.launchMarket().offers(self.launchShape(), restart) {
		if offer.cloud == nil && provider != "" && offer.seller.provider == provider && !self.launchTierOff(provider) {
			return &sidecarComputeLaunchChoice{
				name: name, role: self.launch.role, indexerShape: self.launch.indexerShape,
				reserve: self.launch.reserve(), offer: offer, restart: restart,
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

// What the button of T67 does, or why it does nothing.
func (self *sidecarComputePlansState) launchButton() sidecarComputeButton {
	launch := &self.launch
	off := func(act string, reason string) sidecarComputeButton {
		return sidecarComputeButton{act: act, state: SidecarComputeButtonOff, reason: reason}
	}
	switch launch.state {
	case SidecarComputeLaunchChecking:
		return sidecarComputeButton{act: SidecarComputeActReview, state: SidecarComputeButtonBusy}
	case SidecarComputeLaunchStarting:
		return sidecarComputeButton{act: SidecarComputeActStart, state: SidecarComputeButtonBusy}
	case SidecarComputeLaunchStarted:
		return sidecarComputeButton{}
	case SidecarComputeLaunchReview:
		if launch.needsTiers {
			return sidecarComputeButton{act: SidecarComputeActStart, state: SidecarComputeButtonBusy}
		}
		act := SidecarComputeActStart
		if launch.disclosure != nil {
			act = SidecarComputeActAcknowledge
			if !launch.disclosureShown {
				return off(act, SidecarComputeReasonDisclosure)
			}
		}
		return sidecarComputeButton{
			act: act, state: SidecarComputeButtonReady, nanoUsd: launch.terms.reserveNanoUsd,
			offerId: sidecarDigestOf("terms", *launch.terms),
		}
	}
	if launch.needsTiers {
		return sidecarComputeButton{act: SidecarComputeActReview, state: SidecarComputeButtonBusy}
	}
	retry := sidecarComputeButton{act: SidecarComputeActRetry, state: SidecarComputeButtonReady}
	if !launch.read.answered {
		if launch.read.failed || launch.read.offline || launch.read.hidden != "" {
			return retry
		}
		return off(SidecarComputeActReview, SidecarComputeReasonLoading)
	}
	choice := self.launchChoice()
	switch {
	case choice != nil && (choice.name == "" || !sidecarComputeLine(choice.name)):
		return off(SidecarComputeActReview, SidecarComputeReasonNameNeeded)
	case choice != nil:
		return sidecarComputeButton{
			act: SidecarComputeActReview, state: SidecarComputeButtonReady, offerId: choice.offerId(),
		}
	case launch.machinesFailed:
		return retry
	case len(self.launchMarket().offers(self.launchShape(), launch.restarting())) == 0:
		return off(SidecarComputeActReview, self.launch.sellersReason())
	}
	return off(SidecarComputeActReview, SidecarComputeReasonChooseSeller)
}

// -- the sheet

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
		if state.launch.role != role {
			state.launch = sidecarComputeLaunchState{role: role, drafts: state.launch.drafts}
		}
		state.launch.clearReview()
		state.launch.sellerCount = sidecarComputeSellerPageCount
		state.launch.search = ""
		state.launch.cloudsAsked = asked
	})
	self.readEnclaves(false)
}

type sidecarComputeEnclaveAnswer struct {
	catalog  *sidecarComputeCatalog
	enclaves []sidecarComputeEnclave
	reserves []sidecarComputeReserve
	market   sidecarComputeMarketAnswer
	// the market was read
	priced bool
}

// What a new enclave is chosen from. A saved indexer needs none of it.
type sidecarComputeMarketAnswer struct {
	indexerShape   string
	machines       []sidecarComputeMachine
	machinesFailed bool
	noRoom         bool
	clouds         []sidecarComputeCloudOffer
	cloudsWait     bool
}

// Whether a read now may compare the clouds the person connected.
func (self *SidecarComputePlansViewController) comparesClouds() bool {
	return self.current().launch.cloudsAsked || !self.source.cloudsWait()
}

func (self *SidecarComputePlansViewController) readMarket(ctx context.Context, role string, catalog *sidecarComputeCatalog, compare bool) (sidecarComputeMarketAnswer, error) {
	market := sidecarComputeMarketAnswer{}
	shapes := []string{}
	if role == sidecarComputeRoleIndexer {
		shape, err := self.source.indexerShape(ctx)
		if err != nil {
			return market, err
		}
		market.indexerShape = shape
		shapes = append(shapes, shape)
	} else {
		for _, seller := range catalog.sellers {
			shapes = append(shapes, seller.shape)
		}
		for _, month := range catalog.shapeMonths {
			shapes = append(shapes, month.shape)
		}
		slices.Sort(shapes)
		shapes = slices.Compact(shapes)
	}
	machines, err := self.source.machines(ctx)
	market.noRoom = errors.Is(err, errSidecarComputeNoRoom)
	market.machines, market.machinesFailed = machines, err != nil && !market.noRoom
	market.cloudsWait = !compare
	if compare {
		for _, shape := range shapes {
			market.clouds = append(market.clouds, sidecarComputeCloudOffersFor(self.source.clouds(ctx, role, shape), shape)...)
		}
	}
	return market, ctx.Err()
}

func (self *SidecarComputePlansViewController) readEnclaves(asked bool) {
	role := self.current().launch.role
	self.change(func(state *sidecarComputePlansState) {
		state.launch.read.begin(asked)
		state.launch.cloudsAsked = state.launch.cloudsAsked || asked
	})
	compare := self.comparesClouds()
	sidecarViewAsk(self.sidecarView, &self.enclaveAsks, func(ctx context.Context) (sidecarComputeEnclaveAnswer, error) {
		answer := sidecarComputeEnclaveAnswer{}
		catalog, err := self.source.tiers(ctx)
		if err != nil {
			return answer, err
		}
		answer.catalog = catalog.readable()
		enclaves, err := self.source.enclaves(ctx)
		if err != nil {
			return answer, err
		}
		running := false
		for _, enclave := range enclaves {
			if enclave.role == role && (enclave.restartable() || enclave.running()) {
				answer.enclaves = append(answer.enclaves, enclave)
				running = running || enclave.running()
			}
		}
		if running {
			// only the date of a running one's month needs it
			if amounts, err := self.source.balance(ctx); err == nil {
				answer.reserves = amounts.reserves
			}
		}
		if role == sidecarComputeRoleIndexer && 0 < len(answer.enclaves) {
			return answer, nil
		}
		answer.market, err = self.readMarket(ctx, role, answer.catalog, compare)
		answer.priced = true
		return answer, err
	}, func(answer sidecarComputeEnclaveAnswer, err error) {
		if err != nil {
			self.change(func(state *sidecarComputePlansState) {
				state.launch.cloudsAsked = false
				if state.launch.read.fail(err, self.enclavesAnsweredAt) {
					state.launch = sidecarComputeLaunchState{role: role, drafts: state.launch.drafts, read: state.launch.read}
				}
			})
			return
		}
		self.setCatalog(answer.catalog)
		self.enclavesAnsweredAt = time.Now()
		self.change(func(state *sidecarComputePlansState) {
			sidecarReadAnswered(state, func(state *sidecarComputePlansState) *sidecarRead {
				return &state.launch.read
			}, self.enclavesAnsweredAt, func() bool {
				state.launch.enclaves = answer.enclaves
				state.launch.reserves = answer.reserves
				state.launch.setMarket(answer.market)
				// a saved indexer needs no market: the person's ask is kept for a new one
				state.launch.cloudsAsked = state.launch.cloudsAsked && !answer.priced
				return false
			})
		})
	})
}

// Why no seller has the shape.
func (self *sidecarComputeLaunchState) sellersReason() string {
	if self.noRoom {
		return SidecarComputeReasonNoRoom
	}
	return SidecarComputeReasonNoSellers
}

func (self *sidecarComputeLaunchState) setMarket(market sidecarComputeMarketAnswer) {
	self.indexerShape = market.indexerShape
	self.machines = market.machines
	self.machinesFailed = market.machinesFailed
	self.noRoom = market.noRoom
	self.clouds = market.clouds
	self.cloudsWait = market.cloudsWait
}

// Changes what is chosen. Every change takes a review back.
func (self *SidecarComputePlansViewController) draft(change func(draft *sidecarComputeLaunchDraft)) {
	self.do(func() {
		if self.current().launch.state == SidecarComputeLaunchStarting {
			return
		}
		self.launchAsks.drop()
		readMarket := false
		self.change(func(state *sidecarComputePlansState) {
			draft := state.launch.draft()
			change(&draft)
			state.launch.setDraft(draft)
			readMarket = draft.New && state.launch.role == sidecarComputeRoleIndexer && state.launch.indexerShape == ""
		})
		if readMarket {
			self.readNewIndexer()
		}
	})
}

// A new indexer beside a saved one needs what the sheet did not read before.
func (self *SidecarComputePlansViewController) readNewIndexer() {
	catalog := self.current().catalog
	if catalog == nil {
		return
	}
	self.change(func(state *sidecarComputePlansState) {
		state.launch.read = sidecarRead{}
	})
	compare := self.comparesClouds()
	sidecarViewAsk(self.sidecarView, &self.enclaveAsks, func(ctx context.Context) (sidecarComputeMarketAnswer, error) {
		return self.readMarket(ctx, sidecarComputeRoleIndexer, catalog, compare)
	}, func(market sidecarComputeMarketAnswer, err error) {
		self.change(func(state *sidecarComputePlansState) {
			state.launch.cloudsAsked = false
			if err != nil {
				state.launch.read.fail(err, self.enclavesAnsweredAt)
				return
			}
			state.launch.read.answer(false)
			state.launch.setMarket(market)
		})
	})
}

func (self *SidecarComputePlansViewController) SetEnclaveName(name string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Name = name
	})
}

func (self *SidecarComputePlansViewController) SetEnclaveShape(shape string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Shape = shape
		// another shape's machine is another choice
		draft.Provider = ""
	})
}

// Chooses the seller of a row (SidecarComputeSellerRow.Provider).
func (self *SidecarComputePlansViewController) ChooseSeller(provider string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Provider = provider
	})
}

func (self *SidecarComputePlansViewController) SetReserve(reserve bool) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Reserve = reserve
		draft.ReserveSet = true
	})
}

// Chooses the saved enclave to start again, or a new one with "".
func (self *SidecarComputePlansViewController) ChooseEnclave(enclaveId string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.RestartId = enclaveId
		draft.New = enclaveId == ""
		draft.ReserveSet = false
	})
}

// Shows only the sellers whose name has the text.
func (self *SidecarComputePlansViewController) SearchSellers(text string) {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			state.launch.search = text
			state.launch.sellerCount = sidecarComputeSellerPageCount
		})
	})
}

func (self *SidecarComputePlansViewController) MoreSellers() {
	self.do(func() {
		self.change(func(state *sidecarComputePlansState) {
			if state.launch.sellerCount < math.MaxInt32 {
				state.launch.sellerCount += sidecarComputeSellerPageCount
			}
		})
	})
}

// -- the review and the start

type sidecarComputeReviewAnswer struct {
	catalog *sidecarComputeCatalog
	market  *sidecarComputeMarketAnswer
	// the month does not fit in the balance
	short      bool
	plan       *sidecarComputeLaunchPlan
	disclosure *sidecarComputeDisclosure
}

// Reads everything of the choice anew, then what the device would start. Any
// difference from what was chosen goes back to the choice.
func (self *SidecarComputePlansViewController) reviewLaunch() {
	state := self.current()
	choice := state.launchChoice()
	clouds, cloudsWait := state.launch.clouds, state.launch.cloudsWait
	self.change(func(state *sidecarComputePlansState) {
		state.launch.clearReview()
		state.launch.state = SidecarComputeLaunchChecking
	})
	changed := &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	sidecarViewAsk(self.sidecarView, &self.launchAsks, func(ctx context.Context) (sidecarComputeReviewAnswer, error) {
		answer := sidecarComputeReviewAnswer{}
		catalog, err := self.source.tiers(ctx)
		if err != nil {
			return answer, err
		}
		answer.catalog = catalog.readable()
		if choice.reserve {
			// a balance that can't be read does not stop the start: the device
			// and the service check the money again
			amounts, err := self.source.balance(ctx)
			if err == nil && amounts.availableNanoUsd < choice.offer.seller.reserveNanoUsd {
				answer.short = true
				return answer, nil
			}
		}
		market := &sidecarComputeEnclaveMarket{sellers: answer.catalog.sellers}
		if choice.restart == nil {
			read, err := self.readMarket(ctx, choice.role, answer.catalog, false)
			if err != nil {
				return answer, err
			}
			read.clouds, read.cloudsWait = clouds, cloudsWait
			answer.market = &read
			market.machines = read.machines
			if choice.role == sidecarComputeRoleIndexer && read.indexerShape != choice.indexerShape {
				return answer, changed
			}
		}
		spec, stands := choice.spec(market)
		if !stands {
			return answer, changed
		}
		// the device plans nothing for an enclave before the page is accepted
		if err := self.source.askModelTiers(ctx); err != nil {
			return answer, err
		}
		plan, err := self.source.launchPlan(ctx, spec)
		if err != nil {
			return answer, err
		}
		if !choice.matches(plan.terms) {
			return answer, changed
		}
		if plan.terms.needsDisclosure {
			answer.disclosure, err = self.source.disclosure(ctx, plan.terms.provider, plan.terms.disclosureVersion)
			if err != nil {
				return answer, err
			}
		}
		answer.plan = plan
		return answer, nil
	}, func(answer sidecarComputeReviewAnswer, err error) {
		if answer.catalog != nil {
			self.setCatalog(answer.catalog)
		}
		self.plan = answer.plan
		self.change(func(state *sidecarComputePlansState) {
			state.launch.clearReview()
			if answer.market != nil {
				state.launch.setMarket(*answer.market)
			}
			switch {
			case errors.Is(err, errSidecarModelTiersNeeded):
				state.launch.needsTiers = true
			case err != nil:
				state.launch.errorId, _ = sidecarComputeActErrorOf(err)
			case answer.short:
				self.payForReserve(state)
			default:
				state.launch.state = SidecarComputeLaunchReview
				state.launch.terms = answer.plan.terms
				state.launch.restart = answer.plan.restart
				state.launch.disclosure = answer.disclosure
			}
		})
		if answer.short {
			self.readStore(false)
		}
		self.waitLaunchTiers()
	})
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

// The disclosure's text is on the screen. Only then can it be accepted.
func (self *SidecarComputePlansViewController) DisclosureShown(id string, version int64) {
	self.do(func() {
		disclosure := self.current().launch.disclosure
		if disclosure == nil || disclosure.id != id || disclosure.version != version || self.current().launch.disclosureShown {
			return
		}
		self.markDisclosure(disclosure, false)
	})
}

func (self *SidecarComputePlansViewController) markDisclosure(disclosure *sidecarComputeDisclosure, acknowledged bool) {
	sidecarViewSend(self.sidecarView, &self.launchSends, func(ctx context.Context) (bool, error) {
		return true, self.source.markDisclosure(ctx, disclosure, acknowledged)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarComputePlansState) {
			switch {
			case state.launch.disclosure == nil || state.launch.state != SidecarComputeLaunchReview:
			case err != nil:
				state.launch.clearReview()
				state.launch.errorId, _ = sidecarComputeActErrorOf(err)
			case acknowledged:
				state.launch.disclosure = nil
			default:
				state.launch.disclosureShown = true
			}
		})
	})
}

// Sends the start once. When its answer is lost the enclaves say whether it is
// there, and what they don't say stays unknown: nothing is started again.
func (self *SidecarComputePlansViewController) startEnclave() {
	plan := self.plan
	if plan == nil {
		return
	}
	self.plan = nil
	self.change(func(state *sidecarComputePlansState) {
		state.launch.state = SidecarComputeLaunchStarting
		state.launch.errorId = SidecarComputeErrorNone
	})
	sidecarViewSend(self.sidecarView, &self.launchSends, func(ctx context.Context) (bool, error) {
		if err := self.source.askModelTiers(ctx); err != nil {
			return false, err
		}
		err := self.source.launch(ctx, plan)
		if err == nil {
			return true, nil
		}
		if _, refused := sidecarComputeActErrorOf(err); refused || errors.Is(err, errSidecarModelTiersNeeded) {
			return false, err
		}
		enclaves, readErr := self.source.enclaves(ctx)
		if readErr != nil {
			return false, &sidecarComputeActError{id: SidecarComputeErrorUnanswered}
		}
		for _, enclave := range enclaves {
			if enclave.enclaveId == plan.terms.enclaveId && plan.terms.incarnation <= enclave.incarnation && enclave.state != sidecarComputeEnclaveStopped {
				return true, nil
			}
		}
		return false, &sidecarComputeActError{id: SidecarComputeErrorUnanswered}
	}, func(started bool, err error) {
		if errors.Is(err, errSidecarModelTiersNeeded) {
			self.needLaunchTiers(plan)
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			if started {
				state.launch.setDraft(sidecarComputeLaunchDraft{})
				delete(state.launch.drafts, state.launch.role)
				state.launch.state = SidecarComputeLaunchStarted
				return
			}
			state.launch.clearReview()
			state.launch.errorId, _ = sidecarComputeActErrorOf(err)
		})
		if self.current().sheet != SidecarComputeSheetNone {
			self.readEnclaves(false)
		}
	})
}

// The start was refused before anything of it, for want of the page of the privacy
// tiers. The terms stay as they were shown, and exactly they are started once the
// page is accepted.
func (self *SidecarComputePlansViewController) needLaunchTiers(plan *sidecarComputeLaunchPlan) {
	if self.current().launch.state != SidecarComputeLaunchStarting {
		return
	}
	self.plan = plan
	self.change(func(state *sidecarComputePlansState) {
		state.launch.state = SidecarComputeLaunchReview
		state.launch.needsTiers = true
	})
	self.waitLaunchTiers()
}

// Leaves a review or a start that waits for the page of the privacy tiers. What was
// chosen stays, and the terms where they were shown.
func (self *SidecarComputePlansViewController) CancelStart() {
	self.do(func() {
		self.launchTierWaits.drop()
		self.change(func(state *sidecarComputePlansState) {
			state.launch.needsTiers = false
		})
	})
}

// Goes on with what waits for the page: the review of a choice, which shows its
// terms, or the start of the terms that were shown. Every change of what is chosen,
// and closing the sheet, takes it back.
func (self *SidecarComputePlansViewController) waitLaunchTiers() {
	if !self.current().launch.needsTiers {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.launchTierWaits, self.source.waitModelTiers, func(accepted bool, err error) {
		if !accepted || err != nil || !self.current().launch.needsTiers {
			return
		}
		self.change(func(state *sidecarComputePlansState) {
			state.launch.needsTiers = false
		})
		if self.current().launch.state == SidecarComputeLaunchReview {
			self.startEnclave()
			return
		}
		self.reviewLaunch()
	})
}
