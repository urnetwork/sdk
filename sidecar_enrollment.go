//go:build !ios_extension && !js

// Apps read the committed enrollment from the local core or the desktop daemon that owns it (AN-29).

package sdk

import (
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The daemon's enrollment reply is malformed, or it is for a network this handle has since left.
var errSidecarEnrollmentReply = errors.New("the daemon's enrollment reply is not for this sidecar's network")

// The enrollment reply for this Sidecar as versioned JSON, including the parent when known from the mint.
// A closed handle or an unavailable enrollment read answers enrolled false with no parent or generation.
func (self *Sidecar) GetEnrollment() string {
	enrollment, err := traceWithReturn(func() sidecar.SidecarEnrollment {
		enrollment, err := self.readEnrollment()
		if err != nil {
			return sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}
		}
		return enrollment
	})
	if err != nil {
		enrollment = sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}
	}
	encoded, _ := json.Marshal(enrollment)
	return string(encoded)
}

// The committed enrollment, or an error where it cannot be read, which is not the same as no enrollment.
func (self *Sidecar) readEnrollment() (sidecar.SidecarEnrollment, error) {
	empty := sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}
	local, remote := func() (*sidecar.Sidecar, sidecarBackend) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil, nil
		}
		return self.local, self.remote
	}()
	if local != nil {
		return local.Enrollment(), nil
	}
	backend, ok := remote.(*sidecarRemoteBackend)
	if !ok {
		return empty, sidecar.ErrSidecarClosed
	}
	network, revision := backend.enrollmentSelection()
	if network == "" {
		if err := backend.refresh(self.ctx); err != nil {
			return empty, err
		}
		network, revision = backend.enrollmentSelection()
		if network == "" {
			// the daemon answered and is on no network
			return empty, nil
		}
	}
	params := &sidecarControlNetworkParams{Network: network}
	var answer sidecar.SidecarEnrollment
	if err := backend.call(self.ctx, sidecarControlMethodEnrollment, params, false, &answer); err != nil {
		return empty, err
	}
	if answer.Version != sidecar.SidecarEnrollmentVersion || answer.Generation < 0 {
		return empty, errSidecarEnrollmentReply
	}
	if currentNetwork, currentRevision := backend.enrollmentSelection(); currentNetwork != network || currentRevision != revision {
		return empty, errSidecarEnrollmentReply
	}
	if !answer.Enrolled {
		return empty, nil
	}
	if answer.ParentClientId != "" {
		id, err := sidecar.ParseId(answer.ParentClientId)
		if err != nil || id == (sidecar.Id{}) {
			return empty, errSidecarEnrollmentReply
		}
		answer.ParentClientId = id.String()
	}
	return answer, nil
}

// The remote handle's selected network and the revision that makes it safe to use its answer.
func (self *sidecarRemoteBackend) enrollmentSelection() (string, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if network := self.followedWithLock(); network != nil && !self.closed {
		return network.String(), self.identityRevision
	}
	return "", self.identityRevision
}
