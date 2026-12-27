//go:build !ios_extension && (!js || sidecar_page)

// The address, group and people calls of the book (§15.8, §15.7; UI-HANDOFF.md section 5.4's B2, B9, B15 to B17;
// sdk-mail-wiring), each a thin mapping onto the core's MailClient, which owns every rule:
//
//	ids       an id address made (MailClient.CreateAlias, `ur id create`) or removed (DeleteAlias, `ur id rm`), each
//	          an I-8 outward action, approval_pending:<id> while the gate holds it; removing a group's address is
//	          Delete group, whose repo and mail stay with its members
//	groups    a group made with its address and repo (CreateGroup, confirmed: the person's act in the app's UI), a
//	          member added (AddGroupMember: the record and the reader grant, the only way in, §16.11) or removed
//	          (RemoveGroupMember: the record, then the RepoRevoke of the grant), and every group with its members and
//	          whether this device manages it (Groups); only a device that may change a group's record adds or removes
//	          anyone, which the core refuses otherwise
//	people    the network's members at the verified state, each with its role, whether it is this device's member,
//	          and the addresses delivering to its mailbox (MailClient.People). Names are not the core's: the server's
//	          member rows hold them, which sdk-team-surface's calls read
//
// The remote backend calls ur id's methods (cli's cmd_id.go) and mail.people (daemon_mail.go): id.create unconfirmed,
// since the daemon's gate holds it for I-8; id.rm, id.group_create, id.group_add and id.group_rm, Confirm methods, sent
// confirmed; id.groups and mail.people, plain reads. A group write can name the repo it acts on. The
// create reply names the new repo so its initial member writes can use that same scope. Addresses go only between the
// app and its core or daemon, and nothing here logs one (I-13). Safe for concurrent use.

package sdk

import (
	"context"
	"errors"
	"strings"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A group repo ID is optional in Book writes and older daemon create replies. Any supplied ID must be nonzero.
type sidecarMailGroupRepoId sidecar.Id

// Uses the daemon's ID format and detects duplicate fields before they can replace the selected repo.
func (self *sidecarMailGroupRepoId) UnmarshalJSON(value []byte) error {
	if *self != (sidecarMailGroupRepoId{}) {
		return errors.New("the group repo is named twice")
	}
	var repoId sidecar.Id
	if err := repoId.UnmarshalJSON(value); err != nil || repoId == (sidecar.Id{}) {
		return errors.New("a valid group repo id is required")
	}
	*self = sidecarMailGroupRepoId(repoId)
	return nil
}

// ur id's group methods and mail.people, as cli's cmd_id.go and daemon_mail.go name them (id.ls is sidecar_mail.go's).
const (
	sidecarControlMethodIdCreate      = "id.create"
	sidecarControlMethodIdRemove      = "id.rm"
	sidecarControlMethodIdGroupCreate = "id.group_create"
	sidecarControlMethodIdGroupAdd    = "id.group_add"
	sidecarControlMethodIdGroupRemove = "id.group_rm"
	sidecarControlMethodIdGroups      = "id.groups"
	sidecarControlMethodMailPeople    = "mail.people"
)

// One group as a backend lists it.
type sidecarMailGroup struct {
	address   string
	localPart string
	repoId    *Id
	memberIds []*Id
	known     bool
	manages   bool
}

// One member of the network as a backend lists it.
type sidecarMailPerson struct {
	memberId *Id
	// owner, admin, network_admin, it_admin, billing_admin, auditor or member
	role      string
	me        bool
	addresses []string
}

// A role's word, as cli's mail.people writes it.
func sidecarMailRoleWord(role bridge.MemberRole) string {
	switch role {
	case bridge.MemberRole_MEMBER_ROLE_OWNER:
		return "owner"
	case bridge.MemberRole_MEMBER_ROLE_ADMIN:
		return "admin"
	case bridge.MemberRole_MEMBER_ROLE_NETWORK_ADMIN:
		return "network_admin"
	case bridge.MemberRole_MEMBER_ROLE_IT_ADMIN:
		return "it_admin"
	case bridge.MemberRole_MEMBER_ROLE_BILLING_ADMIN:
		return "billing_admin"
	case bridge.MemberRole_MEMBER_ROLE_AUDITOR:
		return "auditor"
	case bridge.MemberRole_MEMBER_ROLE_MEMBER:
		return "member"
	}
	return "unknown"
}

// See sidecarMailBackend: MailClient.CreateAlias, into this member's mailbox.
func (self *sidecarMailCoreBackend) createAlias(ctx context.Context, localPart string) (*SidecarAlias, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	lookup, err := self.client.CreateAlias(sidecarMailPersonActs(ctx), &sidecar.MailAliasCreateArgs{LocalPart: localPart})
	if err != nil {
		return nil, err
	}
	return &SidecarAlias{Address: lookup.Address, Kind: sidecarMailAliasKind(lookup.Kind), Known: lookup.Known}, nil
}

// See sidecarMailBackend: MailClient.DeleteAlias or DeleteGroupAddress.
func (self *sidecarMailCoreBackend) deleteAddress(ctx context.Context, localPart string, expectedRepoId sidecar.Id) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	if expectedRepoId != (sidecar.Id{}) {
		return self.client.DeleteGroupAddress(sidecarMailPersonActs(ctx), localPart, expectedRepoId, sidecar.MailConfigActionArgs{})
	}
	return self.client.DeleteAlias(sidecarMailPersonActs(ctx), localPart, sidecar.MailConfigActionArgs{})
}

