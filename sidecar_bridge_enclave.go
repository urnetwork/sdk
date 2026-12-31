//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_enclave.go -- what is on the devices, New enclave, Stop and Delete,
// as a part of the Bridge controller. An enclave's internet access is
// sidecar_bridge_internet.go's.
//
//   - The core decides both acts. It checks every condition as the person taps and
//     once more after their approval, and nothing here acts on a condition of its
//     own: a tap sends back the offer as it was shown, whole.
//   - The approval is the device's own, through the same call as an approval card.
//     A confirmation the person closes takes the request back, also when the page
//     closed meanwhile.
//   - Each part of what is on the devices is read by itself and shown as it comes.
//     One that can't be read keeps what it had: no harness is no fault of the list.
//   - An enclave on its way to another state is read again until it is there.

import (
	"context"
	"time"
)

// Where a tap ended (sidecarBridgeMade.step).
const (
	// approved: the seller is asked for the machine, or it runs already
	sidecarBridgeMadeApproved = "approved"
	// this device can't approve it, and the request waits for one that can
	sidecarBridgeMadeElsewhere = "elsewhere"
	// nothing was made: the form is needed, the page of the tiers is, what was shown
	// isn't what holds, or the person said no
	sidecarBridgeMadeForm    = "form"
	sidecarBridgeMadeTiers   = "tiers"
	sidecarBridgeMadeChanged = "changed"
	sidecarBridgeMadeRefused = "refused"
	// it was approved and didn't come to run
	sidecarBridgeMadeFailed = "failed"
)

// What stands beside New enclave as the core has it. Two are the same when they are
// equal. Immutable.
type sidecarBridgeOffer struct {
	// a SidecarBridgeForm* value, "" where a tap makes an enclave
	formId       string
	needsTiers   bool
	name         string
	machine      string
	providerId   string
	tierId       string
	hourNanoUsd  int64
	monthNanoUsd int64
	// the core's own answer, which a tap gives back as it came
	origin string
}

type sidecarBridgeMade struct {
	enclaveId string
	step      string
	// a SidecarBridgeForm* value, "" for none
	formId string
}

// What is on the devices, and the person's acts on their enclaves. Its calls wait
// on the core or the daemon.
type sidecarBridgeHoldsSource interface {
	sidecarBridgeKeysSource

	harnesses(ctx context.Context) ([]sidecarBridgeHarness, error)
	attached(ctx context.Context) ([]sidecarBridgeHarness, error)
	goApps(ctx context.Context) ([]sidecarBridgeGoApp, error)
	cards(ctx context.Context) ([]sidecarBridgeCard, error)
	// Each calls changed, on any goroutine, when its part may have changed.
	watchHarnesses(changed func()) Sub
	watchAttached(changed func()) Sub
	watchGoApps(changed func()) Sub

	// Whether this device can make an enclave, and stop one.
	makesEnclaves(ctx context.Context) (bool, error)
	enclaveOffer(ctx context.Context) (*sidecarBridgeOffer, error)
	// Files the request for one more enclave, says so by filed, and has the person
	// confirm it on this device. Ends once they did, or didn't.
	makeEnclave(ctx context.Context, offer *sidecarBridgeOffer, filed func(enclaveId string)) (*sidecarBridgeMade, error)
	// Waits for the answer of another device.
	waitEnclave(ctx context.Context, enclaveId string) (*sidecarBridgeMade, error)
	takeBackEnclave(ctx context.Context, enclaveId string) error
	// Comes back once the page of the privacy tiers is accepted.
	waitModelTiers(ctx context.Context) (bool, error)
	// Stops the incarnation that was shown, and no other.
	stopEnclave(ctx context.Context, enclaveId string, incarnation int64) error
	// Deletes the enclave that was shown, with its machine and settings, once the
	// person approved that as they approve any request. False where they didn't.
	deleteEnclave(ctx context.Context, enclaveId string, incarnation int64) (bool, error)

	// Asks the enclave which way to the internet it has, beside the chosen one and what
	// else may be chosen. An enclave that doesn't answer is an answer too.
	enclaveInternet(ctx context.Context, enclaveId string) (*sidecarBridgeInternetStatus, error)
	// Reviews the choice key of shown, and changes nothing.
	planEnclaveInternet(ctx context.Context, enclaveId string, shown *sidecarBridgeInternetStatus, key string) (*sidecarBridgeInternetPlan, error)
	// Changes it as it was reviewed, once the person approved that as they approve any
	// request. False where they didn't.
	changeEnclaveInternet(ctx context.Context, plan *sidecarBridgeInternetPlan) (bool, error)
}

