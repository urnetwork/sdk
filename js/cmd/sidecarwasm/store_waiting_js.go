//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// The stores that ur.io's page finds on other devices while it waits to be let in (sidecar DESIGN §18.8's Islands,
// D-SOCK-18): a member's browser, or a quick burner, of a Community network that joined none yet. The person compares a
// store's number with the one its device shows, and only then does the browser follow it. A member's browser that can keep
// no island of its own says so, since only such a store can let it in. A quick burner holds none either way.
//
// The browser's own island is the storage service's (leg_page_store_js.go, leg_page_disk_js.go), and evs/store, by which
// it finds and reaches another device's, is among the network's sockets (sockets_js.go).

package main

import (
	"time"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

type pageStoreSettings struct {
	// How long a browser that waits for a store another device holds rests between two looks for it, while the page asks.
	ListInterval time.Duration
}

func defaultPageStoreSettings() *pageStoreSettings {
	return &pageStoreSettings{ListInterval: 10 * time.Second}
}

func init() {
	pageWaitingStores = (*pageNetwork).waitingStores
	pageKeepsNoIsland = (*pageNetwork).keepsNoIsland
	pageReadsLog = (*pageNetwork).readsLog
	pageJoinStore = func(network *pageNetwork, number string, decision string) (*sidecarworker.StoreJoinView, error) {
		return joinPageStore(network.local, number, decision, sidecarworker.StoreJoinOpensMailbox)
	}
}

// Whether this browser is enrolled on a Community network and has joined no store of it: a quick burner, which holds no
// island, and a member's browser before its own island admits it, which finds a store either way.
func (self *pageNetwork) awaitsStore() bool {
	status := self.local.Status()
	return (self.memberDevice || self.ephemeral) && self.local.Identity() != nil &&
		status.State != sidecar.SidecarStateRevoked && status.State != sidecar.SidecarStateLocked &&
		pageMayJoinStore(self.local.StorageMode(), self.local.StoreJoinStatus())
}

// Whether a browser may still join a store it finds. A Community device reads island until it joined one, also where it
// holds no island of its own (§11.13.1).
func pageMayJoinStore(mode sidecar.StorageMode, status *sidecar.StorageJoinStatus) bool {
	return mode != sidecar.StorageModeHosted && status.Joined == nil
}

// The stores a waiting browser found, looking again where it found none: a store its device just made is in no earlier
// list, and the page asks while the person has it open, as an app that comes back to the front does.
func (self *pageNetwork) waitingStores() []*sidecarworker.AdmissionStore {
	if !self.awaitsStore() {
		return nil
	}
	status := self.local.StoreJoinStatus()
	stores := pageJoinViewOf(status).Numbers
	if len(stores) == 0 && defaultPageStoreSettings().ListInterval <= time.Since(status.ListedAt) {
		self.local.RefreshStoreJoin()
	}
	return stores
}

// Whether this member's browser still awaits a store and can keep no island of its own (§18.8's Islands): its network's
// log then has no place here, so only a store another device holds can admit it.
func (self *pageNetwork) keepsNoIsland() bool {
	return self.awaitsStore() && self.lacksIsland()
}

// Whether this browser was let in and is only starting: it holds the network's key, which only a device that was let in is
// given, and has read nothing of its network's log since it opened; or the log it read names it, and what it opens by it
// is on its way. The key is looked for first, so a log that is read in between is judged by what it says.
func (self *pageNetwork) readsLog() bool {
	if self.ephemeral || self.local.Identity() == nil {
		return false
	}
	unread := self.local.StandingUnread()
	switch self.local.Waiting().State {
	case sidecar.SidecarWaitUnknown:
		return !unread
	case sidecar.SidecarWaitAdmitted:
		return self.local.Admitted()
	}
	return false
}

// Whether the browser can hold no store for this member. A quick burner, which holds no island, never asks.
func (self *pageNetwork) lacksIsland() bool {
	return self.memberDevice && !self.ephemeral && browserHoldsNoStore()
}
