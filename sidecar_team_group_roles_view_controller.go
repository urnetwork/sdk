//go:build !ios_extension

package sdk

// sidecar_team_group_roles_view_controller.go -- roles that follow a group at the
// Team's identity provider (DESIGN-UI.md's TM8, "Groups and roles"): which group
// stands for which role, who waits to get a role because their group has it, and what
// the provider took away since.
//
//   - A role follows one group at the most, and a group stands for one role. The pair is
//     in the Team's signed access policy, so the server learns neither of them.
//   - What the provider says reaches the Team through the server, which could say
//     anything. So nobody gets a role by it alone: a person who may give that role
//     confirms everybody by name, once, in one press for all of them.
//   - Losing one is the other way round. Somebody who leaves the group at the provider
//     loses the role by themselves, at the next run of the directory sync or at their
//     next sign-in, with no press.
//   - Owner is no role a group can stand for. Nobody becomes one by a group, and none is
//     taken away by one.
//   - An Admin's going never lowers how many signatures the Team asks. Where it would,
//     the person is listed under Leaving and an Owner or Admin decides.

import (
	"context"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamGroupRolesViewListener interface {
	TeamGroupRolesChanged()
}

// What told of a group (SidecarTeamProviderGroup.SourceId).
const (
	// the directory sync, which tells of a change when it happens
	SidecarTeamGroupBySync = "sync"
	// the people's own sign-ins, which tell of it at the next one
	SidecarTeamGroupBySignIn = "sign_in"
)

// What a press on the page does (SidecarTeamGroupRolesChange.ActId).
const (
	// a role follows a group from then on
	SidecarTeamGroupFollow = "follow"
	// it follows none any more. Whoever has the role keeps it
	SidecarTeamGroupUnfollow = "unfollow"
	// the chosen people get the role of their group
	SidecarTeamGroupGive = "give"
	// a person who left the group loses the role, where that takes a person's word
	SidecarTeamGroupTake = "take"
)

// Why a person who waits can't be given the role now, or somebody who leaves is still
// there (SidecarTeamGroupPerson.ReasonId). Why nobody can be given or lose one here is
// SidecarTeamGroupRolesSnapshot.ChangeReasonId, with the SidecarTeamNot* values.
const (
	// none of their devices is let in, and the role needs one
	SidecarTeamGroupNoDevice = "no_device"
	// another change of the Team's admins waits for its signatures
	SidecarTeamGroupWaits = "waits"
	// it would lower how many signatures the Team asks
	SidecarTeamGroupSignatures = "signatures"
	// they are an Owner, whom no group changes
	SidecarTeamGroupOwner = "owner"
	// two groups they are in stand for two built-in roles, and the first one counts
	SidecarTeamGroupOtherRole = "other_role"
)

// A group at the provider.
type SidecarTeamProviderGroup struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// as the provider calls it: other people's words
	Name string `json:"name"`
	// a SidecarTeamGroupBy* value
	SourceId string `json:"source_id"`
	// its people who are in the Team, and those who aren't
	PersonCount  int64 `json:"person_count"`
	OutsideCount int64 `json:"outside_count"`
	// the role that follows it, nil for none
	Role *SidecarTeamAccessChoice `json:"role"`
	// a role follows it and the provider doesn't tell of it any more
	Gone bool `json:"gone"`
	// the policy names the role for it and the Owners and Admins haven't signed that it
	// follows, so nobody loses the role by leaving. Choosing the role again signs it
	Unsigned bool `json:"unsigned"`
}

type SidecarTeamProviderGroupList struct {
	exportedList[*SidecarTeamProviderGroup]
}

// A person whose group and role differ.
type SidecarTeamGroupPerson struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// as the server has it: other people's words
	Email string                   `json:"email"`
	Group string                   `json:"group"`
	Role  *SidecarTeamAccessChoice `json:"role"`
	// when the provider said so
	SinceMillis int64 `json:"since_millis"`
	// waiting people: the row's switch is on
	Chosen bool `json:"chosen"`
	// waiting people: why the row has no switch, "" where it has one. Leaving people: why
	// the role isn't gone by itself, "" for no cause that is known. A SidecarTeamGroup*
	// value above
	ReasonId string `json:"reason_id"`
	// leaving people: the row has the button, whatever its reason
	CanTake bool `json:"can_take"`
}

type SidecarTeamGroupPersonList struct {
	exportedList[*SidecarTeamGroupPerson]
}

