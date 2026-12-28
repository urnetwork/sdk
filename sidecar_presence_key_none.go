//go:build !ios_extension && !js && sidecar_http

package sdk

// A build with no core of its own holds no presence key: what it asks of a daemon, that computer's key signs.
func (self *Sidecar) ownPresenceId() string {
	return SidecarPresenceKeyOk
}
