//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"slices"
	"strings"
)

// sidecar_storage_rules.go -- what the storage's status means to a person: where
// the network's data lives, what of it this device holds, and what waits
// (DESIGN-UI.md ST2, ST3, ST4, ST17).

// Where the network's data lives (SidecarStorageWhere.Id).
const (
	// a compute plan's or Team's hosted store
	SidecarStorageWhereHosted = "hosted"
	// each device keeps its own: "On this device"
	SidecarStorageWhereIsland = "island"
	// "On nas, your store indexer"
	SidecarStorageWhereIndexer = "indexer"
	// "On ravenwood-store, your VM in Google Cloud project sam-home"
	SidecarStorageWhereCloudVm = "cloud_vm"
	// "on your indexer enclave, on its disk at Hippius", until EndsAtMillis
	SidecarStorageWhereProviderEnclave = "provider_enclave"
	// "on your confidential VM in Google Cloud project sam-home"
	SidecarStorageWhereCloudEnclave = "cloud_enclave"
)

// The cloud a holder runs in (SidecarStorageWhere.CloudId).
const (
	SidecarStorageCloudGoogle = "gcp"
	SidecarStorageCloudAws    = "aws"
)

// What of the storage this device holds (SidecarStoragePart.Id).
const (
	SidecarStoragePartStore = "store"
	SidecarStoragePartCache = "cache"
)

// What waits for the holder (SidecarStorageSync.StateId).
const (
	SidecarStorageSyncWaiting = "waiting"
	SidecarStorageSyncOffline = "offline"
)

// Why the changes wait although the holder answers (SidecarStorageSync.WaitsId), where one cause holds all of them up.
const (
	// none that a person can do something about
	SidecarStorageWaitsNone = ""
	// the storage, or its device's disk, is full
	SidecarStorageWaitsFull = "storage_full"
	// this device is locked
	SidecarStorageWaitsLocked = "locked"
)

// What SaveCap and GetCapEffect take for the cap that a cache has by itself on a device of this kind, where
// SidecarStoragePart.HasUsualCap: "The usual size".
const SidecarStorageCapUsual = -1

// What follows from a cap below what is used (GetCapEffect).
const (
	SidecarStorageCapFits = "fits"
	// a store refuses new files, mail and history until there is room
	SidecarStorageCapRefuses = "refuses"
	// a cache lets go of what was used longest ago, never what waits to sync or
	// is kept offline
	SidecarStorageCapLetsGo = "lets_go"
)

// Where the network's data lives.
type SidecarStorageWhere struct {
	// a SidecarStorageWhere* value
	Id string `json:"id"`
	// the device, provider, cloud and account the sentence names, "" where the
	// place names none
	HolderName   string `json:"holder_name"`
	ProviderName string `json:"provider_name"`
	CloudId      string `json:"cloud_id"`
	AccountName  string `json:"account_name"`
	// this device holds it
	HolderThis bool `json:"holder_this"`
	// false only once the holder's connection is known to be lost: not while nobody asked it yet, as while the app starts
	HolderReachable bool `json:"holder_reachable"`
	// a provider's enclave whose balance ran out: when its disk is deleted, 0
	// for none. Count to it at each draw
	EndsAtMillis int64 `json:"ends_at_millis"`
	// hosted, after a change of plan: the grace's kind and end, "" and 0 for none
	GraceId           string `json:"grace_id"`
	GraceEndsAtMillis int64  `json:"grace_ends_at_millis"`
}

// This device's part of the storage.
type SidecarStoragePart struct {
	// SidecarStoragePartStore or SidecarStoragePartCache
	Id            string `json:"id"`
	UsedByteCount int64  `json:"used_byte_count"`
	// 0 for no cap
	CapByteCount int64 `json:"cap_byte_count"`
	// the store's disk, 0 when not known
	DiskByteCount     int64 `json:"disk_byte_count"`
	DiskFreeByteCount int64 `json:"disk_free_byte_count"`
	// the caps to choose from (ST4), smallest first: none, whole sizes up to the disk's, and the one it has
	CapChoices *Int64List `json:"cap_choices"`
	// a cache's, which a person can also set to its usual size (SidecarStorageCapUsual), a choice above the others. Which
	// size that is isn't known here
	HasUsualCap bool `json:"has_usual_cap"`
}

// The quiet sync status (ST2).
type SidecarStorageSync struct {
	// a SidecarStorageSync* value
	StateId     string `json:"state_id"`
	HolderName  string `json:"holder_name"`
	QueuedCount int64  `json:"queued_count"`
	// a SidecarStorageWaits* value
	WaitsId string `json:"waits_id"`
}

// How this device's move to the network's store stands (SidecarStorageMoving.StateId). A read or a save that fails
// meanwhile has the same names.
const (
	// "Your storage is moving. Try again in a moment."
	SidecarStorageMovingNow = "storage_moving"
	// "Your storage is moving. The last upload is being finished."
	SidecarStorageMovingFinishes = "storage_finishing_writes"
	// "Your storage is still moving. It continues when nas is online."
	SidecarStorageMovingWaits = "storage_moving_waits"
	// the same for a device whose name isn't known
	SidecarStorageMovingWaitsUnnamed = "storage_moving_waits_unnamed"
)

