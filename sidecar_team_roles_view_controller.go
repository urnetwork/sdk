//go:build !ios_extension

package sdk

// sidecar_team_roles_view_controller.go -- the Team's roles, and one role's page
// (DESIGN-UI.md's TM5 and TM6): who and what holds each role, what it reaches and
// what it manages, as the network's signed policy has them
// (sidecar_team_access.go).
//
//   - The list is the seven built-in roles, then the groups and tags of the
//     policy. None has an address range yet, and the page says so.
//   - A role's page counts its rules and shows the first few. All of them are the
//     access rules page's, asked for with this role (SetRole).
//   - It changes nothing.

import (
	"context"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamRolesViewListener interface {
	TeamRolesChanged()
}

// The role whose page is open.
type SidecarTeamAccessRolePage struct {
	// nil once the policy has the role no more
	Row *SidecarTeamAccessRoleRow `json:"row"`
	Key string                    `json:"key"`
	// SidecarTeamManages* values, of a built-in role. A group or a tag manages
	// nothing
	Manages *StringList `json:"manages"`
	// who may give the tag to a device, as the policy writes them
	Owners *StringList `json:"owners"`
	// the first rules that let its holders reach something, of Row.RuleCount
	Rules *SidecarTeamAccessRuleRowList `json:"rules"`
}

// The pages as they are now.
type SidecarTeamRolesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// when the policy shown was signed
	AsOfMillis int64 `json:"as_of_millis"`
	// the Team's policy is one that somebody wrote, else the one every Team has
	HasPolicy bool `json:"has_policy"`
	// nil where this device can't read them
	Addresses *SidecarTeamAddresses `json:"addresses"`

	Query string                        `json:"query"`
	List  *SidecarListWindow            `json:"list"`
	Rows  *SidecarTeamAccessRoleRowList `json:"rows"`

	// the role whose page is open, nil for none, and who and what holds it
	Role        *SidecarTeamAccessRolePage      `json:"role"`
	HolderQuery string                          `json:"holder_query"`
	Holders     *SidecarListWindow              `json:"holders"`
	HolderRows  *SidecarTeamAccessHolderRowList `json:"holder_rows"`

	// as SidecarTeamRulesSnapshot.EditReasonId, for a group's people and own roles
	EditReasonId string `json:"edit_reason_id"`
}

type sidecarTeamRolesState struct {
	read     sidecarRead
	teamRead sidecarRead
	facts    *sidecarTeamFacts
	book     *sidecarTeamAccessBook

	query string
	limit int
	rows  sidecarWindow[SidecarTeamAccessRoleRow]

	// the key of the role whose page is open, "" for none
	roleKey     string
	role        *SidecarTeamAccessRolePage
	holderQuery string
	holderLimit int
	holders     sidecarWindow[SidecarTeamAccessHolderRow]
}

// The controller. Safe for concurrent use.
type SidecarTeamRolesViewController struct {
	*sidecarView[sidecarTeamRolesState]

	// the goroutine's own
	reading      *sidecarTeamAccessReading[sidecarTeamRolesState]
	rowKeeper    sidecarRowKeeper[SidecarTeamAccessRoleRow]
	holderKeeper sidecarRowKeeper[SidecarTeamAccessHolderRow]
}

// The roles of the Team of the person signed in to api. Close it with the screen.
func (self *Sidecar) OpenTeamRolesViewController(api *Api) *SidecarTeamRolesViewController {
	return newSidecarTeamRolesViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamRolesViewController(ctx context.Context, source sidecarTeamAccessSource, member sidecarViewMember) *SidecarTeamRolesViewController {
	self := &SidecarTeamRolesViewController{}
	opened := sidecarTeamRolesState{limit: sidecarTeamAccessPageRowCount, holderLimit: sidecarTeamAccessPageRowCount}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), opened, sidecarViewHooks[sidecarTeamRolesState]{
		member: member,
		left: func(state *sidecarTeamRolesState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() { self.reading.start() },
	})
	self.reading = newSidecarTeamAccessReading(self.sidecarView, source,
		func(state *sidecarTeamRolesState) *sidecarRead { return &state.read },
		func(state *sidecarTeamRolesState) *sidecarRead { return &state.teamRead },
		func(state *sidecarTeamRolesState) **sidecarTeamFacts { return &state.facts },
		func(state *sidecarTeamRolesState) **sidecarTeamAccessBook { return &state.book },
		self.show, nil)
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamRolesViewController) AddListener(listener SidecarTeamRolesViewListener) Sub {
	return self.listen(listener.TeamRolesChanged)
}

// The rules of a role that its page shows.
const sidecarTeamRoleRuleCount = 12

