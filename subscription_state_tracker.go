//go:build !ios_extension && !sidecar_page

package sdk

// SubscriptionStateTracker keeps the subscription state (subscription_state.go)
// for an app: the payment failed notice and the other-plan notice from the
// balance the app already reads, and the free trial and the Pro-ending notice
// from GET /subscription/details, which it reads itself when due, so an app
// needs no details read of its own for them. The app feeds it every balance it
// reads (UpdateBalance), asks it to read the details again when a screen that
// shows the plan opens (Refresh), shows GetState, applies TrialReminderPlan to
// its local notification after each change (SubscriptionStateListener), and
// tells it when the user closes the other-plan notice (CloseOtherPlanNotice).
//
// The details are read while the balance shows a plan:
//   - when none have been read, and after Refresh;
//   - when the balance's plan, stores, failing payment or other plan change
//     since the last read (a purchase, a cancel, a refund, a conversion, a
//     renewal we turned off);
//   - DetailsRefreshInterval after the last read, so a renewal switch turned
//     off in a store reaches the app;
//   - after a trial they hold has ended, to learn whether it converted;
//   - never more than one at a time, and DetailsRetryInterval after a read
//     that failed. A failed read keeps the details read before.
//
// A balance with no plan drops the details at once, so a trial that ended
// unpaid or was refunded leaves the state, and its reminder is canceled, with
// no read. Safe for concurrent use; listeners are called outside the lock.

