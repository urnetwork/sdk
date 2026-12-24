//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_move_view_controller.go -- moving storage (DESIGN-UI.md ST7 to
// ST16): what moves and where, a clash at a time, the settings another person
// reviews, how it goes, and what came of it. It is the same page for this
// device's store, another device's and an export.
//
// The storage keeps the move, not the page: its step is read from what the
// storage says, so the page opens on where the move is, on any device that may
// drive it. A person says yes to the plan they saw: StartMove and Answer name what
// was shown, and are dropped once that changed.

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"slices"
	"strings"
	"sync"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarStorageMoveViewListener interface {
	StorageMoveViewChanged()
}

// Where a move is (SidecarStorageMove.StepId).
const (
	// what would move is not listed yet: StartMove lists it, and asks again only if
	// something in it needs a look
	SidecarStorageMoveStepNew = "new"
	// what moves is listed, and waits for the person's yes
	SidecarStorageMoveStepReview = "review"
	// Clash waits for an answer
	SidecarStorageMoveStepClash = "clash"
	// it waits for someone who may write the network's settings
	SidecarStorageMoveStepSettings = "settings"
	SidecarStorageMoveStepMoving   = "moving"
	SidecarStorageMoveStepPaused   = "paused"
	SidecarStorageMoveStepFailed   = "failed"
	SidecarStorageMoveStepDone     = "done"
)

// Where a repo of a move is (SidecarStorageMoveRepoRow.StateId).
const (
	SidecarStorageMoveRepoWaiting = "waiting"
	SidecarStorageMoveRepoMoving  = "moving"
	// every object of it is at the destination, and its source is being freed
	SidecarStorageMoveRepoFreeing = "freeing"
	SidecarStorageMoveRepoMoved   = "moved"
	// it stays at the source, as the person chose
	SidecarStorageMoveRepoSkipped = "skipped"
	SidecarStorageMoveRepoClash   = "clash"
	SidecarStorageMoveRepoReview  = "review"
	// this device cannot move it, another one can
	SidecarStorageMoveRepoElsewhere = "elsewhere"
)

// What was asked of a move (SidecarStorageMoveSnapshot.ActId).
const (
	SidecarStorageMoveActNone   = ""
	SidecarStorageMoveActStart  = "start"
	SidecarStorageMoveActAnswer = "answer"
	SidecarStorageMoveActPause  = "pause"
	SidecarStorageMoveActResume = "resume"
)

// Why a move can't be run from here (SidecarStorageMove.NotHereId).
const (
	SidecarStorageMoveNotHereNone = ""
	// another device drives it, or ur daemon does
	SidecarStorageMoveNotHereDevice = "device"
	// this is a phone, whose store no device moves yet: a phone lists its own
	// store's moves alone, and a computer sees none of them
	SidecarStorageMoveNotHerePhone = "phone"
)

// The key of the plan's hosted storage among the places a store can move to.
const SidecarStorageMoveToHosted = "hosted"

// A store as a move names it.
type SidecarStorageMovePlace struct {
	// StartMove names it: SidecarStorageMoveToHosted, or its device's id
	Key string `json:"key"`
	// a SidecarStorageStore* value: hosted, network, island or export
	StoreId string `json:"store_id"`
	// its device's name, "" for the hosted one
	Name string `json:"name"`
}

type SidecarStorageMovePlaceList struct {
	exportedList[*SidecarStorageMovePlace]
}

func NewSidecarStorageMovePlaceList() *SidecarStorageMovePlaceList {
	return &SidecarStorageMovePlaceList{
		exportedList: *newExportedList[*SidecarStorageMovePlace](),
	}
}

// One move of those that stand, to be chosen among.
type SidecarStorageMoveRow struct {
	Key string `json:"key"`
	// a SidecarStorageMoveStep* value
	StepId string                   `json:"step_id"`
	From   *SidecarStorageMovePlace `json:"from"`
	// nil while the person has not chosen
	To        *SidecarStorageMovePlace `json:"to"`
	ByteCount int64                    `json:"byte_count"`
}

type SidecarStorageMoveRowList struct {
	exportedList[*SidecarStorageMoveRow]
}

func NewSidecarStorageMoveRowList() *SidecarStorageMoveRowList {
	return &SidecarStorageMoveRowList{
		exportedList: *newExportedList[*SidecarStorageMoveRow](),
	}
}

