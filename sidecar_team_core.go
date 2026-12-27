//go:build !ios_extension && !js

// What the team view controller (sidecar_team.go) reads and signs on the member device rather than at the server: the
// network this Sidecar is a member device of, the roles the network's newest verified config signs (§7.5's roles,
// AdminSet and MemberAdmit; I-4), and a removal's MemberRevoke (§7.10), which is the removal, the server's denial only
// proposing it.
//
//	local   the core: its identity's network; the member replica's ConfigClient's newest verified state, its members'
//	        rows and the removals the server's list lacks (ConfigState.UnsignedMemberRemovals); PlanMemberRevokeWithKeys, and
//	        SignMemberRevokeWith as the person confirmed it in the app's UI, with the app's presence signer for an act the
//	        log covers (D-TEAM-32); and a pre-approved auth key's Delegation the same way (PreApproveAuthKey)
//	remote  ur daemon: the paired network; no verified config, so a member's role is the server's mirror there; the
//	        plan by admin.members.plan, unconfirmed, and the MemberRevoke by the Confirm method admin.members.act sent
//	        confirmed, as ur admin members remove calls them (sidecar/cli/cmd_admin.go). Each names the network this
//	        Sidecar follows, since the daemon may host several, and a member id is one join's, so another network's plan
//	        finds no member. The auth keys' names are the daemon's to list and to file (sidecar/daemon_auth_key_names.go)
//
// A role change, and the other admins' signature of one, go the same two ways (sidecar_team_role_source.go).
//
// An invite's link, and an invited person's first device, are sidecar_team_core_invites.go's.
//
// Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

// The bound form of inbox.
func sidecarTeamRevokeInboxOf(inbox *sidecar.InboxKeys) *sidecarTeamRevokeInbox {
	return &sidecarTeamRevokeInbox{
		RepoId: newId([16]byte(inbox.RepoId)), Inbox: inbox.Kind(), Keys: inbox.Keys, Notice: inbox.Notice(), Holds: inbox.Holds(),
	}
}

// The bound ids of ids.
func sidecarTeamIdsOf(ids []sidecar.Id) []*Id {
	bound := make([]*Id, 0, len(ids))
	for _, id := range ids {
		bound = append(bound, newId([16]byte(id)))
	}
	return bound
}

// The plan's bound form.
func sidecarTeamRevokePlanOf(plan *sidecar.MemberRevokePlan) *sidecarTeamRevokePlan {
	inboxes := []*sidecarTeamRevokeInbox{}
	for _, inbox := range plan.Inboxes {
		inboxes = append(inboxes, sidecarTeamRevokeInboxOf(inbox))
	}
	return &sidecarTeamRevokePlan{
		Inboxes:       inboxes,
		MemberId:      newId([16]byte(plan.MemberId)),
		PlanId:        plan.PlanId(),
		Role:          sidecarMailRoleWord(plan.Role),
		AdminSet:      plan.AdminSet,
		Signatures:    plan.Signatures,
		NeedsOwner:    plan.NeedsOwner,
		DeviceIds:     sidecarTeamIdsOf(plan.DeviceIds),
		AgentIds:      sidecarTeamIdsOf(plan.AgentIds),
		ReposRotating: sidecarTeamIdsOf(plan.ReposRotating),
		Notice:        sidecar.MemberRemovalNotice,
	}
}

// The team core of a Sidecar's backends, read under its stateLock: the local core's, the daemon's, or none once it
// closed. Called with the Sidecar's stateLock held, so it reads the fields directly.
func sidecarTeamCoreOfWithLock(self *Sidecar) sidecarTeamCore {
	switch {
	case self.local != nil:
		return &sidecarTeamLocalCore{local: self.local, presenceSigner: self.presenceSigner, unlocker: self.approvalUnlocker}
	case self.remote != nil:
		return &sidecarTeamRemoteCore{remote: self.remote, presenceSigner: self.presenceSigner}
	}
	return &sidecarTeamNoCore{}
}

