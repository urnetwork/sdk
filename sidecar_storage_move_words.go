//go:build !ios_extension

package sdk

// sidecar_storage_move_words.go -- what the move's page says and offers, for every
// direction: SidecarStorageMove.Lines and Buttons, each in the order that it is drawn.
// One set of words: a state that two directions have is one sentence. The lists of the
// page (Devices, Rows, Left, TurnOn), a clash and a review stay fields of their own.

// Writes one page of a move whose other fields are set.
type sidecarMoveWriter struct {
	move *SidecarStorageMove
}

func (self *sidecarMoveWriter) line(wordId string, toneId string) *SidecarStorageLine {
	line := &SidecarStorageLine{WordId: wordId, ToneId: toneId, Names: NewStringList()}
	self.move.Lines.Add(line)
	return line
}

// A sentence about a device, "" for one without a name.
func (self *sidecarMoveWriter) device(wordId string, toneId string, name string) *SidecarStorageLine {
	line := self.line(wordId, toneId)
	line.Name = name
	return line
}

func (self *sidecarMoveWriter) names(wordId string, names *StringList) {
	if names == nil || names.Len() == 0 {
		return
	}
	self.line(wordId, SidecarStorageLineToneCard).Names.addAll(names.getAll()...)
}

func (self *sidecarMoveWriter) button(actionId string, wordId string, primary bool, enabled bool) *SidecarStorageButton {
	button := &SidecarStorageButton{ActionId: actionId, WordId: wordId, Primary: primary, Enabled: enabled, ConfirmLines: NewSidecarStorageLineList()}
	self.move.Buttons.Add(button)
	return button
}

// The person is asked once more: the first line is the question's title.
func (self *SidecarStorageButton) confirm(lines ...*SidecarStorageLine) {
	for _, line := range lines {
		line.Names = NewStringList()
	}
	self.ConfirmLines.addAll(lines...)
}

// Writes the move's Lines and Buttons from its other fields. A page that asks what to do
// with two folders that differ, or with settings, asks from the fields of the clash.
func (self *SidecarStorageMove) setWords(asks bool) {
	self.Lines, self.Buttons = NewSidecarStorageLineList(), NewSidecarStorageButtonList()
	writer := &sidecarMoveWriter{move: self}
	switch {
	case asks, self.StepId == SidecarStorageMoveStepClash, self.StepId == SidecarStorageMoveStepSettings:
	case sidecarMoveIsOwn(self.DirectionId):
		writer.own()
	case self.DirectionId == SidecarStorageMoveDirectionPart:
		writer.part()
	case self.ReasonId == sidecarMigrationUpgrade:
		writer.up()
	default:
		writer.other()
	}
}

// Whether this device does nothing of the move itself.
func (self *sidecarMoveWriter) there() bool {
	return self.move.NotHere || self.move.DoneByName != "" || self.move.DoneByPhone
}

// Home from our servers, to another device or to a cloud computer.
func (self *sidecarMoveWriter) own() {
	move := self.move
	switch move.StepId {
	case SidecarStorageMoveStepOffer, SidecarStorageMoveStepNew, SidecarStorageMoveStepReview:
		self.ownOffer()
	case SidecarStorageMoveStepMoving, SidecarStorageMoveStepPaused, SidecarStorageMoveStepFailed:
		self.ownUnderWay()
	case SidecarStorageMoveStepDone:
		if self.arrivesHere() {
			self.line("storage_home_done", SidecarStorageLineToneGood)
		} else {
			self.device("storage_home_done_there", SidecarStorageLineToneGood, self.holderName())
		}
		self.stays()
		if move.DirectionId != SidecarStorageMoveDirectionEnclave {
			self.line("storage_home_second_title", SidecarStorageLineToneTitle)
			self.line("storage_home_second_copy", SidecarStorageLineToneNone)
			if self.arrivesHere() {
				self.button(SidecarStorageActionOpenExport, "storage_home_second_export", true, true)
			}
		}
		self.button(SidecarStorageActionLeave, "done", false, true)
	}
}

// Whether the storage arrives on the device that shows the page.
func (self *sidecarMoveWriter) arrivesHere() bool {
	return self.move.To != nil && self.move.To.ThisDevice
}

// The device that will hold the storage, or holds it.
func (self *sidecarMoveWriter) holderName() string {
	if self.move.To != nil && !self.move.To.ThisDevice {
		return self.move.To.Name
	}
	return ""
}

