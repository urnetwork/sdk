//go:build !ios_extension && !sidecar_page

package sdk

// account_deletion_view_controller.go -- the delete-account sheet's warning
// about store subscriptions (owner 2026-12-08: "Restore re-links + warn on
// delete"). A subscription keeps billing after its account is deleted: each
// App Store or Google Play renewal names the deleted network, which nothing
// can use any more. So before the delete confirmation the sheet lists every
// subscription that will bill the network again, when its current period
// ends, and a "Cancel subscription" link to the page that stops it. The
// deletion itself is not blocked: the owner chose to warn.
//
// The subscriptions are GET /subscription/details, the stores' own answers
// (the server asks the App Store, Google Play and Stripe). One is warned about
// when the App Store, Google Play or Stripe bills it and it may bill again:
// its store renews it, or the store could not be asked (an unknown renewal is
// warned about, as SubscriptionStateFor reads a trial's). One the customer
// already set not to renew (auto-renew off, cancel at period end) is not, nor
// is a payment that never renews (crypto, a gift, a manual grant).
//
// Each entry says whether deleting the account stops it: the server cancels
// the Stripe and Google Play subscriptions when it deletes the account (server
// controller/network_remove_providers.go). Only its customer can cancel an App
// Store subscription, and the server refuses the deletion until the App Store
// reports that it will not renew.
//
// The cancel page is the App Store's or Google Play's page for the
// subscription (the details' manage_url; Play's names the subscription), and
// for Stripe a billing portal session made on tap (CancelPage): a portal link
// expires minutes after it is made.
//
// Opened over an api (Api.OpenAccountDeletionViewController, and
// NewAccountDeletionViewControllerWithApi for the web's account host), the way
// every app deletes the account (Api.NetworkDelete), with or without a device.
// The requests carry the network credential the api keeps
// (api_network_credential.go); without one the check fails, and the sheet
// shows its general caution. A Team sign-in always takes this caution
// (QD-2022). Its active network's subscriptions belong to the Team.
//
// Beside the subscriptions it reads what the deletion deletes of the network's
// own content (account_deletion_storage.go), and which of the person's Teams
// still need their signature (account_deletion_teams.go).
//
// Safe for concurrent use. Listeners and callbacks are called on a goroutine
// of the controller's, never with its lock held.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	AccountDeletionCancelPageErrorNone = ""
	// no page could be made: the Stripe billing portal did not open, or the
	// store has no subscription the sheet warns about. Tapping again retries.
	AccountDeletionCancelPageErrorFailed = "failed"
	// no page could be made, and none can until the person signs in again: the
	// Stripe billing portal needs the network credential, and the server
	// rejected it (a 401, which drops it from the api), or the api no longer
	// holds it, so the portal was refused before it was sent (not_sent, for
	// example after a renewal the server rejected). The sheet says to sign in
	// again, the line every app shows for not_sent (owner 2026-12-17).
	AccountDeletionCancelPageErrorSignInAgain = "sign_in_again"
)

// The stores' subscription pages, for an App Store or Google Play entry the
// server sent without its manage_url.
const (
	accountDeletionAppStoreSubscriptionsUrl   = "https://apps.apple.com/account/subscriptions"
	accountDeletionGooglePlaySubscriptionsUrl = "https://play.google.com/store/account/subscriptions"
)

// A subscription the delete-account sheet warns about
// (AccountDeletionSnapshot.Subscriptions).
type AccountDeletionSubscription struct {
	// SubscriptionStoreApple, SubscriptionStoreGoogle or SubscriptionStoreStripe
	Store string `json:"store"`
	// when its current period ends, in unix epoch milliseconds: the store
	// bills again then, a free trial's first charge included; 0 when unknown
	PeriodEndTime int64 `json:"period_end_time"`
	// deleting the account stops it: the server cancels Stripe and Google
	// Play subscriptions when it deletes the account. False for the App
	// Store, which only its customer can cancel: the sheet says to cancel it
	// first, and the server refuses the deletion until it will not renew.
	DeletionCancels bool `json:"deletion_cancels"`
	// the page where the customer cancels it: the App Store's or Google
	// Play's page for it. Empty for Stripe, whose billing portal link is made
	// on tap: CancelPage answers for every store.
	CancelUrl string `json:"cancel_url"`
}

type AccountDeletionSubscriptionList struct {
	exportedList[*AccountDeletionSubscription]
}

func NewAccountDeletionSubscriptionList() *AccountDeletionSubscriptionList {
	return &AccountDeletionSubscriptionList{
		exportedList: *newExportedList[*AccountDeletionSubscription](),
	}
}