// New enclave in the state. Immutable.
type sidecarBridgeMake struct {
	version int64
	// nil until it was read
	offer *sidecarBridgeOffer
	step  string
	// the tap waits for the page of the tiers
	needsTiers bool
	// the request that is out, "" for none
	enclaveId string
	whyFormId string
	openForm  int64
	madeKey   string
	errorId   string
}

// A stop or the deletion of an enclave in the state. Immutable.
type sidecarBridgeEnd struct {
	version     int64
	enclaveId   string
	incarnation int64
	deletes     bool
	// a SidecarBridgeStep* value
	step    string
	errorId string
}

// One part of what is on the devices as it is read.
type sidecarBridgePart struct {
	asks sidecarViewAsks
	news sidecarViewPace
	// it was to be read again while a read was out
	askNext bool
}

// Reads all that is on the devices, and hears of its changes.
func (self *SidecarBridgeViewController) startHolds() {
	sidecarViewFollow(self.sidecarView, &self.harnesses.news, self.source.watchHarnesses, func() {
		self.readHarnesses()
		// it tells of the enclaves too
		self.readCards()
	})
	sidecarViewFollow(self.sidecarView, &self.attached.news, self.source.watchAttached, self.readAttached)
	sidecarViewFollow(self.sidecarView, &self.goApps.news, self.source.watchGoApps, self.readGoApps)
	self.readHolds()
	self.startKeys()
	self.startInternet()
	if making := self.current().making; making.needsTiers {
		self.waitTiers()
	} else if making.enclaveId != "" && making.step == SidecarBridgeMakeWaiting {
		self.waitMade(making.enclaveId)
	}
}

func (self *SidecarBridgeViewController) readHolds() {
	self.readHarnesses()
	self.readAttached()
	self.readGoApps()
	self.readCards()
	sidecarViewAsk(self.sidecarView, &self.makesAsks, self.source.makesEnclaves, func(makes bool, err error) {
		self.change(func(state *sidecarBridgeState) {
			state.makesEnclaves = err == nil && makes
		})
		self.readOffer(0)
	})
}

// Reads one part, and sets its answer where take puts it. News while a read is out is
// one read more after it: else a part that changes faster than it answers would never
// be shown. One that can't be read stays as it was.
func readSidecarBridgePart[T any](
	self *SidecarBridgeViewController,
	part *sidecarBridgePart,
	read func(ctx context.Context) (T, error),
	take func(holdings *sidecarBridgeHoldings, answer T),
	done func(),
) {
	if part.asks.asking() {
		part.askNext = true
		return
	}
	part.askNext = false
	sidecarViewAsk(self.sidecarView, &part.asks, read, func(answer T, err error) {
		if err == nil {
			self.takeHolds(func(holdings *sidecarBridgeHoldings) { take(holdings, answer) })
		}
		if done != nil {
			done()
		}
		if part.askNext {
			self.asking(true, func() {
				readSidecarBridgePart(self, part, read, take, done)
			})
		}
	})
}

func (self *SidecarBridgeViewController) readHarnesses() {
	readSidecarBridgePart(self, &self.harnesses, self.source.harnesses, func(holdings *sidecarBridgeHoldings, harnesses []sidecarBridgeHarness) {
		holdings.harnesses = harnesses
	}, nil)
}

