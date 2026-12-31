//go:build !sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/urnetwork/connect"
)

// the api is asychronous, which is the most natural for the target platforms

type Api struct {
	credentialPersistenceError error
	networkSessionsListeners   *connect.CallbackList[NetworkSessionsChangeListener]
	clientInfo                 connect.ClientInfo
	// when the compute balance is worth another read (api_balance_news.go)
	balanceNews *apiBalanceNews
	// called once mailLocales changed (followMailLocale); guarded by mutex, replaced and never written
	mailLocaleFollowers []*func()
	// the device's zone and languages the api sends with sign-up, sign-in
	// and auth-client (api_mail_locale.go); guarded by mutex
	mailTimeZone                   string
	mailLocales                    []string
	accountSignInRequiredListeners *connect.CallbackList[AccountSignInRequiredListener]
	ctx                            context.Context
	cancel                         context.CancelFunc

	clientStrategy *connect.ClientStrategy

	// the app's Sidecar, for a Team's removals (api_client_removal.go); guarded by mutex
	clientRemovalSigner apiClientRemovalSigner

	// what the last refused sign-in gave (api_team_sign_in.go); guarded by mutex
	teamRepair *TeamRepair

	// why the account isn't deleted now (api_account_removal.go); guarded by mutex
	deletionRefusal *deletionRefusal

	apiUrl string
	// the host of the links that open the apps, "" for an Api of no network
	// space. Set once, before the Api is shared
	linkHostName string

	// the versions of the reliability windows it answers (GetNetworkReliability)
	reliabilityWindowVersions snapshotVersions

	peersOffRead atomic.Pointer[networkPeersOffRead]

	// Serializes credential mutations and non-streaming transport publications
	// without holding mutex across I/O. Never held during callback delivery or joins.
	// Lock order: authMutationLock -> LocalState.authStateLock -> mutex.
	authMutationLock sync.Mutex
	mutex            sync.Mutex
	// written by setByJwtWithLock alone, which notifies byJwtMonitor
	byJwt                string
	byJwtMonitor         *connect.Monitor
	rejectedByJwt        string
	deviceAuthGeneration uint64
	log                  connect.Logger
	// the network credential kept for the routes that administer the network
	// while a device's client token is byJwt (api_network_credential.go)
	networkByJwt string
	// the LocalState that stores networkByJwt beside the device's client
	// token, where its renewal persists it (api_network_credential_renewal.go);
	// nil when no LocalState backs it, and then it is not renewed unless
	// networkByJwtSessionOnly
	networkByJwtStore *LocalState
	// networkByJwt is the session's alone: the device started from a
	// LocalState that keeps no network credential beside its client token
	// (NetworkSpaceValues.SessionOnlyNetworkCredential), so it is renewed in
	// memory and never written back
	networkByJwtSessionOnly bool
	// the person this device's client names, in a space that keeps no sign-in
	// to the account (api_client_sign_in.go)
	clientSignIn apiClientSignIn
	// changes whenever networkByJwt or its LocalState changes other than by a
	// renewal of it
	networkByJwtGeneration uint64
	// renewal of this generation stopped: the server refused it, or its
	// LocalState no longer stores it
	networkRenewalHalted bool
	// the network credential the server rejected, which this API does not
	// adopt from LocalState again
	networkByJwtRejected string
	// why the server ended the sign-in the last AuthLogout reported
	// (AuthLogoutCause*), set with rejectedByJwt before the listeners run and
	// cleared by a new login (api_auth_logout_cause.go)
	authLogoutCause string
	// The last rejection's owner, retained across device teardown and cleared
	// by an explicit credential install (api_auth_logout_event.go).
	authLogoutGeneration uint64
	// a confirmed rejection ended this API's sign-in or its network
	// credential, with that rejection's trusted cause, until a new login
	signInRejected       bool
	signInRejectionCause string
	// the sessions of its own credentials that this API asked the server to
	// revoke: their revocation is not another device's
	selfRevokedSessionIds []connect.Id
	// the network whose deletion this API asked for and saw confirmed
	selfDeletedNetworkId *connect.Id
	// has its own lock (api_sign_in_hold.go)
	signInHold apiSignInHold

	httpPostRaw            connect.HttpPostRawFunction
	httpPostRawGeneration  uint64 // POST binding epoch, guarded by mutex
	httpPostRawOrigin      apiHttpPostOrigin
	httpGetRaw             connect.HttpGetRawFunction
	httpGetRawGeneration   uint64 // GET binding epoch, guarded by mutex
	httpPostStreamRaw      connect.HttpPostStreamRawFunction
	deviceAuthOwner        *deviceAuthPublicationGate
	httpPostRawOwner       *deviceAuthPublicationGate
	httpGetRawOwner        *deviceAuthPublicationGate
	httpPostStreamRawOwner *deviceAuthPublicationGate
	// An optional registration launcher, installed before use. Nil starts a
	// goroutine; tests can hold one instance's requests before execution.
	authNetworkClientLaunch func(func())
	// the signer of a sidecar token's DPoP proofs, installed by sdk/sidecar.go
	// (api_dpop.go); nil sends no such request
	dpopSigner dpopSignerFunc
	// the transport of a request with a proof: a test's, else dpopTransport's
	httpDpopRaw   apiHttpDpopRawFunction
	dpopTransport http.RoundTripper

	jwtRefreshListeners             *connect.CallbackList[JwtRefreshListener]
	authLogoutListeners             *connect.CallbackList[AuthLogoutListener]
	authLogoutEventListeners        *connect.CallbackList[AuthLogoutEventListener]
	networkEndListeners             *connect.CallbackList[apiNetworkEndListener]
	teamPlanListeners               *connect.CallbackList[apiTeamPlanListener]
	clientRefreshIntegrityListeners *connect.CallbackList[ClientRefreshIntegrityListener]
	tokenManager                    *apiTokenManager
	networkRenewer                  *apiNetworkCredentialRenewer
	// SignOut's budgets; tests change them before signing out
	signOutSettings *apiSignOutSettings
	// the bounds of the paged list walks (api_list_page.go); tests change
	// them before reading
	listPageSettings *apiListPageSettings
	// the versioned registrations this API completed or has out
	// (api_client_registration.go)
	clientRegistrations *apiClientRegistrations
	// an account sign-in notice (AccountSignInRequired) still to be
	// dismissed, and the LocalState that keeps it across restarts (nil keeps
	// it in memory only); guarded by mutex
	accountSignInNoticePending bool
	accountSignInNoticeStore   *LocalState
	// the LocalState that keeps the other-plan notice the user closed
	// (local_state_other_plan.go); guarded by mutex
	closedOtherPlanNoticeStore *LocalState
	// where the purchases that are under way are kept (local_state_kept_purchases.go),
	// nil for nowhere; guarded by mutex
	keptPurchases keptPurchaseStore
	// the operations whose POSTs carry an idempotency key: one per call of a
	// keyed route, which the app makes for each action it starts; inside the
	// call, a request whose outcome is unknown is retried with the call's key
	// until its deadline (defaultApiIdempotentOperationSettings), when the
	// call fails with its outcome unknown (connect api_idempotency.go)
	idempotentOperationSettings *connect.IdempotentOperationSettings
	// the sign-ups whose answer was lost, kept to resume with their keys
	// (api_sign_up_resume.go)
	signUps *apiSignUps
	// the password of a sign-up that waits for its code
	// (api_sign_up_password.go)
	signUpPassword *apiSignUpPassword
	// the free trial that the server's limits refused (stripe_refused_start.go)
	stripeRefusedTrial stripeRefusedTrial
}

// The settings of the api's keyed operations (connect api_idempotency.go), a
// new instance on every call: connect's defaults, whose deadline is a minute.
// The server holds the claim of a key's first copy for a minute (server
// router/idempotency.go ClaimTimeout, which assumes the clients' one minute
// operation), so a keyed call waits out a first copy that runs long, rather
// than ending at the strategy's request budget (15 s) while it still runs,
// when the person's natural retry would run beside it. The deadline still ends
// before the server's shortest record of a key's answer (5 minutes). Each
// request of the operation keeps the strategy's request budget
// (RequestTimeout), as a plain request does.
func defaultApiIdempotentOperationSettings() *connect.IdempotentOperationSettings {
	return connect.DefaultIdempotentOperationSettings()
}

// Delivers at most one terminal result. Marking delivery before entering the
// foreign callback prevents its own panic from being mistaken for a request
// panic and invoking application code twice.
type terminalApiCallback[R any] struct {
	callback connect.ApiCallback[R]
	called   atomic.Bool
}

func (self *terminalApiCallback[R]) Result(result R, err error) {
	if !self.called.CompareAndSwap(false, true) {
		return
	}
	self.callback.Result(result, err)
}

var (
	errApiRequestFailed                  = errors.New("api request failed")
	errApiRequestReturnedWithoutCallback = errors.New("api request returned without a callback")
)

// Converts every synchronous exit without callback delivery into the same
// terminal error shape as marshal, transport, and decode failures.
func runApiRequest[R any](callback connect.ApiCallback[R], request func(connect.ApiCallback[R])) {
	terminalCallback := &terminalApiCallback[R]{callback: callback}
	defer func() {
		if recover() != nil {
			// Panic values are intentionally not logged or exposed. Authentication
			// request arguments and foreign callback failures may contain secrets.
			var empty R
			func() {
				defer func() { _ = recover() }()
				terminalCallback.Result(empty, errApiRequestFailed)
			}()
		}
	}()

	request(terminalCallback)
	var empty R
	terminalCallback.Result(empty, errApiRequestReturnedWithoutCallback)
}

func runAsyncApiRequest[R any](callback connect.ApiCallback[R], request func(connect.ApiCallback[R])) {
	go runApiRequest(callback, request)
}

type jwtRefreshListenerFunc func(string)

func (self jwtRefreshListenerFunc) JwtRefreshed(jwt string) {
	self(jwt)
}

type authLogoutListenerFunc func()

func (self authLogoutListenerFunc) AuthLogout() {
	self()
}

func newApi(
	ctx context.Context,
	clientStrategy *connect.ClientStrategy,
	apiUrl string,
) *Api {
	cancelCtx, cancel := context.WithCancel(ctx)

	api := &Api{
		ctx:            cancelCtx,
		cancel:         cancel,
		clientStrategy: clientStrategy,
		apiUrl:         apiUrl,
		log:            connect.DefaultLogger(),
		byJwtMonitor:   connect.NewMonitor(),
		httpPostRaw:    nil,
		httpGetRaw:     nil,

		jwtRefreshListeners:             connect.NewCallbackList[JwtRefreshListener](),
		authLogoutListeners:             connect.NewCallbackList[AuthLogoutListener](),
		authLogoutEventListeners:        connect.NewCallbackList[AuthLogoutEventListener](),
		networkEndListeners:             connect.NewCallbackList[apiNetworkEndListener](),
		teamPlanListeners:               connect.NewCallbackList[apiTeamPlanListener](),
		networkSessionsListeners:        connect.NewCallbackList[NetworkSessionsChangeListener](),
		accountSignInRequiredListeners:  connect.NewCallbackList[AccountSignInRequiredListener](),
		clientRefreshIntegrityListeners: connect.NewCallbackList[ClientRefreshIntegrityListener](),
		signOutSettings:                 defaultApiSignOutSettings(),
		listPageSettings:                defaultApiListPageSettings(),
		clientRegistrations:             newApiClientRegistrations(defaultApiClientRegistrationSettings()),
		idempotentOperationSettings:     defaultApiIdempotentOperationSettings(),
		signUps:                         newApiSignUps(DefaultSignUpResumeSettings()),
		signUpPassword:                  newApiSignUpPassword(defaultApiSignUpPasswordSettings()),
		balanceNews:                     newApiBalanceNews(),
	}
	// both workers read the same immutable schedule
	refreshSettings := defaultApiTokenRefreshSettings()
	api.tokenManager = newApiTokenManager(cancelCtx, api, refreshSettings)
	api.networkRenewer = newApiNetworkCredentialRenewer(cancelCtx, api, refreshSettings)
	return api
}

// newSession creates independently owned credential and refresh state while
// reusing this API's network strategy and request seams.
func (self *Api) newSession(ctx context.Context) *Api {
	return self.newSessionWithStrategy(ctx, self.clientStrategy)
}

// Hosted devices keep the immutable NetworkSpace metadata and API request
// seams, but give each credential session its own control dial/DoH owner.
// The session copies the transports, never this API's credential selection.
func (self *Api) newSessionWithStrategy(ctx context.Context, strategy *connect.ClientStrategy) *Api {
	session := newApi(ctx, strategy, self.apiUrl)
	session.linkHostName = self.linkHostName
	session.SetClientInfo(self.GetClientInfo())
	session.setMailLocale(self.getMailLocale())
	post := self.captureHttpPostInstallation()
	session.setHttpPostRawWithOrigin(post.raw, post.origin)
	session.setHttpGetRaw(self.transportHttpGetRaw())
	session.setHttpPostStreamRaw(self.transportHttpPostStreamRaw())
	return session
}

// NewApi creates a standalone SDK API using the caller-owned client strategy.
// The API owns the current JWT and its refresh worker; callers that install a
// renewable client JWT should register refresh/logout listeners and then call
// StartJwtRefresh. The worker shares the API lifetime and stops on Close.
//
//gomobile:noexport
func NewApi(ctx context.Context, clientStrategy *connect.ClientStrategy, apiUrl string) *Api {
	return newApi(ctx, clientStrategy, apiUrl)
}

// this gets attached to api calls that need it. A network credential (the
// network's sign-in token or an API key) is also the one the API keeps for the
// calls that administer the network after a device installs its client token;
// any other value clears that one. A token also ends the seedphrase sign-up
// that waits (api_sign_up_resume.go), so an app that signed up hands over the
// new network's token once it has the answer with the recovery phrase.
func (self *Api) SetByJwt(byJwt string) {
	self.authMutationLock.Lock()
	self.mutex.Lock()
	self.deviceAuthGeneration += 1
	changed := self.byJwt != byJwt
	self.setByJwtWithLock(byJwt)
	self.setLoginNetworkByJwtWithLock(byJwt)
	self.deviceAuthOwner = nil
	self.rejectedByJwt = ""
	self.newLoginWithLock(byJwt)
	tokenManager := self.tokenManager
	self.mutex.Unlock()
	self.authMutationLock.Unlock()

	if byJwt != "" {
		if storeErr := self.signUps.signedIn(byJwt); storeErr != nil {
			self.logger().Infof("[api]the ended sign-up was not removed from storage: %s\n", storeErr)
		}
	}
	if changed && tokenManager != nil {
		tokenManager.TokenChanged()
	}
	self.networkRenewer.credentialChanged()
	self.networkSessionsChanged(&NetworkSessionsRevision{})
	if byJwt != "" {
		// signed in, by whatever way: no sign-up waits for its code
		self.signUpPassword.drop()
	}
}

// clearByJwt clears the credential only when it is still the value owned by
// the closing caller. It prevents stale teardown from clearing a newer login
// installed concurrently on the same non-session API.
func (self *Api) clearByJwt(byJwt string) bool {
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if self.byJwt != byJwt {
		return false
	}
	self.setByJwtWithLock("")
	self.rejectedByJwt = ""
	self.deviceAuthOwner = nil
	self.deviceAuthGeneration += 1
	return true
}

// Installs the current credential and tells whoever follows the sign-in
// (byJwtChanged). Every write of byJwt is this one. Called with mutex held.
func (self *Api) setByJwtWithLock(byJwt string) {
	if self.byJwt == byJwt {
		return
	}
	self.byJwt = byJwt
	if self.byJwtMonitor != nil {
		self.byJwtMonitor.NotifyAll()
	}
}

// Closes once GetByJwt answers another credential: a sign-in, a sign-out or a
// refresh. Take it before the read it follows.
func (self *Api) byJwtChanged() <-chan struct{} {
	if self.byJwtMonitor == nil {
		return nil
	}
	return self.byJwtMonitor.NotifyChannel()
}

// GetByJwt is the current credential: the device's client token once a device
// starts. The network credential kept for admin calls is not returned.
func (self *Api) GetByJwt() string {
	self.mutex.Lock()
	defer self.mutex.Unlock()

	return self.byJwt
}

func (self *Api) setLog(log connect.Logger) {
	if log == nil {
		log = connect.DefaultLogger()
	}
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.log = log
}

func (self *Api) logger() connect.Logger {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.log
}

// A real refresh request supplies its captured auth generation as well as the
// token. Equal-byte explicit login is still a newer owner. The token-only form
// is retained for synchronous package-internal commit discriminators.
func (self *Api) setRefreshedByJwt(previousByJwt string, byJwt string, expectedGeneration ...uint64) bool {
	self.authMutationLock.Lock()
	self.mutex.Lock()
	if self.byJwt != previousByJwt ||
		(0 < len(expectedGeneration) && self.deviceAuthGeneration != expectedGeneration[0]) {
		self.mutex.Unlock()
		self.authMutationLock.Unlock()
		return false
	}
	self.setByJwtWithLock(byJwt)
	if self.clientSignIn.byJwt == previousByJwt {
		self.keepClientSignInWithLock(self.clientSignIn.store, byJwt)
	}
	self.rejectedByJwt = ""
	self.deviceAuthGeneration += 1
	self.mutex.Unlock()
	self.authMutationLock.Unlock()

	for _, listener := range self.jwtRefreshListeners.Get() {
		listener := listener
		connect.HandleError(func() {
			listener.JwtRefreshed(byJwt)
		})
	}
	return true
}

// Clears only the request's current token/generation. Rejection listeners own
// persistence/UI/process policy and run after every auth lock is released.
// The rejected session signs out, so its network credential goes with it.
// The cause (confirmedRejectionCause, or "" for a refusal in a result) is
// recorded only for the current credential, before the listeners run. While the
// sign-in's rejection is held back (api_sign_in_hold.go) it answers true, and the
// end of the hold does it.
func (self *Api) rejectByJwt(rejectedByJwt string, cause string, expectedGeneration ...uint64) bool {
	if self.signInHold.keeps(&self.signInHold.client, func() { self.rejectByJwt(rejectedByJwt, cause, expectedGeneration...) }) {
		return true
	}
	self.authMutationLock.Lock()
	self.mutex.Lock()
	if self.byJwt != rejectedByJwt ||
		(0 < len(expectedGeneration) && self.deviceAuthGeneration != expectedGeneration[0]) {
		self.mutex.Unlock()
		self.authMutationLock.Unlock()
		return false
	}
	self.setByJwtWithLock("")
	self.endClientSignInWithLock()
	self.networkByJwt = ""
	self.networkByJwtStore = nil
	self.networkByJwtSessionOnly = false
	self.networkCredentialChangedWithLock()
	self.rejectedByJwt = rejectedByJwt
	self.authLogoutCause = self.trustedRejectionCauseWithLock(rejectedByJwt, cause)
	self.noteSignInRejectionWithLock(self.authLogoutCause)
	self.deviceAuthGeneration += 1
	self.authLogoutGeneration = self.deviceAuthGeneration
	logoutGeneration, logoutCause := self.authLogoutGeneration, self.authLogoutCause
	self.mutex.Unlock()
	self.authMutationLock.Unlock()
	self.networkRenewer.credentialChanged()

	for _, listener := range self.authLogoutListeners.Get() {
		listener := listener
		connect.HandleError(listener.AuthLogout)
	}
	self.authLogoutEvent(logoutGeneration, logoutCause)
	return true
}

// AddJwtRefreshListener observes successfully installed refreshed JWTs. The
// callback runs after Api.GetByJwt has begun returning the new value.
//
//gomobile:noexport
func (self *Api) AddJwtRefreshListener(listener JwtRefreshListener) Sub {
	callbackId := self.jwtRefreshListeners.Add(listener)
	return newSub(func() {
		self.jwtRefreshListeners.Remove(callbackId)
	})
}

// AddAuthLogoutListener observes a confirmed server rejection of the current
// client JWT. Transport failures and non-401 server failures never fire it.
// This compatibility callback has no immutable origin. Applications that
// defer cleanup or can accept another login use AddAuthLogoutEventListener.
//
//gomobile:noexport
func (self *Api) AddAuthLogoutListener(listener AuthLogoutListener) Sub {
	callbackId := self.authLogoutListeners.Add(listener)
	return newSub(func() {
		self.authLogoutListeners.Remove(callbackId)
	})
}

// Idempotently enables the API-owned refresh worker. Network login JWTs are
// not refreshable and remain dormant; a client JWT containing client_id and
// device_id is validated/refreshed immediately, and then each token at a point
// drawn between 40% and 50% of its lifetime (apiTokenRefreshSettings).
//
//gomobile:noexport
func (self *Api) StartJwtRefresh() {
	self.tokenManager.Start()
}

// RequestJwtRefresh asks the API worker to refresh the current client JWT as
// soon as possible. The request is level-triggered and cannot be lost behind
// an in-flight refresh.
//
//gomobile:noexport
func (self *Api) RequestJwtRefresh() {
	self.tokenManager.RefreshToken()
}

// remoteTransportAvailable retries a refresh only when an earlier attempt is
// still outstanding. DeviceRemote calls this after publishing a usable RPC
// service, never merely after configuring or dialing one.
func (self *Api) remoteTransportAvailable() {
	self.tokenManager.transportAvailable()
	self.networkRenewer.transportAvailable()
}

// Records the built-in strategy even when a session copies its legacy closure.
// The zero value describes an opaque POST transport.
type apiHttpPostOrigin struct {
	builtIn  bool
	strategy *connect.ClientStrategy
}

// A capture pins the callable and its provenance to one API publication.
type apiHttpPostInstallation struct {
	api        *Api
	generation uint64
	owner      *deviceAuthPublicationGate
	raw        connect.HttpPostRawFunction
	origin     apiHttpPostOrigin
}

// Replaces the installed transport, with nil returning to the API's own default.
func (self *Api) setHttpPostRaw(httpPostRaw connect.HttpPostRawFunction) {
	self.setHttpPostRawWithOrigin(httpPostRaw, apiHttpPostOrigin{})
}

// Publishes an unowned binding, including a new session's copy of a transport.
func (self *Api) setHttpPostRawWithOrigin(httpPostRaw connect.HttpPostRawFunction, origin apiHttpPostOrigin) {
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.installHttpPostRawWithLock(httpPostRaw, nil, origin)
}

// Advances the installation on every publication. Both API locks are held.
func (self *Api) installHttpPostRawWithLock(httpPostRaw connect.HttpPostRawFunction, owner *deviceAuthPublicationGate, origin apiHttpPostOrigin) {
	self.httpPostRaw = httpPostRaw
	self.httpPostRawOwner = owner
	self.httpPostRawOrigin = origin
	self.httpPostRawGeneration++
}

// Snapshots the binding for legacy dispatch or for copying into a new session.
func (self *Api) captureHttpPostInstallation() apiHttpPostInstallation {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.captureHttpPostInstallationWithLock()
}

// Reads the transport together with other scope facts under the API mutex.
func (self *Api) captureHttpPostInstallationWithLock() apiHttpPostInstallation {
	installation := apiHttpPostInstallation{
		api:        self,
		generation: self.httpPostRawGeneration,
		owner:      self.httpPostRawOwner,
		raw:        self.httpPostRaw,
		origin:     self.httpPostRawOrigin,
	}
	if installation.raw == nil {
		strategy := self.clientStrategy
		installation.raw = func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
			return connect.HttpPostWithStrategyRaw(ctx, strategy, requestUrl, requestBodyBytes, byJwt)
		}
		// A remote publication with no callable still uses the legacy fallback.
		// Only an unowned default has built-in provenance.
		if installation.owner == nil {
			installation.origin = apiHttpPostOrigin{builtIn: true, strategy: strategy}
		}
	}
	return installation
}

// Checks this API's exact publication under its mutex. The caller checks the
// API lifetime and the rest of the request scope separately.
func (self *Api) httpPostInstallationCurrentWithLock(installation apiHttpPostInstallation) bool {
	return installation.api == self && installation.generation == self.httpPostRawGeneration &&
		installation.owner == self.httpPostRawOwner
}

// Resolves the ordinary POST route before credential selection.
func (self *Api) transportHttpPostRaw() connect.HttpPostRawFunction {
	return self.captureHttpPostInstallation().raw
}

func (self *Api) setHttpGetRaw(httpGetRaw connect.HttpGetRawFunction) {
	self.authMutationLock.Lock()
	defer self.authMutationLock.Unlock()
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.installHttpGetRawWithLock(httpGetRaw, nil)
}

// Publishes a GET binding, including a return to the default transport. Both API locks are held.
func (self *Api) installHttpGetRawWithLock(httpGetRaw connect.HttpGetRawFunction, owner *deviceAuthPublicationGate) {
	self.httpGetRaw = httpGetRaw
	self.httpGetRawOwner = owner
	self.httpGetRawGeneration++
}

// transportHttpGetRaw is the installed GET transport, without the credential
// selection of getHttpGetRaw.
func (self *Api) transportHttpGetRaw() connect.HttpGetRawFunction {
	self.mutex.Lock()
	defer self.mutex.Unlock()

	if self.httpGetRaw != nil {
		return self.httpGetRaw
	}

	return func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		return connect.HttpGetWithStrategyRaw(ctx, self.clientStrategy, requestUrl, byJwt)
	}
}

// transportHttpPostStreamRaw is the installed streaming POST transport, without
// the credential selection of getHttpPostStreamRaw.
func (self *Api) transportHttpPostStreamRaw() connect.HttpPostStreamRawFunction {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	if self.httpPostStreamRaw != nil {
		return self.httpPostStreamRaw
	}

	return func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
		return connect.HttpPostStreamWithStrategyRaw(ctx, requestUrl, body, byJwt)
	}
}

func (self *Api) setHttpPostStreamRaw(httpPostStreamRaw connect.HttpPostStreamRawFunction) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	self.httpPostStreamRaw = httpPostStreamRaw
	self.httpPostStreamRawOwner = nil
}

// Requests cancellation without joining the refresh worker. This remains safe
// from refresh/logout callbacks, which must not join their own worker.
func (self *Api) Close() {
	self.signUpPassword.drop()
	self.cancel()
}

// Joins the API-owned refresh and renewal workers after cancellation.
// External owners use this before releasing a shared strategy; callbacks must
// use Close instead.
//
//gomobile:noexport
func (self *Api) CloseAndWait(ctx context.Context) error {
	self.Close()
	for _, done := range []<-chan struct{}{self.tokenManager.done, self.networkRenewer.doneChannel()} {
		select {
		case <-done:
			continue
		default:
		}
		select {
		case <-done:
		case <-ctx.Done():
			select {
			case <-done:
			default:
				return ctx.Err()
			}
		}
	}
	return nil
}