// Why this device goes on with a storage of its own beside its network's, or apart from where that goes on
// (SidecarStorageSnapshot.ApartId). Nothing is lost by any of them, and it works as before, but for one that is signed out.
const (
	// "This device keeps its own storage. Its files can't move to your network's storage yet, so your other devices don't
	// show them."
	SidecarStorageApartKeeps = "keeps_own"
	// "This device keeps its own storage. It can't join your network's storage yet, so your other devices don't show what
	// you save here."
	SidecarStorageApartOutside = "outside"
	// it has the network's storage and was signed out, so that a copy may have taken its place: "This device was signed out of
	// your network. If another device went on with your storage, it doesn't have what was saved only here. That is still on this
	// device, and you can export it." The page can be opened then, and exports
	SidecarStorageApartSignedOut = "signed_out"
	// a copy took the lost holder's place, and this device read more than it has: "Your network's storage goes on on another
	// device, which doesn't have everything this one has read, so this one stays with what it has. To use the storage there,
	// save elsewhere what only this device has, then sign out and in again."
	SidecarStorageApartFurther = "further"
	// a copy took the lost holder's place, and it didn't take all that this device sent it: "Not everything from this device
	// could be added to your network's storage. It's still on this device:", above ApartNames
	SidecarStorageApartSomeLeft = "some_left"
)

// This device changes over to the network's store: until it has, its reads and saves fail and none is lost.
type SidecarStorageMoving struct {
	// a SidecarStorageMoving* value
	StateId string `json:"state_id"`
	// the device it waits for, "" in every other state
	HolderName string `json:"holder_name"`
}

// Where the data lives; nil where the status does not say all that the sentence
// names, which is never drawn with a hole in it.
func sidecarStorageWhereOf(status *SidecarStorageStatus) *SidecarStorageWhere {
	if status == nil {
		return nil
	}
	where := &SidecarStorageWhere{HolderThis: status.HolderThis, HolderReachable: status.HolderThis || !status.holderAway()}
	switch status.Mode {
	case SidecarStorageStoreHosted:
		where.Id = SidecarStorageWhereHosted
		if status.GraceKind != "" {
			where.GraceId, where.GraceEndsAtMillis = status.GraceKind, status.GraceEndMillis
		}
		return where
	case SidecarStorageStoreIsland:
		where.Id = SidecarStorageWhereIsland
		return where
	case SidecarStorageStoreNetwork:
	default:
		return nil
	}
	where.HolderName = sidecarShownName(status.Holder)
	where.AccountName = sidecarShownName(status.HolderAccount)
	where.CloudId = status.HolderCloud
	inCloud := where.CloudId != ""
	if inCloud && (where.CloudId != SidecarStorageCloudGoogle && where.CloudId != SidecarStorageCloudAws || where.AccountName == "") {
		return nil
	}
	switch {
	case status.HolderEnclave && inCloud:
		where.Id = SidecarStorageWhereCloudEnclave
		return where
	case status.HolderEnclave:
		where.Id = SidecarStorageWhereProviderEnclave
		where.ProviderName = sidecarShownName(status.HolderProvider)
		where.EndsAtMillis = status.HolderEndMillis
		if where.ProviderName == "" {
			return nil
		}
		return where
	case where.HolderName == "":
		return nil
	case inCloud:
		where.Id = SidecarStorageWhereCloudVm
	default:
		where.Id = SidecarStorageWhereIndexer
	}
	return where
}

// What of the storage this device holds: its store, or its cache of one another
// device holds. Nil for the hosted store, which has no cap of this device's.
func sidecarStoragePartOf(status *SidecarStorageStatus) *SidecarStoragePart {
	var part *SidecarStoragePart
	switch {
	case status == nil || status.Mode != SidecarStorageStoreIsland && status.Mode != SidecarStorageStoreNetwork:
		return nil
	case status.HolderThis:
		part = &SidecarStoragePart{
			Id:                SidecarStoragePartStore,
			UsedByteCount:     status.StoreByteCount,
			CapByteCount:      status.CapByteCount,
			DiskByteCount:     status.DiskByteCount,
			DiskFreeByteCount: status.DiskFreeByteCount,
		}
	case status.Mode == SidecarStorageStoreNetwork:
		part = &SidecarStoragePart{Id: SidecarStoragePartCache, UsedByteCount: status.CacheByteCount, CapByteCount: status.CacheCapByteCount, HasUsualCap: true}
	default:
		return nil
	}
	part.CapChoices = NewInt64List()
	part.CapChoices.addAll(sidecarStorageCapChoices(part.CapByteCount, part.DiskByteCount)...)
	return part
}