// The move that is shown.
type SidecarStorageMove struct {
	Key string `json:"key"`
	// a SidecarStorageMoveStep* value
	StepId string `json:"step_id"`
	// why there is a move: designated, upgrade, downgrade, lapse, store_moved,
	// store_removed, holder_stopped, holder_lost or import
	ReasonId string                   `json:"reason_id"`
	From     *SidecarStorageMovePlace `json:"from"`
	// nil while the person has not chosen, from Places
	To     *SidecarStorageMovePlace     `json:"to"`
	Places *SidecarStorageMovePlaceList `json:"places"`

	// StartMove names it: what the person says yes to. It rises when any of that
	// changes, and not with progress
	PlanVersion int64 `json:"plan_version"`
	// what moves, without what stays; 0 repos while it is not listed
	RepoCount   int64 `json:"repo_count"`
	ByteCount   int64 `json:"byte_count"`
	ObjectCount int64 `json:"object_count"`
	// the destination's room, -1 when not known, and whether it is too little
	RoomByteCount int64 `json:"room_byte_count"`
	NoRoom        bool  `json:"no_room"`
	// how long the rest should take, 0 when not known
	RemainingMillis int64 `json:"remaining_millis"`

	// what is at the destination, checked there, with its source freed
	MovedRepoCount int64 `json:"moved_repo_count"`
	MovedByteCount int64 `json:"moved_byte_count"`
	// the repo that moves now, "" for none, and what is done to it, a
	// SidecarStorageMoveRepo* value
	NowRepoName  string `json:"now_repo_name"`
	NowRepoState string `json:"now_repo_state"`
	// what stays at the source as the person chose
	SkippedRepoCount int64 `json:"skipped_repo_count"`
	SkippedByteCount int64 `json:"skipped_byte_count"`
	// repos this device cannot move
	ElsewhereRepoCount int64 `json:"elsewhere_repo_count"`
	ClashCount         int64 `json:"clash_count"`
	OpenClashCount     int64 `json:"open_clash_count"`
	// devices the source alone admitted, to admit again
	ReadmitCount int64 `json:"readmit_count"`

	// the device that does the moving, "" for this one: it goes on with this app
	// closed, and waits while that device is away
	DoneByName string `json:"done_by_name"`
	Waits      bool   `json:"waits"`
	// a hosted store's grace end, 0 for none
	GraceEndsAtMillis int64 `json:"grace_ends_at_millis"`
	// what may be done with it on this device now
	CanStart  bool `json:"can_start"`
	CanPause  bool `json:"can_pause"`
	CanResume bool `json:"can_resume"`
	// this device may not drive it, and why, a SidecarStorageMoveNotHere* value
	NotHere   bool   `json:"not_here"`
	NotHereId string `json:"not_here_id"`
	// why it stopped, in the core's words
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
}

// A repo that meets one of the destination's, for the person to choose.
type SidecarStorageMoveClash struct {
	// Answer names it: it rises when what is asked changes
	Version int64 `json:"version"`
	// its place among Count, from 1
	Number int64 `json:"number"`
	Count  int64 `json:"count"`

	RepoName string `json:"repo_name"`
	// what the repo is, a SidecarStorageMoveRepoRow.KindId
	KindId string `json:"kind_id"`
	// name, same_id, singleton or diverged; no_admin, mismatch or no_room for one
	// that came while it moved
	ReasonId string `json:"reason_id"`
	// the source's side
	ByteCount   int64 `json:"byte_count"`
	ObjectCount int64 `json:"object_count"`
	// what may be answered, none of it chosen ahead: keep-both, merge and skip,
	// or retry and skip
	ChoiceIds *StringList `json:"choice_ids"`
	// the name the source's gets with keep-both, "" where that is no choice
	KeepBothName string `json:"keep_both_name"`
	Text         string `json:"text"`
}

// One repo of the move. Immutable.
type SidecarStorageMoveRepoRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Name    string `json:"name"`
	// general, record, config, directory, team_record, mailcfg, vault, mailbox,
	// secret, agents, agent or listeners, "" when not known
	KindId string `json:"kind_id"`
	// a SidecarStorageMoveRepo* value
	StateId     string `json:"state_id"`
	ObjectCount int64  `json:"object_count"`
	ByteCount   int64  `json:"byte_count"`
	// a vault's history, which is counted apart
	History bool `json:"history"`
	// what became of its clash, a choice's id, "" for none
	ChoiceId string `json:"choice_id"`
	Text     string `json:"text"`

	place int
}

type SidecarStorageMoveRepoRowList struct {
	exportedList[*SidecarStorageMoveRepoRow]
}

