//go:build !ios_extension && !js

package sdk

// Lost keys on a computer whose sidecar ur daemon runs: the acts of a phone that lost its own (sidecar_recovery.go,
// sidecar_start_over.go, sidecar_start_over_back.go), with the same result codes. A daemon with lost keys is attached to
// no app, so an app asks through its SidecarDaemon, whose snapshot says keystore_lost.
//
//	the code      the 12 words are checked here first, and the daemon has to name the signed-in person before they cross,
//	              once. The daemon opens the keys it already has, and the computer stays the device it was
//	starting over the old device's id comes back, for "Revoke the old device" on another of the person's devices. The
//	              snapshot then says not_paired, and Pair enrolls the computer as a new device
//	taking it     while the snapshot says that the code or the pass brings the old device back, in whatever state it is.
//	back          The daemon opens the network again as that device
//
// Each names the person the app is signed in as. A daemon from before these calls answers SidecarErrorUnsupported.

import (
	"bytes"
	"context"

	"github.com/urnetwork/sidecar"
)

// The core's errors that a daemon's refusal of these acts can carry.
var sidecarKeysLostDaemonErrs = []error{
	sidecar.ErrSidecarOtherMember, sidecar.ErrRecoveryCodeWords, sidecar.ErrRecoveryCodeChecksum, sidecar.ErrRecoveryCopyKey,
	sidecar.ErrRecoveryCopyAbsent, sidecar.ErrSidecarPassLimited, sidecar.ErrSidecarRecoveryUnlockUnavailable,
	sidecar.ErrSidecarStartOverNothingLost, sidecar.ErrSidecarKeystoreLost, sidecar.ErrSidecarRestored,
	sidecar.ErrSidecarStoreLocked, sidecar.ErrSidecarStoreFailed, sidecar.ErrSidecarRevoked, sidecar.ErrSidecarNoIdentity,
	sidecar.ErrSidecarClosed, sidecar.ErrSidecarActMode, sidecar.ErrDaemonMethodPersonOnly, sidecar.ErrSidecarStartOverNothingKept,
	sidecar.ErrSidecarStartOverNoPass, sidecar.ErrSidecarStartOverAdmitted, sidecar.ErrSidecarStartOverUnchecked,
	sidecar.ErrSidecarStartOverShared, sidecar.ErrSidecarStartOverNeedsSecret,
	sidecar.ErrSidecarStartOverMachines, sidecar.ErrSidecarStartOverRevoked, sidecar.ErrSidecarPassRefused,
}

func sidecarKeysLostDaemonErr(err error) error {
	return sidecarRemoteKnown(sidecarRemoteError(err), sidecarKeysLostDaemonErrs...)
}

// A session of its own for one of the acts, once the daemon has said that its sidecar is the signed-in person's. The
// caller closes it.
func sidecarKeysLostSession(ctx context.Context, remote sidecarBackend, member func() sidecar.Id) (*sidecar.DaemonRecoveryScope, *sidecarRemoteSession, error) {
	scope, err := sidecarRecoveryScopeOf(remote, member)
	if err != nil {
		return nil, nil, err
	}
	session := newSidecarRemoteSession(remote)
	var enrollment sidecar.SidecarEnrollment
	err = session.call(ctx, sidecarControlMethodEnrollment, &sidecarControlNetworkParams{Network: scope.Network}, false, &enrollment)
	if err != nil {
		err = sidecarKeysLostDaemonErr(err)
	} else {
		err = sidecarRecoveryMemberErr(scope, enrollment.MemberId)
	}
	if err != nil {
		session.close()
		return nil, nil, err
	}
	return scope, session, nil
}

// UnlockWithRecoveryCode over the daemon, answering the state after. It clears words.
func sidecarUnlockOverDaemon(ctx context.Context, remote sidecarBackend, member func() sidecar.Id, words []byte) (sidecar.SidecarState, error) {
	defer clear(words)
	code, err := sidecar.ParseRecoveryCode(string(words))
	if err != nil {
		return "", err
	}
	defer code.Erase()
	scope, session, err := sidecarKeysLostSession(ctx, remote, member)
	if err != nil {
		return "", err
	}
	defer session.close()
	spelled, err := sidecarRecoveryWordsOf(code)
	if err != nil {
		return "", err
	}
	defer clear(spelled)
	params := &sidecar.DaemonKeychainRecoverParams{DaemonRecoveryScope: *scope, Words: spelled}
	reply := &sidecar.DaemonKeychainRecoverReply{}
	if err := session.call(ctx, sidecar.DaemonMethodKeychainRecover, params, true, reply); err != nil {
		return "", sidecarKeysLostDaemonErr(err)
	}
	return sidecar.SidecarState(reply.State), nil
}

