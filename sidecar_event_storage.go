//go:build !ios_extension

package sdk

import (
	"math"
	"time"
)

// SidecarStorageStatus is the snapshot carried by a storage event (§5.4, §18.5).
// A missing holder id and a zero deadline mean none. The queue count describes
// pending writes. Only the migration inventory supplies migration bytes.
type SidecarStorageStatus struct {
	Mode               string `json:"mode"`
	Holder             string `json:"holder,omitempty"`
	HolderId           *Id    `json:"holder_id,omitempty"`
	HolderThis         bool   `json:"holder_this,omitempty"`
	HolderEnclave      bool   `json:"holder_enclave,omitempty"`
	HolderProvider     string `json:"holder_provider,omitempty"`
	HolderEndMillis    int64  `json:"holder_end_millis,omitempty"`
	HolderCloud        string `json:"holder_cloud,omitempty"`
	HolderAccount      string `json:"holder_account,omitempty"`
	GraceKind          string `json:"grace_kind,omitempty"`
	GraceEndMillis     int64  `json:"grace_end_millis,omitempty"`
	GraceWarningMillis int64  `json:"grace_warning_millis,omitempty"`
	Clearable          bool   `json:"clearable,omitempty"`
	Backup             bool   `json:"backup,omitempty"`
	BackupRecovery     bool   `json:"backup_recovery,omitempty"`
	StoreByteCount     int64  `json:"store_byte_count,omitempty"`
	CapByteCount       int64  `json:"cap_byte_count,omitempty"`
	DiskByteCount      int64  `json:"disk_byte_count,omitempty"`
	DiskFreeByteCount  int64  `json:"disk_free_byte_count,omitempty"`
	Full               bool   `json:"full,omitempty"`
	CacheByteCount     int64  `json:"cache_byte_count,omitempty"`
	CacheCapByteCount  int64  `json:"cache_cap_byte_count,omitempty"`
	QueuedCount        int32  `json:"queued_count,omitempty"`
	// why the queued changes wait, a SidecarStorageWaits* value
	QueueWaitsId    string `json:"queue_waits_id,omitempty"`
	HolderReachable bool   `json:"holder_reachable,omitempty"`
	// this device's store came back from an export and is still locked, so no network is started in it
	HolderRestored     bool   `json:"holder_restored,omitempty"`
	MigrationPending   bool   `json:"migration_pending,omitempty"`
	MigrationByteCount int64  `json:"migration_byte_count,omitempty"`
	MigrationCount     int32  `json:"migration_count,omitempty"`
	Migration          string `json:"migration,omitempty"`
	PairedCount        int32  `json:"paired_count,omitempty"`
	PairingPending     bool   `json:"pairing_pending,omitempty"`
	// this device changes over to the network's store, and its reads and saves fail with "try again" (SidecarStorageMoving)
	Switching bool `json:"switching,omitempty"`
	// it waits for the store's device, which isn't there
	SwitchingWaits bool `json:"switching_waits,omitempty"`
	// it waits for its last writes to be answered
	FinishingWrites bool `json:"finishing_writes,omitempty"`
	// what is stored with our servers, and what the plan includes of it without credit, 0 for not known
	HostedByteCount   int64 `json:"hosted_byte_count,omitempty"`
	IncludedByteCount int64 `json:"included_byte_count,omitempty"`
	// the plan includes storage with our servers, and the network's is still on its own devices
	CanMoveToHosted bool `json:"can_move_to_hosted,omitempty"`
	// our servers hold the network's storage, and the person can bring it to a device of theirs
	CanMoveHome bool `json:"can_move_home,omitempty"`
	// what becomes of the files of a plan that ended: a SidecarStoragePlanEnd* value, "" for none; whether the person
	// ended the plan; when it ended and when the files go, in unix milliseconds, 0 for no day; and how much there is
	PlanEndId              string `json:"plan_end_id,omitempty"`
	PlanEndChosen          bool   `json:"plan_end_chosen,omitempty"`
	PlanEndedAtMillis      int64  `json:"plan_ended_at_millis,omitempty"`
	PlanEndDeletesAtMillis int64  `json:"plan_end_deletes_at_millis,omitempty"`
	PlanEndByteCount       int64  `json:"plan_end_byte_count,omitempty"`
	// counts on with each change of a move to our servers that no other field shows
	MoveVersion int64 `json:"move_version,omitempty"`
	// why this device goes on with a storage of its own beside its network's, a SidecarStorageApart* value, "" where it
	// doesn't
	Apart string `json:"apart,omitempty"`
	// the changes made here while the storage's device was away that it didn't take (SidecarStorageConflict)
	ConflictCount int64 `json:"conflict_count,omitempty"`
}