func NewSidecarStorageMoveRepoRowList() *SidecarStorageMoveRepoRowList {
	return &SidecarStorageMoveRepoRowList{
		exportedList: *newExportedList[*SidecarStorageMoveRepoRow](),
	}
}

// See sidecarListRow.
func (self *SidecarStorageMoveRepoRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarStorageMoveRepoRow) rowVersion() *int64 {
	return &self.Version
}

func compareSidecarStorageMoveRepoRows(a *SidecarStorageMoveRepoRow, b *SidecarStorageMoveRepoRow) int {
	return b.place - a.place
}

// The page as it is now.
type SidecarStorageMoveSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the moves that stand, newest first: more than one is chosen among
	Moves *SidecarStorageMoveRowList `json:"moves"`
	// nil when nothing is to move
	Move *SidecarStorageMove `json:"move"`
	// the one to answer now, nil for none
	Clash *SidecarStorageMoveClash `json:"clash"`
	// the move's repos
	List *SidecarListWindow             `json:"list"`
	Rows *SidecarStorageMoveRepoRowList `json:"rows"`
	// what is being asked, a SidecarStorageMoveAct* value
	ActId string `json:"act_id"`
	// a SidecarStorageNotice* value, and the core's words
	NoticeId   string `json:"notice_id"`
	NoticeText string `json:"notice_text"`
}

// The moves as the storage gives them. Nothing of it is written to.
type sidecarMovesReading struct {
	// oldest first
	migrations []*SidecarMigration
	// the network store's holder, which drives what this device does not hold
	holderName      string
	holderReachable bool
	// this device is a phone
	phone bool
}

func (self *sidecarMovesReading) migration(key string) *SidecarMigration {
	for _, migration := range self.migrations {
		if key != "" && sidecarMoveKeyOf(migration) == key {
			return migration
		}
	}
	return nil
}

// Where the controller reads and acts. Safe for concurrent use.
type sidecarStorageMoveViewSource interface {
	// calls changed when a move may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	// the moves as last read, at once; nil when they were not read yet. With a
	// reading an error says that it is old
	reading() (*sidecarMovesReading, error)
	refresh(ctx context.Context) error
	// starts the move to the place of a key, "" for the one it has or offers, or
	// says yes to what it listed
	start(ctx context.Context, migration *SidecarMigration, placeKey string) (*SidecarResult, error)
	answer(ctx context.Context, clash *SidecarMigrationClash, choiceId string) (*SidecarResult, error)
	pause(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
	resume(ctx context.Context, migration *SidecarMigration) (*SidecarResult, error)
}

func sidecarMoveKeyOf(migration *SidecarMigration) string {
	if migration == nil || migration.MigrationId == nil {
		return ""
	}
	return migration.MigrationId.String()
}

// A move and what is asked of the person in it, made whole from the storage's
// record.
type sidecarMoveReading struct {
	migration *SidecarMigration
	move      SidecarStorageMove
	places    []*SidecarStorageMovePlace
	rows      []*SidecarStorageMoveRepoRow
	// the first clash that waits, nil for none, and it as it is shown
	openClash *SidecarMigrationClash
	clash     sidecarMoveClash
	// what the person says yes to
	plan [sha256.Size]byte
}

// A clash as the state holds it; no choices for none.
type sidecarMoveClash struct {
	key       string
	shown     SidecarStorageMoveClash
	choiceIds []string
}

func sidecarMoveClashKeyOf(clash *SidecarMigrationClash) string {
	if clash.ClashId != nil {
		return clash.ClashId.String()
	}
	return ""
}

func sidecarMovePlaceOf(storeId string, sidecarId *Id, name string) *SidecarStorageMovePlace {
	place := &SidecarStorageMovePlace{StoreId: storeId, Name: sidecarShownName(name)}
	switch {
	case storeId == SidecarStorageStoreHosted:
		place.Key = SidecarStorageMoveToHosted
	case sidecarId != nil:
		place.Key = sidecarId.String()
	}
	return place
}

func sidecarMoveFromOf(migration *SidecarMigration) *SidecarStorageMovePlace {
	return sidecarMovePlaceOf(migration.Source, nil, migration.SourceName)
}

func sidecarMoveToOf(migration *SidecarMigration) *SidecarStorageMovePlace {
	if migration.Destination == "" {
		return nil
	}
	return sidecarMovePlaceOf(migration.Destination, migration.DestinationId, migration.DestinationName)
}

// The clashes in the order they are asked in.
func sidecarMoveClashesOf(migration *SidecarMigration) []*SidecarMigrationClash {
	if migration.Clashes == nil {
		return nil
	}
	clashes := slices.DeleteFunc(slices.Clone(migration.Clashes.getAll()), func(clash *SidecarMigrationClash) bool {
		return clash == nil
	})
	slices.SortStableFunc(clashes, func(a *SidecarMigrationClash, b *SidecarMigrationClash) int {
		return int(a.Order) - int(b.Order)
	})
	return clashes
}

func sidecarMoveReposOf(migration *SidecarMigration) []*SidecarMigrationRepo {
	if migration.Repos == nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(migration.Repos.getAll()), func(repo *SidecarMigrationRepo) bool {
		return repo == nil || repo.RepoId == nil
	})
}

