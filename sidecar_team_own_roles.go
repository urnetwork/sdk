//go:build !ios_extension && !js

// The team view controller's own roles (DESIGN-UI.md's TM5 and TM6; §7.5, §8.5, §17.4; owner decisions 909, 911): what a
// team defines beside the seven built-in roles that ChangeRole gives, each with an IPv4 range of the network's block, its
// people, its devices and what they reach. A role is a signature on this Sidecar's member device, in the core or in ur
// daemon: one config head holds its record and the team's rules, and the server learns nothing of it.
//
//	OwnRoles()            the roles in their order, as the newest verified log holds them: each with its range and how
//	                      much of it is in use, its people, with management_due for one whose own signed change to the
//	                      role's built-in rights is still to come, what it reaches and the devices whose first role it is,
//	                      with their addresses; and address_moves, whether a device's address moves with its first role:
//	                      {"state": "on"}, "ready" where the next change of a role turns that on, for good, or "waiting"
//	                      with the "devices" to update first, a device keeping its address until then
//	PlanOwnRole(json)     a change, as sidecar.TeamRoleRequest says it: {"name", "new": true, "add_people": [emails],
//	                      "add_reach": [{"to": ["tag:build"], "ports": ["tcp:22"]}], "range", "group",
//	                      "management_role"} makes one, the same fields and remove_people and remove_reach change one,
//	                      and "remove": true takes one away: the role as it was and as it will be, what the save of the
//	                      team's rules under it does (rules), and the digest SaveOwnRole takes back. A range is a prefix
//	                      of the block or a size alone, /24 to /20, and a role made without one takes a free /24. The
//	                      plan's address_moves reads "ready" where this change turns address moves on, which the person
//	                      confirms with it, and is left out where addresses do not move and it takes the last role away.
//	                      Refused in words for the person for each rule it breaks
//	SaveOwnRole(json)     the same change with the plan's digest, the person having confirmed what the plan showed.
//	                      Refused, to be planned again, once the team's rules, roles or addresses changed since
//
// The people of the team's rules are named to the signing device by their members, whom this reads from the server's
// member list (Owners and Admins read it); that device holds each to the verified log. The server says which member an
// email is, so an app shows the plan's rules.resolutions, each new or changed one with its member, before the person
// confirms: a signature under an email alone would let the server choose who is in the role. A plan without them, as a
// signing device whose ur is an older one answers, is refused.

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods. TestSidecarTeamRemoteOwnRoleMethodsMatchUr holds them to ur's.
const (
	sidecarControlMethodAdminRolesList = "admin.roles.list"
	sidecarControlMethodAdminRolesPlan = "admin.roles.plan"
	sidecarControlMethodAdminRolesSave = "admin.roles.save"
)

// A plan that leaves out what its save signs, as ur admin roles refuses one too.
var errSidecarTeamOwnRolePlan = errors.New("the device that signs does not show the whole change: update ur there and try again")

