//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"math"

	"github.com/urnetwork/sidecar"
)

// SidecarPersonalDisclosureReview keeps one read of the personal disclosure list and the app sign-in and
// enrolled device that own it. It can be used concurrently.
type SidecarPersonalDisclosureReview struct {
	signIn *sidecarDisclosureSignIn
	review *sidecar.ComputePersonalDisclosureReview
	list   string
}

// OpenPersonalDisclosureReview reads the signed disclosures for the member on this native Sidecar. Pass
// the network, member and enrollment generation of the app sign-in opening the disclosures.
func (self *Sidecar) OpenPersonalDisclosureReview(api *Api, expectedNetworkId, expectedMemberId string, expectedGeneration int64, locale string) (*SidecarPersonalDisclosureReview, error) {
	return traceWithReturnError(func() (*SidecarPersonalDisclosureReview, error) {
		networkId, networkErr := sidecar.ParseId(expectedNetworkId)
		memberId, memberErr := sidecar.ParseId(expectedMemberId)
		if networkErr != nil || memberErr != nil || expectedGeneration <= 0 {
			return nil, errSidecarDisclosureSignInChanged
		}
		local := self.computeArgs().local
		if local == nil {
			return nil, errSidecarDisclosuresNoCore
		}
		signIn := captureSidecarDisclosureSignIn(self, local, api, networkId, memberId)
		if signIn == nil {
			return nil, errSidecarDisclosureSignInChanged
		}
		if !self.beginLocalWork() {
			return nil, sidecar.ErrSidecarClosed
		}
		defer self.localWork.Done()
		ctx, cancel := signIn.callContext()
		defer cancel()
		review, list, err := local.OpenPersonalComputeDisclosureReview(ctx, &sidecar.ComputePersonalDisclosureReviewArgs{
			NetworkId: networkId, MemberId: memberId, Generation: expectedGeneration, Locale: locale,
			WithSignIn: signIn.withCurrent,
		})
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(list)
		if err != nil {
			return nil, err
		}
		if !review.Current() {
			return nil, errSidecarDisclosureSignInChanged
		}
		return &SidecarPersonalDisclosureReview{signIn: signIn, review: review, list: string(data)}, nil
	})
}

// Disclosures returns this review's personal disclosure list. The locale on each row is the text shown.
func (self *SidecarPersonalDisclosureReview) Disclosures() (string, error) {
	if self == nil || !self.review.Current() {
		return "", errSidecarDisclosureSignInChanged
	}
	return self.list, nil
}

// OpenShown clears the local changed mark for the exact text shown by this review.
func (self *SidecarPersonalDisclosureReview) OpenShown(id string, version, revision int64, locale string) error {
	return self.act(id, version, revision, locale, (*sidecar.ComputePersonalDisclosureReview).OpenShown)
}

// AckShown records the person's confirmed acknowledgment of the exact text shown by this review.
func (self *SidecarPersonalDisclosureReview) AckShown(id string, version, revision int64, locale string) error {
	return self.act(id, version, revision, locale, (*sidecar.ComputePersonalDisclosureReview).AckShown)
}

func (self *SidecarPersonalDisclosureReview) act(id string, version, revision int64, locale string,
	act func(*sidecar.ComputePersonalDisclosureReview, context.Context, sidecar.ComputeDisclosureShown, sidecar.SidecarActOrigin) error) error {
	return traceWithError(func() error {
		if id == "" || version <= 0 || version > math.MaxUint32 || revision < 0 || revision > math.MaxUint32 || locale == "" {
			return sidecar.ErrDisclosureChanged
		}
		if self == nil || !self.review.Current() {
			return errSidecarDisclosureSignInChanged
		}
		owner := self.signIn.owner
		if !owner.beginLocalWork() {
			return sidecar.ErrSidecarClosed
		}
		shown := sidecar.ComputeDisclosureShown{Id: id, Version: uint32(version), Revision: uint32(revision), Locale: locale}
		err := func() error {
			defer owner.localWork.Done()
			ctx, cancel := self.signIn.callContext()
			defer cancel()
			return act(self.review, ctx, shown, sidecar.SidecarActConfirmed)
		}()
		if err != nil {
			return err
		}
		memory := owner.disclosureMemoryOf()
		var listeners []SidecarDisclosuresListener
		if err := self.review.WithCurrent(func() error {
			listeners = memory.listeners.Get()
			return nil
		}); err != nil {
			return errSidecarDisclosureSignInChanged
		}
		notifySidecarDisclosureListeners(listeners)
		return nil
	})
}
