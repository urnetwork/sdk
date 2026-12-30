//go:build !ios_extension

package sdk

// sidecar_team_pre_approval.go -- an auth key that lets its devices in without a question
// to anybody (DESIGN-UI.md's TM4; DESIGN.md §7.8 and §7.9).
//
//   - A person makes it here, with a role, a count and an end. What lets a device in is a
//     statement that this device signs, so the server can neither make such a key nor
//     widen one.
//   - It needs a role: its devices belong to the Team and to no person.
//   - Whoever has a copy of the key can use it until it ends, as often as its count
//     allows. Ending it here signs that too, which is what stops a copy.

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Why a key can't let devices in by itself (SidecarTeamAddForm.PreApprovedReasonId),
// beside the SidecarTeamNot* values.
const (
	// it has no role
	SidecarTeamKeyNeedsRole = "needs_role"
	// the network's storage is on this device alone, which no other device joins
	SidecarTeamKeyNoStorage = "no_storage"
)

// The most signs of a key's name, which the network's settings refuse past.
const sidecarTeamKeyNameRuneCount = 64

// Before the statement's id: the row of a statement that lets devices in and is no listed key's.
const sidecarTeamOnlyAdmitsKey = "admits:"

// What the log and the network's settings say of a key, beside the server's row.
type sidecarTeamKeyLetsIn struct {
	name string
	// the tags its devices take, as the policy's roles name them (sidecarTeamKeyRole.tagId)
	tagIds []string
	// the statement by which it lets devices in, "" for none, which ends with the key
	delegationId      string
	admitsUntilMillis int64
	letInLeft         int64
	// the server has no such key any more, and the statement stands
	onlyAdmits bool
}

// The roles that a key can give, and why no key can let a device in here.
type sidecarTeamKeyChoices struct {
	roles        []*sidecarTeamKeyRole
	letsInReason string
}

// Why a key's name can't be kept, "" where it can or there is none.
func (self *sidecarTeamAddSettings) keyNameError(name string) string {
	name = strings.TrimSpace(name)
	switch {
	case !utf8.ValidString(name) || strings.ContainsFunc(name, func(sign rune) bool { return !unicode.IsPrint(sign) }):
		return SidecarTeamRoleNameNotAllowed
	case sidecarTeamKeyNameRuneCount < utf8.RuneCountInString(name):
		return SidecarTeamRoleNameTooLong
	}
	return ""
}

// Why the key that is asked for can't let its devices in by itself, "" where it can.
func (self *sidecarTeamAddState) notLettingIn(asked *sidecarTeamAsked) string {
	if self.facts == nil || self.facts.refused != nil {
		return SidecarTeamNotUnread
	}
	if not := self.facts.standing.not(sidecarTeamActLettingKeys); not != "" {
		return not
	}
	switch {
	case !sidecarTeamWayTakesRole(asked.way):
		return SidecarTeamKeyNeedsRole
	case !self.keyRolesRead.answered && self.keyRolesRead.errorId != "":
		return self.keyRolesRead.errorId
	case !self.keyRolesRead.answered:
		return SidecarTeamNotUnread
	case self.letsInReason != "":
		return self.letsInReason
	case asked.keyRole == nil:
		return SidecarTeamKeyNeedsRole
	case !asked.keyRole.owned:
		// the log takes it from the owners of the role's tag alone
		return SidecarTeamNotRole
	}
	return ""
}

// Why what is asked is not the person's to send now, "" where it is.
func (self *sidecarTeamAddState) notSendable(asked *sidecarTeamAsked) string {
	if not := asked.notSendable(self.facts); not != "" || !asked.preApproved {
		return not
	}
	return self.notLettingIn(asked)
}

// Whether the key lets its devices in without a question to anybody.
func (self *SidecarTeamAddViewController) SetPreApproved(id int64, preApproved bool) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		if !preApproved || self.current().notLettingIn(&form.asked) == "" {
			form.asked.preApproved = preApproved
		}
	})
}

// What the Team calls the key, "" for nothing.
func (self *SidecarTeamAddViewController) SetKeyName(id int64, name string) {
	self.edit(id, func(form *sidecarTeamAddForm) {
		if facts := self.current().facts; sidecarTeamWayMakesKey(form.asked.way) && facts != nil && facts.standing.sees(sidecarTeamActNameKeys) {
			form.asked.keyName = name
		}
	})
}

// Whether a way makes a key.
func sidecarTeamWayMakesKey(way string) bool {
	return way == SidecarTeamWayQrCode || sidecarTeamWayTakesRole(way)
}

// A key's form: whether it lets its devices in, how long at the most, and its name.
func (self *SidecarTeamAddViewController) addKeyLetsIn(state *sidecarTeamAddState, form *SidecarTeamAddForm) {
	asked := &state.form.asked
	form.PreApproved, form.PreApprovedReasonId = asked.preApproved, state.notLettingIn(asked)
	form.MaxExpireSeconds = self.settings.KeyMaxSeconds
	form.KeyName, form.KeyNameErrorId = asked.keyName, self.settings.keyNameError(asked.keyName)
	form.KeyNameReasonId = SidecarTeamNotUnread
	if state.facts != nil && state.facts.refused == nil {
		form.KeyNameReasonId = state.facts.standing.not(sidecarTeamActNameKeys)
	}
}

// A key's row: its name, its role by the policy that this device verified, and what it
// still lets in.
func (self *sidecarTeamAddState) showKeyLetsIn(row *SidecarTeamAuthKeyRow, key *sidecarTeamKeyLetsIn) {
	row.Name, row.OnlyAdmits = sidecarViewLine(key.name), key.onlyAdmits
	if key.delegationId != "" {
		row.PreApproved, row.AdmitsUntilMillis, row.LetInLeft = true, key.admitsUntilMillis, key.letInLeft
	}
	for _, role := range self.keyRoles {
		for _, tagId := range key.tagIds {
			if role.tagId == tagId && row.Role == nil {
				row.Role = role.choice()
			}
		}
	}
}

// What ending a key or a client of the list ends: the server's id of it, "" where the
// server has it no more, and the statement by which a key lets devices in.
func (self *sidecarTeamFacts) keyEnds(way string, id string) (targetId string, delegationId string) {
	if way != SidecarTeamWayAuthKey {
		return id, ""
	}
	for i := range self.authKeyFacts {
		if key := &self.authKeyFacts[i]; key.id == id {
			if key.onlyAdmits {
				return "", key.delegationId
			}
			return id, key.delegationId
		}
	}
	return id, ""
}

// Whether a key of the list has a role, whose name the policy knows.
func (self *sidecarTeamFacts) keysHaveRoles() bool {
	for i := range self.authKeyFacts {
		if len(self.authKeyFacts[i].tagIds) != 0 {
			return true
		}
	}
	return false
}
