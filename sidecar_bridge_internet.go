//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_internet.go -- the internet access of the enclave whose page is open,
// as a part of the Bridge controller.
//
//   - What the enclave says that it has now stands apart from what was chosen, and one
//     that doesn't answer has neither its last word nor the choice in its place.
//   - It is asked while its page is open: often until the choice holds, and now and then
//     after that, for the choice can be changed elsewhere.
//   - The core decides what may be chosen, as the choice is reviewed and once more after
//     the person's approval, which is the device's own as for a deletion.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// Whether an enclave's internet access is known (SidecarBridgeInternet.StateId).
const (
	// not asked yet
	SidecarBridgeInternetReading = "reading"
	SidecarBridgeInternetReady   = "ready"
	// the enclave doesn't answer. Also why a choice waits
	// (SidecarBridgeInternetChoice.WhyNotId)
	SidecarBridgeInternetUnasked = "unasked"
	// this device can't read it
	SidecarBridgeInternetUnavailable = "unavailable"
)

// The ways to the internet (SidecarBridgeInternet.ModeId).
const (
	// through URnetwork
	SidecarBridgeInternetAuto = "auto"
	// through a device of the person's own network
	SidecarBridgeInternetExit = "exit"
	SidecarBridgeInternetNone = "none"
	// from its seller's network
	SidecarBridgeInternetDirect = "direct"
)

// Why an enclave has another way than the chosen one (SidecarBridgeInternet.ReasonId).
const (
	SidecarBridgeInternetChanging = "changing"
	// it has none, since it couldn't read the choice, or couldn't switch to it. It tries
	// again by itself
	SidecarBridgeInternetUnread     = "unread"
	SidecarBridgeInternetNotApplied = "not_applied"
)

// Why a way can't be chosen now (SidecarBridgeInternetChoice.WhyNotId), beside
// SidecarBridgeInternetUnasked.
const (
	// a rule of the network keeps the enclave from it
	SidecarBridgeInternetPolicy = "policy"
	// the enclave read content from outside while it had no internet, so another way
	// comes first
	SidecarBridgeInternetAfterInput = "after_input"
)

// A choice is being looked at (SidecarBridgeInternet.StepId, beside
// SidecarBridgeStepConfirm, SidecarBridgeStepWorking and SidecarBridgeStepFailed).
const SidecarBridgeInternetChecking = "checking"

// What the person reads before they choose (SidecarBridgeInternet.WarningId).
const (
	// what the enclave read while it had no internet can now go out
	SidecarBridgeInternetTookInput = "took_input"
	// the seller sees what it connects to
	SidecarBridgeInternetProviderSees = "provider_sees"
)

// The internet access of an enclave.
type SidecarBridgeInternet struct {
	StateId string `json:"state_id"`
	// what the enclave says that it has now, "" where that isn't known, and the exit's
	// name for SidecarBridgeInternetExit
	ModeId   string `json:"mode_id"`
	ModeName string `json:"mode_name"`
	// what was chosen for it
	ChosenId   string `json:"chosen_id"`
	ChosenName string `json:"chosen_name"`
	// why the two differ, "" where they don't or that isn't known
	ReasonId string `json:"reason_id"`
	// the choices can be opened
	CanChange bool                             `json:"can_change"`
	Choices   *SidecarBridgeInternetChoiceList `json:"choices"`
	// "", SidecarBridgeInternetChecking, SidecarBridgeStepConfirm,
	// SidecarBridgeStepWorking or SidecarBridgeStepFailed
	StepId string `json:"step_id"`
	// the choice that a step is about, and what is said of it first: "" or a
	// SidecarBridgeInternetTookInput or SidecarBridgeInternetProviderSees
	AskedId   string `json:"asked_id"`
	AskedName string `json:"asked_name"`
	WarningId string `json:"warning_id"`
	// why it failed: a SidecarComputeError* value, "" for none
	ErrorId string `json:"error_id"`
}

