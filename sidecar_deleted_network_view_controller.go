//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_deleted_network_view_controller.go -- "Your account was deleted" and
// "Your team was deleted" (owner decisions 1172, 1181): what a device says that
// was signed out because its network is gone, and the one thing it offers there,
// "Erase from this device". Nothing is erased before the person says so on this
// page, and no copy is offered: none could be opened afterwards. The page says how
// many sessions here have work that is saved nowhere else, or that this couldn't be
// told, before the button can be pressed.
//
// The device where the deletion was confirmed erases by itself. The page stays
// away there, and shows only if something of it is left.
//
// Opened from the app's host on a phone (SidecarAppHost), where the Sidecar has
// closed with the sign-in, and from the Sidecar on a computer and on ur.io.

import (
	"context"
	"slices"
	"time"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// nothing to say: the page doesn't show
	SidecarDeletedNetworkNone = ""
	// what is gone, and the button that erases this device's copy
	SidecarDeletedNetworkOffer = "offer"
	// it is being erased
	SidecarDeletedNetworkErasing = "erasing"
	// something is left, and nothing opens it any more: Erase tries again
	SidecarDeletedNetworkFailed = "failed"
	// the same, where only the next start of ur daemon goes on with it: no button
	SidecarDeletedNetworkWaits = "waits"
	// this device keeps nothing of it, until Dismiss
	SidecarDeletedNetworkErased = "erased"
)

// What was deleted (SidecarDeletedNetworkSnapshot.KindId).
const (
	SidecarDeletedNetworkAccount = "account"
	SidecarDeletedNetworkTeam    = "team"
	// this device can't tell which: the page names neither
	SidecarDeletedNetworkEither = "either"
)

// What is known of the sessions whose work an erase would take
// (SidecarDeletedNetworkSnapshot.UnsavedId).
const (
	// not asked: only an offer needs it
	SidecarDeletedNetworkUnsavedNone = ""
	// being counted, and Erase waits for it
	SidecarDeletedNetworkUnsavedReading = "reading"
	SidecarDeletedNetworkUnsavedKnown   = "known"
	// it couldn't be told at all: the page says that the sessions here couldn't be
	// checked, never that nothing is unsaved
	SidecarDeletedNetworkUnsavedUnknown = "unknown"
)

// How long the sessions' folders are read for. Those it didn't get to count as
// unread.
const sidecarDeletedNetworkUnsavedTimeout = 15 * time.Second

// Where the erase of a deleted network stands, as its source says it.
type sidecarDeletedNetworkErase int

const (
	// nobody asked for it
	sidecarDeletedNetworkEraseNone sidecarDeletedNetworkErase = iota
	sidecarDeletedNetworkEraseRuns
	sidecarDeletedNetworkEraseFailed
	// it goes on by itself, later
	sidecarDeletedNetworkEraseWaits
)

// What the page shows for it, once the person was asked.
func (self sidecarDeletedNetworkErase) stateId() string {
	switch self {
	case sidecarDeletedNetworkEraseRuns:
		return SidecarDeletedNetworkErasing
	case sidecarDeletedNetworkEraseFailed:
		return SidecarDeletedNetworkFailed
	case sidecarDeletedNetworkEraseWaits:
		return SidecarDeletedNetworkWaits
	}
	return SidecarDeletedNetworkOffer
}

// One network of which this device still keeps something.
type sidecarDeletedNetwork struct {
	// names it on this device; never shown
	id string
	// the network's own id
	networkId string
	kindId    string
	name      string
	erase     sidecarDeletedNetworkErase
}

// The sessions whose work stands nowhere else, and those that couldn't be read. The
// changes made here that the storage doesn't have, and whether they couldn't be counted.
type sidecarUnsavedSessions struct {
	sessionCount  int
	unreadCount   int
	changeCount   int
	changesUnread bool
}

// Where the deleted networks come from. Safe for concurrent use.
type sidecarDeletedNetworkSource interface {
	// those of which something is left, always in one order
	networks() []sidecarDeletedNetwork
	// counts the sessions whose unsaved work would go with one, before its erase
	unsaved(ctx context.Context, id string) (*sidecarUnsavedSessions, error)
	// takes the person's yes for one. done is called once, on any goroutine, when
	// it is gone or something was left
	erase(id string, done func(err error))
	// calls changed when networks may answer something else
	listen(changed func()) (stop func())
}

type SidecarDeletedNetworkListener interface {
	DeletedNetworkChanged()
}

// What the page draws. Immutable.
type SidecarDeletedNetworkSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarDeletedNetwork* state and kind
	StateId string `json:"state_id"`
	KindId  string `json:"kind_id"`
	// names the network for Erase and Dismiss
	Key string `json:"key"`
	// the network's id, by which an app finds what it keeps of it itself, to erase that with it; never shown
	NetworkId string `json:"network_id"`
	// as its sign-in named it, "" where this device doesn't know
	NetworkName string `json:"network_name"`
	// a SidecarDeletedNetworkUnsaved* value, and where it is known the sessions
	// with work that stands nowhere else, and those that couldn't be read
	UnsavedId           string `json:"unsaved_id"`
	UnsavedSessionCount int    `json:"unsaved_session_count"`
	UnreadSessionCount  int    `json:"unread_session_count"`
	// the changes made on this device that the storage doesn't have, which go with it;
	// ChangesUnread: there may be more, since they couldn't be read, or not all
	UnsavedChangeCount int  `json:"unsaved_change_count"`
	ChangesUnread      bool `json:"changes_unread"`
	// the button works
	CanErase bool `json:"can_erase"`
}