// The member device's side of a team's own roles.
type sidecarTeamOwnRoleCore interface {
	ownRoles(ctx context.Context) (*sidecar.TeamRolesAnswer, error)
	// What a change does, or in need_members the emails it has to be told the members of.
	planOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRolePlanAnswer, error)
	// Signs and saves the change, the person having confirmed its plan in the app's UI.
	saveOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRoleSaveAnswer, error)
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamLocalCore) ownRoles(ctx context.Context) (*sidecar.TeamRolesAnswer, error) {
	views, err := self.local.TeamRoles(ctx)
	if err != nil {
		return nil, err
	}
	moves, err := self.local.TeamAddressMoves()
	if err != nil {
		return nil, err
	}
	answer := sidecar.TeamRolesAnswerOf(views)
	answer.AddressMoves = moves.Answer()
	return answer, nil
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamLocalCore) planOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRolePlanAnswer, error) {
	change, err := request.Change()
	if err != nil {
		return nil, err
	}
	return sidecar.TeamRolePlanAnswerOf(self.local.PlanTeamRole(ctx, change, &sidecar.AclWriterSubjects{Members: request.Members}))
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamLocalCore) saveOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRoleSaveAnswer, error) {
	change, err := request.Change()
	if err != nil {
		return nil, err
	}
	digest, err := request.PlanDigest()
	if err != nil {
		return nil, err
	}
	pin, err := self.local.SaveTeamRole(ctx, change, digest, sidecar.SidecarActConfirmed, &sidecar.AclWriterSubjects{Members: request.Members})
	if err != nil {
		return nil, err
	}
	return &sidecar.TeamRoleSaveAnswer{EntryVersion: pin.GetVersion()}, nil
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamRemoteCore) ownRoles(ctx context.Context) (*sidecar.TeamRolesAnswer, error) {
	reply := &sidecar.TeamRolesAnswer{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminRolesList, self.networkParams(), false, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// request as the daemon takes it: of the network this Sidecar follows, whatever the app's JSON named.
func (self *sidecarTeamRemoteCore) ownRoleRequestOf(request *sidecar.TeamRoleRequest) *sidecar.TeamRoleRequest {
	named := *request
	if network := self.followedNetwork(); network != "" {
		named.Network = network
	}
	return &named
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamRemoteCore) planOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRolePlanAnswer, error) {
	reply := &sidecar.TeamRolePlanAnswer{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminRolesPlan, self.ownRoleRequestOf(request), false, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTeamOwnRoleCore: a Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) saveOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRoleSaveAnswer, error) {
	reply := &sidecar.TeamRoleSaveAnswer{}
	if err := sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodAdminRolesSave, self.ownRoleRequestOf(request), reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamNoCore) ownRoles(ctx context.Context) (*sidecar.TeamRolesAnswer, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamNoCore) planOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRolePlanAnswer, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamOwnRoleCore.
func (self *sidecarTeamNoCore) saveOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRoleSaveAnswer, error) {
	return nil, errSidecarTeamNoCore
}

// OwnRoles' answer.
type sidecarTeamOwnRolesAnswer struct {
	sidecarTeamRefusal
	Roles []*sidecar.TeamRoleAnswer `json:"roles"`
	// Whether a device's address moves with its first role.
	AddressMoves *sidecar.TeamAddressMovesAnswer `json:"address_moves,omitempty"`
}

// The team's own roles (the file's comment). Reads only the verified log: nothing is sent.
func (self *SidecarTeam) OwnRoles() (string, error) {
	return traceWithReturnError(func() (string, error) {
		ctx, cancel := self.callCtx()
		defer cancel()
		answer := &sidecarTeamOwnRolesAnswer{Roles: []*sidecar.TeamRoleAnswer{}}
		roles, err := self.core.ownRoles(ctx)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		// a read changes nothing, so it tells no listener
		answer.Roles, answer.AddressMoves, answer.Ok = append(answer.Roles, roles.Roles...), roles.AddressMoves, true
		return sidecarTeamJson(answer)
	})
}

// PlanOwnRole's answer.
type sidecarTeamOwnRolePlanAnswer struct {
	sidecarTeamRefusal
	Plan *sidecar.TeamRolePlanAnswer `json:"plan,omitempty"`
}

