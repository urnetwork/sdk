//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_view_controller.go -- Account > Storage (DESIGN-UI.md ST2 to
// ST5, ST17): where the network's data lives, this device's part of it and its
// cap, what waits for the holder, a phone's own backup, an export, and the
// person's git repositories (sidecar_storage_repositories.go).
//
// The storage tells of its changes, so nothing here polls. A part that could
// not be read is listed in UnreadPartIds: what it last said stays, and nothing
// is done with it. An act that was refused says why in the core's words, and
// one whose answer was lost is not made again: the storage is read again.
//
// Only what is true of this device's backup is said of it: Backup is nil until
// the app has given the sdk a way to put the store there, and Applied is false
// until that was done.

import (
	"context"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageViewListener interface {
	StorageViewChanged()
}

// What was asked of the storage (SidecarStorageSnapshot.ActId).
const (
	SidecarStorageActNone   = ""
	SidecarStorageActCap    = "cap"
	SidecarStorageActBackup = "backup"
	// a repository that is kept offline, or not any more
	SidecarStorageActOffline = "offline"
)

// How an export goes (SidecarStorageExport.StateId).
const (
	SidecarStorageExportRunning = "running"
	SidecarStorageExportDone    = "done"
	// ResumeExport goes on where it stopped, in the same folder
	SidecarStorageExportFailed = "failed"
)

// A phone's own backup of the store it holds, sealed.
type SidecarStorageBackup struct {
	On bool `json:"on"`
	// the phone's backup has the store in it as On says. Until then say nothing
	// of a backup but that it is not set up
	Applied bool `json:"applied"`
}

// The export this app runs, or the last it ran.
type SidecarStorageExport struct {
	// a SidecarStorageExport* value
	StateId     string `json:"state_id"`
	ObjectCount int64  `json:"object_count"`
	ByteCount   int64  `json:"byte_count"`
	// what this run wrote, and what was in the folder already
	WrittenByteCount int64 `json:"written_byte_count"`
	KeptByteCount    int64 `json:"kept_byte_count"`
	// not 0 once it is done: "Part of your storage can't be read any more where it was kept, so it's missing here."
	LeftOutCount int64 `json:"left_out_count"`
	// why it failed, in the core's words
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
}

// The page as it is now.
type SidecarStorageSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// nil when the storage does not say enough of it: "Your storage couldn't be
	// read"
	Where *SidecarStorageWhere `json:"where"`
	// Where is nil because the network's plan isn't known yet, which isn't a failed read: "It isn't known yet where your data
	// lives." It is told once the plan is, with nothing to press
	WhereNotKnown bool `json:"where_not_known"`
	// this device started over, and goes on in the storage that Where names, another device's: the page says so below it
	// for as long as the old device is kept here
	JoinedAfterStartOver bool `json:"joined_after_start_over"`
	// nil where this device has none
	Part *SidecarStoragePart `json:"part"`
	// nil while nothing waits, and while Moving says more
	Sync *SidecarStorageSync `json:"sync"`
	// nil while this device's storage doesn't move
	Moving *SidecarStorageMoving `json:"moving"`
	// a SidecarStorageApart* value, whose sentence stands below Where, "" for none
	ApartId string `json:"apart_id"`
	// with SidecarStorageApartSomeLeft the names below its sentence, and how many more there are
	ApartNames     *StringList `json:"apart_names"`
	ApartMoreCount int64       `json:"apart_more_count"`
	// this device has a storage of its own beside its network's: where bringing it in stands, a SidecarStorageJoin* value,
	// whose row opens OpenStorageJoinViewController; "" for none. The row's line names what holds the network's storage: a
	// SidecarStorageHolder* value for the kind, and its name, "" for our servers
	JoinStateId      string `json:"join_state_id"`
	JoinHolderKindId string `json:"join_holder_kind_id"`
	JoinHolderName   string `json:"join_holder_name"`
	// "Bring files back" opens OpenStorageBringBackViewController
	CanBringBack bool `json:"can_bring_back"`
	// "Full copies" opens OpenStorageCopiesViewController, with how many there are. 0: "Your files are on one device only."
	CanKeepCopies bool  `json:"can_keep_copies"`
	CopyCount     int64 `json:"copy_count"`
	// the changes made here that aren't in the storage, whose row opens the list of them (OpenStorageConflictsViewController)
	ConflictCount int64 `json:"conflict_count"`
	// why the storage that this device is to hold isn't open, a SidecarStorageNotOpen* value, "" while it is and where it
	// holds none
	NotOpenId string `json:"not_open_id"`
	// what is stored with our servers, and what the plan includes of it without credit,
	// 0 for not known: "3.2 GB of 10 GB included"
	HostedByteCount   int64 `json:"hosted_byte_count"`
	IncludedByteCount int64 `json:"included_byte_count"`
	// the plan includes storage with our servers and this person's is on their own
	// device: "Move to URnetwork" opens the move's page, which calls LookForPro
	CanMoveToHosted bool `json:"can_move_to_hosted"`
	// our servers have the network's storage and it can go home: "Move to this device"
	// opens the move's page, which calls LookForHome
	CanMoveHome bool `json:"can_move_home"`
	// this Owner's storage is on one of their devices: "Move to another device" opens
	// the move's page, which calls LookForDevice
	CanMoveToDevice bool `json:"can_move_to_device"`
	// the card at the top of the page after a plan's end, nil for none
	PlanEnd *SidecarStoragePlanEnd `json:"plan_end"`
	// "Storage full on nas", "" while it is not
	FullHolderName string `json:"full_holder_name"`
	// nil where this device's store goes into no backup
	Backup *SidecarStorageBackup `json:"backup"`
	// the store came back from a phone's backup and its keys did not: recovery
	// brings them
	KeysMissing bool `json:"keys_missing"`
	// Paired devices (ST18) opens, and how many there are
	CanPair     bool  `json:"can_pair"`
	PairedCount int64 `json:"paired_count"`
	// the person is an Owner, who may choose the store indexer (ST6)
	CanChooseIndexer bool `json:"can_choose_indexer"`
	// the store may be exported, and the holder an export waits for while it is
	// away
	CanExport          bool   `json:"can_export"`
	ExportWaitsForName string `json:"export_waits_for_name"`
	// nil before the first
	Export *SidecarStorageExport `json:"export"`
	// the parts that could not be read: status, migrations, pairings, backup
	UnreadPartIds *StringList `json:"unread_part_ids"`
	// what is being saved, a SidecarStorageAct* value
	ActId string `json:"act_id"`
	// a SidecarStorageNotice* value, of the act NoticeActId, and the core's words
	NoticeId    string `json:"notice_id"`
	NoticeActId string `json:"notice_act_id"`
	NoticeText  string `json:"notice_text"`
	// the git repositories, with a read of their own
	Repositories *SidecarStorageRepositories `json:"repositories"`
}

