//go:build !ios_extension

package sdk

import (
	"context"
	"sync"

	"github.com/urnetwork/connect/v2026"
)

type AllowProductUpdatesListener interface {
	StateChanged(bool)
}

// ProductUpdatesViewListener hears every change of the account Settings
// product-updates row: the view, and the last change's error
// (ProductUpdatesEmailError*, "" for none).
type ProductUpdatesViewListener interface {
	ProductUpdatesViewChanged(view *ProductUpdatesView, errorCode string)
}

type AccountPreferencesViewController struct {
	ctx    context.Context
	cancel context.CancelFunc

	device Device
	// api-only (NewAccountPreferencesViewControllerWithApi): no device, the
	// same controller over the network space api. Exactly one of device / api.
	api *Api

	stateLock sync.Mutex

	allowProductUpdates bool
	isFetching          bool
	isUpdating          bool

	// the product-updates row (NewProductUpdatesView) and the last change's
	// error
	productUpdatesView  *ProductUpdatesView
	productUpdatesError string
	// a server's preferences were read or answered: the view is the server's
	productUpdatesLoaded bool
	// what a consent records (SetConsentContext)
	consentPlatform   string
	consentAppVersion string
	consentLocale     string

	allowProductUpdatesListeners *connect.CallbackList[AllowProductUpdatesListener]
	productUpdatesViewListeners  *connect.CallbackList[ProductUpdatesViewListener]
}

func newAccountPreferencesViewController(ctx context.Context, device Device) *AccountPreferencesViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &AccountPreferencesViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		allowProductUpdates: false,
		productUpdatesView:  NewProductUpdatesView(nil),

		allowProductUpdatesListeners: connect.NewCallbackList[AllowProductUpdatesListener](),
		productUpdatesViewListeners:  connect.NewCallbackList[ProductUpdatesViewListener](),
	}
	return vc
}

// NewAccountPreferencesViewControllerWithApi opens the preferences controller
// over an api with no device; the caller owns Close.
func NewAccountPreferencesViewControllerWithApi(ctx context.Context, api *Api) *AccountPreferencesViewController {
	vc := newAccountPreferencesViewController(ctx, nil)
	vc.api = api
	return vc
}

func (self *AccountPreferencesViewController) getApi() *Api {
	if self.api != nil {
		return self.api
	}
	return self.device.GetApi()
}

func (self *AccountPreferencesViewController) Start() {
	go connect.HandleError(self.fetchAllowProductUpdates)
}

func (self *AccountPreferencesViewController) Stop() {
	// FIXME
}

func (self *AccountPreferencesViewController) Close() {
	deviceLog(self.device).Info("[apvc]close")

	self.cancel()
}

func (self *AccountPreferencesViewController) AddAllowProductUpdatesListener(listener AllowProductUpdatesListener) Sub {
	callbackId := self.allowProductUpdatesListeners.Add(listener)
	return newSub(func() {
		self.allowProductUpdatesListeners.Remove(callbackId)
	})
}

func (self *AccountPreferencesViewController) allowProductUpdatesChanged(allow bool) {
	for _, listener := range self.allowProductUpdatesListeners.Get() {
		connect.HandleError(func() {
			listener.StateChanged(allow)
		})
	}
}

// AddProductUpdatesViewListener hears the row's changes
// (ProductUpdatesViewListener).
func (self *AccountPreferencesViewController) AddProductUpdatesViewListener(listener ProductUpdatesViewListener) Sub {
	callbackId := self.productUpdatesViewListeners.Add(listener)
	return newSub(func() {
		self.productUpdatesViewListeners.Remove(callbackId)
	})
}

func (self *AccountPreferencesViewController) productUpdatesViewChanged(view *ProductUpdatesView, errorCode string) {
	for _, listener := range self.productUpdatesViewListeners.Get() {
		connect.HandleError(func() {
			listener.ProductUpdatesViewChanged(view, errorCode)
		})
	}
}

func (self *AccountPreferencesViewController) setIsFetching(isFetching bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.isFetching = isFetching
}

func (self *AccountPreferencesViewController) setIsUpdating(isUpdating bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.isUpdating = isUpdating
}

// enterUpdate claims the one change in flight, check-and-set under the lock so
// concurrent callers don't both proceed.
func (self *AccountPreferencesViewController) enterUpdate() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.isUpdating {
		return false
	}
	self.isUpdating = true
	return true
}

// UpdateAllowProductUpdates sets the plain tick, with no address: the row of a
// network that signs in with an email. A row that shows the email field
// changes through UpdateProductUpdates.
func (self *AccountPreferencesViewController) UpdateAllowProductUpdates(allow bool) {
	if !self.enterUpdate() {
		return
	}

	self.getApi().AccountPreferencesUpdate(
		&AccountPreferencesSetArgs{
			ProductUpdates: allow,
		},
		connect.NewApiCallback[*AccountPreferencesSetResult](
			func(result *AccountPreferencesSetResult, err error) {

				if err != nil {
					deviceLog(self.device).Infof("[apvc]error updating account preferences: %s", err)
					self.setIsUpdating(false)
					return
				}

				if result != nil && result.Preferences != nil {
					self.setPreferences(result.Preferences, "")
				} else {
					self.setAllowProductUpdates(allow)
				}
				self.setIsUpdating(false)

			}))

}

