//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_page_removal.go -- a person removed from the Team by a browser (DESIGN §7.10): what the core plans from the
// log for them, and the act once the person said yes to that in the key origin's own sheet
// (sidecar_team_sheet_view_controller_page.go). The browser's passkey is asked, then this device signs, then the server
// denies them by the page's sign-in and that statement (sidecar's RemoveMember). The end of another person's device, which
// no log has, goes the same way (SignMemberAct).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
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

// What the removal may take along for good, as the apps' reviews of it say that.
func sidecarTeamPageLossesOf(plan *sidecar.MemberRevokePlan) sidecarInboxKeysLosses {
	losses := sidecarInboxKeysLosses{}
	for _, inbox := range plan.Inboxes {
		losses = append(losses, SidecarInboxKeysLoss{
			KindId: inbox.Kind(), RepoId: connect.Id(inbox.RepoId).String(), Name: sidecarViewLine(inbox.Name), KeysId: inbox.Keys,
			Holds: inbox.Holds(), Notice: sidecarViewLine(inbox.Notice()),
		})
	}
	return losses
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
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	return core.SuspendMember(ctx, suspension, self.presence(ctx), func(ctx context.Context, statement []byte) error {
		return self.setPersonSuspended(ctx, memberId, suspends, statement)
	})
}

// A device of the network's that isn't the person's own: whom its end is about at the core, and what names all that the
// sheet shows of it. The name is the page's word.
func sidecarTeamPageClientOf(clientId string, name string) (subject *sidecar.MemberActSubject, digest string, err error) {
	id, err := connect.ParseId(clientId)
	if err != nil {
		return nil, "", &sidecarTeamError{code: sidecarTeamViewRequest}
	}
	named := sha256.Sum256([]byte("client\x00" + id.String() + "\x00" + name))
	return &sidecar.MemberActSubject{Kind: protocol.MemberActKind_MEMBER_ACT_KIND_REMOVE_CLIENTS, ClientIds: []sidecar.Id{sidecar.Id(id)}}, hex.EncodeToString(named[:]), nil
}

// Ends the device as digest names it, which the person said yes to.
func (self *sidecarTeamAccessPageSource) endClientDecided(ctx context.Context, core *sidecar.Sidecar, clientId string, name string, digest string) error {
	subject, named, err := sidecarTeamPageClientOf(clientId, name)
	if err != nil {
		return err
	}
	if named != digest {
		return sidecar.ErrMemberPlanChanged
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	statement, err := core.SignMemberAct(ctx, subject, sidecar.SidecarActConfirmed, self.presence(ctx))
	if err != nil {
		return err
	}
	return self.endClient(ctx, clientId, statement)
}

// Removes memberId as digest names it, which the person said yes to, and to what it may take along where losesKeys. The
// outcome says what the server did, also beside an error: then the log's own statement is owed.
func (self *sidecarTeamAccessPageSource) removeDecided(
	ctx context.Context, core *sidecar.Sidecar, memberId string, address string, digest string, losesKeys bool,
) (*sidecarTeamRemovalOutcome, error) {
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	removal, err := sidecarTeamPageRemovalOf(ctx, core, memberId, address)
	if err != nil {
		return nil, err
	}
	if removal.Digest() != digest {
		return nil, sidecar.ErrMemberPlanChanged
	}
	removal.LoseInboxes = losesKeys
	var denial *sidecarTeamPageDenial
	revocation, err := core.RemoveMember(ctx, removal, self.presence(ctx), func(ctx context.Context, statement []byte) error {
		answered, err := self.denyPerson(ctx, memberId, statement)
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
