//go:build !ios_extension && !js

// What the team view controller does with an invite on the member device (sidecar's identity_member_invite.go; DESIGN
// §7.5): the link's fragment, whose join secret this device draws and keeps, the joins the server lists, which this
// device alone can check, and an invited person's own join.
//
//	local   the core
//	remote  ur daemon's members methods (sidecar/daemon_member_invites.go), on the pairing's network
//
// A link is a secret until its person used it: it goes in, and no answer, error or log holds it.

package sdk

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The member device's side of invites, part of sidecarTeamCore.
type sidecarTeamInviteCore interface {
	// What a link says of this device. An error where it could let nobody in, so nobody is invited from it.
	inviter(ctx context.Context) (*sidecar.SidecarInviter, error)
	// Keeps the invite of link for email with role, until expireAt. The link is shown only once it is kept.
	keepInvite(ctx context.Context, link string, email string, role string, expireAt time.Time) error
	// Erases what this device kept of an invite, which the server ended. One it doesn't have is no error.
	forgetInvite(ctx context.Context, inviteId sidecar.Id) error
	// Checks every join the server lists now. What waits for this device moves as Approvals tells it.
	takeJoins(ctx context.Context, joins []*sidecar.SidecarMemberJoin) error
	// Asks to be let in as memberId, with the link the person was sent.
	askToJoin(ctx context.Context, link string, memberId sidecar.Id) error
	// Whether the network let this device in, whether it asked and waits, and its own safety number, which the inviting
	// person compares.
	joinState(ctx context.Context) (*sidecar.SidecarJoinState, error)
	// Takes a device that waits off the network's list, the person having confirmed it in the app's UI. A
	// *sidecar.SidecarRefuseError where it was not refused.
	refuseWaiting(ctx context.Context, sidecarId sidecar.Id) error
}

// The backend is older than invites are.
var errSidecarTeamNoInvites = errors.New("team: this device's sidecar is too old to let invited people in")

// The MemberRole a role's name is, unspecified for none (sidecarMailRoleWord's inverse).
func sidecarTeamRoleOfWord(word string) bridge.MemberRole {
	for number := range bridge.MemberRole_name {
		if role := bridge.MemberRole(number); role != bridge.MemberRole_MEMBER_ROLE_UNSPECIFIED && sidecarMailRoleWord(role) == word {
			return role
		}
	}
	return bridge.MemberRole_MEMBER_ROLE_UNSPECIFIED
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamLocalCore) inviter(ctx context.Context) (*sidecar.SidecarInviter, error) {
	return self.local.Inviter()
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamLocalCore) keepInvite(ctx context.Context, link string, email string, role string, expireAt time.Time) error {
	return self.local.KeepMemberInvite(link, email, sidecarTeamRoleOfWord(role), expireAt)
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamLocalCore) forgetInvite(ctx context.Context, inviteId sidecar.Id) error {
	return self.local.ForgetMemberInvite(inviteId)
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamLocalCore) takeJoins(ctx context.Context, joins []*sidecar.SidecarMemberJoin) error {
	_, err := self.local.TakeMemberJoins(ctx, joins)
	return err
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamLocalCore) askToJoin(ctx context.Context, link string, memberId sidecar.Id) error {
	invite, err := sidecar.ParseMemberInvite(link, nil)
	if err != nil {
		return err
	}
	return self.local.AskToJoin(ctx, invite, memberId, false)
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamLocalCore) joinState(ctx context.Context) (*sidecar.SidecarJoinState, error) {
	return self.local.JoinState(ctx)
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamLocalCore) refuseWaiting(ctx context.Context, sidecarId sidecar.Id) error {
	return self.local.RefuseWaitingDevice(ctx, sidecarId, sidecar.SidecarActConfirmed)
}

// The daemon's members methods; TestSidecarTeamRemoteInviteMethodsMatchUr holds them and their params to its source.
const (
	sidecarControlMethodMembersInviter      = "members.invite.inviter"
	sidecarControlMethodMembersInviteKeep   = "members.invite.keep"
	sidecarControlMethodMembersInviteForget = "members.invite.forget"
	sidecarControlMethodMembersJoinsTake    = "members.joins.take"
	sidecarControlMethodMembersJoinAsk      = "members.join.ask"
	sidecarControlMethodMembersJoinState    = "members.join.state"
	sidecarControlMethodDevicesRefuse       = "devices.refuse"
)

