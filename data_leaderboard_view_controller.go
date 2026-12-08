//go:build !ios_extension

package sdk

// The leaderboard's Data tab: the networks that provided the most data (GET
// /stats/leaderboard), and the state of that read (owner 2026-12-08: "Fix now,
// through the SDK"). Android and Apple read the list themselves and drew a
// failed read as an empty list, with no failure and no Try again. The
// controller owns the read and its load state: loading until the first answer,
// failed when a read fails with nothing shown, and a failed refresh keeps the
// rows shown.
//
// The network's own ranking and its visibility switch stay with the tab
// (GetNetworkLeaderboardRanking, SetNetworkLeaderboardPublic); after a switch
// the tab calls Refresh.
//
// Every method is safe for concurrent use. Listeners are called with the state
// lock released, on the goroutine of the change; read the state back through
// the getters.

import (
	"context"
	"errors"
	"sync"

	"github.com/urnetwork/connect"
)

// The load states of the Data tab's list (DataLeaderboardViewController.GetLoad).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// no read has answered yet, or Refresh after a failure is out
	DataLeaderboardLoadLoading = "loading"
	// a read answered; a later failed refresh keeps the rows shown
	DataLeaderboardLoadLoaded = "loaded"
	// the read failed with nothing shown: the failure, with Try again (Refresh)
	DataLeaderboardLoadFailed = "failed"
)

// Fires on every change of the Data tab: a read started or answered.
type DataLeaderboardListener interface {
	DataLeaderboardChanged()
}

type DataLeaderboardViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	device Device
	// api-only (NewDataLeaderboardViewControllerWithApi): no device, the same
	// controller over the network space api. Exactly one of device / api.
	api *Api
	// replaces the api call when set (tests drive the answers without a network)
	leaderboardRequest func(callback GetLeaderboardCallback)

	stateLock sync.Mutex
	// DataLeaderboardLoad*
	load    string
	earners []*LeaderboardEarner
	// a read is out
	refreshing bool

	listeners *connect.CallbackList[DataLeaderboardListener]
}

func newDataLeaderboardViewController(ctx context.Context, device Device) *DataLeaderboardViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	return &DataLeaderboardViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		device:    device,
		load:      DataLeaderboardLoadLoading,
		listeners: connect.NewCallbackList[DataLeaderboardListener](),
	}
}

// Opens the Data tab over an api with no device; the caller owns Close.
func NewDataLeaderboardViewControllerWithApi(ctx context.Context, api *Api) *DataLeaderboardViewController {
	vc := newDataLeaderboardViewController(ctx, nil)
	vc.api = api
	return vc
}

func (self *DataLeaderboardViewController) getApi() *Api {
	if self.api != nil {
		return self.api
	}
	return self.device.GetApi()
}

// Reads the list, unless it is loaded or a read is out.
func (self *DataLeaderboardViewController) Start() {
	read := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.load != DataLeaderboardLoadLoaded
	}()
	if read {
		self.Refresh()
	}
}

func (self *DataLeaderboardViewController) Stop() {}

func (self *DataLeaderboardViewController) Close() {
	deviceLog(self.device).Info("[dlvc]close")

	self.cancel()
}

func (self *DataLeaderboardViewController) AddDataLeaderboardListener(listener DataLeaderboardListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *DataLeaderboardViewController) changed() {
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.DataLeaderboardChanged()
		})
	}
}

// Reads the list again: pull to refresh, after the visibility switch, and Try
// again after a failure, which shows loading while the read is out. The rows
// shown stay until the answer lands. A read already out answers it.
func (self *DataLeaderboardViewController) Refresh() {
	start := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil || self.refreshing {
			return false
		}
		self.refreshing = true
		if self.load == DataLeaderboardLoadFailed {
			self.load = DataLeaderboardLoadLoading
		}
		return true
	}()
	if !start {
		return
	}
	self.changed()

	callback := GetLeaderboardCallback(connect.NewApiCallback[*LeaderboardResult](
		func(result *LeaderboardResult, err error) {
			if err == nil && result == nil {
				err = errors.New("no answer")
			}
			if err == nil && result.Error != nil {
				err = errors.New(result.Error.Message)
			}
			if err != nil {
				deviceLog(self.device).Infof("[dlvc]error fetching the data leaderboard: %s", err)
			}
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.refreshing = false
				if err != nil {
					// a failed refresh keeps the rows shown
					if self.load != DataLeaderboardLoadLoaded {
						self.load = DataLeaderboardLoadFailed
					}
					return
				}
				// no earners is an empty leaderboard, not a failure
				earners := []*LeaderboardEarner{}
				if result.Earners != nil {
					for _, earner := range result.Earners.getAll() {
						if earner != nil {
							earners = append(earners, earner)
						}
					}
				}
				self.earners = earners
				self.load = DataLeaderboardLoadLoaded
			}()
			self.changed()
		},
	))
	if self.leaderboardRequest != nil {
		self.leaderboardRequest(callback)
		return
	}
	self.getApi().GetLeaderboard(&GetLeaderboardArgs{}, callback)
}

// DataLeaderboardLoad*: what the list shows.
func (self *DataLeaderboardViewController) GetLoad() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.load
}

// The networks that provided the most data, in the server's order; empty
// until a read lands.
func (self *DataLeaderboardViewController) GetEarners() *LeaderboardEarnersList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	list := &LeaderboardEarnersList{
		exportedList: *newExportedList[*LeaderboardEarner](),
	}
	list.addAll(self.earners...)
	return list
}

// A read is out (pull to refresh shows its spinner).
func (self *DataLeaderboardViewController) IsRefreshing() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.refreshing
}
