//go:build !ios_extension && !sidecar_page

// Whose sign-in this is, beside whose sidecar this computer holds: a team is one network of several people, so the
// network alone says neither (sidecar's identity_member.go).

package sdk

import (
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The person a sign-in is: a member of a network.
type sidecarPerson struct {
	networkId connect.Id
	memberId  connect.Id
}

// The person byJwt names, read unverified, false where it names no network or no member.
func sidecarPersonOf(byJwt string) (sidecarPerson, bool) {
	networkId, ok := credentialNetworkId(byJwt)
	if !ok {
		return sidecarPerson{}, false
	}
	memberId, ok := sidecar.SidecarTokenMemberId(byJwt)
	if !ok {
		return sidecarPerson{}, false
	}
	return sidecarPerson{networkId: networkId, memberId: connect.Id(memberId)}, true
}

// Whether enrollment names somebody else, enrolled or not: a start over that waits for its new device names who began it.
func (self sidecarPerson) other(enrollment *sidecar.SidecarEnrollment) bool {
	return enrollment.MemberId != "" && enrollment.MemberId != self.memberId.String()
}

// Whether enrollment is this person's. One that names no member is nobody's.
func (self sidecarPerson) owns(enrollment *sidecar.SidecarEnrollment) bool {
	return enrollment.Enrolled && enrollment.MemberId != "" && self.memberId != (connect.Id{}) &&
		enrollment.MemberId == self.memberId.String()
}
