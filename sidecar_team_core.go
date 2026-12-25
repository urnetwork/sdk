//go:build !ios_extension && !js

// What the team view controller (sidecar_team.go) reads and signs on the member device rather than at the server: the
// network this Sidecar is a member device of, the roles the network's newest verified config signs (§7.5's roles,
// AdminSet and MemberAdmit; I-4), and a removal's MemberRevoke (§7.10), which is the removal, the server's denial only
// proposing it.
//
//	local   the core: its identity's network; the member replica's ConfigClient's newest verified state, its members'
//	        rows and the removals the server's list lacks (ConfigState.UnsignedMemberRemovals); PlanMemberRevoke, and
//	        SignMemberRevoke as the person confirmed it in the app's UI, with the app's presence signer for an act the
//	        log covers (D-TEAM-32); and a pre-approved auth key's Delegation the same way (PreApproveAuthKey)
//	remote  ur daemon: the paired network; no verified config, so a member's role is the server's mirror there; the
//	        plan by admin.members.plan, unconfirmed, and the MemberRevoke by the Confirm method admin.members.act sent
//	        confirmed, as ur admin members remove calls them (sidecar/cli/cmd_admin.go). Each names the network this
//	        Sidecar follows, since the daemon may host several, and a member id is one join's, so another network's plan
//	        finds no member. The auth keys' names are the daemon's to list and to file (sidecar/daemon_auth_key_names.go)
//
// A role change, and the other admins' signature of one, go the same two ways (sidecar_team_roles.go).
//
// Either makes the link of an invite api just made (§7.5's invite block): the core by IssueMemberInvite, the daemon by
// admin.members.invite_link, each keeping the join secret on the device that later asks about the invitee's first.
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
)

// The member device's side of the team: the local core, the daemon, or a test's.
type sidecarTeamCore interface {
	// the roles and the changes other admins sign (sidecar_team_roles.go)
	sidecarTeamRoleCore
	// the team's own roles (sidecar_team_own_roles.go)
	sidecarTeamOwnRoleCore
	// the network's policy document (sidecar_team_policy.go)
	sidecarTeamPolicyCore
	// The network this Sidecar is a member device of, false while it knows none.
	networkId() (connect.Id, bool)
	// Where this device stands with that network's log (sidecar_team_join.go).
	deviceAdmission(ctx context.Context) (*sidecarTeamAdmission, error)
	// The newest verified config's members, false where this backend reads none.
	signedMembers() (sidecarTeamSignedMembers, bool)
	// Since when the network's K_sock has been overdue to change (DESIGN 9.4's socket_key_overdue), unix milliseconds;
	// 0 while it is not, or where that can't be read.
	socketKeyOverdueSinceMs(ctx context.Context) int64
	// The MemberRevoke's plan at the newest verified state.
	planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error)
	// Signs and posts the MemberRevoke of memberId, the person having confirmed it in the app's UI, and with loseInboxes
	// the loss of the shared inboxes its plan holds the removal for.
	signMemberRevoke(ctx context.Context, memberId sidecar.Id, loseInboxes bool) (*sidecarTeamRevocation, error)
	// The auth keys the network's encrypted config names, none where it could not be read.
	authKeyNames(ctx context.Context) map[sidecar.Id]string
	// Why nameAuthKey could not file a name, nil where it could, asked before the key it is for is made.
	// errSidecarTeamAuthKeyNames where this backend files none.
	authKeyNameRefusal(ctx context.Context) error
	// Names authKeyId in the encrypted config, or removes its name for an empty one, the person having confirmed it in
	// the app's UI.
	nameAuthKey(ctx context.Context, authKeyId sidecar.Id, name string) error
	// The link of an invite api just made, by whose secret this device alone admits the invitee's first device.
	inviteLink(ctx context.Context, issue *sidecar.MemberInviteIssue, role string) (string, error)
	// Why this device could not pre-approve a key of tagIds, nil where it could, asked before the key is made.
	// errSidecarTeamPreApproval where this backend signs none.
	preApprovalRefusal(tagIds []sidecar.Id) error
	// Signs the Delegation of a key the server made, the person having confirmed it in the app's UI, and answers the key
	// with its client-only bundle, a secret for the person alone, and the Delegation's id.
	preApproveAuthKey(ctx context.Context, args *sidecar.PreApprovalArgs) (string, []byte, error)
	// The Delegations that may still admit a device by a copy of their key's bundle, at the newest verified state; none
	// where this backend reads no verified config.
	preApprovals() []*sidecar.DelegationState
	// Ends a Delegation's admissions (§7.9's DelegationRevoke), the person having confirmed it in the app's UI. True where
	// it was signed and kept, its post going again.
	endPreApproval(ctx context.Context, delegationId []byte) (bool, error)
}

