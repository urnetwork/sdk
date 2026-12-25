//go:build !ios_extension

package sdk

// sidecar_team_rules_foot.go -- the foot that the pages of the Team's policy share: what
// the person's draft changes, its review and its save (sidecar_team_rules_change.go).

// The calls of the foot, for a controller to embed. Safe for concurrent use.
type sidecarTeamRulesFoot[S any] struct {
	changes *sidecarTeamRulesChanger[S]
	laidOf  func(state *S) *sidecarTeamRulesLaid
}

// Forgets what the person changed in the policy and has not saved, on every page about
// it.
func (self *sidecarTeamRulesFoot[S]) DiscardDraft() {
	self.changes.view.do(func() {
		if self.changes.saving() {
			return
		}
		sidecarViewSet(self.changes.view, func(state *S) {
			self.changes.redraft(state, nil)
			self.changes.show(state)
		})
	})
}

// Works out what the draft changes, and shows it to be confirmed.
func (self *sidecarTeamRulesFoot[S]) Review() {
	self.changes.view.do(func() {
		state := self.changes.view.current()
		if sidecarTeamRulesDraftState(self.changes.factsOf(state), self.changes.bookOf(state), self.laidOf(state)).ReviewReasonId == "" {
			self.changes.review()
		}
	})
}

// Saves the change that is shown, once.
func (self *sidecarTeamRulesFoot[S]) ConfirmChange(id int64) {
	self.changes.view.do(func() { self.changes.confirm(id) })
}

// Closes a change that is not being saved. One that was not confirmed changes nothing,
// and the draft stays.
func (self *sidecarTeamRulesFoot[S]) CloseChange(id int64) {
	self.changes.view.do(func() { self.changes.close(id) })
}

// Says yes to what the change warns of, or takes it back.
func (self *sidecarTeamRulesFoot[S]) SetChangeUnderstood(id int64, understood bool) {
	self.changes.view.do(func() { self.changes.understand(id, understood) })
}

// Takes the test with key, one of a blocked change's Failed, out of the policy too.
func (self *sidecarTeamRulesFoot[S]) RemoveCheck(id int64, key string) {
	self.changes.view.do(func() { self.changes.removeCheck(id, key) })
}

// Takes the people who left the Team, a blocked change's Departed, out of the rules and
// groups too.
func (self *sidecarTeamRulesFoot[S]) DropDeparted(id int64) {
	self.changes.view.do(func() { self.changes.dropDeparted(id) })
}
