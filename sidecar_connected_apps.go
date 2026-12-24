//go:build !ios_extension && !js

// Connected apps (DESIGN-UI A5, DESIGN §7.8): reads the person's remembered TLS sign-ins and charge grants,
// and stops a grant or forgets a site on the person's request. A state and its listener callbacks carry no
// credential. Actions use one captured API session. A confirmation from a displayed
// account must supply its expected member id and confirmation scope. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Hears a changed Connected apps state on a Go thread. A listener may close its own subscription.
type SidecarConnectedAppsListener interface {
	OnConnectedAppsChanged()
}

// The action and read bounds, and the cadence while the screen holds a listener.
type sidecarConnectedAppsSettings struct {
	CallTimeout     time.Duration
	RefreshInterval time.Duration
}

// The screen's normal call bound and refresh cadence.
func defaultSidecarConnectedAppsSettings() sidecarConnectedAppsSettings {
	return sidecarConnectedAppsSettings{CallTimeout: 30 * time.Second, RefreshInterval: time.Minute}
}

// The view controller of a Sidecar's Connected apps screen.
type SidecarConnectedApps struct {
	ctx      context.Context
	cancel   context.CancelFunc
	network  func() (string, uint64)
	settings sidecarConnectedAppsSettings
	after    func(time.Duration) <-chan time.Time
	wake     chan struct{}
	changed  chan struct{}

	closeOnce sync.Once

	stateLock         sync.Mutex
	owner             *Sidecar
	api               *Api
	apiRevision       uint64
	apiHoldCount      int
	stopApiWatch      context.CancelFunc
	readRevision      uint64
	stateScope        sidecarConnectedAppsScope
	stateJson         string
	confirmationScope string
	listeners         map[*sidecarConnectedAppsListen]struct{}

	removeLocalWatch func()
}

// One subscription. Two registrations of one listener close independently.
type sidecarConnectedAppsListen struct {
	listener SidecarConnectedAppsListener
	retired  atomic.Bool
}

// Stops admission and lets an owning adapter begin releasing its resources.
func (self *sidecarConnectedAppsListen) retire() {
	if self.retired.Swap(true) {
		return
	}
	if owner, ok := self.listener.(interface{ ConnectedAppsListenerDetached() }); ok {
		connect.HandleError(owner.ConnectedAppsListenerDetached)
	}
}

// Identifies the selected account and Sidecar network without retaining the credential in the view.
type sidecarConnectedAppsScope struct {
	api                  *Api
	apiRevision          uint64
	apiClosed            bool
	credentialGeneration uint64
	networkId            string
	networkRevision      uint64
}

// The captured API session and revision of a sites read.
type sidecarConnectedAppsCall struct {
	scope             sidecarConnectedAppsScope
	session           *apiTeamMemberSession
	readRevision      uint64
	confirmationScope string
}

// State as the app reads it.
type sidecarConnectedAppsState struct {
	ConfirmationScope string                            `json:"confirmation_scope,omitempty"`
	SignedIn          bool                              `json:"signed_in"`
	Sites             []sidecarConnectedAppsSite        `json:"sites"`
	Unavailable       []sidecarConnectedAppsUnavailable `json:"unavailable,omitempty"`
}

