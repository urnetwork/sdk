//go:build !ios_extension && !js

// Connected apps (DESIGN-UI A5, DESIGN §7.8): reads the person's remembered TLS sign-ins and charge grants,
// and stops a grant or forgets a site on the person's request. A state and its listener callbacks carry no
// credential. An action uses the API and account selected when it began. Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// Hears a changed Connected apps state on a Go thread.
type SidecarConnectedAppsListener interface {
	OnConnectedAppsChanged()
}

// The action and read bounds, and the cadence while the screen holds a listener.
type sidecarConnectedAppsSettings struct {
	CallTimeout     time.Duration
	RefreshInterval time.Duration
}

func defaultSidecarConnectedAppsSettings() sidecarConnectedAppsSettings {
	return sidecarConnectedAppsSettings{CallTimeout: 30 * time.Second, RefreshInterval: time.Minute}
}

// The view controller of a Sidecar's Connected apps screen.
type SidecarConnectedApps struct {
	ctx      context.Context
	cancel   context.CancelFunc
	network  func() (string, uint64)
	settings sidecarConnectedAppsSettings
	wake     chan struct{}

	stateLock   sync.Mutex
	api         *Api
	apiRevision uint64
	stateScope  sidecarConnectedAppsScope
	stateJson   string
	listeners   map[*sidecarConnectedAppsListen]struct{}
}

type sidecarConnectedAppsListen struct {
	listener SidecarConnectedAppsListener
}

// Identifies the selected account and Sidecar network without retaining the credential in the view.
type sidecarConnectedAppsScope struct {
	api                  *Api
	apiRevision          uint64
	credentialGeneration uint64
	networkId            string
	networkRevision      uint64
}

type sidecarConnectedAppsCall struct {
	scope   sidecarConnectedAppsScope
	session *apiTeamMemberSession
}

type sidecarConnectedAppsState struct {
	SignedIn    bool                              `json:"signed_in"`
	Sites       []sidecarConnectedAppsSite        `json:"sites"`
	Unavailable []sidecarConnectedAppsUnavailable `json:"unavailable,omitempty"`
}

