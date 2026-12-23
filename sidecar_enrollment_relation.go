//go:build !ios_extension && !js

// An app may show a sidecar's data only to the sign-in it is enrolled under. This answers that in one word, so no
// app reads the enrollment's json or the token to decide it.

package sdk

import (
	"github.com/urnetwork/sidecar"
)

const (
	// Nothing is enrolled.
	SidecarEnrollmentNone string = "none"
	// Enrolled as a child of the device's current client.
	SidecarEnrollmentThis string = "this"
	// Enrolled under another client, or one the record does not name: an earlier sign-in, which may be another
	// person of the network or, on a daemon, another network.
	SidecarEnrollmentOther string = "other"
	// It cannot be read: a closed Sidecar, a daemon that does not answer, or a device with no client token.
	SidecarEnrollmentUnknown string = "unknown"
)

// Whose child this Sidecar is enrolled as, next to device's client: one of the SidecarEnrollment names. On the remote
// backend it asks the daemon, so call it off the main thread.
func (self *Sidecar) GetEnrollmentRelation(device Device) string {
	relation, err := traceWithReturn(func() string {
		if device == nil {
			return SidecarEnrollmentUnknown
		}
		deviceApi := device.GetApi()
		if deviceApi == nil {
			return SidecarEnrollmentUnknown
		}
		parentClientId, err := sidecarDeviceParent(deviceApi.GetByJwt())
		if err != nil {
			return SidecarEnrollmentUnknown
		}
		enrollment, err := self.readEnrollment()
		switch {
		case err != nil:
			return SidecarEnrollmentUnknown
		case !enrollment.Enrolled:
			return SidecarEnrollmentNone
		case enrollment.ParentClientId == sidecar.Id(parentClientId).String():
			return SidecarEnrollmentThis
		default:
			return SidecarEnrollmentOther
		}
	})
	if err != nil {
		return SidecarEnrollmentUnknown
	}
	return relation
}
