//go:build !ios_extension && (!js || !sidecar_page)

package sdk

// sidecar_team_device.go -- what a Team needs of a member device, beside the server: the network that the device is of,
// the roles that the network's verified config signs, and a removal's signature. sidecar_team_core.go has it from this
// Sidecar's core or its daemon; a browser has none (sidecar_team_page_js.go).

import (
	"context"
	"errors"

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
	// Signs and posts the MemberRevoke of memberId, the person having confirmed in the app's UI the plan of planId, its
	// PlanId. Nothing is signed where the removal does something else by now.
	signMemberRevoke(ctx context.Context, memberId sidecarTeamId, planId string) (*sidecarTeamRevocation, error)
	// Invites and an invited person's first device (sidecar_team_core_invites.go).
	sidecarTeamInviteCore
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
	// The member's untagged devices it revokes.
	DeviceIds []*Id `json:"device_ids"`
	// The tagged agents the member sponsors, which stay with their tags' grants.
	AgentIds []*Id `json:"agent_ids"`
	// The repos that need a new generation before their next write.
	ReposRotating []*Id `json:"repos_rotating"`
}

// What signing a MemberRevoke did.
type sidecarTeamRevocation struct {
	// The authorization log position the MemberRevoke landed at, 0 while it pends.
	EntryVersion uint64 `json:"entry_version,omitempty"`
	// §7.9's proposal id, lowercase hex, while other admins' cosigns are owed.
	ProposalId string `json:"proposal_id,omitempty"`
	// Signed and kept, its post going again.
	Pending bool `json:"pending,omitempty"`
}

// What a team core answers once its Sidecar is gone.
var errSidecarTeamNoCore = errors.New("team: this Sidecar has no core, local or remote")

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
func (self *sidecarTeamNoCore) signMemberRevoke(ctx context.Context, memberId sidecarTeamId, planId string) (*sidecarTeamRevocation, error) {
	return nil, errSidecarTeamNoCore
}
