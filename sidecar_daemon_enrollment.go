//go:build !ios_extension && !js && !sidecar_http

package sdk

// The enrollment of the daemon a remote-mode Sidecar is attached to, as its last status named it: what an app's review
// or read is opened for, and checked against before and after each call.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

type sidecarDaemonEnrollment struct {
	backend                  *sidecarRemoteBackend
	network, member, sidecar sidecar.Id
	revision                 uint64
	generation               int64
	// whether the app knew a whole enrollment on network when it took this one
	known bool
}

// The daemon's enrollment moved on between the app's look at it and its answer.
var errSidecarDaemonEnrollmentChanged = errors.New("the daemon's enrollment changed while it was asked")

// The enrollment on network of a call for member, and whether network is the one the app follows.
func sidecarDaemonEnrollmentOf(backend *sidecarRemoteBackend, network sidecar.Id, member sidecar.Id) (*sidecarDaemonEnrollment, bool) {
	backend.stateLock.Lock()
	defer backend.stateLock.Unlock()
	enrollment := &sidecarDaemonEnrollment{
		backend: backend, network: network, member: member,
		revision: backend.identityRevision, generation: backend.status.generation,
	}
	if sidecarId := backend.status.sidecarId; sidecarId != nil {
		enrollment.sidecar = sidecar.Id(sidecarId.id)
	}
	enrollment.known = enrollment.standsWithLock()
	selected := backend.followedWithLock()
	return enrollment, selected != nil && sidecar.Id(selected.id) == network
}

// Whether the daemon still has this enrollment, without waiting on any SDK lock.
func (self *sidecarDaemonEnrollment) Current() bool {
	backend := self.backend
	if !backend.stateLock.TryLock() {
		return false
	}
	defer backend.stateLock.Unlock()
	return backend.identityRevision == self.revision && self.standsWithLock()
}

// Whether the daemon still has this enrollment, by its own ids alone: a connection that came or went since changes
// nothing here. Waits for the backend's lock, so its caller holds no SDK lock.
func (self *sidecarDaemonEnrollment) stands() bool {
	self.backend.stateLock.Lock()
	defer self.backend.stateLock.Unlock()
	return self.standsWithLock()
}

// Whether the backend's status names this enrollment. Runs under the backend's stateLock.
func (self *sidecarDaemonEnrollment) standsWithLock() bool {
	selected, status := self.backend.followedWithLock(), self.backend.status
	return !self.backend.closed && selected != nil &&
		sidecar.Id(selected.id) == self.network && self.sidecar != (sidecar.Id{}) && status.sidecarId != nil &&
		sidecar.Id(status.sidecarId.id) == self.sidecar && self.generation > 0 && self.generation == status.generation &&
		(status.state == sidecarRemoteStateOnline || status.state == sidecarRemoteStateOffline)
}

// Whether the daemon says that its sidecar is this member's: a team is one network of several people, and the app may be
// another one's than the daemon. ErrMemberTeamScopeRefused where it is another member's, and an error too where the
// daemon is no longer at this enrollment. False where the daemon names nobody, as an older one does, or this app knew
// no enrollment of it.
func (self *sidecarDaemonEnrollment) ownedByMember(ctx context.Context) (bool, error) {
	var answer struct {
		sidecar.SidecarEnrollment
		MemberId string `json:"member_id"`
	}
	params := &sidecarControlNetworkParams{Network: self.network.String()}
	err := sidecarRemoteCall(ctx, self.backend, sidecarControlMethodEnrollment, params, false, &answer)
	if errors.Is(err, errSidecarRemoteNoMethod) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	memberId, err := sidecar.ParseId(answer.MemberId)
	if answer.Version != sidecar.SidecarEnrollmentVersion || !answer.Enrolled || err != nil || memberId == (sidecar.Id{}) {
		return false, nil
	}
	if memberId != self.member {
		return false, sidecar.ErrMemberTeamScopeRefused
	}
	if !self.known {
		return false, nil
	}
	if answer.Generation != self.generation || !self.stands() {
		return false, errSidecarDaemonEnrollmentChanged
	}
	return true, nil
}

// The enrollment as the daemon's methods take it.
func (self *sidecarDaemonEnrollment) scope() sidecar.MemberReviewScope {
	return sidecar.MemberReviewScope{
		Network: self.network.String(), SidecarId: self.sidecar, Generation: self.generation, MemberId: self.member,
	}
}
