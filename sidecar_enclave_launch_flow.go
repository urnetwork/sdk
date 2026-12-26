//go:build !ios_extension

package sdk

// sidecar_enclave_launch_flow.go -- the reads and the acts of a start, in the view that
// shows it: the plan sheets (T67, sidecar_compute_plans_launch.go) and the start by
// itself in ur.io's page (sidecar_enclave_launch_page_js.go). The rules are in
// sidecar_enclave_launch.go.

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"
)

// What the person types and chooses is safe for concurrent use. The rest is for the
// view's goroutine.
type sidecarEnclaveLaunchFlow[S any] struct {
	view   *sidecarView[S]
	source sidecarComputeEnclaveSource
	// where the view keeps the start, and the catalog that its prices come from
	launchOf  func(state *S) *sidecarComputeLaunchState
	catalogOf func(state *S) *sidecarComputeCatalog
	// a newer catalog was read
	setCatalog func(catalog *sidecarComputeCatalog)
	// whether the start is on the screen
	isOpen func(state *S) bool
	// The balance doesn't have the month to set aside: what the view shows then, in the
	// change that ends the review, and what it does after that, nil for nothing.
	unfunded      func(state *S)
	unfundedAfter func()

	enclaveAsks sidecarViewAsks
	answeredAt  time.Time
	launchAsks  sidecarViewAsks
	launchSends sidecarViewSends
	tierWaits   sidecarViewAsks
	// the terms in review, which are started exactly as they came
	plan *sidecarComputeLaunchPlan
}

func (self *sidecarEnclaveLaunchFlow[S]) launch() *sidecarComputeLaunchState {
	return self.launchOf(self.view.current())
}

func (self *sidecarEnclaveLaunchFlow[S]) catalog() *sidecarComputeCatalog {
	return self.catalogOf(self.view.current())
}

func (self *sidecarEnclaveLaunchFlow[S]) change(change func(launch *sidecarComputeLaunchState)) {
	self.view.change(func(state *S) {
		change(self.launchOf(state))
	})
}

// Shows the start of a kind of enclave, as it was left. asked is false where no tap of
// the person's opens it. Called in a change, and read comes after it.
func (self *sidecarComputeLaunchState) open(role string, asked bool) {
	if self.role != role {
		*self = sidecarComputeLaunchState{role: role, drafts: self.drafts}
	}
	self.clearReview()
	self.sellerCount = sidecarComputeSellerPageCount
	self.search = ""
	self.cloudsAsked = asked
}

// The view stops: a review that it can't end is left. Called in a change.
func (self *sidecarComputeLaunchState) stop() {
	if self.state == SidecarComputeLaunchChecking {
		self.clearReview()
	}
	// the next start of the view reads by itself
	self.cloudsAsked = false
}

