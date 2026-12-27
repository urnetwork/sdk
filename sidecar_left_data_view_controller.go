//go:build !ios_extension && !js && !sidecar_http

package sdk

// sidecar_left_data_view_controller.go -- what earlier sign-ins left on this device (sidecar_left_data.go), as the page where
// nobody is signed in offers it: a button only where something is left, a question that names every network with each of them
// chosen, and an erase of the chosen ones by the person's yes alone. One that failed can be asked for again, and goes on with
// what is left. What the person was asked, or waits for, stays while the page is away.
//
// An app opens it beside its sign-in form (SidecarDesktopHost, SidecarAppHost or SidecarDaemon.OpenLeftDataViewController) and
// draws the snapshot. What it keeps itself of an erased network, by ErasedNetworkIds or ErasedAll, goes with it.

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// Where it stands (SidecarLeftDataSnapshot.StateId).
const (
	// nothing is left, or it isn't known, or somebody is signed in: the page shows nothing of it
	SidecarLeftDataNone = ""
	// the button
	SidecarLeftDataOffer = "offer"
	// a Mac: an ur that the app didn't start has it. The page names ur logout, and has no button
	SidecarLeftDataOffersUrLogout = "offers_ur_logout"
	// the question, whose red button is Erase
	SidecarLeftDataAsked   = "asked"
	SidecarLeftDataErasing = "erasing"
	// some of it may be gone. The same question again, with its choices
	SidecarLeftDataFailed = "failed"
	// the chosen ones are gone, until Dismiss
	SidecarLeftDataErased = "erased"
)

type SidecarLeftDataRow struct {
	// what Choose takes
	Id string `json:"id"`
	// both empty for data that can't be read
	NetworkId        string `json:"network_id"`
	NetworkName      string `json:"network_name"`
	Enrolled         bool   `json:"enrolled"`
	ByteCount        int64  `json:"byte_count"`
	LastUsedAtMillis int64  `json:"last_used_at_millis"`
	// it goes with the yes
	Chosen bool `json:"chosen"`
}

type SidecarLeftDataRowList struct {
	exportedList[*SidecarLeftDataRow]
}

func NewSidecarLeftDataRowList() *SidecarLeftDataRowList {
	return &SidecarLeftDataRowList{exportedList: *newExportedList[*SidecarLeftDataRow]()}
}

type SidecarLeftDataSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarLeftData* value
	StateId          string                  `json:"state_id"`
	Rows             *SidecarLeftDataRowList `json:"rows"`
	ByteCount        int64                   `json:"byte_count"`
	LastUsedAtMillis int64                   `json:"last_used_at_millis"`
	// the rows' choices can be changed, and at least one is chosen
	CanChoose bool `json:"can_choose"`
	CanErase  bool `json:"can_erase"`
	// erased: the networks of which nothing is left here, and whether that is all there was. One that the person left out
	// isn't in it, also where what another person had left of the same network went
	ErasedNetworkIds *StringList `json:"erased_network_ids"`
	ErasedAll        bool        `json:"erased_all"`
}

type SidecarLeftDataListener interface {
	LeftDataChanged()
}

// Safe for concurrent use.
type sidecarLeftDataSource interface {
	// calls changed each time that something of the host says that another look may find something else
	follow(changed func()) Sub
	// nothing where somebody is signed in
	leftData(ctx context.Context) (*SidecarLeftData, error)
	eraseLeftData(ctx context.Context, ids *StringList) error
}

// The snapshot's state. Immutable.
type sidecarLeftDataState struct {
	stateId          string
	rows             []SidecarLeftDataRow
	byteCount        int64
	lastUsedAtMillis int64
}

type SidecarLeftDataViewController struct {
	*sidecarView[sidecarLeftDataState]
	source sidecarLeftDataSource
	looks  sidecarViewAsks
	sends  sidecarViewSends
}