// One readout of the delete-account sheet's warning. At most one of
// Checking, CheckFailed and ShowWarning is true.
type AccountDeletionSnapshot struct {
	// no check of the network's subscriptions has ended yet (the first runs
	// from Start, within the request timeout): the sheet says it is checking
	// and keeps its delete button disabled, so the warning comes before the
	// confirmation
	Checking bool `json:"checking"`
	// the check failed and none has answered (no network credential, or the
	// server did not answer): the sheet shows its general caution, that
	// deleting the account may not cancel a store subscription, and does not
	// hold its delete button. Refresh checks again.
	CheckFailed bool `json:"check_failed"`
	// the sheet shows the warning before the delete confirmation, one entry
	// for each of Subscriptions
	ShowWarning bool `json:"show_warning"`
	// the subscriptions to warn about from the latest check that answered:
	// the App Store's first (deleting the account does not stop it), then
	// Google Play's, then Stripe's. Never nil; empty while no check answered.
	Subscriptions *AccountDeletionSubscriptionList `json:"subscriptions"`
	// what the deletion does to the network's mail, saved logins, sessions
	// and files, an AccountDeletionStorage* value, once Checking is false: the
	// sheet says so under its question, before the delete button, with that an
	// exported copy can't be opened afterwards, and nothing for ""
	Storage string `json:"storage"`
	// the sign-in is a Team's, or isn't known to be the person's own: the
	// deletion takes another network than the one that this app shows, and a
	// takeout made here has nothing of it. The sheet then sends the person to
	// their personal network, and offers no takeout
	OtherNetwork bool `json:"other_network"`
	// the Teams that still need the person's signature, once Checking is false:
	// the sheet names each before the delete button, with what to do first.
	// Never nil
	Teams *AccountDeletionTeamList `json:"teams"`
	// whether a Team does couldn't be read: the sheet says that an Owner or
	// Admin of a Team looks there first
	TeamsUnread bool `json:"teams_unread"`
	// later whenever the snapshot changes, its subscriptions alone included
	// (snapshot_versions.go). For the bindings that compare the snapshot by
	// its generated equals; the json the web reads stays as it was.
	Version int64 `json:"-"`
}

// Hears every change of the delete-account sheet's warning, coalesced: the
// latest snapshot, on a goroutine of the controller's.
type AccountDeletionListener interface {
	AccountDeletionChanged(snapshot *AccountDeletionSnapshot)
}

// Gets the page that cancels one subscription, once, on a goroutine of the
// controller's (AccountDeletionViewController.CancelPage): its url, or "" with
// an AccountDeletionCancelPageError* id.
type AccountDeletionCancelPageCallback interface {
	Result(url string, errorId string)
}

// Tunables of the delete-account sheet's controller (connect/CODESTYLE.md,
// tunables live in settings).
type accountDeletionSettings struct {
	// bounds the subscription check and the Stripe billing portal request.
	// The server asks each store within its own budget (5 s a store, up to
	// three stores in turn), so this leaves room for the slowest answer; past
	// it the check fails and the sheet shows its general caution.
	// Non-positive does not bound them, and Close still ends them.
	RequestTimeout time.Duration
	// bounds one try at reading where the network's content is, two requests
	// in turn, and a try that fails is made once more. The delete button waits
	// for them too, so they get less; past it the sheet says the sentence for
	// what isn't known. Non-positive does not bound them.
	StorageTimeout time.Duration
	// the same for the person's Teams, one request
	TeamsTimeout time.Duration
}

func defaultAccountDeletionSettings() *accountDeletionSettings {
	return &accountDeletionSettings{
		RequestTimeout: 20 * time.Second,
		StorageTimeout: 5 * time.Second,
		TeamsTimeout:   10 * time.Second,
	}
}

type AccountDeletionViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	api       *Api
	target    networkRenewalTarget
	settings  *accountDeletionSettings
	listeners *connect.CallbackList[AccountDeletionListener]
	// wakes the publisher (run); a full buffer already carries the wake
	updates chan struct{}

	stateLock sync.Mutex
	// a check answered: subscriptions is its list
	answered bool
	// the latest check that ended failed
	failed        bool
	subscriptions []*AccountDeletionSubscription
	storage       accountDeletionStorage
	teams         accountDeletionTeams
	// the check whose end the state takes; a later Refresh replaces it
	checkGeneration uint64
	// the snapshots' versions
	snapshotVersions snapshotVersions

	// called after each check's end is applied (or dropped); set only by
	// tests, before Start
	testingCheckEnded func()
}

