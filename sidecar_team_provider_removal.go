//go:build !ios_extension

package sdk

// sidecar_team_provider_removal.go -- what the removal of a Team's identity
// provider does to its people's access (TM8), beside sidecar_team_sign_in_changes.go.
//
// A provider ends its people's access by a deadline that they renew there. Without
// it some have none, among whom may be somebody the provider had shut out, whom from
// then on the Owner alone can remove. So the removal is asked with their names in
// front of the person, it is not made where other people than those would keep an
// access, and what came of it names them again.

import (
	"context"
	"slices"
)

// Somebody whose access no deadline ends any more.
type SidecarTeamOpenPerson struct {
	MemberId string `json:"member_id"`
	Email    string `json:"email"`
	// a SidecarTeamRole* value
	RoleId string `json:"role_id"`
}

type SidecarTeamOpenPersonList struct {
	exportedList[*SidecarTeamOpenPerson]
}

// What the removal does to the people's access, and once it is made, did.
type SidecarTeamProviderEffect struct {
	// how many keep their access with no deadline, the first of them by name, and
	// whether there are more than these
	OpenCount   int64                      `json:"open_count"`
	Open        *SidecarTeamOpenPersonList `json:"open"`
	HasMoreOpen bool                       `json:"has_more_open"`
	// how many have to sign in through the Team's next provider before their
	// deadline, and how many are past theirs and stay out
	BoundedCount int64 `json:"bounded_count"`
	OverCount    int64 `json:"over_count"`
	// the directory sync ends with it
	EndsSync bool `json:"ends_sync"`
}

// The effect as it was read. Immutable.
type sidecarTeamProviderEffect struct {
	openCount    int64
	open         []SidecarTeamOpenPerson
	boundedCount int64
	overCount    int64
	endsSync     bool
}

// Whether nobody keeps an access who was not in front of the person in shown, and
// the sync ends only where that was said.
func (self *sidecarTeamProviderEffect) within(shown *sidecarTeamProviderEffect) bool {
	if shown == nil || shown.openCount < self.openCount || self.endsSync && !shown.endsSync {
		return false
	}
	// the names are of the first ones alone, so where not all of them are named another
	// one may be in place of one who left: the counts are what can be compared
	named := int64(len(self.open)) == self.openCount && int64(len(shown.open)) == shown.openCount
	return !named || !slices.ContainsFunc(self.open, func(person SidecarTeamOpenPerson) bool {
		return !slices.ContainsFunc(shown.open, func(one SidecarTeamOpenPerson) bool { return one.MemberId == person.MemberId })
	})
}

func (self *sidecarTeamProviderEffect) snapshot() *SidecarTeamProviderEffect {
	if self == nil {
		return nil
	}
	effect := &SidecarTeamProviderEffect{
		OpenCount: self.openCount, Open: &SidecarTeamOpenPersonList{}, HasMoreOpen: int64(len(self.open)) < self.openCount,
		BoundedCount: self.boundedCount, OverCount: self.overCount, EndsSync: self.endsSync,
	}
	for i := range self.open {
		person := self.open[i]
		effect.Open.Add(&person)
	}
	return effect
}

// The change once the plan of its removal is there.
func (self *sidecarTeamSignInChange) planned(effect *sidecarTeamProviderEffect, err error) *sidecarTeamSignInChange {
	next := *self
	next.step, next.effect, next.err = SidecarTeamStepConfirm, effect, nil
	if err != nil || effect == nil {
		next.step, next.effect, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
		if next.err == nil {
			next.err = &sidecarTeamError{code: SidecarTeamErrorFailed}
		}
	}
	return &next
}

// Reads what the removal that is open would do, for the person to read before it.
func (self *SidecarTeamSignInViewController) planRemoval() {
	change := self.current().change
	if change == nil || change.act != SidecarTeamSignInRemove || change.step != SidecarTeamStepChecking {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.plans, func(ctx context.Context) (*sidecarTeamProviderEffect, error) {
		return self.source.planRemoveProvider(ctx, change.providerId)
	}, func(effect *sidecarTeamProviderEffect, err error) {
		if now := self.current().change; now != nil && now.id == change.id && now.step == SidecarTeamStepChecking {
			self.setChange(now.planned(effect, err))
		}
	})
}

// Removes the provider, where its removal still does what the person read. What it
// did is told after.
func (self *sidecarTeamSignInChange) sendRemoval(ctx context.Context, changer sidecarTeamSignInChanger) (*sidecarTeamProviderEffect, error) {
	effect, err := changer.planRemoveProvider(ctx, self.providerId)
	if err != nil {
		return nil, err
	}
	if !effect.within(self.effect) {
		return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	return changer.removeProvider(ctx, self.providerId)
}
