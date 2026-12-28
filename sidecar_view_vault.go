//go:build !ios_extension

package sdk

// sidecar_view_vault.go -- a person's vault that isn't made yet, whose key this device
// waits for, or that is out of reach while their storage moves. Their saved chats,
// programs and settings are kept in it (RECORD.md 4.2). It is no failure of what was read,
// and no state of the build: it passes. So a read says which it is, by an id that every
// app has one sentence for, and offers Retry.

import (
	"context"
	"errors"
)

// A read's ErrorId, and a review's Problem, while the person's vault can't be used yet,
// in the core's own words (sidecar.RecordVaultWaitingReason). Keep these untyped so
// gomobile exports them on every app platform.
const (
	// this device is making it, and it takes a moment
	SidecarVaultNotReady = "vault_not_ready"
	// only another of the person's devices may make it, once it runs
	SidecarVaultOtherDevice = "vault_other_device"
	// the vault is there, and this device gets its key once another of the person's
	// devices that holds it runs
	SidecarVaultKeyWaiting = "vault_key_waiting"
	// as before, and no other device of theirs is known to hold the key. It is a hint:
	// one that does may not be known, so nothing here says that the key is lost, and
	// nothing is erased or started over for it
	SidecarVaultKeyNoDevice = "vault_key_no_device"

	// the person's storage is moving to where their network keeps it, and nothing of it
	// can be read or saved until that ends. It comes before the four above
	SidecarStorageSwitching = "storage_switching"
	// as before, for a minute or more: the move waits until the device that holds the
	// storage runs. A read's ErrorDeviceName and a review's ProblemDeviceName name it
	SidecarStorageSwitchingWaits = "storage_switching_waits"
)

// Which of them err says, of this device's own core or as a daemon answered it; "" for
// any other error, and where a source says that the person may not see what was asked for,
// or that it is locked: that stands, and what is held is hidden.
func sidecarVaultWaiting(err error) string {
	var readError *sidecarReadError
	if errors.As(err, &readError) && (readError.state == SidecarReadNotAllowed || readError.state == SidecarReadLocked) {
		return ""
	}
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		switch refusal.Reason {
		case SidecarVaultNotReady, SidecarVaultOtherDevice, SidecarVaultKeyWaiting, SidecarVaultKeyNoDevice,
			SidecarStorageSwitching, SidecarStorageSwitchingWaits:
			return refusal.Reason
		}
		return ""
	}
	return sidecarVaultWaitingOfCore(err)
}

// An error whose words are fixed, since what it was made of is not for the person to read.
type sidecarFixedTextError struct {
	fixed error
	cause error
}

func (self *sidecarFixedTextError) Error() string {
	return self.fixed.Error()
}

func (self *sidecarFixedTextError) Unwrap() []error {
	return []error{self.fixed, self.cause}
}

// fixed, and behind it the error it stands for, so that a vault or a storage that can't be
// used now is still told (sidecarVaultWaiting). fixed itself for none, and for a call that
// was left or got no answer.
func sidecarFixedError(fixed error, err error) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fixed
	}
	return &sidecarFixedTextError{fixed: fixed, cause: err}
}

// The same for a call that answers a code where a controller would have an error: what
// its Sidecar's ctx tells of the failure too. A call's own refusals come before it. "" for
// none, and so for an act that may have been done.
func sidecarVaultWaitingIn(ctx context.Context, err error) string {
	if err == nil {
		return ""
	}
	return sidecarVaultWaiting(sidecarViewFailureOf(ctx, err))
}

// The id of the device that a move of the storage waits for, where err says so; "" for
// none.
func sidecarStorageHolderId(err error) string {
	if sidecarVaultWaiting(err) != SidecarStorageSwitchingWaits {
		return ""
	}
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		return refusal.HolderId
	}
	return sidecarStorageHolderIdOfCore(err)
}

// A failure of storage that waits for a device, with that device's name, which only the
// Sidecar knows (withSidecarStorageFailure).
type sidecarStorageDeviceError struct {
	err  error
	name string
}

func (self *sidecarStorageDeviceError) Error() string {
	return self.err.Error()
}

func (self *sidecarStorageDeviceError) Unwrap() error {
	return self.err
}

// The name of the device that a move of the storage waits for, where err says so; "" for
// none, and for one whose name isn't known.
func sidecarStorageDeviceName(err error) string {
	var named *sidecarStorageDeviceError
	if !errors.As(err, &named) || sidecarVaultWaiting(err) != SidecarStorageSwitchingWaits {
		return ""
	}
	return named.name
}