// StartOverAsNewDevice over the daemon.
func sidecarStartOverOverDaemon(ctx context.Context, remote sidecarBackend, member func() sidecar.Id) (*sidecar.SidecarStartOverResult, error) {
	scope, session, err := sidecarKeysLostSession(ctx, remote, member)
	if err != nil {
		return nil, err
	}
	defer session.close()
	reply := &sidecar.DaemonKeychainStartOverReply{}
	params := &sidecar.DaemonKeychainStartOverParams{DaemonRecoveryScope: *scope}
	if err := session.call(ctx, sidecar.DaemonMethodKeychainStartOver, params, true, reply); err != nil {
		return nil, sidecarKeysLostDaemonErr(err)
	}
	return &sidecar.SidecarStartOverResult{NetworkId: reply.NetworkId, OldSidecarId: reply.OldSidecarId}, nil
}

// The take back of a start over, over the daemon. It clears secret.
func sidecarTakeBackOverDaemon(ctx context.Context, remote sidecarBackend, member func() sidecar.Id,
	secret *sidecarTakeBackSecret) (*sidecar.SidecarStartOverResult, error) {
	defer secret.clear()
	params := &sidecar.DaemonKeychainTakeBackParams{Pass: secret.pass}
	if secret.oldSidecarId != (sidecar.Id{}) {
		params.OldSidecarId = &secret.oldSidecarId
	}
	if len(secret.words) != 0 {
		code, err := sidecar.ParseRecoveryCode(string(secret.words))
		if err != nil {
			return nil, err
		}
		defer code.Erase()
		if params.Words, err = sidecarRecoveryWordsOf(code); err != nil {
			return nil, err
		}
		defer clear(params.Words)
	}
	scope, session, err := sidecarKeysLostSession(ctx, remote, member)
	if err != nil {
		return nil, err
	}
	defer session.close()
	params.DaemonRecoveryScope = *scope
	reply := &sidecar.DaemonKeychainTakeBackReply{}
	if err := session.call(ctx, sidecar.DaemonMethodKeychainTakeBack, params, true, reply); err != nil {
		return nil, sidecarKeysLostDaemonErr(err)
	}
	return &sidecar.SidecarStartOverResult{NetworkId: reply.NetworkId, OldSidecarId: reply.SidecarId}, nil
}

// The old devices of this Sidecar's network that the daemon's status names, none where it doesn't answer.
func (self *sidecarRemoteBackend) keptDevices(ctx context.Context) []*sidecarControlKeptDevice {
	status, err := self.refreshStatus(ctx)
	if err != nil {
		return nil
	}
	return status.keptDevicesOf(self.network())
}

// The kept devices of networkId, which "" names where the daemon hosts one network alone.
func (self *sidecarControlStatus) keptDevicesOf(networkId string) []*sidecarControlKeptDevice {
	if row := self.networkOf(networkId); row != nil {
		return row.KeptDevices
	}
	return nil
}

func (self *sidecarControlStatus) networkOf(networkId string) *sidecarControlNetworkStatus {
	for i := range self.Networks {
		row := &self.Networks[i]
		if row.NetworkId != nil && row.NetworkId.String() == networkId || networkId == "" && len(self.Networks) == 1 {
			return row
		}
	}
	return nil
}

// The snapshot's Busy during these acts.
const (
	SidecarDaemonBusyRecover   = "recover"
	SidecarDaemonBusyStartOver = "start_over"
	SidecarDaemonBusyTakeBack  = "take_back"
)

// Opens this computer's keys for the signed-in network again with its recovery code, while the snapshot's reason is
// keystore_lost: Sidecar.UnlockWithRecoveryCode, whose results it answers. The caller owns words and may clear them as
// soon as this returns. The daemon is looked at again with the answer.
func (self *SidecarDaemon) UnlockWithRecoveryCode(words []byte, callback SidecarResultCallback) {
	if callback == nil {
		return
	}
	kept := bytes.Clone(words)
	go func() {
		defer clear(kept)
		self.keysLostAct(callback, SidecarDaemonBusyRecover, SidecarCodeRecoveryNotReady, sidecarDaemonKeysAreLost, func(owner *Sidecar, answered SidecarResultCallback) {
			owner.UnlockWithRecoveryCode(kept, answered)
		})
	}()
}

// Retires this computer's lost device in the signed-in network, once the person has confirmed the start-over screen, while
// the snapshot's reason is keystore_lost: Sidecar.StartOverAsNewDevice, whose results it answers. Pair then enrolls the
// computer as a new device. The daemon is looked at again with the answer, and where ur's own was lost the snapshot says
// what happened.
func (self *SidecarDaemon) StartOverAsNewDevice(callback SidecarResultCallback) {
	if callback == nil {
		return
	}
	go self.keysLostAct(callback, SidecarDaemonBusyStartOver, SidecarCodeStartOverNotReady, sidecarDaemonKeysAreLost, (*Sidecar).StartOverAsNewDevice)
}

