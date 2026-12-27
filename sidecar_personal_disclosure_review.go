//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"math"

	"github.com/urnetwork/sidecar"
)

// The daemon's answer to an act was lost: whether it was recorded shows when the disclosures are opened again.
var errSidecarPersonalDisclosureUnconfirmed = errors.New("personal disclosure acknowledgment outcome is uncertain. Reopen the disclosures to check")

// Keeps one read of the personal disclosure list and the app sign-in and
// enrolled device that own it. It can be used concurrently.
type sidecarPersonalDisclosureReview struct {
	signIn *sidecarDisclosureSignIn
	review *sidecar.ComputePersonalDisclosureReview
	// in place of review where the daemon holds it
	remote *sidecarRemoteReview
	list   string
}

// Reads the signed disclosures for the member on this native Sidecar. Pass
// the network, member and enrollment generation of the app sign-in opening the disclosures.
func (self *Sidecar) openPersonalDisclosureReview(api *Api, expectedNetworkId, expectedMemberId string, expectedGeneration int64, locale string) (*sidecarPersonalDisclosureReview, error) {
	return traceWithReturnError(func() (*sidecarPersonalDisclosureReview, error) {
		networkId, networkErr := sidecar.ParseId(expectedNetworkId)
		memberId, memberErr := sidecar.ParseId(expectedMemberId)
		if self == nil || networkErr != nil || memberErr != nil || expectedGeneration <= 0 {
			return nil, errSidecarDisclosureSignInChanged
		}
		local, remote := self.backends()
		if local == nil && remote == nil {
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
		if signIn.daemon != nil {
			if signIn.daemon.generation != expectedGeneration {
				return nil, errSidecarDisclosureSignInChanged
			}
			opened, data, err := openSidecarRemoteDisclosures(ctx, signIn, sidecar.DaemonMethodMemberReviewPersonalDisclosures, locale)
			if err != nil {
				return nil, err
			}
			return &sidecarPersonalDisclosureReview{signIn: signIn, remote: opened, list: data}, nil
		}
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
		return &sidecarPersonalDisclosureReview{signIn: signIn, review: review, list: string(data)}, nil
	})
}

// Returns this review's personal disclosure list. The locale on each row is the text shown.
func (self *sidecarPersonalDisclosureReview) disclosures() (string, error) {
	if self == nil {
		return "", errSidecarDisclosureSignInChanged
	}
	if self.remote != nil {
		ctx, cancel := self.signIn.callContext()
		defer cancel()
		if err := self.remote.current(ctx, errSidecarDisclosureSignInChanged); err != nil {
			return "", err
		}
		return self.list, nil
	}
	if !self.review.Current() {
		return "", errSidecarDisclosureSignInChanged
	}
	return self.list, nil
}

// Clears the local changed mark for the exact text shown by this review.
func (self *sidecarPersonalDisclosureReview) openShown(id string, version, revision int64, locale string) error {
	return self.act(id, version, revision, locale, (*sidecar.ComputePersonalDisclosureReview).OpenShown,
		sidecar.DaemonMethodMemberReviewPersonalDisclosureOpen)
}

// Records the person's confirmed acknowledgment of the exact text shown by this review.
func (self *sidecarPersonalDisclosureReview) ackShown(id string, version, revision int64, locale string) error {
	return self.act(id, version, revision, locale, (*sidecar.ComputePersonalDisclosureReview).AckShown,
		sidecar.DaemonMethodMemberReviewPersonalDisclosureAck)
}

func (self *sidecarPersonalDisclosureReview) act(id string, version, revision int64, locale string,
	act func(*sidecar.ComputePersonalDisclosureReview, context.Context, sidecar.ComputeDisclosureShown, sidecar.SidecarActOrigin) error,
	method string) error {
	return traceWithError(func() error {
		if id == "" || version <= 0 || version > math.MaxUint32 || revision < 0 || revision > math.MaxUint32 || locale == "" {
			return sidecar.ErrDisclosureChanged
		}
		if self == nil || self.review != nil && !self.review.Current() {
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
			if self.remote != nil {
				return self.remote.actShown(ctx, method, shown, errSidecarPersonalDisclosureUnconfirmed)
			}
			return act(self.review, ctx, shown, sidecar.SidecarActConfirmed)
		}()
		if err != nil {
			return err
		}
		memory := owner.disclosureMemoryOf()
		var listeners []*sidecarDisclosuresSubscription
		withCurrent := self.signIn.withCurrent
		if self.review != nil {
			withCurrent = self.review.WithCurrent
		}
		if err := withCurrent(func() error {
			listeners = memory.listeners.Get()
			return nil
		}); err != nil {
			return errSidecarDisclosureSignInChanged
		}
		notifySidecarDisclosureListeners(listeners)
		return nil
	})
}

// SidecarPersonalDisclosureReview holds the signed disclosures from the app sign-in and enrollment that opened them.
type SidecarPersonalDisclosureReview struct {
	review *sidecarPersonalDisclosureReview
}

// OpenPersonalDisclosureReview reads the signed disclosures for the expected network, member and native enrollment.
// Pass the opening app's signed-in API and display locale.
func (self *Sidecar) OpenPersonalDisclosureReview(api *Api, expectedNetworkId, expectedMemberId string,
	expectedGeneration int64, locale string) (*SidecarPersonalDisclosureReview, error) {
	review, err := self.openPersonalDisclosureReview(api, expectedNetworkId, expectedMemberId, expectedGeneration, locale)
	if err != nil {
		return nil, err
	}
	return &SidecarPersonalDisclosureReview{review: review}, nil
}

// Disclosures returns this review's personal disclosure list as JSON. The locale on each row is the text shown.
func (self *SidecarPersonalDisclosureReview) Disclosures() (string, error) {
	return self.nativeReview().disclosures()
}

// OpenShown clears the local changed mark for the exact text shown by this review.
func (self *SidecarPersonalDisclosureReview) OpenShown(id string, version, revision int64, locale string) error {
	return self.nativeReview().openShown(id, version, revision, locale)
}

// AckShown records the person's confirmed acknowledgment of the exact text shown by this review.
func (self *SidecarPersonalDisclosureReview) AckShown(id string, version, revision int64, locale string) error {
	return self.nativeReview().ackShown(id, version, revision, locale)
}

func (self *SidecarPersonalDisclosureReview) nativeReview() *sidecarPersonalDisclosureReview {
	if self == nil {
		return nil
	}
	return self.review
}