func (self *sidecarMoveWriter) ownOffer() {
	move := self.move
	here, phone, browser := self.arrivesHere(), move.To != nil && move.To.Phone, move.To != nil && move.To.Browser
	enclave, servers := move.DirectionId == SidecarStorageMoveDirectionEnclave, move.To != nil && move.To.StoreId == SidecarStorageStoreHosted
	if servers {
		self.line("storage_move_title", SidecarStorageLineToneTitle)
	} else if here || move.DirectionId == SidecarStorageMoveDirectionHome {
		self.line("storage_home_row", SidecarStorageLineToneTitle)
	} else {
		self.line("storage_device_row", SidecarStorageLineToneTitle)
	}
	if move.BlockedId != SidecarStorageMoveBlockedNone {
		self.blocked()
		return
	}
	if move.To == nil {
		// Places are the choice, and the rest is said of the one that is chosen
		self.line("storage_device_choose", SidecarStorageLineToneNone)
		self.button(SidecarStorageActionStart, "storage_move_title", true, false)
		self.button(SidecarStorageActionLeave, "not_now", false, true)
		return
	}
	switch {
	case move.ByteCount <= 0:
	case here, servers:
		self.line("storage_home_offer_size", SidecarStorageLineToneNone).ByteCount = move.ByteCount
	default:
		self.device("storage_device_offer_size", SidecarStorageLineToneNone, move.To.Name).ByteCount = move.ByteCount
	}
	if servers {
		self.line("storage_device_offer_servers", SidecarStorageLineToneNone)
	}
	if 0 < move.RemainingMillis {
		self.line("storage_home_offer_time", SidecarStorageLineToneNone).Millis = move.RemainingMillis
	}
	switch {
	case enclave:
		// it is on all the time, and the device that has the storage brings it there
		self.line("storage_device_offer_enclave_keep_on", SidecarStorageLineToneNone)
	case !here && !servers:
		self.device("storage_move_open_there", SidecarStorageLineToneNone, move.To.Name)
	case move.KeepOpen:
		self.line("storage_move_offer_keep_open", SidecarStorageLineToneNone)
	default:
		self.line("storage_move_offer_keep_on", SidecarStorageLineToneNone)
	}
	switch {
	case enclave:
		self.device("storage_device_offer_enclave_restart", SidecarStorageLineToneNone, move.To.Name)
		self.device("storage_device_offer_enclave", SidecarStorageLineToneCaution, move.To.Name)
		self.device("storage_device_offer_enclave_locks", SidecarStorageLineToneCaution, move.To.Name)
		self.line("storage_device_offer_enclave_two_devices", SidecarStorageLineToneCaution)
		if 0 < move.To.EndsAtMillis {
			self.device("storage_device_offer_enclave_ends", SidecarStorageLineToneCaution, move.To.Name).AtMillis = move.To.EndsAtMillis
		}
	case !servers:
		// what one device alone means, before the yes
		if here {
			self.line("storage_home_offer_one_copy", SidecarStorageLineToneCaution)
		} else {
			self.device("storage_device_offer_one_copy", SidecarStorageLineToneCaution, move.To.Name)
		}
		self.line("storage_home_second_copy", SidecarStorageLineToneNone)
		switch {
		case here && phone:
			self.line("storage_home_offer_reach_phone", SidecarStorageLineToneNone)
		case here:
			self.line("storage_home_offer_reach", SidecarStorageLineToneNone)
		case phone:
			self.device("storage_device_offer_reach_phone", SidecarStorageLineToneNone, move.To.Name)
		default:
			self.device("storage_device_offer_reach", SidecarStorageLineToneNone, move.To.Name)
		}
		if here && browser {
			self.line("storage_home_offer_browser", SidecarStorageLineToneCaution)
		}
	}
	self.admins(!here && !servers)
	self.stays()
	self.line("storage_home_offer_proof", SidecarStorageLineToneNone)
	if move.NeedsSecond {
		self.line("storage_move_offer_second", SidecarStorageLineToneNone)
	}
	start := self.button(SidecarStorageActionStart, "storage_move_title", true, move.CanStart)
	start.AsksPresence = move.KeepOpen
	if enclave {
		if 0 < move.To.EndsAtMillis {
			// a yes of its own to this sentence, beside the one to the move
			start.confirm(
				&SidecarStorageLine{WordId: "storage_device_offer_enclave_ends_title", ToneId: SidecarStorageLineToneTitle, AtMillis: move.To.EndsAtMillis},
				&SidecarStorageLine{WordId: "storage_device_offer_enclave_ends", ToneId: SidecarStorageLineToneCaution, Name: move.To.Name, AtMillis: move.To.EndsAtMillis},
			)
		}
		// either one lessens what a lost device costs
		self.button(SidecarStorageActionOpenDevices, "storage_device_offer_enclave_add_device", false, true)
		self.button(SidecarStorageActionOpenExport, "storage_home_second_export", false, true)
	}
	self.button(SidecarStorageActionLeave, "not_now", false, true)
}