// ApiError represents a generic error response from the API
// with a message field. This is used across multiple API result types.
type ApiError struct {
	// SessionErrorCodeLimitReached on a route that creates a session
	// (api_session_limit.go); a route's own codes where it documents them;
	// else empty
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	// Account deletion's last_team_owner names the Team to hand over, and
	// last_team_idp_owner the Team whose IdP no other Owner has signed in
	// through, which another Owner alone does not help: show its message alone.
	TeamNetworkId   string `json:"team_network_id,omitempty"`
	TeamNetworkName string `json:"team_network_name,omitempty"`
}

type AuthLoginCallback connect.ApiCallback[*AuthLoginResult]

type AuthLoginArgs struct {
	UserAuth    string          `json:"user_auth,omitempty"`
	AuthJwtType string          `json:"auth_jwt_type,omitempty"`
	AuthJwt     string          `json:"auth_jwt,omitempty"`
	WalletAuth  *WalletAuthArgs `json:"wallet_auth,omitempty"`
	Seedphrase  string          `json:"seedphrase,omitempty"`
	// ask the server to answer a coded refusal (a wallet signature from
	// another account, WalletAuthErrorCodeSignatureMismatch) in the result
	// `Error` instead of an HTTP 401 error, so the apps can read the code
	ResultErrors bool `json:"result_errors,omitempty"`
	// TimeZone is the device's IANA zone and Locales its languages, most
	// preferred first: the campaign emails are placed in the reader's day and
	// written in their language from them. Left empty, the api fills both
	// from SetMailLocale.
	TimeZone string      `json:"time_zone,omitempty"`
	Locales  *StringList `json:"locales,omitempty"`
}

// The `Code` of a wallet sign-in, network create or add-auth refusal for a
// well-formed signature that does not verify for the wallet address over the
// challenge: with manual entry (TAO.com) the wallet signed with another account
// than the address entered. The server cannot name that account. The same
// value as SnErrorCodeSignatureMismatch.
const WalletAuthErrorCodeSignatureMismatch = "signature_mismatch"

type WalletAuthArgs struct {
	PublicKey  string `json:"wallet_address,omitempty"`
	Signature  string `json:"wallet_signature,omitempty"`
	Message    string `json:"wallet_message,omitempty"`
	Blockchain string `json:"blockchain,omitempty"`
	// Nonce is the legacy /auth/wallet-nonce anti-replay token, echoed as
	// `wallet_nonce`. Deprecated and inert on the server: replay protection
	// now comes from the /auth/wallet-challenge message that Message carries
	// verbatim (AuthWalletChallenge). New callers leave it empty.
	Nonce string `json:"wallet_nonce,omitempty"`
}

// `model.AuthLoginResult`
type AuthLoginResult struct {
	UserName string `json:"user_name,omitempty"`
	// For a new account signing in with X: the network name the sign-up's
	// name field starts with, the X handle or the closest free name to it
	// (server model). "" otherwise, and from an api before 2026-12-06.
	NetworkName string                  `json:"network_name,omitempty"`
	UserAuth    string                  `json:"user_auth,omitempty"`
	AuthAllowed *StringList             `json:"auth_allowed,omitempty"`
	Error       *AuthLoginResultError   `json:"error,omitempty"`
	Network     *AuthLoginResultNetwork `json:"network,omitempty"`
	WalletAuth  *WalletAuthArgs         `json:"wallet_auth,omitempty"`
}

// `model.AuthLoginResultError`
type AuthLoginResultError struct {
	SuggestedUserAuth string `json:"suggested_user_auth,omitempty"`
	// WalletAuthErrorCodeSignatureMismatch (with `ResultErrors`),
	// SessionErrorCodeLimitReached (api_session_limit.go),
	// TeamSsoRequiredErrorCode (api_team_sign_in.go), else ""
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// `model.AuthLoginResultNetwork`
type AuthLoginResultNetwork struct {
	ByJwt string `json:"by_jwt"`
}

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, which mints no second session. A user who tries
// again calls again, with a new key.
func (self *Api) AuthLogin(authLogin *AuthLoginArgs, callback AuthLoginCallback) {
	noteCantReachSignIn()
	authLogin = self.authLoginArgsWithMailLocale(authLogin)
	var requestArgs any = authLogin
	if authLogin != nil {
		requestArgs = withSignInSecret(authLogin, authLogin.AuthJwt)
	}
	if authLogin != nil && authLogin.UserAuth != "" && callback != nil {
		originalCallback := callback
		callback = connect.NewApiCallback(func(result *AuthLoginResult, err error) {
			// Diagnostics cannot replace the original callback or expose its payload.
			func() {
				defer func() { _ = recover() }()
				self.logger().Infof("[auth-discovery]callback category=%s\n", authDiscoveryResultCategory(result, err))
			}()
			originalCallback.Result(result, err)
		})
	}
	runAsyncApiRequest[*AuthLoginResult](callback, func(callback connect.ApiCallback[*AuthLoginResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			// the key sits under the refusal reader, so it sees the
			// transport's own outcome
			self.ownSignInHttpPostRaw(connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw())),
			fmt.Sprintf("%s/auth/login", self.apiUrl),
			requestArgs,
			self.GetByJwt(),
			&AuthLoginResult{},
			callback,
		)
	})
}

type AuthWalletChallengeCallback connect.ApiCallback[*AuthWalletChallengeResult]

type AuthWalletChallengeArgs struct {
	WalletAddress string     `json:"wallet_address,omitempty"`
	Blockchain    Blockchain `json:"blockchain,omitempty"`
	// Purpose "connect" (BittensorWalletPurposeConnect) asks for a subnet
	// payout wallet challenge (POST /sn/wallet) and "add"
	// (BittensorWalletPurposeAdd, for a wallet of any chain) for adding the
	// wallet as a sign-in (POST /auth/add-auth). The server issues each only to
	// the network whose credential the request carries, and those routes take
	// no other. Every other purpose, or none, gets a sign-in challenge, which
	// neither route takes, and neither of those challenges signs anyone in.
	Purpose string `json:"purpose,omitempty"`
}

// `model.WalletAuthChallengeResult`
type AuthWalletChallengeResult struct {
	Challenge       string    `json:"challenge,omitempty"`
	Timestamp       int64     `json:"timestamp,omitempty"`
	ExpiresIn       int64     `json:"expires_in,omitempty"`
	MessageTemplate string    `json:"message_template,omitempty"`
	Error           *ApiError `json:"error,omitempty"`
}

// AuthWalletChallenge requests a challenge message for a wallet to sign — the
// first step of wallet sign-in (POST /auth/wallet-challenge, unauthenticated).
// The wallet signs the returned message_template and the signature is passed to
// AuthLogin via WalletAuthArgs. Used by the apple + solana mobile wallet flow.
func (self *Api) AuthWalletChallenge(authWalletChallenge *AuthWalletChallengeArgs, callback AuthWalletChallengeCallback) {
	noteCantReachSignIn()
	runAsyncApiRequest[*AuthWalletChallengeResult](callback, func(callback connect.ApiCallback[*AuthWalletChallengeResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/auth/wallet-challenge", self.apiUrl),
			authWalletChallenge,
			self.GetByJwt(),
			&AuthWalletChallengeResult{},
			callback,
		)
	})
}

// AuthWalletChallengeSyncWithContext is the blocking form, for CLI callers
// that fetch a challenge to sign locally (the miner's `provider wallet set`).
// The route is public for a sign-in challenge; a payout wallet or add
// challenge (purpose "connect" or "add") needs the network's credential, so
// set it first.
//
//gomobile:noexport
func (self *Api) AuthWalletChallengeSyncWithContext(ctx context.Context, args *AuthWalletChallengeArgs) (*AuthWalletChallengeResult, error) {
	noteCantReachSignIn()
	return connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/auth/wallet-challenge", self.apiUrl),
		args,
		self.GetByJwt(),
		&AuthWalletChallengeResult{},
		connect.NewNoopApiCallback[*AuthWalletChallengeResult](),
	)
}

//gomobile:noexport
func (self *Api) AuthWalletChallengeSync(args *AuthWalletChallengeArgs) (*AuthWalletChallengeResult, error) {
	return self.AuthWalletChallengeSyncWithContext(self.ctx, args)
}

type AuthLoginWithPasswordCallback connect.ApiCallback[*AuthLoginWithPasswordResult]

type AuthLoginWithPasswordArgs struct {
	UserAuth         string `json:"user_auth"`
	Password         string `json:"password"`
	VerifyOtpNumeric bool   `json:"verify_otp_numeric,omitempty"`
	// TimeZone is the device's IANA zone and Locales its languages, most
	// preferred first: the campaign emails are placed in the reader's day and
	// written in their language from them. Left empty, the api fills both
	// from SetMailLocale.
	TimeZone string      `json:"time_zone,omitempty"`
	Locales  *StringList `json:"locales,omitempty"`
}

type AuthLoginWithPasswordResult struct {
	VerificationRequired *AuthLoginWithPasswordResultVerification `json:"verification_required,omitempty"`
	Network              *AuthLoginWithPasswordResultNetwork      `json:"network,omitempty"`
	Error                *ApiError                                `json:"error,omitempty"`
}

type AuthLoginWithPasswordResultVerification struct {
	UserAuth string `json:"user_auth"`
	// set when the server did not send a code; the verify screen must not
	// say a code was sent
	SendError *AuthVerifySendError `json:"send_error,omitempty"`
}

type AuthLoginWithPasswordResultNetwork struct {
	ByJwt       string `json:"by_jwt,omitempty"`
	NetworkName string `json:"name,omitempty"`
}

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, which starts no second session and mails an
// unverified account no second code. The key sits under the session cap
// reader, so it sees the transport's own outcome. A user who signs in again
// calls again, with a new key.
func (self *Api) AuthLoginWithPassword(authLoginWithPassword *AuthLoginWithPasswordArgs, callback AuthLoginWithPasswordCallback) {
	noteCantReachSignIn()
	authLoginWithPassword = self.authLoginWithPasswordArgsWithMailLocale(authLoginWithPassword)
	signUpGeneration := self.signUpPassword.begin()
	runAsyncApiRequest[*AuthLoginWithPasswordResult](callback, func(callback connect.ApiCallback[*AuthLoginWithPasswordResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.ownSignInHttpPostRaw(connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw())),
			fmt.Sprintf("%s/auth/login-with-password", self.apiUrl),
			authLoginWithPassword,
			self.GetByJwt(),
			&AuthLoginWithPasswordResult{},
			connect.NewApiCallback[*AuthLoginWithPasswordResult](func(result *AuthLoginWithPasswordResult, err error) {
				self.notePasswordSignInAnswer(signUpGeneration, authLoginWithPassword, result, err)
				callback.Result(result, err)
			}),
		)
	})
}

// One call is one operation, as AuthLoginWithPassword's.
//
//gomobile:noexport
func (self *Api) AuthLoginWithPasswordSyncWithContext(ctx context.Context, args *AuthLoginWithPasswordArgs) (*AuthLoginWithPasswordResult, error) {
	noteCantReachSignIn()
	args = self.authLoginWithPasswordArgsWithMailLocale(args)
	signUpGeneration := self.signUpPassword.begin()
	result, err := connect.HttpPostWithRawFunction(
		ctx,
		self.ownSignInHttpPostRaw(connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw())),
		fmt.Sprintf("%s/auth/login-with-password", self.apiUrl),
		args,
		self.GetByJwt(),
		&AuthLoginWithPasswordResult{},
		connect.NewNoopApiCallback[*AuthLoginWithPasswordResult](),
	)
	self.notePasswordSignInAnswer(signUpGeneration, args, result, err)
	return result, err
}

type AuthVerifyCallback connect.ApiCallback[*AuthVerifyResult]

type AuthVerifyArgs struct {
	UserAuth   string `json:"user_auth"`
	VerifyCode string `json:"verify_code"`
	// TimeZone is the device's IANA zone and Locales its languages, most
	// preferred first: the campaign emails are placed in the reader's day and
	// written in their language from them. Left empty, the api fills both
	// from SetMailLocale.
	TimeZone string      `json:"time_zone,omitempty"`
	Locales  *StringList `json:"locales,omitempty"`
	// Password is the one chosen at the sign-up this code completes. Left
	// empty, as every app leaves it, the api sends the one of the sign-up or
	// the password sign-in that asked for this code (api_sign_up_password.go).
	Password string `json:"password,omitempty"`
}

type AuthVerifyResult struct {
	Network *AuthVerifyResultNetwork `json:"network,omitempty"`
	Error   *ApiError                `json:"error,omitempty"`
	// PasswordRetired is set when the verification ended the password the
	// account was signed up with. The app says, once it is signed in, that a
	// new one has to be set.
	PasswordRetired bool `json:"password_retired,omitempty"`
}

type AuthVerifyResultNetwork struct {
	ByJwt string `json:"by_jwt"`
}

func (self *Api) AuthVerify(authVerify *AuthVerifyArgs, callback AuthVerifyCallback) {
	noteCantReachSignIn()
	authVerify = self.authVerifyArgsWithSignUpPassword(self.authVerifyArgsWithMailLocale(authVerify))
	runAsyncApiRequest[*AuthVerifyResult](callback, func(callback connect.ApiCallback[*AuthVerifyResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.ownSignInHttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/auth/verify", self.apiUrl),
			authVerify,
			self.GetByJwt(),
			&AuthVerifyResult{},
			connect.NewApiCallback[*AuthVerifyResult](func(result *AuthVerifyResult, err error) {
				self.noteVerifyAnswer(result, err)
				callback.Result(result, err)
			}),
		)
	})
}

type AuthPasswordResetCallback connect.ApiCallback[*AuthPasswordResetResult]

type AuthPasswordResetArgs struct {
	UserAuth string `json:"user_auth"`
	// ask the server to answer a rate limit or a failed send in the result
	// `Error` instead of an HTTP 429 / 502 error, so the retry time is known
	ResultErrors bool `json:"result_errors,omitempty"`
}

type AuthPasswordResetResult struct {
	UserAuth string `json:"user_auth"`
	// set when no reset code was sent (requires `ResultErrors`). Uses the
	// verify send error codes.
	Error *AuthVerifySendError `json:"error,omitempty"`
}

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, which mails no second code and does not void the
// code the first request mailed. Every request asks for a code the server did
// not send as a coded refusal (`result_errors`), which the server keeps for
// the key, so a retry after a lost answer gets it instead of sending again;
// without it the server answers a failed send 502, which it does not keep
// (owner decision, 2026-12-11). A caller that set `ResultErrors` gets the
// refusal in the result's `Error`; for any other caller the call returns it
// as its error, a *connect.AuthVerifySendError, as the 429 or 502 was before.
// A user who asks again calls again, with a new key.
func (self *Api) AuthPasswordReset(authPasswordReset *AuthPasswordResetArgs, callback AuthPasswordResetCallback) {
	noteCantReachSignIn()
	runAsyncApiRequest[*AuthPasswordResetResult](callback, func(callback connect.ApiCallback[*AuthPasswordResetResult]) {
		args := AuthPasswordResetArgs{}
		if authPasswordReset != nil {
			args = *authPasswordReset
		}
		resultErrors := args.ResultErrors
		args.ResultErrors = true
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/auth/password-reset", self.apiUrl),
			&args,
			self.GetByJwt(),
			&AuthPasswordResetResult{},
			connect.NewApiCallback(func(result *AuthPasswordResetResult, err error) {
				if err == nil && result.Error != nil && !resultErrors {
					callback.Result(nil, authVerifySendRefusal(result.Error))
					return
				}
				callback.Result(result, err)
			}),
		)
	})
}

type AuthVerifySendCallback connect.ApiCallback[*AuthVerifySendResult]

type AuthVerifySendArgs struct {
	UserAuth   string `json:"user_auth"`
	UseNumeric bool   `json:"use_numeric,omitempty"`
	// ask the server to answer a rate limit or a failed send in the result
	// `Error` instead of an HTTP 429 / 502 error, so the retry time is known
	ResultErrors bool `json:"result_errors,omitempty"`
}

type AuthVerifySendResult struct {
	UserAuth string `json:"user_auth"`
	// set when no code was sent (requires `ResultErrors`)
	Error *AuthVerifySendError `json:"error,omitempty"`
}

// Stable codes for a verification code the server did not send.
const (
	AuthVerifySendErrorCodeSendFailed  = "verify_send_failed"
	AuthVerifySendErrorCodeRateLimited = "verify_rate_limited"
)

// Why the server did not send a verification code. Apps localize on `Code`
// and fall back to `Message`.
type AuthVerifySendError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// seconds until a new code can be requested; zero when not known
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
}

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, which mails no second code and does not void the
// code the first request mailed. Every request asks for a code the server did
// not send as a coded refusal (`result_errors`), as AuthPasswordReset does: a
// caller that set `ResultErrors` gets it in the result's `Error`, any other
// caller as the call's error. A user who asks again calls again, with a new
// key.
func (self *Api) AuthVerifySend(authVerifySend *AuthVerifySendArgs, callback AuthVerifySendCallback) {
	noteCantReachSignIn()
	runAsyncApiRequest[*AuthVerifySendResult](callback, func(callback connect.ApiCallback[*AuthVerifySendResult]) {
		args := AuthVerifySendArgs{}
		if authVerifySend != nil {
			args = *authVerifySend
		}
		resultErrors := args.ResultErrors
		args.ResultErrors = true
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/auth/verify-send", self.apiUrl),
			&args,
			self.GetByJwt(),
			&AuthVerifySendResult{},
			connect.NewApiCallback(func(result *AuthVerifySendResult, err error) {
				if err == nil && result.Error != nil && !resultErrors {
					callback.Result(nil, authVerifySendRefusal(result.Error))
					return
				}
				callback.Result(result, err)
			}),
		)
	})
}

// A code the server did not send as an error, for a caller that did not ask
// for it in the result (`ResultErrors`).
func authVerifySendRefusal(sendError *AuthVerifySendError) error {
	return &connect.AuthVerifySendError{
		Code:              sendError.Code,
		Message:           sendError.Message,
		RetryAfterSeconds: sendError.RetryAfterSeconds,
	}
}

type NetworkCheckCallback connect.ApiCallback[*NetworkCheckResult]

type NetworkCheckArgs struct {
	NetworkName string `json:"network_name"`
}

type NetworkCheckResult struct {
	Available bool `json:"available"`
}

func (self *Api) NetworkCheck(networkCheck *NetworkCheckArgs, callback NetworkCheckCallback) {
	runAsyncApiRequest[*NetworkCheckResult](callback, func(callback connect.ApiCallback[*NetworkCheckResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/auth/network-check", self.apiUrl),
			networkCheck,
			self.GetByJwt(),
			&NetworkCheckResult{},
			callback,
		)
	})
}

/**
 * Network Create
 */

type NetworkCreateCallback connect.ApiCallback[*NetworkCreateResult]

