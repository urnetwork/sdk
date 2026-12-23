//go:build !ios_extension && !js

// Apps read the committed enrollment from the local core or the desktop daemon that owns it (AN-29).

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The enrollment reply for this Sidecar as versioned JSON, including the parent when known from the mint.
// A closed handle or an unavailable enrollment read answers enrolled false with no parent or generation.
func (self *Sidecar) GetEnrollment() string {
	empty := sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}
	enrollment, err := traceWithReturn(func() sidecar.SidecarEnrollment {
		local, remote := func() (*sidecar.Sidecar, sidecarBackend) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				return nil, nil
			}
			return self.local, self.remote
		}()
		if local != nil {
			return local.Enrollment()
		}
		backend, ok := remote.(*sidecarRemoteBackend)
		if !ok {
			return empty
		}
		network, revision := backend.enrollmentSelection()
		if network == "" {
			if err := backend.refresh(self.ctx); err != nil {
				return empty
			}
			network, revision = backend.enrollmentSelection()
			if network == "" {
				return empty
			}
		}
		params := &sidecarControlNetworkParams{Network: network}
		var answer sidecar.SidecarEnrollment
		if err := backend.call(self.ctx, sidecarControlMethodEnrollment, params, false, &answer); err != nil ||
			answer.Version != sidecar.SidecarEnrollmentVersion || !answer.Enrolled || answer.Generation < 0 {
			return empty
		}
		if currentNetwork, currentRevision := backend.enrollmentSelection(); currentNetwork != network || currentRevision != revision {
			return empty
		}
		if answer.ParentClientId != "" {
			id, err := sidecar.ParseId(answer.ParentClientId)
			if err != nil || id == (sidecar.Id{}) {
				return empty
			}
			answer.ParentClientId = id.String()
		}
		return answer
	})
	if err != nil {
		enrollment = empty
	}
	encoded, _ := json.Marshal(enrollment)
	return string(encoded)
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