// That the device that takes the storage becomes an admin of what the person's other devices
// made and stays one, said before the yes.
func (self *sidecarMoveWriter) admins(there bool) {
	move := self.move
	joins := move.JoinsAdmins
	if move.To != nil && move.StepId == SidecarStorageMoveStepOffer {
		// the repos are as this device stands to them, and another one may take the storage. To our servers it is this one
		// that moves them, and becomes their admin
		joins = move.To.JoinsAdmins || joins && move.To.StoreId == SidecarStorageStoreHosted
	}
	switch {
	case !joins:
	case !there:
		self.line("storage_home_offer_admin", SidecarStorageLineToneCaution)
	case move.To != nil && !move.To.ThisDevice:
		self.device("storage_device_offer_admin", SidecarStorageLineToneCaution, move.To.Name)
	default:
		self.device("storage_device_offer_admin", SidecarStorageLineToneCaution, move.DoneByName)
	}
}

// A move under way: what is done now or what it waits for, how far it is, and that nothing
// was lost.
func (self *sidecarMoveWriter) ownUnderWay() {
	move := self.move
	switch {
	case move.StepId == SidecarStorageMoveStepFailed:
		self.failed()
	case move.StepId == SidecarStorageMoveStepPaused:
		self.line("storage_move_paused", SidecarStorageLineToneTitle)
	case self.waits():
	case move.PhaseId == SidecarStorageMovePhaseArrive:
		self.line("storage_move_changing_over", SidecarStorageLineToneTitle)
	case move.PhaseId == SidecarStorageMovePhaseCheck:
		self.line("storage_move_checking", SidecarStorageLineToneTitle)
	case move.PhaseId == SidecarStorageMovePhaseClear:
		self.line("storage_move_clearing", SidecarStorageLineToneTitle)
	default:
		self.line("storage_move_copying", SidecarStorageLineToneTitle)
	}
	if move.thenServers {
		self.line("storage_move_then_servers", SidecarStorageLineToneNone)
	}
	if move.PhaseId != SidecarStorageMovePhaseClear {
		self.progress()
		self.line("storage_move_kept_until", SidecarStorageLineToneQuiet)
	}
	self.runs()
}

// How far the files are, and how long the rest takes.
func (self *sidecarMoveWriter) progress() {
	move := self.move
	if move.ByteCount <= 0 {
		return
	}
	progress := self.line("storage_move_device_progress", SidecarStorageLineToneProgress)
	progress.ByteCount, progress.TotalByteCount = move.MovedByteCount, move.ByteCount
	if 0 < move.RemainingMillis && move.StepId == SidecarStorageMoveStepMoving && move.WaitsForId == SidecarStorageMoveWaitsForNone {
		self.line("storage_move_time_left", SidecarStorageLineToneQuiet).Millis = move.RemainingMillis
	}
}