// The storage as this page shows it.
type sidecarStorageReading struct {
	status        *SidecarStorageStatus
	unreadPartIds []string
	backup        *SidecarStorageBackup
	canPair       bool
	// Sidecar.StorageStartId's SidecarStorageStartJoined
	joined bool
	// the core's StorageKeysMissing
	keysMissing bool
	export      *SidecarStorageExport
	// the export's folder, "" for none
	exportDir string
	// a browser that does not hold the store: only the one it holds leaves it
	noExport bool
	// the storage of a device that is out of the network, which the person can export and nothing more
	// (sidecar_storage_signed_out.go)
	signedOut bool
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageViewSource interface {
	// calls changed when the storage may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	// the storage as last read, at once; nil when it was not read yet. With a
	// reading an error says its status is old
	reading() (*sidecarStorageReading, error)
	// reads it again, and returns once that ended
	refresh(ctx context.Context) error
	// whether the person is an Owner on this device
	owns(ctx context.Context) (bool, error)
	setCap(ctx context.Context, partId string, byteCount int64) (*SidecarResult, error)
	setBackup(ctx context.Context, on bool) (*SidecarResult, error)
	// begins an export into dir, which goes on after the page
	export(dir string)
	sidecarStorageRepositorySource
	sidecarStorageKeptSource
}

// How often a page that shows reads again what nothing tells of (readWhileShown).
const sidecarStorageReadInterval = 10 * time.Second

type sidecarStorageViewState struct {
	read    sidecarRead
	reading sidecarStorageReading
	owns    bool

	actId       string
	noticeId    string
	noticeActId string
	noticeText  string

	repositories sidecarStorageRepositoriesState
	kept         sidecarStorageKept
}

type SidecarStorageViewController struct {
	*sidecarView[sidecarStorageViewState]
	source sidecarStorageViewSource
	told   sidecarViewFold

	// the goroutine's own
	refreshes  sidecarViewAsks
	owners     sidecarViewAsks
	acts       sidecarViewSends
	answeredAt time.Time

	repositories *sidecarReader[sidecarStorageViewState, *sidecarStorageRepositoriesReading]
	makes        sidecarViewSends

	keeps      sidecarViewAsks
	keepsAgain bool
}

func newSidecarStorageViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageViewSource,
	settings *sidecarViewSettings,
) *SidecarStorageViewController {
	self := &SidecarStorageViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarStorageViewState{}, sidecarViewHooks[sidecarStorageViewState]{
		member: member,
		left: func(state *sidecarStorageViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.repositories.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		forget: func(state *sidecarStorageViewState) {
			if state.read.hidden != "" {
				state.reading = sidecarStorageReading{}
				state.owns = false
				state.kept = sidecarStorageKept{}
			}
			if state.read.hidden != "" || state.repositories.read.hidden != "" {
				state.repositories.reading = sidecarStorageRepositoriesReading{}
				state.repositories.answer = nil
			}
		},
	})
	self.repositories = self.newRepositoriesReader()
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageViewController) AddListener(listener SidecarStorageViewListener) Sub {
	return self.listen(listener.StorageViewChanged)
}