// Opens the delete-account sheet's warning over an api with no device (the
// web's account host); the caller owns Close.
func NewAccountDeletionViewControllerWithApi(ctx context.Context, api *Api) *AccountDeletionViewController {
	return newAccountDeletionViewController(ctx, api, defaultAccountDeletionSettings())
}

// Opens the delete-account sheet's warning on this api, with or without a
// device: the api the sheet deletes the account with (NetworkDelete). Start
// checks. The caller closes it; it ends with the api.
func (self *Api) OpenAccountDeletionViewController() *AccountDeletionViewController {
	return newAccountDeletionViewController(self.ctx, self, defaultAccountDeletionSettings())
}

func newAccountDeletionViewController(ctx context.Context, api *Api, settings *accountDeletionSettings) *AccountDeletionViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &AccountDeletionViewController{
		ctx:       cancelCtx,
		cancel:    cancel,
		api:       api,
		settings:  settings,
		listeners: connect.NewCallbackList[AccountDeletionListener](),
		updates:   make(chan struct{}, 1),
	}
	if api != nil {
		vc.target = api.captureNetworkTarget()
	}
	go connect.HandleError(vc.run)
	return vc
}

// Checks the network's subscriptions, and where its content is.
func (self *AccountDeletionViewController) Start() {
	self.Refresh()
}

func (self *AccountDeletionViewController) Stop() {}

// Ends a check in flight and stops the listener calls; one already under way
// finishes.
func (self *AccountDeletionViewController) Close() {
	self.cancel()
}

// Whether the sheet still belongs to this sign-in. Close the prompt after
// a replacement login, even on the same device with the same token bytes.
func (self *AccountDeletionViewController) Current() bool {
	return self.api != nil && self.ctx.Err() == nil && self.api.networkTargetCurrent(self.target)
}

// Whether the sheet's sign-in ended and no other took its place: the server
// rejected its credential, so the person signs in again to go on.
func (self *AccountDeletionViewController) signInEnded() bool {
	return self.api != nil && self.ctx.Err() == nil && self.target.byJwt != "" && !self.api.HasNetworkCredential()
}

func (self *AccountDeletionViewController) AddAccountDeletionListener(listener AccountDeletionListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

// The current readout. Never nil.
func (self *AccountDeletionViewController) GetSnapshot() *AccountDeletionSnapshot {
	current := self.Current()
	_, own := self.personalTarget()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	subscriptions := NewAccountDeletionSubscriptionList()
	if self.answered && current {
		for _, subscription := range self.subscriptions {
			copied := *subscription
			subscriptions.Add(&copied)
		}
	}
	storage := self.storage
	teams := self.teams
	if !current {
		storage, teams = accountDeletionStorageUnknown, accountDeletionTeams{}
	}
	checking := !self.answered && !self.failed
	snapshot := &AccountDeletionSnapshot{
		Checking:      checking,
		CheckFailed:   (!self.answered && self.failed) || (self.answered && !current),
		ShowWarning:   0 < subscriptions.Len(),
		Subscriptions: subscriptions,
		Storage:       storage.id,
		OtherNetwork:  !own,
		Teams:         teams.list(),
		TeamsUnread:   !checking && !teams.known,
	}
	snapshot.Version = self.snapshotVersions.of(snapshot)
	return snapshot
}

// Calls the listeners with the latest snapshot after each change. A burst of
// changes is one call, since the snapshot is read when the call is made.
func (self *AccountDeletionViewController) run() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.updates:
		}
		snapshot := self.GetSnapshot()
		for _, listener := range self.listeners.Get() {
			if self.ctx.Err() != nil {
				return
			}
			connect.HandleError(func() {
				listener.AccountDeletionChanged(snapshot)
			})
		}
	}
}

func (self *AccountDeletionViewController) changed() {
	select {
	case self.updates <- struct{}{}:
	default:
	}
}

