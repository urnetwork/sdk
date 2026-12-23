//go:build !ios_extension && !sidecar_page

package sdk

import (
	"context"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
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

// EarningsEmailViewListener hears every change of the account Settings
// earnings email row (earnings_email.go): the view, and the last change's
// error (EarningsEmailError*, "" for none).
type EarningsEmailViewListener interface {
	EarningsEmailViewChanged(view *EarningsEmailView, errorCode string)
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

	// the earnings email row (earnings_email.go): the server's last answer
	// (nil before the first, and from a server that predates the setting),
	// the change on its way, the read on its way, and the last change's error
	earningsEmailSetting  *EpochEarningsEmailResult
	earningsEmailUpdating bool
	earningsEmailFetching bool
	earningsEmailError    string
	// called after each read of the earnings email setting ends, applied or
	// not; set only by tests, before Start
	testingEarningsEmailFetchEnded func()

	allowProductUpdatesListeners *connect.CallbackList[AllowProductUpdatesListener]
	productUpdatesViewListeners  *connect.CallbackList[ProductUpdatesViewListener]
	earningsEmailViewListeners   *connect.CallbackList[EarningsEmailViewListener]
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
		earningsEmailViewListeners:   connect.NewCallbackList[EarningsEmailViewListener](),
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

// OpenAccountPreferencesViewController opens the preferences controller on
// this api, with or without a device: the desktop apps' Settings draw the
// earnings email row while signed in, connected or not. Start reads. The
// caller closes it; it ends with the api.
func (self *Api) OpenAccountPreferencesViewController() *AccountPreferencesViewController {
	return NewAccountPreferencesViewControllerWithApi(self.ctx, self)
}

func (self *AccountPreferencesViewController) getApi() *Api {
	if self.api != nil {
		return self.api
	}
	return self.device.GetApi()
}

func (self *AccountPreferencesViewController) Start() {
	go connect.HandleError(self.fetchAllowProductUpdates)
	go connect.HandleError(self.fetchEarningsEmail)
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
// changes through UpdateProductUpdates. A change whose call fails is heard as
// UpdateProductUpdates's is (productUpdatesChangeFailed): the plain tick's
// listeners hear the tick as it stands, and the row's the failure.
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
					self.productUpdatesChangeFailed(err, func(view *ProductUpdatesView) bool {
						return view.Checked == allow
					})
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
// again (the server limits how often). A change whose call fails reports its
// failure's kind (productUpdatesChangeFailed), and one whose outcome is
// unknown reads the row again first: no error when the read shows the change.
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

	setArgs := NewProductUpdatesSetArgs(checked, email, surface, platform, appVersion, locale)
	self.getApi().AccountPreferencesUpdate(
		setArgs,
		connect.NewApiCallback[*AccountPreferencesSetResult](
			func(result *AccountPreferencesSetResult, err error) {
				if err != nil {
					deviceLog(self.device).Infof("[apvc]error updating account preferences: %s", err)
					self.productUpdatesChangeFailed(err, func(view *ProductUpdatesView) bool {
						// the tick as sent, and the address sent with it
						return view.Checked == setArgs.ProductUpdates &&
							(setArgs.ProductUpdatesEmail == "" || strings.EqualFold(view.Email, setArgs.ProductUpdatesEmail))
					})
					return
				}
				defer self.setIsUpdating(false)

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

// Ends a change of the row whose call failed with err, and reports the
// failure by its kind (ApiErrorKindFor), so an app words each one. A change
// whose outcome is unknown may have taken effect, so the row is read again:
// when the read shows the change (shows), the row shows it with no error;
// otherwise the row shows what the read answered, or stays as it was when the
// read fails, with ProductUpdatesEmailErrorOutcomeUnknown. Any other failure
// changed nothing: ProductUpdatesEmailErrorNotSent,
// ProductUpdatesEmailErrorRetryShortly, or ProductUpdatesEmailErrorFailed.
// Both listeners hear the end, the plain tick's with the tick as it stands.
// The change stays in flight until the read ends.
func (self *AccountPreferencesViewController) productUpdatesChangeFailed(err error, shows func(*ProductUpdatesView) bool) {
	failed := func(errorCode string) {
		defer self.setIsUpdating(false)
		self.setPreferencesError(errorCode)
		self.allowProductUpdatesChanged(self.GetAllowProductUpdates())
	}
	switch ApiErrorKindFor(err) {
	case ApiErrorKindOutcomeUnknown, ApiErrorKindInProgress:
		self.getApi().AccountPreferencesGet(AccountPreferencesGetCallback(connect.NewApiCallback[*AccountPreferencesGetResult](
			func(preferences *AccountPreferencesGetResult, readErr error) {
				if readErr != nil || preferences == nil {
					deviceLog(self.device).Infof("[apvc]error reading account preferences after a change whose outcome is unknown: %v", readErr)
					failed(ProductUpdatesEmailErrorOutcomeUnknown)
					return
				}
				defer self.setIsUpdating(false)
				errorCode := ProductUpdatesEmailErrorOutcomeUnknown
				if shows(NewProductUpdatesView(preferences)) {
					errorCode = ""
				}
				self.setPreferences(preferences, errorCode)
			})))
	case ApiErrorKindNotSent:
		failed(ProductUpdatesEmailErrorNotSent)
	case ApiErrorKindRetryShortly:
		failed(ProductUpdatesEmailErrorRetryShortly)
	default:
		failed(ProductUpdatesEmailErrorFailed)
	}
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
// foreground: a confirmation may have landed meanwhile, and the earnings
// email may have been stopped from its unsubscribe link.
func (self *AccountPreferencesViewController) Refresh() {
	go connect.HandleError(self.fetchAllowProductUpdates)
	go connect.HandleError(self.fetchEarningsEmail)
}

// AddEarningsEmailViewListener hears the earnings email row's changes
// (EarningsEmailViewListener).
func (self *AccountPreferencesViewController) AddEarningsEmailViewListener(listener EarningsEmailViewListener) Sub {
	callbackId := self.earningsEmailViewListeners.Add(listener)
	return newSub(func() {
		self.earningsEmailViewListeners.Remove(callbackId)
	})
}

func (self *AccountPreferencesViewController) earningsEmailViewChanged(view *EarningsEmailView, errorCode string) {
	for _, listener := range self.earningsEmailViewListeners.Get() {
		connect.HandleError(func() {
			viewCopy := *view
			listener.EarningsEmailViewChanged(&viewCopy, errorCode)
		})
	}
}

// GetEarningsEmailView is the earnings email row now (EarningsEmailView).
func (self *AccountPreferencesViewController) GetEarningsEmailView() *EarningsEmailView {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return NewEarningsEmailView(self.earningsEmailSetting, self.earningsEmailUpdating)
}

// GetEarningsEmailError is the earnings email row's last change's error
// (EarningsEmailError*), "" for none.
func (self *AccountPreferencesViewController) GetEarningsEmailError() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.earningsEmailError
}

// UpdateEarningsEmail turns the earnings email on or off. One change at a
// time, and only for a row that is drawn: anything else changes nothing. The
// row shows Updating until the server answers, then the setting the server
// answered. A change that does not reach the server leaves the switch where
// it was and reports EarningsEmailErrorFailed; a network with no email login
// reports EarningsEmailErrorNoEmailLogin and its row is no longer drawn.
func (self *AccountPreferencesViewController) UpdateEarningsEmail(checked bool) {
	// check-and-set under the lock so concurrent callers don't both proceed
	var view *EarningsEmailView
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.earningsEmailUpdating || self.earningsEmailSetting == nil || !self.earningsEmailSetting.EmailLogin {
			return
		}
		self.earningsEmailUpdating = true
		self.earningsEmailError = ""
		view = NewEarningsEmailView(self.earningsEmailSetting, true)
	}()
	if view == nil {
		return
	}
	self.earningsEmailViewChanged(view, "")

	self.getApi().EpochEarningsEmailUpdate(
		&EpochEarningsEmailSetArgs{
			EpochEarningsEmail: checked,
		},
		connect.NewApiCallback[*EpochEarningsEmailSetResult](
			func(result *EpochEarningsEmailSetResult, err error) {
				errorCode := EarningsEmailErrorFailed
				var setting *EpochEarningsEmailResult
				if err != nil {
					deviceLog(self.device).Infof("[apvc]error updating the earnings email: %s", err)
				} else if result != nil {
					errorCode = EarningsEmailSetResultError(result)
					// the setting after the change, or as it is with a refusal
					setting = &EpochEarningsEmailResult{
						EmailLogin:         result.EmailLogin,
						EpochEarningsEmail: result.EpochEarningsEmail,
					}
				}
				var view *EarningsEmailView
				func() {
					self.stateLock.Lock()
					defer self.stateLock.Unlock()
					self.earningsEmailUpdating = false
					self.earningsEmailError = errorCode
					if setting != nil {
						self.earningsEmailSetting = setting
					}
					view = NewEarningsEmailView(self.earningsEmailSetting, false)
				}()
				self.earningsEmailViewChanged(view, errorCode)
			}))
}

// fetchEarningsEmail reads the earnings email setting. A read clears the last
// change's error, as the product-updates row's does. A failed read, and a
// server that predates the setting (it answers 404), leave the row as it was:
// not drawn before the first answer. A read that lands while a change is on
// its way is dropped: the change's answer is the newer one.
func (self *AccountPreferencesViewController) fetchEarningsEmail() {
	// check-and-set under the lock so concurrent callers don't both proceed
	enter := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.earningsEmailFetching {
			self.earningsEmailFetching = true
			enter = true
		}
	}()
	if !enter {
		return
	}

	self.getApi().EpochEarningsEmailGet(connect.NewApiCallback[*EpochEarningsEmailResult](
		func(result *EpochEarningsEmailResult, err error) {
			defer func() {
				if self.testingEarningsEmailFetchEnded != nil {
					self.testingEarningsEmailFetchEnded()
				}
			}()
			if err != nil || result == nil {
				if err != nil {
					deviceLog(self.device).Infof("[apvc]error fetching the earnings email setting: %s", err)
				}
				func() {
					self.stateLock.Lock()
					defer self.stateLock.Unlock()
					self.earningsEmailFetching = false
				}()
				return
			}
			var view *EarningsEmailView
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.earningsEmailFetching = false
				if self.earningsEmailUpdating {
					return
				}
				setting := *result
				self.earningsEmailSetting = &setting
				self.earningsEmailError = ""
				view = NewEarningsEmailView(self.earningsEmailSetting, false)
			}()
			if view != nil {
				self.earningsEmailViewChanged(view, "")
			}
		}))
}