// The caps a person may choose, in decimal gigabytes as every app writes them.
// 0 is no cap, and a disk of 0 is one not known.
func sidecarStorageCapChoices(capByteCount int64, diskByteCount int64) []int64 {
	const gigabyte = int64(1_000_000_000)
	choices := []int64{0}
	for _, count := range []int64{1, 2, 5, 10, 20, 50, 100, 200, 500, 1000} {
		if diskByteCount <= 0 || count*gigabyte <= diskByteCount {
			choices = append(choices, count*gigabyte)
		}
	}
	if 0 < capByteCount && !slices.Contains(choices, capByteCount) {
		choices = append(choices, capByteCount)
		slices.Sort(choices)
	}
	return choices
}

// The move under way, nil for none.
func sidecarStorageMovingOf(status *SidecarStorageStatus) *SidecarStorageMoving {
	switch {
	case status == nil || !status.Switching:
		return nil
	case status.SwitchingWaits:
		if holderName := sidecarShownName(status.Holder); holderName != "" {
			return &SidecarStorageMoving{StateId: SidecarStorageMovingWaits, HolderName: holderName}
		}
		return &SidecarStorageMoving{StateId: SidecarStorageMovingWaitsUnnamed}
	case status.FinishingWrites:
		return &SidecarStorageMoving{StateId: SidecarStorageMovingFinishes}
	}
	return &SidecarStorageMoving{StateId: SidecarStorageMovingNow}
}

// A SidecarStorageApart* value, "" where this device uses its network's storage or changes over to it, and for one that
// this app doesn't know.
func sidecarStorageApartOf(status *SidecarStorageStatus) string {
	if status == nil || status.Switching {
		return ""
	}
	switch status.Apart {
	case SidecarStorageApartKeeps, SidecarStorageApartOutside, SidecarStorageApartSignedOut, SidecarStorageApartFurther, SidecarStorageApartSomeLeft:
		return status.Apart
	}
	return ""
}

// The repositories that SidecarStorageApartSomeLeft is about, by name, and how many more there are, those without a name
// among them, as with the ones that a full copy lacks; none for the others.
func sidecarStorageApartNamesOf(status *SidecarStorageStatus) (*StringList, int64) {
	names := NewStringList()
	if sidecarStorageApartOf(status) != SidecarStorageApartSomeLeft {
		return names, 0
	}
	moreCount := status.ApartMoreCount
	for name := range strings.SplitSeq(status.ApartRepos, "\n") {
		if shown := sidecarShownName(name); shown != "" {
			names.Add(shown)
		} else {
			moreCount += 1
		}
	}
	return names, moreCount
}

// The changes made here that aren't in the storage, 0 while the status isn't known.
func sidecarStorageConflictCountOf(status *SidecarStorageStatus) int64 {
	if status == nil {
		return 0
	}
	return status.ConflictCount
}

// The holder's connection is lost. While this device changes over to that store it has none yet, which is no loss, and one
// that nobody asked yet, as while the app starts, isn't known to be.
func (self *SidecarStorageStatus) holderAway() bool {
	return !self.HolderReachable && !self.Switching && !self.HolderUnasked
}

// What waits goes to the holder: while this device changes over to that store, only once it answers.
func (self *SidecarStorageStatus) holderTakes() bool {
	return 0 < self.QueuedCount && (self.HolderReachable || !self.Switching)
}

// The sync status's line: nil while nothing waits and the holder answers, and on
// a device with no write queue, which an island and the holder have not. A move
// has its own line (sidecarStorageMovingOf), so there it's never "offline".
func sidecarStorageSyncOf(status *SidecarStorageStatus) *SidecarStorageSync {
	if status == nil || status.Mode != SidecarStorageStoreNetwork || status.HolderThis || status.QueuedCount < 0 ||
		!status.holderAway() && !status.holderTakes() {
		return nil
	}
	sync := &SidecarStorageSync{StateId: SidecarStorageSyncWaiting, HolderName: sidecarShownName(status.Holder), QueuedCount: int64(status.QueuedCount), WaitsId: status.QueueWaitsId}
	if status.holderAway() {
		sync.StateId, sync.WaitsId = SidecarStorageSyncOffline, SidecarStorageWaitsNone
	}
	if sync.HolderName == "" {
		return nil
	}
	return sync
}

// "Storage full on nas": the holder's name while its store is at its cap, else
// "".
func sidecarStorageFullHolder(status *SidecarStorageStatus) string {
	if status == nil || !status.Full || status.Mode != SidecarStorageStoreIsland && status.Mode != SidecarStorageStoreNetwork {
		return ""
	}
	return sidecarShownName(status.Holder)
}

// Whether a person may choose byteCount as its cap: 0 for none, and a cache's usual size.
func (self *SidecarStoragePart) takesCap(byteCount int64) bool {
	return 0 <= byteCount || byteCount == SidecarStorageCapUsual && self.HasUsualCap
}

// What follows from a cap of byteCount on part, 0 for no cap. How large a cache's usual size is isn't known here, so no
// word is said of what would leave.
func (self *SidecarStoragePart) capEffect(byteCount int64) string {
	switch {
	case byteCount <= 0 || self.UsedByteCount < byteCount:
		return SidecarStorageCapFits
	case self.Id == SidecarStoragePartStore:
		return SidecarStorageCapRefuses
	}
	return SidecarStorageCapLetsGo
}
