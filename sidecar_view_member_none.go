//go:build !ios_extension && (sidecar_http || (js && !sidecar_page))

package sdk

// The member a view's data belongs to, where no sign-in here can prove one: never signed in, so such a view shows
// nothing of a member's. The page Worker proves its own (sidecar_view_member_page_js.go).
type sidecarViewNoMember struct{}

func newSidecarViewMember(owner *Sidecar, api *Api) sidecarViewMember {
	return sidecarViewNoMember{}
}

func newSidecarViewRemovedMember(owner *Sidecar, api *Api) sidecarViewMember {
	return sidecarViewNoMember{}
}

func (self sidecarViewNoMember) current() bool {
	return false
}