import (
	"fmt"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Fires when GetState or GetBuyProOffer changes. The app re-reads them, updates
// its screens and applies TrialReminderPlan.
type SubscriptionStateListener interface {
	SubscriptionStateChanged()
}

// The tracker's tunables.
type subscriptionStateTrackerSettings struct {
	// How long details stay current while the balance does not move: 6
	// hours, so a renewal switch turned off in a store, which moves nothing on
	// the balance, reaches the status line, the reminder and the Pro-ending
	// notice within hours.
	// Non-positive reads them only when something else is due.
	DetailsRefreshInterval time.Duration
	// How long after a failed read the details are read again: 5 minutes.
	DetailsRetryInterval time.Duration
	Reminder             *trialReminderSettings
}

// A new instance on every call.
func defaultSubscriptionStateTrackerSettings() *subscriptionStateTrackerSettings {
	return &subscriptionStateTrackerSettings{
		DetailsRefreshInterval: 6 * time.Hour,
		DetailsRetryInterval:   5 * time.Minute,
		Reminder:               defaultTrialReminderSettings(),
	}
}

type SubscriptionStateTracker struct {
	settings           *subscriptionStateTrackerSettings
	cryptoPaySupported bool
	// reads GET /subscription/details; answers on any goroutine
	readDetails func(callback SubscriptionDetailsCallback)
	now         func() time.Time
	// keeps the Id of the other-plan notice the user closed, across restarts;
	// nil keeps it for this tracker's life only
	closedOtherPlan *LocalState

	stateLock sync.Mutex
	balance   *SubscriptionBalanceResult
	details   *SubscriptionDetailsResult
	// the balance key the details were read for (subscriptionStateBalanceKey)
	detailsBalanceKey string
	detailsReadTime   time.Time
	detailsFailTime   time.Time
	detailsReading    bool
	// counts reads and drops: an answer of an older one is dropped
	detailsGeneration uint64
	// Refresh asked for a read
	detailsStale bool
	state        *SubscriptionState
	closed       bool
	// the Id of the other-plan notice the user closed last, read from
	// closedOtherPlan when a notice that can be closed first comes
	closedOtherPlanId     string
	closedOtherPlanIdRead bool
	// the button for someone with Pro (GetBuyProOffer), to tell the app when it
	// changes
	proOffer *BuyProOffer
	// the credential signs in a Team's member; nil for a tracker without one
	signedInToTeam func() bool
	// CanBuyPro said no, to tell the app when it changes
	noPro bool
	// the user put off adding a sign-in after a payment, for this tracker's
	// life: the app asks again at its next start
	guestSignInPutOff bool

	listeners *connect.CallbackList[SubscriptionStateListener]
}

// NewSubscriptionStateTracker makes a tracker that reads the details through
// api. cryptoPaySupported: this app sells crypto (no App Store or Google Play
// build does), so the payment failed notice may offer it.
func NewSubscriptionStateTracker(api *Api, cryptoPaySupported bool) *SubscriptionStateTracker {
	tracker := newSubscriptionStateTracker(
		func(callback SubscriptionDetailsCallback) {
			api.SubscriptionDetails(callback)
		},
		cryptoPaySupported,
		time.Now,
		defaultSubscriptionStateTrackerSettings(),
	)
	tracker.closedOtherPlan = api.getClosedOtherPlanNoticeStore()
	tracker.signedInToTeam = func() bool {
		return credentialNamesTeam(api.GetByJwt())
	}
	return tracker
}

func newSubscriptionStateTracker(
	readDetails func(callback SubscriptionDetailsCallback),
	cryptoPaySupported bool,
	now func() time.Time,
	settings *subscriptionStateTrackerSettings,
) *SubscriptionStateTracker {
	return &SubscriptionStateTracker{
		settings:           settings,
		cryptoPaySupported: cryptoPaySupported,
		readDetails:        readDetails,
		now:                now,
		state:              &SubscriptionState{},
		listeners:          connect.NewCallbackList[SubscriptionStateListener](),
	}
}

// What identifies the balance's subscription for the details: its plan's
// store, every store billing it, its failing payment, and the plan beside a
// crypto payment, whose renewal the details then show off. Details read for
// another key are stale.
func subscriptionStateBalanceKey(balance *SubscriptionBalanceResult) string {
	if balance == nil {
		return ""
	}
	parts := []string{}
	if balance.CurrentSubscription != nil {
		parts = append(parts, "plan="+balance.CurrentSubscription.Store)
	}
	if balance.Subscriptions != nil {
		stores := []string{}
		for i := 0; i < balance.Subscriptions.Len(); i += 1 {
			if subscription := balance.Subscriptions.Get(i); subscription != nil {
				stores = append(stores, subscription.Store)
			}
		}
		slices.Sort(stores)
		parts = append(parts, "stores="+strings.Join(stores, ","))
	}
	if pastDue := balance.PaymentPastDue; pastDue != nil {
		parts = append(parts, "past_due="+pastDue.Store+"@"+pastDue.FailTime)
	}
	for _, otherPlan := range []*CryptoOtherPlan{balance.CryptoOtherPlan, balance.CardOtherPlan} {
		if otherPlan != nil {
			parts = append(parts, fmt.Sprintf("other_plan=%s@%s,%t", otherPlan.Store, otherPlan.CreditTime, otherPlan.RenewalOff))
		}
	}
	return strings.Join(parts, ";")
}

// Whether the details can say anything for the balance: only a plan has a
// trial or a Pro ending.
func subscriptionStateNeedsDetails(balance *SubscriptionBalanceResult) bool {
	return balance != nil && balance.CurrentSubscription != nil
}

// Whether the details hold a trial that has ended since they were read.
// stateLock must be held.
func (self *SubscriptionStateTracker) detailsTrialEndedLocked(now time.Time) bool {
	if self.details == nil || self.details.Subscriptions == nil {
		return false
	}
	for i := 0; i < self.details.Subscriptions.Len(); i += 1 {
		detail := self.details.Subscriptions.Get(i)
		if detail == nil || detail.Trial == nil {
			continue
		}
		end := time.UnixMilli(subscriptionStateMillis(detail.Trial.EndTime))
		if self.detailsReadTime.Before(end) && !now.Before(end) {
			return true
		}
	}
	return false
}

// Whether the details are due to be read (see the file comment). stateLock
// must be held.
func (self *SubscriptionStateTracker) detailsDueLocked(now time.Time) bool {
	if self.closed || !subscriptionStateNeedsDetails(self.balance) || self.detailsReading {
		return false
	}
	if !self.detailsFailTime.IsZero() && now.Before(self.detailsFailTime.Add(self.settings.DetailsRetryInterval)) {
		return false
	}
	switch {
	case self.details == nil, self.detailsStale:
		return true
	case self.detailsBalanceKey != subscriptionStateBalanceKey(self.balance):
		return true
	case 0 < self.settings.DetailsRefreshInterval && !now.Before(self.detailsReadTime.Add(self.settings.DetailsRefreshInterval)):
		return true
	}
	return self.detailsTrialEndedLocked(now)
}

// Recomputes the state and, when the details are due, starts a read. Returns
// whether the state changed, and the read to start outside the lock (nil for
// none). stateLock must be held.
func (self *SubscriptionStateTracker) updateLocked(now time.Time) (changed bool, read func()) {
	if !subscriptionStateNeedsDetails(self.balance) && (self.details != nil || self.detailsReading) {
		// no plan: the details say nothing any more, and an answer in flight
		// is dropped
		self.details = nil
		self.detailsBalanceKey = ""
		self.detailsStale = false
		self.detailsReading = false
		self.detailsGeneration += 1
	}
	appStore := subscriptionStateAppStore(self.cryptoPaySupported, runtime.GOOS)
	closedOtherPlanId := ""
	if self.balance != nil && (self.balance.CryptoOtherPlan != nil || self.balance.CardOtherPlan != nil) {
		closedOtherPlanId = self.closedOtherPlanIdLocked()
	}
	state := subscriptionStateFor(self.balance, self.details, self.cryptoPaySupported, appStore, closedOtherPlanId, now.UnixMilli())
	if state.OtherPlan != nil && !OtherPlanNoticeShows(state.OtherPlan, closedOtherPlanId) {
		state.OtherPlan = nil
	}
	if state.GuestSignIn != GuestSignInAfterPayment {
		// the next guest that has paid is asked anew
		self.guestSignInPutOff = false
	} else if self.guestSignInPutOff {
		state.GuestSignIn = ""
	}
	if !reflect.DeepEqual(state, self.state) {
		self.state = state
		changed = true
	}
	proOffer := BuyProOfferFor(ShownPlanPro, self.balance, self.details, self.cryptoPaySupported, now.UnixMilli())
	if !reflect.DeepEqual(proOffer, self.proOffer) {
		self.proOffer = proOffer
		changed = true
	}
	if noPro := !self.canBuyProLocked(); noPro != self.noPro {
		self.noPro = noPro
		changed = true
	}
	if self.detailsDueLocked(now) {
		self.detailsReading = true
		self.detailsGeneration += 1
		generation := self.detailsGeneration
		balanceKey := subscriptionStateBalanceKey(self.balance)
		read = func() {
			self.readDetails(connect.NewApiCallback[*SubscriptionDetailsResult](func(result *SubscriptionDetailsResult, err error) {
				self.detailsRead(generation, balanceKey, result, err)
			}))
		}
	}
	return
}

// Runs an update and, outside the lock, the read it starts and the listeners.
func (self *SubscriptionStateTracker) update(mutate func(now time.Time)) {
	var changed bool
	var read func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return
		}
		now := self.now()
		mutate(now)
		changed, read = self.updateLocked(now)
	}()
	if read != nil {
		read()
	}
	if changed {
		self.stateChanged()
	}
}