type SidecarBridgeInternetChoice struct {
	// what ChooseEnclaveInternet takes
	Key    string `json:"key"`
	ModeId string `json:"mode_id"`
	Name   string `json:"name"`
	// a tap on the one that is chosen does nothing
	IsChosen    bool   `json:"is_chosen"`
	IsAvailable bool   `json:"is_available"`
	WhyNotId    string `json:"why_not_id"`
}

type SidecarBridgeInternetChoiceList struct {
	exportedList[*SidecarBridgeInternetChoice]
}

// How an enclave's internet access stands. Immutable.
type sidecarBridgeInternetStatus struct {
	// of the machine that answers for it
	incarnation int64
	name        string
	answers     bool
	modeId      string
	modeName    string
	chosenId    string
	chosenName  string
	reasonId    string
	choices     []SidecarBridgeInternetChoice
}

func (self *sidecarBridgeInternetStatus) equal(other *sidecarBridgeInternetStatus) bool {
	if self == nil || other == nil {
		return self == other
	}
	return self.incarnation == other.incarnation && self.name == other.name && self.answers == other.answers &&
		self.modeId == other.modeId && self.modeName == other.modeName && self.chosenId == other.chosenId && self.chosenName == other.chosenName &&
		self.reasonId == other.reasonId && slices.Equal(self.choices, other.choices)
}

// The choice that the core reviewed, which the person's yes gives back as it came.
// Immutable.
type sidecarBridgeInternetPlan struct {
	review    *sidecar.EnclaveEgressReview
	warningId string
}

// One enclave's internet access in the state. Immutable.
type sidecarBridgeInternet struct {
	version int64
	// nil until it was read, and where it can't be
	status *sidecarBridgeInternetStatus
	failed bool
	step   string
	asked  SidecarBridgeInternetChoice
	plan   *sidecarBridgeInternetPlan
	// a SidecarComputeError* value
	errorId string
}

// What was made of a confirmed choice.
type sidecarBridgeInternetChanged struct {
	// the person approved it
	approved bool
	// how it stands since, nil for not known
	status *sidecarBridgeInternetStatus
}

// Changes what is held of the enclave of id. The version rises where it is another one
// then: a tap on what stood before does nothing.
func (self *SidecarBridgeViewController) setInternet(id string, change func(internet *sidecarBridgeInternet)) {
	held, isHeld := self.current().internets[id]
	next := held
	change(&next)
	if isHeld && next == held {
		return
	}
	self.nextId += 1
	next.version = self.nextId
	self.change(func(state *sidecarBridgeState) {
		internets := maps.Clone(state.internets)
		if internets == nil {
			internets = map[string]sidecarBridgeInternet{}
		}
		internets[id] = next
		state.internets = internets
	})
}

// The enclave whose page is open, where it has internet access to speak of.
func (self *sidecarBridgeState) internetCard() *sidecarBridgeCard {
	if card := self.openCard(); self.endpointsOpen && card != nil && card.hasInternet {
		return card
	}
	return nil
}

// Asks the enclave whose page is open, and no other, once it isn't asked already.
func (self *SidecarBridgeViewController) followInternet() {
	id := ""
	if card := self.current().internetCard(); card != nil {
		id = card.id
	}
	if id == self.internetId && (id == "" || self.internetAsks.asking()) {
		return
	}
	self.internetId = id
	self.internetAsks.drop()
	if id != "" {
		self.readInternet(0)
	}
}

// Reads it after wait, and again after a while for as long as the page is open.
func (self *SidecarBridgeViewController) readInternet(wait time.Duration) {
	id := self.internetId
	sidecarViewAsk(self.sidecarView, &self.internetAsks, func(ctx context.Context) (*sidecarBridgeInternetStatus, error) {
		if 0 < wait {
			if err := sidecarViewWait(ctx, wait); err != nil {
				return nil, err
			}
		}
		return self.source.enclaveInternet(ctx, id)
	}, func(status *sidecarBridgeInternetStatus, err error) {
		self.takeInternet(id, status, err)
		interval := self.settings.InternetInterval
		if err == nil && status.answers && status.reasonId == "" {
			interval = self.settings.InternetRestInterval
		}
		self.asking(true, func() {
			self.readInternet(interval)
		})
	})
}

