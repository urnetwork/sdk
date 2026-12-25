//go:build !ios_extension && !js

// A phone's island in its OS backup (§18.7's storage hosts; owner decision 816's answer 16; D-SDK-34; FS-147; QD-1563):
// the island, StateDir's store/<network_id>/ alone, goes into the phone's iCloud or Google backup while the person's
// switch is on, the default, sealed objects only; every other part of StateDir stays out. The switch lives in §5.9's
// storage.state (SetBackup, the core's SetStorageBackup); the app applies it to the directory through its
// SidecarStorageBackupHost:
//
//	SetBackupHost(host)   the app's seam, at each start: applied at once with the switch the status names, and again
//	                      at each change of the switch, the store's mode or the directory
//	included              the network's store is this phone's own island, given to another device that has yet to take
//	                      it or not, and its switch is on; a store held elsewhere, a hosted network, or a switch turned
//	                      off takes the directory out
//
// Only a phone's local backend applies it: a desktop's sidecar, and a remote-mode app's daemon, keep no island in an
// app's backup. A host that answers other than 0 has not applied it: the state names the backup part unavailable
// with that code, and the next start or change applies it again.

package sdk

import (
	"path/filepath"
	"strconv"

	"github.com/urnetwork/sidecar"
)

// The island's directory under StateDir.
const sidecarStorageStoreDirectoryName = "store"

// The island's directory of local's network under stateDir, "" while the network is not known.
func sidecarStorageStoreRootOf(local *sidecar.Sidecar, stateDir string) func() string {
	return func() string {
		if local == nil || stateDir == "" {
			return ""
		}
		networkId := local.NetworkId()
		if networkId == nil {
			return ""
		}
		return filepath.Join(stateDir, sidecarStorageStoreDirectoryName, sidecar.StorageStoreDirectoryName(*networkId, nil))
	}
}

// The app's backup seam, at each start: the switch is applied to the island's directory at once and at each change.
// Nil stops applying it. A host that is no phone's applies nothing.
func (self *SidecarStorage) SetBackupHost(host SidecarStorageBackupHost) {
	trace(func() {
		self.stateLock.Lock()
		self.backupHost = host
		// a new seam is a start: it applies what stands, whatever the last one did
		self.backupApplied = false
		self.stateLock.Unlock()
		self.applyBackup()
	})
}

// Applies the switch through the backup host where what it would apply changed or was never applied.
func (self *SidecarStorage) applyBackup() {
	if !self.phone {
		return
	}
	// one apply at a time, so a read's and an act's do not both apply one change
	self.backupLock.Lock()
	defer self.backupLock.Unlock()
	storeRoot := self.storeRoot()
	self.stateLock.Lock()
	host := self.backupHost
	status := self.state.Status
	included := status != nil && status.HolderThis && status.Backup &&
		(status.Mode == sidecarStorageModeIsland || status.Mode == SidecarStorageStoreNetwork)
	due := host != nil && storeRoot != "" && status != nil &&
		(!self.backupApplied || self.backupAppliedRoot != storeRoot || self.backupAppliedIncluded != included)
	self.stateLock.Unlock()
	if !due {
		return
	}
	code, err := traceWithReturn(func() int32 {
		return host.ApplyBackup(storeRoot, included)
	})
	if err != nil {
		code = -1
	}
	self.update(func(state *sidecarStorageState) {
		if self.backupHost != host {
			// replaced meanwhile: the new seam applies its own
			return
		}
		kept := []*sidecarStorageUnavailable{}
		for _, part := range state.Unavailable {
			if part.Part != sidecarStoragePartBackup {
				kept = append(kept, part)
			}
		}
		state.Unavailable = kept
		if code != 0 {
			self.backupApplied = false
			state.Unavailable = append(state.Unavailable, &sidecarStorageUnavailable{
				Part: sidecarStoragePartBackup, Code: strconv.FormatInt(int64(code), 10),
				Message: "the app did not apply the backup switch to the island's folder",
			})
			return
		}
		self.backupApplied, self.backupAppliedRoot, self.backupAppliedIncluded = true, storeRoot, included
	})
}