// The local core's side (the file's comment).
type sidecarTeamLocalCore struct {
	local          *sidecar.Sidecar
	presenceSigner SidecarPresenceSigner
	// how a computer's app has its person unlock it; answers nil on a phone, whose key asks
	unlocker func() sidecarApprovalUnlocker
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) networkId() (connect.Id, bool) {
	identity := self.local.Identity()
	if identity == nil || identity.NetworkId == (sidecar.Id{}) {
		return connect.Id{}, false
	}
	return connect.Id(identity.NetworkId), true
}

// See sidecarTeamCore: the member replica's newest verified state, none before the replica has verified its anchor.
func (self *sidecarTeamLocalCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	replica := self.local.MemberReplica()
	if replica == nil {
		return nil, false
	}
	config := replica.Config()
	if config == nil {
		return nil, false
	}
	state := config.State()
	if state == nil {
		return nil, false
	}
	return &sidecarTeamConfigMembers{state: state}, true
}

// Calls changed as the member replica's config takes entries, so a role that moved is heard, until the answer is called;
// nil while there is no replica to follow yet.
func (self *sidecarTeamLocalCore) listenConfig(changed func()) func() {
	replica := self.local.MemberReplica()
	if replica == nil {
		return nil
	}
	config := replica.Config()
	if config == nil {
		return nil
	}
	return config.AddEntryCallback(func(entry *sidecar.SidecarAuthorityEntry) {
		changed()
	})
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) socketKeyOverdueSinceMs(ctx context.Context) int64 {
	follower := self.local.ConfigFollower()
	if follower == nil {
		return 0
	}
	since := follower.Status().SocketKeyOverdueSince
	if since.IsZero() {
		return 0
	}
	return since.UnixMilli()
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	plan, err := self.local.PlanMemberRevokeWithKeys(ctx, memberId)
	if err != nil {
		return nil, err
	}
	return sidecarTeamRevokePlanOf(plan), nil
}

// See sidecarTeamCore: confirmed, since the bound call is the person's act in the app's UI (D-CORE-13), with the app's
// presence signer where the log covers the act, which it asks once for both statements.
func (self *sidecarTeamLocalCore) holdMemberRemoval(ctx context.Context, memberId sidecar.Id, planId string, loseInboxes bool) (*sidecarTeamHeldRemoval, error) {
	held, err := self.local.HoldMemberRemoval(ctx, &sidecar.MemberRemoveArgs{
		MemberId: memberId, PlanId: planId, Origin: sidecar.SidecarActConfirmed,
		Check: sidecarActCheckOf(self.presenceSigner, SidecarPresenceActRemoveMember, ""), LoseInboxes: loseInboxes,
	})
	if err != nil {
		return nil, err
	}
	removal := &sidecarTeamHeldRemoval{statement: held.Statement}
	if held.Files() {
		removal.file = func(ctx context.Context) (*sidecarTeamRevocation, error) {
			return self.revocation(held.File(ctx))
		}
	}
	return removal, nil
}

// The acts of signMemberAct, as the core names them, and what the app's presence signer says of each.
var sidecarTeamMemberActs = map[string]struct {
	kind       protocol.MemberActKind
	presenceId string
}{
	sidecarTeamActSuspend:       {protocol.MemberActKind_MEMBER_ACT_KIND_SUSPEND, SidecarPresenceActSuspendMember},
	sidecarTeamActRestore:       {protocol.MemberActKind_MEMBER_ACT_KIND_RESTORE, SidecarPresenceActRestoreMember},
	sidecarTeamActRemoveClients: {protocol.MemberActKind_MEMBER_ACT_KIND_REMOVE_CLIENTS, SidecarPresenceActRemoveClients},
}

