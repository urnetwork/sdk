//go:build !ios_extension

package sdk

// sidecar_storage_home.go -- the ways of a storage that the person chooses
// themselves: home from our servers to a device of their own, and from one of
// their devices to another or to their cloud computer. They are the move's page
// (sidecar_storage_move_view_controller.go) with sentences and buttons that are
// chosen here: an app draws Lines and Buttons in their order, and calls Press.
//
//	offer    what comes over, how long it takes, what is then true: one device
//	         holds it, and a second copy is the person's to make. Nothing is
//	         recorded before the yes
//	fetch    everything is copied while our copy stays in use. Cancel takes back
//	         all of it
//	arrive   the change-over: the network's log, then repo after repo. From here
//	         on the move only goes on
//	check    the device reads back every byte that it has written and is compared
//	         with our copy. Before that nothing of ours is deleted
//	clear    our copy goes
//	done     where the storage is now, and the second copy again
//
// What our servers do with the files of a plan that ended (SidecarStoragePlanEnd) is
// said in the same way on Storage, on Compute balance and in the bar.

import (
	"context"
	"slices"
	"time"
)

// Which way a storage goes (SidecarStorageMove.DirectionId). A page draws Lines and
// Buttons where they aren't empty: home, device and enclave.
const (
	// a clash of two storages, an import, and every move that this build doesn't know
	SidecarStorageMoveDirectionNone = ""
	// to our servers: the page of LookForTeam and LookForPro
	SidecarStorageMoveDirectionUp = "up"
	// from our servers to a device of the person's own
	SidecarStorageMoveDirectionHome = "home"
	// from one of the person's devices to another
	SidecarStorageMoveDirectionDevice = "device"
	// from one of the person's devices, or from our servers, to their cloud computer
	SidecarStorageMoveDirectionEnclave = "enclave"
)

// More reasons why an offer can't be taken (SidecarStorageMove.BlockedId).
const (
	// the plan keeps the storage with our servers: it can go home once the plan ended
	SidecarStorageMoveBlockedPlan = "plan"
	// no device of the person's can take it: none is let in, or none holds a storage
	SidecarStorageMoveBlockedNoDevice = "no_device"
	// the device that was chosen hasn't been heard from lately: BlockedName
	SidecarStorageMoveBlockedAway = "away"
)

// More of what is done while the files move (SidecarStorageMove.PhaseId), where
// DirectionId is home, device or enclave.
const (
	SidecarStorageMovePhaseFetch  = "fetch"
	SidecarStorageMovePhaseArrive = "arrive"
	SidecarStorageMovePhaseCheck  = "check"
	SidecarStorageMovePhaseClear  = "clear"
)

// Cancel (SidecarStorageMoveSnapshot.ActId).
const SidecarStorageMoveActCancel = "cancel"

// How a sentence is drawn (SidecarStorageLine.ToneId). Text of a tone that the app
// doesn't know is drawn as none.
const (
	SidecarStorageLineToneNone  = ""
	SidecarStorageLineToneTitle = "title"
	// what the person can lose
	SidecarStorageLineToneCaution = "caution"
	SidecarStorageLineToneQuiet   = "quiet"
	// it went well
	SidecarStorageLineToneGood = "good"
	// in place of the title, with the waiting mark: the move goes on once this is over
	SidecarStorageLineToneWaiting = "waiting"
	// with a bar of ByteCount in TotalByteCount above it
	SidecarStorageLineToneProgress = "progress"
	// on a card of its own: names that the person should read
	SidecarStorageLineToneCard = "card"
)

// One sentence of a page, in the order that it is drawn. WordId is a key of the shared
// words; what stands at each of its places is in the field named beside it here, and
// formatted by the app as everywhere. Immutable.
type SidecarStorageLine struct {
	WordId string `json:"word_id"`
	// a SidecarStorageLineTone* value
	ToneId string `json:"tone_id"`
	// {size} and {moved}
	ByteCount int64 `json:"byte_count"`
	// {total} and {included}
	TotalByteCount int64 `json:"total_byte_count"`
	// {count}, which also chooses the plural
	Count int64 `json:"count"`
	// {device} and {name}: written by a person, so text only and isolated. "" for a device
	// without a name, whose text is remote_harnesses_unnamed. {place} is where the move comes
	// from (SidecarStorageMove.From)
	Name string `json:"name"`
	// {names}, joined as the platform joins a list, each as Name
	Names *StringList `json:"names"`
	// {duration}, in milliseconds
	Millis int64 `json:"millis"`
	// {date}, a day, and {when}, a time as in a list, in unix milliseconds
	AtMillis int64 `json:"at_millis"`
	// {amount}, already rounded to whole cents
	NanoUsd int64 `json:"nano_usd"`
	// {button}: the text of this key
	ButtonWordId string `json:"button_word_id"`
}

