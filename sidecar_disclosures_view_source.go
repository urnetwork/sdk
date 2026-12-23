//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_disclosures_view_source.go -- Disclosures over one Sidecar, on its core
// or its daemon. Each read is a review the core made for the page's member, and
// an act goes through the review that showed the text.

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

// What the core or the daemon said of the disclosures does not hold together,
// so none is shown.
var errSidecarDisclosures = errors.New("the disclosures are incomplete")

type sidecarDisclosuresCoreSource struct {
	owner *Sidecar
	api   *Api
	// who the page was opened for: the core answers for this member alone
	who sidecarViewPerson
}

// Opens Disclosures for the member signed in to api. It shows nothing once they
// are not.
func (self *Sidecar) OpenDisclosuresViewController(api *Api) *SidecarDisclosuresViewController {
	member := newSidecarViewMember(self, api)
	source := &sidecarDisclosuresCoreSource{owner: self, api: api}
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		source.who = signedIn.person
	}
	return newSidecarDisclosuresViewController(self.Support().ctx(), member, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
}

// The Sidecar's word that its disclosures changed.
type sidecarDisclosuresHears func()

func (self sidecarDisclosuresHears) DisclosuresChanged() {
	self()
}

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresCoreSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddDisclosuresListener(sidecarDisclosuresHears(changed)).Close)
}