// Checks the network's subscriptions again, as when the sheet shows again
// after the person was at a store's page; it replaces a check in flight. Once
// a check answered, a later one changes the warning only when it answers too.
// The server keeps the stores' answers for a minute, so a cancel made at the
// App Store or Google Play just before may not show yet.
func (self *AccountDeletionViewController) Refresh() {
	generation, ok := func() (uint64, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx.Err() != nil {
			return 0, false
		}
		self.checkGeneration += 1
		self.failed = false
		return self.checkGeneration, true
	}()
	if !ok {
		return
	}
	self.changed()
	go connect.HandleError(func() {
		storage := accountDeletionStorageUnknown
		storageRead := make(chan struct{})
		go connect.HandleError(func() {
			defer close(storageRead)
			storage = self.checkStorage()
		})
		teams := accountDeletionTeams{}
		teamsRead := make(chan struct{})
		go connect.HandleError(func() {
			defer close(teamsRead)
			teams = self.checkTeams()
		})
		subscriptions, err := self.check()
		<-storageRead
		<-teamsRead
		current := self.Current()
		// A pre-conversion credential can retain the same bytes while the
		// service adopts its Owner membership. A refusal invalidates the
		// prior links. A temporary outage can still keep the last warning.
		var status *connect.HttpStatusError
		refused := errors.Is(err, ErrNetworkCredentialRequired) || (errors.As(err, &status) &&
			(status.StatusCode == http.StatusForbidden || status.StatusCode == http.StatusUnauthorized))
		applied := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if generation != self.checkGeneration || self.ctx.Err() != nil {
				return false
			}
			if !current || refused {
				self.failed = true
				self.answered = false
				self.subscriptions = nil
			} else if err != nil {
				self.failed = true
			} else {
				self.answered = true
				self.subscriptions = subscriptions
			}
			if !current || refused {
				self.storage = accountDeletionStorageUnknown
			} else if storage.known || !self.storage.known {
				self.storage = storage
			}
			if !current {
				self.teams = accountDeletionTeams{}
			} else if teams.known {
				self.teams = teams
			}
			return true
		}()
		if applied {
			self.changed()
		}
		if self.testingCheckEnded != nil {
			self.testingCheckEnded()
		}
	})
}

// The same person's original sign-in, excluding Team subscriptions.
func (self *AccountDeletionViewController) personalTarget() (networkRenewalTarget, bool) {
	if self.api == nil || self.ctx.Err() != nil {
		return networkRenewalTarget{}, false
	}
	target, current := self.api.currentNetworkTarget(self.target)
	if !current || strings.HasPrefix(target.byJwt, apiKeyPrefix) {
		return target, false
	}
	claims, _ := unverifiedCredentialClaims(target.byJwt)
	return target, claims["member_id"] == nil && claims["api_key_id"] == nil
}

// Reads the network's subscriptions and picks those to warn about.
func (self *AccountDeletionViewController) check() ([]*AccountDeletionSubscription, error) {
	ctx, cancel := self.requestContext(self.settings.RequestTimeout)
	defer cancel()
	target, ok := self.personalTarget()
	if !ok {
		return nil, ErrNetworkCredentialRequired
	}
	details, err := connect.HttpGetWithRawFunction(
		ctx,
		self.api.getHttpGetRawWithAdmission(self.api.admitDeletion(target), target.generation),
		fmt.Sprintf("%s/subscription/details?account_deletion=true", self.api.apiUrl),
		target.byJwt,
		&SubscriptionDetailsResult{},
		connect.NewNoopApiCallback[*SubscriptionDetailsResult](),
	)
	if err != nil {
		return nil, err
	}
	return accountDeletionSubscriptionsFor(details), nil
}

func (self *AccountDeletionViewController) requestContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	if 0 < timeout {
		return context.WithTimeout(self.ctx, timeout)
	}
	return context.WithCancel(self.ctx)
}

// Answers, once, with the page that cancels the store's subscription
// (AccountDeletionSubscription.Store): the App Store's or Google Play's page at
// once, and for Stripe a billing portal session made now. A portal link
// expires minutes after it is made, so the sheet opens the url as soon as it
// has it. A store the snapshot does not list, or a portal that did not open,
// answers AccountDeletionCancelPageErrorFailed; a portal whose network
// credential the server rejected, or that was refused before it was sent for
// want of one, AccountDeletionCancelPageErrorSignInAgain.
func (self *AccountDeletionViewController) CancelPage(store string, callback AccountDeletionCancelPageCallback) {
	subscription := func() *AccountDeletionSubscription {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.answered {
			return nil
		}
		for _, subscription := range self.subscriptions {
			if subscription.Store == store {
				copied := *subscription
				return &copied
			}
		}
		return nil
	}()
	go connect.HandleError(func() {
		url, errorId := self.cancelPage(subscription)
		if !self.Current() {
			url, errorId = "", AccountDeletionCancelPageErrorFailed
			if subscription != nil && self.signInEnded() {
				errorId = AccountDeletionCancelPageErrorSignInAgain
			}
		}
		if callback != nil {
			callback.Result(url, errorId)
		}
	})
}