func (self *SidecarStorageViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.told.do(self.do, self.take)
	})
	self.take()
	self.askOwner()
	self.repositories.ask(false)
	go self.readWhileShown(ctx)
}

// Nothing tells that a store grew, nor that a list which could not be read would be read now, as once a device that signed in
// has its keys. Both are read again while the page shows.
func (self *SidecarStorageViewController) readWhileShown(ctx context.Context) {
	for sidecarViewWait(ctx, sidecarStorageReadInterval) == nil {
		self.do(func() {
			if ctx.Err() != nil {
				return
			}
			// the page's own reads, which hold no keychain open as the person's do
			self.asking(true, func() {
				if !self.refreshes.asking() {
					self.refresh(false)
				}
				if self.current().repositories.read.failed {
					self.repositories.ask(false)
				}
			})
		})
	}
}

func (self *SidecarStorageViewController) askOwner() {
	sidecarViewAsk(self.sidecarView, &self.owners, self.source.owns, func(owns bool, err error) {
		if err == nil {
			self.change(func(state *sidecarStorageViewState) { state.owns = owns })
		}
	})
}

// Shows the storage as it was last read.
func (self *SidecarStorageViewController) take() {
	reading, err := self.source.reading()
	if reading == nil && err == nil {
		// not read yet
		return
	}
	if err == nil {
		self.answeredAt = time.Now()
	}
	hidden := false
	self.change(func(state *sidecarStorageViewState) {
		hidden = sidecarReadHeld(state, sidecarStorageReadOf, reading != nil, err, self.answeredAt, func() bool {
			state.reading = *reading
			return false
		})
	})
	if hidden {
		self.forgetState()
	} else {
		self.askKept()
	}
	if reading != nil && self.current().repositories.read.hidden != "" {
		// this device was not set up yet when they were asked for
		self.repositories.ask(false)
	}
}

func sidecarStorageReadOf(state *sidecarStorageViewState) *sidecarRead {
	return &state.read
}

