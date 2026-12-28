//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

func sidecarVaultWaitingOfCore(err error) string {
	return sidecar.RecordVaultWaitingReason(err)
}

func sidecarStorageHolderIdOfCore(err error) string {
	var switching *sidecar.StorageSwitchingError
	if errors.As(err, &switching) && switching.HolderId != nil {
		return switching.HolderId.String()
	}
	return ""
}

// ctx, for a Sidecar's controllers: each failed read and write of theirs says too that the
// person's storage is moving, where it comes of that, and names the device it waits for
// (sidecarViewCall). core is the one in this process, which alone knows it here; nil where
// a daemon says it itself, with its answer. nameOf names a device by its id from memory,
// "" for one it doesn't know. An error that a source made another of is told only where
// that keeps the first as its cause. A read of a core that still starts knows it too
// (withSidecarStart).
func withSidecarStorageFailure(ctx context.Context, core *sidecar.Sidecar, nameOf func(deviceId string) string) context.Context {
	return context.WithValue(withSidecarStart(ctx, core), sidecarViewFailureKey{}, func(err error) error {
		if core != nil {
			err = sidecarStorageFailureOfCore(core, err)
		}
		holderId := sidecarStorageHolderId(err)
		if holderId == "" || nameOf == nil {
			return err
		}
		if name := sidecarShownName(nameOf(holderId)); name != "" {
			return &sidecarStorageDeviceError{err: err, name: name}
		}
		return err
	})
}