// The snapshot's state. Immutable.
type sidecarDeletedNetworkState struct {
	network   sidecarDeletedNetwork
	stateId   string
	unsavedId string
	unsaved   sidecarUnsavedSessions
}

func (self *sidecarDeletedNetworkState) canErase() bool {
	return self.stateId == SidecarDeletedNetworkFailed ||
		self.stateId == SidecarDeletedNetworkOffer && self.unsavedId != SidecarDeletedNetworkUnsavedReading
}

type SidecarDeletedNetworkViewController struct {
	*sidecarView[sidecarDeletedNetworkState]
	source sidecarDeletedNetworkSource
	// the one the person asked to erase on this page, until Dismiss
	asked *sidecarDeletedNetwork
	// those the person put off, until the page opens again
	dismissed map[string]bool
	counts    sidecarViewAsks
}

func newSidecarDeletedNetworkViewController(ownerCtx context.Context, source sidecarDeletedNetworkSource) *SidecarDeletedNetworkViewController {
	self := &SidecarDeletedNetworkViewController{source: source, dismissed: map[string]bool{}}
	self.sidecarView = newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarDeletedNetworkState{}, sidecarViewHooks[sidecarDeletedNetworkState]{
		start: func() {
			self.keep(newSub(source.listen(func() { self.do(self.read) })))
			// what was counted before may have changed while the page was away
			self.change(func(state *sidecarDeletedNetworkState) { *state = sidecarDeletedNetworkState{} })
			self.read()
		},
	})
	return self
}

func (self *SidecarDeletedNetworkViewController) AddListener(listener SidecarDeletedNetworkListener) Sub {
	return self.listen(listener.DeletedNetworkChanged)
}

func (self *SidecarDeletedNetworkViewController) GetSnapshot() *SidecarDeletedNetworkSnapshot {
	state, version, _ := self.since(0)
	return &SidecarDeletedNetworkSnapshot{
		Version: version, StateId: state.stateId, KindId: state.network.kindId, Key: state.network.id, NetworkId: state.network.networkId, NetworkName: state.network.name,
		UnsavedId: state.unsavedId, UnsavedSessionCount: state.unsaved.sessionCount, UnreadSessionCount: state.unsaved.unreadCount,
		UnsavedChangeCount: state.unsaved.changeCount, ChangesUnread: state.unsaved.changesUnread || state.unsavedId == SidecarDeletedNetworkUnsavedUnknown,
		CanErase: state.canErase(),
	}
}

// Takes what the source says now. One network shows at a time, the one asked
// about first.
func (self *SidecarDeletedNetworkViewController) read() {
	networks := self.source.networks()
	state := sidecarDeletedNetworkState{}
	if asked := self.asked; asked != nil {
		state = sidecarDeletedNetworkState{network: *asked, stateId: SidecarDeletedNetworkErased}
		if i := slices.IndexFunc(networks, func(network sidecarDeletedNetwork) bool { return network.id == asked.id }); 0 <= i {
			state.stateId = networks[i].erase.stateId()
		}
	} else {
		for _, network := range networks {
			if self.dismissed[network.id] || network.erase == sidecarDeletedNetworkEraseRuns {
				continue
			}
			state = sidecarDeletedNetworkState{network: network, stateId: network.erase.stateId()}
			break
		}
	}
	last := self.current()
	counts := false
	if state.stateId == SidecarDeletedNetworkOffer {
		state.unsavedId, state.unsaved = last.unsavedId, last.unsaved
		if last.stateId != SidecarDeletedNetworkOffer || last.network.id != state.network.id {
			state.unsavedId, state.unsaved = SidecarDeletedNetworkUnsavedReading, sidecarUnsavedSessions{}
			counts = true
		}
	} else {
		self.counts.drop()
	}
	self.change(func(now *sidecarDeletedNetworkState) { *now = state })
	if counts {
		self.count(state.network.id)
	}
}

// Counts what is unsaved of the network the page now offers to erase.
func (self *SidecarDeletedNetworkViewController) count(id string) {
	sidecarViewAsk(self.sidecarView, &self.counts, func(ctx context.Context) (*sidecarUnsavedSessions, error) {
		return self.source.unsaved(ctx, id)
	}, func(unsaved *sidecarUnsavedSessions, err error) {
		self.change(func(state *sidecarDeletedNetworkState) {
			if err != nil || unsaved == nil {
				state.unsavedId = SidecarDeletedNetworkUnsavedUnknown
				return
			}
			state.unsavedId, state.unsaved = SidecarDeletedNetworkUnsavedKnown, *unsaved
		})
	})
}

// The person's yes on this page: erases for good what this device keeps of the
// network that key names, and answers in the snapshot. Nothing for any other
// network than the one shown, or before its CanErase.
func (self *SidecarDeletedNetworkViewController) Erase(key string) {
	self.do(func() {
		state := self.current()
		if key == "" || state.network.id != key || !state.canErase() {
			return
		}
		network := state.network
		network.erase = sidecarDeletedNetworkEraseRuns
		self.asked = &network
		self.change(func(now *sidecarDeletedNetworkState) {
			*now = sidecarDeletedNetworkState{network: network, stateId: SidecarDeletedNetworkErasing}
		})
		self.source.erase(key, func(err error) { self.do(self.read) })
	})
}

// Closes the page for the network that key names: "Not now", or "Done" once it
// is erased. What is left of it stays, and the page offers it again when it
// next opens.
func (self *SidecarDeletedNetworkViewController) Dismiss(key string) {
	self.do(func() {
		if key == "" || self.current().network.id != key {
			return
		}
		self.asked = nil
		self.dismissed[key] = true
		self.read()
	})
}
