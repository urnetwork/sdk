//go:build !ios_extension && !js

// AN-30's recovery-code half (sdk-ui-recovery): UnlockWithRecoveryCode opens a network's keychain with its recovery
// code after the app's key store lost its item, as §5.9's Absent row allows, and the core writes a new wrap under the
// key store. The core decides everything (keys_recovery_unlock.go in the core): nothing is written until the code opens
// the keychain, the opened identity matches the recorded sidecar and its client token names the person signed in to the
// app, and a wrong code, another member's, a bad word, a network with no recovery copy or a store item that is not
// Absent is refused and writes nothing but a wrong code's count. The SDK names the outcome with a fixed
// code and never passes error text, so neither the words nor anything derived from them reaches the app.
//
// Over ur daemon the daemon opens its own keychain with them (sidecar_keys_lost_daemon.go), and answers the same codes.
// Starting over as a new device is not this call (question
// sdk-ui-plan-keystore-lost-new-device, QD-1764).

package sdk

import (
	"bytes"
	"errors"

	"github.com/urnetwork/sidecar"
)

// The codes UnlockWithRecoveryCode answers beside RecoverWithCode's words, checksum, too-many, refused, local-only and
// not-ready codes.
const (
	// This sidecar cannot take a recovery unlock: its keychain is open, its store item is present, its unlock is
	// pass-wrapped, it holds another network, its instance is not that of the person signed in, or it is revoked.
	SidecarCodeRecoveryUnlockUnavailable = "RECOVERY_UNLOCK_UNAVAILABLE"
	// The code is well formed but does not open this network's keychain, or what it opens is another member's.
	SidecarCodeRecoveryUnlockWrongCode = "RECOVERY_UNLOCK_WRONG_CODE"
	// This network's keychain holds no recovery copy, so no code opens it.
	SidecarCodeRecoveryUnlockNoCopy = "RECOVERY_UNLOCK_NO_COPY"
	// This network's keychain is gone from the state directory, so no code opens it.
	SidecarCodeRecoveryUnlockKeychainLost = "RECOVERY_UNLOCK_KEYCHAIN_LOST"
	// The state directory came to this device from another one and must be replaced, not unlocked.
	SidecarCodeRecoveryUnlockRestored = "RECOVERY_UNLOCK_RESTORED"
	// The app's key store answered Locked; the call can be made again once it answers.
	SidecarCodeRecoveryUnlockStoreLocked = "RECOVERY_UNLOCK_STORE_LOCKED"
	// The key store or the state directory failed, or what the code opened is not the recorded sidecar.
	SidecarCodeRecoveryUnlockStoreFailed = "RECOVERY_UNLOCK_STORE_FAILED"
	// Anything else. Nothing more is said.
	SidecarCodeRecoveryUnlockFailed = "RECOVERY_UNLOCK_FAILED"
)

// Opens this network's keychain with its recovery code after the app's key store lost its item (AN-30, §5.9's Absent
// row), or after the computer's lost ur daemon's. Call it only when the person submits the recovery form of a sidecar whose state is
// unenrolled with reason keystore_lost. The caller owns words and may clear them as soon as this returns: the SDK
// copies them for the one core call and keeps nothing. The result is Ok with the state after as its Value, or a
// refusal with a fixed Code and no Message. A nil callback starts nothing.
func (self *Sidecar) UnlockWithRecoveryCode(words []byte, callback SidecarResultCallback) {
	if callback == nil {
		return
	}
	if self == nil {
		go deliverSidecarRecoveryUnlockResult(callback, sidecarRecoveryUnlockRefusal(SidecarCodeRecoveryNotReady))
		return
	}
	local, remote := self.backends()
	switch {
	case remote != nil:
		copied := bytes.Clone(words)
		go func() {
			deliverSidecarRecoveryUnlockResult(callback, self.unlockOverDaemon(remote, copied))
		}()
		return
	case local == nil:
		go deliverSidecarRecoveryUnlockResult(callback, sidecarRecoveryUnlockRefusal(SidecarCodeRecoveryNotReady))
		return
	}
	// The core parses a string. Copy before returning, so the caller can clear its slice at once.
	text := string(words)
	go func() {
		deliverSidecarRecoveryUnlockResult(callback, self.unlockWithRecoveryCode(local, text))
	}()
}

