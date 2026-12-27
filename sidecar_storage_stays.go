//go:build !ios_extension

package sdk

// sidecar_storage_stays.go -- what a move of the storage leaves where it is, since it is
// another member's (owner decision 1619): whose it is, said before the yes and at the end,
// and the move that such a member's own device makes later by itself.

import (
	"time"
)

// The person's own passwords, mail and sessions, which their device brings by itself to
// where the network's storage has gone (SidecarStorageMove.DirectionId). Nobody was asked,
// so nothing is offered or taken back.
const SidecarStorageMoveDirectionPart = "part"

// Whose folders stay, as the core names them (its StorageStaysMember).
type sidecarMigrationStay struct {
	Name string `json:"name,omitempty"`
	// the person's own, which only the device of this name can move
	Device bool `json:"device,omitempty"`
	// no device that is left can open or move them
	NoDevice bool `json:"no_device,omitempty"`
}

func (self *SidecarMigration) setStays(stays []*sidecarMigrationStay, deleteTime *time.Time) {
	self.stays, self.staysDeletesAtMillis = stays, 0
	if deleteTime != nil {
		self.staysDeletesAtMillis = sidecarMillisOf(*deleteTime)
	}
}

// Fills whose folders stay, and what a part of the person's own allows.
func (self *sidecarMoveReading) setStays() {
	migration, move := self.migration, &self.move
	move.StaysNames, move.StaysDeviceNames, move.StaysLostNames = NewStringList(), NewStringList(), NewStringList()
	for _, stay := range migration.stays {
		if stay == nil {
			continue
		}
		names := move.StaysNames
		switch {
		case stay.NoDevice:
			names = move.StaysLostNames
		case stay.Device:
			names = move.StaysDeviceNames
		}
		name := sidecarShownName(stay.Name)
		if !names.Contains(name) {
			names.Add(name)
		}
	}
	if 0 < len(migration.stays) {
		move.StaysDeletesAtMillis = migration.staysDeletesAtMillis
	}
	move.JoinsAdmins = move.JoinsAdmins || migration.joinsAdmins
	if move.DirectionId == SidecarStorageMoveDirectionPart {
		// a folder that is closed for its move would stay closed
		move.CanPause, move.CanCancel = false, false
	}
}

// What of the plan the person says yes to.
func (self *sidecarMoveReading) addStays(add func(text string)) {
	for _, names := range []*StringList{self.move.StaysNames, self.move.StaysDeviceNames, self.move.StaysLostNames} {
		add("stays")
		for _, name := range names.getAll() {
			add(name)
		}
	}
	if self.move.JoinsAdmins {
		add("joins")
	}
}

// Whose folders stay where the storage comes from, what brings them, and until when.
func (self *sidecarMoveWriter) stays() {
	move, before := self.move, self.move.Lines.Len()
	held := move.From != nil && move.From.StoreId != SidecarStorageStoreHosted
	say := func(wordId string, toneId string, names *StringList) {
		if names == nil || names.Len() == 0 {
			return
		}
		if names.Contains("") {
			// one without a name can't be listed
			wordId, names = wordId+"_unnamed", nil
		}
		name := ""
		if held {
			wordId, name = wordId+"_device", move.From.Name
		}
		line := self.device(wordId, toneId, name)
		if names != nil {
			line.Names.addAll(names.getAll()...)
		}
	}
	say("storage_stays_people", SidecarStorageLineToneCaution, move.StaysNames)
	say("storage_stays_devices", SidecarStorageLineToneCaution, move.StaysDeviceNames)
	if held && before < move.Lines.Len() {
		self.device("storage_stays_keep_on", SidecarStorageLineToneNone, move.From.Name)
	}
	say("storage_stays_lost", SidecarStorageLineToneCaution, move.StaysLostNames)
	if 0 < move.StaysDeletesAtMillis && before < move.Lines.Len() {
		self.line("storage_stays_until", SidecarStorageLineToneCaution).AtMillis = move.StaysDeletesAtMillis
	}
}

// The person's own part, which goes by itself.
func (self *sidecarMoveWriter) part() {
	move := self.move
	say := func(wordId string, toneId string) {
		if move.To != nil && move.To.StoreId != SidecarStorageStoreHosted {
			self.device(wordId, toneId, move.To.Name)
			return
		}
		self.line(wordId+"_urnetwork", toneId)
	}
	switch move.StepId {
	case SidecarStorageMoveStepMoving, SidecarStorageMoveStepPaused, SidecarStorageMoveStepFailed:
		if move.StepId == SidecarStorageMoveStepFailed {
			self.failed()
		} else {
			say("storage_part_moving", SidecarStorageLineToneTitle)
		}
		if move.StepId == SidecarStorageMoveStepPaused {
			self.line("storage_move_paused", SidecarStorageLineToneWaiting)
		} else if move.StepId == SidecarStorageMoveStepMoving {
			self.waits()
		}
		self.progress()
		self.line("storage_move_kept_until", SidecarStorageLineToneQuiet)
		self.runs()
	case SidecarStorageMoveStepDone:
		say("storage_part_done", SidecarStorageLineToneGood)
		self.button(SidecarStorageActionLeave, "done", false, true)
	}
}