// Presses the button of the start, for exactly what was on the screen: offerId is the one
// shown with it. Another says that the terms changed, and does nothing.
func (self *sidecarEnclaveLaunchFlow[S]) proceed(offerId string) {
	button := self.launch().button(self.catalog())
	switch {
	case button.state != SidecarComputeButtonReady:
	case button.offerId != offerId:
		if button.offerId != "" && offerId != "" {
			self.change(func(launch *sidecarComputeLaunchState) {
				launch.errorId = SidecarComputeErrorTermsChanged
			})
		}
	case button.act == SidecarComputeActReview:
		self.review()
	case button.act == SidecarComputeActStart:
		self.start()
	case button.act == SidecarComputeActRetry:
		self.read(true)
	}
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
func (self *sidecarEnclaveLaunchFlow[S]) comparesClouds() bool {
	return self.launch().cloudsAsked || !self.source.cloudsWait()
}

func (self *sidecarEnclaveLaunchFlow[S]) readMarket(ctx context.Context, role string, catalog *sidecarComputeCatalog, compare bool) (sidecarComputeMarketAnswer, error) {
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

func (self *sidecarEnclaveLaunchFlow[S]) read(asked bool) {
	role := self.launch().role
	self.change(func(launch *sidecarComputeLaunchState) {
		launch.read.begin(asked)
		launch.cloudsAsked = launch.cloudsAsked || asked
	})
	compare := self.comparesClouds()
	sidecarViewAsk(self.view, &self.enclaveAsks, func(ctx context.Context) (sidecarComputeEnclaveAnswer, error) {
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
			self.change(func(launch *sidecarComputeLaunchState) {
				launch.cloudsAsked = false
				if launch.read.fail(err, self.answeredAt) {
					*launch = sidecarComputeLaunchState{role: role, drafts: launch.drafts, read: launch.read}
				}
			})
			return
		}
		self.setCatalog(answer.catalog)
		self.answeredAt = time.Now()
		self.change(func(launch *sidecarComputeLaunchState) {
			sidecarReadAnswered(launch, func(launch *sidecarComputeLaunchState) *sidecarRead {
				return &launch.read
			}, self.answeredAt, func() bool {
				launch.enclaves = answer.enclaves
				launch.reserves = answer.reserves
				launch.setMarket(answer.market)
				// a saved indexer needs no market: the person's ask is kept for a new one
				launch.cloudsAsked = launch.cloudsAsked && !answer.priced
				return false
			})
		})
	})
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
func (self *sidecarEnclaveLaunchFlow[S]) draft(change func(draft *sidecarComputeLaunchDraft)) {
	self.view.do(func() {
		if self.launch().state == SidecarComputeLaunchStarting {
			return
		}
		self.launchAsks.drop()
		readMarket := false
		self.change(func(launch *sidecarComputeLaunchState) {
			draft := launch.draft()
			change(&draft)
			launch.setDraft(draft)
			readMarket = draft.New && launch.role == sidecarComputeRoleIndexer && launch.indexerShape == ""
		})
		if readMarket {
			self.readNewIndexer()
		}
	})
}

// A new indexer beside a saved one needs what the sheet did not read before.
func (self *sidecarEnclaveLaunchFlow[S]) readNewIndexer() {
	catalog := self.catalog()
	if catalog == nil {
		return
	}
	self.change(func(launch *sidecarComputeLaunchState) {
		launch.read = sidecarRead{}
	})
	compare := self.comparesClouds()
	sidecarViewAsk(self.view, &self.enclaveAsks, func(ctx context.Context) (sidecarComputeMarketAnswer, error) {
		return self.readMarket(ctx, sidecarComputeRoleIndexer, catalog, compare)
	}, func(market sidecarComputeMarketAnswer, err error) {
		self.change(func(launch *sidecarComputeLaunchState) {
			launch.cloudsAsked = false
			if err != nil {
				launch.read.fail(err, self.answeredAt)
				return
			}
			launch.read.answer(false)
			launch.setMarket(market)
		})
	})
}

// What the person types and chooses, as the acts of the view that has it say it.

func (self *sidecarEnclaveLaunchFlow[S]) setName(name string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Name = name
	})
}

func (self *sidecarEnclaveLaunchFlow[S]) setShape(shape string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Shape = shape
		// another shape's machine is another choice
		draft.Provider = ""
	})
}

func (self *sidecarEnclaveLaunchFlow[S]) chooseSeller(provider string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Provider = provider
	})
}

func (self *sidecarEnclaveLaunchFlow[S]) setReserve(reserve bool) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.Reserve = reserve
		draft.ReserveSet = true
	})
}

func (self *sidecarEnclaveLaunchFlow[S]) chooseEnclave(enclaveId string) {
	self.draft(func(draft *sidecarComputeLaunchDraft) {
		draft.RestartId = enclaveId
		draft.New = enclaveId == ""
		draft.ReserveSet = false
	})
}

func (self *sidecarEnclaveLaunchFlow[S]) searchSellers(text string) {
	self.view.do(func() {
		self.change(func(launch *sidecarComputeLaunchState) {
			launch.search = text
			launch.sellerCount = sidecarComputeSellerPageCount
		})
	})
}

func (self *sidecarEnclaveLaunchFlow[S]) moreSellers() {
	self.view.do(func() {
		self.change(func(launch *sidecarComputeLaunchState) {
			if launch.sellerCount < math.MaxInt32 {
				launch.sellerCount += sidecarComputeSellerPageCount
			}
		})
	})
}

// -- the review and the start

type sidecarComputeReviewAnswer struct {
	catalog *sidecarComputeCatalog
	market  *sidecarComputeMarketAnswer
	// the month does not fit in the balance
	short bool
	plan  *sidecarComputeLaunchPlan
}

