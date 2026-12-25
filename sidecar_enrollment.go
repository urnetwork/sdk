//go:build !ios_extension && !js

// Apps read the committed enrollment from the local core or the desktop daemon that owns it (AN-29).

package sdk

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The enrollment reply for this Sidecar as versioned JSON, including the parent when known from the mint.
// A closed handle or an unavailable enrollment read answers enrolled false with no parent or generation. member_id says
// whose it is wherever that is known, enrolled or not.
func (self *Sidecar) GetEnrollment() string {
	enrollment, _ := self.readEnrollment()
	encoded, _ := json.Marshal(enrollment)
	return string(encoded)
}

// The enrollment, and whether it was read: one that was not says nothing of whose sidecar this is.
func (self *Sidecar) readEnrollment() (sidecar.SidecarEnrollment, bool) {
	return self.readEnrollmentIn(self.ctx)
}

// readEnrollment within ctx, whose quiet it keeps (sidecarQuiet).
func (self *Sidecar) readEnrollmentIn(ctx context.Context) (sidecar.SidecarEnrollment, bool) {
	empty := sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion}
	read := false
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
			read = true
			return local.Enrollment()
		}
		backend, ok := remote.(*sidecarRemoteBackend)
		if !ok {
			return empty
		}
		network, revision := backend.enrollmentSelection()
		if network == "" {
			if err := backend.refresh(ctx); err != nil {
				return empty
			}
			network, revision = backend.enrollmentSelection()
			if network == "" {
				return empty
			}
		}
		params := &sidecarControlNetworkParams{Network: network}
		var answer sidecar.SidecarEnrollment
		if err := backend.call(ctx, sidecarControlMethodEnrollment, params, false, &answer); err != nil ||
			answer.Version != sidecar.SidecarEnrollmentVersion || answer.Generation < 0 {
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
		if answer.MemberId != "" {
			id, err := sidecar.ParseId(answer.MemberId)
			if err != nil || id == (sidecar.Id{}) {
				return empty
			}
			answer.MemberId = id.String()
		}
		read = true
		if !answer.Enrolled {
			// a start over that waits for its new device is still somebody's
			return sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion, MemberId: answer.MemberId}
		}
		return answer
	})
	if err != nil {
		return empty, false
	}
	return enrollment, read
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