// Shows how it stands. What couldn't be read isn't known any more.
func (self *SidecarBridgeViewController) takeInternet(id string, status *sidecarBridgeInternetStatus, err error) {
	self.setInternet(id, func(internet *sidecarBridgeInternet) {
		if err != nil {
			internet.status, internet.failed = nil, true
			return
		}
		internet.failed = false
		if !status.equal(internet.status) {
			internet.status = status
		}
	})
}

// Looks at the choice key for the enclave of id, as it was shown at version, and then
// asks the person (SidecarBridgeStepConfirm). A failure before it is closed by it.
func (self *SidecarBridgeViewController) ChooseEnclaveInternet(id string, version int64, key string) {
	id = idTextOf(id)
	self.do(func() {
		state := self.current()
		card := state.internetCard()
		if card == nil || card.id != id || state.cardVersion(card) != version {
			return
		}
		internet := state.internets[id]
		if internet.status == nil || internet.step == SidecarBridgeInternetChecking || internet.step == SidecarBridgeStepWorking {
			return
		}
		place := slices.IndexFunc(internet.status.choices, func(choice SidecarBridgeInternetChoice) bool { return choice.Key == key })
		if place < 0 || internet.status.choices[place].IsChosen || !internet.status.choices[place].IsAvailable {
			return
		}
		status, asked := internet.status, internet.status.choices[place]
		if self.checkedId != "" && self.checkedId != id {
			// one is looked at at a time
			self.closeInternet(self.checkedId)
		}
		self.setInternet(id, func(internet *sidecarBridgeInternet) {
			internet.step, internet.asked, internet.plan, internet.errorId = SidecarBridgeInternetChecking, asked, nil, ""
		})
		self.checkedId = id
		sidecarViewAsk(self.sidecarView, &self.internetPlans, func(ctx context.Context) (*sidecarBridgeInternetPlan, error) {
			return self.source.planEnclaveInternet(ctx, id, status, key)
		}, func(plan *sidecarBridgeInternetPlan, err error) {
			self.checkedId = ""
			self.setInternet(id, func(internet *sidecarBridgeInternet) {
				if err != nil {
					internet.step, internet.errorId = SidecarBridgeStepFailed, sidecarBridgeInternetErrorOf(err)
					return
				}
				internet.step, internet.plan = SidecarBridgeStepConfirm, plan
			})
			if err != nil {
				self.readInternetNow(id)
			}
		})
	})
}

// Changes it to what was asked, once the person approved the request that this files.
// Where they deny it nothing changes, and the question is closed.
func (self *SidecarBridgeViewController) ConfirmEnclaveInternet(id string) {
	id = idTextOf(id)
	self.do(func() {
		internet := self.current().internets[id]
		if internet.step != SidecarBridgeStepConfirm || internet.plan == nil {
			return
		}
		self.setInternet(id, func(internet *sidecarBridgeInternet) {
			internet.step = SidecarBridgeStepWorking
		})
		// the person's answer to one can take long, and no other enclave waits for it
		sends := self.internetSends[id]
		if sends == nil {
			sends = &sidecarViewSends{}
			self.internetSends[id] = sends
		}
		sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (*sidecarBridgeInternetChanged, error) {
			approved, err := self.source.changeEnclaveInternet(ctx, internet.plan)
			if err != nil || !approved {
				return &sidecarBridgeInternetChanged{}, err
			}
			changed := &sidecarBridgeInternetChanged{approved: true}
			// until the enclave says the new way itself, it is on its way there
			changed.status, _ = self.source.enclaveInternet(ctx, id)
			return changed, nil
		}, func(changed *sidecarBridgeInternetChanged, err error) {
			self.setInternet(id, func(internet *sidecarBridgeInternet) {
				internet.step, internet.asked, internet.plan = "", SidecarBridgeInternetChoice{}, nil
				if err != nil {
					internet.step, internet.errorId = SidecarBridgeStepFailed, sidecarBridgeInternetErrorOf(err)
				}
			})
			if err == nil && changed.status != nil {
				self.takeInternet(id, changed.status, nil)
			}
			self.readInternetNow(id)
		})
	})
}