// A change that is shown, sent, or done.
type SidecarTeamGroupRolesChange struct {
	Id int64 `json:"id"`
	// a SidecarTeamGroup* value above: follow, unfollow, give or take
	ActId string `json:"act_id"`
	// SidecarTeamStepConfirm, and on
	StateId string `json:"state_id"`
	// follow and unfollow
	Group string                   `json:"group"`
	Role  *SidecarTeamAccessChoice `json:"role"`
	// follow: the role manages the Team, so the Owners and Admins sign that it follows
	// the group, and one of their devices may take it from somebody who left
	Manages bool `json:"manages"`
	// follow: how many people of the group don't have the role, and how many have the role
	// and aren't in the group. Those keep it: the provider never said that they left
	LackCount   int64 `json:"lack_count"`
	BesideCount int64 `json:"beside_count"`
	// give and take: whom
	People *SidecarTeamGroupPersonList `json:"people"`
	// how many signatures it takes, over 1 it waits for the other Owners and Admins, and
	// whether it is waiting for them now that it is done
	NeededCount int64 `json:"needed_count"`
	Waits       bool  `json:"waits"`

	CanSend      bool   `json:"can_send"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The page as it is now.
type SidecarTeamGroupRolesSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`

	// a provider or the directory sync is connected. Without one there is nothing to
	// follow, and the page says how to begin
	Connected bool `json:"connected"`
	// the directory sync is off, so a group is known from sign-ins alone
	SignInsOnly bool `json:"sign_ins_only"`

	Query  string                        `json:"query"`
	List   *SidecarListWindow            `json:"list"`
	Groups *SidecarTeamProviderGroupList `json:"groups"`
	// the group whose page is open, nil for none, and the roles it can stand for
	Group *SidecarTeamProviderGroup    `json:"group"`
	Roles *SidecarTeamAccessChoiceList `json:"roles"`

	// people whose group has a role that they lack, the longest first, how many are
	// chosen, and whether there are more than these
	Waiting     *SidecarTeamGroupPersonList `json:"waiting"`
	ChosenCount int64                       `json:"chosen_count"`
	HasMore     bool                        `json:"has_more"`
	// people who left the group, whom a person has to take the role from
	Leaving *SidecarTeamGroupPersonList `json:"leaving"`

	// why a group can't be given a role here, "" where it can
	ChangeReasonId string                       `json:"change_reason_id"`
	Change         *SidecarTeamGroupRolesChange `json:"change"`
}

type sidecarTeamGroupRolesState struct {
	read  sidecarRead
	facts *sidecarTeamFacts
}

// The controller. Safe for concurrent use.
type SidecarTeamGroupRolesViewController struct {
	*sidecarView[sidecarTeamGroupRolesState]
}

// The provider's groups and the roles that follow them, for the Team of the person
// signed in to api. Close it with the screen.
func (self *Sidecar) OpenTeamGroupRolesViewController(api *Api) *SidecarTeamGroupRolesViewController {
	return newSidecarTeamGroupRolesViewController(self.ctx, newSidecarViewPersonMember(self, api))
}

func newSidecarTeamGroupRolesViewController(ctx context.Context, member sidecarViewMember) *SidecarTeamGroupRolesViewController {
	self := &SidecarTeamGroupRolesViewController{}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamGroupRolesState{}, sidecarViewHooks[sidecarTeamGroupRolesState]{
		member: member,
		left: func(state *sidecarTeamGroupRolesState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
	})
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamGroupRolesViewController) AddListener(listener SidecarTeamGroupRolesViewListener) Sub {
	return self.listen(listener.TeamGroupRolesChanged)
}

// Reads again, as the person asked.
func (self *SidecarTeamGroupRolesViewController) Refresh() {}

// The groups whose name has query in it.
func (self *SidecarTeamGroupRolesViewController) SetQuery(query string) {}

// More groups of the list.
func (self *SidecarTeamGroupRolesViewController) LoadOlder() {}

// Opens a group's page, by its key.
func (self *SidecarTeamGroupRolesViewController) OpenGroup(key string) {}

func (self *SidecarTeamGroupRolesViewController) CloseGroup() {}

// Asks that the open group's role is the one of that key, "" for none. The change is
// shown first.
func (self *SidecarTeamGroupRolesViewController) ChooseRole(roleKey string) {}

// Whether a person who waits is among those that Give is about.
func (self *SidecarTeamGroupRolesViewController) ChoosePerson(key string, on bool) {}

// Every row that has a switch.
func (self *SidecarTeamGroupRolesViewController) ChooseAll(on bool) {}

// Shows what giving the chosen people their role does.
func (self *SidecarTeamGroupRolesViewController) OpenGive() {}

// Shows what taking the role from one who left does, by their key under Leaving.
func (self *SidecarTeamGroupRolesViewController) OpenTake(key string) {}

// Does what is shown, by its Id. It asks for the unlock of this device where the Team's
// log asks one.
func (self *SidecarTeamGroupRolesViewController) ConfirmChange(id int64) {}

func (self *SidecarTeamGroupRolesViewController) CloseChange(id int64) {}

// The snapshot now, whole.
func (self *SidecarTeamGroupRolesViewController) GetSnapshot() *SidecarTeamGroupRolesSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows whole where they changed since version.
func (self *SidecarTeamGroupRolesViewController) GetSnapshotSince(version int64) *SidecarTeamGroupRolesSnapshot {
	_, nowVersion, _ := self.since(version)
	return &SidecarTeamGroupRolesSnapshot{
		Version: nowVersion, Read: &SidecarReadState{}, List: &SidecarListWindow{},
		Groups: &SidecarTeamProviderGroupList{}, Roles: &SidecarTeamAccessChoiceList{},
		Waiting: &SidecarTeamGroupPersonList{}, Leaving: &SidecarTeamGroupPersonList{},
		ChangeReasonId: SidecarTeamNotUnread,
	}
}