// See sidecarTeamCore: confirmed, as holdMemberRemoval is.
func (self *sidecarTeamLocalCore) signMemberAct(ctx context.Context, act string, memberId sidecar.Id, clientIds []sidecar.Id) ([]byte, error) {
	signed := sidecarTeamMemberActs[act]
	subject := &sidecar.MemberActSubject{Kind: signed.kind, MemberId: memberId, ClientIds: clientIds}
	return self.local.SignMemberAct(ctx, subject, sidecar.SidecarActConfirmed, sidecarActCheckOf(self.presenceSigner, signed.presenceId, ""))
}

// What filing a MemberRevoke did. Signed and kept with its post going again is no failure.
func (self *sidecarTeamLocalCore) revocation(revocation *sidecar.MemberRevocation, err error) (*sidecarTeamRevocation, error) {
	if revocation == nil || err != nil && !errors.Is(err, sidecar.ErrSidecarActPending) {
		if err == nil {
			err = sidecar.ErrSidecarActState
		}
		return nil, err
	}
	bound := &sidecarTeamRevocation{Pending: revocation.Pending || errors.Is(err, sidecar.ErrSidecarActPending)}
	if revocation.Entry != nil {
		bound.EntryVersion = revocation.Entry.GetVersion()
	}
	if revocation.ProposalId != nil {
		bound.ProposalId = hex.EncodeToString(revocation.ProposalId)
	}
	return self.waits(bound), nil
}

// The change with what its proposal waits for, from this device's approvals, or as it is.
func (self *sidecarTeamLocalCore) waits(change *sidecarTeamRevocation) *sidecarTeamRevocation {
	if change.ProposalId == "" {
		return change
	}
	items, err := self.local.PendingApprovals()
	if err != nil {
		return change
	}
	for _, item := range items {
		if item.Kind == sidecar.SidecarApprovalProposal && item.Proposal != nil && hex.EncodeToString(item.ProposalId) == change.ProposalId {
			change.Waits, change.ExpiresMillis = item.Proposal.Text, sidecarMillisOf(item.Proposal.NotAfter)
			break
		}
	}
	return change
}

// One verified config state's members.
type sidecarTeamConfigMembers struct {
	state *sidecar.ConfigState
}

// See sidecarTeamSignedMembers.
func (self *sidecarTeamConfigMembers) role(memberId sidecar.Id) (string, bool) {
	row := self.state.Member(memberId)
	if row == nil {
		return "", false
	}
	return sidecarMailRoleWord(row.GetRole()), true
}

// See sidecarTeamSignedMembers.
func (self *sidecarTeamConfigMembers) unsignedRemovals(serverMemberIds []sidecar.Id) []sidecar.Id {
	return self.state.UnsignedMemberRemovals(serverMemberIds)
}

// The daemon's side (the file's comment).
type sidecarTeamRemoteCore struct {
	remote         sidecarBackend
	presenceSigner SidecarPresenceSigner
}

// The daemon's member methods, as ur admin members remove names them (sidecar/cli/cmd_admin.go);
// TestSidecarTeamRemoteMemberMethodsMatchUr holds them to that source.
const (
	sidecarControlMethodAdminMemberPlan = "admin.members.plan"
	sidecarControlMethodAdminMemberAct  = "admin.members.act"
	sidecarControlMethodAdminMemberOwed = "admin.members.owed"
	// what the server asks for: of a removal beside the log's own statement, and of the other acts
	sidecarControlMethodAdminMemberHold      = "admin.members.hold"
	sidecarControlMethodAdminMemberStatement = "admin.members.statement"
	// ur admin delegations revoke's (sidecar/cli/cmd_admin_delegations.go)
	sidecarControlMethodAdminDelegationRevoke = "admin.delegations.revoke"
	// the auth keys' names (sidecar/daemon_auth_key_names.go); TestSidecarTeamNamesAuthKeysOverADaemon holds them to it
	sidecarControlMethodAdminAuthKeyNames = "admin.auth_keys.names"
	sidecarControlMethodAdminAuthKeyName  = "admin.auth_keys.name"
)