// Closes the question, a choice that is being looked at, or a failure.
func (self *SidecarBridgeViewController) CancelEnclaveInternet(id string) {
	id = idTextOf(id)
	self.do(func() {
		internet, held := self.current().internets[id]
		if !held || internet.step == SidecarBridgeStepWorking {
			return
		}
		if self.checkedId == id {
			self.checkedId = ""
			self.internetPlans.drop()
		}
		self.closeInternet(id)
	})
}

func (self *SidecarBridgeViewController) closeInternet(id string) {
	self.setInternet(id, func(internet *sidecarBridgeInternet) {
		internet.step, internet.asked, internet.plan, internet.errorId = "", SidecarBridgeInternetChoice{}, nil, ""
	})
}

// Asks the enclave of id at once, where its page is open.
func (self *SidecarBridgeViewController) readInternetNow(id string) {
	if id == self.internetId && !self.stopped {
		self.asking(true, func() {
			self.readInternet(0)
		})
	}
}

// Takes it up again with the screen. A choice that was being looked at as the screen
// went is not looked at any more.
func (self *SidecarBridgeViewController) startInternet() {
	self.internetId, self.checkedId = "", ""
	for id, internet := range self.current().internets {
		if internet.step == SidecarBridgeInternetChecking {
			self.closeInternet(id)
		}
	}
	self.followInternet()
}

func sidecarBridgeInternetErrorOf(err error) string {
	id, _ := sidecarComputeActErrorOf(err)
	return id
}

// The open enclave's, null where there is none to speak of.
func (self *sidecarBridgeState) internetSnapshot() *SidecarBridgeInternet {
	card := self.internetCard()
	if card == nil {
		return nil
	}
	internet := self.internets[card.id]
	shown := &SidecarBridgeInternet{
		StateId: SidecarBridgeInternetReading, Choices: &SidecarBridgeInternetChoiceList{},
		StepId: internet.step, AskedId: internet.asked.ModeId, AskedName: internet.asked.Name, ErrorId: internet.errorId,
	}
	if internet.plan != nil {
		shown.WarningId = internet.plan.warningId
	}
	status := internet.status
	switch {
	case status != nil && status.answers:
		shown.StateId = SidecarBridgeInternetReady
	case status != nil:
		shown.StateId = SidecarBridgeInternetUnasked
	case internet.failed:
		shown.StateId = SidecarBridgeInternetUnavailable
	}
	if status == nil {
		return shown
	}
	shown.ModeId, shown.ModeName, shown.ChosenId, shown.ChosenName, shown.ReasonId = status.modeId, status.modeName, status.chosenId, status.chosenName, status.reasonId
	for i := range status.choices {
		choice := status.choices[i]
		shown.Choices.Add(&choice)
	}
	shown.CanChange = internet.step != SidecarBridgeInternetChecking && internet.step != SidecarBridgeStepWorking && 0 < len(status.choices)
	return shown
}

// The core's words for a way, and for what keeps the enclave from one.
var (
	sidecarBridgeInternetModes = map[sidecar.EnclaveEgressMode]string{
		sidecar.EnclaveEgressAuto:   SidecarBridgeInternetAuto,
		sidecar.EnclaveEgressExits:  SidecarBridgeInternetExit,
		sidecar.EnclaveEgressNone:   SidecarBridgeInternetNone,
		sidecar.EnclaveEgressDirect: SidecarBridgeInternetDirect,
	}
	sidecarBridgeInternetBars = map[string]string{
		"":                                 "",
		sidecar.EnclaveEgressBarPolicy:     SidecarBridgeInternetPolicy,
		sidecar.EnclaveEgressBarAfterInput: SidecarBridgeInternetAfterInput,
		sidecar.EnclaveEgressBarUnasked:    SidecarBridgeInternetUnasked,
	}
)