// See sidecarMailBackend: MailClient.CreateGroup, confirmed, the call being the person's act in the app's UI.
func (self *sidecarMailCoreBackend) createGroup(ctx context.Context, localPart string, displayName string, private bool) (sidecar.Id, error) {
	if self.client == nil {
		return sidecar.Id{}, sidecar.ErrMailUnbound
	}
	if displayName == "" {
		displayName = localPart
	}
	repo, err := self.client.CreateGroup(sidecarMailPersonActs(ctx), &sidecar.MailCreateGroupArgs{LocalPart: localPart, DisplayName: displayName, Private: private, Confirmed: true})
	if err != nil || repo == nil {
		return sidecar.Id{}, err
	}
	return repo.RepoId(), nil
}

// See sidecarMailBackend: MailClient.AddGroupMember or AddGroupMemberForRepo.
func (self *sidecarMailCoreBackend) addGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	if expectedRepoId != (sidecar.Id{}) {
		return self.client.AddGroupMemberForRepo(ctx, group, expectedRepoId, memberId)
	}
	return self.client.AddGroupMember(ctx, group, memberId)
}

// See sidecarMailBackend: MailClient.RemoveGroupMember or RemoveGroupMemberForRepo.
func (self *sidecarMailCoreBackend) removeGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	if self.client == nil {
		return sidecar.ErrMailUnbound
	}
	if expectedRepoId != (sidecar.Id{}) {
		return self.client.RemoveGroupMemberForRepo(ctx, group, expectedRepoId, memberId)
	}
	return self.client.RemoveGroupMember(ctx, group, memberId)
}

// See sidecarMailBackend: MailClient.Groups.
func (self *sidecarMailCoreBackend) groups(ctx context.Context) ([]*sidecarMailGroup, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	held, err := self.client.Groups(ctx)
	if err != nil {
		return nil, err
	}
	groups := []*sidecarMailGroup{}
	for _, group := range held {
		bound := &sidecarMailGroup{
			address: group.Address, localPart: group.LocalPart, repoId: newId([16]byte(group.RepoId)), memberIds: []*Id{},
			known: group.Known, manages: group.Manages,
		}
		for _, memberId := range group.MemberIds {
			bound.memberIds = append(bound.memberIds, newId([16]byte(memberId)))
		}
		groups = append(groups, bound)
	}
	return groups, nil
}

