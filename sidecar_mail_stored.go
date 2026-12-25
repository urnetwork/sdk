//go:build !ios_extension && !sidecar_http && !js

package sdk

// See sidecarMailStored.
func (self *sidecarViewSignedIn) stored() (store *LocalState, networkId string, memberId string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.signedIn.store, self.person.networkId.String(), self.person.memberId.String()
}
