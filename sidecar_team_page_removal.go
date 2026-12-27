//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_page_removal.go -- a person removed from the Team by a browser (DESIGN §7.10): what the core plans from the
// log for them, and the act once the person said yes to that in the key origin's own sheet
// (sidecar_team_sheet_view_controller_page.go). The browser's passkey is asked, then the server denies them by the page's
// sign-in, and this device signs (sidecar's RemoveMember).

import (
	"context"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The removal of memberId as the log has it now. address is what the page has of them, "" for nothing: of one that was
// begun here and not signed it is what stood in the question then.
func sidecarTeamPageRemovalOf(ctx context.Context, core *sidecar.Sidecar, memberId string, address string) (*sidecar.MemberRemoval, error) {
	id, err := sidecarTeamPageMemberId(memberId)
	if err != nil {
		return nil, err
	}
	if address == "" {
		owed, err := core.MemberRemovalsOwed()
		if err != nil {
			return nil, err
		}
		for _, each := range owed {
			if each.MemberId == id {
				address = each.Address
			}
		}
	}
	return core.PlanMemberRemoval(ctx, id, address)
}

func sidecarTeamPageMemberId(memberId string) (sidecar.Id, error) {
	id, err := connect.ParseId(memberId)
	if err != nil {
		return sidecar.Id{}, &sidecarTeamError{code: sidecarTeamViewRequest}
	}
	return sidecar.Id(id), nil
}

// The end of memberId's access as the log has them now, or its return. address is what the page has of them.
func sidecarTeamPageSuspensionOf(core *sidecar.Sidecar, memberId string, address string, suspends bool) (*sidecar.MemberSuspension, error) {
	id, err := sidecarTeamPageMemberId(memberId)
	if err != nil {
		return nil, err
	}
	return core.PlanMemberSuspension(id, address, suspends)
}

// Ends memberId's access, or gives it back, as digest names it, which the person said yes to.
func (self *sidecarTeamAccessPageSource) suspendDecided(ctx context.Context, core *sidecar.Sidecar, memberId string, address string, suspends bool, digest string) error {
	suspension, err := sidecarTeamPageSuspensionOf(core, memberId, address, suspends)
	if err != nil {
		return err
	}
	if suspension.Digest() != digest {
		return sidecar.ErrMemberPlanChanged
	}
	return core.SuspendMember(ctx, suspension, func(ctx context.Context) error {
		return self.setPersonSuspended(ctx, memberId, suspends)
	})
}

// Removes memberId as digest names it, which the person said yes to. The outcome says what the server did, also beside an
// error: then the signature is owed.
func (self *sidecarTeamAccessPageSource) removeDecided(ctx context.Context, core *sidecar.Sidecar, memberId string, address string, digest string, losesKeys bool) (*sidecarTeamRemovalOutcome, error) {
	removal, err := sidecarTeamPageRemovalOf(ctx, core, memberId, address)
	if err != nil {
		return nil, err
	}
	if removal.Digest() != digest {
		return nil, sidecar.ErrMemberPlanChanged
	}
	removal.LoseInboxes = losesKeys
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	var denial *sidecarTeamPageDenial
	revocation, err := core.RemoveMember(ctx, removal, self.presence(ctx), func(ctx context.Context) error {
		answered, err := self.denyPerson(ctx, memberId)
		denial = answered
		return err
	})
	if denial == nil {
		return nil, err
	}
	outcome := &sidecarTeamRemovalOutcome{
		signature: SidecarTeamSignatureNone, endedDeviceCount: denial.DeactivatedClientCount,
		endedKeyCount: denial.RevokedAuthKeyCount + denial.DeletedApiKeyCount, keyStillAdmits: denial.BundleStillAdmits,
	}
	if revocation != nil {
		switch {
		case revocation.Pending:
			outcome.signature = SidecarTeamSignaturePending
		case revocation.Entry != nil:
			outcome.signature = SidecarTeamSignatureDone
		default:
			outcome.signature = SidecarTeamSignatureProposed
		}
	}
	return outcome, err
}

// The people whose removal this browser began and nobody signed.
func sidecarTeamPageOwed(core *sidecar.Sidecar) []string {
	owed, _ := core.MemberRemovalsOwed()
	memberIds := []string{}
	for _, each := range owed {
		memberIds = append(memberIds, connect.Id(each.MemberId).String())
	}
	return memberIds
}