// The same over the daemon, which Close ends. A panic answers the generic code here too.
func (self *Sidecar) unlockOverDaemon(remote sidecarBackend, words []byte) (result *SidecarResult) {
	defer func() {
		if recover() != nil {
			result = sidecarRecoveryUnlockRefusal(SidecarCodeRecoveryUnlockFailed)
		}
	}()
	state, err := sidecarUnlockOverDaemon(self.ctx, remote, self.signedInMember, words)
	return sidecarRecoveryUnlockResult(err, state)
}

// One core call under the handle's local work, so Close waits for it. A panic answers the generic code without
// reading its value, which could hold what the core was given.
func (self *Sidecar) unlockWithRecoveryCode(local *sidecar.Sidecar, words string) (result *SidecarResult) {
	defer func() {
		if recover() != nil {
			result = sidecarRecoveryUnlockRefusal(SidecarCodeRecoveryUnlockFailed)
		}
	}()
	if !self.beginLocalWork() {
		return sidecarRecoveryUnlockRefusal(SidecarCodeRecoveryNotReady)
	}
	defer self.localWork.Done()
	// zero, which the core refuses, while nobody is signed in
	_, signIn := sidecarSignedInPerson(self.networkSpace)
	err := local.UnlockWithRecoveryCode(words, signIn.MemberId)
	return sidecarRecoveryUnlockResult(err, local.Status().State)
}

// Ok with the state after, or the refusal's code alone.
func sidecarRecoveryUnlockResult(err error, state sidecar.SidecarState) *SidecarResult {
	if err != nil {
		return sidecarRecoveryUnlockRefusal(sidecarRecoveryUnlockCode(err))
	}
	return &SidecarResult{Ok: true, Value: string(state)}
}

// A refusal carries its code and nothing else.
func sidecarRecoveryUnlockRefusal(code string) *SidecarResult {
	return &SidecarResult{Code: code}
}

// The fixed code for what the core answered. An error the core adds later reads as the generic code until it is named
// here.
func sidecarRecoveryUnlockCode(err error) string {
	switch {
	case errors.Is(err, sidecar.ErrRecoveryCodeWords):
		return SidecarCodeRecoveryWords
	case errors.Is(err, sidecar.ErrRecoveryCodeChecksum):
		return SidecarCodeRecoveryChecksum
	case errors.Is(err, sidecar.ErrSidecarPassLimited):
		return SidecarCodeRecoveryTooMany
	case errors.Is(err, sidecar.ErrRecoveryCopyKey):
		return SidecarCodeRecoveryUnlockWrongCode
	case errors.Is(err, sidecar.ErrRecoveryCopyAbsent):
		return SidecarCodeRecoveryUnlockNoCopy
	case errors.Is(err, sidecar.ErrSidecarOtherMember):
		return SidecarErrorOtherMember
	case errors.Is(err, errSidecarRemoteNoMethod):
		return SidecarErrorUnsupported
	case errors.Is(err, sidecar.ErrSidecarActMode), errors.Is(err, sidecar.ErrDaemonMethodPersonOnly):
		// asked by an agent's program, or not confirmed
		return SidecarCodeRecoveryRefused
	case errors.Is(err, sidecar.ErrSidecarNoIdentity):
		return SidecarCodeRecoveryNotReady
	case errors.Is(err, sidecar.ErrSidecarRecoveryUnlockUnavailable):
		return SidecarCodeRecoveryUnlockUnavailable
	case errors.Is(err, sidecar.ErrSidecarKeystoreLost):
		return SidecarCodeRecoveryUnlockKeychainLost
	case errors.Is(err, sidecar.ErrSidecarRestored):
		return SidecarCodeRecoveryUnlockRestored
	case errors.Is(err, sidecar.ErrSidecarStoreLocked):
		return SidecarCodeRecoveryUnlockStoreLocked
	case errors.Is(err, sidecar.ErrSidecarStoreFailed):
		return SidecarCodeRecoveryUnlockStoreFailed
	case errors.Is(err, sidecar.ErrSidecarClosed):
		return SidecarCodeRecoveryNotReady
	default:
		return SidecarCodeRecoveryUnlockFailed
	}
}

// A host callback may throw with its own input in the exception. Do not format that exception or call back twice.
func deliverSidecarRecoveryUnlockResult(callback SidecarResultCallback, result *SidecarResult) {
	defer func() { _ = recover() }()
	callback.Result(result, nil)
}
