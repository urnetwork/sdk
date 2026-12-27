//go:build !ios_extension && !sidecar_page

package sdk

// The network's account points as every app draws them: the Earnings
// headline, the net points, and their breakdown by event (owner 2026-12-08,
// through the coordinator: account points join the earnings work in the sdk).
//
// Each app called GET /account/points itself and bucketed the events itself,
// and the load states had drifted apart: Windows wiped the figures to "-" when
// a reload failed, Linux hid the points card during every reload and after a
// failure, and Android and Apple kept the last figures.
//
// The sums and the load rule are plain functions (AccountPointsSumsOf,
// AccountPointsPaymentSumsOf, AccountPointsLoadAfterRead), for an app that
// reads the points itself. The controller reads them (Refresh: the load, the
// reload and the retry), keeps the last answer's sums, and keeps a load state
// in which a failed reload keeps the figures shown: only a failure with
// nothing shown is a failure (AccountPointsLoad*). Points more than the sdk
// keeps in one list (api_list_page.go) are the one failure that drops the
// figures shown, since every read refuses the same while the points are that
// many (AccountPointsLoadTooLong). It is the field group a future
// EarningsViewController owns. Methods are safe for concurrent use; snapshot
// listeners hear the changes in order, coalesced, from one goroutine.

import (
	"context"
	"sync"

	"github.com/urnetwork/connect"
)

// The events the server records points for (AccountPoint.Event).
const (
	// points for providing
	AccountPointEventPayout = "payout"
	// points for the networks that signed up with this network's referral code
	AccountPointEventPayoutLinkedAccount = "payout_linked_account"
	// the multiplier's points, the Seeker holder's 2x
	AccountPointEventPayoutMultiplier = "payout_multiplier"
	// points for reliability
	AccountPointEventPayoutReliability = "payout_reliability"
)

// The load states of the points (AccountPointsSnapshot.LoadState). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// no read has answered yet: nothing to show
	AccountPointsLoadLoading = "loading"
	// a read answered, none or more points; a later failed read keeps them
	AccountPointsLoadLoaded = "loaded"
	// the reads failed with nothing shown: the failure, with Try again
	AccountPointsLoadFailed = "failed"
	// the points are more than the sdk keeps in one list, so the read
	// refused them whole (ApiErrorKindListTooLong): no figures, the last
	// answer's dropped too, since they no longer count every point and every
	// read refuses the same while the points are that many. The screen says
	// the points history is too long to sum here; Refresh reads again.
	AccountPointsLoadTooLong = "too_long"
)

// The points, in points, by event. Net counts every point, an event this sdk
// does not know included.
type AccountPointsSums struct {
	Net           float64 `json:"net"`
	Payout        float64 `json:"payout"`
	LinkedAccount float64 `json:"linked_account"`
	Multiplier    float64 `json:"multiplier"`
	Reliability   float64 `json:"reliability"`
}

// Adds a point to its event's sum and the net: each point's whole points, as
// every app added them (NanoPointsToPoints rounds each point).
func (self *AccountPointsSums) add(point *AccountPoint) {
	value := NanoPointsToPoints(point.PointValue)
	self.Net += value
	switch point.Event {
	case AccountPointEventPayout:
		self.Payout += value
	case AccountPointEventPayoutLinkedAccount:
		self.LinkedAccount += value
	case AccountPointEventPayoutMultiplier:
		self.Multiplier += value
	case AccountPointEventPayoutReliability:
		self.Reliability += value
	}
}

// AccountPointsSumsOf is the points of a GET /account/points answer, summed by
// event; none (nil) sums to zero.
func AccountPointsSumsOf(points *AccountPointsList) *AccountPointsSums {
	sums := &AccountPointsSums{}
	if points == nil {
		return sums
	}
	for _, point := range points.values {
		if point != nil {
			sums.add(point)
		}
	}
	return sums
}

// AccountPointsPaymentSumsOf is the points one payment paid out, summed by
// event: those of `points` whose AccountPaymentId is `accountPaymentId`. A
// payment with no id has none.
func AccountPointsPaymentSumsOf(points *AccountPointsList, accountPaymentId *Id) *AccountPointsSums {
	sums := &AccountPointsSums{}
	if points == nil || accountPaymentId == nil {
		return sums
	}
	for _, point := range points.values {
		if point != nil && point.AccountPaymentId != nil && point.AccountPaymentId.Cmp(accountPaymentId) == 0 {
			sums.add(point)
		}
	}
	return sums
}

// AccountPointsLoadAfterRead is the load state once a read of the points ends:
// loaded when it answered; when it failed, still loaded if a read had answered
// before (`before`, an AccountPointsLoad*), so the figures shown stay, and
// failed if none had.
func AccountPointsLoadAfterRead(before string, answered bool) string {
	if answered || before == AccountPointsLoadLoaded {
		return AccountPointsLoadLoaded
	}
	return AccountPointsLoadFailed
}

// The points as the screens draw them.
type AccountPointsSnapshot struct {
	// AccountPointsLoad*: the figures below are the last answer's while loaded
	LoadState string `json:"load_state"`
	// a read is out: the first load, a reload or a retry
	Refreshing bool `json:"refreshing"`

	Net           float64 `json:"net"`
	Payout        float64 `json:"payout"`
	LinkedAccount float64 `json:"linked_account"`
	Multiplier    float64 `json:"multiplier"`
	Reliability   float64 `json:"reliability"`
}

// Hears each change of the points snapshot, coalesced: the latest snapshot,
// on an sdk goroutine. A listener added later hears only later changes; read
// GetSnapshot after adding it.
type AccountPointsSnapshotListener interface {
	AccountPointsSnapshotChanged(snapshot *AccountPointsSnapshot)
}

type AccountPointsViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	api    *Api

	stateLock sync.Mutex
	// AccountPointsLoad*
	load string
	// a read is out; Refresh starts no other
	refreshing bool
	// the last answer's points and their sums
	points *AccountPointsList
	sums   AccountPointsSums

	// replaces the api call when set (tests answer without a network)
	accountPointsRequest func(callback GetAccountPointsCallback)

	// the snapshot, set with each change inside stateLock; run emits it
	snapshot          *connect.MonitorValue[AccountPointsSnapshot]
	snapshotListeners *connect.CallbackList[AccountPointsSnapshotListener]
}

// OpenAccountPointsViewController opens the account points controller on this
// api. An app opens one per sign-in and closes it at sign out; it reads
// nothing until Refresh.
func (self *Api) OpenAccountPointsViewController() *AccountPointsViewController {
	return newAccountPointsViewController(self.ctx, self)
}

func newAccountPointsViewController(ctx context.Context, api *Api) *AccountPointsViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &AccountPointsViewController{
		ctx:               cancelCtx,
		cancel:            cancel,
		api:               api,
		load:              AccountPointsLoadLoading,
		snapshotListeners: connect.NewCallbackList[AccountPointsSnapshotListener](),
	}
	initial := vc.snapshotWithLock()
	vc.snapshot = connect.NewMonitorValue(initial)
	go connect.HandleError(func() {
		vc.run(initial)
	})
	return vc
}

// Emits each change after `emitted` to the snapshot listeners, in order and
// coalesced, until closed.
func (self *AccountPointsViewController) run(emitted AccountPointsSnapshot) {
	for {
		snapshot, update := self.snapshot.Get()
		if snapshot != emitted {
			emitted = snapshot
			for _, listener := range self.snapshotListeners.Get() {
				listenerSnapshot := snapshot
				connect.HandleError(func() {
					listener.AccountPointsSnapshotChanged(&listenerSnapshot)
				})
			}
		}
		select {
		case <-self.ctx.Done():
			return
		case <-update:
		}
	}
}

// The points as the screens draw them now.
func (self *AccountPointsViewController) GetSnapshot() *AccountPointsSnapshot {
	snapshot := self.snapshot.Value()
	return &snapshot
}

func (self *AccountPointsViewController) AddSnapshotListener(listener AccountPointsSnapshotListener) Sub {
	callbackId := self.snapshotListeners.Add(listener)
	return newSub(func() {
		self.snapshotListeners.Remove(callbackId)
	})
}

// The points one payment paid out, by event, from the last answer
// (AccountPointsPaymentSumsOf); none before a read answers, and none while the
// points are too long (AccountPointsLoadTooLong).
func (self *AccountPointsViewController) GetPaymentPoints(accountPaymentId *Id) *AccountPointsSums {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return AccountPointsPaymentSumsOf(self.points, accountPaymentId)
}

// Refresh reads the points: the first load, a reload and the retry after a
// failure. A read already out is the one; after Close nothing is read.
func (self *AccountPointsViewController) Refresh() {
	started := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.refreshing || self.ctx.Err() != nil {
			return false
		}
		self.refreshing = true
		// the retry after a failure loads again: Try again turns to loading
		if self.load == AccountPointsLoadFailed || self.load == AccountPointsLoadTooLong {
			self.load = AccountPointsLoadLoading
		}
		self.updateSnapshotWithLock()
		return true
	}()
	if !started {
		return
	}
	self.requestAccountPoints(connect.NewApiCallback[*AccountPointsResult](
		func(result *AccountPointsResult, err error) {
			self.readEnded(result, err)
		},
	))
}

func (self *AccountPointsViewController) requestAccountPoints(callback GetAccountPointsCallback) {
	if self.accountPointsRequest != nil {
		self.accountPointsRequest(callback)
		return
	}
	self.api.GetAccountPoints(callback)
}

// A read ended: an answer, none or more points, replaces the sums; a failure
// keeps them (AccountPointsLoadAfterRead), except points too many to keep in
// one list, which drop them (AccountPointsLoadTooLong).
func (self *AccountPointsViewController) readEnded(result *AccountPointsResult, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refreshing = false
	if self.ctx.Err() != nil {
		return
	}
	answered := err == nil && result != nil
	switch {
	case answered:
		self.points = result.AccountPoints
		self.sums = *AccountPointsSumsOf(result.AccountPoints)
		self.load = AccountPointsLoadAfterRead(self.load, true)
	case ApiErrorKindFor(err) == ApiErrorKindListTooLong:
		// the last answer's figures no longer count every point
		self.points = nil
		self.sums = AccountPointsSums{}
		self.load = AccountPointsLoadTooLong
	default:
		self.load = AccountPointsLoadAfterRead(self.load, false)
	}
	self.updateSnapshotWithLock()
}

func (self *AccountPointsViewController) snapshotWithLock() AccountPointsSnapshot {
	return AccountPointsSnapshot{
		LoadState:     self.load,
		Refreshing:    self.refreshing,
		Net:           self.sums.Net,
		Payout:        self.sums.Payout,
		LinkedAccount: self.sums.LinkedAccount,
		Multiplier:    self.sums.Multiplier,
		Reliability:   self.sums.Reliability,
	}
}

func (self *AccountPointsViewController) updateSnapshotWithLock() {
	self.snapshot.Set(self.snapshotWithLock())
}

// Close stops the controller: a read still out changes nothing, and the
// listeners hear nothing more.
func (self *AccountPointsViewController) Close() {
	self.cancel()
}
