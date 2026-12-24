//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_agent_settings_snapshot.go -- what Settings > Agents draws.

import (
	"strings"
)

// How finished work of a repository is merged. All its words are other
// people's: draw them as text.
type SidecarAgentApprovalRow struct {
	Key        string `json:"key"`
	Repository string `json:"repository"`
	// The work's branch goes from here to there, for a merge into Target.
	Remote      string `json:"remote"`
	Destination string `json:"destination"`
	Target      string `json:"target"`
	// merge or pull_request
	Practice string `json:"practice"`
	// Finish does it without asking, until AskRevoke.
	Standing bool `json:"standing"`
}

type SidecarAgentApprovalRowList struct {
	exportedList[*SidecarAgentApprovalRow]
}

func NewSidecarAgentApprovalRowList() *SidecarAgentApprovalRowList {
	return &SidecarAgentApprovalRowList{exportedList: *newExportedList[*SidecarAgentApprovalRow]()}
}

// A folder of this device that is watched.
type SidecarAgentFolderRow struct {
	Path string `json:"path"`
	// SidecarAgentFolderReady, SidecarAgentFolderIndexing or
	// SidecarAgentFolderUnavailable. The counts are of a ready one.
	State           string `json:"state"`
	FileCount       int64  `json:"file_count"`
	RepositoryCount int64  `json:"repository_count"`
	// "", SidecarAgentFolderPeriodic or SidecarAgentFolderCache
	Warning string `json:"warning"`
}

type SidecarAgentFolderRowList struct {
	exportedList[*SidecarAgentFolderRow]
}

func NewSidecarAgentFolderRowList() *SidecarAgentFolderRowList {
	return &SidecarAgentFolderRowList{exportedList: *newExportedList[*SidecarAgentFolderRow]()}
}

// A question before a change that costs more or can't be put back.
type SidecarAgentSettingsReview struct {
	// Names what is asked about, for Confirm.
	Revision string `json:"revision"`
	// SidecarAgentReviewHedge, SidecarAgentReviewRevoke or
	// SidecarAgentReviewRemove
	Kind string `json:"kind"`
	// The approval that is taken back, nil for another question.
	Approval *SidecarAgentApprovalRow `json:"approval"`
	// The folder that is watched no more.
	Path string `json:"path"`
}

// What Settings > Agents draws.
type SidecarAgentSettingsSnapshot struct {
	Version int64 `json:"version"`

	// The defaults of the person's runs. CanChange is false for a person with
	// nowhere to keep them, and always where this build only reads them
	// (ur.io's page): ChangeElsewhere, so say where they are changed.
	Read            *SidecarReadState `json:"read"`
	CanChange       bool              `json:"can_change"`
	ChangeElsewhere bool              `json:"change_elsewhere"`
	// The instructions, for the row that opens them (T34).
	InstructionsByteCount     int   `json:"instructions_byte_count"`
	InstructionsChangedMillis int64 `json:"instructions_changed_millis"`
	// SidecarAgentHedge* and SidecarAgentWhenBusy*, "" for a choice this version
	// does not know: say to update, and offer none.
	Hedge    string `json:"hedge"`
	WhenBusy string `json:"when_busy"`
	// 0 for limits this version does not know.
	DefaultMinutes     int64 `json:"default_minutes"`
	ProposalCapMinutes int64 `json:"proposal_cap_minutes"`
	NotifyFirstPass    bool  `json:"notify_first_pass"`

	// The weekly digest, at a day (0 is Sunday) and a time of this device.
	DigestRead   *SidecarReadState `json:"digest_read"`
	DigestOn     bool              `json:"digest_on"`
	DigestDay    int               `json:"digest_day"`
	DigestHour   int               `json:"digest_hour"`
	DigestMinute int               `json:"digest_minute"`

	// Repositories, with their standing approvals. More when LoadMoreApprovals
	// shows more.
	ApprovalsRead *SidecarReadState            `json:"approvals_read"`
	Approvals     *SidecarAgentApprovalRowList `json:"approvals"`
	ApprovalCount int                          `json:"approval_count"`
	MoreApprovals bool                         `json:"more_approvals"`

	// The folders of the query, and how many they are.
	FoldersRead *SidecarReadState          `json:"folders_read"`
	Folders     *SidecarAgentFolderRowList `json:"folders"`
	FolderCount int                        `json:"folder_count"`
	MoreFolders bool                       `json:"more_folders"`

	// nil for none
	Review *SidecarAgentSettingsReview `json:"review"`
	// The setting that Undo puts back, for a while after it was changed, "" for
	// none.
	UndoSetting string `json:"undo_setting"`

	// The last change that was not kept, and why, "" for none.
	ErrorSetting string `json:"error_setting"`
	ErrorId      string `json:"error_id"`
}

