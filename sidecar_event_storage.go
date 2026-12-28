//go:build !ios_extension

package sdk

import (
	"math"
	"time"
)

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
	CacheByteCount     int64  `json:"cache_byte_count,omitempty"`
	CacheCapByteCount  int64  `json:"cache_cap_byte_count,omitempty"`
	QueuedCount        int32  `json:"queued_count,omitempty"`
	// why the queued changes wait, a SidecarStorageWaits* value
	QueueWaitsId string `json:"queue_waits_id,omitempty"`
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
	// this device's store came back from an export and is still locked, so no network is started in it
	HolderRestored bool `json:"holder_restored,omitempty"`
	// The holder neither answered nor failed a dial since this device started: nobody knows yet whether it is offline.
	HolderUnasked      bool   `json:"holder_unasked,omitempty"`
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
	// with SidecarStorageApartSomeLeft: the names of the repositories that didn't all come in, one a line, and how many
	// more there are than are named
	ApartRepos     string `json:"apart_repos,omitempty"`
	ApartMoreCount int64  `json:"apart_more_count,omitempty"`
	// where bringing this device's own storage into its network's stands, a SidecarStorageJoin* value, "" for none of its own
	JoinStage string `json:"join_stage,omitempty"`
	// what holds the network's storage meanwhile, a SidecarStorageHolder* value for the kind, and whether the page is to
	// open by itself
	JoinHolderName string `json:"join_holder_name,omitempty"`
	JoinHolderKind string `json:"join_holder_kind,omitempty"`
	JoinOpens      bool   `json:"join_opens,omitempty"`
	JoinStays      bool   `json:"join_stays,omitempty"`
	// further devices may keep full copies of the network's storage, and how many do
	CopiesOffered bool  `json:"copies_offered,omitempty"`
	CopyCount     int64 `json:"copy_count,omitempty"`
	// this device has one with changes that the storage doesn't have: its page is this person's too, Owner or not
	CopyStays bool `json:"copy_stays,omitempty"`
	// the changes made here while the storage's device was away that it didn't take (SidecarStorageConflict)
	ConflictCount int64 `json:"conflict_count,omitempty"`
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
	CacheBytes      int64  `json:"cache_bytes,omitempty"`
	CacheCapBytes   int64  `json:"cache_cap_bytes,omitempty"`
	Queued          int    `json:"queued,omitempty"`
	QueueWaits      string `json:"queue_waits,omitempty"`
	Conflicts       int    `json:"conflicts,omitempty"`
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
	HolderRestored  bool   `json:"holder_restored,omitempty"`
	HolderUnasked   bool   `json:"holder_unasked,omitempty"`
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

	MoveVersion    int64  `json:"move_version,omitempty"`
	Apart          string `json:"apart,omitempty"`
	ApartRepos     string `json:"apart_repos,omitempty"`
	ApartMoreCount int64  `json:"apart_more_count,omitempty"`
	JoinStage      string `json:"join_stage,omitempty"`
	JoinHolder     string `json:"join_holder,omitempty"`
	JoinHolderKind string `json:"join_holder_kind,omitempty"`
	JoinOpens      bool   `json:"join_opens,omitempty"`
	JoinStays      bool   `json:"join_stays,omitempty"`
	CopiesOffered  bool   `json:"copies_offered,omitempty"`
	Copies         int    `json:"copies,omitempty"`
	CopyStays      bool   `json:"copy_stays,omitempty"`
	Restored       string `json:"restored,omitempty"`
	RestoredMs     int64  `json:"restored_export_ms,omitempty"`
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
		CacheByteCount:     self.CacheBytes,
		CacheCapByteCount:  self.CacheCapBytes,
		QueuedCount:        int32(min(max(self.Queued, 0), math.MaxInt32)),
		QueueWaitsId:       self.QueueWaits,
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
		HolderRestored:     self.HolderRestored,
		HolderUnasked:      self.HolderUnasked,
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
		ApartRepos:         self.ApartRepos,
		ApartMoreCount:     self.ApartMoreCount,
		JoinStage:          self.JoinStage,
		JoinHolderName:     sidecarShownName(self.JoinHolder),
		JoinHolderKind:     self.JoinHolderKind,
		JoinOpens:          self.JoinOpens,
		JoinStays:          self.JoinStays,
		CopiesOffered:      self.CopiesOffered,
		CopyCount:          int64(self.Copies),
		CopyStays:          self.CopyStays,
		ConflictCount:      int64(self.Conflicts),

		Restored: self.Restored, RestoredExportMillis: self.RestoredMs,
	}
	self.PlanEnd.setStatus(status)
	return status
}
