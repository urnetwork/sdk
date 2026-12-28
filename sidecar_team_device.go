//go:build !ios_extension && (!js || !sidecar_page)

package sdk

// sidecar_team_device.go -- what a Team needs of a member device, beside the server: the network that the device is of,
// the roles that the network's verified config signs, and a removal's signature. sidecar_team_core.go has it from this
// Sidecar's core or its daemon; a browser has none (sidecar_team_page_js.go).

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/connect"
)

// The refusals of an invite that this device could not honor.
const (
	// This device may let nobody in: it is not let in itself, or its member is no Owner or Admin.
	sidecarTeamCodeNotInviter = "not_inviter"
	// The invite was made, and this device could not keep what proves it, so it gives no link: the person is invited
	// again.
	sidecarTeamCodeInviteNotKept = "invite_not_kept"
)

// The member device's side of the team: the local core, the daemon, or a test's.
type sidecarTeamCore interface {
	// The network this Sidecar is a member device of, false while it knows none.
	networkId() (connect.Id, bool)
	// The newest verified config's members, false where this backend reads none.
	signedMembers() (sidecarTeamSignedMembers, bool)
	// The MemberRevoke's plan at the newest verified state.
	planMemberRevoke(ctx context.Context, memberId sidecarTeamId) (*sidecarTeamRevokePlan, error)
	// Signs the removal of memberId, for the server and for the log, and sends nothing: the person confirmed in the app's
	// UI the plan of planId, its PlanId, and with loseInboxes the loss of the keys its plan holds the removal for. Nothing
	// is signed where the removal does something else by now.
	holdMemberRemoval(ctx context.Context, memberId sidecarTeamId, planId string, loseInboxes bool) (*sidecarTeamHeldRemoval, error)
	// Signs what the server asks for before it does act, a sidecarTeamAct* value, about memberId or about clientIds, the
	// person having confirmed it in the app's UI.
	signMemberAct(ctx context.Context, act string, memberId sidecarTeamId, clientIds []sidecarTeamId) ([]byte, error)
	// Since when the network's K_sock has been overdue to change (DESIGN 9.4's socket_key_overdue), unix milliseconds;
	// 0 while it is not, or where that can't be read.
	socketKeyOverdueSinceMs(ctx context.Context) int64
	// Invites and an invited person's first device (sidecar_team_core_invites.go).
	sidecarTeamInviteCore
	// The auth keys' names and pre-approvals.
	sidecarTeamKeyCore
	// What only a member device reads and signs, nothing in a browser (sidecar_team_types.go).
	sidecarTeamSigningCore
}

// An auth key as the network's encrypted config names it.
type sidecarTeamKeyNamed struct {
	name string
	// the Delegation that lets a pre-approved key's devices in, nil for any other key
	delegationId []byte
}

// The member device's side of the team's auth keys, part of sidecarTeamCore.
type sidecarTeamKeyCore interface {
	// The auth keys the network's encrypted config names, none where it could not be read.
	authKeyNames(ctx context.Context) map[sidecarTeamId]sidecarTeamKeyNamed
	// Why nameAuthKey could not file a name, nil where it could, asked before the key it is for is made.
	// errSidecarTeamAuthKeyNames where this backend files none.
	authKeyNameRefusal(ctx context.Context) error
	// Names authKeyId in the encrypted config, or removes its name for an empty one, the person having confirmed it in
	// the app's UI. delegationId is a pre-approved key's, by which the devices it lets in show the name, nil for any other.
	nameAuthKey(ctx context.Context, authKeyId sidecarTeamId, delegationId []byte, name string) error
	// Why this device could not pre-approve a key of tagIds, nil where it could, asked before the key is made.
	// errSidecarTeamPreApproval where this backend signs none.
	preApprovalRefusal(ctx context.Context, tagIds []sidecarTeamId) error
	// Signs the Delegation of a key the server made, the person having confirmed it in the app's UI, and answers the key
	// with its client-only bundle, a secret for the person alone, and the Delegation's id.
	preApproveAuthKey(ctx context.Context, args *sidecarTeamPreApprovalArgs) (string, []byte, error)
	// The Delegations that may still admit a device by a copy of their key's bundle, at the newest verified state; none
	// where this backend reads no verified config.
	preApprovals(ctx context.Context) []*sidecarTeamDelegation
	// Ends a Delegation's admissions (§7.9's DelegationRevoke), the person having confirmed it in the app's UI. True where
	// it was signed and kept, its post going again.
	endPreApproval(ctx context.Context, delegationId []byte) (bool, error)
}

// A core that reads no verified config itself, and asks for the removals that nobody signed: the daemon's.
type sidecarTeamOwedCore interface {
	// As unsignedRemovals.
	removalsOwed(ctx context.Context, serverMemberIds []sidecarTeamId) ([]sidecarTeamId, error)
}

