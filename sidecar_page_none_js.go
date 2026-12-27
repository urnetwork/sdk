//go:build !ios_extension && js && !sidecar_page

package sdk

// Nothing of the page's Worker (sidecar_page_js.go) is in sdk.wasm.
type sidecarPageCore struct{}

// The daemon's state (§18.5's State): offline while the port or the daemon is gone, and unenrolled once closed.
func (self *Sidecar) GetState() string {
	if self.ctx.Err() != nil {
		return sidecarRemoteStateUnenrolled
	}
	state, _ := self.remote.state()
	return state
}

// The state's reason, empty where the state has none.
func (self *Sidecar) GetStateReason() string {
	if self.ctx.Err() != nil {
		return ""
	}
	_, reason := self.remote.state()
	return reason
}

// The daemon's sidecar_id, nil before it has one.
func (self *Sidecar) GetSidecarId() *Id {
	return self.remote.sidecarId()
}