// Whether the move waits, which then is what the page says of it.
func (self *sidecarMoveWriter) waits() bool {
	move := self.move
	title := func(wordId string) *SidecarStorageLine {
		return self.line(wordId, SidecarStorageLineToneWaiting)
	}
	switch move.WaitsForId {
	case SidecarStorageMoveWaitsForNone:
		return false
	case SidecarStorageMoveWaitsForConnection:
		title("storage_move_wait_connection")
	case SidecarStorageMoveWaitsForRoom:
		if self.there() {
			self.device("storage_move_wait_room_there", SidecarStorageLineToneWaiting, move.DoneByName)
		} else {
			title("storage_move_wait_room")
		}
	case SidecarStorageMoveWaitsForServer:
		title("storage_move_wait_server")
	case SidecarStorageMoveWaitsForApproval:
		title("storage_move_wait_approval")
	case SidecarStorageMoveWaitsForPayment:
		title("storage_move_wait_payment")
	case SidecarStorageMoveWaitsForEnclave:
		self.device("storage_move_wait_enclave", SidecarStorageLineToneWaiting, self.holderName())
	case SidecarStorageMoveWaitsForCredit:
		title("storage_move_wait_credit").NanoUsd = sidecarWholeCentsUp(move.NeedNanoUsd)
	case SidecarStorageMoveWaitsForUnmetered:
		if move.CanUseMobileData {
			title("storage_move_wait_unmetered").ByteCount = max(0, move.ByteCount-move.MovedByteCount)
		} else {
			title("storage_move_wait_connection")
		}
	case SidecarStorageMoveWaitsForSession:
		if 1 < move.WaitsForCount {
			line := self.device("storage_move_wait_session_more", SidecarStorageLineToneWaiting, move.WaitsForName)
			line.Count = move.WaitsForCount - 1
		} else {
			self.device("storage_move_wait_session", SidecarStorageLineToneWaiting, move.WaitsForName)
		}
	case SidecarStorageMoveWaitsForRemovedDevice:
		self.device("storage_move_removed_title", SidecarStorageLineToneTitle, move.WaitsForName)
		self.device("storage_move_removed_body", SidecarStorageLineToneNone, move.WaitsForName)
	default:
		name := move.DoneByName
		switch {
		case name != "" || move.DoneByPhone:
		case self.holderName() != "":
			name = self.holderName()
		case self.arrivesHere() && move.From != nil && !move.From.ThisDevice:
			// it is the device that the storage comes from
			name = move.From.Name
		}
		self.device("storage_device_wait", SidecarStorageLineToneWaiting, name)
	}
	return true
}

func (self *sidecarMoveWriter) failed() {
	switch {
	case self.move.ErrorId == sidecarMoveErrorEnclaveUnconfirmed:
		self.device("storage_move_enclave_unconfirmed", SidecarStorageLineToneTitle, self.holderName())
	case self.move.ErrorId == sidecarMoveErrorEnclaveGone:
		self.device("storage_move_enclave_gone", SidecarStorageLineToneTitle, self.holderName())
	case self.move.ErrorId == sidecarMoveErrorEnclaveBack:
		self.line("storage_move_enclave_back", SidecarStorageLineToneTitle)
	case self.there():
		self.device("storage_move_stopped_there", SidecarStorageLineToneTitle, self.move.DoneByName)
	case self.move.ErrorId == sidecarMoveErrorNoRoom:
		self.line("storage_move_no_room", SidecarStorageLineToneTitle)
	case self.move.ErrorId == sidecarMoveErrorRefused:
		self.line("storage_move_blocked_refused", SidecarStorageLineToneTitle)
	default:
		self.line("storage_move_stopped", SidecarStorageLineToneTitle)
	}
}

// What the person can do with a move that runs, is paused or stopped, whichever way it goes.
func (self *sidecarMoveWriter) runs() {
	move := self.move
	if move.KeepOpen && move.StepId == SidecarStorageMoveStepMoving {
		self.line("storage_export_open_app", SidecarStorageLineToneQuiet)
	}
	if self.there() && 0 < move.HeardAtMillis {
		self.line("storage_move_heard", SidecarStorageLineToneQuiet).AtMillis = move.HeardAtMillis
	}
	lost := self.placeMayBeLost()
	if lost {
		self.device("storage_move_place_lost", SidecarStorageLineToneQuiet, self.holderName())
	}
	switch move.WaitsForId {
	case SidecarStorageMoveWaitsForPayment:
		self.button(SidecarStorageActionOpenPayment, "storage_move_unpaid_action", true, true)
		// a plan that has ended keeps nobody from their own things (DESIGN.md, owner decision 1497)
		self.button(SidecarStorageActionOpenTakeout, "takeout_title", false, true)
	case SidecarStorageMoveWaitsForCredit:
		self.button(SidecarStorageActionOpenCredit, "account_compute_balance", true, true)
	case SidecarStorageMoveWaitsForEnclave:
		self.button(SidecarStorageActionUnlockEnclave, "enclave_reopen_unlock", true, true)
	case SidecarStorageMoveWaitsForSession:
		self.button(SidecarStorageActionPauseSession, "storage_move_pause_session", true, true)
	case SidecarStorageMoveWaitsForRemovedDevice:
		self.button(SidecarStorageActionRemoveDevice, "storage_move_removed_remove", false, true)
		self.button(SidecarStorageActionKeepDevice, "storage_move_removed_keep", false, true)
	}
	if lost {
		self.button(SidecarStorageActionOpenCopies, "storage_copy_title", false, true)
	}
	if move.CanUseMobileData {
		self.button(SidecarStorageActionMobileData, "storage_move_use_mobile_data", true, true)
	}
	if move.CanResume {
		wordId := "templates_resume"
		if move.StepId == SidecarStorageMoveStepFailed {
			wordId = "try_again"
		}
		self.button(SidecarStorageActionResume, wordId, true, true)
	}
	if move.CanPause {
		self.button(SidecarStorageActionPause, "storage_move_pause", false, true)
	}
	if move.CanCancel {
		self.button(SidecarStorageActionCancel, "storage_move_cancel", false, true).confirm(
			&SidecarStorageLine{WordId: "storage_move_cancel_title", ToneId: SidecarStorageLineToneTitle},
			&SidecarStorageLine{WordId: "storage_move_cancel_body"},
		)
	}
	self.support()
}