// SetConsentContext sets what a consent records besides its words: the app's
// platform (an EventPlatform* value), version and language. Call it once
// after opening the controller.
func (self *AccountPreferencesViewController) SetConsentContext(platform string, appVersion string, locale string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.consentPlatform = platform
	self.consentAppVersion = appVersion
	self.consentLocale = locale
}

// GetProductUpdatesView is the row now (ProductUpdatesView).
func (self *AccountPreferencesViewController) GetProductUpdatesView() *ProductUpdatesView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	view := *self.productUpdatesView
	return &view
}

// GetProductUpdatesError is the last change's error
// (ProductUpdatesEmailError*), "" for none.
func (self *AccountPreferencesViewController) GetProductUpdatesError() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.productUpdatesError
}

// UpdateProductUpdates sets the row's tick: on with the typed address where
// the row shows the email field (the consent is recorded with it, and the
// server sends the confirmation email), or off. surface is where the tick was
// turned on (ProductUpdatesSurface*). A missing or invalid address changes
// nothing and reports ProductUpdatesEmailErrorEmpty or
// ProductUpdatesEmailErrorInvalid to the listeners. Turning the tick on again
// with the address that waits for its confirmation sends the confirmation
// again (the server limits how often).
func (self *AccountPreferencesViewController) UpdateProductUpdates(checked bool, email string, surface string) {
	var view *ProductUpdatesView
	var loaded bool
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		viewCopy := *self.productUpdatesView
		view = &viewCopy
		loaded = self.productUpdatesLoaded
	}()
	email, problem := productUpdatesChangeEmail(view, loaded, checked, email)
	if problem != "" {
		self.setPreferencesError(problem)
		return
	}

	if !self.enterUpdate() {
		return
	}

	var platform, appVersion, locale string
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		platform, appVersion, locale = self.consentPlatform, self.consentAppVersion, self.consentLocale
	}()

	self.getApi().AccountPreferencesUpdate(
		NewProductUpdatesSetArgs(checked, email, surface, platform, appVersion, locale),
		connect.NewApiCallback[*AccountPreferencesSetResult](
			func(result *AccountPreferencesSetResult, err error) {
				defer self.setIsUpdating(false)

				if err != nil {
					deviceLog(self.device).Infof("[apvc]error updating account preferences: %s", err)
					self.setPreferencesError(ProductUpdatesEmailErrorFailed)
					return
				}
				errorCode := ProductUpdatesSetResultError(result)
				if result != nil && result.Preferences != nil {
					self.setPreferences(result.Preferences, errorCode)
				} else if errorCode != "" {
					self.setPreferencesError(errorCode)
				} else {
					// a server that predates the email opt-in: read the row back
					go connect.HandleError(self.fetchAllowProductUpdates)
				}
			}))
}

// setPreferences shows a preferences result: the row, and the plain tick,
// which is the row's tick.
func (self *AccountPreferencesViewController) setPreferences(preferences *AccountPreferencesGetResult, errorCode string) {
	view := NewProductUpdatesView(preferences)
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.productUpdatesView = view
		self.productUpdatesError = errorCode
		self.allowProductUpdates = view.Checked
		self.productUpdatesLoaded = true
	}()
	viewCopy := *view
	self.productUpdatesViewChanged(&viewCopy, errorCode)
	self.allowProductUpdatesChanged(view.Checked)
}

// setPreferencesError reports an error with the row as it is.
func (self *AccountPreferencesViewController) setPreferencesError(errorCode string) {
	var view ProductUpdatesView
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.productUpdatesError = errorCode
		view = *self.productUpdatesView
	}()
	self.productUpdatesViewChanged(&view, errorCode)
}

func (self *AccountPreferencesViewController) GetAllowProductUpdates() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.allowProductUpdates
}

// setAllowProductUpdates shows the plain tick's new value, for a server that
// answers no preferences.
func (self *AccountPreferencesViewController) setAllowProductUpdates(allow bool) {
	var view ProductUpdatesView
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.allowProductUpdates = allow
		if !self.productUpdatesView.ShowsEmail {
			self.productUpdatesView = &ProductUpdatesView{Checked: allow}
		}
		view = *self.productUpdatesView
	}()

	self.allowProductUpdatesChanged(allow)
	self.productUpdatesViewChanged(&view, "")
}

func (self *AccountPreferencesViewController) fetchAllowProductUpdates() {
	// check-and-set under the lock so concurrent callers don't both proceed
	enter := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.isFetching {
			self.isFetching = true
			enter = true
		}
	}()
	if !enter {
		return
	}

	self.getApi().AccountPreferencesGet(AccountPreferencesGetCallback(connect.NewApiCallback[*AccountPreferencesGetResult](
		func(result *AccountPreferencesGetResult, err error) {

			if err != nil {
				deviceLog(self.device).Infof("[apvc]error fetching account preferences: %s", err)
				self.setIsFetching(false)
				return
			}

			// no preferences row reads as the tick off
			self.setPreferences(result, "")

			self.setIsFetching(false)

		})))

}

// Refresh reads the preferences again, as when the app returns to the
// foreground: a confirmation may have landed meanwhile.
func (self *AccountPreferencesViewController) Refresh() {
	go connect.HandleError(self.fetchAllowProductUpdates)
}