// Works out what is shown. On the view's goroutine.
func (self *SidecarTeamRolesViewController) show(state *sidecarTeamRolesState) {
	rows, holders := []*SidecarTeamAccessRoleRow{}, []*SidecarTeamAccessHolderRow{}
	matchCount, holderCount := 0, 0
	state.role = nil
	if book := state.book; book != nil {
		query := sidecarTeamAccessQuery(state.query)
		for _, role := range book.sidecarTeamAccess.roles {
			if !sidecarTeamAccessFinds(query, role.name) {
				continue
			}
			if matchCount += 1; matchCount <= state.limit {
				rows = append(rows, role.row())
			}
		}
		if state.roleKey != "" {
			state.role = &SidecarTeamAccessRolePage{Key: state.roleKey, Manages: NewStringList(), Owners: NewStringList(), Rules: &SidecarTeamAccessRuleRowList{}}
			if role := book.roles[state.roleKey]; role != nil {
				state.role.Row = role.row()
				state.role.Owners = sidecarTeamAccessTexts(role.owners)
				if role.kind == SidecarTeamAccessBuiltIn {
					for _, manages := range sidecarTeamManages {
						if sidecarTeamRoleHas(role.name, manages.act) {
							state.role.Manages.Add(manages.id)
						}
					}
				}
				for _, i := range role.reach[:min(len(role.reach), sidecarTeamRoleRuleCount)] {
					state.role.Rules.Add(book.sidecarTeamAccess.rules[i].row())
				}
				holderQuery := sidecarTeamAccessQuery(state.holderQuery)
				for _, row := range book.holders(role) {
					if !sidecarTeamAccessFinds(holderQuery, row.Email, row.DeviceName, row.Address) {
						continue
					}
					if holderCount += 1; holderCount <= state.holderLimit {
						holders = append(holders, row)
					}
				}
			}
		}
	}
	state.rows = self.rowKeeper.keep(&state.rows, rows, matchCount)
	state.holders = self.holderKeeper.keep(&state.holders, holders, holderCount)
}

func (self *SidecarTeamRolesViewController) set(change func(state *sidecarTeamRolesState)) {
	self.do(func() {
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamRolesState) {
			change(state)
			self.show(state)
		})
	})
}

// Reads the policy again, as the person asked.
func (self *SidecarTeamRolesViewController) Refresh() {
	self.do(func() {
		self.reading.refresh(self.current().facts)
	})
}

// Lists the groups and tags that have query in their name, and the built-in roles
// by their SidecarTeamRole* value; "" for all.
func (self *SidecarTeamRolesViewController) SetQuery(query string) {
	self.set(func(state *sidecarTeamRolesState) {
		state.query, state.limit = query, sidecarTeamAccessPageRowCount
	})
}

func (self *SidecarTeamRolesViewController) LoadOlder() {
	self.set(func(state *sidecarTeamRolesState) {
		if state.rows.hasOlder {
			state.limit += sidecarTeamAccessPageRowCount
		}
	})
}

// Opens the page of the role with key, a row's or a rule's.
func (self *SidecarTeamRolesViewController) OpenRole(key string) {
	self.set(func(state *sidecarTeamRolesState) {
		state.roleKey, state.holderQuery, state.holderLimit = key, "", sidecarTeamAccessPageRowCount
	})
}

func (self *SidecarTeamRolesViewController) CloseRole() {
	self.OpenRole("")
}

// Lists the holders whose address, name or IP address has query in it.
func (self *SidecarTeamRolesViewController) SetHolderQuery(query string) {
	self.set(func(state *sidecarTeamRolesState) {
		state.holderQuery, state.holderLimit = query, sidecarTeamAccessPageRowCount
	})
}

func (self *SidecarTeamRolesViewController) LoadOlderHolders() {
	self.set(func(state *sidecarTeamRolesState) {
		if state.holders.hasOlder {
			state.holderLimit += sidecarTeamAccessPageRowCount
		}
	})
}

// The snapshot now, with every row.
func (self *SidecarTeamRolesViewController) GetSnapshot() *SidecarTeamRolesSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, with the rows that changed since the snapshot of version,
// which the app holds; all of them for a version that is held no more.
func (self *SidecarTeamRolesViewController) GetSnapshotSince(version int64) *SidecarTeamRolesSnapshot {
	state, nowVersion, held := self.since(version)
	var heldRows *sidecarWindow[SidecarTeamAccessRoleRow]
	var heldHolders *sidecarWindow[SidecarTeamAccessHolderRow]
	if held != nil {
		heldRows, heldHolders = &held.rows, &held.holders
	}
	rows, holders := &SidecarTeamAccessRoleRowList{}, &SidecarTeamAccessHolderRowList{}
	snapshot := &SidecarTeamRolesSnapshot{
		Version:     nowVersion,
		Read:        sidecarTeamAccessReadState(&state.read, &state.teamRead, state.facts),
		Query:       state.query,
		List:        sidecarListWindowOf(&state.rows, heldRows, rows.Add),
		Rows:        rows,
		Role:        state.role,
		HolderQuery: state.holderQuery,
		Holders:     sidecarListWindowOf(&state.holders, heldHolders, holders.Add),
		HolderRows:  holders,

		EditReasonId: sidecarTeamRulesEditReason(state.facts, state.book),
	}
	if book := state.book; book != nil {
		snapshot.AsOfMillis, snapshot.HasPolicy, snapshot.Addresses = book.timeMillis, book.hasDocument, book.addresses
	}
	return snapshot
}