// The members of one verified config state.
type sidecarTeamSignedMembers interface {
	// The role the state signs for memberId, as GET /network/members names roles; false for a member it does not hold.
	role(memberId sidecar.Id) (string, bool)
	// The members the state holds that serverMemberIds, the server's whole member list, lacks, in id order.
	unsignedRemovals(serverMemberIds []sidecar.Id) []sidecar.Id
}

// A MemberRevoke's plan as the app shows it before the person confirms: ids and counts, never a secret.
type sidecarTeamRevokePlan struct {
	MemberId *Id    `json:"member_id"`
	Role     string `json:"role"`
	// The member is in the AdminSet: the MemberRevoke is an authority statement, k of n.
	AdminSet bool `json:"admin_set,omitempty"`
	// The admins' signatures it needs, this device's the first; more than one goes as a proposal others cosign.
	Signatures int `json:"signatures"`
	// What becomes of the member's connected services, for the admin to read first (sidecar.MemberRemovalNotice).
	Notice string `json:"notice"`
	// The member's untagged devices it revokes.
	DeviceIds []*Id `json:"device_ids"`
	// The tagged agents the member sponsors, which stay with their tags' grants.
	AgentIds []*Id `json:"agent_ids"`
	// The repos that need a new generation before their next write.
	ReposRotating []*Id `json:"repos_rotating"`
	// The shared inboxes whose keys may go with the devices, none in most removals: the app shows each one's notice.
	Inboxes []*sidecarTeamRevokeInbox `json:"inboxes,omitempty"`
	// What the removal can't take back, for the app to show before the person confirms (F9, §10.8).
	KeepsNote string `json:"keeps_note"`
}

// One shared inbox or the Team's record, which a removal may lose the keys of (sidecar.InboxKeys), as the daemon's plan
// names it too.
type sidecarTeamRevokeInbox struct {
	RepoId *Id `json:"repo_id"`
	// group or admin; record, the Team's record; or moved: no inbox, a repo that would lose what the leaving devices moved
	// into it
	Inbox string `json:"inbox"`
	// waiting, nobody or others; in a sign-out unhanded too, and of a moved repo unread
	Keys string `json:"keys"`
	// What the removal does to the inbox or the moved repo and what to do first, for the person.
	Notice string `json:"notice"`
	// RemoveMember or ChangeRole is held for it, unless the person goes on all the same (lose_inboxes).
	Holds bool `json:"holds,omitempty"`
}

// The bound form of inbox.
func sidecarTeamRevokeInboxOf(inbox *sidecar.InboxKeys) *sidecarTeamRevokeInbox {
	return &sidecarTeamRevokeInbox{
		RepoId: newId([16]byte(inbox.RepoId)), Inbox: inbox.Kind(), Keys: inbox.Keys, Notice: inbox.Notice(), Holds: inbox.Holds(),
	}
}

// What holds the removal, in words for the person; empty when nothing does.
func (self *sidecarTeamRevokePlan) heldBy() string {
	return sidecarTeamInboxesHeldBy(self.Inboxes)
}

// What holds an act that would lose inboxes' keys, in words for the person; empty when nothing does.
func sidecarTeamInboxesHeldBy(inboxes []*sidecarTeamRevokeInbox) string {
	notices := []string{}
	for _, inbox := range inboxes {
		if inbox != nil && inbox.Holds {
			notices = append(notices, inbox.Notice)
		}
	}
	return strings.Join(notices, "; ")
}

// What signing a MemberRevoke did.
type sidecarTeamRevocation struct {
	// The authorization log position the MemberRevoke landed at, 0 while it pends.
	EntryVersion uint64 `json:"entry_version,omitempty"`
	// §7.9's proposal id, lowercase hex, while other admins' cosigns are owed.
	ProposalId string `json:"proposal_id,omitempty"`
	// With proposal_id: that the change has not taken effect, whose signatures it waits for and until when, in words, and
	// when it lapses. Empty where they could not be read now; GetPending lists them (kind proposal).
	Waits         string `json:"waits,omitempty"`
	ExpiresMillis int64  `json:"expires_millis,omitempty"`
	// Signed and kept, its post going again.
	Pending bool `json:"pending,omitempty"`
}

