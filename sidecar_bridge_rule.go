//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_rule.go -- a blocked endpoint (DESIGN-UI.md's BR4), as a part of
// the Bridge controller: the one rule that would open it to this device, who else
// that rule would open it to, and adding it. The core plans the rule over the
// signed policy and decides who may add it. A plan is used once, and only while
// the policy it was made on stands.

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// Where adding the rule is (SidecarBridgeRule.StepId), beside
// SidecarBridgeStepWorking and SidecarBridgeStepFailed. On ur.io's page also
// SidecarSaveNoKey and SidecarSaveNotConfirmed, after which nothing was added.
// Empty before anything.
const (
	SidecarBridgeRuleAdded = "added"
	// the policy moved, or the plan lapsed: nothing was added, and this is the
	// rule as it would be now
	SidecarBridgeRuleChanged = "changed"
	// this device writes no policy
	SidecarBridgeRuleMayNotEdit = "may_not_edit"
)

// The rule that would open a blocked endpoint to this device.
type SidecarBridgeRule struct {
	Read *SidecarReadState `json:"read"`
	// the plan's id, which Add names. "" for no rule that can be added
	Id string `json:"id"`
	// what would open it, in the policy's words
	Fix string `json:"fix"`
	// why no rule is planned: not_blocked, network_ack, unevaluated, kind,
	// no_document, refused, tests_fail, does_not_open or too_many_devices, ""
	// where one is
	UnplannedId string `json:"unplanned_id"`
	// the rule itself, as the document has it
	Rule string `json:"rule"`
	// how many other devices it opens the endpoint to: the person's own, other
	// members', and those with a tag
	OwnCount    int64 `json:"own_count"`
	MemberCount int64 `json:"member_count"`
	TaggedCount int64 `json:"tagged_count"`
	// the person may add it here
	CanAdd bool   `json:"can_add"`
	StepId string `json:"step_id"`
}

// A plan as the source has it.
type sidecarBridgePlan struct {
	V         int    `json:"v"`
	Fix       string `json:"fix"`
	Unplanned string `json:"unplanned"`
	PlanId    string `json:"plan_id"`
	Rule      string `json:"rule"`
	OpensAlso []struct {
		Whose string `json:"whose"`
		Count int64  `json:"count"`
	} `json:"opens_also"`
	MayEdit bool `json:"may_edit"`
}

func (self *sidecarBridgePlan) canAdd() bool {
	return self.PlanId != "" && self.Unplanned == "" && self.Rule != "" && self.MayEdit
}

func (self *sidecarBridgePlan) opensTo(whose string) int64 {
	for _, opens := range self.OpensAlso {
		if opens.Whose == whose {
			return opens.Count
		}
	}
	return 0
}

type sidecarBridgeRuleState struct {
	read sidecarRead
	// of the endpoint as it was planned for
	entry sidecarBridgeEntry
	plan  *sidecarBridgePlan
	step  string
}

func sidecarBridgePlanOf(planJson []byte) (*sidecarBridgePlan, error) {
	plan := &sidecarBridgePlan{}
	if err := json.Unmarshal(planJson, plan); err != nil {
		return nil, err
	}
	if plan.V != sidecarBridgeListVersion {
		return nil, fmt.Errorf("bridge: a plan of version %d", plan.V)
	}
	return plan, nil
}

// Whether the page of an endpoint has a rule to plan.
func (self *sidecarBridgeEntry) takesRule(device *sidecarBridgeDevice) bool {
	return self.Badge == sidecarBridgeBadgeBlocked && device.Whose != sidecarBridgeThisDevice &&
		0 < self.Port && slices.Contains([]string{"tcp", "udp"}, self.Proto)
}