// Whether the move waits for its new place, which has the storage's log already: only a device that still has files can go on
// without it.
func (self *sidecarMoveWriter) placeMayBeLost() bool {
	move := self.move
	if self.holderName() == "" || move.WaitsForId != SidecarStorageMoveWaitsForDevice && move.WaitsForId != SidecarStorageMoveWaitsForEnclave {
		return false
	}
	return move.PhaseId == SidecarStorageMovePhaseArrive || move.PhaseId == SidecarStorageMovePhaseCheck || move.PhaseId == SidecarStorageMovePhaseClear
}

func (self *sidecarMoveWriter) support() {
	if self.move.SupportId != "" {
		self.button(SidecarStorageActionOpenSupport, "storage_move_support", false, true)
	}
}

// Why an offer can't be taken, and what helps, in place of the offer.
func (self *sidecarMoveWriter) blocked() {
	move := self.move
	up := move.DirectionId == SidecarStorageMoveDirectionUp
	switch move.BlockedId {
	case SidecarStorageMoveBlockedPlan:
		self.line("storage_home_blocked_plan", SidecarStorageLineToneNone)
	case SidecarStorageMoveBlockedOwner:
		self.line("storage_move_blocked_owner", SidecarStorageLineToneNone)
	case SidecarStorageMoveBlockedDevice:
		switch {
		case !up:
			self.line("storage_home_blocked_device", SidecarStorageLineToneNone)
		case move.PlanId == SidecarStorageMovePlanPro:
			self.device("storage_move_blocked_device_pro", SidecarStorageLineToneNone, move.BlockedName).ButtonWordId = "storage_move_to_urnetwork"
		default:
			self.device("storage_move_blocked_device", SidecarStorageLineToneNone, move.BlockedName)
		}
	case SidecarStorageMoveBlockedNoDevice:
		self.line("storage_device_blocked_none", SidecarStorageLineToneNone)
	case SidecarStorageMoveBlockedAway:
		self.device("storage_device_blocked_away", SidecarStorageLineToneNone, move.BlockedName)
	case SidecarStorageMoveBlockedUpdate:
		self.device("storage_move_blocked_update", SidecarStorageLineToneNone, move.BlockedName)
	case SidecarStorageMoveBlockedLetIn:
		self.device("storage_move_blocked_let_in", SidecarStorageLineToneNone, move.BlockedName)
	case SidecarStorageMoveBlockedBusy:
		self.line("storage_move_blocked_busy", SidecarStorageLineToneNone)
	case SidecarStorageMoveBlockedRoom:
		if 0 < move.NeedByteCount {
			self.line("storage_move_blocked_room", SidecarStorageLineToneNone).ByteCount = move.NeedByteCount
		} else {
			self.line("storage_move_wait_room", SidecarStorageLineToneNone)
		}
	case SidecarStorageMoveBlockedConnection:
		self.line("storage_move_wait_connection", SidecarStorageLineToneNone)
	case SidecarStorageMoveBlockedServer:
		self.line("storage_move_wait_server", SidecarStorageLineToneNone)
	case SidecarStorageMoveBlockedSession:
		self.device("storage_move_blocked_session", SidecarStorageLineToneNone, move.BlockedName)
	case SidecarStorageMoveBlockedReload:
		self.line("storage_move_blocked_reload", SidecarStorageLineToneNone)
	default:
		self.line("storage_move_blocked_refused", SidecarStorageLineToneNone)
	}
	self.button(SidecarStorageActionRefresh, "retry", false, true)
	self.support()
}

