//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"encoding/json"
	"fmt"
	"math"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A native network disclosure review belonging to the app sign-in that opened it.
type sidecarNetworkDisclosureReview struct {
	signIn      *sidecarDisclosureSignIn
	review      *sidecar.ComputeNetworkDisclosureReview
	disclosures string
}

// Opens the signed network disclosures for the expected member, network and local enrollment.
// The same review receives the exact tuple after the app displays its full text and the person confirms.
func (self *Sidecar) openNetworkDisclosureReview(api *Api, expectedNetworkId, expectedMemberId string,
	expectedGeneration int64, locale string) (*sidecarNetworkDisclosureReview, error) {
	return traceWithReturnError(func() (*sidecarNetworkDisclosureReview, error) {
		networkId, networkErr := sidecar.ParseId(expectedNetworkId)
		memberId, memberErr := sidecar.ParseId(expectedMemberId)
		if self == nil || networkErr != nil || memberErr != nil || expectedGeneration <= 0 {
			return nil, sidecar.ErrNetworkDisclosureRefused
		}
		local, _ := self.backends()
		if local == nil {
			return nil, fmt.Errorf("%w: this review needs a local app enrollment", sidecar.ErrNetworkDisclosureRefused)
		}
		signIn := captureSidecarDisclosureSignIn(self, local, api, networkId, memberId)
		if signIn == nil {
			return nil, fmt.Errorf("%w: the app's sign-in does not match the open network and member", sidecar.ErrNetworkDisclosureRefused)
		}
		if !self.beginLocalWork() {
			return nil, sidecar.ErrSidecarClosed
		}
		defer self.localWork.Done()
		ctx, cancel := signIn.callContext()
		defer cancel()
		review, list, err := local.CaptureNetworkDisclosureReview(ctx, networkId, memberId, expectedGeneration, locale)
		if err != nil {
			return nil, err
		}
		data, err := json.Marshal(list)
		if err != nil {
			return nil, err
		}
		if !signIn.current() {
			return nil, sidecar.ErrNetworkDisclosureRefused
		}
		if err := review.Current(ctx); err != nil {
			return nil, err
		}
		return &sidecarNetworkDisclosureReview{signIn: signIn, review: review, disclosures: string(data)}, nil
	})
}

// The review's disclosure list as JSON, including the displayed locale, policy and acknowledgment of each text.
func (self *sidecarNetworkDisclosureReview) getDisclosures() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self == nil || self.signIn == nil || !self.signIn.current() {
			return "", sidecar.ErrNetworkDisclosureRefused
		}
		if err := self.review.Current(self.signIn.owner.ctx); err != nil {
			return "", err
		}
		return self.disclosures, nil
	})
}

// Acknowledges the exact network disclosure the app showed and its Owner or Admin confirmed.
// A successful act advances the network config, so reopen the review to read its result.
func (self *sidecarNetworkDisclosureReview) ackShown(id string, version, revision int64, locale string) error {
	return traceWithError(func() error {
		if id == "" || version <= 0 || version > math.MaxUint32 || revision < 0 || revision > math.MaxUint32 || locale == "" {
			return sidecar.ErrDisclosureChanged
		}
		if self == nil || self.signIn == nil || !self.signIn.current() {
			return sidecar.ErrNetworkDisclosureRefused
		}
		shown := sidecar.ComputeDisclosureShown{Id: id, Version: uint32(version), Revision: uint32(revision), Locale: locale}
		if err := self.ack(shown); err != nil {
			return err
		}
		notifySidecarNetworkDisclosure(self.signIn, self.review.EnrollmentCurrent)
		return nil
	})
}

// Holds the SDK's local-work ownership until the writer has released its state-dir resources.
func (self *sidecarNetworkDisclosureReview) ack(shown sidecar.ComputeDisclosureShown) error {
	owner := self.signIn.owner
	if !owner.beginLocalWork() {
		return sidecar.ErrSidecarClosed
	}
	defer owner.localWork.Done()
	ctx, cancel := self.signIn.callContext()
	defer cancel()
	_, err := self.review.AckShown(ctx, shown, sidecar.SidecarActConfirmed, self.signIn.current)
	return err
}

// Selects the opening sign-in's listeners between enrollment checks and calls them outside the proof locks.
func notifySidecarNetworkDisclosure(signIn *sidecarDisclosureSignIn, enrollmentCurrent func() bool) {
	if !enrollmentCurrent() {
		return
	}
	memory := signIn.owner.disclosureMemoryOf()
	var listeners []*sidecarDisclosuresSubscription
	err := signIn.withCurrent(func() error {
		listeners = memory.listeners.Get()
		return nil
	})
	if err != nil || !enrollmentCurrent() {
		return
	}
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.DisclosuresChanged()
		})
	}
}