// Plans the rule of the endpoint whose page is open, when it is blocked and is not
// what a plan was made for. Nothing for any other.
func (self *SidecarBridgeViewController) planRule(again bool) {
	state := self.current()
	var device *sidecarBridgeDevice
	var entry *sidecarBridgeEntry
	if state.answer != nil {
		device, entry = state.answer.entry(state.entryDeviceId, state.entryKey)
	}
	if entry == nil || !entry.takesRule(device) {
		self.ruleAsks.drop()
		self.change(func(state *sidecarBridgeState) {
			// what was added is said until the page closes, though nothing is
			// blocked any more
			if entry == nil || state.rule.step != SidecarBridgeRuleAdded {
				state.rule = sidecarBridgeRuleState{}
			}
		})
		self.readAccess(false)
		return
	}
	if !again && state.rule.entry == *entry {
		return
	}
	planned := *entry
	self.change(func(state *sidecarBridgeState) {
		if state.rule.entry.key != planned.key {
			state.rule = sidecarBridgeRuleState{}
		}
		state.rule.entry = planned
		state.rule.read.begin(false)
	})
	deviceId := device.Sidecar
	sidecarViewAsk(self.sidecarView, &self.ruleAsks, func(ctx context.Context) (*sidecarBridgePlan, error) {
		planJson, err := self.source.planRule(ctx, deviceId, planned.Kind, planned.Proto, planned.Port)
		if err != nil {
			return nil, err
		}
		return sidecarBridgePlanOf(planJson)
	}, func(plan *sidecarBridgePlan, err error) {
		self.change(func(state *sidecarBridgeState) {
			if err != nil {
				state.rule.read.fail(err, time.Time{})
				state.rule.plan = nil
				return
			}
			sidecarReadAnswered(state, func(state *sidecarBridgeState) *sidecarRead { return &state.rule.read }, time.Now(), func() bool {
				state.rule.plan = plan
				return false
			})
		})
		self.readAccess(again)
	})
}

// Adds the rule that is shown, by its id: the person has read it and who else it
// opens the endpoint to.
func (self *SidecarBridgeViewController) AddRule(id string) {
	self.do(func() {
		rule := self.current().rule
		if rule.plan == nil || rule.plan.PlanId != id || !rule.plan.canAdd() || rule.step == SidecarBridgeStepWorking {
			return
		}
		key := rule.entry.key
		setStep := func(step string) {
			self.change(func(state *sidecarBridgeState) {
				if state.rule.entry.key == key {
					state.rule.step = step
				}
			})
		}
		setStep(SidecarBridgeStepWorking)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (string, error) {
			resultJson, err := self.source.addRule(ctx, id)
			if err != nil {
				return "", err
			}
			result := &struct {
				V      int    `json:"v"`
				Result string `json:"result"`
			}{}
			if err := json.Unmarshal(resultJson, result); err != nil {
				return "", err
			}
			if result.V != sidecarBridgeListVersion {
				return "", fmt.Errorf("bridge: an answer of version %d", result.V)
			}
			return result.Result, nil
		}, func(result string, err error) {
			step := SidecarBridgeStepFailed
			switch {
			case err != nil:
				step = cmp.Or(sidecarSaveKeyReason(err), step)
			case result == "added":
				step = SidecarBridgeRuleAdded
			case result == "stale":
				step = SidecarBridgeRuleChanged
			case result == "may_not_edit":
				step = SidecarBridgeRuleMayNotEdit
			}
			setStep(step)
			if step != SidecarBridgeRuleAdded {
				// a plan is used once, whatever came of it
				self.planRule(true)
			}
			self.readList(false)
		})
	})
}

// Plans the rule again, as the person asked.
func (self *SidecarBridgeViewController) RetryRule() {
	self.do(func() {
		if self.current().rule.step != SidecarBridgeStepWorking {
			self.planRule(true)
		}
	})
}

// The rule as the app draws it, nil for an endpoint that has none.
func (self *sidecarBridgeRuleState) snapshot() *SidecarBridgeRule {
	if self.entry.key == "" {
		return nil
	}
	rule := &SidecarBridgeRule{Read: self.read.snapshot(), StepId: self.step}
	if plan := self.plan; plan != nil {
		rule.Id = plan.PlanId
		rule.Fix = sidecarViewLine(plan.Fix)
		rule.UnplannedId = plan.Unplanned
		rule.Rule = sidecarShownText(plan.Rule)
		rule.OwnCount, rule.MemberCount, rule.TaggedCount = plan.opensTo("own"), plan.opensTo("member"), plan.opensTo("tagged")
		rule.CanAdd = plan.canAdd() && self.step != SidecarBridgeStepWorking && self.step != SidecarBridgeRuleAdded
	}
	return rule
}
