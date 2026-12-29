//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_access.go -- asking for access at a blocked endpoint (DESIGN-UI.md's
// BR4, Q-UI-30), as a part of the Bridge controller, for a person who may not change
// the access rules: who decides, for how long, and where their request stands. One who
// may change them adds the rule in place (sidecar_bridge_rule.go). The core judges who
// decides, and files nothing when they are others than the person was shown.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/urnetwork/sidecar"
)

// Where the person's request for an endpoint stands (SidecarBridgeAccess.StateId), ""
// before the first answer.
const (
	// nothing is asked, or what was is over
	SidecarBridgeAccessNone = "none"
	// asked, and somebody has still to answer
	SidecarBridgeAccessWaiting = "waiting"
	// approved. The network takes it in in a moment
	SidecarBridgeAccessApproved = "approved"
	SidecarBridgeAccessGranted  = "granted"
	// refused. The person can ask again at AgainMillis
	SidecarBridgeAccessRefused = "refused"
	// the network's rules let nobody ask for it from this device
	SidecarBridgeAccessNoRule = "no_rule"
)

// Why a member decides (SidecarBridgeAccessDecider.ForId), "" for one the rule names
// otherwise.
const (
	// the endpoint's device is theirs
	SidecarBridgeAccessForOwner = "owner"
	// the endpoint's device is tagged, and they are its sponsor
	SidecarBridgeAccessForSponsor = "sponsor"
)

// How asking or taking back went (SidecarBridgeAccess.StepId), beside
// SidecarBridgeStepWorking and SidecarBridgeStepFailed. Empty before anything.
const (
	// nothing was asked: others decide now, and these are they
	SidecarBridgeAccessChanged = "changed"
	// nothing was asked: too many of this device's requests wait already
	SidecarBridgeAccessTooMany = "too_many"
)

// A member who decides.
type SidecarBridgeAccessDecider struct {
	MemberId string `json:"member_id"`
	// their address, "" where this device doesn't know it
	Name string `json:"name"`
	// it is the person who asks
	You bool `json:"you"`
	// a SidecarBridgeAccessFor* value
	ForId string `json:"for_id"`
}

type SidecarBridgeAccessDeciderList struct {
	exportedList[*SidecarBridgeAccessDecider]
}

func NewSidecarBridgeAccessDeciderList() *SidecarBridgeAccessDeciderList {
	return &SidecarBridgeAccessDeciderList{
		exportedList: *newExportedList[*SidecarBridgeAccessDecider](),
	}
}

// Asking for access to the endpoint whose page is open.
type SidecarBridgeAccess struct {
	Read *SidecarReadState `json:"read"`
	// a SidecarBridgeAccess* state
	StateId string `json:"state_id"`

	// the members who decide by name, the device's owner or sponsor first, and how
	// many they are in all
	Deciders     *SidecarBridgeAccessDeciderList `json:"deciders"`
	DeciderCount int64                           `json:"decider_count"`
	// the roles any of whose members decide: owner, admin, auditor or member
	RoleIds *StringList `json:"role_ids"`
	// how many of all of those have to say yes
	Count int64 `json:"count"`
	// an Owner or Admin has to say yes too
	AdminToo bool `json:"admin_too"`

	// the hours to choose from, and the ones chosen. No choice where the rule allows
	// less than an hour, and the access then lasts ForMillis
	HourChoices *Int64List `json:"hour_choices"`
	Hours       int64      `json:"hours"`
	ForMillis   int64      `json:"for_millis"`
	// the most the rule allows
	LimitMillis int64 `json:"limit_millis"`

	// of the request that stands: when it was asked, when the access ends, and when the
	// person can ask again after a refusal. 0 for not known
	AskedMillis int64 `json:"asked_millis"`
	UntilMillis int64 `json:"until_millis"`
	AgainMillis int64 `json:"again_millis"`

	CanAsk    bool `json:"can_ask"`
	CanCancel bool `json:"can_cancel"`
	// SidecarBridgeStepWorking, SidecarBridgeStepFailed, SidecarBridgeAccessChanged or
	// SidecarBridgeAccessTooMany
	StepId string `json:"step_id"`
}

type sidecarBridgeAccessState struct {
	read sidecarRead
	// the endpoint it is of, with its badge as it was judged, zero for none
	entry sidecarBridgeEntry
	held  *sidecar.ListenersAccess
	// as the person chose them, 0 for the rule's own time
	hours int64
	step  string
}

// The choices of hours within the most that a rule allows.
func sidecarBridgeAccessHours(limitMillis int64) []int64 {
	choices := []int64{}
	for _, hours := range sidecarAccessHours {
		if hours <= limitMillis/time.Hour.Milliseconds() {
			choices = append(choices, hours)
		}
	}
	return choices
}