// What a removed member's devices keep, in the words a lost device's removal has (D-SDK-30).
const sidecarTeamRemovedKeepsNote = "Their devices will get nothing new from this network. They keep what they had already downloaded."

// What a team core answers once its Sidecar is gone.
var errSidecarTeamNoCore = errors.New("team: this Sidecar has no core, local or remote")

// What a core that cannot file an auth key's name in the network's encrypted config answers: over a ur daemon from before
// the methods that do.
var errSidecarTeamAuthKeyNames = errors.New("team: this ur daemon files no auth key names; update URnetwork on this computer")

// What a core that signs no pre-approved key's Delegation answers: over ur daemon, whose socket would hand the key's
// bundle, which admits devices, to whatever program reaches it.
var errSidecarTeamPreApproval = errors.New("team: this connection to ur daemon makes no pre-approved keys; make one in the app on a member device")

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
		Role:          sidecarMailRoleWord(plan.Role),
		AdminSet:      plan.AdminSet,
		Signatures:    plan.Signatures,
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
		return &sidecarTeamLocalCore{local: self.local, presenceSigner: self.presenceSigner}
	case self.remote != nil:
		return &sidecarTeamRemoteCore{remote: self.remote}
	}
	return &sidecarTeamNoCore{}
}

// The local core's side (the file's comment).
type sidecarTeamLocalCore struct {
	local          *sidecar.Sidecar
	presenceSigner SidecarPresenceSigner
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
	plan, err := self.local.PlanMemberRemoval(ctx, memberId)
	if err != nil {
		return nil, err
	}
	return sidecarTeamRevokePlanOf(plan), nil
}

// See sidecarTeamCore: confirmed, since the bound call is the person's act in the app's UI (D-CORE-13), with the app's
// presence signer where the log covers the act. Signed and kept with its post going again is no failure.
func (self *sidecarTeamLocalCore) signMemberRevoke(ctx context.Context, memberId sidecar.Id, loseInboxes bool) (*sidecarTeamRevocation, error) {
	revocation, err := self.local.RemoveMember(ctx, &sidecar.MemberRemoveArgs{
		MemberId: memberId, Origin: sidecar.SidecarActConfirmed, Check: sidecarPresenceCheckOf(self.presenceSigner), LoseInboxes: loseInboxes,
	})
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
	remote sidecarBackend
}

// The daemon's member methods, as ur admin members remove names them (sidecar/cli/cmd_admin.go);
// TestSidecarTeamRemoteMemberMethodsMatchUr holds them to that source.
const (
	sidecarControlMethodAdminMemberPlan       = "admin.members.plan"
	sidecarControlMethodAdminMemberAct        = "admin.members.act"
	sidecarControlMethodAdminMemberInviteLink = "admin.members.invite_link"
	// ur admin delegations revoke's (sidecar/cli/cmd_admin_delegations.go)
	sidecarControlMethodAdminDelegationRevoke = "admin.delegations.revoke"
	// the auth keys' names (sidecar/daemon_auth_key_names.go); TestSidecarTeamNamesAuthKeysOverADaemon holds them to it
	sidecarControlMethodAdminAuthKeyNames = "admin.auth_keys.names"
	sidecarControlMethodAdminAuthKeyName  = "admin.auth_keys.name"
)

// admin.auth_keys.names' reply, as DaemonAuthKeyNamesReply names it.
type sidecarControlAuthKeyNamesReply struct {
	Names []*struct {
		AuthKeyId *Id    `json:"auth_key_id"`
		Name      string `json:"name"`
	} `json:"names"`
}

// admin.auth_keys.name's params, as DaemonAuthKeyNameParams names them: an empty name takes the key's name back.
type sidecarControlAuthKeyNameParams struct {
	AuthKeyId *Id    `json:"auth_key_id"`
	Name      string `json:"name,omitempty"`
	// followedNetwork's
	Network string `json:"network,omitempty"`
}

// admin.members.invite_link's params and reply, as urMemberInviteLinkParams and urMemberInviteLinkReply name them. Both
// hold a credential.
type sidecarControlMemberInviteLinkParams struct {
	InviteBearer string `json:"invite_bearer"`
	Role         string `json:"role"`
	ExpireMillis int64  `json:"expire_ms"`
	// followedNetwork's
	Network string `json:"network,omitempty"`
}

