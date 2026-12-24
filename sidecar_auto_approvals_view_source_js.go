//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_auto_approvals_view_source_js.go -- Automatic approvals on ur.io, over the core of the page's Worker. A
// browser shows the setting and what was approved by it, and can set it to ask every time. It never turns Automatic
// on: that waits for a disclosure that an app shows, and the core refuses it here (safety_modes_js.go). No check
// decides in a browser, so it has no count of today either.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// See sidecarAutoApprovalsViewSource.
type sidecarAutoApprovalsPageSource struct {
	owner *Sidecar
}

// Opens Automatic approvals for the member the Worker's core is enrolled as. It shows nothing once they are not.
func (self *Sidecar) OpenAutoApprovalsViewController(api *Api) *SidecarAutoApprovalsViewController {
	member, source := self.autoApprovalsSourceOf(api)
	return newSidecarAutoApprovalsViewController(self.ctx, member, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

func (self *Sidecar) autoApprovalsSourceOf(api *Api) (sidecarViewMember, sidecarAutoApprovalsViewSource) {
	return newSidecarViewMember(self, api), &sidecarAutoApprovalsPageSource{owner: self}
}

func (self *sidecarAutoApprovalsPageSource) core() (*sidecar.Sidecar, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	return core, nil
}

// See sidecarAutoApprovalsViewSource. Where the policy has no disclosure for Automatic, the mode is read as the change
// to ask reads it, as in the apps.
func (self *sidecarAutoApprovalsPageSource) settings(ctx context.Context) (sidecarAutoApprovalSettings, error) {
	core, err := self.core()
	if err != nil {
		return sidecarAutoApprovalSettings{}, err
	}
	settings := sidecarAutoApprovalSettings{autoElsewhere: true, todayCount: -1}
	if overview, err := core.SafetyApprovalOverview(ctx); err == nil {
		settings.modeId = overview.Preference
		settings.acknowledged = overview.Acknowledged
		settings.networkRefuses = overview.NetworkAllows != nil && !*overview.NetworkAllows
		return settings, nil
	}
	proposal, err := self.prepare(ctx, SidecarAutoApprovalAsk)
	if err != nil {
		return sidecarAutoApprovalSettings{}, err
	}
	settings.modeId = proposal.priorId
	return settings, nil
}

// See sidecarAutoApprovalsViewSource. Only the change to ask is prepared.
func (self *sidecarAutoApprovalsPageSource) prepare(ctx context.Context, modeId string) (*sidecarAutoApprovalProposal, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	if modeId != SidecarAutoApprovalAsk {
		return nil, errSidecarViewUnavailable
	}
	identity := core.Identity()
	memberId, ok := core.OwnMemberId()
	if identity == nil || !ok {
		return nil, errSidecarViewUnavailable
	}
	review, err := core.ReviewSafetyApprovalSettings(ctx, identity.NetworkId, memberId, modeId, "")
	if err != nil {
		return nil, err
	}
	view := review.View()
	return &sidecarAutoApprovalProposal{priorId: view.Preference, targetId: view.TargetMode, proof: review}, nil
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsPageSource) save(ctx context.Context, proposal *sidecarAutoApprovalProposal) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	_, err = core.SetSafetyApprovalSettingsIfCurrent(ctx, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed},
		proposal.proof.(*sidecar.SafetyApprovalSettingsReview), nil)
	return err
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsPageSource) history(ctx context.Context) ([]*SidecarAutoApprovalRow, bool, error) {
	core, err := self.core()
	if err != nil {
		return nil, false, err
	}
	history, err := core.SafetyAutoHistory(ctx, &sidecar.SafetyHistoryArgs{})
	if err != nil {
		return nil, false, err
	}
	names := map[sidecar.Id]string{}
	// without the devices there are no names
	devices, _ := core.Devices()
	for _, device := range devices {
		names[device.SidecarId] = sidecarShownText(device.Name)
	}
	return sidecarAutoApprovalRows(history, names), history.Complete, nil
}
