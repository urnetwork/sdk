//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_connection_replaces.go -- what a removed device could still sign in to
// (DESIGN-COMPUTE.md §25.7 and §23.6, A lost device), as Other devices and
// Connected services show it.
//
// Taking a device away ends nothing at Google, at Microsoft or at a calendar's
// provider: what the device held goes on working there. So each connection and
// each calendar it held is listed until the person replaced it, or said that they
// ended the old one themselves. Nothing here says that an old sign-in or password
// has ended, unless the provider said so.

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// What is to be replaced (SidecarConnectionReplace.KindId).
const (
	// an account at a service: Replace signs in again
	SidecarReplaceConnection = "connection"
	// a calendar's own app password or address: only the person ends it, at its
	// provider
	SidecarReplaceCalendar = "calendar"
)

// The events that change what is listed, by the core's own strings: a build with no
// core of its own does not name them.
var sidecarReplaceEventKinds = []string{
	string(sidecar.SidecarEventState),
	"connection_replace",
	"calendar_link_replace",
}

// The Sidecar's events, as a page hears those that change what is listed.
type sidecarReplacesHears func()

func (self sidecarReplacesHears) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && slices.Contains(sidecarReplaceEventKinds, event.Kind) {
		self()
	}
}

// One thing that removed devices could still sign in to. Immutable.
type SidecarConnectionReplace struct {
	// the connection's or the calendar's own
	Key string `json:"key"`
	// a SidecarReplace* value
	KindId string `json:"kind_id"`
	// the person's name for it
	Label string `json:"label"`
	// a connection's: ServiceName is "" where the network's policy lists the
	// service no more
	ServiceId   string `json:"service_id"`
	ServiceName string `json:"service_name"`
	AccountName string `json:"account_name"`
	// a calendar's: SidecarCalendarFormCaldav or SidecarCalendarFormIcs, whose
	// server, and where its app password is ended, a SidecarCalendarReach* value
	FormId  string `json:"form_id"`
	Host    string `json:"host"`
	ReachId string `json:"reach_id"`
	// the removed devices, by name; empty where none of them had one
	DeviceNames *StringList `json:"device_names"`
	// one of them was removed as lost or stolen
	LostOrStolen bool `json:"lost_or_stolen"`
	// one of them held it for certain. Without it, it may have
	Held bool `json:"held"`
	// a connection the person signed in to again since, which may have left the old
	// sign-in working
	Renewed bool `json:"renewed"`
	// a calendar that was removed since: its password may still work
	Gone bool `json:"gone"`
	// Replace can sign in again from this device. Without it, another device of the
	// person that is signed in to it can
	CanReplace bool `json:"can_replace"`
	// the service ends no single sign-in: the person removes URnetwork in their
	// account there first, at PageUrl, "" where that is not known, and then signs in
	// again. Without it, Replace ends the old sign-ins itself
	KeepsOld bool   `json:"keeps_old"`
	PageUrl  string `json:"page_url"`
}

type SidecarConnectionReplaceList struct {
	exportedList[*SidecarConnectionReplace]
}

func NewSidecarConnectionReplaceList() *SidecarConnectionReplaceList {
	return &SidecarConnectionReplaceList{
		exportedList: *newExportedList[*SidecarConnectionReplace](),
	}
}

// The list for a snapshot.
func sidecarConnectionReplaceListOf(replaces []*SidecarConnectionReplace) *SidecarConnectionReplaceList {
	list := NewSidecarConnectionReplaceList()
	list.addAll(replaces...)
	return list
}