type NetworkCreateArgs struct {
	UserName    string `json:"user_name,omitempty"`
	UserAuth    string `json:"user_auth,omitempty"`
	AuthJwt     string `json:"auth_jwt,omitempty"`
	AuthJwtType string `json:"auth_jwt_type,omitempty"`
	Password    string `json:"password,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
	Terms       bool   `json:"terms"`
	// GuestMode is not read by the server (guest networks are no longer
	// created by /auth/network-create); it is kept because the Android and
	// Apple sign-up flows still set it, and the server ignores unknown fields.
	GuestMode        bool   `json:"guest_mode"`
	VerifyOtpNumeric bool   `json:"verify_use_numeric,omitempty"`
	ReferralCode     string `json:"referral_code,omitempty"`
	// BalanceCode is a transfer balance code redeemed into the new network as
	// part of sign-up (the same secret RedeemBalanceCode takes).
	BalanceCode string          `json:"balance_code,omitempty"`
	WalletAuth  *WalletAuthArgs `json:"wallet_auth,omitempty"`
	// ProductUpdatesOptOut is the sign-up form's "Periodic product updates"
	// line UNTICKED. The wire field is product_updates (see MarshalJSON in
	// onboarding_api.go): false here sends product_updates true, so the zero
	// value keeps the preference on, as the form ships.
	ProductUpdatesOptOut bool `json:"-"`
	// ask the server to answer a coded refusal (a wallet signature from
	// another account, WalletAuthErrorCodeSignatureMismatch) with the result
	// as the body of its HTTP 401, which NetworkCreate reads as the result, so
	// the apps can read the code in `Error`. The status stays a refusal: the
	// server's signup monitor counts every 2xx create as a created network.
	ResultErrors bool `json:"result_errors,omitempty"`
	// TimeZone is the device's IANA zone and Locales its languages, most
	// preferred first: the campaign emails are placed in the reader's day and
	// written in their language from them. Left empty, the api fills both
	// from SetMailLocale.
	TimeZone string      `json:"time_zone,omitempty"`
	Locales  *StringList `json:"locales,omitempty"`
	// where the sign-up came from (acquisition.go): on Android, the Play
	// install referrer's campaign labels (ParsePlayInstallReferrer). Sent
	// normalized to the allowlist; nil, or nothing allowlisted, sends none.
	Acquisition *NetworkAcquisition `json:"acquisition,omitempty"`
}

type NetworkCreateResult struct {
	Network              *NetworkCreateResultNetwork      `json:"network,omitempty"`
	UserAuth             string                           `json:"user_auth,omitempty"`
	Seedphrase           string                           `json:"seedphrase,omitempty"`
	VerificationRequired *NetworkCreateResultVerification `json:"verification_required,omitempty"`
	Error                *NetworkCreateResultError        `json:"error,omitempty"`
	// IsPro is true when the new network was created with the Pro
	// entitlement (e.g. from a Pro balance code)
	IsPro bool `json:"is_pro,omitempty"`
}

type NetworkCreateResultNetwork struct {
	ByJwt       string `json:"by_jwt,omitempty"`
	NetworkId   *Id    `json:"network_id,omitempty"`
	NetworkName string `json:"network_name,omitempty"`
	IsPro       bool   `json:"is_pro,omitempty"`
}

type NetworkCreateResultVerification struct {
	UserAuth string `json:"user_auth"`
	// set when the server did not send a code; the verify screen must not
	// say a code was sent
	SendError *AuthVerifySendError `json:"send_error,omitempty"`
}

type NetworkCreateResultError struct {
	// WalletAuthErrorCodeSignatureMismatch (with `ResultErrors`, from the body
	// of the refusal's 401), SessionErrorCodeLimitReached
	// (api_session_limit.go), else ""
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

// A request whose answer is lost is retried with the sign-up's idempotency
// key, and is answered with the network the first request created, its token
// and a seedphrase sign-up's phrase included, rather than making a second
// network for a seedphrase sign-up, which loses the first phrase with its
// answer, or refusing any other sign-up's retry because the name or the
// account is taken. A sign-up whose outcome is still unknown when the call
// ends keeps its key until a definitive answer, and a seedphrase sign-up
// until SetByJwt takes its network's token (api_sign_up_resume.go): the next
// call for the same sign-up sends the first request again with it, a
// seedphrase sign-up's after a restart too, and is answered with what the
// first request did. A different sign-up, or one past its wait, gets a new
// key.
func (self *Api) NetworkCreate(networkCreate *NetworkCreateArgs, callback NetworkCreateCallback) {
	noteCantReachSignIn()
	networkCreate = networkCreateArgsWithNormalAcquisition(self.networkCreateArgsWithMailLocale(networkCreate))
	signUpGeneration := self.signUpPassword.begin()
	runAsyncApiRequest[*NetworkCreateResult](callback, func(callback connect.ApiCallback[*NetworkCreateResult]) {
		operation := connect.NewIdempotentOperation(self.idempotentOperationSettings)
		byJwt := self.GetByJwt()
		signUp, signUpArgs, storeErr := self.signUps.begin(networkCreate, operation.Key(), byJwt)
		if storeErr != nil {
			self.logger().Infof("[api]the sign-up was not saved to resume after a restart: %s\n", storeErr)
		}
		// the key sits under the refusal readers, so it sees the transport's
		// own outcome; every request carries the sign-up's key
		httpPostRaw := sessionLimitRefusalHttpPostRaw(operation.HttpPostRaw(signUp.httpPostRaw(self.getHttpPostRaw())))
		var requestArgs any = signUpArgs
		if signUpArgs != nil {
			requestArgs = withSignInSecret(signUpArgs, signUpArgs.AuthJwt)
		}
		if signUpArgs != nil && signUpArgs.ResultErrors {
			// a coded refusal keeps its 401, with the result as the body
			httpPostRaw = codedRefusalResult(httpPostRaw)
		}
		connect.HttpPostWithRawFunction(
			self.ctx,
			httpPostRaw,
			fmt.Sprintf("%s/auth/network-create", self.apiUrl),
			requestArgs,
			byJwt,
			&NetworkCreateResult{},
			connect.NewApiCallback[*NetworkCreateResult](func(result *NetworkCreateResult, err error) {
				// a definitive answer ends the sign-up before the app hears it,
				// but for a seedphrase sign-up's network (SetByJwt)
				if storeErr := self.signUps.end(signUp, result, err); storeErr != nil {
					self.logger().Infof("[api]the ended sign-up was not removed from storage: %s\n", storeErr)
				}
				self.noteNetworkCreateAnswer(signUpGeneration, networkCreate, result, err)
				callback.Result(result, err)
			}),
		)
	})
}

// Wraps a raw POST so that a refusal the server sent as its 4xx status with the
// result as the JSON body (network create's coded refusal, for a request with
// `ResultErrors`) answers with that body, and the caller reads `Error.Code` in
// the result. Every other failure, and a refusal body without a code, stays an
// error.
func codedRefusalResult(httpPostRaw connect.HttpPostRawFunction) connect.HttpPostRawFunction {
	return func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
		bodyBytes, err := httpPostRaw(ctx, requestUrl, requestBodyBytes, byJwt)
		var statusErr *connect.HttpStatusError
		if err == nil || !errors.As(err, &statusErr) || statusErr.StatusCode/100 != 4 {
			return bodyBytes, err
		}
		var refusal struct {
			Error *struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(statusErr.Body, &refusal) != nil || refusal.Error == nil || refusal.Error.Code == "" {
			return bodyBytes, err
		}
		return statusErr.Body, nil
	}
}

type AuthNetworkClientCallback connect.ApiCallback[*AuthNetworkClientResult]

type AuthNetworkClientArgs struct {
	ClientId       *Id `json:"client_id,omitempty"`
	SourceClientId *Id `json:"source_client_id,omitempty"`
	// note the field is named DeviceDescription and not Description because a
	// `description` objc property collides with NSObject.description in the
	// gomobile bindings (a property attribute mismatch error). The json name is
	// unchanged.
	DeviceDescription string `json:"description"`
	DeviceSpec        string `json:"device_spec"`

	// Roles and Principal are the identity roles and principal assigned to
	// the client at creation, immutable after. Only a network-level session
	// may set them; when omitted the session's own roles and principal (e.g.
	// from an auth code) are inherited. The values have no meaning to the
	// network itself.
	Roles     *StringList `json:"roles,omitempty"`
	Principal string      `json:"principal,omitempty"`

	ProxyConfig *ProxyConfig `json:"proxy_config,omitempty"`

	// TimeZone is the device's IANA zone ("America/Chicago"), Locale its
	// BCP 47 tag ("pt-BR") and Locales its languages, most preferred first:
	// the campaign emails are placed in the reader's day and written in their
	// language from them (server controller/mail_context.go). Left empty, the
	// api fills them from SetMailLocale, Locale as the first language; a
	// derived client (SourceClientId) carries none.
	TimeZone string      `json:"time_zone,omitempty"`
	Locale   string      `json:"locale,omitempty"`
	Locales  *StringList `json:"locales,omitempty"`

	// Creates a provider install: a client that only provides publicly, such
	// as an embedded provider. A new top-level client created with it is
	// exempt from the network's top-level client cap and the concurrent
	// connected client check, and is never a network peer (not in the peer
	// list and not subscribed to it). The platform then judges it as a
	// provider when it connects declaring provide intent, which a device does
	// by itself while its provide mode includes public
	// (client_limit_status.go). Leave it unset for a person's device that also
	// provides: that device declares intent on its connections and stays a
	// network peer. Ignored with ClientId or SourceClientId.
	ProvideIntent bool `json:"provide_intent,omitempty"`

	// Mints a device client the server refuses on every route that
	// administers the network or the account (§7.4's admin_refused mark, kept
	// for life and inherited by the client's children), so its token, which
	// same-user agents can read, administers nothing (§18.7, D-SDK-11, I-6). A
	// desktop release sets it with NetworkSpaceValues.SessionOnlyNetworkCredential;
	// false, the default, mints today's client. An app's device client never
	// asks for strict_exp (owner decision 131), so this carries none.
	AdminRefused bool `json:"admin_refused,omitempty"`

	// Mints a device client acl_enforcing (sidecar §7.7, §18.6's Rules): its
	// resident publishes team hints to it, which its VPN component's
	// forwarding role follows. Kept for life and inherited. An app sets it only
	// once its forwarding role has left legacy (Device.GetBridgeStatus,
	// BridgeStatus.AclEnforcingMint), and re-mints a legacy device client then
	// (owner decision 106); false, the default, mints a legacy client.
	AclEnforcing bool `json:"acl_enforcing,omitempty"`
}

type AuthNetworkClientResult struct {
	ByClientJwt       string                  `json:"by_client_jwt,omitempty"`
	ClientId          *Id                     `json:"client_id,omitempty"`
	ProxyConfigResult *ProxyConfigResult      `json:"proxy_config_result"`
	Error             *AuthNetworkClientError `json:"error,omitempty"`
	// The client carries the admin_refused mark: what an app that asked for
	// AdminRefused checks before it keeps the client. A server without the
	// mark answers false, and refuses the request rather than minting a
	// client without it (§7.4).
	AdminRefused bool `json:"admin_refused,omitempty"`
	// The client carries the acl_enforcing mark: what an app that asked for
	// AclEnforcing checks before it counts the client acl_enforcing.
	AclEnforcing bool `json:"acl_enforcing,omitempty"`
}

type AuthNetworkClientError struct {
	// can be a hard limit or a rate limit
	ClientLimitExceeded bool `json:"client_limit_exceeded"`
	// a plan limit refused the request and UR Pro lifts it: the network is on
	// the free plan at its concurrent connected client limit, its hosted proxy
	// cap or rate, or asked for a Pro-only feature. The client should prompt the
	// user to upgrade (an agent may pay inline over x402: a request that asks
	// with `X-UR-X402: 1` is answered 402 with payment terms, which this sdk
	// reads back as this refusal). With ClientLimitExceeded and without this, no
	// upgrade lifts the limit: a Pro network at the Pro limit, or a cap.
	UpgradeRequired bool `json:"upgrade_required,omitempty"`
	// a unique-exit proxy (ProxyConfig.UniqueExit) has no exit IP the network
	// does not already hold in the location; nothing was created and neither
	// the cap nor the creation rate was spent
	NoUniqueSupply bool `json:"no_unique_supply,omitempty"`
	// a residential proxy (ProxyConfig.ExitClass) without UniqueExit found no
	// residential exit in the location; nothing was created and neither the
	// cap nor the creation rate was spent. With UniqueExit the same lack is
	// NoUniqueSupply.
	NoResidentialSupply bool `json:"no_residential_supply,omitempty"`
	// a WireGuard config with a shared secret (ProxyConfig.WgPresharedKey) was
	// asked for and none can be set right now; nothing was created and neither
	// the cap nor the creation rate was spent
	WgPresharedKeyUnavailable bool `json:"wg_preshared_key_unavailable,omitempty"`
	// an OpenVPN proxy (ProxyConfig.EnableOpenVpn) was asked for and no proxy
	// host serves OpenVPN right now; nothing was created and neither the cap
	// nor the creation rate was spent: try again in a few minutes
	OpenVpnUnavailable bool `json:"openvpn_unavailable,omitempty"`
	// the hosted proxy creation rate refused: the seconds until the network may
	// create again, 1 to 60. 0 for the active proxy cap, which time does not
	// free, and for any other refusal
	RetryAfterSeconds int `json:"retry_after_seconds,omitempty"`
	// why a plan refused the request, where the flags above do not say:
	// AuthNetworkClientReasonProxyProRequired for a hosted proxy that needs Pro
	// (HostedProxiesStatusForRefusal says what to show). Decide on it before the
	// flags: UpgradeRequired is set beside it and ClientLimitExceeded is not,
	// since no freed slot lifts it. Empty for any other refusal, and from a
	// server before it.
	Reason string `json:"reason,omitempty"`
	// SessionErrorCodeLimitReached: the network holds its cap of active
	// sessions and the new client's session would go over it
	// (api_session_limit.go); else empty
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	// ClientLimitExceeded or UpgradeRequired: the limit's key with how much of it is
	// used, from a server that says them.
	LimitKey string `json:"limit_key,omitempty"`
	Limit    int64  `json:"limit,omitempty"`
	Used     int64  `json:"used,omitempty"`
	// What an app offers for this refusal, set by the sdk from the fields
	// above and never sent by the server (client_limit_status.go):
	// ClientLimitPromptUpgrade with UpgradeRequired or the Reason above,
	// ClientLimitPromptRemoveClient for a client limit no upgrade lifts, and
	// ClientLimitPromptNone for any other refusal.
	ClientLimitPrompt string `json:"client_limit_prompt,omitempty"`
}

// authNetworkClientRefusalHttpPostRaw answers auth-client's 402 Payment
// Required as the refusal it stands for. The server answers a refusal an
// upgrade lifts with x402 payment terms only to a caller that asks for them
// (`X-UR-X402: 1`, which this sdk never sends), but servers before 2026-11-10
// quoted every caller whose client info named no app, and servers before
// 2026-11-08 every caller. The terms' error is the refusal's message. A
// person cannot sign x402 terms, and
// the apps read a 402 as a failed request and showed the raw terms or a
// generic error, so the 402 reads as the refusal with upgrade_required, the
// same as the server's JSON body for it, and the apps show their upgrade
// prompt. Every other answer passes through.
func authNetworkClientRefusalHttpPostRaw(httpPostRaw connect.HttpPostRawFunction) connect.HttpPostRawFunction {
	return func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
		bodyBytes, err := httpPostRaw(ctx, requestUrl, requestBodyBytes, byJwt)
		var statusError *connect.HttpStatusError
		if err == nil || !errors.As(err, &statusError) || !statusError.PaymentRequired() {
			return bodyBytes, err
		}
		var terms struct {
			Error string `json:"error"`
		}
		// terms that do not parse still mean an upgrade lifts the refusal
		_ = json.Unmarshal(statusError.Body, &terms)
		return json.Marshal(&AuthNetworkClientResult{
			Error: &AuthNetworkClientError{
				UpgradeRequired: true,
				Message:         terms.Error,
			},
		})
	}
}

// withAuthNetworkClientPrompt sets the prompt of a refused auth-client, so
// every app reads the same decision (clientLimitPromptForRefusal).
func withAuthNetworkClientPrompt(result *AuthNetworkClientResult) *AuthNetworkClientResult {
	if result != nil && result.Error != nil {
		result.Error.ClientLimitPrompt = clientLimitPromptForRefusal(result.Error)
	}
	return result
}

// Registers with the invoking sign-in, retaining its credential generation
// even when a later login uses equal token bytes before the goroutine runs.
// A refusal carries its ClientLimitPrompt, and a 402 reads as the refusal it
// stands for (authNetworkClientRefusalHttpPostRaw).
func (self *Api) AuthNetworkClient(authNetworkClient *AuthNetworkClientArgs, callback AuthNetworkClientCallback) {
	authNetworkClient = self.authNetworkClientArgsWithMailLocale(authNetworkClient)
	byJwt, networkGeneration := func() (string, uint64) {
		self.mutex.Lock()
		defer self.mutex.Unlock()
		return self.byJwt, self.networkByJwtGeneration
	}()
	request := func(callback connect.ApiCallback[*AuthNetworkClientResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			// one call is one operation; its key sits under the refusal readers,
			// so it sees the transport's own outcome: a request whose answer is
			// lost is retried with the call's key, and mints nothing more
			authNetworkClientRefusalHttpPostRaw(sessionLimitRefusalHttpPostRaw(connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw(networkGeneration)))),
			fmt.Sprintf("%s/network/auth-client", self.apiUrl),
			authNetworkClient,
			byJwt,
			&AuthNetworkClientResult{},
			connect.NewApiCallback(func(result *AuthNetworkClientResult, err error) {
				callback.Result(withAuthNetworkClientPrompt(result), err)
			}),
		)
	}
	if self.authNetworkClientLaunch != nil {
		self.authNetworkClientLaunch(func() { runApiRequest[*AuthNetworkClientResult](callback, request) })
	} else {
		runAsyncApiRequest[*AuthNetworkClientResult](callback, request)
	}
}

// AuthNetworkClientSyncWithContext is the caller-bounded headless form used
// to turn a network-login JWT into a renewable client JWT before starting a
// long-lived service.
//
//gomobile:noexport
func (self *Api) AuthNetworkClientSyncWithContext(ctx context.Context, authNetworkClient *AuthNetworkClientArgs) (*AuthNetworkClientResult, error) {
	authNetworkClient = self.authNetworkClientArgsWithMailLocale(authNetworkClient)
	result, err := connect.HttpPostWithRawFunction(
		ctx,
		authNetworkClientRefusalHttpPostRaw(sessionLimitRefusalHttpPostRaw(connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()))),
		fmt.Sprintf("%s/network/auth-client", self.apiUrl),
		authNetworkClient,
		self.GetByJwt(),
		&AuthNetworkClientResult{},
		connect.NewNoopApiCallback[*AuthNetworkClientResult](),
	)
	return withAuthNetworkClientPrompt(result), err
}

// AuthNetworkClientSync uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) AuthNetworkClientSync(authNetworkClient *AuthNetworkClientArgs) (*AuthNetworkClientResult, error) {
	return self.AuthNetworkClientSyncWithContext(self.ctx, authNetworkClient)
}

type GetNetworkClientsCallback connect.ApiCallback[*NetworkClientsResult]

type NetworkClientsResult struct {
	Clients *NetworkClientInfoList `json:"clients"`
	// the network's plan beside its proxies; only the /network/proxies
	// listing fills it, and a server before it never does (see
	// pro_features_status.go)
	Plan *NetworkProxiesPlan `json:"plan,omitempty"`
	// the network's live warning for a hosted proxy that tried to send email
	// over SMTP's port 25; only the /network/proxies listing fills it, while
	// the warning is live, and a server before it never does (see
	// hosted_smtp_warning.go)
	SmtpWarning *NetworkProxiesSmtpWarning `json:"smtp_warning,omitempty"`
	// the devices list holds only the network's newest devices, without its
	// providers: a network with more clients than an app can list. Only the
	// /network/clients listing sets it, and a server before it never does
	NewestDevicesOnly bool `json:"newest_devices_only,omitempty"`
}

type NetworkClientInfo struct {
	// Active sidecars of this device and its direct children. Display only.
	SidecarIds *IdList `json:"sidecar_ids,omitempty"`
	ClientId   *Id     `json:"client_id"`
	// SourceClientId is set on a child client created on behalf of another
	// client; the network's device list only carries top-level clients
	SourceClientId *Id `json:"source_client_id,omitempty"`
	DeviceId       *Id `json:"device_id"`
	NetworkId      *Id `json:"network_id"`
	// see the naming note on AuthNetworkClientArgs.DeviceDescription
	DeviceDescription string `json:"description"`
	DeviceName        string `json:"device_name"`
	DeviceSpec        string `json:"device_spec"`

	CreateTime *Time `json:"create_time"`
	AuthTime   *Time `json:"auth_time"`

	// the identity roles and principal assigned at creation
	// (AuthNetworkClientArgs.Roles / Principal)
	Roles     *StringList `json:"roles,omitempty"`
	Principal string      `json:"principal,omitempty"`

	ProvideMode int `json:"provide_mode"`
	// ProxyClient carries the hosted proxy device's credentials; only the
	// /network/proxies listing fills it, /network/clients never does
	ProxyClient *ProxyClient `json:"proxy_client,omitempty"`
	// Exit is a unique-exit proxy's current exit (ProxyConfig.UniqueExit),
	// beside ProxyClient in the /network/proxies listing; nil otherwise
	Exit        *ProxyExit                   `json:"exit,omitempty"`
	Connections *NetworkClientConnectionList `json:"connections"`
	// ProFeatures are the Pro-only features the hosted proxy holds
	// credentials for (ProFeatureSocksProxy, ProFeatureWireguardProxy), and
	// ProFeatureOpenVpnProxy when it connected over OpenVPN in the last 14
	// days, in the /network/proxies listing; nil otherwise
	ProFeatures *StringList `json:"pro_features,omitempty"`
}

// `model.ProxyClient`: the credentials of a hosted proxy device
type ProxyClient struct {
	ChangeId       int64  `json:"change_id,omitempty"`
	CreateTime     *Time  `json:"create_time"`
	ProxyId        *Id    `json:"proxy_id"`
	ClientId       *Id    `json:"client_id"`
	InstanceId     *Id    `json:"instance_id"`
	SocksProxyUrl  string `json:"socks_proxy_url"`
	HttpProxyUrl   string `json:"http_proxy_url"`
	HttpsProxyUrl  string `json:"https_proxy_url"`
	ApiBaseUrl     string `json:"api_base_url"`
	AuthToken      string `json:"auth_token"`
	ProxyHost      string `json:"proxy_host"`
	Block          string `json:"block"`
	HttpProxyPort  int    `json:"http_proxy_port"`
	HttpsProxyPort int    `json:"https_proxy_port"`
	SocksProxyPort int    `json:"socks_proxy_port"`
	ApiPort        int    `json:"api_port"`

	WgConfig *WgConfig `json:"wg_config"`
	// OpenVpnProfiles are the proxy's live OpenVPN profiles, the current one
	// first, with their public fields only, in the /network/proxies listing;
	// nil for a proxy without OpenVPN. To download a profile again, make a new
	// one (Api.CreateProxyOpenVpnProfile).
	OpenVpnProfiles *OpenVpnProfileList `json:"openvpn_profiles,omitempty"`
}

// `model.OpenVpnProfile`: an OpenVPN profile of a hosted proxy. The answer that
// makes it (Api.CreateProxyOpenVpnProfile, or a create with
// ProxyConfig.EnableOpenVpn) holds every field, and only that answer: the
// server keeps neither its private key nor its tls-crypt-v2 key. The
// /network/proxies listing holds the public fields, ProfileId to ExpireTime.
type OpenVpnProfile struct {
	// ProfileId is also the client certificate's common name, and in the
	// file's first line
	ProfileId *Id `json:"profile_id"`
	// ServerName is the proxy host's DNS name, the `remote` of the file
	ServerName string `json:"server_name"`
	// Port is the proxy's OpenVPN port; the same number serves UDP and TCP
	Port int `json:"port"`
	// Transport is the one transport the file uses (OpenVpnTransport*)
	Transport  string `json:"transport"`
	CreateTime *Time  `json:"create_time"`
	// ExpireTime is when a replaced profile stops working; nil on the current
	// one
	ExpireTime *Time `json:"expire_time,omitempty"`
	// Ovpn is the whole `.ovpn` file, which stock OpenVPN clients import as it
	// is. A suggested file name is `urnetwork-<first 8 characters of
	// ProfileId>.ovpn`.
	Ovpn string `json:"ovpn,omitempty"`
	// The file's parts in PEM, for router UIs that ask for the CA, the
	// certificate, the key and the tls-crypt-v2 key in fields of their own.
	// ClientKey and TlsCryptV2Key are secret.
	CaCert        string `json:"ca_cert,omitempty"`
	ClientCert    string `json:"client_cert,omitempty"`
	ClientKey     string `json:"client_key,omitempty"`
	TlsCryptV2Key string `json:"tls_crypt_v2_key,omitempty"`
	// The file's locked settings, for the same router UIs: the server
	// certificate's name (`urnetwork-openvpn`), the only data cipher
	// (`AES-256-GCM`) and the only TLS version (`1.3`)
	VerifyX509Name string `json:"verify_x509_name,omitempty"`
	DataCipher     string `json:"data_cipher,omitempty"`
	TlsVersionMin  string `json:"tls_version_min,omitempty"`
}

// `model.WgConfig`: the WireGuard leg of a hosted proxy, nil when the plan
// does not include it
type WgConfig struct {
	WgProxyPort      int    `json:"wg_proxy_port"`
	ClientPrivateKey string `json:"client_private_key"`
	ClientPublicKey  string `json:"client_public_key"`
	ProxyPublicKey   string `json:"proxy_public_key"`
	ClientIpv4       string `json:"client_ipv4"`
	// Config is the complete client-side wg-quick configuration. It is empty in
	// the /network/proxies listing for a config with a shared secret, which is
	// shown only in the answer that makes it (Api.CreateProxyWgConfig, or a
	// create with ProxyConfig.WgPresharedKey).
	Config string `json:"config"`
	// PresharedKey is the shared secret Config also holds, in the answer that
	// makes it; empty everywhere else
	PresharedKey string `json:"preshared_key,omitempty"`
	// HasPresharedKey is whether the config has a shared secret
	HasPresharedKey bool `json:"has_preshared_key,omitempty"`
	// PreviousExpireTime is when the config before this one stops working, in
	// the /network/proxies listing; nil when there is none
	PreviousExpireTime *Time `json:"previous_expire_time,omitempty"`
}

type NetworkClientConnection struct {
	ClientId          *Id    `json:"client_id"`
	ConnectionId      *Id    `json:"connection_id"`
	ConnectTime       *Time  `json:"connect_time"`
	DisconnectTime    *Time  `json:"disconnect_time,omitempty"`
	ConnectionHost    string `json:"connection_host"`
	ConnectionService string `json:"connection_service"`
	ConnectionBlock   string `json:"connection_block"`
}

// The network's devices, the whole list, read a page at a time so no answer
// grows with the network (api_list_page.go). For a network with more clients
// than an app can list, the server answers its newest devices alone, and the
// result says so (NewestDevicesOnly). A list longer than the sdk keeps
// in one list is refused whole, with no result: ApiErrorKindFor reads the
// error as ApiErrorKindListTooLong. For one device, such as this device's
// name, read it alone with GetNetworkClient.
func (self *Api) GetNetworkClients(callback GetNetworkClientsCallback) {
	go connect.HandleError(func() {
		result, err := self.readNetworkClients(self.ctx, self.GetByJwt())
		callback.Result(result, err)
	})
}

// One device of the network: the list holds the device whose client is
// `clientId`, or none when the network has no such device (a child client, an
// inactive or removed client, another network's client). It reads that device
// alone (GET /network/clients?client_id=), however many devices the network
// has. A server before the lookup answers the whole list, of which the result
// keeps the one device.
func (self *Api) GetNetworkClient(clientId *Id, callback GetNetworkClientsCallback) {
	go connect.HandleError(func() {
		if clientId == nil {
			callback.Result(nil, errors.New("missing client id"))
			return
		}
		result, err := self.readNetworkClient(self.ctx, self.GetByJwt(), clientId)
		callback.Result(result, err)
	})
}

type DeviceSetNameCallback connect.ApiCallback[*DeviceSetNameResult]

type DeviceSetNameArgs struct {
	DeviceId   *Id    `json:"device_id"`
	DeviceName string `json:"device_name"`
}

type DeviceSetNameResult struct {
	Error *DeviceSetNameError `json:"error,omitempty"`
}

type DeviceSetNameError struct {
	Message string `json:"message"`
}

func (self *Api) DeviceSetName(deviceSetName *DeviceSetNameArgs, callback DeviceSetNameCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/device/set-name", self.apiUrl),
			deviceSetName,
			self.GetByJwt(),
			&DeviceSetNameResult{},
			callback,
		)
	})
}

type FindLocationsCallback connect.ApiCallback[*FindLocationsResult]

type FindLocationsArgs struct {
	Query string `json:"query"`
	// the max search distance is `MaxDistanceFraction * len(Query)`
	// in other words `len(Query) * (1 - MaxDistanceFraction)` length the query must match
	MaxDistanceFraction       float32 `json:"max_distance_fraction,omitempty"`
	EnableMaxDistanceFraction bool    `json:"enable_max_distance_fraction,omitempty"`
	// RankMode is the provider ranking the location counts are taken from,
	// "quality" (the default) or "speed" (the FindProviders2Args.RankMode
	// values)
	RankMode string `json:"rank_mode,omitempty"`
	// Lists only the locations with post-quantum supply, the providers a
	// device with post-quantum encryption can use
	// (`FindProviders2Args.RequireModernProvider`), with their counts. Set
	// by the locations view controller while the device's profile has
	// post-quantum encryption on, so a location with no post-quantum exit is
	// not offered. An older server ignores it.
	RequireModernProvider bool `json:"require_modern_provider,omitempty"`
}

type FindLocationsResult struct {
	// this includes groups that show up in the location results
	// all `ProviderCount` are from inside the location results
	// groups are suggestions that can be used to broaden the search
	Groups *LocationGroupResultList `json:"groups"`
	// this includes all parent locations that show up in the location results
	// every `CityId`, `RegionId`, `CountryId` will have an entry
	Locations *LocationResultList `json:"locations"`
	// direct devices
	Devices *LocationDeviceResultList `json:"devices"`

	// location stats over the returned locations
	CountryCount       int `json:"country_count"`
	RegionCount        int `json:"region_count"`
	CityCount          int `json:"city_count"`
	StableCount        int `json:"stable_count"`
	StrongPrivacyCount int `json:"strong_privacy_count"`
}

type LocationResult struct {
	LocationId   *Id          `json:"location_id"`
	LocationType LocationType `json:"location_type"`
	Name         string       `json:"name"`
	// FIXME
	City string `json:"city,omitempty"`
	// FIXME
	Region string `json:"region,omitempty"`
	// FIXME
	Country           string `json:"country,omitempty"`
	CountryCode       string `json:"country_code,omitempty"`
	CityLocationId    *Id    `json:"city_location_id,omitempty"`
	RegionLocationId  *Id    `json:"region_location_id,omitempty"`
	CountryLocationId *Id    `json:"country_location_id,omitempty"`
	ProviderCount     int    `json:"provider_count,omitempty"`
	MatchDistance     int    `json:"match_distance,omitempty"`
	Stable            bool   `json:"stable"`
	StrongPrivacy     bool   `json:"strong_privacy"`
}

type LocationGroupResult struct {
	LocationGroupId *Id    `json:"location_group_id"`
	Name            string `json:"name"`
	ProviderCount   int    `json:"provider_count,omitempty"`
	Promoted        bool   `json:"promoted,omitempty"`
	MatchDistance   int    `json:"match_distance,omitempty"`
}

type LocationDeviceResult struct {
	ClientId   *Id    `json:"client_id"`
	DeviceName string `json:"device_name"`
}

func (self *Api) GetProviderLocations(callback FindLocationsCallback) {
	self.getProviderLocations(self.ctx, callback)
}

// The public API is scoped to the API lifetime. Controllers additionally pass
// their request lifetime so closing or replacing a search cancels its I/O.
func (self *Api) getProviderLocations(ctx context.Context, callback FindLocationsCallback) {
	runAsyncApiRequest(locationsResultCallback(callback), func(callback connect.ApiCallback[*FindLocationsResult]) {
		ctx, cancel := self.locationsRequestContext(ctx)
		defer cancel()
		if err := ctx.Err(); err != nil {
			callback.Result(nil, err)
			return
		}
		connect.HttpGetWithRawFunction(
			ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/network/provider-locations", self.apiUrl),
			self.GetByJwt(),
			&FindLocationsResult{},
			callback,
		)
	})
}

func (self *Api) FindProviderLocations(findLocations *FindLocationsArgs, callback FindLocationsCallback) {
	self.findProviderLocations(self.ctx, findLocations, callback)
}

func (self *Api) findProviderLocations(ctx context.Context, findLocations *FindLocationsArgs, callback FindLocationsCallback) {
	runAsyncApiRequest(locationsResultCallback(callback), func(callback connect.ApiCallback[*FindLocationsResult]) {
		ctx, cancel := self.locationsRequestContext(ctx)
		defer cancel()
		if err := ctx.Err(); err != nil {
			callback.Result(nil, err)
			return
		}
		connect.HttpPostWithRawFunction(
			ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/find-provider-locations", self.apiUrl),
			findLocations,
			self.GetByJwt(),
			&FindLocationsResult{},
			callback,
		)
	})
}

func (self *Api) locationsRequestContext(ctx context.Context) (context.Context, context.CancelFunc) {
	requestCtx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(self.ctx, cancel)
	if self.ctx.Err() != nil {
		cancel()
	}
	return requestCtx, func() {
		stop()
		cancel()
	}
}

var errLocationsResultInvalid = errors.New("provider locations response is invalid")

func locationsResultCallback(callback FindLocationsCallback) connect.ApiCallback[*FindLocationsResult] {
	return connect.NewApiCallback(func(result *FindLocationsResult, err error) {
		if err == nil {
			if result == nil {
				err = errLocationsResultInvalid
			} else {
				// Empty result sections may be omitted or encoded as null. The
				// exported list wrappers need concrete empty lists for Len/Get.
				if result.Groups == nil {
					result.Groups = NewLocationGroupResultList()
				}
				if result.Locations == nil {
					result.Locations = NewLocationResultList()
				}
				if result.Devices == nil {
					result.Devices = NewLocationDeviceResultList()
				}
				// JSON null is valid inside an array but cannot be rendered as a
				// location. Reject it before entering a platform's callback.
				for i := 0; i < result.Groups.Len(); i++ {
					if result.Groups.Get(i) == nil {
						err = errLocationsResultInvalid
					}
				}
				for i := 0; i < result.Locations.Len(); i++ {
					if result.Locations.Get(i) == nil {
						err = errLocationsResultInvalid
					}
				}
				for i := 0; i < result.Devices.Len(); i++ {
					if result.Devices.Get(i) == nil {
						err = errLocationsResultInvalid
					}
				}
			}
		}
		callback.Result(result, err)
	})
}