func sidecarBridgeAccessOf(accessJson []byte) (*sidecar.ListenersAccess, error) {
	access := &sidecar.ListenersAccess{}
	if err := json.Unmarshal(accessJson, access); err != nil {
		return nil, err
	}
	if access.V != sidecar.ListenersAccessVersion {
		return nil, fmt.Errorf("bridge: an answer about access of version %d", access.V)
	}
	return access, nil
}

// The endpoint whose page asks for access, nil for none: a blocked one whose rule is not
// the person's to add, and one that opened since because they asked.
func (self *sidecarBridgeState) accessEntry() (*sidecarBridgeDevice, *sidecarBridgeEntry) {
	if self.answer == nil {
		return nil, nil
	}
	device, entry := self.answer.entry(self.entryDeviceId, self.entryKey)
	if entry == nil {
		return nil, nil
	}
	known := self.access.entry.key == entry.key
	switch plan := self.rule.plan; {
	case self.rule.entry.key != entry.key:
		if known && self.access.held != nil {
			switch self.access.held.State {
			case sidecar.ListenersAccessWaiting, sidecar.ListenersAccessApproved, sidecar.ListenersAccessGranted:
				return device, entry
			}
		}
	case plan == nil && known, plan != nil && !plan.MayEdit:
		return device, entry
	}
	return nil, nil
}

// Reads who decides about the endpoint whose page is open and where the person's request
// stands. Once for each change of the endpoint, or again.
func (self *SidecarBridgeViewController) readAccess(again bool) {
	state := self.current()
	device, shown := state.accessEntry()
	if shown == nil || !self.source.asksAccess() {
		self.accessAsks.drop()
		self.accessWaits.drop()
		self.change(func(state *sidecarBridgeState) {
			state.access = sidecarBridgeAccessState{}
		})
		return
	}
	if !again && state.access.entry == *shown || state.access.step == SidecarBridgeStepWorking {
		return
	}
	entry := *shown
	self.change(func(state *sidecarBridgeState) {
		if state.access.entry.key != entry.key {
			state.access = sidecarBridgeAccessState{}
		}
		state.access.entry = entry
		state.access.read.begin(false)
	})
	hours := self.current().access.hours
	self.accessWaits.drop()
	sidecarViewAsk(self.sidecarView, &self.accessAsks, func(ctx context.Context) (*sidecar.ListenersAccess, error) {
		accessJson, err := self.source.planAccess(ctx, device.Sidecar, entry.Kind, entry.Proto, entry.Port, hours*time.Hour.Milliseconds())
		if err != nil {
			return nil, err
		}
		return sidecarBridgeAccessOf(accessJson)
	}, func(access *sidecar.ListenersAccess, err error) {
		self.takeAccess(entry.key, access, err)
	})
}

// Shows the answer about an endpoint, and asks again for as long as a request is on its
// way.
func (self *SidecarBridgeViewController) takeAccess(key string, access *sidecar.ListenersAccess, err error) {
	if self.current().access.entry.key != key {
		return
	}
	self.change(func(state *sidecarBridgeState) {
		if err != nil {
			state.access.read.fail(err, time.Time{})
			return
		}
		sidecarReadAnswered(state, func(state *sidecarBridgeState) *sidecarRead { return &state.access.read }, time.Now(), func() bool {
			state.access.held = access
			return false
		})
	})
	if err != nil || access.State != sidecar.ListenersAccessWaiting && access.State != sidecar.ListenersAccessApproved {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.accessWaits, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.AccessInterval)
	}, func(bool, error) {
		self.asking(true, func() {
			self.readAccess(true)
		})
	})
}

// Chooses for how long the person asks: one of HourChoices. Who decides can differ with
// it.
func (self *SidecarBridgeViewController) SetAccessHours(hours int64) {
	self.do(func() {
		access := self.current().access
		if !access.canAsk() || access.hours == hours || access.forHours() == hours {
			return
		}
		for _, choice := range sidecarBridgeAccessHours(access.held.MaxMs) {
			if choice == hours {
				self.change(func(state *sidecarBridgeState) {
					state.access.hours, state.access.step = hours, ""
				})
				self.readAccess(true)
				return
			}
		}
	})
}

// Asks for access as it is shown: those people, for that time. reason is the person's
// own words to them, "" for none.
func (self *SidecarBridgeViewController) AskAccess(reason string) {
	self.sendAccess(func(access *sidecarBridgeAccessState) bool {
		return access.canAsk()
	}, func(ctx context.Context, deviceId string, access *sidecarBridgeAccessState) ([]byte, error) {
		return self.source.askAccess(ctx, &sidecar.ListenersAccessAsk{
			ListenersRuleEntry: access.entry.ruleEntry(deviceId),
			ForMs:              access.hours * time.Hour.Milliseconds(),
			Reason:             reason,
			Key:                access.held.Key,
		})
	})
}

