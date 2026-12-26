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
func sidecarTeamPageRemovalOf(core *sidecar.Sidecar, memberId string, address string) (*sidecar.MemberRemoval, error) {
	id, err := connect.ParseId(memberId)
	if err != nil {
		return nil, &sidecarTeamError{code: sidecarTeamViewRequest}
	}
	if address == "" {
		owed, err := core.MemberRemovalsOwed()
		if err != nil {
			return nil, err
		}
		for _, each := range owed {
			if each.MemberId == sidecar.Id(id) {
				address = each.Address
			}
		}
	}
	return core.PlanMemberRemoval(sidecar.Id(id), address)
}

// Removes memberId as digest names it, which the person said yes to. The outcome says what the server did, also beside an
// error: then the signature is owed.
func (self *sidecarTeamAccessPageSource) removeDecided(ctx context.Context, core *sidecar.Sidecar, memberId string, address string, digest string) (*sidecarTeamRemovalOutcome, error) {
	removal, err := sidecarTeamPageRemovalOf(core, memberId, address)
	if err != nil {
		return nil, err
	}
	if removal.Digest() != digest {
		return nil, sidecar.ErrMemberPlanChanged
	}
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