// errFindRoutesRemoved is the immediate failure for the two find methods
// whose server routes no longer exist, replacing the 404 round-trip.
var errFindRoutesRemoved = errors.New(
	"the /network/find-locations and /network/find-providers server routes " +
		"were removed (server commit 978e15eb); use FindProviderLocations and " +
		"FindProviders2; this call fails without contacting the server",
)

// FindLocations searched locations without provider counts.
//
// Deprecated: the server route POST /network/find-locations was removed
// (server commit 978e15eb) with no remaining handler, so every call 404s.
// The method now fails immediately with a clear error instead of making the
// doomed round-trip; it is kept only for ABI compatibility. Use
// FindProviderLocations.
func (self *Api) FindLocations(findLocations *FindLocationsArgs, callback FindLocationsCallback) {
	runAsyncApiRequest[*FindLocationsResult](callback, func(callback connect.ApiCallback[*FindLocationsResult]) {
		callback.Result(nil, errFindRoutesRemoved)
	})
}

type FindProvidersCallback connect.ApiCallback[*FindProvidersResult]

type FindProvidersArgs struct {
	LocationId       *Id     `json:"location_id,omitempty"`
	LocationGroupId  *Id     `json:"location_group_id,omitempty"`
	Count            int     `json:"count"`
	ExcludeClientIds *IdList `json:"exclude_location_ids,omitempty"`
}

type FindProvidersResult struct {
	ClientIds *IdList `json:"client_ids,omitempty"`
}

// FindProviders found provider client ids for one location.
//
// Deprecated: the server route POST /network/find-providers was removed
// (server commit 978e15eb) with no remaining handler, so every call 404s.
// The method now fails immediately with a clear error instead of making the
// doomed round-trip; it is kept only for ABI compatibility. Use
// FindProviders2.
func (self *Api) FindProviders(findProviders *FindProvidersArgs, callback FindProvidersCallback) {
	runAsyncApiRequest[*FindProvidersResult](callback, func(callback connect.ApiCallback[*FindProvidersResult]) {
		callback.Result(nil, errFindRoutesRemoved)
	})
}

type ProviderSpec struct {
	LocationId      *Id  `json:"location_id,omitempty"`
	LocationGroupId *Id  `json:"location_group_id,omitempty"`
	ClientId        *Id  `json:"client_id,omitempty"`
	BestAvailable   bool `json:"best_available,omitempty"`
}

func (self *ProviderSpec) toConnectProviderSpec() *connect.ProviderSpec {
	connectProviderSpec := &connect.ProviderSpec{}
	if self.LocationId != nil {
		connectLocationId := self.LocationId.toConnectId()
		connectProviderSpec.LocationId = &connectLocationId
	}
	if self.LocationGroupId != nil {
		connectLocationGroupId := self.LocationGroupId.toConnectId()
		connectProviderSpec.LocationGroupId = &connectLocationGroupId
	}
	if self.ClientId != nil {
		connectClientId := self.ClientId.toConnectId()
		connectProviderSpec.ClientId = &connectClientId
	}
	if self.BestAvailable {
		connectProviderSpec.BestAvailable = true
	}

	return connectProviderSpec
}

type FindProviders2Callback connect.ApiCallback[*FindProviders2Result]

// The FindProviders2Args.RankMode values.
const (
	RankModeQuality = "quality"
	RankModeSpeed   = "speed"
)

// The FindProviders2Args.IpFamily capability filters, in the connect
// vocabulary; the exact categories are IpFamilyDualstack, IpFamilyV4Only and
// IpFamilyV6Only (ip_family.go).
const (
	IpFamilyFilterV4Capable = "v4-capable"
	IpFamilyFilterV6Capable = "v6-capable"
)

type FindProviders2Args struct {
	Specs *ProviderSpecList `json:"specs"`
	Count int               `json:"count"`
	// ForceCount asks for exactly Count providers; otherwise the server
	// loads at least a minimum block (20) to reduce db activity
	ForceCount       bool    `json:"force_count,omitempty"`
	ExcludeClientIds *IdList `json:"exclude_client_ids"`
	// ExcludeDestinations excludes multi-hop destinations; the last id of
	// each entry is the excluded final destination
	ExcludeDestinations *MultiHopIdList `json:"exclude_destinations,omitempty"`
	// RankMode is RankModeQuality (the default) or RankModeSpeed
	RankMode     string `json:"rank_mode,omitempty"`
	ForceMinimum bool   `json:"force_minimum,omitempty"`
	// IpFamily filters providers by proven address family: "" and
	// IpFamilyFilterV4Capable (dualstack first, then v4-only),
	// IpFamilyFilterV6Capable (dualstack first, then v6-only), or the exact
	// categories IpFamilyDualstack, IpFamilyV4Only, IpFamilyV6Only.
	IpFamily string `json:"ip_family,omitempty"`
	// Strict asks for the requested locations only. Unset, a city or region
	// the server holds no admitted provider for is answered from its region,
	// then its country, and each provider found there carries its Match.
	Strict bool `json:"strict,omitempty"`
	// Keeps only providers that negotiate post-quantum encryption, the
	// providers a device with post-quantum encryption on discovers (connect
	// FindProviders2Args.RequireModernProvider). An older server ignores it.
	RequireModernProvider bool `json:"require_modern_provider,omitempty"`
	// "residential" (ProxyExitClassResidential) keeps only providers whose exit
	// address and connection address the platform classifies as a consumer
	// ISP, in every draw of the request. Pro only: the request is answered for
	// the network of the credential it is sent with, and a network not on Pro
	// is refused (FindProviders2Result.Error). Empty keeps every class.
	ExitClass string `json:"exit_class,omitempty"`
}

// MultiHopIdList is a list of multi-hop ids, each an ordered *IdList
// (intermediaries first, destination last).
type MultiHopIdList struct {
	exportedList[*IdList]
}

func NewMultiHopIdList() *MultiHopIdList {
	return &MultiHopIdList{
		exportedList: *newExportedList[*IdList](),
	}
}

type FindProviders2Result struct {
	ProviderStats *FindProvidersProviderList `json:"providers"`
	// a refused request, answered with no providers; absent otherwise
	Error *FindProviders2Error `json:"error,omitempty"`
}

// A refused find-providers2 request, in the shape of AuthNetworkClientError:
// UpgradeRequired when it asked for a Pro feature (FindProviders2Args.ExitClass)
// and its network is not on Pro.
type FindProviders2Error struct {
	UpgradeRequired bool   `json:"upgrade_required,omitempty"`
	Message         string `json:"message"`
}

type FindProvidersProvider struct {
	ClientId                *Id `json:"client_id"`
	EstimatedBytesPerSecond int `json:"estimated_bytes_per_second"`
	// HasEstimatedBytesPerSecond is false when the provider has no speed
	// test, in which case EstimatedBytesPerSecond is not an estimate
	HasEstimatedBytesPerSecond bool `json:"has_estimated_bytes_per_second"`
	// Tier is the provider's band in the requested RankMode, 0 best; a
	// provider named by client id carries 0 since it bypasses discovery
	Tier int `json:"tier"`
	// IntermediaryIds is reserved for future multi-hop routes (the
	// intermediaries to reach ClientId through, in order). Find-providers
	// never returns multi-hop routes today, so this is always absent/empty.
	IntermediaryIds       *IdList `json:"intermediary_ids,omitempty"`
	NetworkOnly           bool    `json:"network_only,omitempty"`
	ReputationFailedNames string  `json:"reputation_failed_names,omitempty"`
	// Location is the provider's location, nil when the server does not
	// know it
	Location *ProviderLocation `json:"location,omitempty"`
	// IpFamily is the provider's proven category, IpFamilyDualstack,
	// IpFamilyV4Only or IpFamilyV6Only; empty for a fixed client-id spec,
	// which bypasses discovery
	IpFamily string `json:"ip_family,omitempty"`
	// Match is LocationTypeRegion or LocationTypeCountry when the provider
	// was found there because the requested city or region had no admitted
	// provider, so an app can say what it shows in place of the location it
	// asked for. Empty for a provider of the requested location itself, a
	// fixed client-id spec, a Strict request, and from an older server.
	Match string `json:"match,omitempty"`
}

// `model.ProviderLocation`: the location of a provider client, resolved from
// its active connection. Coordinate objects are nil when unknown.
type ProviderLocation struct {
	Country     string `json:"country,omitempty"`
	CountryCode string `json:"country_code,omitempty"`
	Region      string `json:"region,omitempty"`
	City        string `json:"city,omitempty"`

	CountryLocationId *Id `json:"country_location_id,omitempty"`
	RegionLocationId  *Id `json:"region_location_id,omitempty"`
	CityLocationId    *Id `json:"city_location_id,omitempty"`

	// the region centroid and the city centroid
	RegionCoordinates *LocationCoordinates `json:"region_coordinates,omitempty"`
	CityCoordinates   *LocationCoordinates `json:"city_coordinates,omitempty"`
}

// A wgs84 point. Zero is a valid coordinate; absence is expressed by a nil
// LocationCoordinates, never by (0, 0).
type LocationCoordinates struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

func (self *Api) FindProviders2(findProviders2 *FindProviders2Args, callback FindProviders2Callback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/find-providers2", self.apiUrl),
			findProviders2,
			self.GetByJwt(),
			&FindProviders2Result{},
			callback,
		)
	})
}

// FindProviders2SyncWithContext is the caller-bounded Go/headless form.
//
//gomobile:noexport
func (self *Api) FindProviders2SyncWithContext(ctx context.Context, args *FindProviders2Args) (*FindProviders2Result, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/network/find-providers2", self.apiUrl),
		args,
		self.GetByJwt(),
		&FindProviders2Result{},
		connect.NewNoopApiCallback[*FindProviders2Result](),
	)
}

type WalletCircleInitCallback connect.ApiCallback[*WalletCircleInitResult]

type WalletCircleInitResult struct {
	UserToken   *CircleUserToken       `json:"user_token,omitempty"`
	ChallengeId string                 `json:"challenge_id,omitempty"`
	Error       *WalletCircleInitError `json:"error,omitempty"`
}

type WalletCircleInitError struct {
	Message string `json:"message"`
}

// Deprecated: removed with the next module path.
func (self *Api) WalletCircleInit(callback WalletCircleInitCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/wallet/circle-init", self.apiUrl),
			nil,
			self.GetByJwt(),
			&WalletCircleInitResult{},
			callback,
		)
	})
}

type WalletValidateAddressCallback connect.ApiCallback[*WalletValidateAddressResult]

type WalletValidateAddressArgs struct {
	Address string `json:"address,omitempty"`
	Chain   string `json:"chain,omitempty"`
}

type WalletValidateAddressResult struct {
	Valid bool `json:"valid,omitempty"`
}

func (self *Api) WalletValidateAddress(walletValidateAddress *WalletValidateAddressArgs, callback WalletValidateAddressCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/wallet/validate-address", self.apiUrl),
			walletValidateAddress,
			self.GetByJwt(),
			&WalletValidateAddressResult{},
			callback,
		)
	})
}

type WalletType = string

const (
	WalletTypeCircleUserControlled string = "circle_uc"
	WalletTypeXch                  string = "xch"
	WalletTypeSol                  string = "sol"
)

type Blockchain = string

const (
	SOL   string = "SOL"
	MATIC string = "MATIC"
	// TAO (bittensor) account wallets are recorded for future use only. They
	// never received payouts: USDC payouts went to Solana/Polygon wallets until
	// they ended on 2026-11-12, and SN25α is paid to the coldkey of the network
	// consent (sn_wallet), not to an account wallet
	TAO string = "TAO"
)

type CreateAccountWalletArgs struct {
	Blockchain       Blockchain `json:"blockchain"`
	WalletAddress    string     `json:"wallet_address"`
	DefaultTokenType string     `json:"default_token_type"`
}

type CreateAccountWalletResult struct {
	WalletId *Id `json:"wallet_id"`
}

type CreateAccountWalletCallback connect.ApiCallback[*CreateAccountWalletResult]

func (self *Api) CreateAccountWallet(createAccountWallet *CreateAccountWalletArgs, callback CreateAccountWalletCallback) {

	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/wallet", self.apiUrl),
			createAccountWallet,
			self.GetByJwt(),
			&CreateAccountWalletResult{},
			callback,
		)
	})
}

// The USDC payout wallet routes (`GET` and `POST /account/payout-wallet`) have
// no client here: USDC provider payouts ended on 2026-11-12, so there is no
// payout wallet to read or set. SN25α earnings go to the network consent's
// coldkey (sn_wallet).

type GetAccountWalletsResult struct {
	Wallets *AccountWalletsList `json:"wallets"`
}

type GetAccountWalletsCallback connect.ApiCallback[*GetAccountWalletsResult]

func (self *Api) GetAccountWallets(callback GetAccountWalletsCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/wallets", self.apiUrl),
			self.GetByJwt(),
			&GetAccountWalletsResult{},
			callback,
		)
	})
}

type CircleUserToken struct {
	UserToken     string `json:"user_token"`
	EncryptionKey string `json:"encryption_key"`
}

type CircleWalletInfo struct {
	WalletId             string `json:"wallet_id"`
	TokenId              string `json:"token_id"`
	Blockchain           string `json:"blockchain"`
	BlockchainSymbol     string `json:"blockchain_symbol"`
	CreateDate           string `json:"create_date"`
	BalanceUsdcNanoCents int64  `json:"balance_usdc_nano_cents"`
	// Address is the wallet's on-chain address
	Address string `json:"address"`
}

type WalletBalanceCallback connect.ApiCallback[*WalletBalanceResult]

type WalletBalanceResult struct {
	WalletInfo *CircleWalletInfo `json:"wallet_info,omitempty"`
}

// Deprecated: removed with the next module path.
func (self *Api) WalletBalance(callback WalletBalanceCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/wallet/balance", self.apiUrl),
			self.GetByJwt(),
			&WalletBalanceResult{},
			callback,
		)
	})
}

type GetAccountPaymentsCallback connect.ApiCallback[*GetNetworkAccountPaymentsResult]

// The network's past USDC payouts. USDC provider payouts ended on 2026-11-12
// and every unsent payout was closed, so a payment that is not completed is
// not paid and never will be: read the list as history, never as pending.

type GetNetworkAccountPaymentsError struct {
	Message string `json:"message"`
}

type GetNetworkAccountPaymentsResult struct {
	AccountPayments *AccountPaymentsList            `json:"account_payments,omitempty"`
	Error           *GetNetworkAccountPaymentsError `json:"error,omitempty"`
}

func (self *Api) GetAccountPayments(callback GetAccountPaymentsCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/payments", self.apiUrl),
			self.GetByJwt(),
			&GetNetworkAccountPaymentsResult{},
			callback,
		)
	})
}

type WalletCircleTransferOutCallback connect.ApiCallback[*WalletCircleTransferOutResult]

type WalletCircleTransferOutArgs struct {
	// Persist this id with the intent before calling the API; reuse it on every
	// retry/restart. A distinct intended transfer needs a distinct id.
	RequestId           *Id    `json:"request_id"`
	ToAddress           string `json:"to_address"`
	AmountUsdcNanoCents int64  `json:"amount_usdc_nano_cents"`
	Terms               bool   `json:"terms"`
}

type WalletCircleTransferOutResult struct {
	RequestId       *Id                           `json:"request_id,omitempty"`
	ChallengeStatus string                        `json:"challenge_status,omitempty"`
	UserToken       *CircleUserToken              `json:"user_token,omitempty"`
	ChallengeId     string                        `json:"challenge_id,omitempty"`
	Error           *WalletCircleTransferOutError `json:"error,omitempty"`
}

type WalletCircleTransferOutError struct {
	Message string `json:"message"`
}

// Construct once per user intent, then durably save these arguments before
// submission. Reconstruct from saved JSON on restart rather than calling again.
func NewWalletCircleTransferOutArgs(toAddress string, amountUsdcNanoCents NanoCents, terms bool) *WalletCircleTransferOutArgs {
	return &WalletCircleTransferOutArgs{RequestId: NewId(), ToAddress: toAddress, AmountUsdcNanoCents: amountUsdcNanoCents, Terms: terms}
}

var ErrWalletCircleTransferRequestId = errors.New("wallet transfer requires a persisted caller request_id; reuse it for every retry")

// Deprecated: removed with the next module path.
func (self *Api) WalletCircleTransferOut(walletCircleTransferOut *WalletCircleTransferOutArgs, callback WalletCircleTransferOutCallback) {
	if walletCircleTransferOut == nil || walletCircleTransferOut.RequestId == nil || walletCircleTransferOut.RequestId.id == ([16]byte{}) {
		go connect.HandleError(func() { callback.Result(nil, ErrWalletCircleTransferRequestId) })
		return
	}
	// Freeze this asynchronous call's fields without changing the caller's
	// persisted intent or allocating a new request id inside a transport retry.
	args := *walletCircleTransferOut
	requestId := *args.RequestId
	args.RequestId = &requestId
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/wallet/circle-transfer-out", self.apiUrl),
			&args,
			self.GetByJwt(),
			&WalletCircleTransferOutResult{},
			callback,
		)
	})
}

type Subscription struct {
	SubscriptionId *Id    `json:"subscription_id"`
	Store          string `json:"store"`
	Plan           string `json:"plan"`
}

type TransferBalance struct {
	BalanceId             *Id    `json:"balance_id"`
	NetworkId             *Id    `json:"network_id"`
	StartTime             string `json:"start_time"`
	EndTime               string `json:"end_time"`
	StartBalanceByteCount int64  `json:"start_balance_byte_count"`
	// how much money the platform made after subtracting fees. The wire name
	// is `net_revenue_nano_cents` (an earlier tag, `net_revenue`, never
	// matched the server and left this 0 in every app).
	NetRevenue int64 `json:"net_revenue_nano_cents"`
	// the subsidized part of NetRevenue
	SubsidyNetRevenue int64 `json:"subsidy_net_revenue_nano_cents,omitempty"`
	BalanceByteCount  int64 `json:"balance_byte_count"`
	// PurchaseToken is the store purchase the balance came from, when any
	PurchaseToken string `json:"purchase_token,omitempty"`
	// Paid means the balance carries revenue. It is NOT the same as Pro: a
	// data code is paid but data-only.
	Paid bool `json:"paid,omitempty"`
	// Pro means the balance carries the Pro entitlement. A network is Pro iff
	// it has an in-window balance with this set.
	Pro bool `json:"pro,omitempty"`
}

type SubscriptionBalanceCallback connect.ApiCallback[*SubscriptionBalanceResult]

type SubscriptionBalanceResult struct {
	/*
	 * StartBalanceByteCount - The available balance the user starts the day with
	 */
	StartBalanceByteCount int64 `json:"start_balance_byte_count"`
	/**
	 * BalanceByteCount - The remaining balance the user has available
	 */
	BalanceByteCount int64 `json:"balance_byte_count"`
	/**
	 * OpenTransferByteCount - The total number of bytes tied up in open transfers
	 */
	OpenTransferByteCount int64 `json:"open_transfer_byte_count"`
	/**
	 * CurrentSubscription - ONE of the active subscriptions, or nil. Shipped apps
	 * read this as the plan indicator, so it keeps its exact single-value meaning;
	 * it cannot name more than one store. Use Subscriptions for the full set.
	 */
	CurrentSubscription *Subscription `json:"current_subscription,omitempty"`
	/**
	 * Subscriptions - EVERY store currently billing this network, one entry per
	 * store, so each can be offered its own cancel path. Subscribing on two stores
	 * means being charged by both, and each is cancelled only where it was bought.
	 *
	 * A list rather than a slice because gomobile binds neither slices of struct
	 * pointers nor slices of slices (same reason as ActiveTransferBalances).
	 */
	Subscriptions          *SubscriptionList    `json:"subscriptions,omitempty"`
	ActiveTransferBalances *TransferBalanceList `json:"active_transfer_balances,omitempty"`
	// The server's `pending_payout_usd_nano_cents` is not read: it was the USDC
	// not yet paid out, and USDC provider payouts ended on 2026-11-12 with every
	// unsent payout closed, so no app may show it as pending.
	UpdateTime string `json:"update_time"`
	/**
	 * Guest - the network has no login method (a legacy guest network). The
	 * server reads it from the live auth methods, so unlike the jwt's
	 * guest_mode claim (which every token refresh clears) it is still true for
	 * a refreshed guest, and false once a login method is added with AddAuth.
	 * False from an older server.
	 */
	Guest bool `json:"guest,omitempty"`
	// GuestCanPay - the server takes a guest's payment before a sign-in is
	// added (GuestSignInFor). Sent while Guest is true; false from an older
	// server, which refuses it.
	GuestCanPay bool `json:"guest_can_pay,omitempty"`
	// PaidWithoutSignIn - the network has no login method and holds something
	// it paid for, so it is asked to add one.
	PaidWithoutSignIn bool `json:"paid_without_sign_in,omitempty"`
	// Team - the network is a Team, whose own plan takes the place of Pro:
	// nothing offers it Pro (SubscriptionStateTracker.CanBuyPro). False from an
	// older server.
	Team bool `json:"team,omitempty"`

	// ----- the onboarding plan fields (onboarding_api.go) -----
	// PriceTier is the caller's regional price tier (an estimate unless the
	// source is a storefront or a billing country); nil from an older server.
	PriceTier *PriceTier `json:"price_tier,omitempty"`
	// OnboardingOffer is the caller's welcome offer; nil when none was issued.
	OnboardingOffer *OnboardingOffer `json:"onboarding_offer,omitempty"`
	// WinbackOffer is the caller's win-back offer, the monthly plan's first
	// month at a discount for a network that paid before; nil when there is
	// none, and from an older server.
	WinbackOffer *WinbackOffer `json:"winback_offer,omitempty"`
	// Experiments is the caller's variant per experiment surface; nil when no
	// experiment runs.
	Experiments *ExperimentAssignmentList `json:"experiments,omitempty"`
	// ReengageHighlights are the dated "what changed" items, one entry per
	// platform each reached, for the in-app re-engagement copy
	// (ReengageInApp.SetPlan); nil from an older server.
	ReengageHighlights *ReengageHighlightList `json:"reengage_highlights,omitempty"`

	// ----- crypto payments (crypto_pay_api.go) -----
	// CryptoAssets are the coins the network can pay in now and what each
	// sells (PaymentMethods, CryptoPaymentTabs): never one whose quotes the
	// server refuses for now, which the tabs grey out. nil when there is none,
	// and from an older server, so no crypto method is offered then.
	CryptoAssets *CryptoPaymentAssetList `json:"crypto_assets,omitempty"`
	// CryptoUnavailableAssets are the coins that are on but cannot be quoted
	// now (GET /pay/crypto/assets' unavailable_assets), each with its
	// unavailable_reason: never offered, and passed beside CryptoAssets to
	// CryptoPaymentTabs, which shows them greyed out ("Temporarily
	// unavailable") instead of leaving them out. nil when there is none, and
	// from a server before 2026-11-10.
	CryptoUnavailableAssets *CryptoPaymentAssetList `json:"crypto_unavailable_assets,omitempty"`
	// CryptoTerm is the network's latest one-time crypto credit whose grace
	// has not ended, for the renewal notice (CryptoTermNoticeDue); nil when
	// there is none.
	CryptoTerm *CryptoTerm `json:"crypto_term,omitempty"`

	// ----- failed renewals -----
	// PaymentPastDue is set while a store retries a payment that did not go
	// through: a renewal, or a free trial's first charge (a declined card on
	// Stripe). Apps show the payment failed notice from it
	// (SubscriptionState.PaymentFailed). nil when no payment is failing, and
	// from an older server.
	PaymentPastDue *PaymentPastDue `json:"payment_past_due,omitempty"`

	// ----- a crypto payment beside another plan -----
	// CryptoOtherPlan is the other plan of a network whose crypto payment was
	// credited while that plan renewed: we turned its renewal off, or the user
	// has to. Apps show the other-plan notice from it
	// (SubscriptionState.OtherPlan). nil when there is nothing to say, and from
	// an older server.
	CryptoOtherPlan *CryptoOtherPlan `json:"crypto_other_plan,omitempty"`
	// CardOtherPlan is the same after a card payment: the plan that renewed
	// when it was credited.
	CardOtherPlan *CryptoOtherPlan `json:"card_other_plan,omitempty"`

	// ----- buying more Pro while Pro runs -----
	// PaidTimeEnd is when a year bought now with a card or a coin would start,
	// RFC 3339, while time already paid for pushes it back; "" when nothing
	// does (only a trial, a grant or a grace period is left), and from an older
	// server.
	PaidTimeEnd string `json:"paid_time_end,omitempty"`
	// StoreOverlapAdded - the server adds the days an App Store or Google Play
	// year runs beside time already paid for to that time's end, so no paid
	// time is lost. False from an older server.
	StoreOverlapAdded bool `json:"store_overlap_added,omitempty"`
}

// The plan beside a credited crypto or card payment
// (SubscriptionBalanceResult.CryptoOtherPlan and CardOtherPlan).
type CryptoOtherPlan struct {
	// the store that bills it: stripe | apple | google | gamma
	Store string `json:"store"`
	// it is a free trial
	Trial bool `json:"trial,omitempty"`
	// true: we turned its renewal off because of the payment. false: it still
	// renews, and only the user can stop it.
	RenewalOff bool `json:"renewal_off"`
	// when the payment was credited, RFC 3339
	CreditTime string `json:"credit_time"`
	// when its paid time or trial ends, RFC 3339; while it renews, also its
	// next charge
	EndTime string `json:"end_time,omitempty"`
	// where the user cancels it: the store's subscription page, and ur.io's
	// Manage subscription for stripe
	ManageUrl string `json:"manage_url,omitempty"`
}

// A payment that did not go through, which the store is retrying
// (SubscriptionBalanceResult.PaymentPastDue).
type PaymentPastDue struct {
	// the store retrying the payment: "stripe"
	Store string `json:"store"`
	// when the payment first failed, RFC 3339
	FailTime string `json:"fail_time"`
	// where the customer updates the payment method: ur.io's Manage
	// Subscription, whose "Update payment method" opens the store's billing
	// portal for the signed-in network
	UpdatePaymentUrl string `json:"update_payment_url"`
	// the failing invoice's Stripe-hosted page, where the same or another
	// card pays it at once ("Retry payment"); "" when none is on file, and
	// from an older server
	PaymentUrl string `json:"payment_url,omitempty"`
	// the failing payment is a free trial's first charge, not the renewal of
	// a period that was paid; false from an older server
	FirstCharge bool `json:"first_charge,omitempty"`
}

