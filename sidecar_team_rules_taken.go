//go:build !ios_extension

package sdk

// sidecar_team_rules_taken.go -- on the access rules' page, for a person who may change
// them: the rules that this device took as it found them (DESIGN-UI.md's D-UI-101). A
// device that was offline for very long starts again from a saved state of the Team. It
// can't check each change of the rules since, so the page says when that was, who signed
// the state, and what the rules now allow more than the ones this device had, or that it
// can't tell. It stands until the person has looked at it.

import (
	"context"
	"strconv"
)

// Rules that this device took as it found them.
type SidecarTeamRulesTaken struct {
	Key string `json:"key"`
	// how many more there are after this one, each shown once the one before is seen
	MoreCount int64 `json:"more_count"`
	// the time up to which this device had checked every change, 0 where that isn't known,
	// and when the state that it started from was signed, and by whom, null where that
	// isn't known
	BeforeMillis int64                     `json:"before_millis"`
	TakenMillis  int64                     `json:"taken_millis"`
	SignedBy     *SidecarTeamAccessSubject `json:"signed_by"`
	// the rules before could be read, and Gains is what the rules now allow more. False: it
	// can't be told, and the person reads the rules themselves
	Compared bool                        `json:"compared"`
	Gains    *SidecarTeamRulesEffectList `json:"gains"`
	// how many there are beside those in Gains
	MoreGainCount int64 `json:"more_gain_count"`
	// SidecarTeamRulesTakenWorking or SidecarTeamRulesTakenFailed, "" before anything
	StepId string `json:"step_id"`
}

// Where saying that they were seen is (SidecarTeamRulesTaken.StepId).
const (
	SidecarTeamRulesTakenWorking = "working"
	SidecarTeamRulesTakenFailed  = "failed"
)

// One such start as a source has it. Immutable.
type sidecarTeamRulesTaken struct {
	version        uint64
	beforeMillis   int64
	timeMillis     int64
	signerDeviceId string
	signerMemberId string
	compared       bool
	gainCount      int
	gains          []*sidecarTeamRulesPlanEffect
}

func (self *sidecarTeamRulesTaken) key() string {
	return strconv.FormatUint(self.version, 10)
}

// Saying that the rules with a key were seen.
type sidecarTeamRulesTakenAct struct {
	key  string
	step string
}

// The oldest that nobody has looked at, nil for none.
func (self *sidecarTeamRulesState) taken() *SidecarTeamRulesTaken {
	book := self.book
	if book == nil || len(book.rulesTaken) == 0 {
		return nil
	}
	taken := book.rulesTaken[0]
	shown := &SidecarTeamRulesTaken{
		Key: taken.key(), MoreCount: int64(len(book.rulesTaken) - 1), BeforeMillis: taken.beforeMillis, TakenMillis: taken.timeMillis,
		Compared: taken.compared, Gains: &SidecarTeamRulesEffectList{}, MoreGainCount: int64(max(0, taken.gainCount-len(taken.gains))),
	}
	if taken.signerDeviceId != "" || taken.signerMemberId != "" {
		shown.SignedBy = book.subject(taken.signerMemberId, taken.signerDeviceId)
	}
	for _, effect := range taken.gains {
		shown.Gains.Add(book.effect(effect))
	}
	if self.takenAct.key == shown.Key {
		shown.StepId = self.takenAct.step
	}
	return shown
}

// The person has looked at the rules taken that are shown with key: they are not shown
// again.
func (self *SidecarTeamRulesViewController) SeeRulesTaken(key string) {
	self.do(func() {
		state := self.current()
		if state.book == nil || len(state.book.rulesTaken) == 0 || state.takenAct.step == SidecarTeamRulesTakenWorking {
			return
		}
		taken := state.book.rulesTaken[0]
		if taken.key() != key {
			return
		}
		setStep := func(step string) {
			self.change(func(state *sidecarTeamRulesState) {
				state.takenAct = sidecarTeamRulesTakenAct{key: key, step: step}
			})
		}
		setStep(SidecarTeamRulesTakenWorking)
		sidecarViewSend(self.sidecarView, &self.takenSends, func(ctx context.Context) (bool, error) {
			return true, self.writer.seeRulesTaken(ctx, taken.version)
		}, func(_ bool, err error) {
			if err != nil {
				setStep(SidecarTeamRulesTakenFailed)
				return
			}
			setStep("")
			self.reading.refresh(self.current().facts)
		})
	})
}