type SidecarStorageLineList struct {
	exportedList[*SidecarStorageLine]
}

func NewSidecarStorageLineList() *SidecarStorageLineList {
	return &SidecarStorageLineList{
		exportedList: *newExportedList[*SidecarStorageLine](),
	}
}

// What a button of these pages does (SidecarStorageButton.ActionId). Press does the
// first ones; the app opens a page of its own for the others.
const (
	SidecarStorageActionStart      = "start"
	SidecarStorageActionPause      = "pause"
	SidecarStorageActionResume     = "resume"
	SidecarStorageActionCancel     = "cancel"
	SidecarStorageActionRefresh    = "refresh"
	SidecarStorageActionMobileData = "mobile_data"
	// the session that a change-over waits for
	SidecarStorageActionPauseSession = "pause_session"
	// the two answers about a device that was removed here alone
	SidecarStorageActionRemoveDevice = "remove_device"
	SidecarStorageActionKeepDevice   = "keep_device"
	// without the device that moved the storage
	SidecarStorageActionGoOnWithout = "go_on_without"
	// the enclave that the storage moves into has restarted: Unlock of the page's
	// SidecarStorageEnclaveViewController, enabled by its CanUnlock, whose own line is drawn
	// under this move's while it has one
	SidecarStorageActionUnlockEnclave = "unlock_enclave"

	// Account, Plan
	SidecarStorageActionOpenPlan = "open_plan"
	// the move's page with LookForHome
	SidecarStorageActionOpenHome = "open_home"
	// Take everything out
	SidecarStorageActionOpenTakeout = "open_takeout"
	// the export on the storage's page
	SidecarStorageActionOpenExport = "open_export"
	// the page of the person's devices, which says how another one is added
	SidecarStorageActionOpenDevices = "open_devices"
	// Full copies, on the storage's page
	SidecarStorageActionOpenCopies = "open_copies"
	// Compute balance
	SidecarStorageActionOpenCredit = "open_credit"
	// the page that the plan is paid on: the Team's purchase page, or Account, Plan where
	// PlanId is pro
	SidecarStorageActionOpenPayment = "open_payment"
	// Contact Support, with SupportId
	SidecarStorageActionOpenSupport = "open_support"
	// leaves the page
	SidecarStorageActionLeave = "leave"
)

// One button, in the order that it is drawn. Immutable.
type SidecarStorageButton struct {
	// a SidecarStorageAction* value
	ActionId string `json:"action_id"`
	// a key of the shared words
	WordId string `json:"word_id"`
	// the one that the page is for; the others are drawn as text
	Primary bool `json:"primary"`
	Enabled bool `json:"enabled"`
	// drawn in red
	Danger bool `json:"danger"`
	// not empty: the app asks once more, with these as the question, whose first line is its
	// title. WordId does it, StayWordId leaves it as it is and has the focus, "" for cancel
	ConfirmLines *SidecarStorageLineList `json:"confirm_lines"`
	StayWordId   string                  `json:"stay_word_id"`
	// the app checks that the person is there first, with the lock that it uses at
	// set-up, where it holds the storage itself (KeepOpen)
	AsksPresence bool `json:"asks_presence"`
}

type SidecarStorageButtonList struct {
	exportedList[*SidecarStorageButton]
}

func NewSidecarStorageButtonList() *SidecarStorageButtonList {
	return &SidecarStorageButtonList{
		exportedList: *newExportedList[*SidecarStorageButton](),
	}
}