// ExperimentVariant is the caller's variant on a surface, "" when no
// experiment runs on it (see ExperimentAssignmentList.IsHoldout for the
// in-app offer's surfaces).
func (self *SubscriptionBalanceResult) ExperimentVariant(surface string) string {
	if self.Experiments == nil {
		return ""
	}
	return self.Experiments.VariantForSurface(surface)
}

// IsHoldout reports whether the caller is held out on a surface (the regular
// plan picker, no offer screen, for the in-app offer surfaces).
func (self *SubscriptionBalanceResult) IsHoldout(surface string) bool {
	if self.Experiments == nil {
		return false
	}
	return self.Experiments.IsHoldout(surface)
}

// OfferActive reports whether the welcome offer can be redeemed now: the
// server answered it active and it has not expired since on the device clock
// (OnboardingOffer.IsRedeemable).
func (self *SubscriptionBalanceResult) OfferActive() bool {
	return self.OnboardingOffer != nil && self.OnboardingOffer.IsRedeemable()
}

func (self *Api) SubscriptionBalance(callback SubscriptionBalanceCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/subscription/balance", self.apiUrl),
			self.GetByJwt(),
			&SubscriptionBalanceResult{},
			callback,
		)
	})
}

/**
 * Create subscription payment id
 */

type SubscriptionCreatePaymentIdCallback connect.ApiCallback[*SubscriptionCreatePaymentIdResult]

type SubscriptionCreatePaymentIdArgs struct {
}

type SubscriptionCreatePaymentIdResult struct {
	SubscriptionPaymentId *Id                               `json:"subscription_payment_id,omitempty"`
	Error                 *SubscriptionCreatePaymentIdError `json:"error,omitempty"`
}

type SubscriptionCreatePaymentIdError struct {
	Message string `json:"message"`
}

func (self *Api) SubscriptionCreatePaymentId(createPaymentId *SubscriptionCreatePaymentIdArgs, callback SubscriptionCreatePaymentIdCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/subscription/create-payment-id", self.apiUrl),
			createPaymentId,
			self.GetByJwt(),
			&SubscriptionCreatePaymentIdResult{},
			callback,
		)
	})
}

/**
 * Get network user
 */

type GetNetworkUserError struct {
	Message string `json:"message"`
}

type GetNetworkUserResult struct {
	NetworkUser *NetworkUser         `json:"network_user,omitempty"`
	Error       *GetNetworkUserError `json:"error,omitempty"`
}

type GetNetworkUserCallback connect.ApiCallback[*GetNetworkUserResult]

func (self *Api) GetNetworkUser(callback GetNetworkUserCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/network/user", self.apiUrl),
			self.GetByJwt(),
			&GetNetworkUserResult{},
			callback,
		)
	})
}

/**
 * Update Network User
 **/

type NetworkUserUpdateArgs struct {
	NetworkName string `json:"network_name"`
}

type NetworkUserUpdateError struct {
	Message string `json:"message"`
}

type NetworkUserUpdateResult struct {
	Error *NetworkUserUpdateError `json:"error,omitempty"`
}

type NetworkUserUpdateCallback connect.ApiCallback[*NetworkUserUpdateResult]

func (self *Api) NetworkUserUpdate(updateNetworkUser *NetworkUserUpdateArgs, callback NetworkUserUpdateCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/user/update", self.apiUrl),
			updateNetworkUser,
			self.GetByJwt(),
			&NetworkUserUpdateResult{},
			callback,
		)
	})
}

/**
 * Get network referral code
 */

type GetNetworkReferralCodeResult struct {
	ReferralCode   string `json:"referral_code,omitempty"`
	TotalReferrals int    `json:"total_referrals"`
	// The referral program terms, from the server's pro.yml: the one place the
	// cap and bonus live. All zero when the server reports none (no pro.yml: no
	// cap, no grant); apps keep their display defaults then.
	MaxReferrals          int   `json:"max_referrals"`
	BonusPerReferralBytes int64 `json:"bonus_per_referral_bytes"`
	ReferredBonusBytes    int64 `json:"referred_bonus_bytes"`
	BonusPeriodSeconds    int64 `json:"bonus_period_seconds"`
	// HasReferralNetwork says this network is a referee and therefore receives
	// ReferredBonusBytes even when it has no outgoing referrals.
	HasReferralNetwork bool                         `json:"has_referral_network"`
	Error              *GetNetworkReferralCodeError `json:"error,omitempty"`
}

// BonusGibPerDay is the referrer's bonus per referral as whole GiB per day,
// the number the apps print ("+3 GiB/day"). 0 when the server reports no terms.
func (self *GetNetworkReferralCodeResult) BonusGibPerDay() int64 {
	return referralGibPerDay(self.BonusPerReferralBytes, self.BonusPeriodSeconds)
}

// ReferredBonusGibPerDay is the referred network's bonus as whole GiB per day.
// 0 when the server reports no terms.
func (self *GetNetworkReferralCodeResult) ReferredBonusGibPerDay() int64 {
	return referralGibPerDay(self.ReferredBonusBytes, self.BonusPeriodSeconds)
}

// PaidReferrals is how many of totalReferrals the network is paid for: the
// count capped at MaxReferrals, or the whole count when there is no cap.
func (self *GetNetworkReferralCodeResult) PaidReferrals(totalReferrals int64) int64 {
	if totalReferrals < 0 {
		return 0
	}
	if 0 < self.MaxReferrals && int64(self.MaxReferrals) < totalReferrals {
		return int64(self.MaxReferrals)
	}
	return totalReferrals
}

// referralGibPerDay converts a grant of byteCount per periodSeconds to whole GiB
// per day, rounded; 0 when either is unknown.
func referralGibPerDay(byteCount int64, periodSeconds int64) int64 {
	if byteCount <= 0 || periodSeconds <= 0 {
		return 0
	}
	perDay := float64(byteCount) * float64(24*60*60) / float64(periodSeconds)
	return int64(math.Round(perDay / float64(int64(1)<<30)))
}

type GetNetworkReferralCodeError struct {
	Message string `json:"message"`
}

type GetNetworkReferralCodeCallback connect.ApiCallback[*GetNetworkReferralCodeResult]

func (self *Api) GetNetworkReferralCode(
	callback GetNetworkReferralCodeCallback,
) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/referral-code", self.apiUrl),
			self.GetByJwt(),
			&GetNetworkReferralCodeResult{},
			callback,
		)
	})
}

/**
 * Validate referral code
 */

type ValidateReferralCodeArgs struct {
	ReferralCode string `json:"referral_code"`
}

type ValidateReferralCodeResult struct {
	IsValid  bool      `json:"is_valid"`
	IsCapped bool      `json:"is_capped"`
	Error    *ApiError `json:"error,omitempty"`
}

type ValidateReferralCodeCallback connect.ApiCallback[*ValidateReferralCodeResult]

func (self *Api) ValidateReferralCode(
	validateReferralCode *ValidateReferralCodeArgs,
	callback ValidateReferralCodeCallback,
) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/referral-code/validate", self.apiUrl),
			validateReferralCode,
			self.GetByJwt(),
			&ValidateReferralCodeResult{},
			callback,
		)
	})
}

/**
 * Update network referral
 * Users can edit their referral code to associate with a different parent network.
 */

type SetNetworkReferralArgs struct {
	ReferralCode string `json:"referral_code"`
}

type SetNetworkReferralError struct {
	Message string `json:"message"`
}

type SetNetworkReferralResult struct {
	Error *SetNetworkReferralError `json:"error,omitempty"`
}

type SetNetworkReferralCallback connect.ApiCallback[*SetNetworkReferralResult]

func (self *Api) SetNetworkReferral(
	args *SetNetworkReferralArgs,
	callback SetNetworkReferralCallback,
) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/set-referral", self.apiUrl),
			args,
			self.GetByJwt(),
			&SetNetworkReferralResult{},
			callback,
		)
	})
}

/**
 * Get referral network
 * This returns the parent referral network of the current network.
 */

type ReferralNetwork struct {
	Id   *Id    `json:"id"`
	Name string `json:"name"`
}

type GetReferralNetworkError struct {
	Message string `json:"message"`
}

type GetReferralNetworkResult struct {
	Network *ReferralNetwork         `json:"network,omitempty"`
	Error   *GetReferralNetworkError `json:"error,omitempty"`
}

type GetReferralNetworkCallback connect.ApiCallback[*GetReferralNetworkResult]

func (self *Api) GetReferralNetwork(callback GetReferralNetworkCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/referral-network", self.apiUrl),
			self.GetByJwt(),
			&GetReferralNetworkResult{},
			callback,
		)
	})
}

/**
 * Unlink parent referral network from account
 */
type UnlinkReferralNetworkResult struct {
}

type UnlinkReferralNetworkCallback connect.ApiCallback[*UnlinkReferralNetworkResult]

func (self *Api) UnlinkReferralNetwork(
	callback UnlinkReferralNetworkCallback,
) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/unlink-referral-network", self.apiUrl),
			self.GetByJwt(),
			&UnlinkReferralNetworkResult{},
			callback,
		)
	})
}

/**
 * Remove wallet
 */

type RemoveWalletError struct {
	Message string `json:"message"`
}

type RemoveWalletResult struct {
	Success bool               `json:"success"`
	Error   *RemoveWalletError `json:"error,omitempty"`
}

type RemoveWalletArgs struct {
	WalletId string `json:"wallet_id"`
}

type RemoveWalletCallback connect.ApiCallback[*RemoveWalletResult]

func (self *Api) RemoveWallet(
	removeWallet *RemoveWalletArgs,
	callback RemoveWalletCallback,
) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/wallets/remove", self.apiUrl),
			removeWallet,
			self.GetByJwt(),
			&RemoveWalletResult{},
			callback,
		)
	})
}

/**
 * Send feedback
 */

type FeedbackSendArgs struct {
	// Deprecated: removed with the next module path.
	Uses      *FeedbackSendUses  `json:"uses,omitempty"`
	Needs     *FeedbackSendNeeds `json:"needs"`
	StarCount int                `json:"star_count"`
	// the why= of the campaign email's feedback link that opened the form, ""
	// when none did. SendFeedback sends it only as one of the emails' reason
	// ids (feedback_email_reason.go), never as free text.
	EmailReason string `json:"email_reason,omitempty"`
}

// FeedbackSendUses is how the user uses URnetwork (the feedback form's
// "I use it for" line)
type FeedbackSendUses struct {
	Personal bool `json:"personal"`
	Business bool `json:"business"`
}

// FeedbackSendNeeds is what the user needs from URnetwork: the free text Other,
// and the tick boxes of a form that no app shows any more, which are removed
// with the next module path
type FeedbackSendNeeds struct {
	Private          bool   `json:"private"`
	Safe             bool   `json:"safe"`
	Global           bool   `json:"global"`
	Collaborate      bool   `json:"collaborate"`
	AppControl       bool   `json:"app_control"`
	BlockDataBrokers bool   `json:"block_data_brokers"`
	BlockAds         bool   `json:"block_ads"`
	Focus            bool   `json:"focus"`
	ConnectServers   bool   `json:"connect_servers"`
	RunServers       bool   `json:"run_servers"`
	PreventCyber     bool   `json:"prevent_cyber"`
	Audit            bool   `json:"audit"`
	ZeroTrust        bool   `json:"zero_trust"`
	Visualize        bool   `json:"visualize"`
	Other            string `json:"other"`
}

type FeedbackSendResult struct {
	FeedbackId *Id `json:"feedback_id"`
}

type SendFeedbackCallback connect.ApiCallback[*FeedbackSendResult]

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, which stores no second feedback and is answered
// with the first one's id, which the log upload names.
func (self *Api) SendFeedback(
	sendFeedback *FeedbackSendArgs,
	callback SendFeedbackCallback,
) {
	// whatever the caller set, only an email's reason id goes out
	if sendFeedback != nil {
		args := *sendFeedback
		args.EmailReason = feedbackEmailReason(args.EmailReason)
		sendFeedback = &args
	}
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/feedback/send-feedback", self.apiUrl),
			sendFeedback,
			self.GetByJwt(),
			&FeedbackSendResult{},
			callback,
		)
	})
}

/**
 * Update Account Preferences
 */

type AccountPreferencesSetArgs struct {
	ProductUpdates bool `json:"product_updates"`
	// the address product updates go to, for a network with no email login
	// (ProductUpdatesView.ShowsEmail): it goes with the tick turned on and its
	// consent, and is mailed only once the address confirms it. "" leaves the
	// address on file alone. Make the args with NewProductUpdatesSetArgs.
	ProductUpdatesEmail string `json:"product_updates_email,omitempty"`
	// what the person agreed to, recorded with the address
	Consent *ProductUpdatesConsent `json:"consent,omitempty"`
}

// ProductUpdatesConsent is the consent the tick records with an address: the
// consent text the app showed and where. The server adds the time and the
// country of the request's address.
type ProductUpdatesConsent struct {
	// ProductUpdatesConsentTextVersion: the exact words shown
	TextVersion string `json:"text_version"`
	// an EventPlatform* value
	Platform   string `json:"platform"`
	AppVersion string `json:"app_version"`
	// the app's language, a BCP 47 tag
	Locale string `json:"locale"`
	// where the tick was turned on (ProductUpdatesSurface*)
	Surface string `json:"surface"`
}

type AccountPreferencesSetResult struct {
	// the preferences after the change; nil from a server that predates the
	// email opt-in
	Preferences *AccountPreferencesGetResult `json:"preferences,omitempty"`
	// a refused address (ProductUpdatesEmailError*), with the preferences as
	// they were
	Error *AccountPreferencesSetError `json:"error,omitempty"`
}

type AccountPreferencesSetError struct {
	// ProductUpdatesEmailError*
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

type AccountPreferencesSetCallback connect.ApiCallback[*AccountPreferencesSetResult]

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, and is answered with the preferences the first
// request set, rather than ProductUpdatesEmailErrorRateLimited once it mailed
// the address's confirmation. A user who changes them again calls again, with
// a new key.
func (self *Api) AccountPreferencesUpdate(
	accountPreferences *AccountPreferencesSetArgs,
	callback AccountPreferencesSetCallback,
) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/preferences/set-preferences", self.apiUrl),
			accountPreferences,
			self.GetByJwt(),
			&AccountPreferencesSetResult{},
			callback,
		)
	})
}

/**
 * Fetch Account Preferences
 **/

type AccountPreferencesGetResult struct {
	ProductUpdates bool `json:"product_updates,omitempty"`
	// where product updates go; nil from a server that predates the email
	// opt-in, which leaves the plain tick
	ProductUpdatesEmail *ProductUpdatesEmailState `json:"product_updates_email,omitempty"`
}

// ProductUpdatesEmailState is where a network's product updates go: its email
// login, or else the address on file for them, mailed once confirmed.
type ProductUpdatesEmailState struct {
	// the network signs in with an email address, and product updates go
	// there: no address is asked for
	EmailLogin bool `json:"email_login,omitempty"`
	// the address on file, "" for none
	Email string `json:"email,omitempty"`
	// the address confirmed it from the confirmation email
	Confirmed bool `json:"confirmed,omitempty"`
	// RFC 3339; when the last confirmation email went out, "" before the
	// first
	ConfirmSentAt string `json:"confirm_sent_at,omitempty"`
}

type AccountPreferencesGetCallback connect.ApiCallback[*AccountPreferencesGetResult]

func (self *Api) AccountPreferencesGet(callback AccountPreferencesGetCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/preferences", self.apiUrl),
			self.GetByJwt(),
			&AccountPreferencesGetResult{},
			callback,
		)
	})
}

/**
 * The epoch earnings email setting
 **/

// EpochEarningsEmailResult is the earnings email setting (GET
// /preferences/epoch-earnings-email). The earnings email goes to the network
// admin's email login after each epoch the network earned in, until the
// address turns it off here or with the email's one-click unsubscribe link.
type EpochEarningsEmailResult struct {
	// the network signs in with an email, where the earnings email goes;
	// without one no earnings email is sent and the setting does not apply
	EmailLogin bool `json:"email_login,omitempty"`
	// the earnings email goes to the email login
	EpochEarningsEmail bool `json:"epoch_earnings_email,omitempty"`
}

type EpochEarningsEmailGetCallback connect.ApiCallback[*EpochEarningsEmailResult]

// EpochEarningsEmailGet reads the earnings email setting. An api that
// predates the setting answers 404, an error.
func (self *Api) EpochEarningsEmailGet(callback EpochEarningsEmailGetCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/preferences/epoch-earnings-email", self.apiUrl),
			self.GetByJwt(),
			&EpochEarningsEmailResult{},
			callback,
		)
	})
}

type EpochEarningsEmailSetArgs struct {
	// true turns the earnings email on, false turns it off
	EpochEarningsEmail bool `json:"epoch_earnings_email"`
}

// EpochEarningsEmailSetResult is the setting after the change, or as it is
// with a refusal.
type EpochEarningsEmailSetResult struct {
	EmailLogin         bool                        `json:"email_login,omitempty"`
	EpochEarningsEmail bool                        `json:"epoch_earnings_email,omitempty"`
	Error              *EpochEarningsEmailSetError `json:"error,omitempty"`
}

type EpochEarningsEmailSetError struct {
	// EarningsEmailError*
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

type EpochEarningsEmailSetCallback connect.ApiCallback[*EpochEarningsEmailSetResult]

// EpochEarningsEmailUpdate turns the earnings email on or off for the
// network's email login (POST /preferences/set-epoch-earnings-email, an
// account preference: it carries the network credential).
func (self *Api) EpochEarningsEmailUpdate(
	args *EpochEarningsEmailSetArgs,
	callback EpochEarningsEmailSetCallback,
) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/preferences/set-epoch-earnings-email", self.apiUrl),
			args,
			self.GetByJwt(),
			&EpochEarningsEmailSetResult{},
			callback,
		)
	})
}

/**
 * Fetch Provider Transfer Stats
 **/

type TransferStatsResult struct {
	PaidBytesProvided   int64 `json:"paid_bytes_provided"`
	UnpaidBytesProvided int64 `json:"unpaid_bytes_provided"`
}

type GetTransferStatsCallback connect.ApiCallback[*TransferStatsResult]

func (self *Api) GetTransferStats(callback GetTransferStatsCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/transfer/stats", self.apiUrl),
			self.GetByJwt(),
			&TransferStatsResult{},
			callback,
		)
	})
}

/**
 * Auth Code Login
 * https://docs.ur.io/api/api-reference/auth/code-login
 */

type AuthCodeLoginArgs struct {
	RequestId *Id    `json:"request_id,omitempty"`
	AuthCode  string `json:"auth_code"`
}

type AuthCodeLoginResult struct {
	Jwt   string    `json:"by_jwt"`
	Error *ApiError `json:"error,omitempty"`
}

type AuthCodeLoginCallback connect.ApiCallback[*AuthCodeLoginResult]

// A code redemption's body and transport. One call is one operation, whose
// key is the body's request id unless the caller set one. The server redeems
// the code once per request id and answers a repeat of the id with the
// session the first minted, so a request whose answer is lost, resent by the
// transport or retried inside the call, is answered with that session, rather
// than refused as a used code (a single-use code) or answered with a second
// session (a code of several uses). A user who tries again calls again, with a
// new id. The key sits under the refusal reader, so it sees the transport's
// own outcome.
func (self *Api) authCodeLoginOperation(args *AuthCodeLoginArgs) (*AuthCodeLoginArgs, connect.HttpPostRawFunction) {
	operation := connect.NewIdempotentOperation(self.idempotentOperationSettings)
	if args != nil && args.RequestId == nil {
		// a key is a UUID (connect api_idempotency.go), which an id reads
		if requestId, err := connect.ParseId(operation.Key()); err == nil {
			copy := *args
			copy.RequestId = newId(requestId)
			args = &copy
		}
	}
	return args, sessionLimitRefusalHttpPostRaw(operation.HttpPostRaw(self.getHttpPostRaw()))
}

func (self *Api) AuthCodeLogin(args *AuthCodeLoginArgs, callback AuthCodeLoginCallback) {
	noteCantReachSignIn()
	runAsyncApiRequest[*AuthCodeLoginResult](callback, func(callback connect.ApiCallback[*AuthCodeLoginResult]) {
		args, httpPostRaw := self.authCodeLoginOperation(args)
		connect.HttpPostWithRawFunction(
			self.ctx,
			httpPostRaw,
			fmt.Sprintf("%s/auth/code-login", self.apiUrl),
			args,
			self.GetByJwt(),
			&AuthCodeLoginResult{},
			callback,
		)
	})
}

//gomobile:noexport
func (self *Api) AuthCodeLoginSyncWithContext(ctx context.Context, args *AuthCodeLoginArgs) (*AuthCodeLoginResult, error) {
	noteCantReachSignIn()
	args, httpPostRaw := self.authCodeLoginOperation(args)
	return connect.HttpPostWithRawFunction(
		ctx,
		httpPostRaw,
		fmt.Sprintf("%s/auth/code-login", self.apiUrl),
		args,
		self.GetByJwt(),
		&AuthCodeLoginResult{},
		connect.NewNoopApiCallback[*AuthCodeLoginResult](),
	)
}

/**
 * Auth code create
 */

type AuthCodeCreateArgs struct {
	DurationMinutes float64 `json:"duration_minutes,omitempty"`
	Uses            int     `json:"uses,omitempty"`
	// Roles and Principal are carried by every login minted from this code
	// (see AuthNetworkClientArgs.Roles). Only a network-level session may
	// set them; when omitted the session's own are inherited.
	Roles     *StringList `json:"roles,omitempty"`
	Principal string      `json:"principal,omitempty"`
}

type AuthCodeCreateResult struct {
	AuthCode        string               `json:"auth_code,omitempty"`
	DurationMinutes float64              `json:"duration_minutes,omitempty"`
	Uses            int                  `json:"uses,omitempty"`
	Error           *AuthCodeCreateError `json:"error,omitempty"`
}

type AuthCodeCreateError struct {
	AuthCodeLimitExceeded bool   `json:"auth_code_limit_exceeded,omitempty"`
	Message               string `json:"message,omitempty"`
}

type AuthCodeCreateCallback connect.ApiCallback[*AuthCodeCreateResult]

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, which mints no second code and is answered with
// the first.
func (self *Api) AuthCodeCreate(
	codeCreateArgs *AuthCodeCreateArgs,
	callback AuthCodeCreateCallback,
) {
	runAsyncApiRequest[*AuthCodeCreateResult](callback, func(callback connect.ApiCallback[*AuthCodeCreateResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/auth/code-create", self.apiUrl),
			codeCreateArgs,
			self.GetByJwt(),
			&AuthCodeCreateResult{},
			callback,
		)
	})
}

/**
 * Guest upgrade to brand new network
 */

type UpgradeGuestCallback connect.ApiCallback[*UpgradeGuestResult]

type UpgradeGuestArgs struct {
	UserAuth    string          `json:"user_auth,omitempty"`
	AuthJwt     string          `json:"auth_jwt,omitempty"`
	AuthJwtType string          `json:"auth_jwt_type,omitempty"`
	Password    string          `json:"password,omitempty"`
	NetworkName string          `json:"network_name,omitempty"`
	WalletAuth  *WalletAuthArgs `json:"wallet_auth,omitempty"`
}

type UpgradeGuestNetwork struct {
	ByJwt string `json:"by_jwt,omitempty"`
}

type UpgradeGuestResult struct {
	Network              *UpgradeGuestNetwork            `json:"network,omitempty"`
	VerificationRequired *UpgradeGuestResultVerification `json:"verification_required,omitempty"`
	Error                *UpgradeGuesteResultError       `json:"error,omitempty"`
}

type UpgradeGuestResultVerification struct {
	UserAuth string `json:"user_auth"`
}

type UpgradeGuesteResultError struct {
	Message string `json:"message"`
}

// UpgradeGuest upgraded a guest network to a brand new named network.
//
// Deprecated: the server route POST /auth/upgrade-guest was removed (server
// commit 340d828a, 2026-07-15) with no remaining handler, so every call
// 404s. The method now fails immediately with a clear error instead of
// making the doomed round-trip. It is kept only for ABI compatibility; there
// is currently no supported guest-conversion path through the SDK.
func (self *Api) UpgradeGuest(upgradeGuest *UpgradeGuestArgs, callback UpgradeGuestCallback) {
	runAsyncApiRequest[*UpgradeGuestResult](callback, func(callback connect.ApiCallback[*UpgradeGuestResult]) {
		callback.Result(nil, errGuestUpgradeRouteRemoved)
	})
}

/**
 * Merge guest account with existing account
 */

type UpgradeGuestExistingCallback connect.ApiCallback[*UpgradeGuestExistingResult]

type UpgradeGuestExistingArgs struct {
	UserAuth    string          `json:"user_auth,omitempty"`
	Password    string          `json:"password,omitempty"`
	AuthJwt     string          `json:"auth_jwt,omitempty"`
	AuthJwtType string          `json:"auth_jwt_type,omitempty"`
	WalletAuth  *WalletAuthArgs `json:"wallet_auth,omitempty"`
}

type UpgradeGuestExistingNetwork struct {
	ByJwt string `json:"by_jwt,omitempty"`
}

type UpgradeGuestExistingResultVerification struct {
	UserAuth string `json:"user_auth"`
}

type UpgradeGuesteExistingResultError struct {
	Message string `json:"message"`
}

type UpgradeGuestExistingResult struct {
	Network              *UpgradeGuestExistingNetwork            `json:"network,omitempty"`
	VerificationRequired *UpgradeGuestExistingResultVerification `json:"verification_required,omitempty"`
	Error                *UpgradeGuesteExistingResultError       `json:"error,omitempty"`
}

// errGuestUpgradeRouteRemoved is the immediate failure for the deprecated
// guest-upgrade methods, replacing the confusing 404 round-trip the removed
// server routes would produce.
var errGuestUpgradeRouteRemoved = errors.New(
	"guest upgrade is no longer supported: the /auth/upgrade-guest and " +
		"/auth/upgrade-guest-existing server routes were removed " +
		"(server commit 340d828a); this call fails without contacting the server",
)

// UpgradeGuestExisting merged a guest network into an existing account.
//
// Deprecated: the server route POST /auth/upgrade-guest-existing was removed
// (server commit 340d828a, 2026-07-15) with no remaining handler, so every
// call 404s. The method now fails immediately with a clear error instead of
// making the doomed round-trip. It is kept only for ABI compatibility; there
// is currently no supported guest-conversion path through the SDK.
func (self *Api) UpgradeGuestExisting(upgradeGuest *UpgradeGuestExistingArgs, callback UpgradeGuestExistingCallback) {
	runAsyncApiRequest[*UpgradeGuestExistingResult](callback, func(callback connect.ApiCallback[*UpgradeGuestExistingResult]) {
		callback.Result(nil, errGuestUpgradeRouteRemoved)
	})
}

