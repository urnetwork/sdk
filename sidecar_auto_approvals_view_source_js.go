//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_auto_approvals_view_source_js.go -- Automatic approvals on ur.io, over the core of the page's Worker. The page
// shows the setting and what was approved by it, and can set it to ask every time. It never turns Automatic on: a script on
// it could, without the person. That is the key origin's own sheet's, over the same controller: it shows what the core
// verified of the disclosure, and the person's passkey confirms exactly that change, which each of their other devices
// checks (sidecar's safety_modes_proof.go). No check decides in a browser, so its own agents still ask every time, and it
// has no count of today either.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// See sidecarAutoApprovalsViewSource.
type sidecarAutoApprovalsPageSource struct {
	owner *Sidecar
}

// Whether the key origin's own sheet reads and saves here (NewSidecarOfPageFrame).
func (self *sidecarAutoApprovalsPageSource) inSheet() bool {
	return self.owner.framed
}

// Opens Automatic approvals for the member the Worker's core is enrolled as. It shows nothing once they are not.
func (self *Sidecar) OpenAutoApprovalsViewController(api *Api) *SidecarAutoApprovalsViewController {
	member, source := self.autoApprovalsSourceOf(api)
	return newSidecarAutoApprovalsViewController(self.ctx, member, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

// Opens the change to Automatic for the key origin's own sheet, which alone opens it (page_views.json's frame_only), with
// the disclosure in locale. SetMode prepares the change, and TurnOn makes it. nil for ur.io's page.
func (self *Sidecar) OpenAutoApprovalsSheetViewController(api *Api, locale string) *SidecarAutoApprovalsViewController {
	if !self.framed {
		return nil
	}
	self.SetDisclosureLocale(locale)
	return self.OpenAutoApprovalsViewController(api)
}

// Turns Automatic on as Review of that version shows it, with the person's passkey, and answers once it is saved. An error
// can follow a save that was made: the mode says so once it is read again.
func (self *SidecarAutoApprovalsViewController) TurnOn(reviewVersion int64) error {
	source, _ := self.source.(*sidecarAutoApprovalsPageSource)
	if source == nil || !source.inSheet() {
		return errSidecarViewUnavailable
	}
	saved := make(chan error, 1)
	self.do(func() {
		state := self.current()
		if state.review == nil || state.reviewVersion != reviewVersion || state.saving || state.review.targetId != SidecarAutoApprovalAuto {
			saved <- errSidecarViewUnavailable
			return
		}
		self.save(state.review, func(err error) { saved <- err })
	})
	select {
	case err := <-saved:
		return err
	case <-self.ctx.Done():
		return self.ctx.Err()
	}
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

// See sidecarAutoApprovalsViewSource. Automatic without its disclosure acknowledged approves nothing, so it is shown as ask.
// Where the policy has no disclosure for it, the mode is read as the change to ask reads it, as in the apps.
func (self *sidecarAutoApprovalsPageSource) settings(ctx context.Context) (sidecarAutoApprovalSettings, error) {
	core, err := self.core()
	if err != nil {
		return sidecarAutoApprovalSettings{}, err
	}
	settings := sidecarAutoApprovalSettings{autoElsewhere: true, todayCount: -1, todayAskedCount: -1}
	if overview, err := core.SafetyApprovalOverview(ctx); err == nil {
		settings.modeId, settings.keptId = sidecarAutoApprovalModeOf(overview.Preference, overview.Acknowledged), overview.Preference
		settings.autoOffered = overview.DisclosureVersion != 0
		settings.acknowledged = overview.Acknowledged
		settings.networkRefuses = overview.NetworkAllows != nil && !*overview.NetworkAllows
		return settings, nil
	}
	proposal, err := self.prepare(ctx, SidecarAutoApprovalAsk)
	if err != nil {
		return sidecarAutoApprovalSettings{}, err
	}
	settings.modeId, settings.keptId = proposal.priorId, proposal.keptId
	return settings, nil
}

// See sidecarAutoApprovalsViewSource. The change to Automatic is the key origin's own sheet's to prepare.
func (self *sidecarAutoApprovalsPageSource) prepare(ctx context.Context, modeId string) (*sidecarAutoApprovalProposal, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	if modeId != SidecarAutoApprovalAsk && !self.inSheet() {
		return nil, errSidecarViewUnavailable
	}
	if self.inSheet() && !self.owner.pagePresenceHeld() {
		return nil, sidecarAutoApprovalsNotice(SidecarSaveNoKey)
	}
	identity := core.Identity()
	memberId, ok := core.OwnMemberId()
	if identity == nil || !ok {
		return nil, errSidecarViewUnavailable
	}
	review, err := core.ReviewSafetyApprovalSettings(ctx, identity.NetworkId, memberId, modeId, self.owner.disclosureMemoryOf().localeNow())
	if err != nil {
		return nil, err
	}
	view := review.View()
	proposal := &sidecarAutoApprovalProposal{priorId: view.Preference, keptId: view.Preference, targetId: view.TargetMode, proof: review}
	if view.Disclosure != nil {
		proposal.priorId = sidecarAutoApprovalModeOf(view.Preference, view.Acknowledged)
		proposal.disclosure = sidecarDisclosureTextOf(view.Disclosure)
	}
	return proposal, nil
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsPageSource) save(ctx context.Context, proposal *sidecarAutoApprovalProposal) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	if self.inSheet() {
		ctx = withSidecarFramePresence(ctx, self.owner.pagePresence())
	}
	_, err = core.SetSafetyApprovalSettingsIfCurrent(ctx, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed},
		proposal.proof.(*sidecar.SafetyApprovalSettingsReview), nil)
	if reason := sidecarSaveKeyReason(err); reason != "" && self.inSheet() {
		return sidecarAutoApprovalsNotice(reason)
	}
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

// See sidecarAutoApprovalsViewSource. No check runs in a browser, and the core says so.
func (self *sidecarAutoApprovalsPageSource) check(ctx context.Context) (sidecarSafetyCheck, error) {
	core, err := self.core()
	if err != nil {
		return sidecarSafetyCheck{}, err
	}
	check, err := core.SafetyCheck(ctx)
	if err != nil {
		return sidecarSafetyCheck{}, err
	}
	return sidecarSafetyCheckOf(check), nil
}

// See sidecarAutoApprovalsViewSource. There are no files to bring.
func (self *sidecarAutoApprovalsPageSource) changeCheck(ctx context.Context, get bool) (sidecarSafetyCheck, error) {
	return self.check(ctx)
}

// See sidecarAutoApprovalsViewSource. A mark only narrows, so the page saves it without the key origin.
func (self *sidecarAutoApprovalsPageSource) mark(ctx context.Context, approvalId string) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	id, err := sidecar.ParseId(approvalId)
	if err != nil {
		return err
	}
	return core.MarkSafetyApproval(ctx, &sidecar.MemberHarnessConfigUpdateArgs{Origin: sidecar.SidecarActConfirmed}, id)
}