// Where the files of a plan that ended are (SidecarStoragePlanEnd.StateId).
const (
	// with our servers until DeletesAtMillis
	SidecarStoragePlanEndKept = "kept"
	// they are on their way home, and nothing is deleted meanwhile
	SidecarStoragePlanEndMoving = "moving"
	// with our servers, and no day is set
	SidecarStoragePlanEndHeld = "held"
	// our copy is deleted
	SidecarStoragePlanEndDeleted = "deleted"
)

// Within how many days of its end the bar above the tabs says it.
const sidecarStoragePlanEndBarDays = 14

// What our servers do with the files of a network whose plan ended (owner decision
// 1504). Immutable.
type SidecarStoragePlanEnd struct {
	// a SidecarStoragePlanEnd* value
	StateId string `json:"state_id"`
	// the person ended the plan themselves
	Chosen        bool  `json:"chosen"`
	EndedAtMillis int64 `json:"ended_at_millis"`
	// 0 while no day is set
	DeletesAtMillis int64 `json:"deletes_at_millis"`
	// whole days left, 1 on the last one, 0 while no day is set
	DaysLeft  int64 `json:"days_left"`
	ByteCount int64 `json:"byte_count"`
	// the bar above the tabs says it too (SidecarShellBar, plan_end)
	InBar bool `json:"in_bar"`

	Lines   *SidecarStorageLineList   `json:"lines"`
	Buttons *SidecarStorageButtonList `json:"buttons"`
}

// What the storage says of a plan's end, before it is a page's.
type sidecarStoragePlanEndRead struct {
	stateId    string
	chosen     bool
	endTime    time.Time
	deleteTime *time.Time
	byteCount  int64
	// the network can bring its storage home from this app now
	canMoveHome bool
	// the takeout runs in this app
	canTakeOut bool
}

// The card and the bar of a plan's end, nil where our servers hold nothing of one.
func (self *sidecarStoragePlanEndRead) at(now time.Time) *SidecarStoragePlanEnd {
	if self == nil || self.stateId == "" {
		return nil
	}
	end := &SidecarStoragePlanEnd{
		StateId: self.stateId, Chosen: self.chosen, EndedAtMillis: sidecarMillisOf(self.endTime), ByteCount: self.byteCount,
		Lines: NewSidecarStorageLineList(), Buttons: NewSidecarStorageButtonList(),
	}
	if self.deleteTime != nil {
		end.DeletesAtMillis = sidecarMillisOf(*self.deleteTime)
	}
	switch end.StateId {
	case SidecarStoragePlanEndKept, SidecarStoragePlanEndMoving, SidecarStoragePlanEndDeleted:
	default:
		end.StateId = SidecarStoragePlanEndHeld
	}
	line := func(wordId string, toneId string) *SidecarStorageLine {
		line := &SidecarStorageLine{WordId: wordId, ToneId: toneId, ByteCount: end.ByteCount, Names: NewStringList()}
		end.Lines.Add(line)
		return line
	}
	button := func(actionId string, wordId string, primary bool) {
		end.Buttons.Add(&SidecarStorageButton{ActionId: actionId, WordId: wordId, Primary: primary, Enabled: true, ConfirmLines: NewSidecarStorageLineList()})
	}
	line("storage_end_title", SidecarStorageLineToneTitle)
	switch end.StateId {
	case SidecarStoragePlanEndDeleted:
		line("storage_end_deleted", SidecarStorageLineToneNone)
		return end
	case SidecarStoragePlanEndMoving:
		line("storage_end_moving", SidecarStorageLineToneNone)
		return end
	case SidecarStoragePlanEndKept:
		if self.deleteTime == nil {
			end.StateId = SidecarStoragePlanEndHeld
			line("storage_end_held", SidecarStorageLineToneNone)
			break
		}
		left := self.deleteTime.Sub(now)
		if left <= 0 {
			// the day has come and our servers haven't said that it is done
			end.InBar = true
			line("storage_end_today", SidecarStorageLineToneCaution)
			break
		}
		end.DaysLeft = int64((left-1)/(24*time.Hour)) + 1
		toneId := SidecarStorageLineToneNone
		if end.DaysLeft <= sidecarStoragePlanEndBarDays {
			toneId = SidecarStorageLineToneCaution
			end.InBar = true
		}
		line("storage_end_kept", toneId).AtMillis = end.DeletesAtMillis
		line("storage_end_days", SidecarStorageLineToneQuiet).Count = end.DaysLeft
	default:
		line("storage_end_held", SidecarStorageLineToneNone)
	}
	// what goes and what stays, whatever an app calls storage
	line("storage_end_what", SidecarStorageLineToneNone)
	line("storage_end_read_only", SidecarStorageLineToneQuiet)
	if self.canMoveHome {
		button(SidecarStorageActionOpenHome, "storage_home_row", true)
	}
	if self.canTakeOut {
		button(SidecarStorageActionOpenTakeout, "takeout_title", !self.canMoveHome)
	}
	button(SidecarStorageActionOpenPlan, "storage_end_renew", false)
	return end
}