/**
 * Verify Seeker Token Holder
 */

type VerifySeekerNftHolderArgs struct {
	PublicKey string `json:"wallet_address,omitempty"`
	Signature string `json:"wallet_signature,omitempty"`
	Message   string `json:"wallet_message,omitempty"`
}

// Stable codes for a Seeker verification that did not succeed.
const (
	VerifySeekerNftHolderErrorCodeInvalidSignature = "seeker_invalid_signature"
	VerifySeekerNftHolderErrorCodeLookupFailed     = "seeker_lookup_failed"
	VerifySeekerNftHolderErrorCodeTokenNotFound    = "seeker_token_not_found"
)

type VerifySeekerNftHolderError struct {
	// one of the `VerifySeekerNftHolderErrorCode*` values. Apps localize on it
	// and fall back to `Message`; empty from an older server.
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type VerifySeekerNftHolderResult struct {
	Success bool                        `json:"success"`
	Error   *VerifySeekerNftHolderError `json:"error,omitempty"`
}

type VerifySeekerNftHolderCallback connect.ApiCallback[*VerifySeekerNftHolderResult]

func (self *Api) VerifySeekerHolder(verify *VerifySeekerNftHolderArgs, callback VerifySeekerNftHolderCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/wallets/verify-seeker", self.apiUrl),
			verify,
			self.GetByJwt(),
			&VerifySeekerNftHolderResult{},
			callback,
		)
	})
}

/**
 * Leaderboard
 */

type GetLeaderboardArgs struct{}

type LeaderboardEarner struct {
	NetworkId         string  `json:"network_id"`
	NetworkName       string  `json:"network_name"`
	NetMiBCount       float32 `json:"net_mib_count"`
	IsPublic          bool    `json:"is_public"`
	ContainsProfanity bool    `json:"contains_profanity"`
}

type LeaderboardResult struct {
	Earners *LeaderboardEarnersList `json:"earners"`
	// Rank is the caller network's leaderboard position (1 = top earner), 0
	// when the network has no ranked payouts; Total is the number of ranked
	// networks. Both come from the same ranking the leaderboard is cut from.
	Rank  int               `json:"rank"`
	Total int               `json:"total"`
	Error *LeaderboardError `json:"error,omitempty"`
}

type LeaderboardError struct {
	Message string `json:"message"`
}

type GetLeaderboardCallback connect.ApiCallback[*LeaderboardResult]

func (self *Api) GetLeaderboard(args *GetLeaderboardArgs, callback GetLeaderboardCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/stats/leaderboard", self.apiUrl),
			args,
			self.GetByJwt(),
			&LeaderboardResult{},
			callback,
		)
	})
}

/**
 * Get Network Leaderboard ranking
 */

// NetworkRanking is the wire shape of /network/ranking's `network_ranking`:
// the server's `controller.NetworkRankingWithPoints`, which embeds
// `model.NetworkRanking` (the three data-leaderboard fields) and adds the
// points-leaderboard fields flattened beside them.
type NetworkRanking struct {
	NetMiBCount       float32 `json:"net_mib_count"`
	LeaderboardRank   int     `json:"leaderboard_rank"`
	LeaderboardPublic bool    `json:"leaderboard_public"`
	// the all-time points leaderboard (android/POINTSLEADERBOARD.md): the
	// caller's opt-in, its emoji tag and its three ranks (0 = not ranked)
	PointsLeaderboardPublic bool   `json:"points_leaderboard_public"`
	EmojiTag                string `json:"emoji_tag,omitempty"`
	RankPoints              int    `json:"rank_points"`
	RankBlocks              int    `json:"rank_blocks"`
	RankStreak              int    `json:"rank_streak"`
}

type GetNetworkRankingResult struct {
	NetworkRanking *NetworkRanking         `json:"network_ranking"`
	Error          *GetNetworkRankingError `json:"error,omitempty"`
}
type GetNetworkRankingError struct {
	Message string `json:"message"`
}

type GetNetworkLeaderboardRankingCallback connect.ApiCallback[*GetNetworkRankingResult]

func (self *Api) GetNetworkLeaderboardRanking(callback GetNetworkLeaderboardRankingCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/network/ranking", self.apiUrl),
			self.GetByJwt(),
			&GetNetworkRankingResult{},
			callback,
		)
	})
}

/**
 * Set Network Leaderboard public
 */

type SetNetworkRankingPublicArgs struct {
	IsPublic bool `json:"is_public"`
}

type SetNetworkRankingPublicResult struct {
	Error *SetNetworkRankingPublicError `json:"error,omitempty"`
}

type SetNetworkRankingPublicError struct {
	Message string `json:"message"`
}

type SetNetworkLeaderboardPublicCallback connect.ApiCallback[*SetNetworkRankingPublicResult]

func (self *Api) SetNetworkLeaderboardPublic(args *SetNetworkRankingPublicArgs, callback SetNetworkLeaderboardPublicCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/ranking-visibility", self.apiUrl),
			args,
			self.GetByJwt(),
			&SetNetworkRankingPublicResult{},
			callback,
		)
	})
}

/**
 * Points leaderboard (all time), android/POINTSLEADERBOARD.md
 */

// The dimensions the points leaderboard can be sorted by.
const (
	PointsLeaderboardSortPoints = "points"
	PointsLeaderboardSortBlocks = "blocks"
	PointsLeaderboardSortStreak = "streak"
)

// IsPointsLeaderboardSort reports whether sort is one of the
// PointsLeaderboardSort* values.
func IsPointsLeaderboardSort(sort string) bool {
	switch sort {
	case PointsLeaderboardSortPoints, PointsLeaderboardSortBlocks, PointsLeaderboardSortStreak:
		return true
	}
	return false
}

type GetPointsLeaderboardArgs struct {
	Sort   string `json:"sort"`
	Cursor string `json:"cursor,omitempty"`
	// SeekRank opens the page at this 1-based position of the sort's total
	// order (clamped by the server); used without a cursor.
	SeekRank int64 `json:"seek_rank,omitempty"`
	Limit    int   `json:"limit,omitempty"`
}

// PointsLeaderboardRow is one ranked network. The `*Text` fields and
// `DisplayName` are filled by the view controller (not sent by the server):
// `DisplayName` is the network name, or empty when `Anonymous` (the app then
// shows its localized "Anonymous"); `EmojiTag` shows either way.
type PointsLeaderboardRow struct {
	// NetworkId is nil on an anonymous row: since 2026-10-29 the server sends
	// it only on a named row and on the signed-in caller's own row, so an
	// anonymous row never identifies its network. Use IsMe to find the
	// caller's row and Position to order rows.
	NetworkId *Id `json:"network_id"`
	// IsMe marks the signed-in caller's own row
	IsMe        bool   `json:"is_me"`
	NetworkName string `json:"network_name,omitempty"`
	EmojiTag    string `json:"emoji_tag,omitempty"`
	Anonymous   bool   `json:"anonymous"`
	// ContainsProfanity flags a public name the apps may mask
	ContainsProfanity bool    `json:"contains_profanity,omitempty"`
	TotalPoints       float64 `json:"total_points"`
	BlocksWithPoints  int64   `json:"blocks_with_points"`
	Streak            int64   `json:"streak"`
	LongestStreak     int64   `json:"longest_streak"`
	RankPoints        int64   `json:"rank_points"`
	RankBlocks        int64   `json:"rank_blocks"`
	RankStreak        int64   `json:"rank_streak"`
	// Position is the row's 1-based place in the requested sort's total order
	// (ranks tie, positions never do): the seek coordinate and the key the
	// view controller keeps its loaded window by.
	Position int64 `json:"position"`

	DisplayName          string `json:"display_name,omitempty"`
	TotalPointsText      string `json:"total_points_text,omitempty"`
	BlocksWithPointsText string `json:"blocks_with_points_text,omitempty"`
	StreakText           string `json:"streak_text,omitempty"`
	LongestStreakText    string `json:"longest_streak_text,omitempty"`
	RankPointsText       string `json:"rank_points_text,omitempty"`
	RankBlocksText       string `json:"rank_blocks_text,omitempty"`
	RankStreakText       string `json:"rank_streak_text,omitempty"`
}

// PointsLeaderboardMe is the caller's own row plus its opt-in state. On the
// wire it is the row's fields with `points_leaderboard_public` and `ranked`
// beside them. Ranked is false when the network has no points yet (the row
// fields are then zero).
type PointsLeaderboardMe struct {
	Row                     *PointsLeaderboardRow
	PointsLeaderboardPublic bool
	Ranked                  bool
}

func (self *PointsLeaderboardMe) UnmarshalJSON(b []byte) error {
	row := &PointsLeaderboardRow{}
	if err := json.Unmarshal(b, row); err != nil {
		return err
	}
	var flags struct {
		PointsLeaderboardPublic bool `json:"points_leaderboard_public"`
		Ranked                  bool `json:"ranked"`
	}
	if err := json.Unmarshal(b, &flags); err != nil {
		return err
	}
	self.Row = row
	self.PointsLeaderboardPublic = flags.PointsLeaderboardPublic
	self.Ranked = flags.Ranked
	return nil
}

func (self *PointsLeaderboardMe) MarshalJSON() ([]byte, error) {
	fields := map[string]any{}
	if self.Row != nil {
		rowJson, err := json.Marshal(self.Row)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(rowJson, &fields); err != nil {
			return nil, err
		}
	}
	fields["points_leaderboard_public"] = self.PointsLeaderboardPublic
	fields["ranked"] = self.Ranked
	return json.Marshal(fields)
}

type PointsLeaderboardResult struct {
	Rows *PointsLeaderboardRowList `json:"rows"`
	// the cursor of the next page; empty on the last page
	NextCursor string `json:"next_cursor,omitempty"`
	// the cursor of the page before this one; empty when this page starts at
	// the top
	PrevCursor string `json:"prev_cursor,omitempty"`
	// the snapshot behind the cursor is gone: start again from the top
	Restart     bool  `json:"restart,omitempty"`
	TotalRanked int64 `json:"total_ranked"`
	// when the ranks were computed
	SnapshotTime *Time `json:"snapshot_time,omitempty"`
	// the latest finalized epoch the snapshot counts
	LatestEpoch int64 `json:"latest_epoch"`
	// false means the server had no legitimate finalized epoch windows. Total
	// points and their ranking remain valid, but block/streak values and ranks
	// must be presented as unavailable rather than as measured zeroes.
	EpochMetricsAvailable bool `json:"epoch_metrics_available"`
	// the caller's own row, only with a jwt
	Me    *PointsLeaderboardMe    `json:"me,omitempty"`
	Error *PointsLeaderboardError `json:"error,omitempty"`
}

type PointsLeaderboardError struct {
	Message string `json:"message"`
}

type GetPointsLeaderboardCallback connect.ApiCallback[*PointsLeaderboardResult]

// GetPointsLeaderboard is one page of the all-time points leaderboard. The
// leaderboard is public; the jwt only adds `me`.
func (self *Api) GetPointsLeaderboard(args *GetPointsLeaderboardArgs, callback GetPointsLeaderboardCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/stats/points-leaderboard", self.apiUrl),
			args,
			self.GetByJwt(),
			&PointsLeaderboardResult{},
			callback,
		)
	})
}

type SetPointsLeaderboardPublicArgs struct {
	Public bool `json:"public"`
}

type SetPointsLeaderboardPublicResult struct {
	// the opt-in state after the call
	PointsLeaderboardPublic bool                             `json:"points_leaderboard_public"`
	Error                   *SetPointsLeaderboardPublicError `json:"error,omitempty"`
}

type SetPointsLeaderboardPublicError struct {
	Message string `json:"message"`
}

type SetPointsLeaderboardPublicCallback connect.ApiCallback[*SetPointsLeaderboardPublicResult]

// SetPointsLeaderboardPublic opts the network in to (or out of) the points
// leaderboard. The name still shows only when the data leaderboard's
// name-public flag is on (SetNetworkLeaderboardPublic).
func (self *Api) SetPointsLeaderboardPublic(args *SetPointsLeaderboardPublicArgs, callback SetPointsLeaderboardPublicCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/points-ranking-visibility", self.apiUrl),
			args,
			self.GetByJwt(),
			&SetPointsLeaderboardPublicResult{},
			callback,
		)
	})
}

type SetEmojiTagArgs struct {
	// 1 to 6 emoji (ValidateEmojiTag), or empty to clear the tag
	EmojiTag string `json:"emoji_tag"`
}

type SetEmojiTagResult struct {
	EmojiTag string            `json:"emoji_tag,omitempty"`
	Error    *SetEmojiTagError `json:"error,omitempty"`
}

type SetEmojiTagError struct {
	Message string `json:"message"`
}

type SetEmojiTagCallback connect.ApiCallback[*SetEmojiTagResult]

// SetEmojiTag sets the emoji tag shown next to the network on the points
// leaderboard. Validate with ValidateEmojiTag first and send `Normalized`.
func (self *Api) SetEmojiTag(args *SetEmojiTagArgs, callback SetEmojiTagCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/emoji", self.apiUrl),
			args,
			self.GetByJwt(),
			&SetEmojiTagResult{},
			callback,
		)
	})
}

/**
 * Network points
 * Eventually these will be transferrable to token
 */

type AccountPoint struct {
	AccountPointId   *Id    `json:"account_point_id"`
	NetworkId        *Id    `json:"network_id"`
	Event            string `json:"event"`
	PointValue       int64  `json:"point_value"`
	AccountPaymentId *Id    `json:"account_payment_id"`
	PaymentPlanId    *Id    `json:"payment_plan_id,omitempty"`
	LinkedNetworkId  *Id    `json:"linked_network_id,omitempty"`
	CreateTime       *Time  `json:"create_time"`
}

type AccountPointsResult struct {
	AccountPoints *AccountPointsList `json:"network_points"`
}

type GetAccountPointsCallback connect.ApiCallback[*AccountPointsResult]

// The network's points, every one, read a page at a time so no answer grows
// with the points (api_list_page.go). Points more than the sdk keeps in one
// list are refused whole, with no result: ApiErrorKindFor reads the error as
// ApiErrorKindListTooLong.
func (self *Api) GetAccountPoints(callback GetAccountPointsCallback) {
	go connect.HandleError(func() {
		result, err := self.readAccountPoints(self.ctx, self.GetByJwt())
		callback.Result(result, err)
	})
}

var errBlockedLocationsCredentialChanged = errors.New("the sign-in changed before the blocked locations request")

type blockedLocationsCredential struct {
	byJwt             string
	networkGeneration uint64
	deviceGeneration  uint64
}

// The list uses the invoking client. The writes use the effective admin
// credential, whose ownership can change independently of the client.
func (self *Api) blockedLocationsCredential(admin bool) blockedLocationsCredential {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	credential := blockedLocationsCredential{networkGeneration: self.networkByJwtGeneration}
	if admin {
		// Renewal advances the kept network credential even on an API
		// without a device, where byJwt still holds the initial bearer.
		credential.byJwt = self.networkByJwt
	} else {
		credential.byJwt = self.byJwt
		credential.deviceGeneration = self.deviceAuthGeneration
	}
	return credential
}

func (self *Api) admitBlockedLocationsRequest(ctx context.Context, credential blockedLocationsCredential, admin bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if self.blockedLocationsCredential(admin) != credential {
		return errBlockedLocationsCredentialChanged
	}
	return nil
}

func (self *Api) blockedLocationsGetRaw(credential blockedLocationsCredential) connect.HttpGetRawFunction {
	return self.getHttpGetRawWithAdmission(func(ctx context.Context) error {
		return self.admitBlockedLocationsRequest(ctx, credential, false)
	}, credential.networkGeneration)
}

func (self *Api) blockedLocationsPostRaw(credential blockedLocationsCredential) connect.HttpPostRawFunction {
	if credential.byJwt == "" {
		// The invocation had no admin credential. Do not let routing fall
		// back to an admin credential installed after it.
		return func(_ context.Context, requestUrl string, _ []byte, _ string) ([]byte, error) {
			path, _ := self.apiRequestPath(requestUrl)
			return nil, fmt.Errorf("%w: %s %s", ErrNetworkCredentialRequired, http.MethodPost, path)
		}
	}
	return self.getHttpPostRawWithAdmission(func(ctx context.Context) error {
		return self.admitBlockedLocationsRequest(ctx, credential, true)
	}, credential.networkGeneration)
}

/**
 * Network block location
 */

type NetworkBlockLocationArgs struct {
	LocationId *Id `json:"location_id"`
}

type NetworkBlockLocationResult struct {
	Error *NetworkBlockLocationError `json:"error,omitempty"`
}

type NetworkBlockLocationError struct {
	Message string `json:"message"`
}

type NetworkBlockLocationCallback connect.ApiCallback[*NetworkBlockLocationResult]

func (self *Api) NetworkBlockLocation(args *NetworkBlockLocationArgs, callback NetworkBlockLocationCallback) {
	credential := self.blockedLocationsCredential(true)
	runAsyncApiRequest[*NetworkBlockLocationResult](callback, func(callback connect.ApiCallback[*NetworkBlockLocationResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.blockedLocationsPostRaw(credential),
			fmt.Sprintf("%s/network/block-location", self.apiUrl),
			args,
			credential.byJwt,
			&NetworkBlockLocationResult{},
			callback,
		)
	})
}

/**
 * Network unblock location
 */

type NetworkUnblockLocationArgs struct {
	LocationId *Id `json:"location_id"`
}

type NetworkUnblockLocationResult struct {
	Error *NetworkUnblockLocationError `json:"error,omitempty"`
}

type NetworkUnblockLocationError struct {
	Message string `json:"message"`
}

type NetworkUnblockLocationCallback connect.ApiCallback[*NetworkUnblockLocationResult]

func (self *Api) NetworkUnblockLocation(args *NetworkUnblockLocationArgs, callback NetworkUnblockLocationCallback) {
	credential := self.blockedLocationsCredential(true)
	runAsyncApiRequest[*NetworkUnblockLocationResult](callback, func(callback connect.ApiCallback[*NetworkUnblockLocationResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.blockedLocationsPostRaw(credential),
			fmt.Sprintf("%s/network/unblock-location", self.apiUrl),
			args,
			credential.byJwt,
			&NetworkUnblockLocationResult{},
			callback,
		)
	})
}

/**
 * Fetch network blocked locations
 */

type GetNetworkBlockedLocationsResult struct {
	BlockedLocations *BlockedLocationsList `json:"blocked_locations"`
	Error            *ApiError             `json:"error,omitempty"`
}

type GetNetworkBlockedLocationsCallback connect.ApiCallback[*GetNetworkBlockedLocationsResult]

func (self *Api) GetNetworkBlockedLocations(callback GetNetworkBlockedLocationsCallback) {
	credential := self.blockedLocationsCredential(false)
	runAsyncApiRequest[*GetNetworkBlockedLocationsResult](callback, func(callback connect.ApiCallback[*GetNetworkBlockedLocationsResult]) {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.blockedLocationsGetRaw(credential),
			fmt.Sprintf("%s/network/blocked-locations", self.apiUrl),
			credential.byJwt,
			&GetNetworkBlockedLocationsResult{},
			callback,
		)
	})
}

/**
 * Network reliability
 */

type ReliabilityWindow struct {
	MeanReliabilityWeight float64 `json:"mean_reliability_weight"`
	MinTimeUnixMilli      int64   `json:"min_time_unix_milli"`
	MinBucketNumber       int64   `json:"min_bucket_number"`
	MaxTimeUnixMilli      int64   `json:"max_time_unix_milli"`
	// exclusive
	MaxBucketNumber       int64 `json:"max_bucket_number"`
	BucketDurationSeconds int   `json:"bucket_duration_seconds"`

	MaxClientCount int `json:"max_client_count"`
	// valid+invalid
	MaxTotalClientCount int `json:"max_total_client_count"`

	ReliabilityWeights *Float64List           `json:"reliability_weights"`
	ClientCounts       *IntList               `json:"client_counts"`
	TotalClientCounts  *IntList               `json:"total_client_counts"`
	CountryMultipliers *CountryMultiplierList `json:"country_multipliers"`
	// per bucket, as the lists above: true where no network had data, a
	// network-wide event that counts against no one. The server fills such a
	// bucket in the lists above from a neighbouring one and leaves it out of
	// the mean. An older server sends none, and a missing flag is false.
	// ReliabilityChartOf draws it as a gap
	Excused *BoolList `json:"excused"`

	// as the api answers the window: later whenever the window changes, its
	// lists alone included (snapshot_versions.go)
	Version int64 `json:"-"`
}

type GetNetworkReliabilityError struct {
	Message string `json:"message"`
}

type GetNetworkReliabilityResult struct {
	ReliabilityWindow *ReliabilityWindow          `json:"reliability_window,omitempty"`
	Error             *GetNetworkReliabilityError `json:"error,omitempty"`
}

type GetNetworkReliabilityCallback connect.ApiCallback[*GetNetworkReliabilityResult]

func (self *Api) GetNetworkReliability(callback GetNetworkReliabilityCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/network/reliability", self.apiUrl),
			self.GetByJwt(),
			&GetNetworkReliabilityResult{},
			connect.NewApiCallback[*GetNetworkReliabilityResult](func(result *GetNetworkReliabilityResult, err error) {
				if result != nil && result.ReliabilityWindow != nil {
					result.ReliabilityWindow.Version = self.reliabilityWindowVersions.of(result.ReliabilityWindow)
				}
				callback.Result(result, err)
			}),
		)
	})
}

/**
 * Provider status
 */

// The first reason a provider is not offered to clients (ProviderStatus.Reason),
// in the order the server's selection applies them.
const (
	ProviderStatusReasonNotProviding         = "not_providing"
	ProviderStatusReasonNotConnected         = "not_connected"
	ProviderStatusReasonLocationInvalid      = "location_invalid"
	ProviderStatusReasonNetworkOnly          = "network_only"
	ProviderStatusReasonReliabilityWarmingUp = "reliability_warming_up"
	ProviderStatusReasonReliabilityLow       = "reliability_low"
	// every anti-abuse check, never which
	ProviderStatusReasonNotEligible      = "not_eligible"
	ProviderStatusReasonEgressUnprobed   = "egress_unprobed"
	ProviderStatusReasonEgressFailing    = "egress_failing"
	ProviderStatusReasonSpeedTestMissing = "speed_test_missing"
	ProviderStatusReasonSlow             = "slow"
	ProviderStatusReasonNone             = "none"
)

// The names of ProviderRankingNumber, in the order a status lists them.
const (
	ProviderStatusNumberReliability5m  = "reliability_5m"
	ProviderStatusNumberReliability1h  = "reliability_1h"
	ProviderStatusNumberReliability12h = "reliability_12h"
	ProviderStatusNumberUrlChecks      = "url_checks"
	ProviderStatusNumberSpeedTest      = "speed_test"
	ProviderStatusNumberLatency        = "latency"
	ProviderStatusNumberWeightQuality  = "weight_quality"
	ProviderStatusNumberTierQuality    = "tier_quality"
	ProviderStatusNumberWeightSpeed    = "weight_speed"
	ProviderStatusNumberTierSpeed      = "tier_speed"
)

// ProviderAdmission.Egress
const (
	ProviderEgressPass     = "pass"
	ProviderEgressFail     = "fail"
	ProviderEgressUnprobed = "unprobed"
)

// How many times the server's provider search returned a provider in each
// minute of the last hour.
type ProviderAppearanceHistogram struct {
	// the unix minute (unix seconds / 60) of the first, oldest bucket
	StartMinute   int64 `json:"start_minute"`
	BucketSeconds int   `json:"bucket_seconds"`
	// 60 counts, oldest first; the last is the current, partial minute
	AppearancesPerMinute *Int64List `json:"appearances_per_minute"`
}

// Which gates of the provider search a provider passes.
type ProviderAdmission struct {
	Connected     bool `json:"connected"`
	LocationValid bool `json:"location_valid"`
	ProvidePublic bool `json:"provide_public"`
	ReliabilityOk bool `json:"reliability_ok"`
	SpeedTestDone bool `json:"speed_test_done"`
	// ProviderEgressPass, ProviderEgressFail or ProviderEgressUnprobed
	Egress string `json:"egress"`
	// nil when unprobed
	EgressMeasuredAt *Time `json:"egress_measured_at,omitempty"`
}

// One number the provider search admits or orders a provider by. The unit
// follows the name: reliability_* a share of steady uptime (0 to 1),
// url_checks a share of loaded test sites with Count of Total, speed_test
// bytes per second, latency milliseconds above the expected delay, weight_*
// the relative selection weight, tier_* a tier (0 best, 3 past the cutoff).
//
// A provider the url checks downgraded (server FP2-PROTOCOL.md §5.5) is told
// why on its url_checks number, and the decode derives the lines every app
// shows for it (provider_status_reason.go).
type ProviderRankingNumber struct {
	Name        string  `json:"name"`
	HasValue    bool    `json:"has_value"`
	Value       float64 `json:"value"`
	HasMinimum  bool    `json:"has_minimum"`
	Minimum     float64 `json:"minimum"`
	HasMaximum  bool    `json:"has_maximum"`
	Maximum     float64 `json:"maximum"`
	Passes      bool    `json:"passes"`
	Count       int     `json:"count"`
	Total       int     `json:"total"`
	Explanation string  `json:"explanation"`
	// The server's English sentences, one per capability the url checks took
	// away, the tcp one first. Explanation ends with the same text. "" when
	// nothing was taken away, and from servers before it.
	Reason string `json:"reason,omitempty"`
	// The checks the tcp sentence counts: those that failed only over HTTP/3
	// (UDP). At least 1 exactly when the provider is offered for TCP traffic
	// only.
	ReasonTcpCount int `json:"reason_tcp_count,omitempty"`
	// The checks the ipv4 sentence counts: those that failed only over IPv6.
	// At least 1 exactly when the provider's IPv6 was taken away and it is
	// offered for IPv4 traffic only.
	ReasonIpv4Count int `json:"reason_ipv4_count,omitempty"`
	// What the apps show for the reason, in order. Derived from the reason
	// fields when the number is decoded; a value on the wire is replaced.
	ReasonLines *ProviderStatusReasonLineList `json:"reason_lines,omitempty"`
}

// The bound form of []*ProviderRankingNumber, in the order a status lists them.
type ProviderRankingNumberList struct {
	exportedList[*ProviderRankingNumber]
}

// An empty list.
func NewProviderRankingNumberList() *ProviderRankingNumberList {
	return &ProviderRankingNumberList{
		exportedList: *newExportedList[*ProviderRankingNumber](),
	}
}

// Where clients find the provider.
type ProviderStatusCountry struct {
	CountryCode string `json:"country_code"`
	Country     string `json:"country"`
	// "" when no fresh network check saw the exit
	ObservedCountryCode string `json:"observed_country_code"`
	Explanation         string `json:"explanation"`
}

