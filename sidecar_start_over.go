//go:build !ios_extension && !js

// StartOverAsNewDevice (QD-1764; §5.9's D-CORE-15 Absent row, §5.6 and §7.9; DESIGN-SECOND-PASS entry 23, item 1):
// the call an app's start-over screen makes once the person has confirmed it, after the screen said that the old
// device's data on this phone is lost, that the old device stays listed until it is revoked and that this phone
// starts fresh, and after it offered the recovery code first. The screen is the app's; this file binds only the call.
//
// The core does the work (sidecar/identity_start_over.go). It refuses unless this Sidecar's network lost its
// keychain while the instance stayed open and is the signed-in person's own, for a team is one network of several people;
// moves the old sealed files out of the live network, keeps them until that person's new enrollment commits and then
// removes them, and never revokes the old device. The answer's Value is
// the old device's sidecar_id, for "Revoke the old device" on another of the person's devices. The state listeners
// then read unenrolled with no reason, and EnrollWithDevice enrolls this phone as a new device of the same network.
//
// The call is the person's confirmed act in the app's UI (D-CORE-13), so the core gets SidecarActConfirmed with no
// harness ancestor, as the sdk's other confirmed acts do. Where the keys that were lost are ur daemon's, the daemon does
// the same work for the same person (sidecar_keys_lost_daemon.go).

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// A start over's refusal codes, in its result's Code.
const (
	// Not answered any more: a remote-mode Sidecar starts over through its daemon.
	SidecarCodeStartOverLocalOnly = "START_OVER_LOCAL_ONLY"
	// Nothing was lost: the network's keychain opens, or the Sidecar was never enrolled.
	SidecarCodeStartOverNothingLost = "START_OVER_NOTHING_LOST"
	// The key store is locked: unlock it first, which may find the keychain after all.
	SidecarCodeStartOverLocked = "START_OVER_LOCKED"
	// The instance's store failed; starting over would not mend it.
	SidecarCodeStartOverStoreFailed = "START_OVER_STORE_FAILED"
	// The whole instance's key store is lost, a case start over does not cover (§5.9's whole-instance rule).
	SidecarCodeStartOverInstanceLost = "START_OVER_INSTANCE_LOST"
	// This device was revoked: a revoked device does not start over.
	SidecarCodeStartOverRevoked = "START_OVER_REVOKED"
	// The core refused the act's origin. An app's confirmed call never meets it.
	SidecarCodeStartOverRefused = "START_OVER_REFUSED"
	// The Sidecar is closed or closing, or nobody is signed in.
	SidecarCodeStartOverNotReady = "START_OVER_NOT_READY"
	// Anything else: nothing was started over, and the call may be made again.
	SidecarCodeStartOverRetry = "START_OVER_RETRY"
)

// Starts this phone over as a new device of its network, once the person has confirmed the start-over screen. The
// result's Value is the old device's sidecar_id, which another of the person's devices may revoke; this call never
// revokes it. A refusal's Code is one of SidecarCodeStartOver*, or SidecarErrorOtherMember where the lost sidecar is
// another member's than the one signed in, and nothing was changed.
func (self *Sidecar) StartOverAsNewDevice(callback SidecarResultCallback) {
	trace(func() {
		local, remote := self.backends()
		go func() {
			result, err := traceWithReturnError(func() (*SidecarResult, error) {
				return self.startOverAsNewDevice(local, remote), nil
			})
			if callback != nil {
				callback.Result(result, err)
			}
		}()
	})
}

// StartOverAsNewDevice on the backends the call found.
func (self *Sidecar) startOverAsNewDevice(local *sidecar.Sidecar, remote sidecarBackend) *SidecarResult {
	switch {
	case remote != nil:
		return sidecarStartOverResultOf(sidecarStartOverOverDaemon(self.ctx, remote, self.signedInMember))
	case local == nil:
		return sidecarStartOverResultOf(nil, sidecar.ErrSidecarClosed)
	}
	if !self.beginLocalWork() {
		return sidecarStartOverResultOf(nil, sidecar.ErrSidecarClosed)
	}
	defer self.localWork.Done()
	// one at a time with EnrollWithDevice, whose enrollment the start over makes room for
	self.enrollmentLock.Lock()
	defer self.enrollmentLock.Unlock()
	ctx, cancel := context.WithCancel(self.ctx)
	defer cancel()
	_, signIn := sidecarSignedInPerson(self.networkSpace)
	started, err := local.StartOverAsNewDevice(ctx, signIn, sidecar.SidecarActConfirmed, false)
	return sidecarStartOverResultOf(started, err)
}

// The bound result of the core's answer: the old device's sidecar_id, or a refusal's code with a message for a person.
func sidecarStartOverResultOf(started *sidecar.SidecarStartOverResult, err error) *SidecarResult {
	if err == nil && started != nil {
		return &SidecarResult{Ok: true, Value: started.OldSidecarId.String()}
	}
	code := SidecarCodeStartOverRetry
	switch {
	case err == nil:
		err = errors.New("the core answered no start over")
	case errors.Is(err, sidecar.ErrSidecarOtherMember):
		code = SidecarErrorOtherMember
	case errors.Is(err, errSidecarRemoteNoMethod):
		code = SidecarErrorUnsupported
	case errors.Is(err, sidecar.ErrSidecarStartOverNothingLost):
		code = SidecarCodeStartOverNothingLost
	case errors.Is(err, sidecar.ErrSidecarStoreLocked):
		code = SidecarCodeStartOverLocked
	case errors.Is(err, sidecar.ErrSidecarStoreFailed):
		code = SidecarCodeStartOverStoreFailed
	case errors.Is(err, sidecar.ErrSidecarKeystoreLost):
		code = SidecarCodeStartOverInstanceLost
	case errors.Is(err, sidecar.ErrSidecarRevoked):
		code = SidecarCodeStartOverRevoked
	case errors.Is(err, sidecar.ErrSidecarActMode):
		code = SidecarCodeStartOverRefused
	case errors.Is(err, sidecar.ErrSidecarClosed), errors.Is(err, sidecar.ErrSidecarNoIdentity):
		// nobody signed in to the app is no one's lost device either
		code = SidecarCodeStartOverNotReady
	}
	return &SidecarResult{Code: code, Message: err.Error()}
}

// The network a local host's store names: the instance's first recorded network, as one network a Sidecar until
// several networks land (CORE-M6-01), else one that started over and still waits for its new device. Networks no
// longer lists a network once it started over, and a host that named none could not enroll its replacement
// (ErrSidecarStartOverPending), so a restart between the start over and the enrollment would leave the app stuck.
func sidecarHostNetworkId(instance *sidecar.SidecarInstance) *sidecar.Id {
	if records := instance.Networks(); 0 < len(records) {
		return &records[0].NetworkId
	}
	if pending := instance.PendingStartOverNetworks(); 0 < len(pending) {
		return &pending[0].NetworkId
	}
	return nil
}
