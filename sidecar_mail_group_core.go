//go:build !ios_extension && !js

package sdk

// sidecar_mail_group_core.go -- what the group screens read and change of this
// Sidecar's mail and its Team (sidecar_mail_group_view_controller.go,
// sidecar_mail_new_group_view_controller.go), through the same source as the
// other mail screens (sidecar_mail_desk_core.go).

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The most pages of the Team's people read for their names: 4, the server's
// thousand to a page.
const sidecarMailTeamPageCount = 4

// One group (sidecar_mail_group_view_controller.go) of the member signed in to
// api. Close it with the screen.
func (self *Sidecar) OpenMailGroupViewController(api *Api) *SidecarMailGroupViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarMailGroupViewController(self.ctx, source, desk, defaultSidecarMailGroupSettings())
}

// New group (sidecar_mail_new_group_view_controller.go) for the member signed in
// to api. Close it with the screen.
func (self *Sidecar) OpenNewGroupViewController(api *Api) *SidecarNewGroupViewController {
	desk, source := self.mailDeskOf(api)
	return newSidecarNewGroupViewController(self.ctx, source, desk, defaultSidecarNewGroupSettings())
}

// See sidecarMailPeopleSource: with no Team standing the person is alone, as far
// as this device can tell.
func (self *sidecarMailOwnerSource) readTeam(ctx context.Context, memberIds []string) (*sidecarDeskTeam, error) {
	if self.api == nil {
		return nil, &sidecarReadError{id: sidecarTeamCodeCredential}
	}
	credential := sidecarTeamCredentialOf(self.api.networkCredential())
	if credential.networkId == nil {
		return nil, &sidecarReadError{id: sidecarTeamCodeCredential}
	}
	if credential.memberId == nil {
		return &sidecarDeskTeam{standing: self.owner.GetDirectory() != nil}, nil
	}
	team := &sidecarDeskTeam{memberId: credential.memberId.String(), standing: true, names: map[string]string{}}
	after := ""
	for range sidecarMailTeamPageCount {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		request := map[string]string{}
		if after != "" {
			request["after"] = after
		}
		requestJson, err := json.Marshal(request)
		if err != nil {
			return nil, err
		}
		answerJson, err := self.owner.Team().MembersForMemberWithApi(self.api, team.memberId, string(requestJson))
		if err != nil {
			return nil, err
		}
		page := &sidecarTeamMembersAnswer{}
		if err := json.Unmarshal([]byte(answerJson), page); err != nil {
			return nil, err
		}
		if !page.Ok {
			switch page.Code {
			case sidecarTeamCodeClosed, sidecarTeamCodeCredential, sidecarTeamCodeRole, sidecarTeamCodeSessionChanged,
				sidecarTeamCodeSignedOut, sidecarTeamCodeWrongMember, sidecarTeamCodeWrongNetwork:
				// the person is not that member now, so nothing of the Team is theirs
				return nil, &sidecarReadError{id: page.Code}
			}
			// the names are missing, and who may be chosen is known
			return team, nil
		}
		last := ""
		for _, member := range page.Members {
			if member == nil || member.MemberId == nil {
				continue
			}
			last = member.MemberId.String()
			if _, found := slices.BinarySearch(memberIds, last); found && member.Email != "" {
				team.names[last] = member.Email
			}
			if last == team.memberId {
				team.canInvite = member.Role == "owner" || member.Role == "admin"
			}
		}
		if !page.More || last == "" || last == after {
			break
		}
		after = last
	}
	return team, nil
}

// The repo that ref names, refused where it names none: without it the core could
// not tell the group from a later one at its address.
func (self sidecarDeskGroupRef) id() (sidecar.Id, error) {
	repoId, err := sidecar.ParseId(self.repoId)
	if err == nil && repoId == (sidecar.Id{}) {
		err = sidecar.ErrMailClientInvalid
	}
	return repoId, err
}

// Adds each of memberIds in order, and answers for each.
func sidecarMailAddPeople(memberIds []string, add func(memberId sidecar.Id) error) []sidecarDeskPersonAnswer {
	answers := []sidecarDeskPersonAnswer{}
	for _, id := range memberIds {
		memberId, err := sidecar.ParseId(id)
		if err == nil {
			err = add(memberId)
		}
		if err != nil {
			err = sidecarMailRefusalOf(err)
		}
		answers = append(answers, sidecarDeskPersonAnswer{memberId: id, err: err})
	}
	return answers
}

// See sidecarMailGroupSource.
func (self *sidecarMailOwnerSource) addPeople(ctx context.Context, group sidecarDeskGroupRef, memberIds []string) ([]sidecarDeskPersonAnswer, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) ([]sidecarDeskPersonAnswer, error) {
		repoId, err := group.id()
		if err != nil {
			return nil, err
		}
		return sidecarMailAddPeople(memberIds, func(memberId sidecar.Id) error {
			return mail.backend.addGroupMember(ctx, group.localPart, repoId, memberId)
		}), nil
	})
}

// See sidecarMailGroupSource.
func (self *sidecarMailOwnerSource) removePerson(ctx context.Context, group sidecarDeskGroupRef, memberId string) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		repoId, err := group.id()
		if err != nil {
			return false, err
		}
		id, err := sidecar.ParseId(memberId)
		if err != nil {
			return false, err
		}
		return true, mail.backend.removeGroupMember(ctx, group.localPart, repoId, id)
	})
	return err
}

// See sidecarMailGroupSource.
func (self *sidecarMailOwnerSource) deleteGroup(ctx context.Context, group sidecarDeskGroupRef) error {
	_, err := sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (bool, error) {
		repoId, err := group.id()
		if err != nil {
			return false, err
		}
		return true, mail.backend.deleteAddress(ctx, group.localPart, repoId)
	})
	return err
}

// See sidecarNewGroupSource.
func (self *sidecarMailOwnerSource) createGroup(ctx context.Context, group *sidecarDeskNewGroup) (*sidecarDeskCreatedGroup, error) {
	return sidecarMailOwnerWrite(self, ctx, func(ctx context.Context, mail *SidecarMail) (*sidecarDeskCreatedGroup, error) {
		repoId, err := mail.backend.createGroup(ctx, group.localPart, group.name, group.private)
		if err != nil {
			return nil, err
		}
		created := &sidecarDeskCreatedGroup{}
		if repoId != (sidecar.Id{}) {
			created.repoId = repoId.String()
		}
		created.people = sidecarMailAddPeople(group.memberIds, func(memberId sidecar.Id) error {
			if repoId == (sidecar.Id{}) {
				return errSidecarMailNotLanded("add initial group members (creation answered no group repo)")
			}
			return mail.backend.addGroupMember(ctx, group.localPart, repoId, memberId)
		})
		return created, nil
	})
}