// admin.members.owed's params and reply, as urMemberRemovalsOwed names them.
type sidecarControlMemberRemovalsOwed struct {
	// followedNetwork's, the params' alone
	Network   string       `json:"network,omitempty"`
	MemberIds []sidecar.Id `json:"member_ids"`
}

// admin.auth_keys.names' reply, as DaemonAuthKeyNamesReply names it.
type sidecarControlAuthKeyNamesReply struct {
	Names []*struct {
		AuthKeyId    *Id    `json:"auth_key_id"`
		Name         string `json:"name"`
		DelegationId string `json:"delegation_id"`
	} `json:"names"`
}

// admin.auth_keys.name's params, as DaemonAuthKeyNameParams names them: an empty name takes the key's name back.
type sidecarControlAuthKeyNameParams struct {
	AuthKeyId *Id    `json:"auth_key_id"`
	Name      string `json:"name,omitempty"`
	// a pre-approved key's Delegation, in hex
	DelegationId string `json:"delegation_id,omitempty"`
	// followedNetwork's
	Network string `json:"network,omitempty"`
}

// admin.delegations.revoke's params, as urDelegationRevokeParams names them, for one that parks nothing.
type sidecarControlDelegationRevokeParams struct {
	DelegationId string `json:"delegation_id"`
	// followedNetwork's
	Network string `json:"network,omitempty"`
}

// admin.members.plan's and admin.members.act's params, as urMemberRevokeParams names them; the daemon reads params
// strictly.
type sidecarControlMemberRevokeParams struct {
	MemberId *Id `json:"member_id"`
	// The act's alone: the plan that the person confirmed, empty where they were told that it couldn't be read.
	PlanId string `json:"plan_id,omitempty"`
	// The act's alone.
	LoseInboxes bool `json:"lose_inboxes,omitempty"`
	// The act's alone: what admin.members.hold answered, which the act files.
	HoldId string `json:"hold_id,omitempty"`
	// followedNetwork's
	Network string `json:"network,omitempty"`
}

// admin.members.hold's reply, as urMemberHoldReply names it.
type sidecarControlMemberHoldReply struct {
	HoldId    string `json:"hold_id"`
	Statement []byte `json:"statement"`
}

// admin.members.statement's params and reply, as urMemberStatementParams and urMemberStatementReply name them.
type sidecarControlMemberStatementParams struct {
	// followedNetwork's
	Network   string `json:"network,omitempty"`
	Act       string `json:"act"`
	MemberId  *Id    `json:"member_id,omitempty"`
	ClientIds []*Id  `json:"client_ids,omitempty"`
}

type sidecarControlMemberStatementReply struct {
	Statement []byte `json:"statement"`
}

// admin.members.plan's reply, as urMemberRevokePlanReply names it.
type sidecarControlMemberRevokePlanReply struct {
	MemberId      *Id    `json:"member_id"`
	PlanId        string `json:"plan_id"`
	Role          string `json:"role"`
	AdminSet      bool   `json:"admin_set,omitempty"`
	Signatures    int    `json:"signatures"`
	NeedsOwner    bool   `json:"needs_owner,omitempty"`
	DeviceIds     []*Id  `json:"device_ids"`
	AgentIds      []*Id  `json:"agent_ids"`
	ReposRotating []*Id  `json:"repos_rotating"`
	// The shared inboxes whose keys may go with the devices.
	Inboxes []*sidecarTeamRevokeInbox `json:"inboxes,omitempty"`
}