// Reads the storage again: the person's Retry or pull.
func (self *SidecarStorageViewController) Refresh() {
	self.do(func() {
		self.refresh(true)
		self.repositories.ask(true)
	})
}

func (self *SidecarStorageViewController) refresh(asked bool) {
	self.change(func(state *sidecarStorageViewState) { state.read.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
		return true, self.source.refresh(ctx)
	}, func(refreshed bool, err error) {
		if err != nil {
			self.change(func(state *sidecarStorageViewState) { state.read.fail(err, self.answeredAt) })
			return
		}
		self.take()
	})
	self.askOwner()
}

// What follows from a cap of byteCount on this device's part, a
// SidecarStorageCap* value; 0 is no cap.
func (self *SidecarStorageViewController) GetCapEffect(byteCount int64) string {
	part := sidecarStoragePartOf(self.current().reading.status)
	if part == nil {
		return SidecarStorageCapFits
	}
	return part.capEffect(byteCount)
}

// Saves the cap of this device's part, the SidecarStoragePart* it was chosen
// for; 0 is no cap, and SidecarStorageCapUsual a cache's usual size.
func (self *SidecarStorageViewController) SaveCap(partId string, byteCount int64) {
	self.do(func() {
		part := sidecarStoragePartOf(self.current().reading.status)
		if part == nil || part.Id != partId || !part.takesCap(byteCount) || byteCount == part.CapByteCount {
			return
		}
		self.act(SidecarStorageActCap, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.setCap(ctx, partId, byteCount)
		}, nil)
	})
}

// Whether this phone's own backup takes the store it holds.
func (self *SidecarStorageViewController) SetBackupOn(on bool) {
	self.do(func() {
		backup := self.current().reading.backup
		if backup == nil || backup.On == on {
			return
		}
		self.act(SidecarStorageActBackup, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.setBackup(ctx, on)
		}, nil)
	})
}

// Makes one change of the storage, while its status is as it was last read. made, nil for none, is what the page shows of
// it at once.
func (self *SidecarStorageViewController) act(actId string, act func(ctx context.Context) (*SidecarResult, error), made func(state *sidecarStorageViewState)) {
	if state := self.current(); state.actId != "" || state.read.failed {
		return
	}
	self.change(func(state *sidecarStorageViewState) {
		state.actId = actId
		state.noticeId, state.noticeActId, state.noticeText = SidecarStorageNoticeNone, "", ""
	})
	sidecarViewSend(self.sidecarView, &self.acts, act, func(result *SidecarResult, err error) {
		self.change(func(state *sidecarStorageViewState) {
			state.actId = ""
			state.noticeId, state.noticeText = sidecarStorageNoticeOf(result, err)
			if state.noticeId != "" {
				state.noticeActId = actId
			}
			if made != nil && err == nil && result.Ok {
				made(state)
			}
		})
		if self.stopped {
			// start takes what the page shows then
			return
		}
		self.take()
		if err != nil || !result.Ok {
			self.refresh(false)
		}
	})
}

// The notice was seen.
func (self *SidecarStorageViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarStorageViewState) {
			state.noticeId, state.noticeActId, state.noticeText = SidecarStorageNoticeNone, "", ""
		})
	})
}

// Exports the store, sealed, into the folder the person chose. It goes on when
// the page closes, for as long as the app runs.
func (self *SidecarStorageViewController) StartExport(dir string) {
	self.do(func() {
		reading := &self.current().reading
		if dir == "" || !reading.canExport() || reading.exportWaitsFor() != "" || reading.exporting() {
			return
		}
		self.source.export(dir)
		self.take()
	})
}

// Goes on with the export that failed, in its folder.
func (self *SidecarStorageViewController) ResumeExport() {
	self.do(func() {
		if reading := &self.current().reading; reading.export != nil && reading.export.StateId == SidecarStorageExportFailed {
			self.StartExport(reading.exportDir)
		}
	})
}

