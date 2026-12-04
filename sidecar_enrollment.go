//go:build !ios_extension && !js

// Apps read the committed enrollment from the local core or the desktop daemon that owns it (AN-29).

package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The enrollment reply for this Sidecar as versioned JSON, including the parent when known.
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
		if remote == nil {
			return empty
		}
		params := &sidecarControlNetworkParams{}
		backend, _ := remote.(*sidecarRemoteBackend)
		var revision uint64
		if backend != nil {
			revision = backend.revision()
		}
		if named, ok := remote.(interface{ network() string }); ok {
			params.Network = named.network()
		}
		var answer sidecar.SidecarEnrollment
		if err := remote.call(self.ctx, sidecarControlMethodEnrollment, params, false, &answer); err != nil ||
			answer.Version != sidecar.SidecarEnrollmentVersion || !answer.Enrolled || answer.Generation < 0 {
			return empty
		}
		if backend != nil && backend.revision() != revision {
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