// One provider client's status: the first reason it is not offered, the gates
// and numbers the provider search weighs, where clients find it, and how often
// the search returned it over the last hour.
type ProviderStatus struct {
	ClientId *Id `json:"client_id"`
	// one of the ProviderStatusReason* values, and its English text
	Reason     string                     `json:"reason"`
	ReasonText string                     `json:"reason_text"`
	Admission  *ProviderAdmission         `json:"admission"`
	Ranking    *ProviderRankingNumberList `json:"ranking"`
	// nil when the provider has no known location
	Country      *ProviderStatusCountry `json:"country,omitempty"`
	EvaluateTime *Time                  `json:"evaluate_time"`
	// nil when the server could not read the histogram
	Appearances *ProviderAppearanceHistogram `json:"appearances,omitempty"`
	// the data SN25 counted for this client in the newest settled epoch;
	// nil while the server has read no settled epoch, and from a server
	// that predates the field
	Provided *ProviderStatusProvided `json:"provided,omitempty"`
}

// How a client's provided data was paid in its epoch
// (ProviderStatusProvided.Payout).
const (
	// counted in the epoch's SN25 operator pool, to the client's payout wallet
	ProviderStatusProvidedPaid = "paid"
	// left out of the pool for the network's Top 200 head seat, which earns it
	ProviderStatusProvidedHead = "head"
	// no payout wallet: SN25 paid nothing for it
	ProviderStatusProvidedUnpaid = "unpaid"
	// the epoch counted nothing for the client
	ProviderStatusProvidedNone = "none"
)

// One client's data in the newest settled SN25 epoch: the usage bytes the
// epoch's payout split its pool by (the epoch's provider rows), the figure
// SN25 paid on. Data, never an amount. The byte counts here and in
// ProviderStatusNetworkProvided are int64, not ByteCount, so gobind binds
// them as primitives (build/cmd/mobileexports type_alias_test.go).
type ProviderStatusProvided struct {
	Epoch          int64 `json:"epoch"`
	UsageByteCount int64 `json:"usage_byte_count"`
	// one of ProviderStatusProvided*
	Payout string `json:"payout"`
}

// The network's data in the newest settled SN25 epoch, over all its devices:
// what the epoch counted, and the part of it SN25 did not pay because the
// device had no payout wallet, the unpaid data provided.
type ProviderStatusNetworkProvided struct {
	Epoch           int64 `json:"epoch"`
	UsageByteCount  int64 `json:"usage_byte_count"`
	UnpaidByteCount int64 `json:"unpaid_byte_count"`
	// the network has more devices than the totals read, so they are at least
	// these
	Truncated bool `json:"truncated,omitempty"`
}

// The bound form of []*ProviderStatus.
type ProviderStatusList struct {
	exportedList[*ProviderStatus]
}

// An empty list.
func NewProviderStatusList() *ProviderStatusList {
	return &ProviderStatusList{
		exportedList: *newExportedList[*ProviderStatus](),
	}
}

// The answer of GET /network/provider-status.
type GetProviderStatusResult struct {
	// the caller's own client first when it is a provider
	Providers *ProviderStatusList `json:"providers"`
	// the network has more provider clients than one answer covers
	Truncated bool `json:"truncated,omitempty"`
	// the network's data in the newest settled epoch; nil while the server
	// has read none, and from a server that predates it
	Provided *ProviderStatusNetworkProvided `json:"provided,omitempty"`
}

// Receives the GetProviderStatus answer.
type GetProviderStatusCallback connect.ApiCallback[*GetProviderStatusResult]

// Reads, for each of the network's own provider clients, how often the
// provider search returned it per minute over the last hour, the numbers it
// was ranked by and the first reason holding it back.
func (self *Api) GetProviderStatus(callback GetProviderStatusCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/network/provider-status", self.apiUrl),
			self.GetByJwt(),
			&GetProviderStatusResult{},
			callback,
		)
	})
}

/**
 * Solana Payment Intents
 */

type SolanaPaymentIntentArgs struct {
	Reference string `json:"reference"`
	// The plan the customer picked ("monthly" or "yearly"). REQUIRED: the server
	// looks the price up from pro.yml by plan and rejects the intent with
	// "Unknown plan." when this is empty, so an app that omits it cannot sell at
	// all. The price is deliberately not a field here -- a client-supplied amount
	// would let anyone quote themselves a year for a cent. PlanYearlyOnboarding
	// is the welcome offer (refused unless the caller's offer is redeemable).
	Plan string `json:"plan"`
	// the store's storefront country, when the app knows it; else the server
	// resolves the regional tier from the Stripe billing country or the ip
	StorefrontCountry string `json:"storefront_country,omitempty"`
	// true only from a UI that shows the buyer the payment's refund code
	// (SolanaPaymentIntentResult.RefundCode) and asks them to keep it: the
	// server then makes one, and unlinks the payment from the network once it
	// is credited and final on its chain, after which only that code claims a
	// refund. Leave it false anywhere the code is not displayed; the payment
	// then stays linked for 30 days, as before refund codes. The sdk never
	// sets it on its own.
	ShowsRefundCode bool `json:"shows_refund_code,omitempty"`
}

type SolanaPaymentIntentResult struct {
	// The price the SERVER quoted. Pass this to BuildSolanaPaymentUrl. The webhook
	// checks the arriving payment against this same number, so a client-side price
	// constant is how a customer pays and gets nothing.
	AmountUsd float64                   `json:"amount_usd,omitempty"`
	Error     *SolanaPaymentIntentError `json:"error,omitempty"`
	// the regional tier the quote came from, the plan, the plan's regular price
	// (the full-year price for PlanYearlyOnboarding) and whether the welcome
	// offer was applied
	Tier             string  `json:"tier,omitempty"`
	Plan             string  `json:"plan,omitempty"`
	RegularAmountUsd float64 `json:"regular_amount_usd,omitempty"`
	OfferApplied     bool    `json:"offer_applied,omitempty"`
	Currency         string  `json:"currency,omitempty"`
	// Where to pay, from the server with the quote: the merchant address and the
	// SPL token mint (USDC), both base58. Pass them to BuildSolanaPaymentUrl as
	// Recipient and SplTokenMint instead of hardcoding them; the address has
	// rotated before. Empty from a server that predates these fields.
	Recipient    string `json:"recipient,omitempty"`
	SplTokenMint string `json:"spl_token_mint,omitempty"`
	// the payment's refund code ("REFUND-XXXX-..."), for an intent made with
	// ShowsRefundCode: show it with the payment and keep it with the receipt.
	// The server does not show it again once the payment is credited, and
	// keeps only its keyed hash once it is final. "" for any other intent
	RefundCode string `json:"refund_code,omitempty"`
}

// Stable codes for a refused checkout, payment intent or card payment (the
// server's PurchaseErrorCode*): CreateSolanaPaymentIntent,
// CreateStripePaymentIntent, CreateStripeCheckoutSession, StripePaymentSheet,
// and the card payment report (ReportStripePurchase, VerifyStripeCheckout:
// VerifyStorePurchaseResult.Error). Apps pick a flow or a localized message
// from the code and fall back to `Message`.
const (
	// The network is a legacy guest network (no sign-in method): nothing
	// could sign back in to a plan bought on it. Add a sign-in method
	// (AddAuth) first; the apps open their add-sign-in sheet.
	PurchaseErrorCodeGuestSignInRequired = "guest_sign_in_required"
	// A Stripe yearly trial's card failed its CVC check when the card was
	// attached: the trial did not start (no Pro) and the card was detached,
	// so it is never charged. Only the card payment report answers it, with
	// the invalid status, and every later report of the same purchase answers
	// the same. The app ends its purchase confirmation, shows the refusal and
	// lets the buyer check the card and try again, which takes a NEW payment
	// sheet (StripePaymentSheet) or a NEW checkout session
	// (CreateStripeCheckoutSession).
	PurchaseErrorCodeIncorrectCvc = "incorrect_cvc"
	// A Stripe yearly trial's card was declined by its bank when the server
	// authorized it (a temporary hold, released at once, never charged): the
	// trial did not start (no Pro) and the card was detached. Answered and
	// handled like PurchaseErrorCodeIncorrectCvc; the app says so
	// (checkout_error_card_declined) and the buyer tries another card.
	PurchaseErrorCodeCardDeclined = "card_declined"
	// An App Store sandbox purchase (a TestFlight build, a sandbox tester) for
	// a network that is not one of the server's internal testers: sandbox
	// purchases are free, so they unlock nothing. Only the App Store purchase
	// report (VerifyAppleTransaction, and so a restore) answers it, with the
	// invalid status. The app finishes the transaction as for any invalid
	// answer and shows its neutral line for this code
	// (IsSandboxPurchaseRefusal), never a way to pay elsewhere.
	PurchaseErrorCodeSandboxPurchase = "sandbox_purchase"
	// A free trial did not start, and nothing was charged: its card or its
	// account already had one (trial_used), or the way to pay is not a card
	// (trial_needs_card). Only the card payment report answers them, with the
	// invalid status. With VerifyStorePurchaseResult.TrialQuestion the app asks
	// whether to subscribe now (TrialQuestionViewController); without it the
	// question is over, and the app shows StripeTrialRefusalKey or Message.
	PurchaseErrorCodeTrialUsed      = "trial_used"
	PurchaseErrorCodeTrialNeedsCard = "trial_needs_card"
	// A payment was started, and the server doesn't know how it ended.
	PurchaseErrorCodePaymentUnknown = "payment_unknown"
	// Another plan already bills the network.
	PurchaseErrorCodeAlreadySubscribed = "already_subscribed"
)

type SolanaPaymentIntentError struct {
	// one of the `PurchaseErrorCode*` values, when the refusal has one; empty
	// from an older server
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type SolanaPaymentIntentCallback connect.ApiCallback[*SolanaPaymentIntentResult]

func (self *Api) CreateSolanaPaymentIntent(args *SolanaPaymentIntentArgs, callback SolanaPaymentIntentCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/solana/payment-intent", self.apiUrl),
			args,
			self.GetByJwt(),
			&SolanaPaymentIntentResult{},
			callback,
		)
	})
}

/**
 * Stripe Payment Intent
 */

type StripeCreatePaymentIntentArgs struct{}

type StripeCreatePaymentIntentErr struct {
	// one of the `PurchaseErrorCode*` values, when the refusal has one; empty
	// from an older server
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type StripeCreatePaymentIntentResult struct {
	PaymentIntents *StripePaymentIntentList      `json:"payment_intents,omitempty"`
	EphemeralKey   string                        `json:"ephemeral_key,omitempty"`
	CustomerId     string                        `json:"customer_id,omitempty"`
	PublishableKey string                        `json:"publishable_key,omitempty"`
	Error          *StripeCreatePaymentIntentErr `json:"error,omitempty"`
}

type StripePaymentIntentCallback connect.ApiCallback[*StripeCreatePaymentIntentResult]

// CreateStripePaymentIntent answers an ephemeral key of the network's Stripe
// customer, which uses its saved payment methods, so it is sent with the
// network credential (apiAdminRouteAccess).
func (self *Api) CreateStripePaymentIntent(args *StripeCreatePaymentIntentArgs, callback StripePaymentIntentCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/stripe/payment-intent", self.apiUrl),
			args,
			self.GetByJwt(),
			&StripeCreatePaymentIntentResult{},
			callback,
		)
	})
}

/**
 * Stripe Customer Portal
 */

// The portal flow that opens straight on updating the payment method
// (StripeCreateCustomerPortalArgs.Flow).
const StripeCustomerPortalFlowPaymentMethodUpdate = "payment_method_update"

type StripeCreateCustomerPortalArgs struct {
	// StripeCustomerPortalFlowPaymentMethodUpdate opens the portal on updating
	// the payment method, and returns to ur.io's Manage Subscription once it is
	// saved; empty opens the portal's home. An older server ignores it.
	Flow string `json:"flow,omitempty"`
}

type StripeCreateCustomerPortalError struct {
	// the server's `SubscriptionErrorCode*` value (`no_customer` or
	// `store_unavailable`), when the refusal has one; empty from an older
	// server
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

type StripeCreateCustomerPortalResult struct {
	Url   string                           `json:"url,omitempty"`
	Error *StripeCreateCustomerPortalError `json:"error,omitempty"`
}

type StripeCreateCustomerPortalCallback connect.ApiCallback[*StripeCreateCustomerPortalResult]

func (self *Api) StripeCreateCustomerPortal(args *StripeCreateCustomerPortalArgs, callback StripeCreateCustomerPortalCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/stripe/customer-portal", self.apiUrl),
			args,
			self.GetByJwt(),
			&StripeCreateCustomerPortalResult{},
			callback,
		)
	})
}

/**
 * Stripe Checkout Session
 */

type StripeCreateCheckoutSessionArgs struct {
	ItemId string `json:"item_id"`
	// "hosted" (default) or "embedded" (StripeUiModeHosted /
	// StripeUiModeEmbedded). A single Stripe session carries one shape or the
	// other, never both: hosted returns checkout_url for a browser, embedded
	// returns client_secret + publishable_key for Stripe.js Embedded Checkout
	// (the desktop apps load ur.io/checkout in a webview with these).
	UiMode string `json:"ui_mode,omitempty"`
	// "never" (StripeRedirectOnCompletionNever) keeps an EMBEDDED checkout
	// fully inline: Stripe fires the client's onComplete callback instead of
	// redirecting anywhere, so the page the customer is on never navigates.
	// Only valid with ui_mode "embedded". Empty means the embedded flow
	// redirects to the configured return_url, and hosted behaves as always.
	// The desktop apps open a "never" session with
	// BuildInlineCheckoutBridgeUrl, so the bridge page hands back from
	// onComplete.
	RedirectOnCompletion string `json:"redirect_on_completion,omitempty"`
	// the store's storefront country, when the caller knows it: the Pro items
	// are priced at the caller's regional tier and the welcome-offer coupon is
	// applied server-side when redeemable (yearly only)
	StorefrontCountry string `json:"storefront_country,omitempty"`
	// charges the yearly plan now, without its free trial (StripeSkipTrialButton)
	SkipTrial bool `json:"skip_trial,omitempty"`
}

type StripeCreateCheckoutSessionError struct {
	// one of the `PurchaseErrorCode*` values, when the refusal has one; empty
	// from an older server
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	// which limit refused (StripeStartLimit*), and when to try again; read through
	// StripeCheckoutRefusedStart
	Limit   string `json:"limit,omitempty"`
	RetryAt *Time  `json:"retry_at,omitempty"`
}

type StripeCreateCheckoutSessionResult struct {
	// which of the two shapes below is populated
	UiMode string `json:"ui_mode,omitempty"`
	// hosted mode only
	CheckoutUrl string `json:"checkout_url,omitempty"`
	// embedded mode only
	ClientSecret   string `json:"client_secret,omitempty"`
	PublishableKey string `json:"publishable_key,omitempty"`
	// both modes; the caller can reconcile the purchase with this
	SessionId string                            `json:"session_id,omitempty"`
	Error     *StripeCreateCheckoutSessionError `json:"error,omitempty"`
}

type StripeCreateCheckoutSessionCallback connect.ApiCallback[*StripeCreateCheckoutSessionResult]

// CreateStripeCheckoutSession starts a card purchase on Stripe's page. A free trial
// that a limit refused is kept for StripePayNowQuestion.
func (self *Api) CreateStripeCheckoutSession(args *StripeCreateCheckoutSessionArgs, callback StripeCreateCheckoutSessionCallback) {
	go connect.HandleError(func() {
		byJwt := self.GetByJwt()
		if args.ItemId == StripeItemProYearly && !args.SkipTrial {
			answer := callback
			callback = connect.NewApiCallback[*StripeCreateCheckoutSessionResult](func(result *StripeCreateCheckoutSessionResult, err error) {
				var refusal *StripeCreateCheckoutSessionError
				if err == nil && result != nil {
					refusal = result.Error
				}
				self.noteStripeTrialStart(byJwt, StripeCheckoutRefusedStart(refusal, true), err == nil && result != nil && refusal == nil, err)
				answer.Result(result, err)
			})
		}
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/stripe/create-checkout-session", self.apiUrl),
			args,
			byJwt,
			&StripeCreateCheckoutSessionResult{},
			callback,
		)
	})
}

/**
 * Upload logs
 */

type UploadLogsError struct {
	Message string `json:"message"`
}

type UploadLogsResult struct {
	Error *UploadLogsError `json:"error,omitempty"`
}

type UploadLogsCallback connect.ApiCallback[*UploadLogsResult]

// Posts one zip of log files to the feedback with feedbackId. uploadLogs builds
// the zip (Api.UploadLogs, DeviceLocal.UploadLogs). The post holds its memory
// in memory's ledger while it runs, waiting for it first, and gives it back
// before callback gets its result (nil for none: log_upload_memory.go).
func (self *Api) postLogsZip(
	feedbackId string,
	body io.Reader,
	memory *uploadLogsMemory,
	callback UploadLogsCallback,
) {
	go connect.HandleError(func() {
		connect.HttpPostWithStreamFunction(
			self.ctx,
			memory.countPost(self.getHttpPostStreamRaw()),
			fmt.Sprintf("%s/log/%s/upload", self.apiUrl, feedbackId),
			body,
			self.GetByJwt(),
			&UploadLogsResult{},
			callback,
		)
	})
}

/**
 * Refresh JWT token
 */

type RefreshJwtResultError struct {
	Message string `json:"message"`
	// A structured code a client acts on: restore_required alone so far, which is no refusal (§5.6, §19.10).
	Code string `json:"code,omitempty"`
}

type RefreshJwtResult struct {
	ByJwt string                 `json:"by_jwt,omitempty"`
	Error *RefreshJwtResultError `json:"error,omitempty"`
}

type RefreshJwtCallback connect.ApiCallback[*RefreshJwtResult]

func (self *Api) RefreshJwt(callback RefreshJwtCallback) {
	runAsyncApiRequest[*RefreshJwtResult](callback, func(callback connect.ApiCallback[*RefreshJwtResult]) {
		result, err := self.refreshJwtSyncWithContext(self.ctx)
		callback.Result(result, err)
	})
}

func (self *Api) RefreshJwtSync() (*RefreshJwtResult, error) {
	return self.refreshJwtSyncWithContext(self.ctx)
}

// Headless startup owns a finite refresh attempt separately from API lifetime.
//
//gomobile:noexport
func (self *Api) RefreshJwtSyncWithContext(ctx context.Context) (*RefreshJwtResult, error) {
	return self.refreshJwtSyncWithContext(ctx)
}

// refreshJwtSyncWithContext bounds the request to the caller's ctx, so a
// caller with a narrower lifetime than the api (e.g. the device token
// manager) does not leave the request running after it closes
func (self *Api) refreshJwtSyncWithContext(ctx context.Context) (*RefreshJwtResult, error) {
	return self.refreshJwtSyncWithContextAndJwt(ctx, self.GetByJwt())
}

func (self *Api) refreshJwtSyncWithContextAndJwt(ctx context.Context, byJwt string) (*RefreshJwtResult, error) {
	if ctx == nil {
		return nil, &ClientControlResponseError{detail: "refresh context is absent"}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, err := self.getHttpGetRaw()(ctx, fmt.Sprintf("%s/auth/refresh", self.apiUrl), byJwt)
	if err != nil {
		if transientClientControlRequestError(err) {
			return nil, &ClientControlUnavailableError{cause: err}
		}
		return nil, err
	}
	var result *RefreshJwtResult
	if err := decodeClientControlJson(raw, &result); err != nil {
		return nil, err
	}
	if result == nil || result.Error == nil && result.ByJwt == "" || result.Error != nil && (result.ByJwt != "" || result.Error.Message == "") {
		return nil, &ClientControlResponseError{detail: "refresh must contain exactly one complete success or refusal"}
	}
	return result, nil
}

/**
 * redeem balance code
 */

type RedeemBalanceCodeArgs struct {
	Secret string `json:"secret"`
}

type RedeemBalanceCodeResult struct {
	TransferBalance *RedeemBalanceCodeTransferBalance `json:"transfer_balance,omitempty"`
	// Pro is set when the code was a gift code (kind "pro_gift"): the year of
	// Pro it granted. A gift answer still carries TransferBalance, with
	// BalanceByteCount 0 and the year's window, so ClassifyBalanceCodeRedeem
	// counts it as redeemed. Nil for a data code.
	Pro   *RedeemBalanceCodePro   `json:"pro,omitempty"`
	Error *RedeemBalanceCodeError `json:"error,omitempty"`
}

type RedeemBalanceCodeTransferBalance struct {
	TransferBalanceId *Id   `json:"transfer_balance_id"`
	StartTime         *Time `json:"start_time"`
	EndTime           *Time `json:"end_time"`
	BalanceByteCount  int64 `json:"balance_byte_count"`
}

// RedeemBalanceCodePro is the year of Pro a redeemed gift code granted, from
// StartTime to EndTime. Queued is true when the year starts after the
// network's current paid Pro period instead of now; the app then says when
// the gift year starts (StartTime).
type RedeemBalanceCodePro struct {
	StartTime *Time `json:"start_time"`
	EndTime   *Time `json:"end_time"`
	Queued    bool  `json:"queued"`
}

type RedeemBalanceCodeError struct {
	Message string `json:"message"`
	// the refusal's code when the apps word it themselves
	// (BalanceCodeRedeemErrorCode*: a discounted gift pack's year on its
	// buyer's account or on a welcome-offer account, a code already
	// redeemed); "" for every other refusal, and from an older server
	Code string `json:"code,omitempty"`
}

type RedeemBalanceCodeCallback connect.ApiCallback[*RedeemBalanceCodeResult]

// Redeems a balance code into this network. Note the server reports the SAME
// error payload ({"error":{"message":"Unknown balance code."}}) for a
// nonexistent code and an already-redeemed one; an app redeems through
// RedeemBalanceCodeAndClassify, which reads the network's redeemed-code list to
// tell transport failure, invalid and already-redeemed apart before the user is
// told anything. One call is one operation: a request whose answer is lost is
// retried with the call's idempotency key, and a server that deduplicates
// answers it with the redeem, not as unknown.
func (self *Api) RedeemBalanceCode(args *RedeemBalanceCodeArgs, callback RedeemBalanceCodeCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/subscription/redeem-balance-code", self.apiUrl),
			args,
			self.GetByJwt(),
			&RedeemBalanceCodeResult{},
			callback,
		)
	})
}

/**
 * check balance code (without redeeming it)
 */

type CheckBalanceCodeArgs struct {
	Secret string `json:"secret"`
}

type CheckBalanceCodeBalance struct {
	StartTime        *Time `json:"start_time"`
	EndTime          *Time `json:"end_time"`
	BalanceByteCount int64 `json:"balance_byte_count"`
}

type CheckBalanceCodeError struct {
	Message string `json:"message"`
}

// Balance code kinds (CheckBalanceCodeResult.Kind).
const (
	// BalanceCodeKindData: the code adds data.
	BalanceCodeKindData = "data"
	// BalanceCodeKindProGift: a gift code. It grants a year of Pro from when
	// it is redeemed, queued after a paid Pro period.
	BalanceCodeKindProGift = "pro_gift"
)

type CheckBalanceCodeResult struct {
	Balance *CheckBalanceCodeBalance `json:"balance,omitempty"`
	// Kind is BalanceCodeKindData or BalanceCodeKindProGift; empty from a
	// server that predates gift codes, whose codes all add data.
	Kind string `json:"kind,omitempty"`
	// ProDays is the days of Pro a gift code grants (365); 0 for a data code.
	ProDays int64 `json:"pro_days,omitempty"`
	// RedeemBy is the last time the code can be redeemed.
	RedeemBy *Time                  `json:"redeem_by,omitempty"`
	Error    *CheckBalanceCodeError `json:"error,omitempty"`
}

type CheckBalanceCodeCallback connect.ApiCallback[*CheckBalanceCodeResult]

// CheckBalanceCode looks a balance code up WITHOUT redeeming it, so a UI can
// preview what the code grants before the user commits. Mirrors the server's
// POST /subscription/check-balance-code (previously reached by raw HTTP from
// the apps). Like RedeemBalanceCode, the server reports "Unknown balance
// code." for both a nonexistent and an already-redeemed code.
func (self *Api) CheckBalanceCode(args *CheckBalanceCodeArgs, callback CheckBalanceCodeCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/subscription/check-balance-code", self.apiUrl),
			args,
			self.GetByJwt(),
			&CheckBalanceCodeResult{},
			callback,
		)
	})
}

/**
 * purchase reporting (verify proof of purchase with the store)
 *
 * The wave-2 half of the lost-webhook fix: the app reports proof of purchase
 * (Play purchase token, App Store transaction JWS) and the server verifies it
 * with the store and credits through the same idempotency gates as the
 * webhooks and the payment reconciler. See PurchaseReportBackoffMillis for
 * the client retry contract (persist proof -> retry until terminal -> only
 * then acknowledge/finish).
 */

type VerifyPlayPurchaseArgs struct {
	// PackageName is optional; the server defaults to (and requires) the
	// app's own package.
	PackageName string `json:"package_name,omitempty"`
	// ProductId is the sku the client believes it bought (e.g. "supporter").
	ProductId     string `json:"product_id"`
	PurchaseToken string `json:"purchase_token"`
}

type VerifyAppleTransactionArgs struct {
	// SignedTransaction is the StoreKit transaction JWS
	// (Transaction.jwsRepresentation).
	SignedTransaction string `json:"signed_transaction"`
}

// VerifyStorePurchaseResult is the shared response of the verify endpoints:
// Play, the App Store, and the card payment report (VerifyStripeCheckout,
// ReportStripePurchase). Status is one of the PurchaseReportStatus* values;
// use IsPurchaseReportTerminal to decide whether to keep retrying.
type VerifyStorePurchaseResult struct {
	Status     string `json:"status"`
	ExpiryTime *Time  `json:"expiry_time,omitempty"`
	// Why the server refused the purchase, when it names a reason; the status
	// is then invalid. Code is a PurchaseErrorCode* value
	// (PurchaseErrorCodeIncorrectCvc: a card payment report of a yearly trial
	// whose card failed the CVC check), Message the server's English words
	// for an app that has no line of its own for the code. Nil on every other
	// answer, and from an older server.
	Error *OnboardingError `json:"error,omitempty"`
	// Beside PurchaseErrorCodeTrialUsed and PurchaseErrorCodeTrialNeedsCard:
	// what to ask the customer. Nil when it can no longer be answered, on every
	// other answer, and from an older server.
	TrialQuestion *StripeTrialQuestion `json:"trial_question,omitempty"`
	// The invoice a card purchase stands on (in_...), on a card payment
	// report's credited, already_credited or pending answer: the id the
	// server's invoice ledger and renewals key the credit on. A card
	// purchase's attempt ends with it (PurchaseReportStoreId). Empty on every
	// other answer, from the other verify endpoints, and from an older server.
	InvoiceId string `json:"invoice_id,omitempty"`
	// Beside wrong_network, for a compute or a Team purchase: the network it
	// belongs to was credited for it, so the app can finish with the store.
	// False while only the store knows of the payment, on every other answer,
	// and from an older server.
	Held bool `json:"held,omitempty"`
	// Why a wrong_network answer can change by itself, a PurchaseReportReason*
	// value, and the first day a new report can move the purchase to the
	// session's network, YYYY-MM-DD. A screen reads them as
	// PurchaseRestoreRetryDayMillis. Empty on every other answer, and from an
	// older server.
	Reason   string `json:"reason,omitempty"`
	RetryDay string `json:"retry_day,omitempty"`
}

