//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_repositories.go -- the git repositories on Account > Storage
// (DESIGN.md 11.11, "A new repository"; owner decision 1176): the person's own
// by the names they gave them, the others this device opens, and a new one.
//
// A repository is made once. One whose making was cut short is in the list as
// Unfinished, and MakeRepository with its name again finishes it, so the page
// may offer the same button after every answer. What is made lives where the
// network's data does (SidecarStorageSnapshot.Where).

import (
	"context"
	"errors"
	"strings"
)

// What this device may do in a repository (SidecarStorageRepository.AccessId).
const (
	SidecarStorageRepositoryWrites = "write"
	SidecarStorageRepositoryReads  = "read"
	SidecarStorageRepositoryClosed = "none"
)

// Why no repository was made (SidecarStorageRepositoryAnswer.RefusalId), the
// core's codes and one of the page's own.
const (
	SidecarRepositoryRefusedNone = ""
	// the person has one of this name, which the answer shows
	SidecarRepositoryRefusedTaken = "taken"
	// another of their devices is making one of this name, which the answer shows
	SidecarRepositoryRefusedElsewhere = "elsewhere"
	// it is begun and not done, or the answer was lost: the same name finishes it
	SidecarRepositoryRefusedUnfinished = "unfinished"
	// it cannot be a name: empty, too long, or with a slash
	SidecarRepositoryRefusedName = "name"
	// the network has no team to show it to
	SidecarRepositoryRefusedNoTeam = "no_team"
	// in a browser, whose own sheet asks before the team sees one: nothing was made
	SidecarRepositoryRefusedNotConfirmed = "not_confirmed"
	// a team's admin has to make the first private one
	SidecarRepositoryRefusedDirectory = "directory"
	// the network's storage has no room
	SidecarRepositoryRefusedFull = "full"
	// the device that holds the network's storage is away
	SidecarRepositoryRefusedHolderOffline = "holder_offline"
	// no answer from the network, and nothing was made
	SidecarRepositoryRefusedUnreachable = "unreachable"
	// the person's list has no room for another name
	SidecarRepositoryRefusedMaxCount = "max_count"
	// this device may not make one
	SidecarRepositoryRefusedDevice = "device"
	// a newer version of the app wrote what is stored
	SidecarRepositoryRefusedCantRead = "cant_read"
	// this device is not set up, or has no repositories
	SidecarRepositoryRefusedNotEnrolled = "not_enrolled"
	SidecarRepositoryRefusedUnavailable = "unavailable"
	// any other reason
	SidecarRepositoryRefusedFailed = "failed"
)

// One git repository of the network.
type SidecarStorageRepository struct {
	// its id, which the page shows where Name is ""
	Key  string `json:"key"`
	Name string `json:"name"`
	// what git clones, to copy; "" where it is not known here
	Address string `json:"address"`
	// a name for the folder of a clone: git clone <Address> <FolderName>
	FolderName string `json:"folder_name"`
	// the person named it
	Own bool `json:"own"`
	// the team's directory shows it
	ForTeam bool `json:"for_team"`
	// a SidecarStorageRepository* value
	AccessId string `json:"access_id"`
	// 0 where the person did not make it, or it is not finished
	MadeAtMillis int64 `json:"made_at_millis"`
	// making it was cut short: MakeRepository with its name goes on. On another
	// device, DeviceName, it may still be going
	Unfinished bool   `json:"unfinished"`
	DeviceName string `json:"device_name"`
	// "Keep offline" is offered, and is on (SetRepositoryKeptOffline, sidecar_storage_kept.go)
	CanKeepOffline bool `json:"can_keep_offline"`
	KeepsOffline   bool `json:"keeps_offline"`
	// the row "Rules for folders" is there: it is finished, and this person can read it
	// (OpenRepositoryFoldersViewController)
	CanOpenFolders bool `json:"can_open_folders"`
}

type SidecarStorageRepositoryList struct {
	exportedList[*SidecarStorageRepository]
}

func NewSidecarStorageRepositoryList() *SidecarStorageRepositoryList {
	return &SidecarStorageRepositoryList{
		exportedList: *newExportedList[*SidecarStorageRepository](),
	}
}

// How the last MakeRepository went.
type SidecarStorageRepositoryAnswer struct {
	// the name that was asked for
	Name string `json:"name"`
	// a SidecarRepositoryRefused* value, "" when it was made
	RefusalId string `json:"refusal_id"`
	// it finished one that was begun before
	Resumed bool `json:"resumed"`
	// the one that was made, or the one that has the name; nil for none
	Repository *SidecarStorageRepository `json:"repository"`
}