func (self *SidecarBridgeViewController) readAttached() {
	readSidecarBridgePart(self, &self.attached, self.source.attached, func(holdings *sidecarBridgeHoldings, harnesses []sidecarBridgeHarness) {
		holdings.attached = harnesses
	}, nil)
}

func (self *SidecarBridgeViewController) readGoApps() {
	readSidecarBridgePart(self, &self.goApps, self.source.goApps, func(holdings *sidecarBridgeHoldings, goApps []sidecarBridgeGoApp) {
		holdings.goApps = goApps
	}, nil)
}

// Reads the person's enclaves, and again for as long as one is on its way to another
// state.
func (self *SidecarBridgeViewController) readCards() {
	self.cardWaits.drop()
	moved := self.current().holdings.moves()
	readSidecarBridgePart(self, &self.cards, self.source.cards, func(holdings *sidecarBridgeHoldings, cards []sidecarBridgeCard) {
		holdings.cards = cards
	}, func() {
		switch {
		case self.current().holdings.moves():
			self.asking(true, func() {
				sidecarViewAsk(self.sidecarView, &self.cardWaits, func(ctx context.Context) (bool, error) {
					return true, sidecarViewWait(ctx, self.settings.EnclaveInterval)
				}, func(bool, error) {
					self.asking(true, self.readCards)
				})
			})
		case moved:
			// one more runs, or one less: the next name and what the balance bears are
			// others
			self.readOffer(0)
		}
	})
}

// Takes one part as it was read.
func (self *SidecarBridgeViewController) takeHolds(take func(holdings *sidecarBridgeHoldings)) {
	state := self.current()
	next := *state.holdings
	take(&next)
	self.nextId = next.count(state.holdings, self.nextId)
	if next.equal(state.holdings) {
		return
	}
	self.change(func(state *sidecarBridgeState) {
		state.holdings = &next
	})
	if state.base != nil {
		self.join(state.base)
	}
}

// Changes New enclave. Its version rises where it is another one then.
func (self *SidecarBridgeViewController) setMake(change func(making *sidecarBridgeMake)) {
	held := self.current().making
	next := held
	change(&next)
	if next == held {
		return
	}
	self.nextId += 1
	next.version = self.nextId
	self.change(func(state *sidecarBridgeState) {
		state.making = next
	})
}

// Reads what stands beside New enclave after wait, and again after a while: the
// price is the seller's now.
func (self *SidecarBridgeViewController) readOffer(wait time.Duration) {
	if !self.current().makesEnclaves {
		self.offerAsks.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.offerAsks, func(ctx context.Context) (*sidecarBridgeOffer, error) {
		if 0 < wait {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return nil, err
			}
		}
		return self.source.enclaveOffer(ctx)
	}, func(offer *sidecarBridgeOffer, err error) {
		if err != nil {
			// nothing stands there that isn't known to hold: the form says the rest
			offer = &sidecarBridgeOffer{formId: SidecarBridgeFormUnread}
		}
		self.setMake(func(making *sidecarBridgeMake) {
			// an equal one is the one that is held
			if making.offer == nil || *making.offer != *offer {
				making.offer = offer
			}
		})
		self.asking(true, func() {
			self.readOffer(self.settings.OfferInterval)
		})
	})
}

// Makes one more enclave on what stands beside the button, once the person
// confirmed it on this device, or opens the form where the core says so. version is
// that of the SidecarBridgeNewEnclave that was shown: on another one nothing is made.
func (self *SidecarBridgeViewController) MakeEnclave(version int64) {
	self.do(func() {
		state := self.current()
		making := state.making
		switch {
		case !state.makesEnclaves || making.enclaveId != "" || making.step == SidecarBridgeMakeConfirming || making.needsTiers:
			// one is under way
		case making.offer == nil:
			self.openForm(SidecarBridgeFormUnread)
		case making.version != version:
			self.readOffer(0)
		case making.offer.formId != "":
			self.openForm(making.offer.formId)
		case making.offer.needsTiers:
			self.needTiers()
		default:
			self.makeOne(making.offer)
		}
	})
}

