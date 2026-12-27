//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_conflict_choices.go -- what the person can choose for a change that isn't in the storage, in the page's
// order, with the question that stands before a choice which can't be taken back or puts one version in the other's place.

// What is asked before a choice (SidecarStorageConflictChoice.AsksId).
const (
	// nothing is lost by it: there is no question
	SidecarStorageConflictAsksNothing = ""
	// this device's version comes in the place of the other one
	SidecarStorageConflictAsksKeep = "keep"
	// the same, and this device had deleted the file: it goes everywhere
	SidecarStorageConflictAsksKeepDeleted = "keep_deleted"
	// what was changed here is lost
	SidecarStorageConflictAsksTake = "take"
	// the only version goes
	SidecarStorageConflictAsksDelete = "delete"
)

// What a choice's button says (SidecarStorageConflictChoice.LabelId): its SidecarStorageConflictTake* value, or one of these
// where the version is a deletion.
const (
	// mine: the file stays deleted
	SidecarStorageConflictLabelKeepDeleted = "keep_deleted"
	// mine: the file, deleted elsewhere, comes back
	SidecarStorageConflictLabelBringBack = "bring_back"
	// theirs: the file that was deleted here is kept
	SidecarStorageConflictLabelKeepFile = "keep_file"
	// delete: the deletion is forgotten, and nothing is lost
	SidecarStorageConflictLabelForget = "forget"
)

type SidecarStorageConflictChoice struct {
	// what SettleConflict takes, a SidecarStorageConflictTake* value
	TakeId  string `json:"take_id"`
	LabelId string `json:"label_id"`
	// a SidecarStorageConflictAsks* value
	AsksId string `json:"asks_id"`
	// content is lost by it: the button has the colour for that
	Danger bool `json:"danger"`
	// the question says that the version it replaces is not kept
	KeepsNoOldVersions bool `json:"keeps_no_old_versions"`
	// the question says that the other version can't be read now
	TheirsUnseen bool `json:"theirs_unseen"`
	// it may be in the storage already, and would be there twice: a line over the button
	MayBeTwice bool `json:"may_be_twice"`
}

type SidecarStorageConflictChoiceList struct {
	exportedList[*SidecarStorageConflictChoice]
}

func NewSidecarStorageConflictChoiceList() *SidecarStorageConflictChoiceList {
	return &SidecarStorageConflictChoiceList{exportedList: *newExportedList[*SidecarStorageConflictChoice]()}
}

func (self *sidecarStorageConflictFound) choices() *SidecarStorageConflictChoiceList {
	choices := NewSidecarStorageConflictChoiceList()
	theirsRemoved := self.theirs != nil && self.theirs.gone()
	for _, takeId := range []string{
		SidecarStorageConflictTakeAgain, SidecarStorageConflictTakeMine, SidecarStorageConflictTakeTheirs, SidecarStorageConflictTakeBoth,
		SidecarStorageConflictTakeDelete,
	} {
		if !self.offers(takeId) {
			continue
		}
		choice := &SidecarStorageConflictChoice{TakeId: takeId, LabelId: takeId}
		switch takeId {
		case SidecarStorageConflictTakeAgain:
			choice.MayBeTwice = sidecarStorageConflictReasonOf(self.reason) == SidecarStorageConflictReasonUncertain
		case SidecarStorageConflictTakeMine:
			choice.KeepsNoOldVersions = self.theirs != nil && self.theirs.versionless
			switch {
			case self.removed:
				choice.LabelId, choice.AsksId, choice.Danger = SidecarStorageConflictLabelKeepDeleted, SidecarStorageConflictAsksKeepDeleted, true
			case theirsRemoved:
				choice.LabelId = SidecarStorageConflictLabelBringBack
			default:
				choice.AsksId = SidecarStorageConflictAsksKeep
			}
		case SidecarStorageConflictTakeTheirs:
			if self.removed {
				choice.LabelId = SidecarStorageConflictLabelKeepFile
			} else {
				choice.AsksId, choice.Danger, choice.TheirsUnseen = SidecarStorageConflictAsksTake, true, self.theirs == nil
			}
		case SidecarStorageConflictTakeDelete:
			if self.removed {
				choice.LabelId = SidecarStorageConflictLabelForget
			} else {
				choice.AsksId, choice.Danger = SidecarStorageConflictAsksDelete, true
			}
		}
		choices.Add(choice)
	}
	return choices
}