// The repositories as they are now.
type SidecarStorageRepositories struct {
	Read *SidecarReadState `json:"read"`
	// by name, those without one last
	Rows *SidecarStorageRepositoryList `json:"rows"`
	// "New repository" is offered, and with it "Show it to your team"
	CanMake bool `json:"can_make"`
	HasTeam bool `json:"has_team"`
	// one is being made
	Making bool `json:"making"`
	// nil until one was asked for, and after DismissRepositoryAnswer
	Answer *SidecarStorageRepositoryAnswer `json:"answer"`
}

type sidecarStorageRepositoriesReading struct {
	rows    []*SidecarStorageRepository
	canMake bool
	hasTeam bool
}

// Where the repositories are read and made. Safe for concurrent use.
type sidecarStorageRepositorySource interface {
	repositories(ctx context.Context) (*sidecarStorageRepositoriesReading, error)
	// a refusal is an answer; an error is an answer that was lost
	makeRepository(ctx context.Context, name string, forTeam bool) (*SidecarStorageRepositoryAnswer, error)
}

type sidecarStorageRepositoriesState struct {
	read    sidecarRead
	reading sidecarStorageRepositoriesReading
	making  bool
	answer  *SidecarStorageRepositoryAnswer
}

func (self *SidecarStorageViewController) newRepositoriesReader() *sidecarReader[sidecarStorageViewState, *sidecarStorageRepositoriesReading] {
	return &sidecarReader[sidecarStorageViewState, *sidecarStorageRepositoriesReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarStorageViewState) *sidecarRead { return &state.repositories.read },
		read:   self.source.repositories,
		set: func(state *sidecarStorageViewState, reading *sidecarStorageRepositoriesReading) bool {
			state.repositories.reading = *reading
			return len(reading.rows) == 0
		},
	}
}

// Makes a git repository named name, or finishes the one of that name that this
// device began. forTeam lets the team see it in its directory and ask for
// access. It goes on when the page closes.
func (self *SidecarStorageViewController) MakeRepository(name string, forTeam bool) {
	self.do(func() {
		state := &self.current().repositories
		name := strings.TrimSpace(name)
		if state.making || !state.reading.canMake || name == "" {
			return
		}
		self.change(func(state *sidecarStorageViewState) {
			state.repositories.making, state.repositories.answer = true, nil
		})
		sidecarViewSend(self.sidecarView, &self.makes, func(ctx context.Context) (*SidecarStorageRepositoryAnswer, error) {
			return self.source.makeRepository(ctx, name, forTeam)
		}, func(answer *SidecarStorageRepositoryAnswer, err error) {
			self.change(func(state *sidecarStorageViewState) {
				state.repositories.making = false
				switch {
				case errors.Is(err, errSidecarViewLeft):
				case err != nil || answer == nil:
					state.repositories.answer = &SidecarStorageRepositoryAnswer{Name: name, RefusalId: SidecarRepositoryRefusedUnfinished}
				default:
					state.repositories.answer = answer
				}
			})
			// the list is read again whatever the answer: a start does it for a
			// page that is stopped
			self.repositories.ask(false)
		})
	})
}

// The answer was seen.
func (self *SidecarStorageViewController) DismissRepositoryAnswer() {
	self.do(func() {
		self.change(func(state *sidecarStorageViewState) { state.repositories.answer = nil })
	})
}

func (self *sidecarStorageRepositoriesState) snapshot(kept *sidecarStorageKept, canKeep bool) *SidecarStorageRepositories {
	repositories := &SidecarStorageRepositories{
		Read:    self.read.snapshot(),
		Rows:    NewSidecarStorageRepositoryList(),
		CanMake: self.reading.canMake,
		HasTeam: self.reading.hasTeam,
		Making:  self.making,
		Answer:  self.answer,
	}
	for _, row := range self.reading.rows {
		shown := *row
		shown.KeepsOffline = kept.offline[row.Key]
		// one that this device can't open, or that isn't finished, has nothing here
		shown.CanKeepOffline = shown.KeepsOffline || canKeep && row.AccessId != SidecarStorageRepositoryClosed && !row.Unfinished
		repositories.Rows.Add(&shown)
	}
	return repositories
}