// Has the app open the form for a new machine, and nothing is made.
func (self *SidecarBridgeViewController) openForm(formId string) {
	self.setMake(func(making *sidecarBridgeMake) {
		making.step, making.errorId, making.enclaveId, making.madeKey = "", "", "", ""
		making.whyFormId = formId
		making.openForm += 1
	})
	self.readOffer(0)
}

// Waits for the page of the tiers, and goes on with the tap once it is accepted.
func (self *SidecarBridgeViewController) needTiers() {
	self.setMake(func(making *sidecarBridgeMake) {
		making.step, making.errorId, making.enclaveId, making.madeKey = "", "", "", ""
		making.needsTiers = true
	})
	self.waitTiers()
}

func (self *SidecarBridgeViewController) waitTiers() {
	sidecarViewAsk(self.sidecarView, &self.tierWaits, func(ctx context.Context) (*sidecarBridgeOffer, error) {
		if accepted, err := self.source.waitModelTiers(ctx); err != nil || !accepted {
			return nil, err
		}
		return self.source.enclaveOffer(ctx)
	}, func(offer *sidecarBridgeOffer, err error) {
		shown := self.current().making.offer
		self.setMake(func(making *sidecarBridgeMake) {
			making.needsTiers = false
			if offer != nil {
				making.offer = offer
			}
		})
		switch {
		case err != nil || offer == nil:
			self.readOffer(0)
		case offer.formId != "":
			self.openForm(offer.formId)
		case shown != nil && !offer.needsTiers && offer.sameTerms(shown):
			// exactly what the person tapped, with the page accepted
			self.makeOne(offer)
		}
	})
}

// Whether the person who read the one read the same in the other: all but whether
// the page of the tiers was accepted.
func (self *sidecarBridgeOffer) sameTerms(shown *sidecarBridgeOffer) bool {
	a, b := *self, *shown
	a.needsTiers, b.needsTiers = false, false
	a.origin, b.origin = "", ""
	return a == b
}

func (self *SidecarBridgeViewController) makeOne(offer *sidecarBridgeOffer) {
	self.setMake(func(making *sidecarBridgeMake) {
		making.step, making.errorId, making.whyFormId = SidecarBridgeMakeConfirming, "", ""
	})
	sidecarViewSend(self.sidecarView, &self.makeSends, func(ctx context.Context) (*sidecarBridgeMade, error) {
		return self.source.makeEnclave(ctx, offer, func(enclaveId string) {
			self.do(func() {
				self.setMake(func(making *sidecarBridgeMake) {
					making.enclaveId, making.madeKey = enclaveId, sidecarBridgeEnclaveKey(enclaveId)
				})
				// its row, from this moment on
				self.readCards()
			})
		})
	}, self.takeMade)
}

func (self *SidecarBridgeViewController) waitMade(enclaveId string) {
	sidecarViewAsk(self.sidecarView, &self.madeWaits, func(ctx context.Context) (*sidecarBridgeMade, error) {
		return self.source.waitEnclave(ctx, enclaveId)
	}, self.takeMade)
}

// Shows where a tap ended.
func (self *SidecarBridgeViewController) takeMade(made *sidecarBridgeMade, err error) {
	self.madeWaits.drop()
	// the row of what was made says how it goes on, and one that was not made is gone
	self.readCards()
	step := sidecarBridgeMadeFailed
	if err == nil && made != nil {
		step = made.step
	}
	switch step {
	case sidecarBridgeMadeElsewhere:
		self.setMake(func(making *sidecarBridgeMake) {
			making.step, making.enclaveId = SidecarBridgeMakeWaiting, made.enclaveId
		})
		if !self.stopped {
			self.waitMade(made.enclaveId)
		}
		return
	case sidecarBridgeMadeForm:
		self.openForm(made.formId)
		return
	case sidecarBridgeMadeTiers:
		self.needTiers()
		return
	}
	self.setMake(func(making *sidecarBridgeMake) {
		making.step, making.enclaveId = "", ""
		if step == sidecarBridgeMadeFailed {
			making.step = SidecarBridgeMakeFailed
			making.errorId, _ = sidecarComputeActErrorOf(err)
			if err == nil {
				making.errorId = SidecarComputeErrorFailed
			}
		}
		if step != sidecarBridgeMadeApproved && step != sidecarBridgeMadeFailed {
			making.madeKey = ""
		}
	})
	self.readOffer(0)
}