// To our servers, for a Team or for Pro.
func (self *sidecarMoveWriter) up() {
	move := self.move
	switch move.StepId {
	case SidecarStorageMoveStepOffer:
		self.upOffer()
	case SidecarStorageMoveStepAccount:
		if !self.waits() {
			self.line("storage_move_account", SidecarStorageLineToneTitle)
		}
		self.runs()
	case SidecarStorageMoveStepUnpaid:
		if self.there() {
			self.device("storage_move_unpaid_there", SidecarStorageLineToneGood, move.DoneByName)
		} else {
			self.line("storage_move_unpaid", SidecarStorageLineToneGood)
		}
		self.button(SidecarStorageActionOpenPayment, "storage_move_unpaid_action", true, true)
	case SidecarStorageMoveStepAsk:
		self.line("storage_move_ask_title", SidecarStorageLineToneTitle)
		if 0 < move.ByteCount {
			self.line("storage_move_ask_body", SidecarStorageLineToneNone).ByteCount = move.ByteCount
		}
		// what the person loses with the yes
		self.names("storage_move_trash", move.TrashNames)
		self.names("storage_move_reconnect", move.ReconnectNames)
		self.names("storage_move_depositing", move.DepositingNames)
		self.names("storage_move_readers", move.ReaderNames)
		self.keep()
		self.button(SidecarStorageActionStart, "storage_move_ask_action", true, move.CanStart).AsksPresence = move.KeepOpen
		self.button(SidecarStorageActionLeave, "not_now", false, true)
	case SidecarStorageMoveStepMoving, SidecarStorageMoveStepPaused, SidecarStorageMoveStepFailed, SidecarStorageMoveStepLost:
		self.upUnderWay()
	case SidecarStorageMoveStepDone:
		self.line("storage_move_done", SidecarStorageLineToneGood).ByteCount = move.MovedByteCount
		if 0 < move.KeptByteCount {
			self.line("storage_move_kept", SidecarStorageLineToneCaution).ByteCount = move.KeptByteCount
		}
		self.stays()
		self.names("storage_move_reconnect", move.ReconnectNames)
	}
}

func (self *sidecarMoveWriter) keep() {
	if self.move.KeepOpen {
		self.line("storage_move_offer_keep_open", SidecarStorageLineToneNone)
	} else {
		self.line("storage_move_offer_keep_on", SidecarStorageLineToneNone)
	}
}

func (self *sidecarMoveWriter) upOffer() {
	move := self.move
	pro := move.PlanId == SidecarStorageMovePlanPro
	word := func(wordId string) string {
		if pro {
			return wordId + "_pro"
		}
		return wordId
	}
	self.line(word("storage_move_offer_title"), SidecarStorageLineToneTitle)
	switch move.BlockedId {
	case SidecarStorageMoveBlockedNone:
	case SidecarStorageMoveBlockedProgram:
		// the yes loads the program that moves the storage first
		if move.ErrorId != "" {
			self.line("storage_move_load_failed", SidecarStorageLineToneCaution)
		}
		self.line("storage_move_load", SidecarStorageLineToneNone).ByteCount = move.NeedByteCount
	default:
		if move.BlockedId == SidecarStorageMoveBlockedDevice && (!pro || 0 < move.IncludedByteCount) {
			self.device(word("storage_move_offer_there"), SidecarStorageLineToneNone, move.BlockedName).TotalByteCount = move.IncludedByteCount
		}
		self.blocked()
		return
	}
	if !pro || 0 < move.IncludedByteCount {
		line := self.line(word("storage_move_offer_here"), SidecarStorageLineToneNone)
		line.ByteCount, line.TotalByteCount = move.ByteCount, move.IncludedByteCount
	}
	self.line("storage_move_offer_settings", SidecarStorageLineToneNone)
	if 0 < move.RemainingMillis {
		self.line(word("storage_move_offer_files_time"), SidecarStorageLineToneNone).Millis = move.RemainingMillis
	} else {
		self.line(word("storage_move_offer_files"), SidecarStorageLineToneNone)
	}
	self.names("storage_move_whole_arrival", move.WholeArrivalNames)
	self.keep()
	if !pro && 0 < move.IncludedByteCount {
		self.line("storage_move_offer_included", SidecarStorageLineToneNone).TotalByteCount = move.IncludedByteCount
	}
	if 0 < move.MonthNanoUsd {
		self.line("storage_move_offer_cost", SidecarStorageLineToneNone).NanoUsd = sidecarWholeCentsUp(move.MonthNanoUsd)
	}
	self.line("storage_move_offer_plan_end", SidecarStorageLineToneNone)
	for _, device := range move.Devices.getAll() {
		if !device.ThisDevice && device.StateId == SidecarStorageMoveDeviceWaiting {
			self.device("storage_move_offer_follows", SidecarStorageLineToneNone, device.Name)
		}
	}
	self.admins(false)
	self.stays()
	// the yes gives exactly these devices full access
	for _, device := range move.Devices.getAll() {
		if !device.LetsIn {
			continue
		}
		self.device("storage_move_offer_let_in", SidecarStorageLineToneCaution, device.Name)
		if 0 < device.PairedAtMillis {
			self.line("storage_move_offer_paired", SidecarStorageLineToneQuiet).AtMillis = device.PairedAtMillis
		}
	}
	if move.NeedsSecond {
		self.line("storage_move_offer_second", SidecarStorageLineToneNone)
	}
	self.line("storage_move_offer_way_back", SidecarStorageLineToneNone)
	action, note := "storage_move_offer_action", "storage_move_offer_no_charge"
	if pro {
		action, note = "storage_move_title", "storage_move_offer_nothing_yet"
	}
	self.line(note, SidecarStorageLineToneNone).ButtonWordId = action
	self.button(SidecarStorageActionStart, action, true, move.CanStart).AsksPresence = move.KeepOpen
	self.button(SidecarStorageActionLeave, "not_now", false, true)
}