// See sidecarTeamCore: the names of the head this device last verified.
func (self *sidecarTeamLocalCore) authKeyNames(ctx context.Context) map[sidecar.Id]sidecarTeamKeyNamed {
	named, _ := self.local.AuthKeysNamed()
	names := map[sidecar.Id]sidecarTeamKeyNamed{}
	for authKeyId, key := range named {
		names[authKeyId] = sidecarTeamKeyNamed{name: key.Name, delegationId: key.DelegationId}
	}
	return names
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) authKeyNameRefusal(ctx context.Context) error {
	return nil
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) nameAuthKey(ctx context.Context, authKeyId sidecar.Id, delegationId []byte, name string) error {
	return self.local.SetPreApprovedAuthKeyName(ctx, authKeyId, delegationId, name, sidecar.SidecarActConfirmed)
}

// See sidecarTeamCore: at the newest state this device verified.
func (self *sidecarTeamLocalCore) preApprovalRefusal(ctx context.Context, tagIds []sidecar.Id) error {
	return self.local.PreApprovalRefusal(tagIds)
}

// See sidecarTeamCore: confirmed, as holdMemberRemoval is, and the person unlocks this computer for it or, on a phone, the
// app's presence signer asks them (sidecar_team_key_unlock.go).
func (self *sidecarTeamLocalCore) preApproveAuthKey(ctx context.Context, args *sidecar.PreApprovalArgs) (string, []byte, error) {
	if self.unlocker != nil {
		if unlocker := self.unlocker(); unlocker != nil {
			ctx = unlocker.lettingIn(ctx)
		}
	}
	authKey, err := self.local.PreApproveAuthKey(ctx, args, sidecar.SidecarActConfirmed, sidecarActCheckOf(self.presenceSigner, SidecarPresenceActAuthKey, ""))
	if err != nil {
		return "", nil, sidecarTeamKeyUnlockErr(err)
	}
	parsed, err := sidecar.ParseAuthKey(authKey, nil)
	if err != nil {
		return "", nil, err
	}
	defer parsed.Erase()
	return authKey, slices.Clone(parsed.Bundle().DelegationId), nil
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) preApprovals(ctx context.Context) []*sidecar.DelegationState {
	states, err := self.local.DelegationStates()
	if err != nil {
		return nil
	}
	return sidecarTeamLettingIn(states)
}

// See sidecarTeamCore: confirmed, as preApproveAuthKey is.
func (self *sidecarTeamLocalCore) endPreApproval(ctx context.Context, delegationId []byte) (bool, error) {
	_, err := self.local.SignDelegationRevoke(ctx, delegationId, false, 0, time.Time{}, sidecar.SidecarActConfirmed, sidecarPresenceCheckOf(self.presenceSigner))
	if errors.Is(err, sidecar.ErrSidecarActPending) {
		return true, nil
	}
	if errors.Is(err, sidecar.ErrAgentPlanNothing) {
		// already ended, as on a second try after the server failed to revoke the key's bearer
		return false, nil
	}
	return false, err
}

// admin.members.act's reply, as urMemberRevokeActReply names it.
type sidecarControlMemberRevokeActReply struct {
	EntryVersion uint64 `json:"entry_version,omitempty"`
	ProposalId   string `json:"proposal_id,omitempty"`
	Pending      bool   `json:"pending,omitempty"`
}

// See sidecarTeamCore: the paired network, none before a pairing.
func (self *sidecarTeamRemoteCore) networkId() (connect.Id, bool) {
	named, ok := self.remote.(interface{ network() string })
	if !ok {
		return connect.Id{}, false
	}
	networkId, err := connect.ParseId(strings.TrimSpace(named.network()))
	if err != nil || networkId == (connect.Id{}) {
		return connect.Id{}, false
	}
	return networkId, true
}

// Reads the network selected by the authenticated daemon connection after
// reopening, even when this SDK handle did not perform the original pairing.
func (self *sidecarTeamRemoteCore) followedNetworkId() (connect.Id, bool) {
	backend, ok := self.remote.(*sidecarRemoteBackend)
	if !ok {
		return self.networkId()
	}
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	networkId := backend.followedWithLock()
	if backend.closed || networkId == nil || networkId.id == [16]byte{} {
		return connect.Id{}, false
	}
	return connect.Id(networkId.id), true
}

