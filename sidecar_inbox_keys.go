//go:build !ios_extension

package sdk

// sidecar_inbox_keys.go -- what a removal may take along for good: the keys of a shared inbox or of the Team's record, and
// what the leaving devices moved into a project (DESIGN-COMPUTE §5.6, §10.6, §14.7; the core's config_inbox_keys.go). The
// review of a device (SidecarRevokeRow), that of a person (SidecarTeamRemoval) and the page of this device's own sign-out
// (SidecarSignOutSnapshot.LostInboxes) name each before anything is signed.

import (
	"slices"
)

// What would lose its keys (SidecarInboxKeysLoss.KindId, SidecarRevokeRow.InboxId).
const (
	SidecarInboxKindGroup = "group"
	SidecarInboxKindAdmin = "admin"
	// the Team's record, which is no inbox
	SidecarInboxKindRecord = "record"
	// a project, of what the leaving devices moved into it
	SidecarInboxKindMoved = "moved"
)

// Where its keys stand without the leaving devices (SidecarInboxKeysLoss.KeysId, SidecarRevokeRow.KeysId).
const (
	// this device goes on reading it, and has no keys yet: they may still come from a device that is online
	SidecarInboxKeysWaiting = "waiting"
	// nobody who stays reads it, or can sign for what was moved
	SidecarInboxKeysNobody = "nobody"
	// others go on reading it, and this device can't tell whether they have its keys
	SidecarInboxKeysOthers = "others"
	// a project's alone: this device doesn't read it, so it can't tell whether anything was moved in
	SidecarInboxKeysUnread = "unread"
	// a sign-out's alone: others go on reading it, and none of them is known to have its keys
	SidecarInboxKeysUnhanded = "unhanded"
)

// One of them, in a review of a person's removal and in one of a sign-out.
type SidecarInboxKeysLoss struct {
	// a SidecarInboxKind* value
	KindId string `json:"kind_id"`
	// the inbox's or the project's id, for support
	RepoId string `json:"repo_id"`
	// a project's name, "" where this device doesn't know it, and for an inbox
	Name string `json:"name"`
	// a SidecarInboxKeys* value
	KeysId string `json:"keys_id"`
	// the removal waits for a yes of its own to it. A sign-out's yes stands for each that its page shows
	Holds bool `json:"holds"`
	// the core's own sentence in English, for support
	Notice string `json:"notice"`
}

type SidecarInboxKeysLossList struct {
	exportedList[*SidecarInboxKeysLoss]
}

func NewSidecarInboxKeysLossList() *SidecarInboxKeysLossList {
	return &SidecarInboxKeysLossList{
		exportedList: *newExportedList[*SidecarInboxKeysLoss](),
	}
}

// What a plan would lose, as the core named it. Immutable.
type sidecarInboxKeysLosses []SidecarInboxKeysLoss

// A list of its own: the app could write to it.
func (self sidecarInboxKeysLosses) list() *SidecarInboxKeysLossList {
	list := NewSidecarInboxKeysLossList()
	for _, loss := range self {
		list.Add(&loss)
	}
	return list
}

// Whether the act waits for a yes to one of them.
func (self sidecarInboxKeysLosses) holds() bool {
	return slices.ContainsFunc(self, func(loss SidecarInboxKeysLoss) bool { return loss.Holds })
}

// Whether shown has each of them: keys that arrived meanwhile make the plan that the person read no other.
func (self sidecarInboxKeysLosses) within(shown sidecarInboxKeysLosses) bool {
	return !slices.ContainsFunc(self, func(loss SidecarInboxKeysLoss) bool { return !slices.Contains(shown, loss) })
}