// Takes back a tap that waits: for the page of the privacy tiers, or for an answer.
func (self *SidecarBridgeViewController) CancelEnclave() {
	self.do(func() {
		making := self.current().making
		if making.needsTiers {
			self.tierWaits.drop()
			self.setMake(func(making *sidecarBridgeMake) {
				making.needsTiers = false
			})
		}
		if making.step == SidecarBridgeMakeFailed {
			self.setMake(func(making *sidecarBridgeMake) {
				making.step, making.errorId = "", ""
			})
		}
		if making.enclaveId == "" {
			return
		}
		// what waits for the answer hears that there is none any more
		sidecarViewSend(self.sidecarView, &self.takeBacks, func(ctx context.Context) (bool, error) {
			return true, self.source.takeBackEnclave(ctx, making.enclaveId)
		}, func(bool, error) {
			self.readCards()
		})
	})
}

// The enclave that the device whose page is open is, nil for none.
func (self *sidecarBridgeState) openCard() *sidecarBridgeCard {
	if self.answer == nil {
		return nil
	}
	if device := self.answer.device(self.scope.deviceId); device != nil {
		return device.enclave
	}
	return nil
}

// The version of the enclave as it is shown, with what is asked about it. A question
// that was closed keeps its version, so that this never falls.
func (self *sidecarBridgeState) cardVersion(card *sidecarBridgeCard) int64 {
	version := max(card.version, self.keys[card.id].version, self.internets[card.id].version)
	if self.end.enclaveId == card.id {
		return max(version, self.end.version)
	}
	return version
}

func (self *SidecarBridgeViewController) setEnd(end sidecarBridgeEnd) {
	self.nextId += 1
	end.version = self.nextId
	self.change(func(state *sidecarBridgeState) {
		state.end = end
	})
}

// Asks whether to stop the enclave of id, as it was shown at version.
func (self *SidecarBridgeViewController) StopEnclave(id string, version int64) {
	id = idTextOf(id)
	self.askEnd(id, version, false)
}

// Stops the enclave that was asked about.
func (self *SidecarBridgeViewController) ConfirmStopEnclave(id string) {
	id = idTextOf(id)
	self.confirmEnd(id, false)
}

// Closes that question, or a stop that failed.
func (self *SidecarBridgeViewController) CancelStopEnclave(id string) {
	id = idTextOf(id)
	self.cancelEnd(id, false)
}

// Asks whether to delete the enclave of id, as it was shown at version, with its
// machine where one is left. What is lost with it is DeleteLosesWork's.
func (self *SidecarBridgeViewController) DeleteEnclave(id string, version int64) {
	id = idTextOf(id)
	self.askEnd(id, version, true)
}

// Deletes the enclave that was asked about, once the person approved the request that
// this files. Its row leaves the list then. Where they deny it, nothing changes and the
// question is closed.
func (self *SidecarBridgeViewController) ConfirmDeleteEnclave(id string) {
	id = idTextOf(id)
	self.confirmEnd(id, true)
}

// Closes that question, or a deletion that failed.
func (self *SidecarBridgeViewController) CancelDeleteEnclave(id string) {
	id = idTextOf(id)
	self.cancelEnd(id, true)
}

func (self *SidecarBridgeViewController) askEnd(id string, version int64, deletes bool) {
	self.do(func() {
		state := self.current()
		card := state.openCard()
		if card == nil || card.id != id || state.cardVersion(card) != version || state.end.step == SidecarBridgeStepWorking {
			return
		}
		if deletes && !card.canDelete || !deletes && !card.canStop {
			return
		}
		self.setEnd(sidecarBridgeEnd{enclaveId: id, incarnation: card.incarnation, deletes: deletes, step: SidecarBridgeStepConfirm})
	})
}