// The members of emails, from the server's member list, read on once it holds them all: a later page may hold a second
// member of one of the emails, and neither is then this device's to choose. A person with no membership yet is a refusal
// that names them, and so is one on none of the pages read of a list that goes on, who may well be a member.
func (self *SidecarTeam) ownRoleMembers(ctx context.Context, emails []string) (map[string]sidecar.Id, *sidecarTeamRefusal) {
	members := map[string]sidecar.Id{}
	missing := func() []string {
		return slices.DeleteFunc(slices.Clone(emails), func(email string) bool {
			_, found := members[email]
			return found
		})
	}
	after := ""
	for range self.settings.OwnRoleMemberPageCount {
		page := &sidecarTeamMembersPage{}
		if _, refusal := self.callMemberRoute(ctx, nil, func(ctx context.Context, api *Api, session *apiTeamMemberSession) ([]byte, error) {
			return api.teamMembersFor(ctx, after, session)
		}, page); refusal != nil {
			return nil, refusal
		}
		for _, member := range page.Members {
			if member == nil || member.MemberId == nil {
				continue
			}
			after = member.MemberId.String()
			if member.Email == nil || member.Pending {
				continue
			}
			email, memberId := strings.ToLower(*member.Email), sidecar.Id(member.MemberId.id)
			if !slices.Contains(emails, email) {
				continue
			}
			if other, found := members[email]; found && other != memberId {
				// taking either would sign for a person nobody chose
				return nil, sidecarTeamRequestRefusal("the team's member list holds more than one member as " + email + ", so which of them is meant is not known")
			}
			members[email] = memberId
		}
		if !page.More || len(page.Members) == 0 {
			if len(missing()) == 0 {
				return members, nil
			}
			return nil, sidecarTeamRequestRefusal("the team has no member " + strings.Join(missing(), ", ") + ": invite them first")
		}
	}
	if len(missing()) == 0 {
		return members, nil
	}
	return nil, sidecarTeamRequestRefusal(fmt.Sprintf("the first %d pages of the team's member list, the most a role's change reads, do not hold %s",
		self.settings.OwnRoleMemberPageCount, strings.Join(missing(), ", ")))
}

// The change's plan, its people's members looked up where the signing device asks for them.
func (self *SidecarTeam) planOwnRole(ctx context.Context, request *sidecar.TeamRoleRequest) (*sidecar.TeamRolePlanAnswer, *sidecarTeamRefusal) {
	plan, err := self.core.planOwnRole(ctx, request)
	if err == nil && 0 < len(plan.NeedMembers) {
		members, refusal := self.ownRoleMembers(ctx, plan.NeedMembers)
		if refusal != nil {
			return nil, refusal
		}
		request.Members = members
		if plan, err = self.core.planOwnRole(ctx, request); err == nil && 0 < len(plan.NeedMembers) {
			err = errors.New("the signing device still asks for the members it was given")
		}
	}
	if err == nil && (plan.Digest == "" || plan.Rules == nil) {
		// a daemon of an older release counts the rules alone: the person would sign the members the server names for the
		// emails without seeing them
		err = errSidecarTeamOwnRolePlan
	}
	if err != nil {
		return nil, self.coreRefusal(err)
	}
	return plan, nil
}

// What a change to the team's own roles does (the file's comment). Nothing is signed.
func (self *SidecarTeam) PlanOwnRole(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecar.TeamRoleRequest{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamOwnRolePlanAnswer{}
		if _, err := request.Change(); err != nil {
			return self.answer(answer, sidecarTeamRequestRefusal(err.Error()))
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		plan, refusal := self.planOwnRole(ctx, request)
		if refusal != nil {
			return self.answer(answer, refusal)
		}
		// a plan changes nothing, so it tells no listener
		answer.Plan, answer.Ok = plan, true
		return sidecarTeamJson(answer)
	})
}

// SaveOwnRole's answer.
type sidecarTeamOwnRoleSaveAnswer struct {
	sidecarTeamRefusal
	Saved *sidecar.TeamRoleSaveAnswer `json:"saved,omitempty"`
}

// Signs and saves a change, the person having confirmed its plan (the file's comment).
func (self *SidecarTeam) SaveOwnRole(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecar.TeamRoleRequest{}
		if err := sidecarTeamDecode(requestJson, request); err != nil {
			return "", err
		}
		answer := &sidecarTeamOwnRoleSaveAnswer{}
		if _, err := request.Change(); err != nil {
			return self.answer(answer, sidecarTeamRequestRefusal(err.Error()))
		}
		if _, err := request.PlanDigest(); err != nil {
			return self.answer(answer, sidecarTeamRequestRefusal(err.Error()))
		}
		ctx, cancel := self.callCtx()
		defer cancel()
		// planned again for the members its people are, which the app does not carry from the plan
		if request.Members == nil {
			if _, refusal := self.planOwnRole(ctx, request); refusal != nil {
				return self.answer(answer, refusal)
			}
		}
		saved, err := self.core.saveOwnRole(ctx, request)
		if err != nil {
			return self.answer(answer, self.coreRefusal(err))
		}
		answer.Saved = saved
		return self.answer(answer, nil)
	})
}
