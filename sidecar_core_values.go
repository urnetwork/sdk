//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_core_values.go -- the core's values as the bound ones, for each build
// that has a core in its own process.

import (
	"time"

	"github.com/urnetwork/sidecar"
)

// The storage's status, with the counts that a remote and a js listener have too.
func sidecarStorageStatusOf(state *sidecar.SidecarStorageState) *SidecarStorageStatus {
	if state == nil {
		return nil
	}
	storage := &sidecarControlEventStorage{
		Mode:            state.Mode,
		Holder:          state.Holder,
		HolderId:        sidecarIdOf(state.HolderId),
		HolderThis:      state.HolderThis,
		HolderEnclave:   state.HolderEnclave,
		HolderProvider:  state.HolderProvider,
		HolderEndMs:     sidecarMillisOf(state.HolderEnd),
		HolderCloud:     state.HolderCloud,
		HolderAccount:   state.HolderAccount,
		GraceKind:       state.GraceKind,
		GraceEndMs:      sidecarMillisOf(state.GraceEnd),
		GraceWarningMs:  sidecarMillisOf(state.GraceWarning),
		Clearable:       state.Clearable,
		Backup:          state.Backup,
		BackupRecovery:  state.BackupRecovery,
		StoreBytes:      state.StoreBytes,
		CapBytes:        state.CapBytes,
		DiskBytes:       state.DiskBytes,
		FreeBytes:       state.FreeBytes,
		Full:            state.Full,
		CacheBytes:      state.CacheBytes,
		CacheCapBytes:   state.CacheCapBytes,
		Queued:          state.Queued,
		HolderReachable: state.HolderReachable,
		MigrationBytes:  state.MigrationBytes,
		Migrations:      state.Migrations,
		Migration:       state.Migration,
		Paired:          state.Paired,
		PairingPending:  state.PairingPending,
	}
	return storage.boundStatus()
}

// The bound id of a core id, nil for nil.
func sidecarIdOf(id *sidecar.Id) *Id {
	if id == nil {
		return nil
	}
	return newId([16]byte(*id))
}

// Unix milliseconds, 0 for the zero time.
func sidecarMillisOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// A copy, nil for none.
func sidecarBytesOf(value []byte) []byte {
	if len(value) == 0 {
		return nil
	}
	return append([]byte{}, value...)
}