// What the bar says of it: that the plan has ended, and the day, 0 once it has come.
func sidecarStoragePlanEndBarLines(deletesAtMillis int64, byteCount int64) []*SidecarStorageLine {
	day := &SidecarStorageLine{WordId: "storage_end_kept", ToneId: SidecarStorageLineToneCaution, ByteCount: byteCount, AtMillis: deletesAtMillis, Names: NewStringList()}
	if deletesAtMillis == 0 {
		day.WordId = "storage_end_today"
	}
	return []*SidecarStorageLine{
		{WordId: "storage_end_title", ToneId: SidecarStorageLineToneTitle, ByteCount: byteCount, Names: NewStringList()}, day,
	}
}

// The bar's line once a plan keeps storage with our servers and holderName's device still holds byteCount bytes: "Your
// hosted storage is ready. Move {size} from {device}." (DESIGN-UI.md ST13).
func sidecarStorageOfferBarLine(holderName string, byteCount int64) *SidecarStorageLine {
	return &SidecarStorageLine{WordId: "storage_ready", ToneId: SidecarStorageLineToneNone, ByteCount: byteCount, Name: holderName, Names: NewStringList()}
}

// The storage's card of a plan's end from its status, nil for none.
func sidecarStoragePlanEndOf(status *SidecarStorageStatus, now time.Time) *SidecarStoragePlanEnd {
	if status == nil || status.PlanEndId == "" {
		return nil
	}
	read := &sidecarStoragePlanEndRead{
		stateId: status.PlanEndId, chosen: status.PlanEndChosen, byteCount: status.PlanEndByteCount,
		canMoveHome: status.CanMoveHome, canTakeOut: true,
	}
	if status.PlanEndedAtMillis != 0 {
		read.endTime = time.UnixMilli(status.PlanEndedAtMillis)
	}
	if status.PlanEndDeletesAtMillis != 0 {
		deleteTime := time.UnixMilli(status.PlanEndDeletesAtMillis)
		read.deleteTime = &deleteTime
	}
	return read.at(now)
}

// Whether it is a move that the person chose, home or between their devices.
func sidecarMoveIsOwn(directionId string) bool {
	switch directionId {
	case SidecarStorageMoveDirectionHome, SidecarStorageMoveDirectionDevice, SidecarStorageMoveDirectionEnclave:
		return true
	}
	return false
}

// A device that can hold the storage, as the core names it.
type sidecarMigrationPlace struct {
	ClientId *Id    `json:"client_id"`
	Name     string `json:"name,omitempty"`
	This     bool   `json:"this,omitempty"`
	Phone    bool   `json:"phone,omitempty"`
	Browser  bool   `json:"browser,omitempty"`
	Enclave  bool   `json:"enclave,omitempty"`
	// the last day of a storage there, 0 for none: the yes names it
	EndsMs int64 `json:"ends_ms,omitempty"`
	// our servers, by way of this device: ClientId is none of a device's
	Servers bool `json:"servers,omitempty"`
	// the move makes it an admin of what only the person's other devices administer
	JoinsAdmins bool `json:"joins_admins,omitempty"`
	// whose folders stay where they are then
	Stays     []*sidecarMigrationStay `json:"stays,omitempty"`
	Blocked   string                  `json:"blocked,omitempty"`
	HeardAtMs int64                   `json:"heard_at_ms,omitempty"`
}