// A repo's kind: the core's name of it without its prefix.
func sidecarMoveKindOf(kind string) string {
	kind = strings.ToLower(strings.TrimPrefix(kind, "REPO_KIND_"))
	if kind == "unspecified" {
		return ""
	}
	return kind
}

func sidecarMoveStepOf(migration *SidecarMigration) string {
	waits, settings := false, false
	for _, clash := range sidecarMoveClashesOf(migration) {
		waits = waits || clash.Open && !clash.Review
		settings = settings || clash.Review
	}
	switch migration.State {
	case "done":
		return SidecarStorageMoveStepDone
	case "failed":
		return SidecarStorageMoveStepFailed
	case "running":
		return SidecarStorageMoveStepMoving
	}
	switch {
	case migration.Running:
		// an act of it runs, before its state says so
		return SidecarStorageMoveStepMoving
	case waits:
		return SidecarStorageMoveStepClash
	case migration.NeedsReview && !migration.Reviewed:
		return SidecarStorageMoveStepReview
	case settings:
		return SidecarStorageMoveStepSettings
	case migration.State == "pending":
		return SidecarStorageMoveStepNew
	}
	return SidecarStorageMoveStepPaused
}

func sidecarMoveRepoStateOf(repo *SidecarMigrationRepo, clash *SidecarMigrationClash) string {
	switch repo.Step {
	case "freed":
		return SidecarStorageMoveRepoMoved
	case "skipped":
		return SidecarStorageMoveRepoSkipped
	case "review":
		return SidecarStorageMoveRepoReview
	}
	switch {
	case clash != nil && clash.Open && !clash.Review:
		return SidecarStorageMoveRepoClash
	case !repo.Admin:
		return SidecarStorageMoveRepoElsewhere
	}
	switch repo.Step {
	case "", "inventoried":
		return SidecarStorageMoveRepoWaiting
	case "verified", "activated", "freeing_source", "delivering_keys":
		return SidecarStorageMoveRepoFreeing
	}
	return SidecarStorageMoveRepoMoving
}

