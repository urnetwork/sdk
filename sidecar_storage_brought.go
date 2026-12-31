//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_brought.go -- what comes into a storage in use, as the pages of it show it: the counts by kind, the names
// that changed, what stays where it is and what the bringing waits for (sidecar's storage_brought.go).

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// What a line counts (SidecarStorageBroughtPart.KindId), in the order the lines stand.
const (
	// "3 repositories"
	SidecarStorageBroughtRepositories = "repositories"
	// "Mail", with no count, as every line below
	SidecarStorageBroughtMail = "mail"
	// "Mail addresses"
	SidecarStorageBroughtAddresses = "addresses"
	// "Logins, secrets and sessions"
	SidecarStorageBroughtVault = "vault"
	// "Agents"
	SidecarStorageBroughtAgents = "agents"
	// "Device names"
	SidecarStorageBroughtSettings = "settings"
)

var sidecarStorageBroughtOrder = []string{
	SidecarStorageBroughtRepositories, SidecarStorageBroughtVault, SidecarStorageBroughtMail, SidecarStorageBroughtAddresses,
	SidecarStorageBroughtAgents, SidecarStorageBroughtSettings,
}

// Why something stayed where it is (SidecarStorageStayedRow.ReasonId).
const (
	// "Another person's. Their own device brings it."
	SidecarStorageStaysOtherMember = "other_member"
	// "Only an admin of it can bring it."
	SidecarStorageStaysNotAdmin = "not_admin"
	// "You haven't said yes to who could read it there."
	SidecarStorageStaysReaders = "readers"
	// brought back, where nobody was asked: "It stays out so that nobody new can read it."
	SidecarStorageStaysNewReaders = "new_readers"
	// "Your network's rules don't allow it."
	SidecarStorageStaysRules = "rules"
	// "It couldn't be put together with the one that is there."
	SidecarStorageStaysDiffers = "differs"
	// a rule or tag of this device's own: "It says who may do what. Add it in your network's rules if you want it there."
	SidecarStorageStaysAccess = "access"
	// "You left it out."
	SidecarStorageStaysLeftOut = "left_out"
	// "Another device never finished it here."
	SidecarStorageStaysUnfinished = "unfinished"
	// "This version can't bring its git history over yet. It stays where it is."
	SidecarStorageStaysGit = "git"
	// the same of a takeout's: "This version can't bring git history back yet. The git file stays in the export. You can
	// open it with git clone."
	SidecarStorageStaysGitFile = "git_file"
)

// What the bringing waits for (WaitsId). It goes on by itself.
const (
	SidecarStorageBringWaitsNone = ""
	// "It goes on when nas is online."
	SidecarStorageBringWaitsHolder = "holder"
	// "The storage is full. It goes on once there is room."
	SidecarStorageBringWaitsRoom = "room"
	// "This device is full. It goes on once there is room."
	SidecarStorageBringWaitsRoomHere = "room_here"
	// "It goes on while the app is open."
	SidecarStorageBringWaitsApp = "app"
	// "It goes on over Wi-Fi."
	SidecarStorageBringWaitsUnmetered = "unmetered"
	// the rows of Readers wait for the person
	SidecarStorageBringWaitsReaders = "readers"
	// "It didn't work just now. It is tried again."
	SidecarStorageBringWaitsRetry = "retry"
)

type SidecarStorageBroughtPart struct {
	// a SidecarStorageBrought* value
	KindId    string `json:"kind_id"`
	Count     int64  `json:"count"`
	ByteCount int64  `json:"byte_count"`
}

type SidecarStorageBroughtPartList struct {
	exportedList[*SidecarStorageBroughtPart]
}

func NewSidecarStorageBroughtPartList() *SidecarStorageBroughtPartList {
	return &SidecarStorageBroughtPartList{exportedList: *newExportedList[*SidecarStorageBroughtPart]()}
}

// Two things had one name, and both are kept: "notes is notes (Pixel) there".
type SidecarStorageBroughtName struct {
	KindId string `json:"kind_id"`
	Name   string `json:"name"`
	AsName string `json:"as_name"`
}

type SidecarStorageBroughtNameList struct {
	exportedList[*SidecarStorageBroughtName]
}

func NewSidecarStorageBroughtNameList() *SidecarStorageBroughtNameList {
	return &SidecarStorageBroughtNameList{exportedList: *newExportedList[*SidecarStorageBroughtName]()}
}

