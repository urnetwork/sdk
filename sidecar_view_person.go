//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_view_person.go -- the person a view of their own network is for, and
// how many admissions wait for them, for Team and for Account's rows.

// Whose view it is: the person signed in to api. Unlike other sidecar
// views it needs no enrollment, since a person administers a team from a device
// that is not one of its sidecars yet. An enrollment that begins does not end
// the view, and one that ends does.
func newSidecarViewPersonMember(owner *Sidecar, api *Api) sidecarViewMember {
	person := sidecarViewPerson{}
	if api != nil {
		person, _ = sidecarViewPersonOf(api.networkCredential())
	}
	return newSidecarViewSignedIn(api, func() (sidecarViewEnrollment, bool) {
		if enrollment, ok := sidecarViewEnrollmentOf(owner); ok && enrollment.networkId == person.networkId {
			return enrollment, true
		}
		// one of another network is what the Team's read refuses, by its name
		closed := func() bool {
			owner.stateLock.Lock()
			defer owner.stateLock.Unlock()
			return owner.closed
		}()
		return sidecarViewEnrollment{networkId: person.networkId}, !closed
	})
}

// Tells how many admissions wait for this device's signature, at once and at each
// change.
func sidecarAdmissionsWaiting(owner *Sidecar, waiting func(count int64)) Sub {
	approvals := owner.GetApprovals()
	if approvals == nil {
		return newSub(func() {})
	}
	return approvals.AddPendingListener(sidecarAdmissionsWaitingListener(waiting))
}

type sidecarAdmissionsWaitingListener func(count int64)

func (self sidecarAdmissionsWaitingListener) ApprovalsChanged(pending *SidecarApprovalList) {
	count := int64(0)
	for _, item := range pending.getAll() {
		// one signed here waits for others
		if item.Kind == SidecarApprovalKindAdmission && item.Decisions != nil && 0 < item.Decisions.Len() {
			count += 1
		}
	}
	self(count)
}