// The move of migration as the page shows it.
func newSidecarMoveReading(reading *sidecarMovesReading, migration *SidecarMigration) *sidecarMoveReading {
	now := &sidecarMoveReading{
		migration: migration,
		move: SidecarStorageMove{
			Key:               sidecarMoveKeyOf(migration),
			StepId:            sidecarMoveStepOf(migration),
			ReasonId:          migration.Reason,
			From:              sidecarMoveFromOf(migration),
			To:                sidecarMoveToOf(migration),
			RoomByteCount:     migration.RoomByteCount,
			GraceEndsAtMillis: migration.GraceEndMillis,
			ErrorId:           migration.Code,
			ErrorText:         sidecarShownText(migration.Message),
			NotHere:           !migration.Driver,
		},
	}
	move := &now.move
	switch {
	case !move.NotHere:
	case reading.phone:
		move.NotHereId = SidecarStorageMoveNotHerePhone
	default:
		move.NotHereId = SidecarStorageMoveNotHereDevice
	}
	if migration.Choices != nil {
		for _, choice := range migration.Choices.getAll() {
			if choice == nil {
				continue
			}
			storeId := SidecarStorageStoreNetwork
			if choice.State == SidecarStorageStoreHosted {
				storeId = SidecarStorageStoreHosted
			}
			now.places = append(now.places, sidecarMovePlaceOf(storeId, choice.SidecarId, choice.Name))
		}
	}
	if migration.Readmit != nil {
		move.ReadmitCount = int64(migration.Readmit.Len())
	}
	if migration.HeldElsewhere {
		move.DoneByName = reading.holderName
		move.Waits = !reading.holderReachable
	}

	repoClashes := map[string]*SidecarMigrationClash{}
	repos := map[string]*SidecarMigrationRepo{}
	clashes := sidecarMoveClashesOf(migration)
	for i, clash := range clashes {
		if clash.RepoId != nil {
			repoClashes[clash.RepoId.String()] = clash
		}
		if clash.Open && !clash.Review {
			move.OpenClashCount += 1
			if now.openClash == nil {
				now.openClash = clash
				now.clash.shown.Number = int64(i + 1)
			}
		}
	}
	move.ClashCount = int64(len(clashes))
	for i, repo := range sidecarMoveReposOf(migration) {
		row := &SidecarStorageMoveRepoRow{
			Key:         repo.RepoId.String(),
			Name:        sidecarShownName(repo.Name),
			KindId:      sidecarMoveKindOf(repo.Kind),
			ObjectCount: repo.ObjectCount,
			ByteCount:   repo.ByteCount,
			History:     repo.Vault,
			Text:        sidecarShownText(repo.Message),
			place:       i,
		}
		clash := repoClashes[row.Key]
		row.StateId = sidecarMoveRepoStateOf(repo, clash)
		if clash != nil {
			row.ChoiceId = clash.Choice
		}
		repos[row.Key] = repo
		now.rows = append(now.rows, row)
		if row.StateId == SidecarStorageMoveRepoSkipped {
			move.SkippedRepoCount += 1
			move.SkippedByteCount += row.ByteCount
			continue
		}
		move.RepoCount += 1
		move.ByteCount += row.ByteCount
		move.ObjectCount += row.ObjectCount
		switch row.StateId {
		case SidecarStorageMoveRepoMoved:
			move.MovedRepoCount += 1
			move.MovedByteCount += row.ByteCount
		case SidecarStorageMoveRepoElsewhere:
			move.ElsewhereRepoCount += 1
		case SidecarStorageMoveRepoMoving, SidecarStorageMoveRepoFreeing:
			if move.NowRepoState == "" {
				move.NowRepoName, move.NowRepoState = row.Name, row.StateId
			}
		}
	}
	if len(now.rows) == 0 {
		move.ByteCount = migration.ByteCount
	}
	left := move.ByteCount - move.MovedByteCount
	move.NoRoom = 0 <= move.RoomByteCount && move.StepId != SidecarStorageMoveStepDone && move.RoomByteCount < left
	if 0 < move.ByteCount && 0 < migration.EstimateMillis {
		move.RemainingMillis = int64(float64(migration.EstimateMillis) * float64(left) / float64(move.ByteCount))
	}

	// a device that is away answers nothing
	drives := migration.Driver && !move.Waits
	move.CanStart = drives && (move.StepId == SidecarStorageMoveStepNew || move.StepId == SidecarStorageMoveStepReview && !move.NoRoom)
	move.CanPause = drives && move.StepId == SidecarStorageMoveStepMoving
	move.CanResume = drives && (move.StepId == SidecarStorageMoveStepPaused || move.StepId == SidecarStorageMoveStepFailed)
	now.setClash(repos, int64(len(clashes)))
	now.setPlan()
	return now
}

// Shows the clash that waits, where this device may answer it.
func (self *sidecarMoveReading) setClash(repos map[string]*SidecarMigrationRepo, clashCount int64) {
	clash := self.openClash
	if clash == nil || self.move.StepId != SidecarStorageMoveStepClash || self.move.NotHere || self.move.Waits {
		self.openClash = nil
		self.clash = sidecarMoveClash{}
		return
	}
	self.clash.key = sidecarMoveClashKeyOf(clash)
	if clash.Choices != nil {
		self.clash.choiceIds = slices.Clone(clash.Choices.getAll())
	}
	shown := &self.clash.shown
	shown.Count = clashCount
	shown.RepoName = sidecarShownName(clash.Name)
	shown.KindId = sidecarMoveKindOf(clash.Kind)
	shown.ReasonId = clash.Reason
	shown.Text = sidecarShownText(clash.Message)
	if slices.Contains(self.clash.choiceIds, SidecarMigrationKeepBoth) {
		shown.KeepBothName = sidecarShownName(clash.KeepBothName)
	}
	if clash.RepoId != nil {
		if repo := repos[clash.RepoId.String()]; repo != nil {
			shown.ByteCount, shown.ObjectCount = repo.ByteCount, repo.ObjectCount
			if shown.RepoName == "" {
				shown.RepoName = sidecarShownName(repo.Name)
			}
		}
	}
}

