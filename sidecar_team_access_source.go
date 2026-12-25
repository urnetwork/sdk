//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_access_source.go -- where the pages about roles and access rules
// read (sidecar_team_access.go): the core of this device, which answers from the
// config it verified, in place or through `ur daemon` (sidecar's team_access.go,
// team_access_check.go and daemon_team_access.go). No server is asked.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	// the switch for people's own Bot sessions: its change, and the save of the plan
	// that digest names, as the person confirmed it
	planOwnSessions(ctx context.Context, on bool) (*sidecarControlTeamSessionsPlanReply, error)
	saveOwnSessions(ctx context.Context, on bool, digest string) error
}

func (self *sidecarTeamLocalCore) teamAccess(ctx context.Context) (*sidecar.TeamAccess, error) {
	return self.local.TeamAccess()
}

func (self *sidecarTeamLocalCore) checkTeamAccess(ctx context.Context, question *sidecar.TeamAccessQuestion) (*sidecar.TeamAccessAnswer, error) {
	return self.local.CheckTeamAccess(question)
}

func (self *sidecarTeamLocalCore) planOwnSessions(ctx context.Context, on bool) (*sidecarControlTeamSessionsPlanReply, error) {
	change, err := self.local.PlanAclAttach(ctx, on)
	if err != nil {
		return nil, err
	}
	plan := &sidecarControlTeamSessionsPlanReply{Added: change.Added, Removed: change.Removed}
	if change.Save != nil {
		plan.Digest, plan.PreviewOnly, plan.LeftOut = hex.EncodeToString(change.Save.Digest[:]), change.Save.PreviewOnly, change.Save.LeftOut
	}
	return plan, nil
}

func (self *sidecarTeamLocalCore) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	planned, err := hex.DecodeString(digest)
	if err != nil || len(planned) != sha256.Size {
		return sidecar.ErrAclSaveUnconfirmed
	}
	_, err = self.local.SaveAclAttach(ctx, on, [sha256.Size]byte(planned), sidecar.SidecarActConfirmed)
	return err
}

// The daemon's methods; TestSidecarTeamRemoteAccessMethodsMatchUr holds them and
// their params to its source.
const (
	sidecarControlMethodTeamAccess       = "team.access"
	sidecarControlMethodTeamAccessCheck  = "team.access.check"
	sidecarControlMethodTeamSessionsPlan = "team.access.sessions.plan"
	sidecarControlMethodTeamSessionsSave = "team.access.sessions.save"
)

type sidecarControlTeamSessionsPlanParams struct {
	Network string `json:"network,omitempty"`
	On      bool   `json:"on"`
}

// The daemon's reply (sidecar.DaemonTeamSessionsPlanReply, which a phone's core has not), and what the local core plans.
type sidecarControlTeamSessionsPlanReply struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	// What the save names, hex; empty where the switch already stands so.
	Digest      string                         `json:"digest,omitempty"`
	PreviewOnly bool                           `json:"preview_only,omitempty"`
	LeftOut     []*sidecar.ConfigLeftOutRecord `json:"left_out,omitempty"`
}

type sidecarControlTeamSessionsSaveParams struct {
	Network string `json:"network,omitempty"`
	On      bool   `json:"on"`
	Digest  string `json:"digest"`
}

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

func (self *sidecarTeamRemoteCore) planOwnSessions(ctx context.Context, on bool) (*sidecarControlTeamSessionsPlanReply, error) {
	plan := &sidecarControlTeamSessionsPlanReply{}
	params := &sidecarControlTeamSessionsPlanParams{Network: self.network(), On: on}
	if err := self.remote.call(ctx, sidecarControlMethodTeamSessionsPlan, params, false, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// The Confirm method, sent confirmed.
func (self *sidecarTeamRemoteCore) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	params := &sidecarControlTeamSessionsSaveParams{Network: self.network(), On: on, Digest: digest}
	return self.remote.call(ctx, sidecarControlMethodTeamSessionsSave, params, true, &struct{}{})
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
	names, _ := self.names()
	for id, email := range names {
		access.emails[connect.Id(id).String()] = email
	}
	self.nameSigned(ctx, access)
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

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) planOwnSessions(ctx context.Context, on bool) (*sidecarTeamRulesPlan, error) {
	core, err := self.accessCore()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	read, err := core.planOwnSessions(ctx, on)
	if err != nil {
		return nil, sidecarTeamRulesError(err)
	}
	plan := &sidecarTeamRulesPlan{added: read.Added, removed: read.Removed, digest: read.Digest, previewOnly: read.PreviewOnly}
	for _, record := range read.LeftOut {
		if record != nil {
			plan.leftOut = append(plan.leftOut, sidecarTeamLeftOut{
				record: record.Record, memberId: sidecarTeamAccessIdOf(record.MemberId), deviceId: sidecarTeamAccessIdOf(&record.SignerId),
			})
		}
	}
	return plan, nil
}

// See sidecarTeamRulesWriter.
func (self *sidecarTeamCoreSource) saveOwnSessions(ctx context.Context, on bool, digest string) error {
	core, err := self.accessCore()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamRulesTimeout)
	defer cancel()
	return sidecarTeamRulesError(core.saveOwnSessions(ctx, on, digest))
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

// Whether err is target, or a daemon's refusal that says so.
func sidecarTeamAccessIs(err error, target error) bool {
	var refusal *sidecarControlError
	return errors.Is(err, target) || errors.As(err, &refusal) && strings.Contains(refusal.Message, target.Error())
}

// What a refused change of the rules says.
func sidecarTeamRulesError(err error) error {
	is := func(target error) bool { return sidecarTeamAccessIs(err, target) }
	switch {
	case err == nil:
		return nil
	case is(sidecar.ErrAclPolicyRole):
		return &sidecarTeamError{code: SidecarTeamErrorRole}
	case is(sidecar.ErrConfigWriterNotWriter):
		return &sidecarTeamError{code: SidecarTeamRulesErrorDevice}
	case is(sidecar.ErrAclSaveUnconfirmed), is(sidecar.ErrAclSaveStale), is(sidecar.ErrConfigHeadConflict), is(sidecar.ErrConfigHeadMismatch):
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	case is(sidecar.ErrAclAttachEnclavesOff):
		return &sidecarTeamError{code: SidecarTeamOwnSessionsEnclavesOff}
	case is(sidecar.ErrAclAttachNoDocument):
		return &sidecarTeamError{code: SidecarTeamRulesNoPolicy}
	}
	return sidecarTeamAccessError(err)
}

// What a failure of the core's says.
func sidecarTeamAccessError(err error) error {
	var refusal *sidecarControlError
	remote := errors.As(err, &refusal)
	is := func(target error) bool { return sidecarTeamAccessIs(err, target) }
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
		signaturesNeeded: int64(read.SignaturesNeeded), adminCount: int64(read.Admins), oneOwner: read.OneOwner, ownSessions: read.OwnSessions,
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
			completes: proposal.Completes, needsOwner: proposal.NeedsOwner, superseded: proposal.Superseded, locking: proposal.Locking, digest: proposal.Digest,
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
