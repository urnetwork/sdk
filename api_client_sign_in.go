//go:build !sidecar_page

package sdk

// Who is signed in where the space keeps no sign-in to the account over a restart (api_account_sign_in.go): the person
// whose client this device is. What shows or uses what the device already holds goes by that person, whether or not
// the account's sign-in is held as well, so it stays as it was when that one comes, is renewed or is refused. What
// administers the network or the account carries the account's sign-in itself (networkCredential), and has none
// without it.
//
// A space that stores the account's sign-in has no such person: there the account's sign-in says who is signed in.

// This device's client as a sign-in. Guarded by the Api's mutex.
type apiClientSignIn struct {
	// the client's token, whose claims name the person; "" for none
	byJwt string
	store *LocalState
	// moves as the sign-in ends and as another person's takes its place, and stays through a renewal
	generation uint64
}

// Who is signed in to an Api, and what tells that it is still so.
type apiSignedIn struct {
	byJwt      string
	store      *LocalState
	generation uint64
	byClient   bool
}

// Follows the client that a device or a start installs. Callers hold mutex, and the store's lock where there is one.
func (self *Api) keepClientSignInWithLock(localState *LocalState, clientByJwt string) {
	if localState == nil || !localState.sessionOnlyNetworkCredential() || !credentialNamesClient(clientByJwt) {
		self.endClientSignInWithLock()
		return
	}
	kept := &self.clientSignIn
	if kept.store != localState || !samePerson(kept.byJwt, clientByJwt) {
		kept.generation += 1
	}
	kept.store = localState
	kept.byJwt = clientByJwt
}

// Callers hold mutex.
func (self *Api) endClientSignInWithLock() {
	if self.clientSignIn.byJwt != "" {
		self.clientSignIn = apiClientSignIn{generation: self.clientSignIn.generation + 1}
	}
}

// Whether both credentials name one person in one network, unverified. One that names nobody is nobody's.
func samePerson(a string, b string) bool {
	aNetworkId, aNetworkOk := credentialNetworkId(a)
	bNetworkId, bNetworkOk := credentialNetworkId(b)
	aMemberId, aMemberOk := credentialMemberId(a)
	bMemberId, bMemberOk := credentialMemberId(b)
	return aNetworkOk && bNetworkOk && aMemberOk && bMemberOk && aNetworkId == bNetworkId && aMemberId == bMemberId
}

// Callers hold mutex.
func (self *Api) signedInWithLock() apiSignedIn {
	if client := self.clientSignIn; client.byJwt != "" {
		return apiSignedIn{byJwt: client.byJwt, store: client.store, generation: client.generation, byClient: true}
	}
	return apiSignedIn{byJwt: self.networkByJwt, store: self.networkByJwtStore, generation: self.networkByJwtGeneration}
}

func (self *Api) signedIn() apiSignedIn {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.signedInWithLock()
}

// Whether other is the same sign-in, under a renewed credential too.
func (self apiSignedIn) is(other apiSignedIn) bool {
	return self.byClient == other.byClient && self.generation == other.generation && self.store == other.store
}
