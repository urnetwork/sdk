//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_compute_plans_disclosure.go -- the disclosure of the provider that
// T67 starts an enclave with, bound to the member signed in and to the exact
// text shown (sidecar_personal_disclosure_review.go).

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The review a disclosure came from, and the row of it that is shown.
type sidecarComputeDisclosureReview struct {
	review   *sidecarPersonalDisclosureReview
	revision int64
	locale   string
}

func (self *sidecarComputePlansCoreSource) disclosure(ctx context.Context, provider string, version int64) (*sidecarComputeDisclosure, error) {
	// the member this source opened for, on the enrollment of now: the review
	// refuses anyone else
	signedIn, ok := self.signedIn.(*sidecarViewSignedIn)
	if !ok {
		return nil, errSidecarDisclosureSignInChanged
	}
	who := signedIn.person
	if err := (&sidecarDisclosuresCoreSource{owner: self.owner, api: self.api, who: who}).signedIn(ctx); err != nil {
		return nil, err
	}
	review, err := self.owner.openPersonalDisclosureReview(
		self.api, who.networkId.String(), who.memberId.String(), self.generation(), self.owner.disclosureMemoryOf().localeNow())
	if err != nil {
		return nil, err
	}
	list, err := review.disclosures()
	if err != nil {
		return nil, err
	}
	row, err := sidecarComputeDisclosureRow(list, "enclave:"+provider, version)
	if err != nil {
		return nil, err
	}
	return &sidecarComputeDisclosure{
		id: row.Id, version: int64(row.Version), label: row.LabelText, asks: row.AsksText, summary: row.Summary,
		exposed: row.Exposed, private: row.Private,
		origin: &sidecarComputeDisclosureReview{review: review, revision: int64(row.Revision), locale: row.Locale},
	}, nil
}

// The row of the disclosure the start names: at that version, one that asks,
// and one this person can still acknowledge for themselves. An acknowledgment
// the core could not read has no scope. It is not a changed text: the person
// reads it, and accepting it again changes nothing if it was already accepted.
func sidecarComputeDisclosureRow(list string, id string, version int64) (*sidecar.ComputeDisclosureView, error) {
	disclosures := &sidecar.ComputeDisclosureList{}
	if err := json.Unmarshal([]byte(list), disclosures); err != nil {
		return nil, err
	}
	var found *sidecar.ComputeDisclosureView
	if disclosures.Unavailable == "" && disclosures.PolicyVersion != 0 {
		for _, row := range disclosures.Disclosures {
			if row == nil || row.Id != id {
				continue
			}
			if found != nil {
				return nil, sidecar.ErrDisclosureChanged
			}
			found = row
		}
	}
	if found == nil || !found.Asks || int64(found.Version) != version || found.AsksText == "" || found.Summary == "" {
		return nil, sidecar.ErrDisclosureChanged
	}
	if found.Scope != "" && (found.Scope != sidecar.ComputeDisclosureScopePerson || found.Version <= found.Acknowledged) {
		return nil, sidecar.ErrDisclosureChanged
	}
	return found, nil
}

func (self *sidecarComputePlansCoreSource) markDisclosure(ctx context.Context, disclosure *sidecarComputeDisclosure, acknowledged bool) error {
	origin, _ := disclosure.origin.(*sidecarComputeDisclosureReview)
	if origin == nil {
		return sidecar.ErrDisclosureChanged
	}
	if acknowledged {
		return origin.review.ackShown(disclosure.id, disclosure.version, origin.revision, origin.locale)
	}
	return origin.review.openShown(disclosure.id, disclosure.version, origin.revision, origin.locale)
}