type sidecarControlMemberInviteLinkReply struct {
	Link string `json:"link"`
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
	// The act's alone.
	LoseInboxes bool `json:"lose_inboxes,omitempty"`
	// followedNetwork's
	Network string `json:"network,omitempty"`
}

// admin.members.plan's reply, as urMemberRevokePlanReply names it.
type sidecarControlMemberRevokePlanReply struct {
	MemberId      *Id    `json:"member_id"`
	Role          string `json:"role"`
	AdminSet      bool   `json:"admin_set,omitempty"`
	Signatures    int    `json:"signatures"`
	DeviceIds     []*Id  `json:"device_ids"`
	AgentIds      []*Id  `json:"agent_ids"`
	ReposRotating []*Id  `json:"repos_rotating"`
	// The shared inboxes whose keys may go with the devices.
	Inboxes []*sidecarTeamRevokeInbox `json:"inboxes,omitempty"`
}

// See sidecarTeamCore: the names of the head this device last verified.
func (self *sidecarTeamLocalCore) authKeyNames(ctx context.Context) map[sidecar.Id]string {
	names, _ := self.local.AuthKeyNames()
	return names
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) authKeyNameRefusal(ctx context.Context) error {
	return nil
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) nameAuthKey(ctx context.Context, authKeyId sidecar.Id, name string) error {
	return self.local.SetAuthKeyName(ctx, authKeyId, name, sidecar.SidecarActConfirmed)
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) inviteLink(ctx context.Context, issue *sidecar.MemberInviteIssue, role string) (string, error) {
	return self.local.IssueMemberInvite(issue)
}

// See sidecarTeamCore: at the newest state this device verified.
func (self *sidecarTeamLocalCore) preApprovalRefusal(tagIds []sidecar.Id) error {
	return self.local.PreApprovalRefusal(tagIds)
}

// See sidecarTeamCore: confirmed, as signMemberRevoke is, with the app's presence signer where the log covers the act.
func (self *sidecarTeamLocalCore) preApproveAuthKey(ctx context.Context, args *sidecar.PreApprovalArgs) (string, []byte, error) {
	authKey, err := self.local.PreApproveAuthKey(ctx, args, sidecar.SidecarActConfirmed, sidecarPresenceCheckOf(self.presenceSigner))
	if err != nil {
		return "", nil, err
	}
	parsed, err := sidecar.ParseAuthKey(authKey, nil)
	if err != nil {
		return "", nil, err
	}
	defer parsed.Erase()
	return authKey, slices.Clone(parsed.Bundle().DelegationId), nil
}

