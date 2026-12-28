//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_disclosures_view_source.go -- Disclosures over one Sidecar, on its core
// or its daemon. Each read is a review the core made for the page's member, and
// an act goes through the review that showed the text.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/sidecar"
)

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

// See sidecarDisclosuresViewSource.
func (self *sidecarDisclosuresCoreSource) follow(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddDisclosuresListener(sidecarDisclosuresHears(changed)).Close)
}

// See sidecarDisclosuresViewSource. Waits out a sign-in, or this device's place in the network, that is being renewed while
// a review is made: at each of its steps the core refuses that as it refuses another person's, and it passes in moments.
func (self *sidecarDisclosuresCoreSource) read(ctx context.Context, groupId string) (read *sidecarDisclosureRead, err error) {
	const askInterval = 100 * time.Millisecond
	const askTimeout = 3 * time.Second
	for end := time.Now().Add(askTimeout); ; {
		read, err = self.readNow(ctx, groupId)
		isRenewed := errors.Is(err, errSidecarDisclosureSignInChanged) || errors.Is(err, sidecar.ErrMemberTeamScopeRefused) ||
			errors.Is(err, sidecar.ErrMemberReviewChanged)
		if !isRenewed || !time.Now().Before(end) {
			return read, err
		}
		if err := sidecarViewWait(ctx, askInterval); err != nil {
			return nil, err
		}
	}
}

// A read made at once.
func (self *sidecarDisclosuresCoreSource) readNow(ctx context.Context, groupId string) (*sidecarDisclosureRead, error) {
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
	if errors.Is(err, sidecar.ErrNetworkDisclosureUnconfirmed) {
		// it may have been saved
		return err
	}
	return sidecarDisclosureAckError(err)
}