func (self *sidecarMigrationPlace) place() *SidecarStorageMovePlace {
	place := sidecarMovePlaceOf(SidecarStorageStoreNetwork, self.ClientId, self.Name)
	if self.Servers {
		place.StoreId = SidecarStorageStoreHosted
	}
	place.ThisDevice, place.Phone, place.Browser, place.Enclave = self.This, self.Phone, self.Browser, self.Enclave
	place.JoinsAdmins, place.BlockedId, place.HeardAtMillis, place.EndsAtMillis = self.JoinsAdmins, self.Blocked, self.HeardAtMs, self.EndsMs
	return place
}

func sidecarMovePlacesOf(migration *SidecarMigration) []*SidecarStorageMovePlace {
	places := []*SidecarStorageMovePlace{}
	for _, place := range migration.places {
		if place != nil && place.ClientId != nil {
			places = append(places, place.place())
		}
	}
	return places
}

// The last day of a storage at the place of key, 0 for none.
func (self *SidecarMigration) placeEndsMillis(key string) int64 {
	for _, place := range self.places {
		if place != nil && place.ClientId != nil && place.ClientId.String() == key {
			return place.EndsMs
		}
	}
	return 0
}

// What is offered, going to the place of key; itself where nothing or something else was
// chosen.
func (self *SidecarMigration) withPlace(key string) *SidecarMigration {
	for _, place := range self.places {
		if key == "" || place == nil || place.ClientId == nil || place.ClientId.String() != key {
			continue
		}
		chosen := *self
		chosen.Destination, chosen.DestinationId, chosen.DestinationName = SidecarStorageStoreNetwork, place.ClientId, place.Name
		chosen.stays = place.Stays
		if chosen.Blocked == "" {
			chosen.Blocked, chosen.BlockedName = place.Blocked, ""
			if place.Blocked != "" {
				chosen.BlockedName = place.Name
			}
		}
		if place.Enclave {
			chosen.Direction = SidecarStorageMoveDirectionEnclave
		}
		return &chosen
	}
	return self
}

// What a page that holds no storage itself says of a move of the person's choice: nothing where our servers don't hold
// the storage or no other device does, else that it is made on a device.
func sidecarMoveServedOwn(served *sidecarServedMoves, directionId string) *SidecarMigration {
	holds := served.Log != sidecarServedLogDevices
	if holds != (directionId == SidecarStorageMoveDirectionHome) {
		return nil
	}
	offer := newSidecarMigrationOffer()
	offer.Reason, offer.Direction, offer.Driver = "", directionId, false
	offer.Source, offer.Destination = SidecarStorageStoreHosted, SidecarStorageStoreNetwork
	if !holds {
		offer.Source = SidecarStorageStoreNetwork
	}
	offer.Blocked, offer.BlockedName = SidecarStorageMoveBlockedDevice, served.LogDeviceName
	return offer
}

// The direction and the plan that a page looks for.
func sidecarMoveLooksFor(looksForId string) (directionId string, planId string) {
	if sidecarMoveIsOwn(looksForId) {
		return looksForId, SidecarStorageMovePlanNone
	}
	return SidecarStorageMoveDirectionUp, looksForId
}

// Whether migration is what was offered to the page that looks for looksForId, started
// here or before.
func sidecarMoveStartedFor(looksForId string, migration *SidecarMigration) bool {
	if migration.State == "done" {
		return false
	}
	switch looksForId {
	case SidecarStorageMoveDirectionHome:
		return migration.Direction == SidecarStorageMoveDirectionHome
	case SidecarStorageMoveDirectionDevice, SidecarStorageMoveDirectionEnclave:
		return migration.Direction == SidecarStorageMoveDirectionDevice || migration.Direction == SidecarStorageMoveDirectionEnclave
	}
	return migration.Reason == sidecarMigrationUpgrade
}