// A store in the network's own hands can be exported, the hosted one cannot.
func (self *sidecarStorageReading) canExport() bool {
	return self.status != nil && !self.noExport && (self.status.Mode == SidecarStorageStoreIsland || self.status.Mode == SidecarStorageStoreNetwork)
}

// The holder an export waits for while it is away, "" for none.
func (self *sidecarStorageReading) exportWaitsFor() string {
	if !self.canExport() || self.status.HolderThis || self.status.HolderReachable || self.status.Mode == SidecarStorageStoreIsland {
		return ""
	}
	return sidecarShownName(self.status.Holder)
}

func (self *sidecarStorageReading) exporting() bool {
	return self.export != nil && self.export.StateId == SidecarStorageExportRunning
}

// The page now.
func (self *SidecarStorageViewController) GetSnapshot() *SidecarStorageSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, for an app that holds version.
func (self *SidecarStorageViewController) GetSnapshotSince(version int64) *SidecarStorageSnapshot {
	state, nowVersion, _ := self.since(version)
	reading := &state.reading
	snapshot := &SidecarStorageSnapshot{
		Version:            nowVersion,
		Read:               state.read.snapshot(),
		Where:              sidecarStorageWhereOf(reading.status),
		Part:               sidecarStoragePartOf(reading.status),
		Sync:               sidecarStorageSyncOf(reading.status),
		Moving:             sidecarStorageMovingOf(reading.status),
		ApartId:            sidecarStorageApartOf(reading.status),
		ConflictCount:      sidecarStorageConflictCountOf(reading.status),
		NotOpenId:          state.kept.notOpenId,
		FullHolderName:     sidecarStorageFullHolder(reading.status),
		Backup:             reading.backup,
		CanPair:            reading.canPair,
		CanExport:          reading.canExport(),
		ExportWaitsForName: reading.exportWaitsFor(),
		Export:             reading.export,
		UnreadPartIds:      NewStringList(),
		ActId:              state.actId,
		NoticeId:           state.noticeId,
		NoticeActId:        state.noticeActId,
		NoticeText:         state.noticeText,
		Repositories:       state.repositories.snapshot(&state.kept, sidecarStorageCanKeepOffline(reading.status)),
	}
	snapshot.UnreadPartIds.addAll(reading.unreadPartIds...)
	snapshot.ApartNames, snapshot.ApartMoreCount = sidecarStorageApartNamesOf(reading.status)
	if snapshot.Moving != nil {
		snapshot.Sync = nil
	}
	if status := reading.status; status != nil {
		snapshot.WhereNotKnown = status.Mode == ""
		snapshot.JoinedAfterStartOver = reading.joined && snapshot.Where != nil && snapshot.Where.HolderName != "" && !snapshot.Where.HolderThis
		snapshot.KeysMissing = reading.keysMissing
		snapshot.PairedCount = int64(status.PairedCount)
		snapshot.HostedByteCount, snapshot.IncludedByteCount = status.HostedByteCount, status.IncludedByteCount
		snapshot.CanMoveToHosted, snapshot.CanMoveHome = status.CanMoveToHosted, status.CanMoveHome
		snapshot.PlanEnd = sidecarStoragePlanEndOf(status, time.Now())
		snapshot.JoinStateId = sidecarStorageJoinStateOf(status.JoinStage, status.JoinStays)
		snapshot.JoinHolderKindId, snapshot.JoinHolderName = status.JoinHolderKind, status.JoinHolderName
		snapshot.CanBringBack = status.Mode != "" && !status.HolderRestored
		snapshot.CanKeepCopies, snapshot.CopyCount = status.CopiesOffered && (state.owns || status.CopyStays), status.CopyCount
		snapshot.CanChooseIndexer = state.owns && status.Mode != "" && status.Mode != SidecarStorageStoreHosted
		snapshot.CanMoveToDevice = snapshot.CanChooseIndexer
	}
	if reading.signedOut {
		// no cap to choose, and nothing to bring back into a network that this device isn't in
		snapshot.Part, snapshot.CanBringBack = nil, false
	}
	return snapshot
}