type sidecarControlMembersParams struct {
	Network string `json:"network,omitempty"`
}

type sidecarControlMembersInviterReply struct {
	GenesisSha256     []byte     `json:"genesis_sha256"`
	PinVersion        uint64     `json:"pin_version"`
	PinChain          []byte     `json:"pin_chain"`
	SidecarId         sidecar.Id `json:"sidecar_id"`
	IdentityPublicKey []byte     `json:"identity_public_key"`
}

// Holds a link, so it prints none of itself.
type sidecarControlMembersInviteKeepParams struct {
	Network    string `json:"network,omitempty"`
	Link       string `json:"link"`
	Email      string `json:"email"`
	Role       int32  `json:"role"`
	ExpireAtMs int64  `json:"expire_at_ms"`
}

func (self *sidecarControlMembersInviteKeepParams) String() string {
	return "sidecarControlMembersInviteKeepParams{}"
}

func (self *sidecarControlMembersInviteKeepParams) GoString() string {
	return self.String()
}

type sidecarControlMembersInviteForgetParams struct {
	Network  string     `json:"network,omitempty"`
	InviteId sidecar.Id `json:"invite_id"`
}

type sidecarControlMemberJoin struct {
	SidecarId sidecar.Id `json:"sidecar_id"`
	MemberId  sidecar.Id `json:"member_id"`
	InviteId  sidecar.Id `json:"invite_id"`
	Mac       []byte     `json:"mac"`
}

type sidecarControlMembersJoinsTakeParams struct {
	Network string                      `json:"network,omitempty"`
	Joins   []*sidecarControlMemberJoin `json:"joins"`
}

// Holds a link, so it prints none of itself.
type sidecarControlMembersJoinAskParams struct {
	Network  string     `json:"network,omitempty"`
	Link     string     `json:"link"`
	MemberId sidecar.Id `json:"member_id"`
}

func (self *sidecarControlMembersJoinAskParams) String() string {
	return "sidecarControlMembersJoinAskParams{}"
}

func (self *sidecarControlMembersJoinAskParams) GoString() string {
	return self.String()
}

type sidecarControlMembersJoinStateReply struct {
	LetIn        bool   `json:"let_in"`
	Waits        bool   `json:"waits"`
	SafetyNumber string `json:"safety_number,omitempty"`
	KeyRefused   bool   `json:"key_refused,omitempty"`
}

// The pairing's network, as a members method's network argument.
func (self *sidecarTeamRemoteCore) network() string {
	if named, ok := self.remote.(interface{ network() string }); ok {
		return named.network()
	}
	return ""
}

// Calls a members method: errSidecarTeamNoInvites of a daemon that has none.
func (self *sidecarTeamRemoteCore) callMembers(ctx context.Context, method string, params any, confirmed bool, reply any) error {
	err := self.remote.call(ctx, method, params, confirmed, reply)
	var refusal *sidecarControlError
	if errors.As(err, &refusal) && refusal.Code == sidecarControlCodeMethodNotFound {
		return errSidecarTeamNoInvites
	}
	return err
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamRemoteCore) inviter(ctx context.Context) (*sidecar.SidecarInviter, error) {
	reply := &sidecarControlMembersInviterReply{}
	if err := self.callMembers(ctx, sidecarControlMethodMembersInviter, &sidecarControlMembersParams{Network: self.network()}, false, reply); err != nil {
		return nil, err
	}
	return &sidecar.SidecarInviter{
		GenesisSha256: reply.GenesisSha256, Pin: &bridge.AuthPin{Version: reply.PinVersion, Chain: reply.PinChain},
		SidecarId: reply.SidecarId, IdentityPublicKey: reply.IdentityPublicKey,
	}, nil
}

