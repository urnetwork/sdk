//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import "sync"

// The member a view's data belongs to in ur.io's page Worker: the one the
// Worker's own core is enrolled as. The page's sign-in opened that core for its
// network, and the Worker has no Api to ask. Safe for concurrent use.
type sidecarViewPageMember struct {
	owner *Sidecar

	stateLock  sync.Mutex
	left       bool
	enrollment sidecarViewEnrollment
}

// The member of owner's enrollment now. api is not used, and may be nil.
func newSidecarViewMember(owner *Sidecar, api *Api) sidecarViewMember {
	enrollment, enrolled := sidecarViewEnrollmentOf(owner)
	return &sidecarViewPageMember{
		owner:      owner,
		left:       !enrolled,
		enrollment: enrollment,
	}
}

// Whether the Worker has the same enrollment still. Once it has not, it never
// is again.
func (self *sidecarViewPageMember) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.left {
		enrollment, enrolled := sidecarViewEnrollmentOf(self.owner)
		self.left = !enrolled || !self.enrollment.is(&enrollment)
	}
	return !self.left
}