// The answer of the read of generation, for the balance key it was read for.
func (self *SubscriptionStateTracker) detailsRead(generation uint64, balanceKey string, result *SubscriptionDetailsResult, err error) {
	self.update(func(now time.Time) {
		if generation != self.detailsGeneration {
			// dropped, or a newer read is in flight
			return
		}
		self.detailsReading = false
		if err != nil || result == nil {
			self.detailsFailTime = now
			return
		}
		self.details = result
		self.detailsBalanceKey = balanceKey
		self.detailsReadTime = now
		self.detailsFailTime = time.Time{}
		self.detailsStale = false
	})
}

// UpdateBalance takes the latest balance the app read (every one, including
// the background poll's), and reads the details when they are due.
func (self *SubscriptionStateTracker) UpdateBalance(balance *SubscriptionBalanceResult) {
	self.update(func(now time.Time) {
		self.balance = balance
	})
}

// Refresh reads the details again: a screen that shows the plan opened. A
// failed read's wait still holds.
func (self *SubscriptionStateTracker) Refresh() {
	self.update(func(now time.Time) {
		self.detailsStale = true
	})
}

// GetState is the subscription state now. Never nil; replaced, never
// changed, when it changes.
func (self *SubscriptionStateTracker) GetState() *SubscriptionState {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.state
}

// The payment failed notice now, nil for none.
func (self *SubscriptionStateTracker) GetPaymentFailedNotice() *PaymentFailedNotice {
	return self.GetState().PaymentFailed
}

// The free trial's status now, nil for none.
func (self *SubscriptionStateTracker) GetTrialStatus() *TrialStatus {
	return self.GetState().Trial
}

// The Pro-ending notice now, nil for none: whether its banner and its
// notification are due is ProEndingBannerShows and ProEndingNotificationDue.
func (self *SubscriptionStateTracker) GetProEnding() *ProEndingStatus {
	return self.GetState().ProEnding
}

// The other-plan notice to show now, nil for none, and for one the user closed.
func (self *SubscriptionStateTracker) GetOtherPlanNotice() *OtherPlanNotice {
	return self.GetState().OtherPlan
}

// The button that sells Pro beside the plan now, nil for none (BuyProOfferFor).
// shownPlan is the plan the app shows (SubscriptionProTracker.GetShownPlan). The
// app asks again when it shows another plan and when the state changes.
func (self *SubscriptionStateTracker) GetBuyProOffer(shownPlan string) *BuyProOffer {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.canBuyProLocked() {
		return nil
	}
	return BuyProOfferFor(shownPlan, self.balance, self.details, self.cryptoPaySupported, self.now().UnixMilli())
}

