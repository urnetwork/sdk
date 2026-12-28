//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_group_core.go -- what the group screens read and change of this
// Sidecar's mail and its Team (sidecar_mail_group_view_controller.go,
// sidecar_mail_new_group_view_controller.go), through the same source as the
// other mail screens (sidecar_mail_desk_core.go).

import (
	"context"

	"github.com/urnetwork/sidecar"
)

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
	return sidecarMailOwnerSign(self, ctx, len(memberIds), func(ctx context.Context, mail *SidecarMail) ([]sidecarDeskPersonAnswer, error) {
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
	_, err := sidecarMailOwnerSign(self, ctx, 1, func(ctx context.Context, mail *SidecarMail) (bool, error) {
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
	return sidecarMailOwnerSign(self, ctx, 1+len(group.memberIds), func(ctx context.Context, mail *SidecarMail) (*sidecarDeskCreatedGroup, error) {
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