// ExpiryTimeMillis is the store-side subscription expiry as unix millis, or 0
// when the server sent none (pending/invalid/wrong_network answers).
func (self *VerifyStorePurchaseResult) ExpiryTimeMillis() int64 {
	if self.ExpiryTime == nil {
		return 0
	}
	return self.ExpiryTime.UnixMilli()
}

type VerifyPlayPurchaseCallback connect.ApiCallback[*VerifyStorePurchaseResult]

// VerifyPlayPurchase reports a Play purchase token to the server, which
// verifies it with the Android Publisher API and credits it idempotently.
// Call BEFORE acknowledging the purchase; acknowledge only once the status is
// terminal (IsPurchaseReportTerminal). One call is one operation: a request
// whose answer is lost is retried with the call's idempotency key. The next
// report, of a pending purchase or after a failure, is a new operation, judged
// again, and the purchase token keeps the credit to one.
func (self *Api) VerifyPlayPurchase(args *VerifyPlayPurchaseArgs, callback VerifyPlayPurchaseCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/subscription/verify-play-purchase", self.apiUrl),
			args,
			self.GetByJwt(),
			&VerifyStorePurchaseResult{},
			callback,
		)
	})
}

// VerifyPlayPurchaseSyncWithContext is the caller-bounded headless form, for
// retry loops (e.g. a WorkManager job) that outlive no context of their own.
//
//gomobile:noexport
func (self *Api) VerifyPlayPurchaseSyncWithContext(ctx context.Context, args *VerifyPlayPurchaseArgs) (*VerifyStorePurchaseResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
		fmt.Sprintf("%s/subscription/verify-play-purchase", self.apiUrl),
		args,
		self.GetByJwt(),
		&VerifyStorePurchaseResult{},
		connect.NewNoopApiCallback[*VerifyStorePurchaseResult](),
	)
}

// VerifyPlayPurchaseSync uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) VerifyPlayPurchaseSync(args *VerifyPlayPurchaseArgs) (*VerifyStorePurchaseResult, error) {
	return self.VerifyPlayPurchaseSyncWithContext(self.ctx, args)
}

type VerifyAppleTransactionCallback connect.ApiCallback[*VerifyStorePurchaseResult]

// VerifyAppleTransaction reports a StoreKit transaction JWS to the server,
// which verifies it (full pinned-root verification, same as the App Store
// webhook) and credits it idempotently. Call BEFORE Transaction.finish();
// finish only once the status is terminal (IsPurchaseReportTerminal). One
// call is one operation, as VerifyPlayPurchase's.
func (self *Api) VerifyAppleTransaction(args *VerifyAppleTransactionArgs, callback VerifyAppleTransactionCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/subscription/verify-apple-transaction", self.apiUrl),
			args,
			self.GetByJwt(),
			&VerifyStorePurchaseResult{},
			callback,
		)
	})
}

// VerifyAppleTransactionSyncWithContext is the caller-bounded headless form,
// for retry loops with their own lifetime.
//
//gomobile:noexport
func (self *Api) VerifyAppleTransactionSyncWithContext(ctx context.Context, args *VerifyAppleTransactionArgs) (*VerifyStorePurchaseResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
		fmt.Sprintf("%s/subscription/verify-apple-transaction", self.apiUrl),
		args,
		self.GetByJwt(),
		&VerifyStorePurchaseResult{},
		connect.NewNoopApiCallback[*VerifyStorePurchaseResult](),
	)
}

// VerifyAppleTransactionSync uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) VerifyAppleTransactionSync(args *VerifyAppleTransactionArgs) (*VerifyStorePurchaseResult, error) {
	return self.VerifyAppleTransactionSyncWithContext(self.ctx, args)
}

/**
 * Fetch network redeemed transfer balance codes
 */

type GetNetworkRedeemedBalanceCodesError struct {
	Message string `json:"message"`
}

type GetNetworkRedeemedBalanceCodesResult struct {
	BalanceCodes *RedeemedBalanceCodeList             `json:"balance_codes"`
	Error        *GetNetworkRedeemedBalanceCodesError `json:"error,omitempty"`
}

type GetNetworkRedeemedBalanceCodesCallback connect.ApiCallback[*GetNetworkRedeemedBalanceCodesResult]

func (self *Api) GetNetworkRedeemedBalanceCodes(callback GetNetworkRedeemedBalanceCodesCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/balance-codes", self.apiUrl),
			self.GetByJwt(),
			&GetNetworkRedeemedBalanceCodesResult{},
			callback,
		)
	})
}

/**
 * Remove network client
 */

type RemoveNetworkClientArgs struct {
	ClientId *Id `json:"client_id"`
	// In a Team, for a client that isn't the caller's own: what a device of theirs signed for this removal alone
	// (api_client_removal.go).
	Statement []byte `json:"statement,omitempty"`
}

type RemoveNetworkClientResult struct {
	Error *ApiError `json:"error,omitempty"`
}

type RemoveNetworkClientCallback connect.ApiCallback[*RemoveNetworkClientResult]

// Removes one client through this API's configured NetworkSpace transport.
// Keeping the operation on that transport is significant on desktop tunnel
// transitions, where the platform resolver may need to replace stale state.
func (self *Api) RemoveNetworkClient(args *RemoveNetworkClientArgs, callback RemoveNetworkClientCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/remove-client", self.apiUrl),
			args,
			self.GetByJwt(),
			&RemoveNetworkClientResult{},
			callback,
		)
	})
}

// Caller-bounded headless form used by service and acceptance cleanup.
//
//gomobile:noexport
func (self *Api) RemoveNetworkClientSyncWithContext(ctx context.Context, args *RemoveNetworkClientArgs) (*RemoveNetworkClientResult, error) {
	return self.RemoveNetworkClientSyncWithContextAndJwt(ctx, args, self.GetByJwt())
}

// Removes one client with an explicit network-owner credential while still
// using this API's configured transport. A DeviceLocal or DeviceRemote can
// replace the API's current credential with its client JWT, which is not
// authorized to remove clients; cleanup callers that retained the owner JWT
// must not mutate the live API session merely to authenticate this request.
//
//gomobile:noexport
func (self *Api) RemoveNetworkClientSyncWithContextAndJwt(ctx context.Context, args *RemoveNetworkClientArgs, byJwt string) (*RemoveNetworkClientResult, error) {
	return connect.HttpPostWithRawFunction(
		ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/network/remove-client", self.apiUrl),
		args,
		byJwt,
		&RemoveNetworkClientResult{},
		connect.NewNoopApiCallback[*RemoveNetworkClientResult](),
	)
}

// Uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) RemoveNetworkClientSync(args *RemoveNetworkClientArgs) (*RemoveNetworkClientResult, error) {
	return self.RemoveNetworkClientSyncWithContext(self.ctx, args)
}

/**
 * Rotate a unique-exit proxy's exit
 */

type RotateProxyExitArgs struct {
	// ClientId is the unique-exit proxy's client
	ClientId *Id `json:"client_id"`
}

type RotateProxyExitResult struct {
	// Exit is the proxy's new exit
	Exit  *ProxyExit            `json:"exit,omitempty"`
	Error *RotateProxyExitError `json:"error,omitempty"`
}

// A refused rotate: the proxy keeps its current exit
type RotateProxyExitError struct {
	// no other unique exit is available in the proxy's location (for a
	// residential proxy, no other residential one)
	NoUniqueSupply bool `json:"no_unique_supply,omitempty"`
	// the proxy rotated in the last minute, or 60 times today
	RateLimited bool   `json:"rate_limited,omitempty"`
	Message     string `json:"message"`
}

type RotateProxyExitCallback connect.ApiCallback[*RotateProxyExitResult]

// Assigns a unique-exit proxy (ProxyConfig.UniqueExit) a new exit whose
// egress IP no other active unique-exit proxy of the network uses. The server
// rate-limits rotation per proxy. It administers the network's proxies, so it
// is sent with the network credential (apiAdminRouteAccess). One call is one
// operation: a request whose answer is lost is retried with the call's
// idempotency key, and is answered with the exit it moved to, spending no
// second rotation. A user who tries again calls again, with a new key.
func (self *Api) RotateProxyExit(args *RotateProxyExitArgs, callback RotateProxyExitCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/network/proxy/rotate-exit", self.apiUrl),
			args,
			self.GetByJwt(),
			&RotateProxyExitResult{},
			callback,
		)
	})
}

// Uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) RotateProxyExitSync(args *RotateProxyExitArgs) (*RotateProxyExitResult, error) {
	return connect.HttpPostWithRawFunction(
		self.ctx,
		connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
		fmt.Sprintf("%s/network/proxy/rotate-exit", self.apiUrl),
		args,
		self.GetByJwt(),
		&RotateProxyExitResult{},
		connect.NewNoopApiCallback[*RotateProxyExitResult](),
	)
}

/**
 * Make a WireGuard proxy a new config
 */

type CreateProxyWgConfigArgs struct {
	// ClientId is the WireGuard proxy's client
	ClientId *Id `json:"client_id"`
	// RevokePrevious ends the config used until now at once, instead of after
	// 30 days: for a lost device or a leaked file
	RevokePrevious bool `json:"revoke_previous,omitempty"`
}

type CreateProxyWgConfigResult struct {
	// WgConfig is the new config, with its private key and shared secret. Only
	// this answer holds it: save it now.
	WgConfig *WgConfig `json:"wg_config,omitempty"`
	// PreviousExpireTime is when the config used until now stops working; nil
	// when it already did
	PreviousExpireTime *Time                     `json:"previous_expire_time,omitempty"`
	Error              *CreateProxyWgConfigError `json:"error,omitempty"`
}

// A refused new config: the one in use keeps working
type CreateProxyWgConfigError struct {
	// the proxy got a new config in the last minute, or 20 today
	RateLimited bool `json:"rate_limited,omitempty"`
	// WireGuard is not in the network's plan
	UpgradeRequired bool `json:"upgrade_required,omitempty"`
	// a shared secret cannot be set for this proxy right now
	Unavailable bool   `json:"unavailable,omitempty"`
	Message     string `json:"message"`
}

type CreateProxyWgConfigCallback connect.ApiCallback[*CreateProxyWgConfigResult]

// Makes a WireGuard proxy a new config: a new key pair, a new tunnel address and
// a shared secret (WireGuard's preshared key). The config used until now keeps
// working for 30 days, or until the next new config. It administers the
// network's proxies, so it is sent with the network credential
// (apiAdminRouteAccess). The config is shown once. One call is one operation: a
// request whose answer is lost is retried with the call's idempotency key, and
// is answered with the config it made, rather than refused by the minute's
// limit or answered with another. A user who tries again calls again, with a
// new key.
func (self *Api) CreateProxyWgConfig(args *CreateProxyWgConfigArgs, callback CreateProxyWgConfigCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/network/proxy/wg-config", self.apiUrl),
			args,
			self.GetByJwt(),
			&CreateProxyWgConfigResult{},
			callback,
		)
	})
}

// Uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) CreateProxyWgConfigSync(args *CreateProxyWgConfigArgs) (*CreateProxyWgConfigResult, error) {
	return connect.HttpPostWithRawFunction(
		self.ctx,
		connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
		fmt.Sprintf("%s/network/proxy/wg-config", self.apiUrl),
		args,
		self.GetByJwt(),
		&CreateProxyWgConfigResult{},
		connect.NewNoopApiCallback[*CreateProxyWgConfigResult](),
	)
}

/**
 * Make a proxy a new OpenVPN profile
 */

type CreateProxyOpenVpnProfileArgs struct {
	// ClientId is the proxy's client
	ClientId *Id `json:"client_id"`
	// Transport is the one transport the new profile carries
	// (OpenVpnTransport*). Empty keeps the transport of the profile used until
	// now, or "udp" when there is none. A new profile is how a user switches
	// between UDP and TCP.
	Transport string `json:"transport,omitempty"`
	// RevokePrevious ends the profile used until now at once, instead of after
	// 30 days: for a lost device or a leaked file
	RevokePrevious bool `json:"revoke_previous,omitempty"`
}

type CreateProxyOpenVpnProfileResult struct {
	// OpenVpnProfile is the new profile, with every field. Only this answer
	// holds it: save it now.
	OpenVpnProfile *OpenVpnProfile `json:"openvpn_profile,omitempty"`
	// PreviousExpireTime is when the profile used until now stops working; nil
	// when there was none, or it ended now
	PreviousExpireTime *Time                           `json:"previous_expire_time,omitempty"`
	Error              *CreateProxyOpenVpnProfileError `json:"error,omitempty"`
}

// A refused new profile: the one in use keeps working. A proxy that is not
// the network's, or that has WireGuard, is refused with Message alone.
type CreateProxyOpenVpnProfileError struct {
	// the proxy got a new profile in the last minute, or 20 today
	RateLimited bool `json:"rate_limited,omitempty"`
	// OpenVPN is not in the network's plan
	UpgradeRequired bool `json:"upgrade_required,omitempty"`
	// the proxy's host cannot serve OpenVPN right now; nothing changed
	Unavailable bool   `json:"unavailable,omitempty"`
	Message     string `json:"message"`
}

type CreateProxyOpenVpnProfileCallback connect.ApiCallback[*CreateProxyOpenVpnProfileResult]

// Makes a hosted proxy a new OpenVPN profile (UR Pro): a new key pair and
// certificate and a new tls-crypt-v2 key, in a `.ovpn` file that stock OpenVPN
// clients import as it is. Any hosted proxy of the network without WireGuard
// can get one, so an HTTP-only proxy can add OpenVPN this way. The profile used
// until now keeps working for 30 days, or until the next new profile. It
// administers the network's proxies, so it is sent with the network credential
// (apiAdminRouteAccess). The profile is shown once. One call is one operation:
// a request whose answer is lost is retried with the call's idempotency key,
// and is answered with the profile it made, rather than refused by the
// minute's limit or answered with another. A user who tries again calls again,
// with a new key.
func (self *Api) CreateProxyOpenVpnProfile(args *CreateProxyOpenVpnProfileArgs, callback CreateProxyOpenVpnProfileCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/network/proxy/openvpn-profile", self.apiUrl),
			args,
			self.GetByJwt(),
			&CreateProxyOpenVpnProfileResult{},
			callback,
		)
	})
}

// Uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) CreateProxyOpenVpnProfileSync(args *CreateProxyOpenVpnProfileArgs) (*CreateProxyOpenVpnProfileResult, error) {
	return connect.HttpPostWithRawFunction(
		self.ctx,
		connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
		fmt.Sprintf("%s/network/proxy/openvpn-profile", self.apiUrl),
		args,
		self.GetByJwt(),
		&CreateProxyOpenVpnProfileResult{},
		connect.NewNoopApiCallback[*CreateProxyOpenVpnProfileResult](),
	)
}

/**
 * Revoke a proxy's OpenVPN profiles
 */

type RevokeProxyOpenVpnProfilesArgs struct {
	// ClientId is the proxy's client
	ClientId *Id `json:"client_id"`
	// ProfileId is the one profile to revoke; nil revokes every profile of the
	// proxy
	ProfileId *Id `json:"profile_id,omitempty"`
}

type RevokeProxyOpenVpnProfilesResult struct {
	// RevokedProfileIds are the profiles this call revoked; empty when there
	// was nothing left to revoke
	RevokedProfileIds *IdList                          `json:"revoked_profile_ids"`
	Error             *RevokeProxyOpenVpnProfilesError `json:"error,omitempty"`
}

// A refused revoke: a proxy that is not the network's, or a ProfileId that
// names no live profile of the proxy
type RevokeProxyOpenVpnProfilesError struct {
	Message string `json:"message"`
}

type RevokeProxyOpenVpnProfilesCallback connect.ApiCallback[*RevokeProxyOpenVpnProfilesResult]

// Revokes one OpenVPN profile of a hosted proxy (ProfileId), or every one. A
// revoked profile stops at once: its new connections get no answer, and a live
// tunnel on it is told so and closed within seconds. The proxy keeps working
// for HTTP, HTTPS and SOCKS, and can get a new profile
// (CreateProxyOpenVpnProfile). Revoking is idempotent and has no rate limit.
// It administers the network's proxies, so it is sent with the network
// credential (apiAdminRouteAccess).
func (self *Api) RevokeProxyOpenVpnProfiles(args *RevokeProxyOpenVpnProfilesArgs, callback RevokeProxyOpenVpnProfilesCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/proxy/openvpn-profile/revoke", self.apiUrl),
			args,
			self.GetByJwt(),
			&RevokeProxyOpenVpnProfilesResult{},
			callback,
		)
	})
}

// Uses the API lifetime as its bound.
//
//gomobile:noexport
func (self *Api) RevokeProxyOpenVpnProfilesSync(args *RevokeProxyOpenVpnProfilesArgs) (*RevokeProxyOpenVpnProfilesResult, error) {
	return connect.HttpPostWithRawFunction(
		self.ctx,
		self.getHttpPostRaw(),
		fmt.Sprintf("%s/network/proxy/openvpn-profile/revoke", self.apiUrl),
		args,
		self.GetByJwt(),
		&RevokeProxyOpenVpnProfilesResult{},
		connect.NewNoopApiCallback[*RevokeProxyOpenVpnProfilesResult](),
	)
}

/**
 * Create API Key
 */

type CreateApiKeyArgs struct {
	Name string `json:"name"`
	// what the key may do, within its creator's reach. Nil or empty is all,
	// the only scope the server grants so far; it refuses another.
	Scopes *StringList `json:"scopes,omitempty"`
	// the key's lifetime in seconds, at most 365 days. Zero asks for the
	// longest, 365 days.
	DurationSeconds int64 `json:"duration_seconds,omitempty"`
	// creates an agent key with this policy (api_agent_key.go). Nil creates an
	// API key as before, with no caps, live until it expires or is deleted.
	Agent *AgentKeyPolicyArgs `json:"agent,omitempty"`
}

type CreateApiKeyResult struct {
	Id     *Id    `json:"id,omitempty"`
	ApiKey string `json:"api_key,omitempty"`
	Name   string `json:"name,omitempty"`
	// nil from a server that stores neither, whose keys have the creator's
	// whole reach and no expiry
	Scopes     *StringList `json:"scopes,omitempty"`
	ExpireTime *Time       `json:"expire_time,omitempty"`
	// the new agent key's policy as the server keeps it; nil for an API key
	// without one
	Agent *AgentKeyPolicy `json:"agent,omitempty"`
	Error *ApiError       `json:"error,omitempty"`
}

type CreateApiKeyCallback connect.ApiCallback[*CreateApiKeyResult]

// The key is shown once, and the server keeps only its digest. One call is one
// operation: a request whose answer is lost is retried with the call's
// idempotency key, and is answered with the key it minted, rather than minting
// a second and leaving the first live with nobody holding it. A user who tries
// again calls again, with a new key. An agent key (Agent) mints no keys: the
// server answers it 403.
func (self *Api) CreateApiKey(args *CreateApiKeyArgs, callback CreateApiKeyCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/account/api-key", self.apiUrl),
			args,
			self.GetByJwt(),
			&CreateApiKeyResult{},
			callback,
		)
	})
}

/**
 * List API Keys
 */

type ListApiKeysResult struct {
	ApiKeys *PublicAccountApiKeyList `json:"api_keys,omitempty"`
	Error   *ApiError                `json:"error,omitempty"`
}

type ListApiKeysCallback connect.ApiCallback[*ListApiKeysResult]

func (self *Api) ListApiKeys(callback ListApiKeysCallback) {
	go connect.HandleError(func() {
		connect.HttpGetWithRawFunction(
			self.ctx,
			self.getHttpGetRaw(),
			fmt.Sprintf("%s/account/api-keys", self.apiUrl),
			self.GetByJwt(),
			&ListApiKeysResult{},
			callback,
		)
	})
}

/**
 * Delete API Key
 */

type DeleteApiKeyArgs struct {
	Id *Id `json:"id"`
}

type DeleteApiKeyResult struct {
	Error *ApiError `json:"error,omitempty"`
}

type DeleteApiKeyCallback connect.ApiCallback[*DeleteApiKeyResult]

// DeleteApiKey removes one api key by id (POST /account/api-key/remove).
// An earlier form issued a GET with no body, which the server route never
// accepted.
func (self *Api) DeleteApiKey(args *DeleteApiKeyArgs, callback DeleteApiKeyCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/api-key/remove", self.apiUrl),
			args,
			self.GetByJwt(),
			&DeleteApiKeyResult{},
			callback,
		)
	})
}

// --- GenerateSeedphrase ---

type GenerateSeedphraseCallback connect.ApiCallback[*GenerateSeedphraseResult]

type GenerateSeedphraseArgs struct{}

type GenerateSeedphraseResult struct {
	Seedphrase string    `json:"seedphrase"`
	Error      *ApiError `json:"error,omitempty"`
}

// The seedphrase is shown once. One call is one operation: a request whose
// answer is lost is retried with the call's idempotency key, and is answered
// with the phrase, rather than told that one exists. A user who tries again
// calls again, with a new key.
func (self *Api) GenerateSeedphrase(args *GenerateSeedphraseArgs, callback GenerateSeedphraseCallback) {
	runAsyncApiRequest[*GenerateSeedphraseResult](callback, func(callback connect.ApiCallback[*GenerateSeedphraseResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/auth/generate-seedphrase", self.apiUrl),
			args,
			self.GetByJwt(),
			&GenerateSeedphraseResult{},
			callback,
		)
	})
}

// --- RegenerateSeedphrase ---

type RegenerateSeedphraseCallback connect.ApiCallback[*RegenerateSeedphraseResult]

type RegenerateSeedphraseArgs struct{}

type RegenerateSeedphraseResult struct {
	Seedphrase string    `json:"seedphrase"`
	Error      *ApiError `json:"error,omitempty"`
}

// One call is one operation: a request whose answer is lost is retried with
// the call's idempotency key, and is answered with the phrase it made, rather
// than replacing that one with another, which would leave the phrase in the
// lost answer dead. A user who tries again calls again, with a new key.
func (self *Api) RegenerateSeedphrase(args *RegenerateSeedphraseArgs, callback RegenerateSeedphraseCallback) {
	runAsyncApiRequest[*RegenerateSeedphraseResult](callback, func(callback connect.ApiCallback[*RegenerateSeedphraseResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			connect.NewIdempotentOperation(self.idempotentOperationSettings).HttpPostRaw(self.getHttpPostRaw()),
			fmt.Sprintf("%s/auth/regenerate-seedphrase", self.apiUrl),
			args,
			self.GetByJwt(),
			&RegenerateSeedphraseResult{},
			callback,
		)
	})
}

// --- AddAuth ---

type AddAuthCallback connect.ApiCallback[*AddAuthResult]

type AddAuthArgs struct {
	UserAuth    string          `json:"user_auth,omitempty"`
	Password    string          `json:"password,omitempty"`
	AuthJwt     string          `json:"auth_jwt,omitempty"`
	AuthJwtType string          `json:"auth_jwt_type,omitempty"`
	WalletAuth  *WalletAuthArgs `json:"wallet_auth,omitempty"`
}

type AddAuthResult struct {
	Error *AddAuthError `json:"error,omitempty"`
}

type AddAuthError struct {
	// WalletAuthErrorCodeSignatureMismatch, else ""; "" from older servers
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

func (self *Api) AddAuth(args *AddAuthArgs, callback AddAuthCallback) {
	var requestArgs any = args
	if args != nil {
		requestArgs = withSignInSecret(args, args.AuthJwt)
	}
	runAsyncApiRequest[*AddAuthResult](callback, func(callback connect.ApiCallback[*AddAuthResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/auth/add-auth", self.apiUrl),
			requestArgs,
			self.GetByJwt(),
			&AddAuthResult{},
			callback,
		)
	})
}

// --- RemoveAuth ---

type RemoveAuthCallback connect.ApiCallback[*RemoveAuthResult]

type RemoveAuthArgs struct {
	AuthType string `json:"auth_type"`
}

type RemoveAuthResult struct {
	Error *RemoveAuthError `json:"error,omitempty"`
}

type RemoveAuthError struct {
	Message string `json:"message"`
}

func (self *Api) RemoveAuth(args *RemoveAuthArgs, callback RemoveAuthCallback) {
	runAsyncApiRequest[*RemoveAuthResult](callback, func(callback connect.ApiCallback[*RemoveAuthResult]) {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/auth/remove-auth", self.apiUrl),
			args,
			self.GetByJwt(),
			&RemoveAuthResult{},
			callback,
		)
	})
}

// --- ChangeNetworkName ---

type ChangeNetworkNameCallback connect.ApiCallback[*ChangeNetworkNameResult]

type ChangeNetworkNameArgs struct {
	NewName string `json:"new_name"`
	// NetworkName is an alias of NewName the server also accepts (it reads
	// network_name first, then new_name); callers set one or the other
	NetworkName string `json:"network_name,omitempty"`
}

type ChangeNetworkNameResult struct {
	NetworkName string                  `json:"network_name"`
	Error       *ChangeNetworkNameError `json:"error,omitempty"`
}

type ChangeNetworkNameError struct {
	Message string `json:"message"`
}

func (self *Api) ChangeNetworkName(args *ChangeNetworkNameArgs, callback ChangeNetworkNameCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/change-name", self.apiUrl),
			args,
			self.GetByJwt(),
			&ChangeNetworkNameResult{},
			callback,
		)
	})
}

// --- ClaimNetworkName ---

type ClaimNetworkNameCallback connect.ApiCallback[*ClaimNetworkNameResult]

type ClaimNetworkNameArgs struct {
	NewName string `json:"new_name"`
	// see ChangeNetworkNameArgs.NetworkName
	NetworkName string `json:"network_name,omitempty"`
}

type ClaimNetworkNameResult struct {
	NetworkName string                 `json:"network_name"`
	Error       *ClaimNetworkNameError `json:"error,omitempty"`
}

type ClaimNetworkNameError struct {
	Message string `json:"message"`
}

func (self *Api) ClaimNetworkName(args *ClaimNetworkNameArgs, callback ClaimNetworkNameCallback) {
	go connect.HandleError(func() {
		connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/account/claim-name", self.apiUrl),
			args,
			self.GetByJwt(),
			&ClaimNetworkNameResult{},
			callback,
		)
	})
}
