//go:build !ios_extension && sidecar_http && !js

package sdk

// The Outbox where no sign-in can prove its member (sidecar_view_member_none.go):
// it takes nothing.
func (self *Sidecar) mailOutboxOf(api *Api, source sidecarMailOutboxSource) *sidecarMailOutbox {
	return newSidecarMailOutbox(self.ctx, newSidecarViewMember(self, api), defaultSidecarMailOutboxSettings())
}

func sidecarMailListenSending(changed func()) func() {
	return func() {}
}

func sidecarMailSending(owner *Sidecar) bool {
	return false
}