// How it stands by the core's word for it. A way or a bar that this version has no word
// for is one that can't be chosen.
func sidecarBridgeInternetStatusOf(answer *sidecar.EnclaveEgressStatus) *sidecarBridgeInternetStatus {
	status := &sidecarBridgeInternetStatus{
		incarnation: int64(answer.Incarnation), name: answer.Name, answers: answer.Held != nil,
		chosenId: sidecarBridgeInternetModes[answer.Chosen], chosenName: sidecarViewLine(answer.ChosenExitName),
	}
	if held := answer.Held; held != nil {
		status.modeId, status.modeName = sidecarBridgeInternetModes[held.Mode], sidecarViewLine(answer.HeldExitName)
		switch {
		case held.Mode == answer.Chosen && held.Exit == answer.ChosenExit:
		case held.Reason == sidecar.EnclaveEgressReasonUnread:
			status.reasonId = SidecarBridgeInternetUnread
		case held.Reason == sidecar.EnclaveEgressReasonNotApplied:
			status.reasonId = SidecarBridgeInternetNotApplied
		default:
			status.reasonId = SidecarBridgeInternetChanging
		}
	}
	for _, option := range answer.Options {
		if option == nil || sidecarBridgeInternetModes[option.Mode] == "" {
			continue
		}
		choice := SidecarBridgeInternetChoice{
			Key: option.Choice, ModeId: sidecarBridgeInternetModes[option.Mode], Name: sidecarViewLine(option.ExitName),
			IsChosen: option.Chosen, IsAvailable: option.Chosen || option.Bar == "",
		}
		if !choice.IsAvailable {
			why, known := sidecarBridgeInternetBars[option.Bar]
			if !known {
				why = SidecarBridgeInternetPolicy
			}
			choice.WhyNotId = why
		}
		status.choices = append(status.choices, choice)
	}
	return status
}

// See sidecarBridgeHoldsSource.
func (self *sidecarBridgeEnclaveActs) enclaveInternet(ctx context.Context, enclaveId string) (*sidecarBridgeInternetStatus, error) {
	id, err := sidecar.ParseId(enclaveId)
	if err != nil {
		return nil, err
	}
	answer, err := self.enclaves(ctx).egressStatus(ctx, id)
	if err != nil {
		return nil, err
	}
	return sidecarBridgeInternetStatusOf(answer), nil
}

// See sidecarBridgeHoldsSource. An enclave that was started again since it was shown is
// another machine, which took in other content.
func (self *sidecarBridgeEnclaveActs) planEnclaveInternet(ctx context.Context, enclaveId string, shown *sidecarBridgeInternetStatus, key string) (*sidecarBridgeInternetPlan, error) {
	id, err := sidecar.ParseId(enclaveId)
	if err != nil {
		return nil, err
	}
	review, err := self.enclaves(ctx).egressReviewOf(ctx, id, shown.name, key)
	if err != nil {
		return nil, err
	}
	if shown.incarnation < 0 || review.Target.Incarnation != uint64(shown.incarnation) {
		return nil, sidecar.ErrEnclaveSettingsConflict
	}
	plan := &sidecarBridgeInternetPlan{review: review}
	switch {
	case review.Mode == sidecar.EnclaveEgressDirect:
		plan.warningId = SidecarBridgeInternetProviderSees
	case review.TookTainted:
		plan.warningId = SidecarBridgeInternetTookInput
	}
	return plan, nil
}

// See sidecarBridgeHoldsSource. The core's review has passed by then, so what it denies
// is what the person denied, or left without an answer, as for a deletion.
func (self *sidecarBridgeEnclaveActs) changeEnclaveInternet(ctx context.Context, plan *sidecarBridgeInternetPlan) (bool, error) {
	err := self.enclaves(ctx).egressChange(ctx, plan.review)
	if sidecarControlErrorIs(err, sidecar.ErrSidecarGateDenied) || errors.Is(err, errSidecarPresenceRefused) {
		return false, nil
	}
	return err == nil, err
}