// Takes back the request that waits.
func (self *SidecarBridgeViewController) CancelAccess() {
	self.sendAccess(func(access *sidecarBridgeAccessState) bool {
		return access.canCancel()
	}, func(ctx context.Context, deviceId string, access *sidecarBridgeAccessState) ([]byte, error) {
		return self.source.cancelAccess(ctx, access.entry.ruleEntry(deviceId))
	})
}

func (self *SidecarBridgeViewController) sendAccess(can func(access *sidecarBridgeAccessState) bool, act func(ctx context.Context, deviceId string, access *sidecarBridgeAccessState) ([]byte, error)) {
	self.do(func() {
		state := self.current()
		access := state.access
		if !can(&access) {
			return
		}
		device, entry := state.accessEntry()
		if entry == nil || entry.key != access.entry.key {
			return
		}
		key := entry.key
		setStep := func(step string) {
			self.change(func(state *sidecarBridgeState) {
				if state.access.entry.key == key {
					state.access.step = step
				}
			})
		}
		// a read that is out answers from before the act
		self.accessAsks.drop()
		self.accessWaits.drop()
		setStep(SidecarBridgeStepWorking)
		sidecarViewSend(self.sidecarView, &self.accessSends, func(ctx context.Context) (*sidecar.ListenersAccess, error) {
			accessJson, err := act(ctx, device.Sidecar, &access)
			if err != nil {
				return nil, err
			}
			return sidecarBridgeAccessOf(accessJson)
		}, func(answer *sidecar.ListenersAccess, err error) {
			switch {
			case err == nil:
				setStep("")
				self.takeAccess(key, answer, nil)
				return
			case errors.Is(err, sidecar.ErrListenersAccessStale):
				setStep(SidecarBridgeAccessChanged)
			case errors.Is(err, sidecar.ErrListenersAccessTooMany):
				setStep(SidecarBridgeAccessTooMany)
			case errors.Is(err, sidecar.ErrListenersAccessNoRule), errors.Is(err, sidecar.ErrListenersAccessNotWaiting):
				// the page says where it stands now
				setStep("")
			default:
				setStep(SidecarBridgeStepFailed)
			}
			self.readAccess(true)
		})
	})
}

func (self *sidecarBridgeEntry) ruleEntry(deviceId string) sidecar.ListenersRuleEntry {
	return sidecar.ListenersRuleEntry{Sidecar: deviceId, Kind: self.Kind, Proto: self.Proto, Port: self.Port}
}

func (self *sidecarBridgeAccessState) canAsk() bool {
	return self.held != nil && self.held.MayAsk && self.held.Key != "" && self.step != SidecarBridgeStepWorking
}

func (self *sidecarBridgeAccessState) canCancel() bool {
	return self.held != nil && self.held.State == sidecar.ListenersAccessWaiting && self.step != SidecarBridgeStepWorking
}

// The hours the access is asked for, 0 where the rule's own time is no whole number of
// them.
func (self *sidecarBridgeAccessState) forHours() int64 {
	if self.hours != 0 || self.held == nil {
		return self.hours
	}
	if hour := time.Hour.Milliseconds(); self.held.DefaultMs%hour == 0 {
		return self.held.DefaultMs / hour
	}
	return 0
}

// Asking for access as the app draws it, nil where there is nothing to draw.
func (self *sidecarBridgeAccessState) snapshot() *SidecarBridgeAccess {
	if self.entry.key == "" {
		return nil
	}
	access := &SidecarBridgeAccess{
		Read:        self.read.snapshot(),
		Deciders:    NewSidecarBridgeAccessDeciderList(),
		RoleIds:     NewStringList(),
		HourChoices: NewInt64List(),
		CanAsk:      self.canAsk(),
		CanCancel:   self.canCancel(),
		StepId:      self.step,
	}
	held := self.held
	if held == nil {
		return access
	}
	access.StateId = held.State
	for _, decider := range held.Deciders {
		access.Deciders.Add(&SidecarBridgeAccessDecider{
			MemberId: decider.MemberId.String(),
			Name:     sidecarViewLine(decider.Name),
			You:      decider.You,
			ForId:    decider.For,
		})
	}
	access.DeciderCount = int64(held.DeciderCount)
	access.RoleIds.addAll(held.Roles...)
	access.Count, access.AdminToo = int64(held.Count), held.AdminToo
	access.HourChoices.addAll(sidecarBridgeAccessHours(held.MaxMs)...)
	access.Hours, access.LimitMillis = self.forHours(), held.MaxMs
	access.ForMillis = held.DefaultMs
	if self.hours != 0 && self.hours <= math.MaxInt64/time.Hour.Milliseconds() {
		access.ForMillis = self.hours * time.Hour.Milliseconds()
	}
	access.AskedMillis, access.UntilMillis, access.AgainMillis = held.AskedMs, held.UntilMs, held.AgainMs
	return access
}