// Reads everything of the choice anew, then what the device would start. Any
// difference from what was chosen goes back to the choice.
func (self *sidecarEnclaveLaunchFlow[S]) review() {
	launch := self.launch()
	choice := launch.choice(self.catalog())
	clouds, cloudsWait := launch.clouds, launch.cloudsWait
	self.change(func(launch *sidecarComputeLaunchState) {
		launch.clearReview()
		launch.state = SidecarComputeLaunchChecking
	})
	changed := &sidecarComputeActError{id: SidecarComputeErrorTermsChanged, refused: true}
	sidecarViewAsk(self.view, &self.launchAsks, func(ctx context.Context) (sidecarComputeReviewAnswer, error) {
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
			// a policy from before the page, which no screen asks for any more
			return answer, &sidecarComputeActError{id: SidecarComputeErrorFailed, refused: true}
		}
		answer.plan = plan
		return answer, nil
	}, func(answer sidecarComputeReviewAnswer, err error) {
		if answer.catalog != nil {
			self.setCatalog(answer.catalog)
		}
		self.plan = answer.plan
		self.view.change(func(state *S) {
			launch := self.launchOf(state)
			launch.clearReview()
			if answer.market != nil {
				launch.setMarket(*answer.market)
			}
			switch {
			case errors.Is(err, errSidecarModelTiersNeeded):
				launch.needsTiers = true
			case err != nil:
				launch.errorId, _ = sidecarComputeActErrorOf(err)
			case answer.short:
				self.unfunded(state)
			default:
				launch.state = SidecarComputeLaunchReview
				launch.terms = answer.plan.terms
				launch.restart = answer.plan.restart
			}
		})
		if answer.short && self.unfundedAfter != nil {
			self.unfundedAfter()
		}
		self.waitTiers()
	})
}

// Sends the start once. When its answer is lost the enclaves say whether it is
// there and on its way. One that ended, or that can't be read, is never shown as
// started, and nothing is started again.
func (self *sidecarEnclaveLaunchFlow[S]) start() {
	plan := self.plan
	if plan == nil {
		return
	}
	self.plan = nil
	self.change(func(launch *sidecarComputeLaunchState) {
		launch.state = SidecarComputeLaunchStarting
		launch.errorId = SidecarComputeErrorNone
	})
	sidecarViewSend(self.view, &self.launchSends, func(ctx context.Context) (bool, error) {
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
			if enclave.enclaveId == plan.terms.enclaveId && plan.terms.incarnation <= enclave.incarnation && enclave.starting() {
				return true, nil
			}
		}
		return false, &sidecarComputeActError{id: SidecarComputeErrorUnanswered}
	}, func(started bool, err error) {
		if errors.Is(err, errSidecarModelTiersNeeded) {
			self.needTiers(plan)
			return
		}
		self.change(func(launch *sidecarComputeLaunchState) {
			if started {
				launch.setDraft(sidecarComputeLaunchDraft{})
				delete(launch.drafts, launch.role)
				launch.state = SidecarComputeLaunchStarted
				return
			}
			launch.clearReview()
			launch.errorId, _ = sidecarComputeActErrorOf(err)
		})
		if self.isOpen(self.view.current()) {
			self.read(false)
		}
	})
}

// The start was refused before anything of it, for want of the page of the privacy
// tiers. The terms stay as they were shown, and exactly they are started once the
// page is accepted.
func (self *sidecarEnclaveLaunchFlow[S]) needTiers(plan *sidecarComputeLaunchPlan) {
	if self.launch().state != SidecarComputeLaunchStarting {
		return
	}
	self.plan = plan
	self.change(func(launch *sidecarComputeLaunchState) {
		launch.state = SidecarComputeLaunchReview
		launch.needsTiers = true
	})
	self.waitTiers()
}

// Leaves a review or a start that waits for the page of the privacy tiers. What was
// chosen stays, and the terms where they were shown.
func (self *sidecarEnclaveLaunchFlow[S]) cancelStart() {
	self.view.do(func() {
		self.tierWaits.drop()
		self.change(func(launch *sidecarComputeLaunchState) {
			launch.needsTiers = false
		})
	})
}

// Goes on with what waits for the page: the review of a choice, which shows its
// terms, or the start of the terms that were shown. Every change of what is chosen,
// and closing the sheet, takes it back.
func (self *sidecarEnclaveLaunchFlow[S]) waitTiers() {
	if !self.launch().needsTiers {
		return
	}
	sidecarViewAsk(self.view, &self.tierWaits, self.source.waitModelTiers, func(accepted bool, err error) {
		if !accepted || err != nil || !self.launch().needsTiers {
			return
		}
		self.change(func(launch *sidecarComputeLaunchState) {
			launch.needsTiers = false
		})
		if self.launch().state == SidecarComputeLaunchReview {
			self.start()
			return
		}
		self.review()
	})
}
