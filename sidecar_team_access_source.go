//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_access_source.go -- where the pages about roles and access rules
// read (sidecar_team_access.go): the core of this device, which answers from the
// config it verified, in place or through `ur daemon` (sidecar's team_access.go,
// team_access_check.go and daemon_team_access.go). No server is asked.

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The member device's side. Apart from sidecarTeamCore, since a build for a page
// holds no policy to read.
type sidecarTeamAccessCore interface {
	teamAccess(ctx context.Context) (*sidecar.TeamAccess, error)
	checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error)
}

func (self *sidecarTeamLocalCore) teamAccess(ctx context.Context) (*sidecar.TeamAccess, error) {
	return self.local.TeamAccess()
}

func (self *sidecarTeamLocalCore) checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error) {
	return self.local.CheckTeamAccess(question)
}

// The daemon's methods; TestSidecarTeamRemoteAccessMethodsMatchUr holds them and
// their params to its source.
const (
	sidecarControlMethodTeamAccess      = "team.access"
	sidecarControlMethodTeamAccessCheck = "team.access.check"
)

type sidecarControlTeamAccessCheckParams struct {
	Network  string                      `json:"network,omitempty"`
	Question *sidecar.TeamAccessQuestion `json:"question"`
}

func (self *sidecarTeamRemoteCore) teamAccess(ctx context.Context) (*sidecar.TeamAccess, error) {
	access := &sidecar.TeamAccess{}
	if err := self.remote.call(ctx, sidecarControlMethodTeamAccess, &sidecarControlMembersParams{Network: self.network()}, false, access); err != nil {
		return nil, err
	}
	return access, nil
}

func (self *sidecarTeamRemoteCore) checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error) {
	answer := &sidecar.TeamAccessAnswer{}
	params := &sidecarControlTeamAccessCheckParams{Network: self.network(), Question: question}
	if err := self.remote.call(ctx, sidecarControlMethodTeamAccessCheck, params, false, answer); err != nil {
		return nil, err
	}
	return answer, nil
}

// The core that reads the policy, for the sign-in that this view is of.
func (self *sidecarTeamCoreSource) accessCore() (sidecarTeamAccessCore, error) {
	if err := self.bound(); err != nil {
		return nil, err
	}
	core, ok := self.team.core.(sidecarTeamAccessCore)
	if !ok {
		return nil, &sidecarTeamError{code: SidecarViewNotBuilt}
	}
	return core, nil
}

// See sidecarTeamAccessSource.
func (self *sidecarTeamCoreSource) access(ctx context.Context) (*sidecarTeamAccess, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	read, err := core.teamAccess(ctx)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	access := sidecarTeamAccessOf(read)
	for id, email := range self.names() {
		access.emails[connect.Id(id).String()] = email
	}
	return access, nil
}

// See sidecarTeamAccessSource.
func (self *sidecarTeamCoreSource) check(ctx context.Context, question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	hostId, err := connect.ParseId(question.hostId)
	if err != nil {
		return nil, err
	}
	asked := &sidecar.TeamAccessQuestion{Role: question.role, Host: sidecar.Id(hostId), Protocol: question.protocol, Port: int(question.port)}
	if question.deviceId != "" {
		deviceId, err := connect.ParseId(question.deviceId)
		if err != nil {
			return nil, err
		}
		sidecarId := sidecar.Id(deviceId)
		asked.SidecarId = &sidecarId
	}
	read, err := core.checkTeamAccess(ctx, asked)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	answer := &sidecarTeamAccessAnswer{answer: read.Answer, reason: read.Reason, host: read.Host, granted: read.GrantId != "", timeMillis: read.TimeMs}
	if read.Rule != nil {
		answer.ruleId = sidecarTeamAccessIdOf(&read.Rule.RuleId)
	}
	switch answer.answer {
	case SidecarTeamAccessAllowed, SidecarTeamAccessDenied:
	default:
		// a word of a newer daemon's is no answer
		answer.answer = SidecarTeamAccessUnknown
	}
	return answer, nil
}

// See sidecarTeamAddSource.
func (self *sidecarTeamCoreSource) keyRoles(ctx context.Context) ([]*sidecarTeamKeyRole, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	read, err := core.teamAccess(ctx)
	if err != nil {
		return nil, sidecarTeamAccessError(err)
	}
	roles := []*sidecarTeamKeyRole{}
	for _, role := range read.Roles {
		if role != nil && role.Kind == sidecar.TeamAccessRoleTag && sidecarTeamTagIdValid(role.TagId) {
			roles = append(roles, &sidecarTeamKeyRole{key: role.Key, name: role.Name, tagId: role.TagId, owned: role.MayApply})
		}
	}
	return roles, nil
}

// The tag of a key as the server takes it, none for the person's own devices. The
// policy is read again as the key is made: the tag under the name that the person
// chose has to be the same one still.
func (self *sidecarTeamCoreSource) keyTagIds(ctx context.Context, chosen *sidecarTeamKeyRole) ([]string, error) {
	if chosen == nil {
		return nil, nil
	}
	roles, err := self.keyRoles(ctx)
	if err != nil {
		return nil, err
	}
	for _, role := range roles {
		if *role == *chosen {
			return []string{role.tagId}, nil
		}
	}
	return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
}

