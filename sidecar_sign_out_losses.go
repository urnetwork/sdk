//go:build !ios_extension && !js

package sdk

// sidecar_sign_out_losses.go -- what this device's sign-out takes along beside the storage it asks about: the keys of
// shared inboxes and of the Team's record that nobody else is known to hold, the only copies here, and changes that still
// wait to be sent (the core's identity_logout_review.go). The core signs out only by the review the person was shown, or
// by none where the device can't tell what it would lose. A review that changed is made again: where it takes no more than
// the person agreed to, as once a waiting change was sent, the sign-out goes on by it, and else they are asked again.

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

const (
	// how often a sign-out is asked for while what it would take changes under it
	sidecarSignOutTryCount = 3
	// How long changes written since the person agreed get to be sent before they are asked about: a device in use always
	// has one on its way.
	sidecarSignOutSendTimeout = 5 * time.Second
	sidecarSignOutSendPoll    = 250 * time.Millisecond
)

// Immutable.
type sidecarSignOutLosses struct {
	// names the review to the sign-out, "" where the device can't tell what it would lose
	review string
	// changes written here wait to be sent
	waiting bool
	// the repos that nobody else has a copy of
	repoIds []string
	inboxes sidecarInboxKeysLosses
}

// Of a Sidecar in this app.
func readSidecarSignOutLosses(core *sidecar.Sidecar) (*sidecarSignOutLosses, error) {
	review, err := core.ReviewLogout()
	if errors.Is(err, sidecar.ErrSidecarDevicesPrecondition) || errors.Is(err, sidecar.ErrSidecarActNoAuthority) {
		return &sidecarSignOutLosses{}, nil
	}
	if err != nil {
		return nil, err
	}
	losses := &sidecarSignOutLosses{review: review.ReviewSha256, waiting: 0 < review.Queued}
	for _, repo := range review.OnlyCopies {
		losses.repoIds = append(losses.repoIds, repo.RepoId.String())
	}
	inboxes := []*sidecarTeamRevokeInbox{}
	for _, inbox := range review.Inboxes {
		inboxes = append(inboxes, sidecarTeamRevokeInboxOf(inbox))
	}
	losses.inboxes = sidecarInboxKeysLossesOf(inboxes)
	return losses, nil
}

// logout.review's answer.
type sidecarControlLogoutReviewReply struct {
	OnlyCopies []struct {
		RepoId string `json:"repo_id"`
	} `json:"only_copies"`
	Queued       int                       `json:"queued"`
	InboxRows    []*sidecarTeamRevokeInbox `json:"inbox_rows"`
	ReviewSha256 string                    `json:"review_sha256"`
}

func (self *sidecarControlLogoutReviewReply) losses() *sidecarSignOutLosses {
	losses := &sidecarSignOutLosses{review: self.ReviewSha256, waiting: 0 < self.Queued, inboxes: sidecarInboxKeysLossesOf(self.InboxRows)}
	for _, repo := range self.OnlyCopies {
		losses.repoIds = append(losses.repoIds, repo.RepoId)
	}
	return losses
}

// Whether the device can tell that it takes nothing along.
func (self *sidecarSignOutLosses) none() bool {
	return self != nil && self.review != "" && !self.waiting && len(self.repoIds) == 0 && len(self.inboxes) == 0
}

// Whether it takes along no more than shown, which the person agreed to.
func (self *sidecarSignOutLosses) within(shown *sidecarSignOutLosses) bool {
	return (self.review != "" || shown.review == "") && !self.sending(shown) && self.inboxes.within(shown.inboxes) &&
		!slices.ContainsFunc(self.repoIds, func(repoId string) bool { return !slices.Contains(shown.repoIds, repoId) })
}

// Whether changes wait where none did.
func (self *sidecarSignOutLosses) sending(shown *sidecarSignOutLosses) bool {
	return self.waiting && !shown.waiting
}

// Signs out by shown, which the person agreed to, nil where nothing was read: signOut asks for it by a review, and read
// makes a new one. SidecarSignOutChanged where the device would lose something more by now.
func sidecarSignOutAsShown(
	ctx context.Context,
	shown *sidecarSignOutLosses,
	read func(ctx context.Context) (*sidecarSignOutLosses, error),
	signOut func(ctx context.Context, review string) (*SidecarResult, error),
) (*SidecarResult, error) {
	if shown == nil {
		shown = &sidecarSignOutLosses{}
	}
	review := shown.review
	for tryCount := 1; ; tryCount += 1 {
		result, err := signOut(ctx, review)
		if err != nil || result == nil || result.Code != SidecarSignOutChanged || sidecarSignOutTryCount <= tryCount {
			return result, err
		}
		losses, err := sidecarSignOutLossesSent(ctx, shown, read)
		if err != nil {
			return nil, err
		}
		if !losses.within(shown) {
			return result, nil
		}
		review = losses.review
	}
}

// What read says once the changes written since shown were sent, or their time is up.
func sidecarSignOutLossesSent(ctx context.Context, shown *sidecarSignOutLosses, read func(ctx context.Context) (*sidecarSignOutLosses, error)) (*sidecarSignOutLosses, error) {
	for end := time.Now().Add(sidecarSignOutSendTimeout); ; {
		losses, err := read(ctx)
		if err != nil || !losses.sending(shown) || !time.Now().Before(end) {
			return losses, err
		}
		if err := sidecarViewWait(ctx, sidecarSignOutSendPoll); err != nil {
			return nil, err
		}
	}
}
