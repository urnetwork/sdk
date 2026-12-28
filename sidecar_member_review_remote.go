//go:build !ios_extension && !sidecar_http && !js

package sdk

// A member's reviews on a desktop: `ur daemon` holds the review (the core's member_review_daemon.go) for the session
// the app opened it on, and this side holds its id and the app's sign-in. An act goes out only on that session and
// that sign-in, so a review never outlives a reconnect.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// What a review's refusal may carry, the same errors as from the app's own core.
var sidecarRemoteReviewErrors = []error{
	sidecar.ErrMemberReviewPersonOnly,
	sidecar.ErrMemberReviewChanged,
	sidecar.ErrMemberTeamScopeRefused,
	sidecar.ErrDisclosureChanged,
	sidecar.ErrDisclosureAckRefused,
	sidecar.ErrComputeDisclosurePolicyUnavailable,
	sidecar.ErrNetworkDisclosureRefused,
	sidecar.ErrNetworkDisclosureUncovered,
	sidecar.ErrNetworkDisclosureRowsChanged,
	sidecar.ErrNetworkDisclosureUnconfirmed,
	sidecar.ErrHarnessConfigEdit,
	sidecar.ErrHarnessConfigRefused,
	sidecar.ErrHarnessConfigUnavailable,
	sidecar.ErrHarnessConfigNoVault,
	sidecar.ErrHarnessConfigUnreadable,
	sidecar.ErrHarnessConfigTooLarge,
	sidecar.ErrHarnessConfigConflict,
	sidecar.ErrHarnessConfigShape,
	sidecar.ErrSafetyApprovalSettingsChanged,
	sidecar.ErrSafetyApprovalSettingsCommitted,
	sidecar.ErrSafetyApprovalSettingsUnconfirmed,
}

// One review the daemon holds. Safe for concurrent use.
type sidecarRemoteReview struct {
	signIn   *sidecarDisclosureSignIn
	reviewId sidecar.Id
	epoch    uint64
}

// Opens a review for signIn's enrollment. The caller sets reviewId from the reply.
func openSidecarRemoteReview(ctx context.Context, signIn *sidecarDisclosureSignIn, method string, params *sidecar.MemberReviewOpenParams, reply any) (*sidecarRemoteReview, error) {
	params.MemberReviewScope = signIn.daemon.scope()
	backend := signIn.daemon.backend
	review := &sidecarRemoteReview{signIn: signIn}
	err := backend.callBoundedWhile(ctx, backend.settings.CallTimeout, method, params, false, reply,
		func() error { return signIn.withCurrent(nil) },
		func() error {
			review.epoch = backend.channelEpoch
			return signIn.withCurrent(nil)
		})
	if err != nil {
		return nil, sidecarRemoteReviewError(err)
	}
	return review, nil
}

// Opens a disclosure review and answers its list as the app reads it.
func openSidecarRemoteDisclosures(ctx context.Context, signIn *sidecarDisclosureSignIn, method string, locale string) (*sidecarRemoteReview, string, error) {
	reply := &sidecar.MemberReviewDisclosuresReply{}
	review, err := openSidecarRemoteReview(ctx, signIn, method, &sidecar.MemberReviewOpenParams{Locale: locale}, reply)
	if err != nil {
		return nil, "", err
	}
	review.reviewId = reply.Review
	data, err := json.Marshal(reply.List)
	if err != nil {
		return nil, "", err
	}
	return review, string(data), nil
}

func sidecarRemoteReviewError(err error) error {
	return sidecarRemoteKnown(sidecarRemoteError(err), sidecarRemoteReviewErrors...)
}

// Whether the review's session and sign-in still stand. Called under the backend's call lock.
func (self *sidecarRemoteReview) standsWithLock() error {
	backend := self.signIn.daemon.backend
	if backend.channel == nil || backend.channelEpoch != self.epoch {
		return sidecar.ErrMemberReviewChanged
	}
	return self.signIn.withCurrent(nil)
}

// Asks the daemon whether the review still stands. One that ended answers ended, and an outage is its own error.
func (self *sidecarRemoteReview) current(ctx context.Context, ended error) error {
	params := &sidecar.MemberReviewParams{Network: self.signIn.daemon.network.String(), Review: self.reviewId}
	return self.read(ctx, sidecar.DaemonMethodMemberReviewCurrent, params, nil, ended)
}

// Whether the review ended for good. A busy sign-in or session withholds an answer and does not end it.
func (self *sidecarRemoteReview) ended(ctx context.Context) bool {
	params := &sidecar.MemberReviewParams{Network: self.signIn.daemon.network.String(), Review: self.reviewId}
	err := self.call(ctx, sidecar.DaemonMethodMemberReviewCurrent, params, nil)
	if sidecarRemoteRefused(err) {
		return !sidecarRemoteUnanswered(err)
	}
	return errors.Is(err, sidecar.ErrMemberReviewChanged) || errors.Is(err, errSidecarRemoteOffline) || errors.Is(err, errSidecarRemoteClosed)
}

func (self *sidecarRemoteReview) call(ctx context.Context, method string, params any, reply any) error {
	backend := self.signIn.daemon.backend
	return sidecarRemoteError(backend.callBoundedWhile(ctx, backend.settings.CallTimeout, method, params, false, reply,
		self.standsWithLock, func() error { return self.signIn.withCurrent(nil) }))
}

// Makes one read of the review. Where the review ended, or the daemon refused, it answers ended.
func (self *sidecarRemoteReview) read(ctx context.Context, method string, params any, reply any, ended error) error {
	err := self.call(ctx, method, params, reply)
	if errors.Is(err, errSidecarRemoteNoMethod) {
		return err
	}
	if errors.Is(err, errSidecarDisclosureSignInChanged) || errors.Is(err, sidecar.ErrMemberReviewChanged) {
		return ended
	}
	if sidecarRemoteRefused(err) {
		return sidecarFixedError(ended, err)
	}
	return err
}

// Another review of the same session and sign-in, which a read of this one opened.
func (self *sidecarRemoteReview) derived(reviewId sidecar.Id) *sidecarRemoteReview {
	return &sidecarRemoteReview{signIn: self.signIn, reviewId: reviewId, epoch: self.epoch}
}

// Sends an act the person confirmed on what the review showed. An act that may have reached the daemon and has no
// answer is uncertain.
func (self *sidecarRemoteReview) act(ctx context.Context, method string, params any, reply any, uncertain error) error {
	backend := self.signIn.daemon.backend
	sent := false
	err := backend.callBoundedWhile(ctx, backend.settings.CallTimeout, method, params, true, reply, func() error {
		err := self.standsWithLock()
		sent = err == nil
		return err
	}, nil)
	if err == nil {
		return nil
	}
	if sent && sidecarRemoteUnanswered(err) {
		return fmt.Errorf("%w: %w", uncertain, err)
	}
	return sidecarRemoteReviewError(err)
}

// Sends an act on the exact text shown.
func (self *sidecarRemoteReview) actShown(ctx context.Context, method string, shown sidecar.ComputeDisclosureShown, uncertain error) error {
	return self.act(ctx, method, &sidecar.MemberReviewShownParams{
		Network: self.signIn.daemon.network.String(), Review: self.reviewId,
		Id: shown.Id, Version: shown.Version, Revision: &shown.Revision, Locale: shown.Locale,
	}, nil, uncertain)
}
