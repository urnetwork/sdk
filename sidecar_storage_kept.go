//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_kept.go -- what this device itself keeps, on Account > Storage: the repositories that it keeps offline
// (sidecar DESIGN-UI.md ST3, D-UI-7), and why the storage that it is to hold isn't open.

import (
	"context"
	"maps"
)

// Why the storage that this device is to hold isn't open (SidecarStorageSnapshot.NotOpenId). It is tried again by itself.
const (
	SidecarStorageNotOpenNone = ""
	// this device can't keep one: a browser that has no place for it
	SidecarStorageNotOpenUnsupported = "unsupported"
	// another program has it open
	SidecarStorageNotOpenHeld     = "held"
	SidecarStorageNotOpenDiskFull = "disk_full"
	// it stopped soon after it opened
	SidecarStorageNotOpenUnreachable = "unreachable"
	SidecarStorageNotOpenFailed      = "failed"
)

type sidecarStorageKept struct {
	// a SidecarStorageNotOpen* value
	notOpenId string
	// by a repository's key; replaced, never changed
	offline map[string]bool
}

// Where what this device keeps is read and chosen. Safe for concurrent use.
type sidecarStorageKeptSource interface {
	kept(ctx context.Context) (*sidecarStorageKept, error)
	// the person's choice for the repository of key: a refusal is an answer
	keepOffline(ctx context.Context, key string, keep bool) (*SidecarResult, error)
}

// Reads it again. The storage tells of much, so one read is out at a time, and one follows it.
func (self *SidecarStorageViewController) askKept() {
	if self.keepsAgain = self.keeps.asking(); self.keepsAgain {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.keeps, self.source.kept, func(kept *sidecarStorageKept, err error) {
		if err == nil && kept != nil {
			self.change(func(state *sidecarStorageViewState) { state.kept = *kept })
		}
		if self.keepsAgain {
			self.askKept()
		}
	})
}

// Only a device that reads from another device's storage keeps something of it offline.
func sidecarStorageCanKeepOffline(status *SidecarStorageStatus) bool {
	return status != nil && status.Mode != "" && status.Mode != SidecarStorageStoreHosted && !status.HolderThis
}

// Keeps the repository of key offline on this device, or stops: what this device has read of it, and reads from then on,
// stays here whatever the cap, so it opens while the storage's device is away. Nothing is fetched for it, so the page
// doesn't say that anything is downloaded.
func (self *SidecarStorageViewController) SetRepositoryKeptOffline(key string, keep bool) {
	self.do(func() {
		state := self.current()
		for _, row := range state.repositories.snapshot(&state.kept, sidecarStorageCanKeepOffline(state.reading.status)).Rows.getAll() {
			if row.Key != key || row.KeepsOffline == keep || keep && !row.CanKeepOffline {
				continue
			}
			self.act(SidecarStorageActOffline, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.keepOffline(ctx, key, keep)
			}, func(state *sidecarStorageViewState) {
				offline := maps.Clone(state.kept.offline)
				if offline == nil {
					offline = map[string]bool{}
				}
				offline[key] = keep
				state.kept.offline = offline
			})
			return
		}
	})
}
