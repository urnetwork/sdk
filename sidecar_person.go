//go:build !ios_extension && !sidecar_page

// Whose sign-in this is, beside whose sidecar this computer holds: a team is one network of several people, so the
// network alone says neither (sidecar's identity_member.go).

package sdk

import "github.com/urnetwork/connect"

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
	memberId, ok := credentialMemberId(byJwt)
	if !ok {
		return sidecarPerson{}, false
	}
	return sidecarPerson{networkId: networkId, memberId: memberId}, true
}