// The network the team's calls name to the daemon, which may host several: the one this Sidecar follows, whose members
// its api lists. "" while none is known, for the only one the daemon hosts.
func (self *sidecarTeamRemoteCore) followedNetwork() string {
	networkId, ok := self.followedNetworkId()
	if !ok {
		return ""
	}
	return networkId.String()
}

// The params of a call that takes the network alone, nil where none is known.
func (self *sidecarTeamRemoteCore) networkParams() any {
	if network := self.followedNetwork(); network != "" {
		return &sidecarControlNetworkParams{Network: network}
	}
	return nil
}

// See sidecarTeamCore: the daemon answers no verified config's members here, but whose removal is owed (removalsOwed).
func (self *sidecarTeamRemoteCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	return nil, false
}

// See sidecarTeamOwedCore.
func (self *sidecarTeamRemoteCore) removalsOwed(ctx context.Context, serverMemberIds []sidecar.Id) ([]sidecar.Id, error) {
	reply := &sidecarControlMemberRemovalsOwed{}
	params := &sidecarControlMemberRemovalsOwed{Network: self.followedNetwork(), MemberIds: serverMemberIds}
	if err := self.remote.call(ctx, sidecarControlMethodAdminMemberOwed, params, false, reply); err != nil {
		return nil, err
	}
	// it says nothing of whom the server lists
	return slices.DeleteFunc(reply.MemberIds, func(memberId sidecar.Id) bool { return slices.Contains(serverMemberIds, memberId) }), nil
}

// See sidecarTeamCore: the daemon's status names it on the network's row.
func (self *sidecarTeamRemoteCore) socketKeyOverdueSinceMs(ctx context.Context) int64 {
	networkId, ok := self.followedNetworkId()
	if !ok {
		return 0
	}
	status := &sidecarControlStatus{}
	if err := self.remote.call(ctx, sidecarControlMethodStatus, nil, false, status); err != nil {
		return 0
	}
	for _, network := range status.Networks {
		if network.NetworkId != nil && connect.Id(network.NetworkId.id) == networkId {
			return network.SocketKeyOverdueSinceMs
		}
	}
	return 0
}

// See sidecarTeamCore.
func (self *sidecarTeamRemoteCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	reply := &sidecarControlMemberRevokePlanReply{}
	params := &sidecarControlMemberRevokeParams{MemberId: newId([16]byte(memberId)), Network: self.followedNetwork()}
	if err := self.remote.call(ctx, sidecarControlMethodAdminMemberPlan, params, false, reply); err != nil {
		return nil, sidecarTeamRemoteMemberErr(err)
	}
	plan := &sidecarTeamRevokePlan{
		Inboxes:       reply.Inboxes,
		MemberId:      reply.MemberId,
		PlanId:        reply.PlanId,
		Role:          reply.Role,
		AdminSet:      reply.AdminSet,
		Signatures:    reply.Signatures,
		NeedsOwner:    reply.NeedsOwner,
		DeviceIds:     slices.DeleteFunc(slices.Clone(reply.DeviceIds), func(id *Id) bool { return id == nil }),
		AgentIds:      slices.DeleteFunc(slices.Clone(reply.AgentIds), func(id *Id) bool { return id == nil }),
		ReposRotating: slices.DeleteFunc(slices.Clone(reply.ReposRotating), func(id *Id) bool { return id == nil }),
		Notice:        sidecar.MemberRemovalNotice,
	}
	if plan.MemberId == nil {
		plan.MemberId = newId([16]byte(memberId))
	}
	for _, ids := range []*[]*Id{&plan.DeviceIds, &plan.AgentIds, &plan.ReposRotating} {
		if *ids == nil {
			*ids = []*Id{}
		}
	}
	return plan, nil
}