type sidecarConnectedAppsUnavailable struct {
	Part    string `json:"part"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type sidecarConnectedAppsSite struct {
	Origin        string                      `json:"origin"`
	Host          string                      `json:"host"`
	Port          int                         `json:"port"`
	FirstSignInMs *int64                      `json:"first_sign_in_ms,omitempty"`
	LastSignInMs  *int64                      `json:"last_sign_in_ms,omitempty"`
	ClientId      *Id                         `json:"client_id,omitempty"`
	Charge        *sidecarConnectedAppsCharge `json:"charge,omitempty"`
}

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

// Starts the view's worker. network reads the selected network and revision without making an RPC.
func newSidecarConnectedApps(ctx context.Context, network func() (string, uint64), settings sidecarConnectedAppsSettings) *SidecarConnectedApps {
	ctx, cancel := context.WithCancel(ctx)
	apps := &SidecarConnectedApps{
		ctx: ctx, cancel: cancel, network: network, settings: settings, wake: make(chan struct{}, 1),
		stateJson: sidecarConnectedAppsEmptyState, listeners: map[*sidecarConnectedAppsListen]struct{}{},
	}
	go connect.HandleError(apps.run)
	return apps
}

// Ends the view, its API requests and its listeners.
func (self *SidecarConnectedApps) close() {
	self.cancel()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.api = nil
	self.stateScope = sidecarConnectedAppsScope{}
	self.stateJson = sidecarConnectedAppsEmptyState
	clear(self.listeners)
}

// Uses the person's network sign-in from api and refreshes the state. Nil clears the sign-in.
func (self *SidecarConnectedApps) SetApi(api *Api) {
	self.stateLock.Lock()
	if self.ctx.Err() == nil && self.api != api {
		self.api = api
		self.apiRevision++
	}
	self.stateLock.Unlock()
	self.Refresh()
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

// Reads the sites again on the view's worker.
func (self *SidecarConnectedApps) Refresh() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// Listens for changes and requests a fresh reading.
func (self *SidecarConnectedApps) AddListener(listener SidecarConnectedAppsListener) Sub {
	listen := &sidecarConnectedAppsListen{listener: listener}
	self.stateLock.Lock()
	if listener != nil && self.ctx.Err() == nil {
		self.listeners[listen] = struct{}{}
	}
	self.stateLock.Unlock()
	self.Refresh()
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.listeners, listen)
	})
}

// Reads once per wake, or on the cadence while the screen is listening.
func (self *SidecarConnectedApps) run() {
	for self.ctx.Err() == nil {
		self.stateLock.Lock()
		listening := 0 < len(self.listeners)
		self.stateLock.Unlock()
		var tick <-chan time.Time
		if listening && 0 < self.settings.RefreshInterval {
			tick = time.After(self.settings.RefreshInterval)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-tick:
		}
		self.refresh()
	}
}

// Captures both the API choice and its installed network sign-in and transports.
func (self *SidecarConnectedApps) capture() sidecarConnectedAppsCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	networkId, networkRevision := self.network()
	call := sidecarConnectedAppsCall{scope: sidecarConnectedAppsScope{
		api: self.api, apiRevision: self.apiRevision, networkId: networkId, networkRevision: networkRevision,
	}}
	if self.api != nil {
		call.session = self.api.captureTeamMemberSession()
		call.scope.credentialGeneration = call.session.target.generation
	}
	return call
}

// Checks the current scope with stateLock held.
func (self *SidecarConnectedApps) currentWithLock(scope sidecarConnectedAppsScope) bool {
	if self.ctx.Err() != nil || self.api != scope.api || self.apiRevision != scope.apiRevision {
		return false
	}
	networkId, networkRevision := self.network()
	return networkId == scope.networkId && networkRevision == scope.networkRevision &&
		(self.api == nil || self.api.captureNetworkTarget().generation == scope.credentialGeneration)
}

// Refuses a claim of another network or anything other than a person. The server verifies the captured credential.
func (self *sidecarConnectedAppsCall) credentialRefusal() *SidecarResult {
	required := &SidecarResult{Code: "credential", Message: "Sign in to see your connected apps."}
	if self.session == nil {
		return required
	}
	claims, valid := unverifiedCredentialClaims(self.session.target.byJwt)
	userText, _ := claims["user_id"].(string)
	networkText, _ := claims["network_id"].(string)
	userId, userErr := ParseId(userText)
	networkId, networkErr := ParseId(networkText)
	if !valid || claims["client_id"] != nil || claims["api_key_id"] != nil || userErr != nil || networkErr != nil ||
		userId.id == [16]byte{} || networkId.id == [16]byte{} {
		return required
	}
	if self.scope.networkId != "" && self.scope.networkId != networkId.String() {
		return &SidecarResult{Code: "wrong_network", Message: "The sign-in is for another network."}
	}
	return nil
}

// A request uses the captured transport and checks its scope again before returning data to the caller.
func (self *SidecarConnectedApps) request(ctx context.Context, call sidecarConnectedAppsCall, path string, args *apiChargeGrantRevokeArgs, result any) *SidecarResult {
	self.stateLock.Lock()
	current := self.currentWithLock(call.scope)
	self.stateLock.Unlock()
	if !current {
		return self.staleCall()
	}
	err := apiChargeGrantRequest(ctx, call.session, path, args, result)
	if err == nil {
		err = ctx.Err()
	}
	self.stateLock.Lock()
	current = self.currentWithLock(call.scope)
	self.stateLock.Unlock()
	if !current {
		return self.staleCall()
	}
	if err == nil {
		return nil
	}
	if ConfirmedClientRefreshRejection(err) && call.session.api.rejectNetworkCredential(call.session.target, confirmedRejectionCause(err)) {
		self.Refresh()
		return &SidecarResult{Code: "signed_out", Message: "Sign in again to see your connected apps."}
	}
	var status *connect.HttpStatusError
	if errors.As(err, &status) && status != nil && status.StatusCode == http.StatusBadRequest {
		return &SidecarResult{Code: "request", Message: "The connected apps request was refused."}
	}
	return &SidecarResult{Code: "unavailable", Message: "Connected apps could not be reached."}
}

func (self *SidecarConnectedApps) staleCall() *SidecarResult {
	if self.ctx.Err() != nil {
		return &SidecarResult{Code: "closed", Message: "The Sidecar closed."}
	}
	return &SidecarResult{Code: "session_changed", Message: "The sign-in or network changed during the request."}
}

// Reads the sites and keeps a new state if the scope still holds.
func (self *SidecarConnectedApps) refresh() {
	call := self.capture()
	state := sidecarConnectedAppsState{Sites: []sidecarConnectedAppsSite{}}
	refusal := call.credentialRefusal()
	if refusal == nil {
		state.SignedIn = true
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.CallTimeout)
		var reply apiChargeGrantsResult
		refusal = self.request(ctx, call, apiChargeGrantsPath, nil, &reply)
		cancel()
		if refusal == nil {
			for _, site := range reply.Sites {
				state.Sites = append(state.Sites, sidecarConnectedAppsSiteOf(site))
			}
			encoded, err := json.Marshal(state)
			if err == nil && reply.Sites != nil && !strings.Contains(string(encoded), call.session.target.byJwt) {
				self.publish(call.scope, string(encoded))
				return
			}
			state.Sites = []sidecarConnectedAppsSite{}
			refusal = &SidecarResult{Code: "unavailable", Message: "The connected apps answer was invalid."}
		}
	}
	state.Unavailable = []sidecarConnectedAppsUnavailable{{Part: "sites", Code: refusal.Code, Message: refusal.Message}}
	encoded, err := json.Marshal(state)
	if err == nil {
		self.publish(call.scope, string(encoded))
	}
}

// Replaces the cached state and calls the listeners outside its lock.
func (self *SidecarConnectedApps) publish(scope sidecarConnectedAppsScope, encoded string) {
	self.stateLock.Lock()
	if !self.currentWithLock(scope) || (self.stateScope == scope && self.stateJson == encoded) {
		self.stateLock.Unlock()
		return
	}
	self.stateScope, self.stateJson = scope, encoded
	listeners := make([]*sidecarConnectedAppsListen, 0, len(self.listeners))
	for listen := range self.listeners {
		listeners = append(listeners, listen)
	}
	self.stateLock.Unlock()
	for _, listen := range listeners {
		self.stateLock.Lock()
		_, present := self.listeners[listen]
		current := self.currentWithLock(scope)
		self.stateLock.Unlock()
		if present && current {
			connect.HandleError(listen.listener.OnConnectedAppsChanged)
		}
	}
}

// The view uses milliseconds and keeps missing sign-ins and grants absent.
func sidecarConnectedAppsSiteOf(site apiChargeGrantSite) sidecarConnectedAppsSite {
	millis := func(value *time.Time) *int64 {
		if value == nil {
			return nil
		}
		ms := value.UnixMilli()
		return &ms
	}
	bound := sidecarConnectedAppsSite{
		Origin: site.Origin, Host: site.Host, Port: site.Port, ClientId: site.ClientId,
		FirstSignInMs: millis(site.FirstSignInTime), LastSignInMs: millis(site.LastSignInTime),
	}
	if charge := site.Charge; charge != nil {
		bound.Charge = &sidecarConnectedAppsCharge{
			GrantId: charge.GrantId, VisitorPays: charge.VisitorPays, IssueMs: charge.IssueTime.UnixMilli(),
			RenewMs: charge.RenewTime.UnixMilli(), ExpireMs: charge.ExpireTime.UnixMilli(),
			Revoked: charge.Revoked, MonthStart: charge.MonthStart, MonthByteCount: charge.MonthByteCount,
		}
	}
	return bound
}

// Stops this charge grant and refreshes the site's state.
func (self *SidecarConnectedApps) Revoke(grantId string) (string, error) {
	id, err := ParseId(grantId)
	if err != nil || id.id == [16]byte{} {
		return sidecarConnectedAppsJson(&SidecarResult{Code: "request", Message: "Name a charge grant to revoke."})
	}
	return self.revoke(&apiChargeGrantRevokeArgs{GrantId: id})
}

// Forgets this site's sign-in, revokes its charge grants and refreshes.
func (self *SidecarConnectedApps) Forget(origin string) (string, error) {
	if origin == "" {
		return sidecarConnectedAppsJson(&SidecarResult{Code: "request", Message: "Name a site to forget."})
	}
	return self.revoke(&apiChargeGrantRevokeArgs{Origin: origin})
}

// Sends the person's action with the scope taken for that invocation.
func (self *SidecarConnectedApps) revoke(args *apiChargeGrantRevokeArgs) (string, error) {
	call := self.capture()
	if self.ctx.Err() != nil {
		return sidecarConnectedAppsJson(self.staleCall())
	}
	if refusal := call.credentialRefusal(); refusal != nil {
		return sidecarConnectedAppsJson(refusal)
	}
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.CallTimeout)
	defer cancel()
	var reply apiChargeGrantRevokeResult
	if refusal := self.request(ctx, call, apiChargeGrantRevokePath, args, &reply); refusal != nil {
		return sidecarConnectedAppsJson(refusal)
	}
	if reply.Error != nil && reply.Error.Code == "unknown_grant" {
		return sidecarConnectedAppsJson(&SidecarResult{Code: "unknown_grant", Message: "No such charge grant."})
	}
	if reply.Error != nil || reply.GrantIds == nil {
		return sidecarConnectedAppsJson(&SidecarResult{Code: "unavailable", Message: "The connected apps answer was invalid."})
	}
	self.Refresh()
	return sidecarConnectedAppsJson(&SidecarResult{Ok: true})
}

func sidecarConnectedAppsJson(result *SidecarResult) (string, error) {
	encoded, err := json.Marshal(result)
	return string(encoded), err
}