// What a move of the person's choice has beside the rest: which device holds the storage
// then, what may be done with it, and what the page says.
func (self *sidecarMoveReading) setOwn() {
	migration, move := self.migration, &self.move
	if move.To != nil {
		for _, place := range self.places {
			if place.Key == move.To.Key {
				move.To = place
			}
		}
	}
	if move.To != nil && (move.To.Enclave || migration.Direction == SidecarStorageMoveDirectionEnclave) {
		move.DirectionId, move.To.Enclave = SidecarStorageMoveDirectionEnclave, true
	}
	if move.StepId == SidecarStorageMoveStepOffer {
		if migration.DestinationId == nil && 1 < len(self.places) {
			// it goes to one of Places, and nobody chose which
			move.To = nil
		}
		move.CanStart = move.CanStart && move.To != nil && move.To.BlockedId == ""
	}
	drives := !move.NotHere && !move.Waits
	switch move.StepId {
	case SidecarStorageMoveStepMoving, SidecarStorageMoveStepPaused, SidecarStorageMoveStepFailed:
		move.CanCancel = drives && migration.CanCancel
	}
	// what arrives and is compared is short, and a pause there would keep folders closed
	move.CanPause = move.CanPause && (move.PhaseId == SidecarStorageMovePhaseFetch || move.PhaseId == SidecarStorageMovePhaseNone)
	if move.StepId == SidecarStorageMoveStepFailed || move.WaitsForId == SidecarStorageMoveWaitsForServer {
		move.SupportId = SidecarStorageMoveStepFailed
		if move.StepId != SidecarStorageMoveStepFailed {
			move.SupportId = SidecarStorageMoveWaitsForServer
		}
	} else if move.BlockedId == SidecarStorageMoveBlockedRefused {
		move.SupportId = SidecarStorageMoveBlockedRefused
	}
}

// Asks what would come from our servers to this device: a move at offer, home. It can be
// called before Start, and a second call changes nothing.
func (self *SidecarStorageMoveViewController) LookForHome() {
	self.lookFor(SidecarStorageMoveDirectionHome)
}

// Asks which of the person's devices, their cloud computers among them, can hold the
// storage instead of the one that does: a move at offer with Places, and ChoosePlace
// takes one.
func (self *SidecarStorageMoveViewController) LookForDevice() {
	self.lookFor(SidecarStorageMoveDirectionDevice)
}

// Chooses the place of key among those of the move that is shown, or that is offered.
// Nothing moves.
func (self *SidecarStorageMoveViewController) ChoosePlace(key string) {
	self.do(func() {
		has := func(places []*SidecarStorageMovePlace) bool {
			return slices.ContainsFunc(places, func(place *SidecarStorageMovePlace) bool { return place.Key == key })
		}
		if self.look != nil {
			if !has(sidecarMovePlacesOf(self.look)) {
				return
			}
			self.placeKey, self.placeMoveKey = key, ""
		} else if now := self.moveNow(); now != nil && (now.move.To == nil || now.chosenKey != "") && has(now.places) {
			self.placeKey, self.placeMoveKey = key, now.move.Key
		} else {
			return
		}
		self.take()
	})
}

// Takes the move of key back, with what was copied: the storage stays where it is. Only
// while CanCancel.
func (self *SidecarStorageMoveViewController) Cancel(key string) {
	self.do(func() {
		if now := self.moveNow(); now != nil && now.move.Key == key && now.move.CanCancel {
			self.act(SidecarStorageMoveActCancel, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.cancel(ctx, now.migration)
			})
		}
	})
}

// Does what a button of the move of key says, for the page that was shown as
// planVersion (SidecarStorageMove.PlanVersion). An action that opens a page is the app's,
// and changes nothing here.
func (self *SidecarStorageMoveViewController) Press(planVersion int64, key string, actionId string) {
	switch actionId {
	case SidecarStorageActionStart:
		self.StartMove(planVersion, "")
	case SidecarStorageActionPause:
		self.Pause(key)
	case SidecarStorageActionResume:
		self.Resume(key)
	case SidecarStorageActionCancel:
		self.Cancel(key)
	case SidecarStorageActionRefresh:
		self.Refresh()
	case SidecarStorageActionMobileData:
		self.UseMobileData(key)
	case SidecarStorageActionPauseSession:
		self.PauseSession(key)
	case SidecarStorageActionRemoveDevice:
		self.AnswerRemovedDevice(key, true)
	case SidecarStorageActionKeepDevice:
		self.AnswerRemovedDevice(key, false)
	case SidecarStorageActionGoOnWithout:
		self.GoOnWithout(planVersion)
	}
}

// Unix milliseconds, 0 for the zero time.
func sidecarMillisOf(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