// See sidecarTeamCore: the Confirm methods, sent confirmed, the person having confirmed it in the app's UI, each on a
// session of its own: the daemon's own prompt may ask them for a presence check, and the shared session answers the app's
// other calls meanwhile. The daemon keeps the MemberRevoke, and signs it anew, asking again, where it no longer has it.
func (self *sidecarTeamRemoteCore) holdMemberRemoval(ctx context.Context, memberId sidecar.Id, planId string, loseInboxes bool) (*sidecarTeamHeldRemoval, error) {
	params := &sidecarControlMemberRevokeParams{MemberId: newId([16]byte(memberId)), PlanId: planId, LoseInboxes: loseInboxes, Network: self.followedNetwork()}
	hold := &sidecarControlMemberHoldReply{}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminMemberHold, params, true, hold); err != nil {
		return nil, sidecarTeamRemoteMemberErr(err)
	}
	filed := *params
	filed.HoldId = hold.HoldId
	return &sidecarTeamHeldRemoval{statement: hold.Statement, file: func(ctx context.Context) (*sidecarTeamRevocation, error) {
		return self.fileMemberRemoval(ctx, &filed)
	}}, nil
}

// Files the MemberRevoke of params, by what the daemon holds for its HoldId.
func (self *sidecarTeamRemoteCore) fileMemberRemoval(ctx context.Context, params *sidecarControlMemberRevokeParams) (*sidecarTeamRevocation, error) {
	reply := &sidecarControlMemberRevokeActReply{}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminMemberAct, params, true, reply); err != nil {
		return nil, sidecarTeamRemoteMemberErr(err)
	}
	return self.waits(ctx, &sidecarTeamRevocation{EntryVersion: reply.EntryVersion, ProposalId: reply.ProposalId, Pending: reply.Pending}), nil
}

// See sidecarTeamCore: a Confirm method, as holdMemberRemoval's are.
func (self *sidecarTeamRemoteCore) signMemberAct(ctx context.Context, act string, memberId sidecar.Id, clientIds []sidecar.Id) ([]byte, error) {
	params := &sidecarControlMemberStatementParams{Network: self.followedNetwork(), Act: act}
	if memberId != (sidecar.Id{}) {
		params.MemberId = newId([16]byte(memberId))
	}
	for _, clientId := range clientIds {
		params.ClientIds = append(params.ClientIds, newId([16]byte(clientId)))
	}
	reply := &sidecarControlMemberStatementReply{}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminMemberStatement, params, true, reply); err != nil {
		return nil, err
	}
	return reply.Statement, nil
}

// See sidecarTeamLocalCore: the same from the daemon's approvals.
func (self *sidecarTeamRemoteCore) waits(ctx context.Context, change *sidecarTeamRevocation) *sidecarTeamRevocation {
	if change.ProposalId == "" {
		return change
	}
	reply := &sidecarControlApprovalsReply{}
	if err := self.remote.call(ctx, sidecarControlMethodApprovalsList, self.networkParams(), false, reply); err != nil {
		return change
	}
	for _, item := range reply.Items {
		if item != nil && item.Kind == SidecarApprovalKindProposal && item.ProposalId == change.ProposalId {
			change.Waits, change.ExpiresMillis = item.Text, item.NotAfterMs
			break
		}
	}
	return change
}

// The daemon's refusal carries the core's error as its words alone: ErrMemberPlanNoMember where they are that error's,
// else err.
func sidecarTeamRemoteMemberErr(err error) error {
	var refusal *sidecarControlError
	if errors.As(err, &refusal) && refusal.Message == sidecar.ErrMemberPlanNoMember.Error() {
		return sidecar.ErrMemberPlanNoMember
	}
	return err
}

// See sidecarTeamCore: the names of the head the daemon's device last verified.
func (self *sidecarTeamRemoteCore) authKeyNames(ctx context.Context) map[sidecar.Id]sidecarTeamKeyNamed {
	names, _ := self.readAuthKeyNames(ctx)
	return names
}