func (self *sidecarMoveWriter) upUnderWay() {
	move := self.move
	switch {
	case move.StepId == SidecarStorageMoveStepFailed:
		self.failed()
	case move.StepId == SidecarStorageMoveStepPaused && self.there():
		self.device("storage_move_open_there", SidecarStorageLineToneTitle, move.DoneByName)
	case move.StepId == SidecarStorageMoveStepPaused:
		self.line("storage_move_paused", SidecarStorageLineToneTitle)
	case self.waits():
	case self.there() && move.DoneByPhone:
		self.device("storage_move_done_by_phone", SidecarStorageLineToneTitle, move.DoneByName)
	case self.there():
		self.device("storage_move_done_by", SidecarStorageLineToneTitle, move.DoneByName)
	case move.PhaseId == SidecarStorageMovePhaseWait:
		self.line("storage_move_wait_first", SidecarStorageLineToneWaiting)
	case move.PhaseId == SidecarStorageMovePhaseSwitch:
		self.line("storage_move_switch", SidecarStorageLineToneTitle)
	case move.PhaseId == SidecarStorageMovePhaseTogether:
		self.line("storage_move_together", SidecarStorageLineToneTitle)
	default:
		self.now()
	}
	self.progress()
	if move.ClosedName != "" {
		self.device("storage_move_closed", SidecarStorageLineToneQuiet, move.ClosedName)
	}
	if move.StepId == SidecarStorageMoveStepFailed {
		if self.there() {
			self.device("storage_move_still_works_there", SidecarStorageLineToneQuiet, move.DoneByName)
		} else {
			self.line("storage_move_still_works", SidecarStorageLineToneQuiet)
		}
	}
	if move.PhaseId == SidecarStorageMovePhaseWait || move.PhaseId == SidecarStorageMovePhaseFiles {
		self.names("storage_move_trash", move.TrashNames)
		self.names("storage_move_reconnect", move.ReconnectNames)
	}
	self.runs()
	if move.StepId == SidecarStorageMoveStepLost {
		self.goOnWithout()
	}
}

// What is done to which folder now.
func (self *sidecarMoveWriter) now() {
	switch self.move.NowRepoState {
	case SidecarStorageMoveRepoMoving:
		self.device("storage_move_now", SidecarStorageLineToneTitle, self.move.NowRepoName)
	case SidecarStorageMoveRepoFreeing:
		switch {
		case self.move.From == nil:
			self.line("storage_move_clearing", SidecarStorageLineToneTitle)
		case self.move.From.isHere():
			self.device("storage_move_freeing_here", SidecarStorageLineToneTitle, self.move.NowRepoName)
		default:
			self.device("storage_move_freeing", SidecarStorageLineToneTitle, self.move.NowRepoName)
		}
	default:
		self.line("storage_move_copying", SidecarStorageLineToneTitle)
	}
}