// See sidecarMailBackend: MailClient.People.
func (self *sidecarMailCoreBackend) people(ctx context.Context) ([]*sidecarMailPerson, error) {
	if self.client == nil {
		return nil, sidecar.ErrMailUnbound
	}
	held, err := self.client.People(ctx)
	if err != nil {
		return nil, err
	}
	people := []*sidecarMailPerson{}
	for _, person := range held {
		people = append(people, &sidecarMailPerson{
			memberId: newId([16]byte(person.MemberId)), role: sidecarMailRoleWord(person.Role), me: person.Me,
			addresses: append([]string{}, person.Addresses...),
		})
	}
	return people, nil
}

// ur id's params and replies beyond id.ls's, as cli's cmd_id.go names them; the daemon reads params strictly.
type sidecarControlIdNameParams struct {
	Network     string `json:"network,omitempty"`
	Name        string `json:"name,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	Private     bool   `json:"private,omitempty"`
	Agent       bool   `json:"agent,omitempty"`
	MemberId    *Id    `json:"member_id,omitempty"`
}

type sidecarControlIdGroupWriteParams struct {
	sidecarControlIdNameParams
	ExpectedRepoId sidecar.Id `json:"expected_repo_id,omitzero"`
}

type sidecarControlIdReply struct {
	Address    *sidecarControlIdAddress `json:"address,omitempty"`
	RepoId     sidecarMailGroupRepoId   `json:"repo_id,omitzero"`
	ApprovalId *Id                      `json:"approval_id,omitempty"`
}

type sidecarControlIdGroup struct {
	Address   string `json:"address"`
	RepoId    *Id    `json:"repo_id"`
	MemberIds []*Id  `json:"member_ids"`
	Known     bool   `json:"known"`
	Manages   bool   `json:"manages"`
}

type sidecarControlIdGroupsReply struct {
	Groups []*sidecarControlIdGroup `json:"groups"`
}

type sidecarControlMailPerson struct {
	MemberId  *Id      `json:"member_id"`
	Role      string   `json:"role"`
	Me        bool     `json:"me,omitempty"`
	Addresses []string `json:"addresses"`
}

type sidecarControlMailPeopleReply struct {
	People []*sidecarControlMailPerson `json:"people"`
}

// A reply's approval as the gate's hold, else nil.
func (self *sidecarControlIdReply) pending() error {
	if self.ApprovalId != nil {
		return &sidecar.ApprovalPendingError{ApprovalId: sidecar.Id(self.ApprovalId.id)}
	}
	return nil
}

// One ur id write on the pairing's network, confirmed or not, and its reply's hold. The daemon's request may wait, a
// confirmed one's, which files statements, at its own presence prompt and any at a key's log, so it has a session of its
// own (sidecarCallApart).
func (self *sidecarMailRemoteBackend) idCall(ctx context.Context, method string, params any, confirmed bool, call string) (*sidecarControlIdReply, error) {
	reply := &sidecarControlIdReply{}
	if err := sidecarCallApart(ctx, self.remote, method, params, confirmed, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, call)
	}
	return reply, reply.pending()
}

// See sidecarMailBackend: id.create, unconfirmed: the daemon's gate holds it for I-8.
func (self *sidecarMailRemoteBackend) createAlias(ctx context.Context, localPart string) (*SidecarAlias, error) {
	params := &sidecarControlIdNameParams{Network: self.network(), Name: localPart}
	reply, err := self.idCall(ctx, sidecarControlMethodIdCreate, params, false, "make addresses through its daemon")
	if err != nil {
		return nil, err
	}
	if reply.Address == nil {
		return nil, errSidecarMailNotLanded("make addresses through its daemon (it answered no address)")
	}
	return &SidecarAlias{Address: reply.Address.Address, Kind: reply.Address.Kind, Known: reply.Address.Known}, nil
}

// See sidecarMailBackend: id.rm, a Confirm method. The daemon's gate may still hold it for I-8.
func (self *sidecarMailRemoteBackend) deleteAddress(ctx context.Context, localPart string, expectedRepoId sidecar.Id) error {
	params := &sidecarControlIdGroupWriteParams{
		sidecarControlIdNameParams: sidecarControlIdNameParams{Network: self.network(), Name: localPart},
		ExpectedRepoId:             expectedRepoId,
	}
	_, err := self.idCall(ctx, sidecarControlMethodIdRemove, params, true, "remove addresses through its daemon")
	return err
}

// See sidecarMailBackend: id.group_create, a Confirm method, sent confirmed.
func (self *sidecarMailRemoteBackend) createGroup(ctx context.Context, localPart string, displayName string, private bool) (sidecar.Id, error) {
	params := &sidecarControlIdNameParams{Network: self.network(), Name: localPart, DisplayName: displayName, Private: private}
	reply, err := self.idCall(ctx, sidecarControlMethodIdGroupCreate, params, true, "make groups through its daemon")
	if err != nil {
		return sidecar.Id{}, err
	}
	return sidecar.Id(reply.RepoId), nil
}

// See sidecarMailBackend: id.group_add, a Confirm method, sent confirmed.
func (self *sidecarMailRemoteBackend) addGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	params := &sidecarControlIdGroupWriteParams{
		sidecarControlIdNameParams: sidecarControlIdNameParams{Network: self.network(), Name: group, MemberId: newId([16]byte(memberId))},
		ExpectedRepoId:             expectedRepoId,
	}
	_, err := self.idCall(ctx, sidecarControlMethodIdGroupAdd, params, true, "add group members through its daemon")
	return err
}

// See sidecarMailBackend: id.group_rm, a Confirm method, sent confirmed.
func (self *sidecarMailRemoteBackend) removeGroupMember(ctx context.Context, group string, expectedRepoId sidecar.Id, memberId sidecar.Id) error {
	params := &sidecarControlIdGroupWriteParams{
		sidecarControlIdNameParams: sidecarControlIdNameParams{Network: self.network(), Name: group, MemberId: newId([16]byte(memberId))},
		ExpectedRepoId:             expectedRepoId,
	}
	_, err := self.idCall(ctx, sidecarControlMethodIdGroupRemove, params, true, "remove group members through its daemon")
	return err
}

// See sidecarMailBackend: id.groups, a plain read.
func (self *sidecarMailRemoteBackend) groups(ctx context.Context) ([]*sidecarMailGroup, error) {
	reply := &sidecarControlIdGroupsReply{}
	if err := self.remote.call(ctx, sidecarControlMethodIdGroups, &sidecarControlIdParams{Network: self.network()}, false, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "list groups through its daemon")
	}
	groups := []*sidecarMailGroup{}
	for _, group := range reply.Groups {
		if group == nil || group.Address == "" {
			continue
		}
		localPart, _, _ := strings.Cut(group.Address, "@")
		bound := &sidecarMailGroup{address: group.Address, localPart: localPart, repoId: group.RepoId, memberIds: []*Id{}, known: group.Known, manages: group.Manages}
		for _, memberId := range group.MemberIds {
			if memberId != nil {
				bound.memberIds = append(bound.memberIds, memberId)
			}
		}
		groups = append(groups, bound)
	}
	return groups, nil
}

// See sidecarMailBackend: mail.people, a plain read.
func (self *sidecarMailRemoteBackend) people(ctx context.Context) ([]*sidecarMailPerson, error) {
	reply := &sidecarControlMailPeopleReply{}
	if err := self.remote.call(ctx, sidecarControlMethodMailPeople, &sidecarControlMailParams{Network: self.network()}, false, reply); err != nil {
		return nil, sidecarMailRemoteErr(err, "list the network's people through its daemon")
	}
	people := []*sidecarMailPerson{}
	for _, person := range reply.People {
		if person == nil || person.MemberId == nil {
			continue
		}
		people = append(people, &sidecarMailPerson{memberId: person.MemberId, role: person.Role, me: person.Me, addresses: append([]string{}, person.Addresses...)})
	}
	return people, nil
}