// What StartMove says yes to, in short: the places, the repos with their sizes and
// what stays, and the room. Progress is no part of it.
func (self *sidecarMoveReading) setPlan() {
	hash := sha256.New()
	add := func(text string) {
		hash.Write(binary.AppendUvarint(nil, uint64(len(text))))
		hash.Write([]byte(text))
	}
	count := func(value int64) {
		hash.Write(binary.AppendVarint(nil, value))
	}
	add(self.move.Key)
	add(self.move.StepId)
	for _, place := range append([]*SidecarStorageMovePlace{self.move.From, self.move.To}, self.places...) {
		if place == nil {
			add("")
			continue
		}
		add(place.StoreId)
		add(place.Key)
		add(place.Name)
	}
	count(self.move.RoomByteCount)
	for _, row := range self.rows {
		add(row.Key)
		count(row.ByteCount)
		if row.StateId == SidecarStorageMoveRepoSkipped || row.StateId == SidecarStorageMoveRepoElsewhere {
			add(row.StateId)
		}
	}
	hash.Sum(self.plan[:0])
}

// The rows of the move that is shown as their list's source. Safe for concurrent
// use.
type sidecarMoveRepoPages struct {
	stateLock sync.Mutex
	rows      []*SidecarStorageMoveRepoRow
}

func (self *sidecarMoveRepoPages) set(rows []*SidecarStorageMoveRepoRow) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.rows = rows
}

// See sidecarListSource.
func (self *sidecarMoveRepoPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarStorageMoveRepoRow]) (*sidecarPage[SidecarStorageMoveRepoRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return sidecarPageOf(self.rows, request, compareSidecarStorageMoveRepoRows), nil
}

type sidecarStorageMoveViewState struct {
	read sidecarRead
	// newest first
	moves []*SidecarStorageMoveRow
	// the move that is shown, "" for none: it stays the one shown while it stands
	shownKey    string
	move        SidecarStorageMove
	places      []*SidecarStorageMovePlace
	plan        [sha256.Size]byte
	planVersion int64

	clash        sidecarMoveClash
	clashVersion int64

	reposRead sidecarRead
	window    sidecarWindow[SidecarStorageMoveRepoRow]

	actId      string
	noticeId   string
	noticeText string
}

type SidecarStorageMoveViewController struct {
	*sidecarView[sidecarStorageMoveViewState]
	source sidecarStorageMoveViewSource
	told   sidecarViewFold

	// the goroutine's own
	pages      *sidecarMoveRepoPages
	list       *sidecarList[sidecarStorageMoveViewState, SidecarStorageMoveRepoRow]
	refreshes  sidecarViewAsks
	acts       sidecarViewSends
	answeredAt time.Time
}

func newSidecarStorageMoveViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageMoveViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarStorageMoveViewController {
	self := &SidecarStorageMoveViewController{
		source: source,
		pages:  &sidecarMoveRepoPages{},
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarStorageMoveViewState{}, sidecarViewHooks[sidecarStorageMoveViewState]{
		member: member,
		left: func(state *sidecarStorageMoveViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop:  func() { self.pages.set(nil) },
		forget: func(state *sidecarStorageMoveViewState) {
			if state.read.hidden != "" {
				state.moves = nil
				state.shownKey = ""
				state.move = SidecarStorageMove{}
				state.places = nil
				state.clash = sidecarMoveClash{}
				state.window = sidecarWindow[SidecarStorageMoveRepoRow]{}
			}
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarStorageMoveViewState, SidecarStorageMoveRepoRow]{
		source:   self.pages,
		settings: listSettings,
		windowOf: func(state *sidecarStorageMoveViewState) *sidecarWindow[SidecarStorageMoveRepoRow] {
			return &state.window
		},
		readOf:      func(state *sidecarStorageMoveViewState) *sidecarRead { return &state.reposRead },
		compare:     compareSidecarStorageMoveRepoRows,
		newestFirst: true,
	})
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarStorageMoveViewController) AddListener(listener SidecarStorageMoveViewListener) Sub {
	return self.listen(listener.StorageMoveViewChanged)
}

func (self *SidecarStorageMoveViewController) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.told.do(self.do, self.take)
	})
	self.take()
}

func sidecarStorageMoveReadOf(state *sidecarStorageMoveViewState) *sidecarRead {
	return &state.read
}

// The move to show: the one shown while it stands, else the one that asks for
// the person or runs, the newest of those alike.
func sidecarMoveShownOf(reading *sidecarMovesReading, shownKey string) *SidecarMigration {
	if migration := reading.migration(shownKey); migration != nil {
		return migration
	}
	stepIds := []string{
		SidecarStorageMoveStepMoving,
		SidecarStorageMoveStepClash,
		SidecarStorageMoveStepReview,
		SidecarStorageMoveStepPaused,
		SidecarStorageMoveStepFailed,
		SidecarStorageMoveStepNew,
		SidecarStorageMoveStepSettings,
		SidecarStorageMoveStepDone,
	}
	var shown *SidecarMigration
	rank := len(stepIds)
	for _, migration := range reading.migrations {
		if sidecarMoveKeyOf(migration) == "" {
			continue
		}
		if at := slices.Index(stepIds, sidecarMoveStepOf(migration)); at <= rank {
			shown, rank = migration, at
		}
	}
	return shown
}

