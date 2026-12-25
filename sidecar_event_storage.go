//go:build !ios_extension

package sdk

import "math"

// SidecarStorageStatus is the snapshot carried by a storage event (§5.4, §18.5).
// A missing holder id and a zero deadline mean none. The queue count describes
// pending writes. Only the migration inventory supplies migration bytes.
// GraceReason is payment_failed where a failed payment began a lapse, on an
// Owner's or a Billing admin's device alone, and empty for every other reason,
// which the app does not name (DESIGN-UI.md ST14).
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
	GraceReason        string `json:"grace_reason,omitempty"`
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
	Format2            bool   `json:"format2,omitempty"`
	Format2Purge       bool   `json:"format2_purge,omitempty"`
	Format2Drop        bool   `json:"format2_drop,omitempty"`
	CacheByteCount     int64  `json:"cache_byte_count,omitempty"`
	CacheCapByteCount  int64  `json:"cache_cap_byte_count,omitempty"`
	QueuedCount        int32  `json:"queued_count,omitempty"`
	// Changes made for a store that left this device, which the storage it uses now does not hold: they stay on the
	// device, and ExportLeft writes them out.
	LeftCount int32 `json:"left_count,omitempty"`
	// Files and messages this device queued that ended refused in the last week with nobody waiting for the answer: it
	// sends none of them again. Then the newest's repo by the name it has here, "" for none known, its path, "" for a
	// message, and its code: EVS_QUEUE_UNCERTAIN where it may have arrived, so that the person asks before sending again.
	RefusedCount int32  `json:"refused_count,omitempty"`
	RefusedRepo  string `json:"refused_repo,omitempty"`
	RefusedPath  string `json:"refused_path,omitempty"`
	RefusedCode  string `json:"refused_code,omitempty"`
	// A repo whose branches come over from a store that left this device, by the name it has here, which its other
	// changes wait for, and how that goes: "moving" at the first try, else why the last one ended, "slow", "disk_full" or
	// "again", each tried again; "" for none.
	MovingRepo string `json:"moving_repo,omitempty"`
	MovingWait string `json:"moving_wait,omitempty"`
	// An import that brought a repo of the store back to an older history than this device had read: when its export was
	// taken, 0 for none, how many files' later versions this device keeps aside, which LeftCount counts too, and how
	// many it knew of and does not hold.
	ImportExportMillis int64 `json:"import_export_millis,omitempty"`
	ImportKeptCount    int32 `json:"import_kept_count,omitempty"`
	ImportUnkeptCount  int32 `json:"import_unkept_count,omitempty"`
	// Why the store this device holds did not open, "disk_full" or "again", each tried again; "" while it is open and for
	// a store another device holds.
	NotOpen         string `json:"not_open,omitempty"`
	HolderReachable bool   `json:"holder_reachable,omitempty"`
	// The holder neither answered nor failed a dial since this device started: nobody knows yet whether it is offline.
	HolderUnasked      bool   `json:"holder_unasked,omitempty"`
	MigrationPending   bool   `json:"migration_pending,omitempty"`
	MigrationByteCount int64  `json:"migration_byte_count,omitempty"`
	MigrationCount     int32  `json:"migration_count,omitempty"`
	Migration          string `json:"migration,omitempty"`
	PairedCount        int32  `json:"paired_count,omitempty"`
	PairingPending     bool   `json:"pairing_pending,omitempty"`
	// The store an export brought back beside the one in use: "unfinished", a restore that stopped, which the same Import
	// goes on with; "words", waiting for the 12 words; "window", the words given and the 72 hours running; "" for none.
	Restored string `json:"restored,omitempty"`
	// When its export was taken.
	RestoredExportMillis int64 `json:"restored_export_millis,omitempty"`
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
	GraceReason     string `json:"grace_reason,omitempty"`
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
	Format2         bool   `json:"format2,omitempty"`
	Format2Purge    bool   `json:"format2_purge,omitempty"`
	Format2Drop     bool   `json:"format2_drop,omitempty"`
	CacheBytes      int64  `json:"cache_bytes,omitempty"`
	CacheCapBytes   int64  `json:"cache_cap_bytes,omitempty"`
	Queued          int    `json:"queued,omitempty"`
	Left            int    `json:"left,omitempty"`
	Refused         int    `json:"refused,omitempty"`
	RefusedRepo     string `json:"refused_repo,omitempty"`
	RefusedPath     string `json:"refused_path,omitempty"`
	RefusedCode     string `json:"refused_code,omitempty"`
	MovingRepo      string `json:"moving_repo,omitempty"`
	MovingWait      string `json:"moving_wait,omitempty"`
	ImportExportMs  int64  `json:"import_export_ms,omitempty"`
	ImportKept      int    `json:"import_kept,omitempty"`
	ImportUnkept    int    `json:"import_unkept,omitempty"`
	NotOpen         string `json:"not_open,omitempty"`
	HolderReachable bool   `json:"holder_reachable,omitempty"`
	HolderUnasked   bool   `json:"holder_unasked,omitempty"`
	MigrationBytes  int64  `json:"migration_bytes,omitempty"`
	Migrations      int    `json:"migrations,omitempty"`
	Migration       string `json:"migration,omitempty"`
	Paired          int    `json:"paired,omitempty"`
	PairingPending  bool   `json:"pairing_pending,omitempty"`
	Restored        string `json:"restored,omitempty"`
	RestoredMs      int64  `json:"restored_export_ms,omitempty"`
}

func (self *sidecarControlEventStorage) boundStatus() *SidecarStorageStatus {
	if self == nil {
		return nil
	}
	return &SidecarStorageStatus{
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
		GraceReason:        self.GraceReason,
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
		Format2:            self.Format2,
		Format2Purge:       self.Format2Purge,
		Format2Drop:        self.Format2Drop,
		CacheByteCount:     self.CacheBytes,
		CacheCapByteCount:  self.CacheCapBytes,
		QueuedCount:        int32(min(max(self.Queued, 0), math.MaxInt32)),
		LeftCount:          int32(min(max(self.Left, 0), math.MaxInt32)),
		RefusedCount:       int32(min(max(self.Refused, 0), math.MaxInt32)),
		RefusedRepo:        self.RefusedRepo,
		RefusedPath:        self.RefusedPath,
		RefusedCode:        self.RefusedCode,
		MovingRepo:         self.MovingRepo,
		MovingWait:         self.MovingWait,
		ImportExportMillis: self.ImportExportMs,
		ImportKeptCount:    int32(min(max(self.ImportKept, 0), math.MaxInt32)),
		ImportUnkeptCount:  int32(min(max(self.ImportUnkept, 0), math.MaxInt32)),
		NotOpen:            self.NotOpen,
		HolderReachable:    self.HolderReachable,
		HolderUnasked:      self.HolderUnasked,
		MigrationPending:   self.MigrationBytes > 0,
		MigrationByteCount: self.MigrationBytes,
		MigrationCount:     int32(min(max(self.Migrations, 0), math.MaxInt32)),
		Migration:          self.Migration,
		PairedCount:        int32(min(max(self.Paired, 0), math.MaxInt32)),
		PairingPending:     self.PairingPending,

		Restored: self.Restored, RestoredExportMillis: self.RestoredMs,
	}
}
