//go:build !ios_extension && !js

// A start over taken back (§5.9, owner decision 1175): this device was started over by mistake, or its recovery code turned
// up afterwards, and the old device comes back with its keys and files. The core keeps the old device's files until
// another device or an admin lets the new one in, and holds the rules (sidecar/identity_start_over_back.go).
//
//	what is kept  GetKeptDevices, and on a desktop SidecarDaemonSnapshot.TakeBackCode, TakeBackPass and TakeBackOpens, which
//	              are there while no Sidecar is attached too
//	the act       the person's own, with the old device's recovery code or the pass it had. The new device, where it has a
//	              storage of its own, is kept in its turn with its keys and that storage (SetAside): the two aren't put
//	              together, and its person goes back to it by their yes alone (owner decision 1245)
//	after it      the network opens again as the old device, in another Sidecar: SidecarAppHost's next session, or
//	              SidecarDaemon's next Generation
//
// Over ur daemon the daemon does the same for the same person (sidecar_keys_lost_daemon.go), with the same codes.

package sdk

import (
	"bytes"
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The refusals of a take back beside those of a recovery code (SidecarCodeRecoveryWords, SidecarCodeRecoveryChecksum,
// SidecarCodeRecoveryTooMany for either secret, SidecarCodeRecoveryUnlock*) and those of a start over: LOCKED,
// STORE_FAILED, REFUSED, NOT_READY, and RETRY, also while the network's server can't be reached. Each of them leaves the
// new device in place.
const (
	// Nothing is kept here: nothing was started over, or the old device is back already.
	SidecarCodeTakeBackNothingKept = "TAKE_BACK_NOTHING_KEPT"
	// The new device was let in, so the start over stands.
	SidecarCodeTakeBackAdmitted = "TAKE_BACK_ADMITTED"
	// Whether it was let in, or has stored anything, can't be told now: the call may be made again once the device is
	// online.
	SidecarCodeTakeBackUnchecked = "TAKE_BACK_UNCHECKED"
	// The new device has cloud computers or servers that nothing could stop once it is gone: the person removes them first.
	SidecarCodeTakeBackMachines = "TAKE_BACK_MACHINES"
	// Others use the storage of the device in place: the person removes them first.
	SidecarCodeTakeBackShared = "TAKE_BACK_SHARED"
	// This one opens only with its recovery code or the pass it had.
	SidecarCodeTakeBackNeedsSecret = "TAKE_BACK_NEEDS_SECRET"
	// The old device was revoked meanwhile.
	SidecarCodeTakeBackRevoked = "TAKE_BACK_REVOKED"
	// The pass is not the one the old device had, or that one is another member's.
	SidecarCodeTakeBackWrongPass = "TAKE_BACK_WRONG_PASS"
	// The old device had no pass: only its recovery code opens it.
	SidecarCodeTakeBackNoPass = "TAKE_BACK_NO_PASS"
)

// A device of this network that is kept here beside the one in place.
type SidecarKeptDevice struct {
	SidecarId string `json:"sidecar_id"`
	// when it left its place
	RetainedAtMillis int64 `json:"retained_at_millis"`
	// what brings it back: its code, its pass, or the person's yes alone. One of the three at least
	CodeOpens bool `json:"code_opens"`
	PassOpens bool `json:"pass_opens"`
	Opens     bool `json:"opens"`
	// its keys were never lost: the person left it to go back to an older one
	SetAside bool `json:"set_aside"`
}

type SidecarKeptDeviceList struct {
	exportedList[*SidecarKeptDevice]
}

func NewSidecarKeptDeviceList() *SidecarKeptDeviceList {
	return &SidecarKeptDeviceList{exportedList: *newExportedList[*SidecarKeptDevice]()}
}

// The old devices that a start over of this network kept here and that can still come back, the newest first. Never nil,
// and empty where they can't be read. It reads the state directory or asks ur, so not on an app's main thread.
func (self *Sidecar) GetKeptDevices() *SidecarKeptDeviceList {
	list := NewSidecarKeptDeviceList()
	trace(func() {
		local, remote := func() (*sidecar.Sidecar, sidecarBackend) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.openBackendsWithLock()
		}()
		if backend, ok := remote.(*sidecarRemoteBackend); ok {
			for _, device := range backend.keptDevices(self.ctx) {
				if device != nil && device.SidecarId != nil {
					list.Add(&SidecarKeptDevice{
						SidecarId:        device.SidecarId.String(),
						RetainedAtMillis: device.RetainedAtMillis,
						CodeOpens:        device.CodeOpens,
						PassOpens:        device.PassOpens,
						Opens:            device.Opens,
						SetAside:         device.SetAside,
					})
				}
			}
		}
		if local != nil {
			for _, device := range local.KeptDevices() {
				list.Add(&SidecarKeptDevice{
					SidecarId:        device.OldSidecarId.String(),
					RetainedAtMillis: device.RetainedAtMillis,
					CodeOpens:        device.CodeOpens,
					PassOpens:        device.PassOpens,
					Opens:            device.Opens,
					SetAside:         device.SetAside,
				})
			}
		}
	})
	return list
}

// Brings the old device back with its member's recovery code, once the person has confirmed it. The newest of
// GetKeptDevices that the code opens comes back, and the result's Value is its sidecar_id. A refusal carries a fixed Code
// and no Message. The caller owns words and may clear them as soon as this returns. A nil callback starts nothing.
func (self *Sidecar) TakeBackStartOverWithCode(words []byte, callback SidecarResultCallback) {
	self.takeBackStartOver(newSidecarTakeBackCode(words), callback)
}

// TakeBackStartOverWithCode with the pass the old device had.
func (self *Sidecar) TakeBackStartOverWithPass(pass []byte, callback SidecarResultCallback) {
	self.takeBackStartOver(newSidecarTakeBackPass(pass), callback)
}

// Brings back the kept device sidecarId whose Opens is set, once the person has confirmed it. For any other the result's
// Code is SidecarCodeTakeBackNeedsSecret.
func (self *Sidecar) TakeBackStartOverTo(sidecarId string, callback SidecarResultCallback) {
	self.takeBackStartOver(newSidecarTakeBackDevice(sidecarId), callback)
}

// Which kept device comes back, and this call's own copy of what the person typed for it: one of the two, or neither for
// a device that opens by itself.
type sidecarTakeBackSecret struct {
	// zero for the newest that opens
	oldSidecarId sidecar.Id
	// nil for the one that wasn't asked for
	words []byte
	pass  []byte
	// the refusal where nothing was typed
	emptyCode string
}

func newSidecarTakeBackCode(words []byte) *sidecarTakeBackSecret {
	return &sidecarTakeBackSecret{words: append([]byte{}, words...), emptyCode: SidecarCodeRecoveryWords}
}

func newSidecarTakeBackPass(pass []byte) *sidecarTakeBackSecret {
	return &sidecarTakeBackSecret{pass: append([]byte{}, pass...), emptyCode: SidecarCodeTakeBackWrongPass}
}

// The zero id for one that doesn't parse, which names none.
func newSidecarTakeBackDevice(sidecarId string) *sidecarTakeBackSecret {
	oldSidecarId, _ := sidecar.ParseId(sidecarId)
	return &sidecarTakeBackSecret{oldSidecarId: oldSidecarId, emptyCode: SidecarCodeTakeBackNothingKept}
}

// Whether the one that was asked for wasn't typed, or no device is named that could open without either.
func (self *sidecarTakeBackSecret) isEmpty() bool {
	if self.words != nil || self.pass != nil {
		return len(self.words) == 0 && len(self.pass) == 0
	}
	return self.oldSidecarId == sidecar.Id{}
}

func (self *sidecarTakeBackSecret) clone() *sidecarTakeBackSecret {
	copied := *self
	copied.words, copied.pass = bytes.Clone(self.words), bytes.Clone(self.pass)
	return &copied
}

func (self *sidecarTakeBackSecret) clear() {
	clear(self.words)
	clear(self.pass)
}

func (self *Sidecar) takeBackStartOver(secret *sidecarTakeBackSecret, callback SidecarResultCallback) {
	if callback == nil {
		secret.clear()
		return
	}
	go func() {
		defer secret.clear()
		deliverSidecarRecoveryUnlockResult(callback, self.takeBackStartOverNow(secret))
	}()
}

// The act on whichever backend this Sidecar has. A panic answers the generic code without reading its value.
func (self *Sidecar) takeBackStartOverNow(secret *sidecarTakeBackSecret) (result *SidecarResult) {
	defer func() {
		if recover() != nil {
			result = sidecarRecoveryUnlockRefusal(SidecarCodeStartOverRetry)
		}
	}()
	if self == nil {
		return sidecarRecoveryUnlockRefusal(SidecarCodeStartOverNotReady)
	}
	if secret.isEmpty() {
		return sidecarRecoveryUnlockRefusal(secret.emptyCode)
	}
	local, remote := self.backends()
	var taken *sidecar.SidecarStartOverResult
	var err error
	switch {
	case remote != nil:
		taken, err = sidecarTakeBackOverDaemon(self.ctx, remote, self.signedInMember, secret)
	case local == nil || !self.beginLocalWork():
		err = sidecar.ErrSidecarClosed
	default:
		taken, err = self.takeBackLocalStartOver(local, secret)
	}
	if err != nil || taken == nil {
		return sidecarRecoveryUnlockRefusal(sidecarTakeBackCode(err))
	}
	return &SidecarResult{Ok: true, Value: taken.OldSidecarId.String()}
}

// The act on this device's own core, admitted as local work. A core that closed with it says so to the listeners, so that
// the app's host opens the network again.
func (self *Sidecar) takeBackLocalStartOver(local *sidecar.Sidecar, secret *sidecarTakeBackSecret) (*sidecar.SidecarStartOverResult, error) {
	defer self.localWork.Done()
	// one at a time with EnrollWithDevice, whose new device this takes out
	self.enrollmentLock.Lock()
	defer self.enrollmentLock.Unlock()
	ctx, cancel := context.WithCancel(self.ctx)
	defer cancel()
	_, signIn := sidecarSignedInPerson(self.networkSpace)
	opens := &sidecar.SidecarKeptDeviceSecret{OldSidecarId: secret.oldSidecarId, RecoveryWords: string(secret.words), Passphrase: secret.pass}
	taken, err := local.TakeBackStartOver(ctx, opens, signIn, sidecar.SidecarActConfirmed, false)
	if local.Closed() {
		status := local.Status()
		self.events.offerFresh(sidecar.SidecarEvent{
			Kind: sidecar.SidecarEventState, Generation: status.Generation, State: status.State, Reason: status.Reason,
		})
	}
	return taken, err
}

// A refusal's code. An error with a code of its own at a recovery unlock has it here too.
func sidecarTakeBackCode(err error) string {
	switch {
	case err == nil:
		return SidecarCodeStartOverRetry
	case errors.Is(err, sidecar.ErrSidecarStartOverNothingKept):
		return SidecarCodeTakeBackNothingKept
	case errors.Is(err, sidecar.ErrSidecarStartOverAdmitted), errors.Is(err, sidecar.ErrSidecarRevoked):
		// only a device that was let in is revoked
		return SidecarCodeTakeBackAdmitted
	case errors.Is(err, sidecar.ErrSidecarStartOverUnchecked):
		return SidecarCodeTakeBackUnchecked
	case errors.Is(err, sidecar.ErrSidecarStartOverShared):
		return SidecarCodeTakeBackShared
	case errors.Is(err, sidecar.ErrSidecarStartOverNeedsSecret):
		return SidecarCodeTakeBackNeedsSecret
	case errors.Is(err, sidecar.ErrSidecarStartOverMachines):
		return SidecarCodeTakeBackMachines
	case errors.Is(err, sidecar.ErrSidecarStartOverRevoked):
		return SidecarCodeTakeBackRevoked
	case errors.Is(err, sidecar.ErrSidecarPassRefused):
		return SidecarCodeTakeBackWrongPass
	case errors.Is(err, sidecar.ErrSidecarStartOverNoPass):
		return SidecarCodeTakeBackNoPass
	case errors.Is(err, sidecar.ErrSidecarActMode), errors.Is(err, sidecar.ErrDaemonMethodPersonOnly):
		return SidecarCodeStartOverRefused
	case errors.Is(err, sidecar.ErrSidecarStoreLocked):
		return SidecarCodeStartOverLocked
	case errors.Is(err, sidecar.ErrSidecarStoreFailed):
		return SidecarCodeStartOverStoreFailed
	case errors.Is(err, sidecar.ErrSidecarClosed), errors.Is(err, sidecar.ErrSidecarNoIdentity):
		return SidecarCodeStartOverNotReady
	}
	if code := sidecarRecoveryUnlockCode(err); code != SidecarCodeRecoveryUnlockFailed {
		return code
	}
	return SidecarCodeStartOverRetry
}