// Shows the moves as they were last read.
func (self *SidecarStorageMoveViewController) take() {
	reading, err := self.source.reading()
	if reading == nil && err == nil {
		// not read yet
		return
	}
	if err == nil {
		self.answeredAt = time.Now()
	}
	var now *sidecarMoveReading
	var moves []*SidecarStorageMoveRow
	if reading != nil {
		if migration := sidecarMoveShownOf(reading, self.current().shownKey); migration != nil {
			now = newSidecarMoveReading(reading, migration)
		}
		for _, migration := range slices.Backward(reading.migrations) {
			if key := sidecarMoveKeyOf(migration); key != "" {
				moves = append(moves, &SidecarStorageMoveRow{
					Key: key, StepId: sidecarMoveStepOf(migration), From: sidecarMoveFromOf(migration), To: sidecarMoveToOf(migration), ByteCount: migration.ByteCount,
				})
			}
		}
	}
	hidden := false
	self.change(func(state *sidecarStorageMoveViewState) {
		hidden = sidecarReadHeld(state, sidecarStorageMoveReadOf, reading != nil, err, self.answeredAt, func() bool {
			state.moves = moves
			state.show(now)
			return now == nil
		})
	})
	if hidden {
		self.forgetState()
		return
	}
	if reading == nil {
		return
	}
	if now == nil {
		self.pages.set(nil)
	} else {
		self.pages.set(now.rows)
	}
	self.list.refresh(false)
}

// Sets the move that is shown, nil for none. What the person says yes to gets
// another version when it is another.
func (self *sidecarStorageMoveViewState) show(now *sidecarMoveReading) {
	if now == nil {
		self.shownKey, self.move, self.places, self.clash = "", SidecarStorageMove{}, nil, sidecarMoveClash{}
		return
	}
	self.shownKey, self.move, self.places = now.move.Key, now.move, now.places
	if self.plan != now.plan {
		self.plan = now.plan
		self.planVersion += 1
	}
	if clash := self.clash; clash.key != now.clash.key || !clash.asksAs(&now.clash) {
		self.clashVersion += 1
	}
	self.clash = now.clash
}

// Whether other asks the same of the person.
func (self *sidecarMoveClash) asksAs(other *sidecarMoveClash) bool {
	return self.shown == other.shown && slices.Equal(self.choiceIds, other.choiceIds)
}

// Shows the move of key, which stays shown while it stands.
func (self *SidecarStorageMoveViewController) Choose(key string) {
	self.do(func() {
		reading, err := self.source.reading()
		if err != nil || reading == nil || reading.migration(key) == nil || self.current().shownKey == key {
			return
		}
		self.change(func(state *sidecarStorageMoveViewState) {
			state.shownKey = key
			state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
		})
		self.take()
		self.list.openNewest()
	})
}

// Reads the moves again: the person's Retry or pull.
func (self *SidecarStorageMoveViewController) Refresh() {
	self.do(func() { self.refresh(true) })
}

func (self *SidecarStorageMoveViewController) refresh(asked bool) {
	self.change(func(state *sidecarStorageMoveViewState) { state.read.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
		return true, self.source.refresh(ctx)
	}, func(refreshed bool, err error) {
		if err != nil {
			self.change(func(state *sidecarStorageMoveViewState) { state.read.fail(err, self.answeredAt) })
			return
		}
		self.take()
	})
}

func (self *SidecarStorageMoveViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarStorageMoveViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// The move that is shown as it is now, while nothing is asked of it; else nil,
// and the page shows what changed.
func (self *SidecarStorageMoveViewController) moveNow() *sidecarMoveReading {
	state := self.current()
	if state.actId != "" || state.shownKey == "" {
		return nil
	}
	if reading, err := self.source.reading(); err == nil && reading != nil {
		if migration := reading.migration(state.shownKey); migration != nil {
			return newSidecarMoveReading(reading, migration)
		}
	}
	self.take()
	return nil
}

// Starts the move to the place of placeKey, "" where it has one or offers only
// one, or says yes to what it listed. planVersion is the plan that was shown.
func (self *SidecarStorageMoveViewController) StartMove(planVersion int64, placeKey string) {
	self.do(func() {
		now := self.moveNow()
		if now == nil {
			return
		}
		if state := self.current(); state.planVersion != planVersion || state.plan != now.plan || !now.move.CanStart || !now.takesTo(placeKey) {
			self.take()
			return
		}
		self.act(SidecarStorageMoveActStart, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.start(ctx, now.migration, placeKey)
		})
	})
}