// Something that didn't come along. It is whole where it was.
type SidecarStorageStayedRow struct {
	// what BringStayed names, on the page of the join
	Key    string `json:"key"`
	KindId string `json:"kind_id"`
	// "" for what has no name: its kind says what it is, as KindId of a SidecarStorageBroughtPart does
	Name string `json:"name"`
	// a SidecarStorageStays* value
	ReasonId string `json:"reason_id"`
	// "Bring it too": BringStayed(Key)
	CanBring bool `json:"can_bring"`
}

type SidecarStorageStayedRowList struct {
	exportedList[*SidecarStorageStayedRow]
}

func NewSidecarStorageStayedRowList() *SidecarStorageStayedRowList {
	return &SidecarStorageStayedRowList{exportedList: *newExportedList[*SidecarStorageStayedRow]()}
}

// Something that people could read there who can't here. It waits for the person's answer.
type SidecarStorageReaderRow struct {
	Key string `json:"key"`
	// a SidecarStorageBrought* value, which says what it is where Name is ""
	KindId string `json:"kind_id"`
	Name   string `json:"name"`
	// "Ann, Ben and 3 more could read it": the names shown, and how many more there are
	PeopleNames *StringList `json:"people_names"`
	MoreCount   int64       `json:"more_count"`
}

type SidecarStorageReaderRowList struct {
	exportedList[*SidecarStorageReaderRow]
}

func NewSidecarStorageReaderRowList() *SidecarStorageReaderRowList {
	return &SidecarStorageReaderRowList{exportedList: *newExportedList[*SidecarStorageReaderRow]()}
}

// How many people a reader's row names.
const sidecarStorageReaderNameCount = 3

func sidecarStorageBroughtPartsOf(parts []*sidecar.StorageBroughtPart) *SidecarStorageBroughtPartList {
	rows := []*SidecarStorageBroughtPart{}
	for _, part := range parts {
		if part != nil && slices.Contains(sidecarStorageBroughtOrder, part.Kind) && (0 < part.Count || 0 < part.ByteCount) {
			rows = append(rows, &SidecarStorageBroughtPart{KindId: part.Kind, Count: part.Count, ByteCount: part.ByteCount})
		}
	}
	slices.SortStableFunc(rows, func(a *SidecarStorageBroughtPart, b *SidecarStorageBroughtPart) int {
		return slices.Index(sidecarStorageBroughtOrder, a.KindId) - slices.Index(sidecarStorageBroughtOrder, b.KindId)
	})
	list := NewSidecarStorageBroughtPartList()
	list.addAll(rows...)
	return list
}

func sidecarStorageBroughtNamesOf(names []*sidecar.StorageBroughtName) *SidecarStorageBroughtNameList {
	list := NewSidecarStorageBroughtNameList()
	for _, name := range names {
		if name != nil && name.As != "" && name.As != name.Name {
			list.Add(&SidecarStorageBroughtName{KindId: name.Kind, Name: sidecarShownName(name.Name), AsName: sidecarShownName(name.As)})
		}
	}
	return list
}

// The rows of what stayed. canBring: each repository among them can be brought after all.
func sidecarStorageStayedOf(stays []*sidecar.StorageStayed, canBring bool) *SidecarStorageStayedRowList {
	list := NewSidecarStorageStayedRowList()
	for _, stayed := range stays {
		if stayed != nil {
			row := &SidecarStorageStayedRow{KindId: stayed.Kind, Name: sidecarShownName(stayed.Name), ReasonId: stayed.Reason}
			if stayed.RepoId != nil {
				row.Key, row.CanBring = stayed.RepoId.String(), canBring
			}
			list.Add(row)
		}
	}
	return list
}

// A row's key: the repository and the people it was shown with, so that a yes to a row with other people finds none.
func sidecarStorageReaderKey(reader *sidecar.StorageBroughtReader) string {
	return reader.RepoId.String() + " " + reader.Mark
}

func sidecarStorageReadersOf(readers []*sidecar.StorageBroughtReader) *SidecarStorageReaderRowList {
	list := NewSidecarStorageReaderRowList()
	for _, reader := range readers {
		if reader == nil {
			continue
		}
		row := &SidecarStorageReaderRow{Key: sidecarStorageReaderKey(reader), KindId: reader.Kind, Name: sidecarShownName(reader.Name), PeopleNames: NewStringList()}
		for _, person := range reader.People {
			if row.PeopleNames.Len() < sidecarStorageReaderNameCount {
				row.PeopleNames.Add(sidecarShownName(person))
			}
		}
		row.MoreCount = max(0, reader.PeopleCount-int64(row.PeopleNames.Len()))
		list.Add(row)
	}
	return list
}