// Waits out a sign-in that is being renewed, which the core's reviews refuse as
// they refuse another person's.
func (self *sidecarDisclosuresCoreSource) signedIn(ctx context.Context) error {
	const askCount = 5
	const askInterval = 50 * time.Millisecond
	for range askCount {
		local, _ := self.owner.backends()
		if captureSidecarDisclosureSignIn(self.owner, local, self.api, self.who.networkId, self.who.memberId) != nil {
			return nil
		}
		if err := sidecarViewWait(ctx, askInterval); err != nil {
			return err
		}
	}
	return errSidecarDisclosureSignInChanged
}

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresCoreSource) read(ctx context.Context, groupId string) (*sidecarDisclosureRead, error) {
	if err := self.signedIn(ctx); err != nil {
		return nil, err
	}
	enrollment, ok := sidecarViewEnrollmentOf(self.owner)
	if !ok {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	networkId, memberId := self.who.networkId.String(), self.who.memberId.String()
	locale := self.owner.disclosureMemoryOf().localeNow()
	if groupId == SidecarDisclosureGroupPerson {
		review, err := self.owner.openPersonalDisclosureReview(self.api, networkId, memberId, enrollment.generation, locale)
		if err != nil {
			return nil, err
		}
		listJson, err := review.disclosures()
		if err != nil {
			return nil, err
		}
		return sidecarDisclosureReadOf(listJson, groupId, nil, review)
	}
	review, err := self.owner.openNetworkDisclosureReview(self.api, networkId, memberId, enrollment.generation, locale)
	if errors.Is(err, sidecar.ErrNetworkDisclosureRefused) {
		return nil, &sidecarReadError{state: SidecarReadNotAllowed}
	}
	if err != nil {
		return nil, err
	}
	listJson, err := review.getDisclosures()
	if err != nil {
		return nil, err
	}
	names := map[sidecar.Id]string{}
	if approvals := self.owner.GetApprovals(); approvals != nil {
		names = approvals.deviceNames(ctx)
	}
	return sidecarDisclosureReadOf(listJson, groupId, names, review)
}

// A review's list as its group shows it. One with a text the person could not
// have read whole is a failed read: nothing of it may be acknowledged.
func sidecarDisclosureReadOf(listJson string, groupId string, names map[sidecar.Id]string, proof any) (*sidecarDisclosureRead, error) {
	list := &sidecar.ComputeDisclosureList{}
	if err := json.Unmarshal([]byte(listJson), list); err != nil {
		return nil, errSidecarDisclosures
	}
	switch {
	case list.Unavailable == sidecar.ComputeDisclosureCodePolicyUnavailable:
		return nil, sidecar.ErrComputeDisclosurePolicyUnavailable
	case list.Unavailable != "" || list.PolicyVersion == 0:
		return nil, errSidecarDisclosures
	}
	read := &sidecarDisclosureRead{proof: proof}
	ids := map[string]bool{}
	for _, view := range list.Disclosures {
		if view == nil || view.Id == "" || ids[view.Id] || view.Version == 0 || view.Locale == "" || view.Summary == "" || view.AsksText == "" {
			return nil, errSidecarDisclosures
		}
		ids[view.Id] = true
		item := &sidecarDisclosureItem{groupId: groupId, text: sidecarDisclosureTextOf(view)}
		if groupId == SidecarDisclosureGroupPerson {
			item.standingId = sidecarPersonDisclosureStanding(view)
		} else {
			item.standingId = sidecarNetworkDisclosureStanding(view)
			item.text.Acknowledged = item.standingId == SidecarDisclosureAcknowledged
			item.text.Covered = item.standingId != SidecarDisclosureNeeded
			// the mark is the person's, on their own
			item.text.Changed = false
			if network := view.Network; network != nil && network.Taken {
				item.ackAtMillis = network.SignedAtMs
				item.ackDeviceName = names[network.SidecarId]
			}
		}
		item.canAcknowledge = item.standingId == SidecarDisclosureEarlier || item.standingId == SidecarDisclosureNeeded
		read.items = append(read.items, item)
	}
	return read, nil
}

// Where the person's own acknowledgment stands. One the core could not read is
// not one that is missing.
func sidecarPersonDisclosureStanding(view *sidecar.ComputeDisclosureView) string {
	switch {
	case !view.Asks:
		return SidecarDisclosureAsksNothing
	case view.Scope != sidecar.ComputeDisclosureScopePerson:
		return SidecarDisclosureUnknown
	case view.Version <= view.Acknowledged:
		return SidecarDisclosureAcknowledged
	case view.Covered && view.Acknowledged != 0:
		return SidecarDisclosureEarlier
	}
	return SidecarDisclosureNeeded
}

// Where the network's acknowledgment stands.
func sidecarNetworkDisclosureStanding(view *sidecar.ComputeDisclosureView) string {
	network := view.Network
	switch {
	case !view.Asks:
		return SidecarDisclosureAsksNothing
	case network == nil || !network.Taken || !network.Stands:
		return SidecarDisclosureNeeded
	case view.Version <= network.Version:
		return SidecarDisclosureAcknowledged
	}
	return SidecarDisclosureEarlier
}

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresCoreSource) opened(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error {
	review, ok := read.proof.(*sidecarPersonalDisclosureReview)
	if !ok {
		return errSidecarViewUnavailable
	}
	return review.openShown(text.Id, text.TextVersion, text.TextRevision, text.Locale)
}

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresCoreSource) acknowledge(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error {
	var err error
	switch review := read.proof.(type) {
	case *sidecarPersonalDisclosureReview:
		err = review.ackShown(text.Id, text.TextVersion, text.TextRevision, text.Locale)
	case *sidecarNetworkDisclosureReview:
		err = review.ackShown(text.Id, text.TextVersion, text.TextRevision, text.Locale)
	default:
		return errSidecarViewUnavailable
	}
	return sidecarDisclosureAckError(err)
}

// An acknowledgment's error as the page tells it apart: only what the core
// refuses before anything is signed is refused. After any other it may be saved.
func sidecarDisclosureAckError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, sidecar.ErrNetworkDisclosureUnconfirmed):
		return err
	case errors.Is(err, sidecar.ErrDisclosureChanged):
		return &sidecarReadError{id: sidecarDisclosureChangedId}
	case errors.Is(err, sidecar.ErrDisclosureAckRefused), errors.Is(err, sidecar.ErrNetworkDisclosureRefused),
		errors.Is(err, sidecar.ErrNetworkDisclosureUncovered), errors.Is(err, sidecar.ErrNetworkDisclosureRowsChanged):
		return &sidecarReadError{id: SidecarDisclosuresNoticeRefused}
	}
	return err
}