// Whether the move can go to the place of key, "" for the only one.
func (self *sidecarMoveReading) takesTo(key string) bool {
	switch {
	case self.move.To != nil:
		return key == "" || key == self.move.To.Key
	case key == "":
		return len(self.places) <= 1
	}
	return slices.ContainsFunc(self.places, func(place *SidecarStorageMovePlace) bool { return place.Key == key })
}

// Answers the clash that was shown as clashVersion with one of its choices.
func (self *SidecarStorageMoveViewController) Answer(clashVersion int64, choiceId string) {
	self.do(func() {
		now := self.moveNow()
		if now == nil {
			return
		}
		state := self.current()
		if now.openClash == nil || now.move.NotHere || now.move.Waits || state.clashVersion != clashVersion ||
			state.clash.key != now.clash.key || !state.clash.asksAs(&now.clash) || !slices.Contains(now.clash.choiceIds, choiceId) {
			self.take()
			return
		}
		self.act(SidecarStorageMoveActAnswer, func(ctx context.Context) (*SidecarResult, error) {
			return self.source.answer(ctx, now.openClash, choiceId)
		})
	})
}

// Stops the move of key at the next point it can go on from.
func (self *SidecarStorageMoveViewController) Pause(key string) {
	self.do(func() {
		if now := self.moveNow(); now != nil && now.move.Key == key && now.move.CanPause {
			self.act(SidecarStorageMoveActPause, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.pause(ctx, now.migration)
			})
		}
	})
}

// Goes on with the move of key where it stopped.
func (self *SidecarStorageMoveViewController) Resume(key string) {
	self.do(func() {
		if now := self.moveNow(); now != nil && now.move.Key == key && now.move.CanResume {
			self.act(SidecarStorageMoveActResume, func(ctx context.Context) (*SidecarResult, error) {
				return self.source.resume(ctx, now.migration)
			})
		}
	})
}

func (self *SidecarStorageMoveViewController) act(actId string, act func(ctx context.Context) (*SidecarResult, error)) {
	self.change(func(state *sidecarStorageMoveViewState) {
		state.actId = actId
		state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
	})
	sidecarViewSend(self.sidecarView, &self.acts, act, func(result *SidecarResult, err error) {
		noticeId, text := sidecarStorageNoticeOf(result, err)
		self.change(func(state *sidecarStorageMoveViewState) {
			state.actId = ""
			state.noticeId, state.noticeText = noticeId, text
		})
		if self.stopped {
			// start takes what the page shows then
			return
		}
		self.take()
		self.refresh(false)
	})
}

// The notice was seen.
func (self *SidecarStorageMoveViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarStorageMoveViewState) {
			state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
		})
	})
}

// The page now, whole.
func (self *SidecarStorageMoveViewController) GetSnapshot() *SidecarStorageMoveSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its repos as what changed since the version the app holds.
func (self *SidecarStorageMoveViewController) GetSnapshotSince(version int64) *SidecarStorageMoveSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarStorageMoveRepoRow]
	if held != nil {
		heldWindow = &held.window
	}
	snapshot := &SidecarStorageMoveSnapshot{
		Version:    nowVersion,
		Read:       sidecarReadWithRows(&state.read, &state.reposRead).snapshot(),
		Moves:      NewSidecarStorageMoveRowList(),
		Rows:       NewSidecarStorageMoveRepoRowList(),
		ActId:      state.actId,
		NoticeId:   state.noticeId,
		NoticeText: state.noticeText,
	}
	snapshot.Moves.addAll(state.moves...)
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	if state.shownKey != "" {
		move := state.move
		move.PlanVersion = state.planVersion
		move.Places = NewSidecarStorageMovePlaceList()
		move.Places.addAll(state.places...)
		snapshot.Move = &move
	}
	if len(state.clash.choiceIds) != 0 {
		clash := state.clash.shown
		clash.Version = state.clashVersion
		clash.ChoiceIds = NewStringList()
		clash.ChoiceIds.addAll(state.clash.choiceIds...)
		snapshot.Clash = &clash
	}
	return snapshot
}