// The other device was lost: the question before the move goes on without it.
func (self *sidecarMoveWriter) goOnWithout() {
	move := self.move
	if move.BlockedId != SidecarStorageMoveBlockedNone {
		self.blocked()
		return
	}
	button := self.button(SidecarStorageActionGoOnWithout, "storage_move_lost_go_on", false, true)
	button.Danger, button.AsksPresence = true, move.KeepOpen
	button.StayWordId = "storage_move_lost_wait"
	if 0 < move.Left.Len() {
		button.confirm(
			&SidecarStorageLine{WordId: "storage_move_left_ask", ToneId: SidecarStorageLineToneTitle},
			&SidecarStorageLine{WordId: "storage_move_left_body", Name: move.DoneByName},
		)
		return
	}
	lines := []*SidecarStorageLine{
		{WordId: "storage_move_lost_title", ToneId: SidecarStorageLineToneTitle, Name: move.DoneByName},
		{WordId: "storage_move_lost_body", Name: move.DoneByName, AtMillis: move.HeardAtMillis},
	}
	switch move.SignOutHintId {
	case SidecarSignOutHintEnds:
		lines = append(lines, &SidecarStorageLine{WordId: "other_device_signs_out"})
	case SidecarSignOutHintUnless:
		lines = append(lines, &SidecarStorageLine{WordId: "other_device_signs_out_unless"})
	}
	lines = append(lines, &SidecarStorageLine{WordId: "storage_move_lost_gone", ToneId: SidecarStorageLineToneCaution, Name: move.DoneByName})
	if move.LostChanges {
		lines = append(lines, &SidecarStorageLine{WordId: "storage_move_lost_changes", AtMillis: move.HeardAtMillis})
	}
	button.confirm(lines...)
}

// Two storages that become one, and an import: what comes together is listed in Rows.
func (self *sidecarMoveWriter) other() {
	move := self.move
	switch move.StepId {
	case SidecarStorageMoveStepNew, SidecarStorageMoveStepReview:
		self.line("storage_move_title", SidecarStorageLineToneTitle)
		if move.StepId == SidecarStorageMoveStepNew {
			self.line("storage_move_listed_first", SidecarStorageLineToneNone)
		}
		if move.NoRoom {
			self.line("storage_move_no_room", SidecarStorageLineToneCaution)
		}
		self.names("storage_move_whole_arrival", move.WholeArrivalNames)
		self.admins(self.there())
		self.line("storage_move_kept_until", SidecarStorageLineToneQuiet)
		// Places are the choice until there is one
		self.button(SidecarStorageActionStart, "storage_move_title", true, move.CanStart && (move.To != nil || move.Places == nil || move.Places.Len() <= 1))
	case SidecarStorageMoveStepMoving, SidecarStorageMoveStepPaused, SidecarStorageMoveStepFailed:
		switch {
		case move.StepId == SidecarStorageMoveStepFailed:
			self.failed()
		case move.StepId == SidecarStorageMoveStepPaused:
			self.line("storage_move_paused", SidecarStorageLineToneTitle)
		case self.waits():
		case self.there():
			self.device("storage_move_done_by", SidecarStorageLineToneTitle, move.DoneByName)
		default:
			self.now()
		}
		self.progress()
		self.line("storage_move_kept_until", SidecarStorageLineToneQuiet)
		self.runs()
	case SidecarStorageMoveStepDone:
		self.line("storage_move_done", SidecarStorageLineToneGood).ByteCount = move.MovedByteCount
		if 0 < move.ReadmitCount {
			self.line("storage_move_readmit", SidecarStorageLineToneCaution)
		}
	}
}

// An amount that a person pays, rounded up to the next cent.
func sidecarWholeCentsUp(nanoUsd int64) int64 {
	const cent = 10_000_000
	return (max(0, nanoUsd) + cent - 1) / cent * cent
}

// ErrorId of a move whose destination has no space for it, and of one that it refuses.
const (
	sidecarMoveErrorNoRoom  = "STORAGE_NO_ROOM"
	sidecarMoveErrorRefused = "STORAGE_REFUSED"
)

// ErrorId of a move into an enclave: its restart wasn't confirmed in time, it was deleted, or
// the move was taken back.
const (
	sidecarMoveErrorEnclaveUnconfirmed = "STORAGE_ENCLAVE_UNCONFIRMED"
	sidecarMoveErrorEnclaveGone        = "STORAGE_ENCLAVE_GONE"
	sidecarMoveErrorEnclaveBack        = "STORAGE_ENCLAVE_BACK"
)