// CanBuyPro is false for a Team, whose own plan takes the place of Pro. The app
// asks right before it opens any payment for Pro, above all an app store's
// sheet or its offer code: the store takes the money before the server hears of
// it. False needs no words of its own beside the Team's plan. The state's
// listener is called when it changes.
func (self *SubscriptionStateTracker) CanBuyPro() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.canBuyProLocked()
}

// The balance says it, and until the first one the credential does. A person
// whose balance can't be read is kept from paying only by a Team's credential.
// stateLock must be held.
func (self *SubscriptionStateTracker) canBuyProLocked() bool {
	if self.balance != nil {
		return !self.balance.Team
	}
	return self.signedInToTeam == nil || !self.signedInToTeam()
}

// The localizations key of the line under the button that buys a plan now, ""
// for none (BuyProPlanNoteFor). card: it is paid for by card.
func (self *SubscriptionStateTracker) GetPlanNote(yearly bool, card bool) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return BuyProPlanNoteFor(self.balance, yearly, card, self.cryptoPaySupported, self.now().UnixMilli())
}

// AsksBeforeSignOut is true while a sign-out would lose what the guest paid for:
// nothing signs back in to the network (paid_without_sign_in). The app asks
// before each sign-out the user asks for (GuestSignOut*), also after they put
// the request off. It doesn't ask when the account was deleted, or when another
// device ended the session.
func (self *SubscriptionStateTracker) AsksBeforeSignOut() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.balance != nil && self.balance.PaidWithoutSignIn
}

// When the guest is asked to add a sign-in now (GuestSignIn*), "" for not now.
func (self *SubscriptionStateTracker) GetGuestSignIn() string {
	return self.GetState().GuestSignIn
}

// The email or phone whose code completes the sign-in of user, the account of
// this tracker's balance, "" for none (GuestSignInCodeUserAuth).
func (self *SubscriptionStateTracker) GetGuestSignInCodeUserAuth(user *NetworkUser) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return GuestSignInCodeUserAuth(self.balance, user)
}

// PutOffGuestSignIn puts off the request to add a sign-in after a payment. It
// comes back at the app's next start.
func (self *SubscriptionStateTracker) PutOffGuestSignIn() {
	self.update(func(now time.Time) {
		if self.state.GuestSignIn == GuestSignInAfterPayment {
			self.guestSignInPutOff = true
		}
	})
}

// The Id of the other-plan notice the user closed last, "" for none. stateLock
// must be held.
func (self *SubscriptionStateTracker) closedOtherPlanIdLocked() string {
	if !self.closedOtherPlanIdRead {
		self.closedOtherPlanIdRead = true
		if self.closedOtherPlan != nil {
			self.closedOtherPlanId = self.closedOtherPlan.closedOtherPlanNoticeId()
		}
	}
	return self.closedOtherPlanId
}

// CloseOtherPlanNotice closes the other-plan notice: the user read that we
// turned the other plan's renewal off. It leaves the state at once and stays
// closed on this device, after a restart too. Nothing while the other plan
// still renews: that notice goes when the plan is canceled.
func (self *SubscriptionStateTracker) CloseOtherPlanNotice() {
	closedId := ""
	self.update(func(now time.Time) {
		notice := self.state.OtherPlan
		if notice == nil || !notice.RenewalOff {
			return
		}
		closedId = notice.Id
		self.closedOtherPlanId = closedId
		self.closedOtherPlanIdRead = true
	})
	if closedId == "" || self.closedOtherPlan == nil {
		return
	}
	if err := self.closedOtherPlan.setClosedOtherPlanNoticeId(closedId); err != nil {
		// closed for this run; it shows again after a restart
		connect.DefaultLogger().Infof("[sub]the closed other-plan notice was not stored: %s\n", err)
	}
}

// TrialReminderPlan is what the app does with its trial reminder now (see
// TrialReminderPlanFor): enabled is its Settings switch, scheduledReminderId
// the id it scheduled last ("" for none).
func (self *SubscriptionStateTracker) TrialReminderPlan(enabled bool, scheduledReminderId string) *TrialReminderPlan {
	self.stateLock.Lock()
	state := self.state
	now := self.now()
	self.stateLock.Unlock()
	return trialReminderPlanFor(state, enabled, scheduledReminderId, now, self.settings.Reminder)
}

func (self *SubscriptionStateTracker) AddSubscriptionStateListener(listener SubscriptionStateListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// Close stops the tracker: no more reads start, and an answer in flight is
// dropped.
func (self *SubscriptionStateTracker) Close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	self.detailsGeneration += 1
}

func (self *SubscriptionStateTracker) stateChanged() {
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.SubscriptionStateChanged()
		})
	}
}