func (self *AccountDeletionViewController) cancelPage(subscription *AccountDeletionSubscription) (string, string) {
	target, ok := self.personalTarget()
	switch {
	case !ok || subscription == nil:
		return "", AccountDeletionCancelPageErrorFailed
	case subscription.CancelUrl != "":
		return subscription.CancelUrl, AccountDeletionCancelPageErrorNone
	case subscription.Store == SubscriptionStoreStripe:
		ctx, cancel := self.requestContext(self.settings.RequestTimeout)
		defer cancel()
		result, err := connect.HttpPostWithRawFunction(
			ctx,
			self.api.getHttpPostRawWithAdmission(self.api.admitDeletion(target), target.generation),
			fmt.Sprintf("%s/stripe/customer-portal?account_deletion=true", self.api.apiUrl),
			&StripeCreateCustomerPortalArgs{},
			target.byJwt,
			&StripeCreateCustomerPortalResult{},
			connect.NewNoopApiCallback[*StripeCreateCustomerPortalResult](),
		)
		if accountDeletionCancelPageNeedsSignIn(err) {
			return "", AccountDeletionCancelPageErrorSignInAgain
		}
		if err != nil || result == nil || result.Error != nil {
			return "", AccountDeletionCancelPageErrorFailed
		}
		if url := subscriptionStateUrl(result.Url); url != "" {
			return url, AccountDeletionCancelPageErrorNone
		}
		return "", AccountDeletionCancelPageErrorFailed
	default:
		return "", AccountDeletionCancelPageErrorFailed
	}
}

// Whether the portal call's error means no portal opens until the person
// signs in again: the server rejected the network credential it carried (a
// confirmed 401, after which the api no longer holds it), or the call was
// refused before it was sent for want of one (ApiErrorKindNotSent).
func accountDeletionCancelPageNeedsSignIn(err error) bool {
	if err == nil {
		return false
	}
	return ApiErrorKindFor(err) == ApiErrorKindNotSent || ConfirmedClientRefreshRejection(err)
}

// Picks the subscriptions the delete-account sheet warns about from GET
// /subscription/details (the file header): one per store, the one whose
// period ends last, the App Store's first, then Google Play's, then Stripe's.
func accountDeletionSubscriptionsFor(details *SubscriptionDetailsResult) []*AccountDeletionSubscription {
	storeSubscriptions := map[string]*AccountDeletionSubscription{}
	if details != nil && details.Subscriptions != nil {
		for i := 0; i < details.Subscriptions.Len(); i += 1 {
			detail := details.Subscriptions.Get(i)
			if detail == nil {
				continue
			}
			// the customer set it not to renew, or the store said it will not
			if detail.CancelAtPeriodEnd || (detail.AutoRenewKnown && !detail.AutoRenew) {
				continue
			}
			subscription := &AccountDeletionSubscription{
				Store:         ClassifySubscriptionStore(detail.Store),
				PeriodEndTime: subscriptionStateMillis(detail.EndTime),
			}
			switch subscription.Store {
			case SubscriptionStoreApple:
				subscription.CancelUrl = accountDeletionStoreUrl(detail.ManageUrl, accountDeletionAppStoreSubscriptionsUrl)
			case SubscriptionStoreGoogle:
				subscription.DeletionCancels = true
				subscription.CancelUrl = accountDeletionStoreUrl(detail.ManageUrl, accountDeletionGooglePlaySubscriptionsUrl)
			case SubscriptionStoreStripe:
				subscription.DeletionCancels = true
			default:
				// nothing that renews: a one-time crypto payment, a gift, a
				// manual grant, or a store this sdk does not know
				continue
			}
			if current, ok := storeSubscriptions[subscription.Store]; !ok || current.PeriodEndTime < subscription.PeriodEndTime {
				storeSubscriptions[subscription.Store] = subscription
			}
		}
	}
	subscriptions := []*AccountDeletionSubscription{}
	for _, store := range []string{SubscriptionStoreApple, SubscriptionStoreGoogle, SubscriptionStoreStripe} {
		if subscription, ok := storeSubscriptions[store]; ok {
			subscriptions = append(subscriptions, subscription)
		}
	}
	return slices.Clip(subscriptions)
}

// The store's page from the details when it is an https url, else the
// store's subscriptions page.
func accountDeletionStoreUrl(manageUrl string, storeUrl string) string {
	if url := subscriptionStateUrl(manageUrl); url != "" {
		return url
	}
	return storeUrl
}