// See sidecarTeamCore: a daemon that lists the names files them too.
func (self *sidecarTeamRemoteCore) authKeyNameRefusal(ctx context.Context) error {
	_, err := self.readAuthKeyNames(ctx)
	return err
}

// The daemon's list of the names: errSidecarTeamAuthKeyNames from one that has none.
func (self *sidecarTeamRemoteCore) readAuthKeyNames(ctx context.Context) (map[sidecar.Id]sidecarTeamKeyNamed, error) {
	reply := &sidecarControlAuthKeyNamesReply{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminAuthKeyNames, self.networkParams(), false, reply); err != nil {
		var refusal *sidecarControlError
		if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
			return nil, errSidecarTeamAuthKeyNames
		}
		return nil, err
	}
	names := map[sidecar.Id]sidecarTeamKeyNamed{}
	for _, named := range reply.Names {
		if named != nil && named.AuthKeyId != nil {
			delegationId, _ := hex.DecodeString(named.DelegationId)
			names[sidecar.Id(named.AuthKeyId.id)] = sidecarTeamKeyNamed{name: named.Name, delegationId: delegationId}
		}
	}
	return names, nil
}

// See sidecarTeamCore: the Confirm method, sent confirmed, the person having confirmed it in the app's UI.
func (self *sidecarTeamRemoteCore) nameAuthKey(ctx context.Context, authKeyId sidecar.Id, delegationId []byte, name string) error {
	params := &sidecarControlAuthKeyNameParams{AuthKeyId: newId([16]byte(authKeyId)), Name: name, DelegationId: hex.EncodeToString(delegationId), Network: self.followedNetwork()}
	return sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodAdminAuthKeyName, params, nil)
}

// See sidecarTeamCore: the Confirm method of ur admin delegations revoke, sent confirmed, as signMemberRevoke's is.
func (self *sidecarTeamRemoteCore) endPreApproval(ctx context.Context, delegationId []byte) (bool, error) {
	params := &sidecarControlDelegationRevokeParams{DelegationId: hex.EncodeToString(delegationId), Network: self.followedNetwork()}
	return false, sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminDelegationRevoke, params, true, nil)
}

// The team view controller of this Sidecar, made at the first call and the same one at every call after, the Sidecar
// open or closed: a closed Sidecar's answers closed.
func (self *Sidecar) Team() *SidecarTeam {
	team, _ := traceWithReturn(func() *SidecarTeam {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.team == nil {
			self.team = newSidecarTeam(self.ctx, sidecarTeamCoreOfWithLock(self), sidecarTeamFollowOf(self.events), defaultSidecarTeamSettings())
			self.team.owner = self
			if self.closed {
				self.team.close()
			}
		}
		return self.team
	})
	return team
}

// See apiClientRemovalSigner.
func (self *Sidecar) signClientRemoval(ctx context.Context, clientIds []*Id) ([]byte, error) {
	return self.Team().signClientRemoval(ctx, clientIds)
}

// Reads a team again at each of events that means it changed; nil for no events.
func sidecarTeamFollowOf(events *sidecarEventDispatch) func(team *SidecarTeam) func() {
	if events == nil {
		return nil
	}
	return func(team *SidecarTeam) func() {
		return events.addListener(&sidecarTeamEventWake{team: team})
	}
}

// The Sidecar's events that mean the team changed: a member's admission or removal the config verified, a new admission
// waiting, and a connection key overdue to change. Never blocks.
type sidecarTeamEventWake struct {
	team *SidecarTeam
}

func (self *sidecarTeamEventWake) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch sidecar.SidecarEventKind(event.Kind) {
	case sidecar.SidecarEventMemberAdded, sidecar.SidecarEventMemberRemoved, sidecar.SidecarEventApprovalPending,
		sidecar.SidecarEventSocketKeyOverdue:
		self.team.Refresh()
	}
}
