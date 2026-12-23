//go:build !ios_extension && !js

// The SDK uses the core's name for each app person's instance (AN-31).

package sdk

import "github.com/urnetwork/sidecar"

// The instance name of one person in one network, for what a second process of the app keeps or reads beside the state: a
// team is one network of several people. "" unless both are named.
func SidecarInstanceForMember(networkId *Id, memberId *Id) string {
	name, _ := traceWithReturn(func() string {
		if networkId == nil || memberId == nil {
			return ""
		}
		return sidecar.SidecarInstanceForMember(sidecar.Id(networkId.id), sidecar.Id(memberId.id))
	})
	return name
}

// The network that the app of networkSpace is signed in to, and the sign-in as the core asks for it: the person it is of
// there, and the device client it holds. All zero while nobody is signed in or while the account asks for a new sign-in,
// and the person alone for a sign-in that names nobody.
func sidecarSignedInPerson(networkSpace *NetworkSpace) (networkId sidecar.Id, signIn sidecar.SidecarSignIn) {
	if networkSpace == nil || networkSpace.GetAsyncLocalState() == nil {
		return
	}
	auth, err := networkSpace.GetAsyncLocalState().GetLocalState().GetAuthStateSnapshot()
	if err != nil || auth.GetAccountSignInRequired() {
		return
	}
	if signedIn, ok := credentialNetworkId(auth.GetByJwt()); ok {
		person, _ := credentialMemberId(auth.GetByJwt())
		networkId, signIn.MemberId = sidecar.Id(signedIn), sidecar.Id(person)
		if clientNetworkId, ok := credentialNetworkId(auth.GetByClientJwt()); ok && clientNetworkId == signedIn {
			clientId, _ := parseByJwtClientId(auth.GetByClientJwt())
			signIn.ClientId = sidecar.Id(clientId)
		}
	}
	return
}