func (self *SidecarBridgeViewController) confirmEnd(id string, deletes bool) {
	self.do(func() {
		end := self.current().end
		if end.enclaveId != id || end.deletes != deletes || end.step != SidecarBridgeStepConfirm {
			return
		}
		end.step = SidecarBridgeStepWorking
		self.setEnd(end)
		sidecarViewSend(self.sidecarView, &self.ends, func(ctx context.Context) (bool, error) {
			if deletes {
				return self.source.deleteEnclave(ctx, end.enclaveId, end.incarnation)
			}
			return true, self.source.stopEnclave(ctx, end.enclaveId, end.incarnation)
		}, func(_ bool, err error) {
			next := sidecarBridgeEnd{enclaveId: end.enclaveId, deletes: deletes}
			if err != nil {
				next.step = SidecarBridgeStepFailed
				next.errorId, _ = sidecarComputeActErrorOf(err)
			}
			self.setEnd(next)
			self.readCards()
		})
	})
}

func (self *SidecarBridgeViewController) cancelEnd(id string, deletes bool) {
	self.do(func() {
		if end := self.current().end; end.enclaveId == id && end.deletes == deletes && end.step != SidecarBridgeStepWorking {
			self.setEnd(sidecarBridgeEnd{enclaveId: id})
		}
	})
}

// The enclave of the device whose page is open, null for none.
func (self *sidecarBridgeState) enclaveSnapshot() *SidecarBridgeEnclave {
	card := self.openCard()
	if card == nil {
		return nil
	}
	enclave := &SidecarBridgeEnclave{
		Id: card.id, Version: self.cardVersion(card), Name: sidecarViewLine(card.name), StateId: card.stateId,
		Machine: sidecarViewLine(card.machine), SellerName: sidecarViewLine(sidecarModelProviderName(card.providerId)), ProviderId: card.providerId,
		StopCause: card.stopCause, TierId: card.tierId, TierOff: card.tierOff, HolderId: sidecarBridgeHolderOf(card.providerId), HourNanoUsd: card.hourNanoUsd,
		CanStop:   card.canStop && self.end.step != SidecarBridgeStepWorking,
		CanDelete: card.canDelete && self.end.step != SidecarBridgeStepWorking, DeleteLosesWork: card.hasMachine(),
		ProviderKeys: self.keysSnapshot(),
		Internet:     self.internetSnapshot(),
	}
	if self.end.enclaveId == card.id {
		enclave.ErrorId = self.end.errorId
		if self.end.deletes {
			enclave.DeleteStepId = self.end.step
		} else {
			enclave.StopStepId = self.end.step
		}
	}
	return enclave
}

func (self *sidecarBridgeMake) snapshot() *SidecarBridgeNewEnclave {
	enclave := &SidecarBridgeNewEnclave{
		Version: self.version, NeedsTiers: self.needsTiers, StateId: self.step, WhyFormId: self.whyFormId, OpenForm: self.openForm,
		MadeKey: self.madeKey, ErrorId: self.errorId,
	}
	if offer := self.offer; offer != nil && offer.formId == "" {
		enclave.OneTap = true
		enclave.Name, enclave.Machine = sidecarViewLine(offer.name), sidecarViewLine(offer.machine)
		enclave.SellerName, enclave.ProviderId = sidecarViewLine(sidecarModelProviderName(offer.providerId)), offer.providerId
		enclave.TierId, enclave.HolderId = offer.tierId, sidecarBridgeHolderOf(offer.providerId)
		enclave.HourNanoUsd, enclave.MonthNanoUsd = offer.hourNanoUsd, offer.monthNanoUsd
	}
	return enclave
}

// The one seller whose machines an app says in its own words whose they are.
const sidecarBridgeHolderCathedral = "cathedral"

func sidecarBridgeHolderOf(providerId string) string {
	if providerId == sidecarBridgeHolderCathedral {
		return providerId
	}
	return ""
}