// Brings back the old device that a start over kept, once the person has confirmed it, while the snapshot's TakeBackCode
// is set: Sidecar.TakeBackStartOverWithCode, whose results it answers. The daemon is looked at again with the answer, and
// the old device's Sidecar is the snapshot's next Generation.
func (self *SidecarDaemon) TakeBackStartOverWithCode(words []byte, callback SidecarResultCallback) {
	self.takeBackStartOver(newSidecarTakeBackCode(words), callback)
}

// TakeBackStartOverWithCode with the pass the old device had, while the snapshot's TakeBackPass is set.
func (self *SidecarDaemon) TakeBackStartOverWithPass(pass []byte, callback SidecarResultCallback) {
	self.takeBackStartOver(newSidecarTakeBackPass(pass), callback)
}

// Brings back the kept device sidecarId, which needs neither, while the snapshot's TakeBackOpens is set:
// Sidecar.TakeBackStartOverTo.
func (self *SidecarDaemon) TakeBackStartOverTo(sidecarId string, callback SidecarResultCallback) {
	self.takeBackStartOver(newSidecarTakeBackDevice(sidecarId), callback)
}

func (self *SidecarDaemon) takeBackStartOver(secret *sidecarTakeBackSecret, callback SidecarResultCallback) {
	if callback == nil {
		secret.clear()
		return
	}
	isKept := func(snapshot *SidecarDaemonSnapshot) bool {
		switch {
		case secret.words != nil:
			return snapshot.TakeBackCode
		case secret.pass != nil:
			return snapshot.TakeBackPass
		}
		return snapshot.TakeBackOpens
	}
	go func() {
		defer secret.clear()
		self.keysLostAct(callback, SidecarDaemonBusyTakeBack, SidecarCodeTakeBackNothingKept, isKept, func(owner *Sidecar, answered SidecarResultCallback) {
			answered.Result(owner.takeBackStartOverNow(secret), nil)
		})
	}()
}

// The daemon's word for why nothing can come back, as a result's Code. One that a newer daemon has is what can't be told.
func sidecarDaemonTakeBackRefusal(state string) string {
	switch state {
	case "":
		return ""
	case sidecar.SidecarTakeBackShared:
		return SidecarCodeTakeBackShared
	case sidecar.SidecarTakeBackMachines:
		return SidecarCodeTakeBackMachines
	case sidecar.SidecarTakeBackAdmitted:
		return SidecarCodeTakeBackAdmitted
	}
	return SidecarCodeTakeBackUnchecked
}

func sidecarDaemonKeysAreLost(snapshot *SidecarDaemonSnapshot) bool {
	return snapshot.Reason == SidecarDaemonReasonKeystoreLost
}

// Runs act on a Sidecar of its own, since one need not be attached, and looks again. One action at a time, which Busy names,
// and only while may says so: notReady is the code of a call that finds it otherwise, or nobody signed in. Where ur is
// another person's, that is what the code says.
func (self *SidecarDaemon) keysLostAct(callback SidecarResultCallback, busy string, notReady string, may func(snapshot *SidecarDaemonSnapshot) bool,
	act func(owner *Sidecar, answered SidecarResultCallback)) {
	result := &SidecarResult{Code: notReady}
	begun := self.change(func(snapshot *SidecarDaemonSnapshot) bool {
		if snapshot.Reason == SidecarDaemonReasonOtherSignIn {
			result.Code = SidecarErrorOtherMember
			return false
		}
		if !may(snapshot) || snapshot.Busy != "" {
			return false
		}
		snapshot.Busy, snapshot.ActionError = busy, ""
		return true
	})
	if begun {
		if answer := self.keysLostAnswer(act); answer != nil {
			result = answer
		}
		self.change(func(snapshot *SidecarDaemonSnapshot) bool {
			snapshot.Busy = ""
			return true
		})
		self.lookNow()
	}
	deliverSidecarRecoveryUnlockResult(callback, result)
}

// What act answered, or nil where nobody is signed in, ur can't be reached, or Close ended it.
func (self *SidecarDaemon) keysLostAnswer(act func(owner *Sidecar, answered SidecarResultCallback)) *SidecarResult {
	identity, reason := self.identity()
	if reason != "" {
		return nil
	}
	owner, _, err := self.open(identity)
	if err != nil {
		return nil
	}
	defer owner.Close()
	answers := make(sidecarKeysLostAnswer, 1)
	act(owner, answers)
	select {
	case result := <-answers:
		return result
	case <-self.ctx.Done():
		return nil
	}
}

type sidecarKeysLostAnswer chan *SidecarResult

func (self sidecarKeysLostAnswer) Result(result *SidecarResult, err error) {
	if result == nil {
		result = &SidecarResult{Code: SidecarCodeRecoveryUnlockFailed}
	}
	self <- result
}
