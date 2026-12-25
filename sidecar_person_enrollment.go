//go:build !ios_extension && !js

package sdk

// sidecar_person_enrollment.go -- whose enrollment a computer's sidecar holds, beside the person who signs in here
// (sidecar_person.go).

import (
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Whether enrollment names somebody else, enrolled or not: a start over that waits for its new device names who began it.
func (self sidecarPerson) other(enrollment *sidecar.SidecarEnrollment) bool {
	return enrollment.MemberId != "" && enrollment.MemberId != self.memberId.String()
}

// Whether enrollment is this person's. One that names no member is nobody's.
func (self sidecarPerson) owns(enrollment *sidecar.SidecarEnrollment) bool {
	return enrollment.Enrolled && enrollment.MemberId != "" && self.memberId != (connect.Id{}) &&
		enrollment.MemberId == self.memberId.String()
}
