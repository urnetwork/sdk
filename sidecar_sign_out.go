//go:build !ios_extension && !js

// This device's own Sign out (§5.6, §18.5's device list; QD-1767), apart from signing out of the account. Account
// sign-out only closes the Sidecar and keeps its state, so the device stays admitted and opens the same repos at the
// next sign-in. SignOutDevice is what the device's own row calls: it revokes the device, removes its client and wipes
// what it holds of the network.
//
// The app first calls ReviewSignOut and shows what the device would lose: each repo whose only copy is here, by its id
// and kind, which the app names from the directory, and the changes not sent yet. offer_move asks the app to offer
// that move before the confirmation, through Storage().Migrations(). SignOutDevice takes the review the person
// confirmed and refuses SIGN_OUT_CHANGED where the device would lose something else by then: review and ask again.
//
// The remote backend refuses both before anything is sent: a device signs itself out, and a daemon's own terminal
// confirms `ur logout` there.

package sdk

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The device sign-out's refusal codes, in its result's Code. Each leaves the device signed in and its files as they were.
const (
	// A remote-mode Sidecar: a device is signed out on itself.
	SidecarCodeSignOutLocalOnly = "SIGN_OUT_LOCAL_ONLY"
	// The Sidecar is not enrolled, or its key store is locked: there is no device to sign out, or unlock it first.
	SidecarCodeSignOutNotEnrolled = "SIGN_OUT_NOT_ENROLLED"
	// The network is not verified on this device yet, so what it would lose is not known: try again once it is online.
	SidecarCodeSignOutUnverified = "SIGN_OUT_UNVERIFIED"
	// What the device would lose has changed since the person saw it: review again.
	SidecarCodeSignOutChanged = "SIGN_OUT_CHANGED"
	// The sign-out is signed and has not reached the network: call again, which sends the same one.
	SidecarCodeSignOutPending = "SIGN_OUT_PENDING"
	// The Sidecar is closed or closing.
	SidecarCodeSignOutNotReady = "SIGN_OUT_NOT_READY"
	// Anything else: the call may be made again.
	SidecarCodeSignOutRetry = "SIGN_OUT_RETRY"
)

var errSidecarRemoteSignOut = errors.New("a device is signed out on the device itself")

// ReviewSignOut's answer, json in the result's Value.
type sidecarSignOutReview struct {
	SidecarId string `json:"sidecar_id"`
	// Repos no other store holds a copy of. An app shows each by its directory name.
	OnlyCopies []sidecarSignOutRepo `json:"only_copies"`
	// Changes written here that the network's store does not have yet.
	Queued int `json:"queued"`
	// The app offers to move the only copies before it asks for the confirmation.
	OfferMove bool `json:"offer_move"`
	// The shared inboxes whose keys may go with the device, none in most sign-outs: the app shows each one's notice.
	Inboxes []*sidecarTeamRevokeInbox `json:"inboxes,omitempty"`
	// What SignOutDevice takes.
	Review string `json:"review"`
}

type sidecarSignOutRepo struct {
	RepoId string `json:"repo_id"`
	Kind   string `json:"kind"`
}

// What signing this device out would lose, as json in the result's Value: sidecar_id, only_copies (each a repo_id and
// kind), queued, offer_move and review. It changes nothing.
func (self *Sidecar) ReviewSignOut(callback SidecarResultCallback) {
	self.signOutCall(callback, func(ctx context.Context, local *sidecar.Sidecar) (string, error) {
		review, err := local.ReviewLogout()
		if err != nil {
			return "", err
		}
		return sidecarSignOutReviewOf(review)
	})
}

// Signs this device out of its network, once the person has confirmed the review ReviewSignOut answered. The state
// listeners then read unenrolled. A refusal's Code is one of SidecarCodeSignOut*.
func (self *Sidecar) SignOutDevice(review string, callback SidecarResultCallback) {
	self.signOutCall(callback, func(ctx context.Context, local *sidecar.Sidecar) (string, error) {
		return "", local.LogoutReviewed(ctx, &sidecar.SidecarLogoutArgs{ReviewSha256: review, Origin: sidecar.SidecarActConfirmed})
	})
}

// Runs one sign-out call on this app's own Sidecar and answers callback once.
func (self *Sidecar) signOutCall(callback SidecarResultCallback, call func(ctx context.Context, local *sidecar.Sidecar) (string, error)) {
	trace(func() {
		local, remote := self.backends()
		go func() {
			result, err := traceWithReturnError(func() (*SidecarResult, error) {
				return self.signOut(local, remote, call), nil
			})
			if callback != nil {
				callback.Result(result, err)
			}
		}()
	})
}

// signOutCall's call on the backends it found.
func (self *Sidecar) signOut(local *sidecar.Sidecar, remote sidecarBackend, call func(ctx context.Context, local *sidecar.Sidecar) (string, error)) *SidecarResult {
	switch {
	case remote != nil:
		return &SidecarResult{Code: SidecarCodeSignOutLocalOnly, Message: errSidecarRemoteSignOut.Error()}
	case local == nil || !self.beginLocalWork():
		return sidecarSignOutResultOf("", sidecar.ErrSidecarClosed)
	}
	defer self.localWork.Done()
	// one at a time with EnrollWithDevice, which enrolls this device again
	self.enrollmentLock.Lock()
	defer self.enrollmentLock.Unlock()
	ctx, cancel := context.WithCancel(self.ctx)
	defer cancel()
	return sidecarSignOutResultOf(call(ctx, local))
}

func sidecarSignOutReviewOf(review *sidecar.SidecarLogoutReview) (string, error) {
	bound := &sidecarSignOutReview{
		SidecarId: review.SidecarId.String(), OnlyCopies: []sidecarSignOutRepo{}, Queued: review.Queued,
		OfferMove: 0 < len(review.OnlyCopies), Review: review.ReviewSha256,
	}
	for _, repo := range review.OnlyCopies {
		bound.OnlyCopies = append(bound.OnlyCopies, sidecarSignOutRepo{RepoId: repo.RepoId.String(), Kind: repo.Kind.String()})
	}
	for _, inbox := range review.Inboxes {
		bound.Inboxes = append(bound.Inboxes, sidecarTeamRevokeInboxOf(inbox))
	}
	encoded, err := json.Marshal(bound)
	return string(encoded), err
}

// The bound result of a call's answer: value, or a refusal's code with a message for a person.
func sidecarSignOutResultOf(value string, err error) *SidecarResult {
	if err == nil {
		return &SidecarResult{Ok: true, Value: value}
	}
	code := SidecarCodeSignOutRetry
	switch {
	case errors.Is(err, sidecar.ErrSidecarLogoutReviewStale):
		code = SidecarCodeSignOutChanged
	case errors.Is(err, sidecar.ErrSidecarLogoutPending):
		code = SidecarCodeSignOutPending
	case errors.Is(err, sidecar.ErrSidecarLogoutUnverified), errors.Is(err, sidecar.ErrSidecarActNoAuthority):
		code = SidecarCodeSignOutUnverified
	case errors.Is(err, sidecar.ErrSidecarDevicesPrecondition), errors.Is(err, sidecar.ErrSidecarNoIdentity),
		errors.Is(err, sidecar.ErrSidecarStoreLocked):
		code = SidecarCodeSignOutNotEnrolled
	case errors.Is(err, sidecar.ErrSidecarClosed):
		code = SidecarCodeSignOutNotReady
	}
	return &SidecarResult{Code: code, Message: err.Error()}
}
