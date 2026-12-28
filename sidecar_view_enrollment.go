//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_view_enrollment.go -- this device's enrollment, which a view's member
// belongs to (sidecar_view_member.go, sidecar_view_member_page_js.go).

import "github.com/urnetwork/sidecar"

// One enrollment of this device. A daemon's sidecar and generation are zero until it has said them.
type sidecarViewEnrollment struct {
	networkId  sidecar.Id
	sidecarId  sidecar.Id
	clientId   sidecar.Id
	generation int64
}

// Whether later is this enrollment still, as far as each has been said.
func (self *sidecarViewEnrollment) is(later *sidecarViewEnrollment) bool {
	return self.networkId == later.networkId &&
		(self.sidecarId == (sidecar.Id{}) || self.sidecarId == later.sidecarId) &&
		(self.clientId == (sidecar.Id{}) || self.clientId == later.clientId) &&
		(self.generation == 0 || self.generation == later.generation)
}

// The enrollment of owner's device, on its core or as its daemon says; false once closed, and while it is locked,
// revoked or not enrolled. One that the idle time alone locked is enrolled still: what is shown stays, and the next use
// opens it (sidecar_use.go).
func sidecarViewEnrollmentOf(owner *Sidecar) (sidecarViewEnrollment, bool) {
	return sidecarViewEnrollmentIn(owner, false)
}

// The enrollment that owner's device had in the network it is out of, whose storage it may still keep
// (sidecar_storage_signed_out.go): it was removed, or our servers refuse it and its own log can't say why, as after another
// device went on with its storage. False for every other device.
func sidecarViewRemovedEnrollmentOf(owner *Sidecar) (sidecarViewEnrollment, bool) {
	return sidecarViewEnrollmentIn(owner, true)
}

func sidecarViewEnrollmentIn(owner *Sidecar, removed bool) (sidecarViewEnrollment, bool) {
	if owner == nil {
		return sidecarViewEnrollment{}, false
	}
	local, remote := owner.viewBackends()
	closed := func() bool {
		owner.stateLock.Lock()
		defer owner.stateLock.Unlock()
		return owner.closed
	}()
	if closed {
		return sidecarViewEnrollment{}, false
	}
	switch {
	case local != nil:
		status, identity := local.Status(), local.Identity()
		if removed {
			return sidecarViewIdentityEnrollmentOf(identity, status.State == sidecar.SidecarStateRevoked || status.State == sidecar.SidecarStateUnenrolled)
		}
		return sidecarViewLocalEnrollmentOf(status, identity)
	case remote != nil:
		state, _ := remote.state()
		networkId, err := sidecar.ParseId(sidecarBackendNetwork(remote))
		if err != nil {
			return sidecarViewEnrollment{}, false
		}
		enrollment := sidecarViewEnrollment{networkId: networkId, generation: remote.generation()}
		if sidecarId := remote.sidecarId(); sidecarId != nil {
			enrollment.sidecarId = sidecar.Id(sidecarId.id)
		}
		if removed {
			return enrollment, enrollment.sidecarId != (sidecar.Id{}) && (state == sidecarRemoteStateRevoked || state == sidecarRemoteStateUnenrolled)
		}
		return enrollment, state == sidecarRemoteStateOnline || state == sidecarRemoteStateOffline
	}
	return sidecarViewEnrollment{}, false
}

func sidecarViewLocalEnrollmentOf(status sidecar.SidecarStatus, identity *sidecar.SidecarIdentity) (sidecarViewEnrollment, bool) {
	open := status.State == sidecar.SidecarStateOnline || status.State == sidecar.SidecarStateOffline
	return sidecarViewIdentityEnrollmentOf(identity, open || status.IdleLocked)
}

func sidecarViewIdentityEnrollmentOf(identity *sidecar.SidecarIdentity, stands bool) (sidecarViewEnrollment, bool) {
	if identity == nil || !stands {
		return sidecarViewEnrollment{}, false
	}
	return sidecarViewEnrollment{
		networkId:  identity.NetworkId,
		sidecarId:  identity.SidecarId,
		clientId:   identity.ClientId,
		generation: identity.Generation,
	}, true
}