// What a failure of the core's says.
func sidecarTeamAccessError(err error) error {
	var refusal *sidecarControlError
	remote := errors.As(err, &refusal)
	is := func(target error) bool {
		return errors.Is(err, target) || remote && strings.Contains(refusal.Message, target.Error())
	}
	switch {
	case remote && refusal.Code == sidecarControlCodeMethodNotFound:
		// a daemon from before these pages
		return &sidecarTeamError{code: SidecarViewNotBuilt}
	case is(sidecar.ErrTeamAccessNotHeld), is(sidecar.ErrSidecarNoIdentity), is(sidecar.ErrSidecarStoreAbsent):
		return &sidecarTeamError{code: SidecarTeamAccessNotHeld}
	case is(sidecar.ErrTeamAccessUpgrade):
		return &sidecarTeamError{code: SidecarTeamAccessUpgrade}
	case is(sidecar.ErrTeamAccessForked):
		return &sidecarTeamError{code: SidecarTeamAccessForked}
	}
	return err
}

// "" for none.
func sidecarTeamAccessIdOf(id *sidecar.Id) string {
	if id == nil {
		return ""
	}
	return connect.Id(*id).String()
}

// The core's answer in the pages' own values. A value that a daemon left out is
// skipped, never made up.
func sidecarTeamAccessOf(read *sidecar.TeamAccess) *sidecarTeamAccess {
	access := &sidecarTeamAccess{
		stateNumber: read.N, timeMillis: read.TimeMs, hasDocument: read.HasDocument, emails: map[string]string{},
		signaturesNeeded: int64(read.SignaturesNeeded), adminCount: int64(read.Admins),
	}
	ruleIds := map[string]bool{}
	// a role's rules by their places in the answer
	places := make([]int, len(read.Rules))
	for i, rule := range read.Rules {
		places[i] = -1
		if rule == nil {
			continue
		}
		places[i] = len(access.rules)
		id := sidecarTeamAccessIdOf(&rule.RuleId)
		for ruleIds[id] {
			// one rule that is written twice is two rows
			id += "+"
		}
		ruleIds[id] = true
		access.rules = append(access.rules, &sidecarTeamAccessRule{
			id: id, kind: rule.Kind, number: int64(rule.Index) + 1, name: rule.DocumentId, note: rule.Note, from: rule.Src, to: rule.Dst,
			allow: rule.Allow, ports: rule.Ports, via: rule.Via, expiresMillis: rule.ExpiresMs, expired: rule.Expired,
			approvers: rule.Approver, approverCount: int64(rule.Approvers), maxMillis: rule.MaxExpiryMs,
		})
	}
	for _, role := range read.Roles {
		if role == nil {
			continue
		}
		made := &sidecarTeamAccessRole{key: role.Key, kind: role.Kind, name: role.Name, directory: role.Directory, owners: role.Owners}
		for _, person := range role.People {
			if person != nil {
				made.people = append(made.people, &sidecarTeamAccessPerson{
					memberId: sidecarTeamAccessIdOf(person.MemberId), email: person.Email, inTeam: person.Member, inForce: person.InForce,
				})
			}
		}
		for _, id := range role.DeviceIds {
			made.deviceIds = append(made.deviceIds, sidecarTeamAccessIdOf(&id))
		}
		for _, i := range role.Reach {
			if 0 <= i && i < len(places) && 0 <= places[i] {
				made.reach = append(made.reach, places[i])
			}
		}
		access.roles = append(access.roles, made)
	}
	for _, device := range read.Devices {
		if device != nil {
			access.devices = append(access.devices, &sidecarTeamAccessDevice{
				id: sidecarTeamAccessIdOf(&device.SidecarId), memberId: sidecarTeamAccessIdOf(device.MemberId), sponsorId: sidecarTeamAccessIdOf(device.SponsorId),
				name: device.Name, tags: device.Tags, ephemeral: device.Ephemeral, address: device.Address, state: device.State,
			})
		}
	}
	if addresses := read.Addresses; addresses != nil {
		access.addresses = &SidecarTeamAddresses{
			Block: addresses.Block, Services: addresses.Services, DeviceLimit: int64(addresses.HostCount), TakenCount: int64(addresses.Taken),
		}
	}
	for _, proposal := range read.Proposals {
		if proposal == nil {
			continue
		}
		made := &sidecarTeamAccessProposal{
			id: proposal.ProposalId, change: proposal.Change, shown: proposal.Shown, notAfterMillis: proposal.NotAfterMs, window: proposal.Window,
			counted: int64(proposal.Counted), needed: int64(proposal.Needed), signed: proposal.Signed, maySign: proposal.MaySign,
			memberId: sidecarTeamAccessIdOf(proposal.MemberId), deviceId: sidecarTeamAccessIdOf(proposal.SidecarId), role: proposal.Role,
			tags: proposal.Tags, compromised: proposal.Compromised, neededBefore: int64(proposal.NeededBefore), neededAfter: int64(proposal.NeededAfter),
		}
		for _, signer := range proposal.Signers {
			if signer != nil {
				made.signers = append(made.signers, &sidecarTeamAccessSigner{
					memberId: sidecarTeamAccessIdOf(signer.MemberId), deviceId: sidecarTeamAccessIdOf(signer.SidecarId), recovery: signer.Recovery,
				})
			}
		}
		for _, change := range proposal.Roles {
			if change != nil {
				made.roles = append(made.roles, &sidecarTeamAccessRoleChange{memberId: sidecarTeamAccessIdOf(&change.MemberId), before: change.Before, after: change.After})
			}
		}
		access.proposals = append(access.proposals, made)
	}
	return access
}