func newSidecarLeftDataViewController(ownerCtx context.Context, source sidecarLeftDataSource) *SidecarLeftDataViewController {
	self := &SidecarLeftDataViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarLeftDataState{}, sidecarViewHooks[sidecarLeftDataState]{
		start: func() {
			self.keep(self.source.follow(self.Refresh))
			self.look()
		},
		stop: func() { self.looks.drop() },
	})
	return self
}

func (self *SidecarLeftDataViewController) AddListener(listener SidecarLeftDataListener) Sub {
	return self.listen(listener.LeftDataChanged)
}

// Looks again. It does so by itself as it opens, and when somebody signs in or out or a deleted network is erased here.
func (self *SidecarLeftDataViewController) Refresh() {
	self.do(self.look)
}

func (self *SidecarLeftDataViewController) look() {
	switch self.current().stateId {
	case SidecarLeftDataNone, SidecarLeftDataOffer, SidecarLeftDataOffersUrLogout:
	default:
		return
	}
	sidecarViewAsk(self.sidecarView, &self.looks, self.source.leftData, func(left *SidecarLeftData, err error) {
		self.change(func(state *sidecarLeftDataState) {
			*state = sidecarLeftDataState{}
			if err != nil || left == nil || !left.Some {
				return
			}
			state.byteCount, state.lastUsedAtMillis = left.ByteCount, left.LastUsedAtMillis
			for _, network := range left.Networks.getAll() {
				state.rows = append(state.rows, SidecarLeftDataRow{
					Id: network.Id, NetworkId: network.NetworkId, NetworkName: sidecarShownText(network.NetworkName), Enrolled: network.Enrolled,
					ByteCount: network.ByteCount, LastUsedAtMillis: network.LastUsedAtMillis, Chosen: true,
				})
			}
			switch {
			case left.OtherUr:
				state.stateId = SidecarLeftDataOffersUrLogout
			case len(state.rows) != 0:
				// the erase takes the names of what it erases
				state.stateId = SidecarLeftDataOffer
			}
		})
	})
}

// The question, with every network chosen as it opens.
func (self *SidecarLeftDataViewController) Ask() {
	self.do(func() {
		if self.current().stateId != SidecarLeftDataOffer {
			return
		}
		self.looks.drop()
		self.change(func(state *sidecarLeftDataState) {
			state.stateId, state.rows = SidecarLeftDataAsked, slices.Clone(state.rows)
			for i := range state.rows {
				state.rows[i].Chosen = true
			}
		})
	})
}

func (self *sidecarLeftDataState) asks() bool {
	return self.stateId == SidecarLeftDataAsked || self.stateId == SidecarLeftDataFailed
}

func (self *sidecarLeftDataState) chosen() *StringList {
	ids := NewStringList()
	for _, row := range self.rows {
		if row.Chosen {
			ids.Add(row.Id)
		}
	}
	return ids
}

// A network that is left out stays on this device as it is.
func (self *SidecarLeftDataViewController) Choose(id string, chosen bool) {
	self.do(func() {
		if !self.current().asks() {
			return
		}
		self.change(func(state *sidecarLeftDataState) {
			state.rows = slices.Clone(state.rows)
			for i := range state.rows {
				if state.rows[i].Id == id {
					state.rows[i].Chosen = chosen
				}
			}
		})
	})
}

// The person's yes, for the chosen ones alone.
func (self *SidecarLeftDataViewController) Erase() {
	self.do(func() {
		state := self.current()
		ids := state.chosen()
		if !state.asks() || ids.Len() == 0 {
			return
		}
		self.change(func(state *sidecarLeftDataState) { state.stateId = SidecarLeftDataErasing })
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.eraseLeftData(ctx, ids)
		}, func(_ struct{}, err error) {
			switch {
			case err == nil:
				self.change(func(state *sidecarLeftDataState) { state.stateId = SidecarLeftDataErased })
			case errors.Is(err, errSidecarLeftDataInUse), errors.Is(err, errSidecarLeftDataOtherUr):
				// somebody signed in, and it is theirs
				self.change(func(state *sidecarLeftDataState) { *state = sidecarLeftDataState{} })
				self.look()
			default:
				self.change(func(state *sidecarLeftDataState) { state.stateId = SidecarLeftDataFailed })
			}
		})
	})
}