// The storage object on the daemon's event wire. The JS and mobile builds
// cannot import the daemon's type.
type sidecarControlEventStorage struct {
	Mode            string `json:"mode"`
	Holder          string `json:"holder,omitempty"`
	HolderId        *Id    `json:"holder_id,omitempty"`
	HolderThis      bool   `json:"holder_this,omitempty"`
	HolderEnclave   bool   `json:"holder_enclave,omitempty"`
	HolderProvider  string `json:"holder_provider,omitempty"`
	HolderEndMs     int64  `json:"holder_end_ms,omitempty"`
	HolderCloud     string `json:"holder_cloud,omitempty"`
	HolderAccount   string `json:"holder_account,omitempty"`
	GraceKind       string `json:"grace_kind,omitempty"`
	GraceEndMs      int64  `json:"grace_end_ms,omitempty"`
	GraceWarningMs  int64  `json:"grace_warning_ms,omitempty"`
	Clearable       bool   `json:"clearable,omitempty"`
	Backup          bool   `json:"backup,omitempty"`
	BackupRecovery  bool   `json:"backup_recovery,omitempty"`
	StoreBytes      int64  `json:"store_bytes,omitempty"`
	CapBytes        int64  `json:"cap_bytes,omitempty"`
	DiskBytes       int64  `json:"disk_bytes,omitempty"`
	FreeBytes       int64  `json:"free_bytes,omitempty"`
	Full            bool   `json:"full,omitempty"`
	CacheBytes      int64  `json:"cache_bytes,omitempty"`
	CacheCapBytes   int64  `json:"cache_cap_bytes,omitempty"`
	Queued          int    `json:"queued,omitempty"`
	QueueWaits      string `json:"queue_waits,omitempty"`
	Conflicts       int    `json:"conflicts,omitempty"`
	HolderReachable bool   `json:"holder_reachable,omitempty"`
	HolderRestored  bool   `json:"holder_restored,omitempty"`
	MigrationBytes  int64  `json:"migration_bytes,omitempty"`
	Migrations      int    `json:"migrations,omitempty"`
	Migration       string `json:"migration,omitempty"`
	Paired          int    `json:"paired,omitempty"`
	PairingPending  bool   `json:"pairing_pending,omitempty"`
	Switching       bool   `json:"switching,omitempty"`
	SwitchingWaits  bool   `json:"switching_waits,omitempty"`
	FinishingWrites bool   `json:"finishing_writes,omitempty"`
	HostedBytes     int64  `json:"hosted_bytes,omitempty"`
	IncludedBytes   int64  `json:"included_bytes,omitempty"`
	CanMoveToHosted bool   `json:"can_move_to_hosted,omitempty"`
	CanMoveHome     bool   `json:"can_move_home,omitempty"`

	PlanEnd *sidecarControlPlanEnd `json:"plan_end,omitempty"`

	MoveVersion int64  `json:"move_version,omitempty"`
	Apart       string `json:"apart,omitempty"`
}

// What our servers do with the files of a plan that ended, as the limits say it.
type sidecarControlPlanEnd struct {
	State      string     `json:"state"`
	EndTime    time.Time  `json:"end_time"`
	DeleteTime *time.Time `json:"delete_time,omitempty"`
	Chosen     bool       `json:"chosen,omitempty"`
	ByteCount  int64      `json:"byte_count,omitempty"`
}

func (self *sidecarControlPlanEnd) setStatus(status *SidecarStorageStatus) {
	if self == nil {
		return
	}
	status.PlanEndId, status.PlanEndChosen, status.PlanEndByteCount = self.State, self.Chosen, self.ByteCount
	status.PlanEndedAtMillis = sidecarMillisOf(self.EndTime)
	if self.DeleteTime != nil {
		status.PlanEndDeletesAtMillis = sidecarMillisOf(*self.DeleteTime)
	}
}

func (self *sidecarControlEventStorage) boundStatus() *SidecarStorageStatus {
	if self == nil {
		return nil
	}
	status := &SidecarStorageStatus{
		Mode:               self.Mode,
		Holder:             self.Holder,
		HolderId:           sidecarControlIdOf(self.HolderId),
		HolderThis:         self.HolderThis,
		HolderEnclave:      self.HolderEnclave,
		HolderProvider:     self.HolderProvider,
		HolderEndMillis:    self.HolderEndMs,
		HolderCloud:        self.HolderCloud,
		HolderAccount:      self.HolderAccount,
		GraceKind:          self.GraceKind,
		GraceEndMillis:     self.GraceEndMs,
		GraceWarningMillis: self.GraceWarningMs,
		Clearable:          self.Clearable,
		Backup:             self.Backup,
		BackupRecovery:     self.BackupRecovery,
		StoreByteCount:     self.StoreBytes,
		CapByteCount:       self.CapBytes,
		DiskByteCount:      self.DiskBytes,
		DiskFreeByteCount:  self.FreeBytes,
		Full:               self.Full,
		CacheByteCount:     self.CacheBytes,
		CacheCapByteCount:  self.CacheCapBytes,
		QueuedCount:        int32(min(max(self.Queued, 0), math.MaxInt32)),
		QueueWaitsId:       self.QueueWaits,
		HolderReachable:    self.HolderReachable,
		HolderRestored:     self.HolderRestored,
		MigrationPending:   self.MigrationBytes > 0,
		MigrationByteCount: self.MigrationBytes,
		MigrationCount:     int32(min(max(self.Migrations, 0), math.MaxInt32)),
		Migration:          self.Migration,
		PairedCount:        int32(min(max(self.Paired, 0), math.MaxInt32)),
		PairingPending:     self.PairingPending,
		Switching:          self.Switching,
		SwitchingWaits:     self.SwitchingWaits,
		FinishingWrites:    self.FinishingWrites,
		HostedByteCount:    self.HostedBytes,
		IncludedByteCount:  self.IncludedBytes,
		CanMoveToHosted:    self.CanMoveToHosted,
		CanMoveHome:        self.CanMoveHome,
		MoveVersion:        self.MoveVersion,
		Apart:              self.Apart,
		ConflictCount:      int64(self.Conflicts),
	}
	self.PlanEnd.setStatus(status)
	return status
}
