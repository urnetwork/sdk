//go:build !ios_extension && (sidecar_http || js)

package sdk

// The member a view's data belongs to, where no sign-in here can prove one: never signed in, so such a view shows
// nothing of a member's. A page build that can prove its enrollment adds its own (sidecar_view_member.go).
type sidecarViewNoMember struct{}

func newSidecarViewMember(owner *Sidecar, api *Api) sidecarViewMember {
	return sidecarViewNoMember{}
}

func (self sidecarViewNoMember) current() bool {
	return false
}