// The person left the question, its failure or its result. An erase that runs goes on. What is still here is offered again.
func (self *SidecarLeftDataViewController) Dismiss() {
	self.do(func() {
		state := self.current()
		if !state.asks() && state.stateId != SidecarLeftDataErased {
			return
		}
		looks := state.stateId != SidecarLeftDataAsked
		self.change(func(state *sidecarLeftDataState) {
			if state.stateId == SidecarLeftDataErased {
				*state = sidecarLeftDataState{}
				return
			}
			state.stateId = SidecarLeftDataOffer
		})
		if looks {
			self.look()
		}
	})
}

func (self *SidecarLeftDataViewController) GetSnapshot() *SidecarLeftDataSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarLeftDataSnapshot{
		Version: version, StateId: state.stateId, Rows: NewSidecarLeftDataRowList(), ByteCount: state.byteCount, LastUsedAtMillis: state.lastUsedAtMillis,
		CanChoose: state.asks(), CanErase: state.asks() && state.chosen().Len() != 0, ErasedNetworkIds: NewStringList(),
	}
	for i := range state.rows {
		row := state.rows[i]
		snapshot.Rows.Add(&row)
	}
	if state.stateId == SidecarLeftDataErased {
		stays := map[string]bool{}
		for _, row := range state.rows {
			if !row.Chosen {
				stays[row.NetworkId] = true
			}
		}
		snapshot.ErasedAll = len(stays) == 0
		for _, row := range state.rows {
			if row.NetworkId != "" && !stays[row.NetworkId] && !slices.Contains(snapshot.ErasedNetworkIds.getAll(), row.NetworkId) {
				snapshot.ErasedNetworkIds.Add(row.NetworkId)
			}
		}
	}
	return snapshot
}

// --- a phone ---

type sidecarAppLeftSource struct {
	host         *SidecarAppHost
	networkSpace *NetworkSpace
}

// The page of what earlier sign-ins left on this phone, for the sign-in form of networkSpace. It ends with its Close.
func (self *SidecarAppHost) OpenLeftDataViewController(networkSpace *NetworkSpace) *SidecarLeftDataViewController {
	return newSidecarLeftDataViewController(self.ctx, &sidecarAppLeftSource{host: self, networkSpace: networkSpace})
}

func (self *sidecarAppLeftSource) follow(changed func()) Sub {
	last := self.host.GetSnapshot().StateId == SidecarAppHostNotSignedIn
	return self.host.AddListener(sidecarAppHostChanged(sidecarOnceEachChange(last, func() bool {
		return self.host.GetSnapshot().StateId == SidecarAppHostNotSignedIn
	}, changed)))
}

type sidecarAppHostChanged func()

func (self sidecarAppHostChanged) HostChanged() { self() }

// Calls changed where read answers something else than the last time, at first than last. Safe for concurrent use.
func sidecarOnceEachChange[T comparable](last T, read func() T, changed func()) func() {
	var lock sync.Mutex
	return func() {
		moved := func() bool {
			lock.Lock()
			defer lock.Unlock()
			now := read()
			moved := now != last
			last = now
			return moved
		}()
		if moved {
			changed()
		}
	}
}

func (self *sidecarAppLeftSource) leftData(ctx context.Context) (*SidecarLeftData, error) {
	return self.host.leftData(self.networkSpace)
}

func (self *sidecarAppLeftSource) eraseLeftData(ctx context.Context, ids *StringList) error {
	return self.host.eraseLeftData(ctx, self.networkSpace, ids)
}