// The page as it is now, never nil.
func (self *SidecarAgentSettingsViewController) GetSnapshot() *SidecarAgentSettingsSnapshot {
	return self.GetSnapshotSince(0)
}

// The page as it is now, whole: its lists change seldom, and show a page at a
// time.
func (self *SidecarAgentSettingsViewController) GetSnapshotSince(heldVersion int64) *SidecarAgentSettingsSnapshot {
	now, version, _ := self.since(heldVersion)
	return now.snapshot(version)
}

func (self *sidecarAgentSettingsState) snapshot(version int64) *SidecarAgentSettingsSnapshot {
	snapshot := &SidecarAgentSettingsSnapshot{
		Version: version, Read: self.read.snapshot(), DigestRead: self.digestRead.snapshot(), ApprovalsRead: self.approvalsRead.snapshot(),
		FoldersRead: self.foldersRead.snapshot(), Approvals: NewSidecarAgentApprovalRowList(), Folders: NewSidecarAgentFolderRowList(),
		ErrorSetting: self.errorSetting, ErrorId: self.errorId, ChangeElsewhere: self.readOnly,
	}
	if self.defaults != nil && self.read.hidden == "" {
		snapshot.CanChange = self.canChange()
		snapshot.InstructionsByteCount = self.defaults.instructionsByteCount
		if !self.defaults.instructionsChangedTime.IsZero() {
			snapshot.InstructionsChangedMillis = self.defaults.instructionsChangedTime.UnixMilli()
		}
		if parallel := self.parallelNow(); parallel != nil {
			snapshot.Hedge, snapshot.WhenBusy = parallel.hedge, parallel.whenBusy
		}
		if deadlines := self.deadlinesNow(); deadlines != nil {
			snapshot.DefaultMinutes, snapshot.ProposalCapMinutes = deadlines.defaultMinutes, deadlines.proposalCapMinutes
			snapshot.NotifyFirstPass = deadlines.notifyFirstPass
		}
	}
	if digest := self.digestNow(); digest != nil && self.digestRead.hidden == "" {
		snapshot.DigestOn, snapshot.DigestDay, snapshot.DigestHour, snapshot.DigestMinute = digest.on, digest.day, digest.hour, digest.minute
	}
	if self.approvalsRead.hidden == "" {
		snapshot.ApprovalCount = len(self.approvals)
		snapshot.MoreApprovals = self.approvalsShown < len(self.approvals)
		for _, approval := range self.approvals[:min(self.approvalsShown, len(self.approvals))] {
			snapshot.Approvals.Add(approval.row())
		}
	}
	if self.foldersRead.hidden == "" {
		words := strings.Fields(strings.ToLower(self.folderQuery))
		for _, folder := range self.folders {
			if !folder.matches(words) {
				continue
			}
			snapshot.FolderCount += 1
			if snapshot.FolderCount <= self.foldersShown {
				snapshot.Folders.Add(&SidecarAgentFolderRow{
					Path: folder.path, State: folder.state, FileCount: folder.fileCount, RepositoryCount: folder.repositoryCount, Warning: folder.warning,
				})
			}
		}
		snapshot.MoreFolders = self.foldersShown < snapshot.FolderCount
	}
	if review := self.review; review != nil {
		snapshot.Review = &SidecarAgentSettingsReview{Revision: self.reviewRevision(), Kind: review.kind, Path: review.path}
		if review.kind == SidecarAgentReviewRevoke {
			snapshot.Review.Approval = review.approval.row()
		}
	}
	if self.undo != nil {
		snapshot.UndoSetting = self.undo.setting
	}
	return snapshot
}

func (self sidecarAgentApproval) row() *SidecarAgentApprovalRow {
	return &SidecarAgentApprovalRow{
		Key: self.key(), Repository: sidecarShownText(self.repository), Remote: sidecarShownText(self.remote),
		Destination: sidecarShownText(self.destination), Target: sidecarShownText(self.target), Practice: self.practice, Standing: self.standing,
	}
}