// Why one named part of the state is absent.
type sidecarConnectedAppsUnavailable struct {
	Part    string `json:"part"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// A site's remembered decision and optional latest grant.
type sidecarConnectedAppsSite struct {
	Origin        string                      `json:"origin"`
	Host          string                      `json:"host"`
	Port          int                         `json:"port"`
	FirstSignInMs *int64                      `json:"first_sign_in_ms,omitempty"`
	LastSignInMs  *int64                      `json:"last_sign_in_ms,omitempty"`
	ClientId      *Id                         `json:"client_id,omitempty"`
	AcceptCharge  bool                        `json:"accept_charge"`
	Charge        *sidecarConnectedAppsCharge `json:"charge,omitempty"`
	// A revoke stopped the displayed grant. The remembered renewal decision and usage are being read again.
	ChargeRefreshing bool `json:"charge_refreshing,omitempty"`
}

// The grant and the account's usage for the month containing month_start.
type sidecarConnectedAppsCharge struct {
	GrantId        *Id    `json:"grant_id"`
	VisitorPays    string `json:"visitor_pays"`
	IssueMs        int64  `json:"issue_ms"`
	RenewMs        int64  `json:"renew_ms"`
	ExpireMs       int64  `json:"expire_ms"`
	Revoked        bool   `json:"revoked"`
	MonthStart     string `json:"month_start"`
	MonthByteCount int64  `json:"month_byte_count"`
}

const sidecarConnectedAppsEmptyState = `{"signed_in":false,"sites":[]}`

// The Connected apps controller for this Sidecar. The same handle is returned after Close.
func (self *Sidecar) ConnectedApps() *SidecarConnectedApps {
	apps, _ := traceWithReturn(func() *SidecarConnectedApps {
		apps, local := func() (*SidecarConnectedApps, *sidecar.Sidecar) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.connectedApps != nil {
				return self.connectedApps, nil
			}
			local := self.local
			if self.closed {
				local = nil
			}
			network := sidecarConnectedAppsLocalNetwork(local)
			if self.remote != nil {
				// the daemon has no part in it: the sites are those of the app's own sign-in
				network = nil
			}
			apps := newSidecarConnectedApps(self.ctx, self, network, defaultSidecarConnectedAppsSettings())
			if self.closed {
				apps.cancel()
			}
			self.connectedApps = apps
			return apps, local
		}()
		if local != nil {
			apps.watchLocalSelection(local)
		}
		return apps
	})
	return apps
}

// Tracks the local identity as the core installs it. The controller samples this reader under its state lock.
// A new sidecar id restarts its generation even when it enrolls in the same network.
func sidecarConnectedAppsLocalNetwork(local *sidecar.Sidecar) func() (string, uint64) {
	type selection struct {
		networkId  sidecar.Id
		sidecarId  sidecar.Id
		generation int64
	}
	var selected selection
	var revision uint64
	return func() (string, uint64) {
		var current selection
		if local != nil {
			if identity := local.Identity(); identity != nil && identity.Generation > 0 {
				if networkId := local.NetworkId(); networkId != nil && *networkId == identity.NetworkId {
					current = selection{networkId: *networkId, sidecarId: identity.SidecarId, generation: identity.Generation}
				}
			}
		}
		if selected != current {
			selected = current
			revision++
		}
		if selected.networkId == (sidecar.Id{}) {
			return "", revision
		}
		return selected.networkId.String(), revision
	}
}

// Reads the current selection after a core state event, even while a transport or app listener waits.
func (self *SidecarConnectedApps) watchLocalSelection(local *sidecar.Sidecar) {
	wake := make(chan struct{}, 1)
	remove := local.AddEventCallback(func(event sidecar.SidecarEvent) {
		if event.Kind == sidecar.SidecarEventState {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	self.stateLock.Lock()
	if self.closedWithLock() {
		self.stateLock.Unlock()
		remove()
		return
	}
	self.removeLocalWatch = remove
	self.stateLock.Unlock()
	go connect.HandleError(func() {
		// Subscribe before the first read to cover an enrollment during attachment.
		for {
			self.refreshScope(false)
			select {
			case <-self.ctx.Done():
				return
			case <-wake:
			}
		}
	})
}

// Starts the view's workers. network reads the selected network and revision without making an RPC. Nil: the network
// of the sign-in itself, where no local core selects one. owner may be nil.
func newSidecarConnectedApps(ctx context.Context, owner *Sidecar, network func() (string, uint64), settings sidecarConnectedAppsSettings) *SidecarConnectedApps {
	return newSidecarConnectedAppsWith(ctx, owner, network, settings, time.After)
}

// Lets tests drive the listener refresh cadence.
func newSidecarConnectedAppsWith(ctx context.Context, owner *Sidecar, network func() (string, uint64), settings sidecarConnectedAppsSettings,
	after func(time.Duration) <-chan time.Time) *SidecarConnectedApps {
	ctx, cancel := context.WithCancel(ctx)
	apps := &SidecarConnectedApps{
		ctx: ctx, cancel: cancel, owner: owner, network: network, settings: settings, after: after,
		wake: make(chan struct{}, 1), changed: make(chan struct{}, 1),
		stateJson: sidecarConnectedAppsEmptyState, listeners: map[*sidecarConnectedAppsListen]struct{}{},
	}
	go connect.HandleError(func() {
		defer apps.close()
		apps.run()
	})
	go connect.HandleError(apps.notify)
	return apps
}

// Ends the view, its API requests and its listeners.
func (self *SidecarConnectedApps) close() {
	var listeners []*sidecarConnectedAppsListen
	self.closeOnce.Do(func() {
		self.cancel()
		self.stateLock.Lock()
		removeLocalWatch := self.removeLocalWatch
		self.removeLocalWatch = nil
		self.stopApiWatch = nil
		self.owner = nil
		self.api = nil
		self.network = nil
		self.stateScope = sidecarConnectedAppsScope{}
		self.stateJson = sidecarConnectedAppsEmptyState
		self.confirmationScope = ""
		for listen := range self.listeners {
			listeners = append(listeners, listen)
		}
		clear(self.listeners)
		self.stateLock.Unlock()
		if removeLocalWatch != nil {
			removeLocalWatch()
		}
	})
	for _, listen := range listeners {
		listen.retire()
	}
}

// Uses the person's network sign-in from api and refreshes the state. Nil clears the sign-in.
func (self *SidecarConnectedApps) SetApi(api *Api) {
	self.stateLock.Lock()
	if self.api != api && !self.closedWithLock() {
		if self.stopApiWatch != nil {
			self.stopApiWatch()
			self.stopApiWatch = nil
		}
		self.api = api
		self.apiRevision++
		self.setStateWithLock(self.scopeWithLock(), sidecarConnectedAppsEmptyState)
		if api != nil && api.ctx != nil && api.networkRenewer != nil {
			ctx, cancel := context.WithCancel(self.ctx)
			self.stopApiWatch = cancel
			revision := self.apiRevision
			go connect.HandleError(func() {
				defer cancel()
				self.watchApi(ctx, api, revision)
			})
		}
	}
	self.stateLock.Unlock()
	self.Refresh()
}

// Uses api, as SetApi does, until the last one that holds one lets go: what a site is signed in to is kept while a
// screen needs it alone.
func (self *SidecarConnectedApps) holdApi(api *Api) (release func()) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.apiHoldCount += 1
	}()
	self.SetApi(api)
	var once sync.Once
	return func() {
		once.Do(func() {
			last := func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.apiHoldCount -= 1
				return self.apiHoldCount == 0 && self.api == api
			}()
			if last {
				self.SetApi(nil)
			}
		})
	}
}

// Invalidates a replaced or withdrawn credential even while the list worker holds a request.
func (self *SidecarConnectedApps) watchApi(ctx context.Context, api *Api, revision uint64) {
	for ctx.Err() == nil {
		// Subscribe before sampling the generation. Device installation can change it without an auth event.
		changed := api.networkRenewer.monitor.NotifyChannel()
		self.stateLock.Lock()
		if self.api != api || self.apiRevision != revision || self.closedWithLock() || ctx.Err() != nil {
			self.stateLock.Unlock()
			return
		}
		scope := self.scopeWithLock()
		if scope != self.stateScope {
			self.setStateWithLock(scope, sidecarConnectedAppsEmptyState)
			self.queueRefresh()
		}
		self.stateLock.Unlock()
		if scope.apiClosed {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-api.ctx.Done():
		case <-changed:
		}
	}
}

// The latest Connected apps state as JSON.
func (self *SidecarConnectedApps) State() (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.currentWithLock(self.stateScope) {
		return sidecarConnectedAppsEmptyState, nil
	}
	return self.stateJson, nil
}

// Returns the displayed member's sites and an opaque confirmation_scope for
// actions on this snapshot. Discard an open confirmation when its scope changes.
func (self *SidecarConnectedApps) StateForMember(expectedMemberId string) (string, error) {
	call, live := self.capture()
	if !live {
		return sidecarConnectedAppsEmptyState, nil
	}
	if refusal := call.credentialRefusal(&expectedMemberId); refusal != nil {
		encoded, err := json.Marshal(sidecarConnectedAppsState{
			Sites:       []sidecarConnectedAppsSite{},
			Unavailable: []sidecarConnectedAppsUnavailable{{Part: "sites", Code: refusal.Code, Message: refusal.Message}},
		})
		return string(encoded), err
	}
	state, scope := self.memberState(call.scope)
	if scope == "" {
		return sidecarConnectedAppsEmptyState, nil
	}
	if state.SignedIn && len(state.Sites) != 0 && len(state.Unavailable) == 0 {
		state.ConfirmationScope = scope
	}
	encoded, err := json.Marshal(state)
	call.confirmationScope = scope
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !self.currentCallWithLock(call) {
		return sidecarConnectedAppsEmptyState, nil
	}
	return string(encoded), err
}

// Samples the sites and scope together. Decode without the lock. The caller
// checks the scope again before returning the state or sending a request.
func (self *SidecarConnectedApps) memberState(scope sidecarConnectedAppsScope) (sidecarConnectedAppsState, string) {
	encoded, confirmationScope := func() (string, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.stateScope != scope {
			return "", ""
		}
		return self.stateJson, self.confirmationScope
	}()
	var state sidecarConnectedAppsState
	if confirmationScope == "" || json.Unmarshal([]byte(encoded), &state) != nil {
		return sidecarConnectedAppsState{}, ""
	}
	return state, confirmationScope
}

// Reconciles the selected Sidecar network, then asks the worker for a fresh list.
func (self *SidecarConnectedApps) Refresh() {
	self.refreshScope(true)
}

// A core event refreshes the list when it changes the selection.
func (self *SidecarConnectedApps) refreshScope(force bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closedWithLock() {
		return
	}
	if scope := self.scopeWithLock(); scope != self.stateScope {
		self.setStateWithLock(scope, sidecarConnectedAppsEmptyState)
		force = true
	}
	if force {
		self.queueRefresh()
	}
}

// Wakes the read worker without waiting for its current request.
func (self *SidecarConnectedApps) queueRefresh() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Listens for changes and requests a fresh reading.
func (self *SidecarConnectedApps) AddListener(listener SidecarConnectedAppsListener) Sub {
	listen := &sidecarConnectedAppsListen{listener: listener}
	self.stateLock.Lock()
	if listener == nil || self.closedWithLock() {
		self.stateLock.Unlock()
		listen.retire()
		return newSub(func() {})
	}
	self.listeners[listen] = struct{}{}
	self.stateLock.Unlock()
	self.Refresh()
	return newSub(func() {
		listen.retire()
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.listeners, listen)
	})
}

// Whether a screen still holds a listener.
func (self *SidecarConnectedApps) listening() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return 0 < len(self.listeners)
}

// Reads once per wake, or on the cadence while the screen is listening.
func (self *SidecarConnectedApps) run() {
	for self.ctx.Err() == nil {
		var tick <-chan time.Time
		if 0 < self.settings.RefreshInterval && self.listening() {
			tick = self.after(self.settings.RefreshInterval)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-tick:
			if !self.listening() {
				continue
			}
		}
		self.refresh()
	}
}

// Captures both the API choice and its installed network sign-in and transports.
func (self *SidecarConnectedApps) capture() (sidecarConnectedAppsCall, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closedWithLock() {
		return sidecarConnectedAppsCall{}, false
	}
	call := sidecarConnectedAppsCall{scope: self.scopeWithLock(), readRevision: self.readRevision}
	if self.api != nil && !call.scope.apiClosed {
		call.session = self.api.captureTeamMemberSession()
		call.scope.credentialGeneration = call.session.target.generation
	}
	return call, !self.closedWithLock()
}

// The current selected account and network, with stateLock held.
func (self *SidecarConnectedApps) scopeWithLock() sidecarConnectedAppsScope {
	scope := sidecarConnectedAppsScope{api: self.api, apiRevision: self.apiRevision}
	if self.network != nil {
		scope.networkId, scope.networkRevision = self.network()
	} else if self.api != nil {
		scope.networkId = sidecarConnectedAppsSignInNetwork(self.api)
	}
	if self.api != nil {
		scope.apiClosed = self.api.ctx == nil || self.api.ctx.Err() != nil
		scope.credentialGeneration = self.api.sessionCredentialGeneration()
	}
	return scope
}

// The network of the person signed in to api, "" for none. A person signed in again has another credential generation.
func sidecarConnectedAppsSignInNetwork(api *Api) string {
	claims, _ := unverifiedCredentialClaims(api.captureNetworkTarget().byJwt)
	text, _ := claims["network_id"].(string)
	if networkId := parseConnectedAppsId(text); networkId != nil {
		return networkId.String()
	}
	return ""
}

// Checks the owner's public close flag. The view takes its stateLock before the owner's stateLock.
// Sidecar.Close releases the owner lock before closing the view. The accessor also releases it before attaching
// the view's selection observer.
func (self *SidecarConnectedApps) closedWithLock() bool {
	if self.ctx.Err() != nil {
		return true
	}
	if owner := self.owner; owner != nil {
		owner.stateLock.Lock()
		closed := owner.closed
		owner.stateLock.Unlock()
		if closed {
			return true
		}
	}
	// The view can be canceled while reading the owner's state.
	return self.ctx.Err() != nil
}

// Checks the current scope and admits a read or notification while the owner is live.
// If the owner lock is busy, wait for its close flag and sample the scope again before admitting.
func (self *SidecarConnectedApps) currentWithLock(scope sidecarConnectedAppsScope) bool {
	owner := self.owner
	for self.ctx.Err() == nil && self.scopeWithLock() == scope {
		if owner == nil {
			return self.ctx.Err() == nil
		}
		if owner.stateLock.TryLock() {
			closed := owner.closed
			owner.stateLock.Unlock()
			return !closed && self.ctx.Err() == nil
		}
		if self.closedWithLock() {
			return false
		}
	}
	return false
}

// Checks the captured sign-in against the network and any member who confirmed an action.
// The server verifies the credential.
func (self *sidecarConnectedAppsCall) credentialRefusal(expectedMemberId *string) *SidecarResult {
	if self.scope.apiClosed {
		return &SidecarResult{Code: "closed", Message: "The API closed."}
	}
	if self.session == nil {
		return sidecarConnectedAppsNeedSignIn()
	}
	claims, valid := unverifiedCredentialClaims(self.session.target.byJwt)
	userText, _ := claims["user_id"].(string)
	networkText, _ := claims["network_id"].(string)
	userId, userErr := ParseId(userText)
	networkId, networkErr := ParseId(networkText)
	if !valid || claims["client_id"] != nil || claims["api_key_id"] != nil || userErr != nil || networkErr != nil ||
		userId.id == [16]byte{} || networkId.id == [16]byte{} {
		return sidecarConnectedAppsNeedSignIn()
	}
	if self.scope.networkId == "" {
		return &SidecarResult{Code: "unavailable", Message: "The Connected apps network is unavailable."}
	}
	if self.scope.networkId != networkId.String() {
		return &SidecarResult{Code: "wrong_network", Message: "The sign-in is for another network."}
	}
	if expectedMemberId != nil {
		expectedId := parseConnectedAppsId(*expectedMemberId)
		if expectedId == nil {
			return &SidecarResult{Code: "request", Message: "Name the member who confirmed this action."}
		}
		// A personal network's member is its owner. A team membership has
		// its own id and never falls back to the user on a malformed claim.
		memberText := userText
		if claim, present := claims["member_id"]; present {
			memberText, _ = claim.(string)
		}
		memberId := parseConnectedAppsId(memberText)
		if memberId == nil || memberId.Cmp(expectedId) != 0 {
			return &SidecarResult{Code: "wrong_member", Message: "The sign-in does not match the member who confirmed this action."}
		}
	}
	return nil
}

// The site's routes take the person's sign-in.
func sidecarConnectedAppsNeedSignIn() *SidecarResult {
	return &SidecarResult{Code: "credential", Message: "Sign in to manage your connected apps."}
}

// A confirmed action also belongs to the displayed snapshot. Ordinary reads
// and older actions have no confirmation scope.
func (self *SidecarConnectedApps) currentCallWithLock(call sidecarConnectedAppsCall) bool {
	return (call.confirmationScope == "" || call.confirmationScope == self.confirmationScope) && self.currentWithLock(call.scope)
}

// A request uses the captured transport and checks its scope again before returning data to the caller.
func (self *SidecarConnectedApps) request(call sidecarConnectedAppsCall, path string, args *apiChargeGrantRevokeArgs, result any) *SidecarResult {
	self.stateLock.Lock()
	current := self.currentCallWithLock(call)
	self.stateLock.Unlock()
	if !current {
		return self.staleCall(call.scope)
	}
	ctx, cancel := context.WithTimeout(call.session.api.ctx, self.settings.CallTimeout)
	defer cancel()
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	if self.ctx.Err() != nil {
		return self.staleCall(call.scope)
	}
	err := apiChargeGrantRequest(ctx, call.session, path, args, result)
	if err == nil {
		err = ctx.Err()
	}
	self.stateLock.Lock()
	current = self.currentCallWithLock(call)
	self.stateLock.Unlock()
	if !current {
		return self.staleCall(call.scope)
	}
	if err == nil {
		return nil
	}
	if ConfirmedClientRefreshRejection(err) && call.session.api.rejectNetworkCredential(call.session.target, confirmedRejectionCause(err)) {
		self.Refresh()
		return &SidecarResult{Code: "signed_out", Message: "Sign in again to see your connected apps."}
	}
	var status *connect.HttpStatusError
	if errors.As(err, &status) && status != nil {
		switch status.StatusCode {
		case http.StatusBadRequest:
			return &SidecarResult{Code: "request", Message: "The connected apps request was refused."}
		case http.StatusForbidden:
			return sidecarConnectedAppsNeedSignIn()
		}
	}
	return &SidecarResult{Code: "unavailable", Message: "Connected apps could not be reached."}
}

// The request's API or account may have gone away while the transport was working.
func (self *SidecarConnectedApps) staleCall(scope sidecarConnectedAppsScope) *SidecarResult {
	self.stateLock.Lock()
	closed := self.closedWithLock()
	self.stateLock.Unlock()
	if closed {
		return &SidecarResult{Code: "closed", Message: "The Sidecar closed."}
	}
	if scope.api != nil && (scope.api.ctx == nil || scope.api.ctx.Err() != nil) {
		return &SidecarResult{Code: "closed", Message: "The API closed."}
	}
	return &SidecarResult{Code: "session_changed", Message: "The sign-in or network changed during the request."}
}

// Reads the sites and keeps a new state if the scope still holds.
func (self *SidecarConnectedApps) refresh() {
	call, live := self.capture()
	if !live {
		return
	}
	state := sidecarConnectedAppsState{Sites: []sidecarConnectedAppsSite{}}
	refusal := call.credentialRefusal(nil)
	if refusal == nil {
		state.SignedIn = true
		var reply apiChargeGrantsResult
		refusal = self.request(call, apiChargeGrantsPath, nil, &reply)
		if refusal == nil && reply.valid() {
			for _, site := range reply.Sites {
				state.Sites = append(state.Sites, sidecarConnectedAppsSiteOf(site))
			}
			encoded, err := json.Marshal(state)
			if err == nil && !strings.Contains(string(encoded), call.session.target.byJwt) {
				self.publish(call, string(encoded))
				return
			}
			state.Sites = []sidecarConnectedAppsSite{}
		}
		if refusal == nil {
			refusal = sidecarConnectedAppsInvalidAnswer()
		}
		state.SignedIn = refusal.Code != "credential" && refusal.Code != "signed_out" && refusal.Code != "closed"
	}
	state.Unavailable = []sidecarConnectedAppsUnavailable{{Part: "sites", Code: refusal.Code, Message: refusal.Message}}
	encoded, err := json.Marshal(state)
	if err == nil {
		self.publish(call, string(encoded))
	}
}

// Publishes a read only for its original account and revision.
func (self *SidecarConnectedApps) publish(call sidecarConnectedAppsCall, encoded string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.currentCallWithLock(call) && self.readRevision == call.readRevision {
		self.setStateWithLock(call.scope, encoded)
	}
}

// Keeps a changed view and wakes its listener worker. The caller holds stateLock.
func (self *SidecarConnectedApps) setStateWithLock(scope sidecarConnectedAppsScope, encoded string) {
	if (self.stateScope == scope && self.stateJson == encoded) || !self.currentWithLock(scope) {
		return
	}
	self.stateScope, self.stateJson = scope, encoded
	// Identical reads in the same selection return above without retiring an open dialog.
	self.confirmationScope = NewId().String()
	select {
	case self.changed <- struct{}{}:
	default:
	}
}

// Listeners read the newest view while the read worker may be waiting on an API call.
func (self *SidecarConnectedApps) notify() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.changed:
		}
		self.stateLock.Lock()
		scope := self.stateScope
		listeners := make([]*sidecarConnectedAppsListen, 0, len(self.listeners))
		for listen := range self.listeners {
			listeners = append(listeners, listen)
		}
		self.stateLock.Unlock()
		for _, listen := range listeners {
			self.stateLock.Lock()
			_, present := self.listeners[listen]
			admitted := present && self.currentWithLock(scope)
			self.stateLock.Unlock()
			if admitted && !listen.retired.Load() {
				connect.HandleError(listen.listener.OnConnectedAppsChanged)
			}
		}
	}
}

// The view uses milliseconds and keeps missing sign-ins and grants absent.
func sidecarConnectedAppsSiteOf(site *apiChargeGrantSite) sidecarConnectedAppsSite {
	millis := func(value *time.Time) *int64 {
		if value == nil {
			return nil
		}
		ms := value.UnixMilli()
		return &ms
	}
	bound := sidecarConnectedAppsSite{
		Origin: site.Origin, Host: site.Host, Port: site.Port, ClientId: site.ClientId, AcceptCharge: *site.AcceptCharge,
		FirstSignInMs: millis(site.FirstSignInTime), LastSignInMs: millis(site.LastSignInTime),
	}
	if charge := site.Charge; charge != nil {
		bound.Charge = &sidecarConnectedAppsCharge{
			GrantId: charge.GrantId.id, VisitorPays: charge.VisitorPays, IssueMs: charge.IssueTime.UnixMilli(),
			RenewMs: charge.RenewTime.UnixMilli(), ExpireMs: charge.ExpireTime.UnixMilli(),
			Revoked: *charge.Revoked, MonthStart: charge.MonthStart, MonthByteCount: *charge.MonthByteCount,
		}
	}
	return bound
}

// Stops this charge grant and refreshes the site's state.
func (self *SidecarConnectedApps) Revoke(grantId string) (string, error) {
	return self.revokeGrant(nil, "", grantId)
}

// Stops the grant confirmed on the member's StateForMember snapshot.
func (self *SidecarConnectedApps) RevokeForMember(expectedMemberId string, confirmationScope string, grantId string) (string, error) {
	return self.revokeGrant(&expectedMemberId, confirmationScope, grantId)
}

// A grant action names exactly one valid grant.
func (self *SidecarConnectedApps) revokeGrant(expectedMemberId *string, confirmationScope string, grantId string) (string, error) {
	id := parseConnectedAppsId(grantId)
	if id == nil {
		return sidecarConnectedAppsJson(&SidecarResult{Code: "request", Message: "Name a charge grant to revoke."})
	}
	return self.revoke(expectedMemberId, confirmationScope, &apiChargeGrantRevokeArgs{GrantId: id})
}

// Forgets this site's sign-in, revokes its charge grants and refreshes.
func (self *SidecarConnectedApps) Forget(origin string) (string, error) {
	return self.forget(nil, "", origin)
}

// Forgets the site confirmed on the member's StateForMember snapshot.
func (self *SidecarConnectedApps) ForgetForMember(expectedMemberId string, confirmationScope string, origin string) (string, error) {
	return self.forget(&expectedMemberId, confirmationScope, origin)
}

// A forgotten site is identified by its origin in the captured account.
func (self *SidecarConnectedApps) forget(expectedMemberId *string, confirmationScope string, origin string) (string, error) {
	if origin == "" {
		return sidecarConnectedAppsJson(&SidecarResult{Code: "request", Message: "Name a site to forget."})
	}
	return self.revoke(expectedMemberId, confirmationScope, &apiChargeGrantRevokeArgs{Origin: origin})
}

// Sends the person's action with the scope taken for that invocation.
func (self *SidecarConnectedApps) revoke(expectedMemberId *string, confirmationScope string, args *apiChargeGrantRevokeArgs) (string, error) {
	call, live := self.capture()
	if !live {
		return sidecarConnectedAppsJson(self.staleCall(call.scope))
	}
	if refusal := call.credentialRefusal(expectedMemberId); refusal != nil {
		return sidecarConnectedAppsJson(refusal)
	}
	if expectedMemberId != nil {
		if confirmationScope == "" {
			return sidecarConnectedAppsJson(&SidecarResult{Code: "request", Message: "Confirm the action on the displayed site."})
		}
		state, scope := self.memberState(call.scope)
		shown := func(site sidecarConnectedAppsSite) bool {
			if args.GrantId == nil {
				return site.Origin == args.Origin
			}
			return site.Charge != nil && !site.Charge.Revoked && site.Charge.GrantId.Cmp(args.GrantId) == 0
		}
		if scope != confirmationScope || !state.SignedIn || len(state.Unavailable) > 0 || !slices.ContainsFunc(state.Sites, shown) {
			return sidecarConnectedAppsJson(&SidecarResult{Code: "session_changed", Message: "The displayed sites changed. Review the site again."})
		}
		call.confirmationScope = scope
	}
	var reply apiChargeGrantRevokeResult
	if refusal := self.request(call, apiChargeGrantRevokePath, args, &reply); refusal != nil {
		return sidecarConnectedAppsJson(refusal)
	}
	if !reply.valid() {
		return sidecarConnectedAppsJson(sidecarConnectedAppsInvalidAnswer())
	}
	if reply.Error != nil && reply.Error.Code == "unknown_grant" {
		return sidecarConnectedAppsJson(&SidecarResult{Code: "unknown_grant", Message: "No such charge grant."})
	}
	if reply.Error != nil {
		return sidecarConnectedAppsJson(sidecarConnectedAppsInvalidAnswer())
	}
	self.stateLock.Lock()
	if !self.currentCallWithLock(call) {
		self.stateLock.Unlock()
		return sidecarConnectedAppsJson(self.staleCall(call.scope))
	}
	self.readRevision++
	self.applyChargeChangeWithLock(call.scope, args)
	self.stateLock.Unlock()
	self.Refresh()
	return sidecarConnectedAppsJson(&SidecarResult{Ok: true})
}

// Updates just the affected site while the replacement list is read. A revoke receipt establishes that the
// targeted grant stopped. It does not say whether a later sign-in supplied another renewal consent.
func (self *SidecarConnectedApps) applyChargeChangeWithLock(scope sidecarConnectedAppsScope, args *apiChargeGrantRevokeArgs) {
	if self.stateScope != scope {
		return
	}
	var state sidecarConnectedAppsState
	if json.Unmarshal([]byte(self.stateJson), &state) != nil {
		return
	}
	if args.GrantId == nil {
		state.Sites = slices.DeleteFunc(state.Sites, func(site sidecarConnectedAppsSite) bool {
			return site.Origin == args.Origin
		})
	} else {
		for i := range state.Sites {
			site := &state.Sites[i]
			if site.Charge != nil && site.Charge.GrantId.Cmp(args.GrantId) == 0 {
				site.Charge.Revoked = true
				site.ChargeRefreshing = true
				break
			}
		}
	}
	if encoded, err := json.Marshal(state); err == nil {
		self.setStateWithLock(scope, string(encoded))
	}
}

// The server reply did not describe the state or action the wire promises.
func sidecarConnectedAppsInvalidAnswer() *SidecarResult {
	return &SidecarResult{Code: "unavailable", Message: "The connected apps answer was invalid."}
}

// The JSON action result expected by the screen.
func sidecarConnectedAppsJson(result *SidecarResult) (string, error) {
	encoded, err := json.Marshal(result)
	return string(encoded), err
}