// See sidecarTeamInviteCore: confirmed, the person having asked for the invite in the app's UI.
func (self *sidecarTeamRemoteCore) keepInvite(ctx context.Context, link string, email string, role string, expireAt time.Time) error {
	return self.callMembers(ctx, sidecarControlMethodMembersInviteKeep, &sidecarControlMembersInviteKeepParams{
		Network: self.network(), Link: link, Email: email, Role: int32(sidecarTeamRoleOfWord(role)), ExpireAtMs: expireAt.UnixMilli(),
	}, true, nil)
}

// See sidecarTeamInviteCore: confirmed, the person having taken the invite back in the app's UI.
func (self *sidecarTeamRemoteCore) forgetInvite(ctx context.Context, inviteId sidecar.Id) error {
	return self.callMembers(ctx, sidecarControlMethodMembersInviteForget, &sidecarControlMembersInviteForgetParams{Network: self.network(), InviteId: inviteId}, true, nil)
}

// See sidecarTeamInviteCore: a read of the app's own, so it goes unconfirmed.
func (self *sidecarTeamRemoteCore) takeJoins(ctx context.Context, joins []*sidecar.SidecarMemberJoin) error {
	params := &sidecarControlMembersJoinsTakeParams{Network: self.network(), Joins: []*sidecarControlMemberJoin{}}
	for _, join := range joins {
		params.Joins = append(params.Joins, &sidecarControlMemberJoin{SidecarId: join.SidecarId, MemberId: join.MemberId, InviteId: join.InviteId, Mac: join.Mac})
	}
	return self.callMembers(ctx, sidecarControlMethodMembersJoinsTake, params, false, nil)
}

// See sidecarTeamInviteCore: confirmed, the person having asked in the app's UI.
func (self *sidecarTeamRemoteCore) askToJoin(ctx context.Context, link string, memberId sidecar.Id) error {
	return self.callMembers(ctx, sidecarControlMethodMembersJoinAsk, &sidecarControlMembersJoinAskParams{Network: self.network(), Link: link, MemberId: memberId}, true, nil)
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamRemoteCore) joinState(ctx context.Context) (*sidecar.SidecarJoinState, error) {
	reply := &sidecarControlMembersJoinStateReply{}
	if err := self.callMembers(ctx, sidecarControlMethodMembersJoinState, &sidecarControlMembersParams{Network: self.network()}, false, reply); err != nil {
		return nil, err
	}
	return &sidecar.SidecarJoinState{LetIn: reply.LetIn, Waits: reply.Waits, SafetyNumber: reply.SafetyNumber, KeyRefused: reply.KeyRefused}, nil
}

// devices.refuse's params, and its reply: no Refusal is a device that was refused.
type sidecarControlDevicesRefuseParams struct {
	Network   string     `json:"network,omitempty"`
	SidecarId sidecar.Id `json:"sidecar_id"`
}

type sidecarControlDevicesRefuseReply struct {
	Refusal *sidecarControlDeviceRefusal `json:"refusal,omitempty"`
}

// See sidecarTeamInviteCore: confirmed, the person having refused the device in the app's UI.
func (self *sidecarTeamRemoteCore) refuseWaiting(ctx context.Context, sidecarId sidecar.Id) error {
	reply := &sidecarControlDevicesRefuseReply{}
	if err := self.callMembers(ctx, sidecarControlMethodDevicesRefuse, &sidecarControlDevicesRefuseParams{Network: self.network(), SidecarId: sidecarId}, true, reply); err != nil {
		return err
	}
	if reply.Refusal != nil {
		return &sidecar.SidecarRefuseError{Code: reply.Refusal.Code}
	}
	return nil
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) inviter(ctx context.Context) (*sidecar.SidecarInviter, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) keepInvite(ctx context.Context, link string, email string, role string, expireAt time.Time) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) forgetInvite(ctx context.Context, inviteId sidecar.Id) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) takeJoins(ctx context.Context, joins []*sidecar.SidecarMemberJoin) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) askToJoin(ctx context.Context, link string, memberId sidecar.Id) error {
	return errSidecarTeamNoCore
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) joinState(ctx context.Context) (*sidecar.SidecarJoinState, error) {
	return nil, errSidecarTeamNoCore
}

// See sidecarTeamInviteCore.
func (self *sidecarTeamNoCore) refuseWaiting(ctx context.Context, sidecarId sidecar.Id) error {
	return errSidecarTeamNoCore
}