// The members of one verified config state.
type sidecarTeamSignedMembers interface {
	// The role the state signs for memberId, as GET /network/members names roles; false for a member it does not hold.
	role(memberId sidecarTeamId) (string, bool)
	// The members the state holds that serverMemberIds, the server's whole member list, lacks, in id order.
	unsignedRemovals(serverMemberIds []sidecarTeamId) []sidecarTeamId
}

// A MemberRevoke's plan as the app shows it before the person confirms: ids and counts, never a secret.
type sidecarTeamRevokePlan struct {
	MemberId *Id `json:"member_id"`
	// Names all that the removal does, which its confirmation carries; "" from a daemon that names none.
	PlanId string `json:"plan_id"`
	Role   string `json:"role"`
	// The member is in the AdminSet: the MemberRevoke is an authority statement, k of n.
	AdminSet bool `json:"admin_set,omitempty"`
	// The admins' signatures it needs, this device's the first; more than one goes as a proposal others cosign.
	Signatures int `json:"signatures"`
	// It removes an Owner and no Owner has signed, this device's signature counted.
	NeedsOwner bool `json:"needs_owner,omitempty"`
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

// What a removed member's devices keep, in the words a lost device's removal has (D-SDK-30).
const sidecarTeamRemovedKeepsNote = "Their devices will get nothing new from this network. They keep what they had already downloaded."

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

// The acts of signMemberAct, as ur admin's admin.members.statement names them.
const (
	sidecarTeamActSuspend       = "suspend"
	sidecarTeamActRestore       = "restore"
	sidecarTeamActRemoveClients = "remove_clients"
)

// A member's removal as this device signed it, which nobody else has seen. Dropping it leaves nothing behind.
type sidecarTeamHeldRemoval struct {
	// What the server denies the member by, once and within minutes.
	statement []byte
	// Posts and keeps the MemberRevoke, or its proposal, once the server has denied them; nil where the log has nothing to
	// sign.
	file func(ctx context.Context) (*sidecarTeamRevocation, error)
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

// What a team core answers once its Sidecar is gone.
var errSidecarTeamNoCore = errors.New("team: this Sidecar has no core, local or remote")

// What a core that cannot file an auth key's name in the network's encrypted config answers: over a ur daemon from before
// the methods that do, and a browser.
var errSidecarTeamAuthKeyNames = errors.New("team: no auth key name can be filed from here; update URnetwork on this computer, or use the app on a member device")

// What a core that signs no pre-approved key's Delegation answers: over ur daemon, whose socket would hand the key's
// bundle, which admits devices, to whatever program reaches it, and a browser.
var errSidecarTeamPreApproval = errors.New("team: no pre-approved key can be made from here; make one in the app on a member device")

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
func (self *sidecarTeamNoCore) planMemberRevoke(ctx context.Context, memberId sidecarTeamId) (*sidecarTeamRevokePlan, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) holdMemberRemoval(ctx context.Context, memberId sidecarTeamId, planId string, loseInboxes bool) (*sidecarTeamHeldRemoval, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) signMemberAct(ctx context.Context, act string, memberId sidecarTeamId, clientIds []sidecarTeamId) ([]byte, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamCore.
func (self *sidecarTeamNoCore) socketKeyOverdueSinceMs(ctx context.Context) int64 {
	return 0
}

// See sidecarTeamKeyCore.
func (self *sidecarTeamNoCore) authKeyNames(ctx context.Context) map[sidecarTeamId]sidecarTeamKeyNamed {
	return nil
}

// See sidecarTeamKeyCore.
func (self *sidecarTeamNoCore) authKeyNameRefusal(ctx context.Context) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamKeyCore.
func (self *sidecarTeamNoCore) nameAuthKey(ctx context.Context, authKeyId sidecarTeamId, delegationId []byte, name string) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamKeyCore.
func (self *sidecarTeamNoCore) preApprovalRefusal(ctx context.Context, tagIds []sidecarTeamId) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamKeyCore.
func (self *sidecarTeamNoCore) preApproveAuthKey(ctx context.Context, args *sidecarTeamPreApprovalArgs) (string, []byte, error) {
	return "", nil, errSidecarTeamNoCore
}

// See sidecarTeamKeyCore.
func (self *sidecarTeamNoCore) preApprovals(ctx context.Context) []*sidecarTeamDelegation {
	return nil
}

// See sidecarTeamKeyCore.
func (self *sidecarTeamNoCore) endPreApproval(ctx context.Context, delegationId []byte) (bool, error) {
	return false, errSidecarTeamNoCore
}