// See sidecarTeamCore.
func (self *sidecarTeamLocalCore) preApprovals() []*sidecar.DelegationState {
	states, err := self.local.DelegationStates()
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(states, func(state *sidecar.DelegationState) bool {
		return len(state.ForwardSidecarId) != 0 || state.EndedAt != 0 || state.AdmissionsLeft == 0
	})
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

// See sidecarTeamCore: the daemon answers no verified config's members here.
func (self *sidecarTeamRemoteCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	return nil, false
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
		Role:          reply.Role,
		AdminSet:      reply.AdminSet,
		Signatures:    reply.Signatures,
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

// See sidecarTeamCore: the Confirm method, sent confirmed, the person having confirmed it in the app's UI, on a session of
// its own: the daemon's own prompt may ask them for a presence check, and the shared session answers the app's other calls
// meanwhile.
func (self *sidecarTeamRemoteCore) signMemberRevoke(ctx context.Context, memberId sidecar.Id, loseInboxes bool) (*sidecarTeamRevocation, error) {
	reply := &sidecarControlMemberRevokeActReply{}
	params := &sidecarControlMemberRevokeParams{MemberId: newId([16]byte(memberId)), LoseInboxes: loseInboxes, Network: self.followedNetwork()}
	if err := sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminMemberAct, params, true, reply); err != nil {
		return nil, sidecarTeamRemoteMemberErr(err)
	}
	return self.waits(ctx, &sidecarTeamRevocation{EntryVersion: reply.EntryVersion, ProposalId: reply.ProposalId, Pending: reply.Pending}), nil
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
func (self *sidecarTeamRemoteCore) authKeyNames(ctx context.Context) map[sidecar.Id]string {
	names, _ := self.readAuthKeyNames(ctx)
	return names
}

// See sidecarTeamCore: a daemon that lists the names files them too.
func (self *sidecarTeamRemoteCore) authKeyNameRefusal(ctx context.Context) error {
	_, err := self.readAuthKeyNames(ctx)
	return err
}

// The daemon's list of the names: errSidecarTeamAuthKeyNames from one that has none.
func (self *sidecarTeamRemoteCore) readAuthKeyNames(ctx context.Context) (map[sidecar.Id]string, error) {
	reply := &sidecarControlAuthKeyNamesReply{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminAuthKeyNames, self.networkParams(), false, reply); err != nil {
		var refusal *sidecarControlError
		if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
			return nil, errSidecarTeamAuthKeyNames
		}
		return nil, err
	}
	names := map[sidecar.Id]string{}
	for _, named := range reply.Names {
		if named != nil && named.AuthKeyId != nil {
			names[sidecar.Id(named.AuthKeyId.id)] = named.Name
		}
	}
	return names, nil
}

// See sidecarTeamCore: the Confirm method, sent confirmed, the person having confirmed it in the app's UI.
func (self *sidecarTeamRemoteCore) nameAuthKey(ctx context.Context, authKeyId sidecar.Id, name string) error {
	params := &sidecarControlAuthKeyNameParams{AuthKeyId: newId([16]byte(authKeyId)), Name: name, Network: self.followedNetwork()}
	return sidecarConfigSaveApart(ctx, self.remote, sidecarControlMethodAdminAuthKeyName, params, nil)
}

// See sidecarTeamCore: the daemon's device is the one the invitee's first device then asks.
func (self *sidecarTeamRemoteCore) inviteLink(ctx context.Context, issue *sidecar.MemberInviteIssue, role string) (string, error) {
	params := &sidecarControlMemberInviteLinkParams{InviteBearer: issue.Bearer, Role: role, ExpireMillis: issue.ExpireTime.UnixMilli(), Network: self.followedNetwork()}
	reply := &sidecarControlMemberInviteLinkReply{}
	if err := self.remote.call(ctx, sidecarControlMethodAdminMemberInviteLink, params, false, reply); err != nil {
		return "", err
	}
	return reply.Link, nil
}

// See sidecarTeamCore.
func (self *sidecarTeamRemoteCore) preApprovalRefusal(tagIds []sidecar.Id) error {
	return errSidecarTeamPreApproval
}

// See sidecarTeamCore.
func (self *sidecarTeamRemoteCore) preApproveAuthKey(ctx context.Context, args *sidecar.PreApprovalArgs) (string, []byte, error) {
	return "", nil, errSidecarTeamPreApproval
}

// See sidecarTeamCore: ur daemon answers no verified config here.
func (self *sidecarTeamRemoteCore) preApprovals() []*sidecar.DelegationState {
	return nil
}

// See sidecarTeamCore: the Confirm method of ur admin delegations revoke, sent confirmed, as signMemberRevoke's is.
func (self *sidecarTeamRemoteCore) endPreApproval(ctx context.Context, delegationId []byte) (bool, error) {
	params := &sidecarControlDelegationRevokeParams{DelegationId: hex.EncodeToString(delegationId), Network: self.followedNetwork()}
	return false, sidecarCallApart(ctx, self.remote, sidecarControlMethodAdminDelegationRevoke, params, true, nil)
}

// A closed Sidecar's side: it knows no network and signs nothing.
type sidecarTeamNoCore struct{}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) networkId() (connect.Id, bool) {
	return connect.Id{}, false
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) signedMembers() (sidecarTeamSignedMembers, bool) {
	return nil, false
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) socketKeyOverdueSinceMs(ctx context.Context) int64 {
	return 0
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) planMemberRevoke(ctx context.Context, memberId sidecar.Id) (*sidecarTeamRevokePlan, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) signMemberRevoke(ctx context.Context, memberId sidecar.Id, loseInboxes bool) (*sidecarTeamRevocation, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) authKeyNames(ctx context.Context) map[sidecar.Id]string {
	return nil
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) authKeyNameRefusal(ctx context.Context) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) nameAuthKey(ctx context.Context, authKeyId sidecar.Id, name string) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) inviteLink(ctx context.Context, issue *sidecar.MemberInviteIssue, role string) (string, error) {
	return "", errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) preApprovalRefusal(tagIds []sidecar.Id) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) preApproveAuthKey(ctx context.Context, args *sidecar.PreApprovalArgs) (string, []byte, error) {
	return "", nil, errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) preApprovals() []*sidecar.DelegationState {
	return nil
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) endPreApproval(ctx context.Context, delegationId []byte) (bool, error) {
	return false, errSidecarTeamNoCore
}
