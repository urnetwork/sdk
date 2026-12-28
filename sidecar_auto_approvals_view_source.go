//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_auto_approvals_view_source.go -- Automatic approvals over one Sidecar,
// on its core or its daemon.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// What the core or the daemon said of the setting does not hold together, so
// nothing is shown or changed by it.
var errSidecarAutoApprovalsReview = errors.New("the approval settings review is incomplete")

const sidecarAutoApprovalsDisclosureId = "approvals:auto"

type sidecarAutoApprovalsCoreSource struct {
	owner *Sidecar
	api   *Api
	// who the page was opened for: the core answers for this member alone
	person sidecarViewPerson
}

// Opens Automatic approvals for the member signed in to api. It shows nothing
// once they are not.
func (self *Sidecar) OpenAutoApprovalsViewController(api *Api) *SidecarAutoApprovalsViewController {
	member, source := self.autoApprovalsSourceOf(api)
	return newSidecarAutoApprovalsViewController(self.Support().ctx(), member, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

// Mail tools reads the same settings.
func (self *Sidecar) autoApprovalsSourceOf(api *Api) (sidecarViewMember, sidecarAutoApprovalsViewSource) {
	member := newSidecarViewMember(self, api)
	source := &sidecarAutoApprovalsCoreSource{owner: self, api: api}
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		source.person = signedIn.person
	}
	return member, source
}

// The change to modeId, as the core reviewed it for the page's member.
func (self *sidecarAutoApprovalsCoreSource) review(modeId string) (*sidecarAutoApprovalProposal, error) {
	memory := self.owner.disclosureMemoryOf()
	locale := func() string {
		memory.stateLock.Lock()
		defer memory.stateLock.Unlock()
		return memory.locale
	}()
	review, err := self.owner.reviewAutoApprovalSettings(self.api, self.person.networkId.String(), self.person.memberId.String(), modeId, locale)
	if err != nil {
		return nil, err
	}
	proposal, err := sidecarAutoApprovalProposalOf(review.getSettingsJson(), modeId)
	if err != nil {
		return nil, err
	}
	proposal.proof = review
	return proposal, nil
}

// A review's settings as the page shows them. Automatic comes with its
// disclosure whole and where its acknowledgment stands, Ask with neither.
func sidecarAutoApprovalProposalOf(settingsJson string, modeId string) (*sidecarAutoApprovalProposal, error) {
	view := &sidecar.SafetyApprovalSettingsReviewView{}
	if err := json.Unmarshal([]byte(settingsJson), view); err != nil {
		return nil, errSidecarAutoApprovalsReview
	}
	proposal := &sidecarAutoApprovalProposal{priorId: view.Preference, keptId: view.Preference, targetId: view.TargetMode}
	if view.TargetMode != modeId || view.Preference != SidecarAutoApprovalAsk && view.Preference != SidecarAutoApprovalAuto {
		return nil, errSidecarAutoApprovalsReview
	}
	if modeId == SidecarAutoApprovalAsk {
		if view.Disclosure != nil {
			return nil, errSidecarAutoApprovalsReview
		}
		return proposal, nil
	}
	disclosure := view.Disclosure
	if disclosure == nil || disclosure.Id != sidecarAutoApprovalsDisclosureId || disclosure.Scope != sidecar.ComputeDisclosureScopePerson ||
		!disclosure.Asks || disclosure.Version == 0 || disclosure.Version != view.DisclosureVersion ||
		disclosure.Summary == "" || disclosure.AsksText == "" ||
		disclosure.Covered != view.Acknowledged || view.Acknowledged != (disclosure.Acknowledged == disclosure.Version) {
		return nil, errSidecarAutoApprovalsReview
	}
	proposal.priorId = sidecarAutoApprovalModeOf(view.Preference, view.Acknowledged)
	proposal.disclosure = sidecarDisclosureTextOf(disclosure)
	return proposal, nil
}

// See sidecarAutoApprovalsViewSource. The mode comes from a review, which the
// core makes only for this device's own member. Automatic without its disclosure
// acknowledged approves nothing, so it is shown as ask. Ask can be reviewed where
// the policy has no disclosure for Automatic.
func (self *sidecarAutoApprovalsCoreSource) settings(ctx context.Context) (sidecarAutoApprovalSettings, error) {
	approvals := self.owner.AutoApprovals()
	approvals.saveLock.RLock()
	defer approvals.saveLock.RUnlock()
	settings := sidecarAutoApprovalSettings{todayCount: -1, todayAskedCount: -1}
	if proposal, err := self.review(SidecarAutoApprovalAuto); err == nil {
		settings.modeId, settings.keptId = proposal.priorId, proposal.keptId
		settings.autoOffered = true
		settings.acknowledged = proposal.canSave()
	} else {
		proposal, err := self.review(SidecarAutoApprovalAsk)
		if err != nil {
			return sidecarAutoApprovalSettings{}, err
		}
		settings.modeId, settings.keptId = proposal.priorId, proposal.keptId
	}
	// what stands beside the mode is left out where it does not read
	overview := &sidecar.SafetyApprovalOverview{}
	if settingsJson, err := approvals.Settings(); err == nil && json.Unmarshal([]byte(settingsJson), overview) == nil {
		settings.networkRefuses = overview.NetworkAllows != nil && !*overview.NetworkAllows
		if overview.TodayCount != nil {
			settings.todayCount = int64(*overview.TodayCount)
		}
		if overview.TodayAskedCount != nil {
			settings.todayAskedCount = int64(*overview.TodayAskedCount)
		}
	}
	return settings, nil
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsCoreSource) prepare(ctx context.Context, modeId string) (*sidecarAutoApprovalProposal, error) {
	approvals := self.owner.AutoApprovals()
	approvals.saveLock.RLock()
	defer approvals.saveLock.RUnlock()
	return self.review(modeId)
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsCoreSource) save(ctx context.Context, proposal *sidecarAutoApprovalProposal) error {
	approvals := self.owner.AutoApprovals()
	approvals.saveLock.Lock()
	defer approvals.saveLock.Unlock()
	return self.owner.setAutoApprovalSettingsIfCurrent(proposal.proof.(*sidecarAutoApprovalSettingsReview))
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsCoreSource) history(ctx context.Context) ([]*SidecarAutoApprovalRow, bool, error) {
	historyJson, err := self.owner.AutoApprovals().History()
	if err != nil {
		return nil, false, err
	}
	names := map[sidecar.Id]string{}
	if approvals := self.owner.GetApprovals(); approvals != nil {
		names = approvals.deviceNames(ctx)
	}
	return sidecarAutoApprovalRowsOf(historyJson, names)
}

func sidecarAutoApprovalRowsOf(historyJson string, names map[sidecar.Id]string) ([]*SidecarAutoApprovalRow, bool, error) {
	history := &sidecar.SafetyHistory{}
	if err := json.Unmarshal([]byte(historyJson), history); err != nil {
		return nil, false, err
	}
	return sidecarAutoApprovalRows(history, names), history.Complete, nil
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsCoreSource) check(ctx context.Context) (sidecarSafetyCheck, error) {
	return self.owner.AutoApprovals().check(ctx, sidecarControlMethodApprovalsCheck)
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsCoreSource) changeCheck(ctx context.Context, get bool) (sidecarSafetyCheck, error) {
	if get {
		return self.owner.AutoApprovals().check(ctx, sidecarControlMethodApprovalsCheckGet)
	}
	return self.owner.AutoApprovals().check(ctx, sidecarControlMethodApprovalsCheckCancel)
}

// See sidecarAutoApprovalsViewSource.
func (self *sidecarAutoApprovalsCoreSource) mark(ctx context.Context, approvalId string) error {
	return self.owner.AutoApprovals().mark(ctx, approvalId)
}
