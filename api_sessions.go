//go:build !sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/urnetwork/connect"
)

type SessionLastUsed struct {
	UnixTime    int64  `json:"unix_time"`
	City        string `json:"city"`
	Region      string `json:"region"`
	Country     string `json:"country"`
	CountryCode string `json:"country_code"`
	DeviceType  string `json:"device_type"`
	AppVersion  string `json:"app_version"`
	// How the build reached the device (ClientDistribution*), as the server
	// keeps it with the use; empty from a server that keeps none.
	Distribution string `json:"distribution"`
	// The kind of device the Sessions row names: DeviceType, or
	// SessionDeviceKindExtension for the browser extension, whose builds
	// report device type web with an extension distribution. The sdk sets it
	// (sessionDeviceKind); apps label rows with it.
	DeviceKind string `json:"device_kind"`
}

const (
	// Keep this untyped so gomobile exports it on every app platform.

	// SessionLastUsed.DeviceKind of the browser extension's sign-in: label
	// the row "Browser extension" (sessions_device_extension).
	SessionDeviceKindExtension = "extension"
)

// The kind of device a session's last use names: the browser extension for
// device type web from an extension build, else the device type.
func sessionDeviceKind(lastUsed *SessionLastUsed) string {
	if lastUsed.DeviceType == "web" {
		switch lastUsed.Distribution {
		case ClientDistributionExtensionChrome, ClientDistributionExtensionFirefox:
			return SessionDeviceKindExtension
		}
	}
	return lastUsed.DeviceType
}

type NetworkSessionInfo struct {
	SessionId *Id  `json:"session_id"`
	Current   bool `json:"current"`
	// How the session began: a sign-in method (password, google, auth_code,
	// ...) or a client's own session (api_key_client, hosted_proxy,
	// legacy_proxy, device_adopt, legacy). terminal is a sign-in that ur was
	// given for one command and some minutes (sessions_kind_terminal). The apps
	// label the sign-in method with it.
	Kind string `json:"kind"`
	// signin, code or client. Empty from a server before the field, when
	// Kind implies it (sessionCategory).
	SessionKind string `json:"session_kind"`
	// For a session a client owns: hosted_proxy, api_key, device or legacy.
	// Empty for a sign-in, and from a server before the field
	// (sessionClientKind).
	ClientKind      string           `json:"client_kind"`
	CreateTime      *Time            `json:"create_time"`
	LastMintTime    *Time            `json:"last_mint_time"`
	TokenExpireTime *Time            `json:"token_expire_time"`
	AcceptUntil     *Time            `json:"accept_until"`
	OriginSessionId *Id              `json:"origin_session_id"`
	LastUsed        *SessionLastUsed `json:"last_used"`
}
type NetworkSessionInfoList struct {
	exportedList[*NetworkSessionInfo]
}

func NewNetworkSessionInfoList() *NetworkSessionInfoList {
	return &NetworkSessionInfoList{exportedList: *newExportedList[*NetworkSessionInfo]()}
}

type NetworkSessionsResult struct {
	Sessions         *NetworkSessionInfoList `json:"sessions"`
	Generation       string                  `json:"generation"`
	EventId          int64                   `json:"event_id"`
	CurrentSessionId *Id                     `json:"current_session_id"`
	LegacyCoverage   string                  `json:"legacy_coverage"`
	// The cursor of the next page (GET /network/sessions?cursor=), or empty
	// on the last page and from a server that answers in one page.
	NextCursor string `json:"next_cursor"`
}
type SessionOperationResult struct {
	OperationId    *Id    `json:"operation_id"`
	Status         string `json:"status"`
	State          string `json:"state"`
	SessionId      *Id    `json:"session_id"`
	KeptSessionId  *Id    `json:"kept_session_id"`
	RevokedCount   int    `json:"revoked_count"`
	CleanupPending bool   `json:"cleanup_pending"`
	Generation     string `json:"generation"`
	EventId        int64  `json:"event_id"`
}
type RevokeNetworkSessionArgs struct {
	SessionId   *Id `json:"session_id"`
	OperationId *Id `json:"operation_id"`
}
type RevokeOtherNetworkSessionsArgs struct {
	OperationId *Id `json:"operation_id"`
	// this device's own session where it is an earlier sign-in's, which the
	// server keeps as well (deviceSessionId). The api fills it in
	DeviceSessionId *Id `json:"device_session_id,omitempty"`
}
type GetNetworkSessionsCallback connect.ApiCallback[*NetworkSessionsResult]
type SessionOperationCallback connect.ApiCallback[*SessionOperationResult]

type NetworkSessionsRevision struct {
	Generation string `json:"generation"`
	EventId    int64  `json:"event_id"`
}
type NetworkSessionsChangeListener interface {
	NetworkSessionsChanged(revision *NetworkSessionsRevision)
}

func (self *Api) AddNetworkSessionsChangeListener(listener NetworkSessionsChangeListener) Sub {
	id := self.networkSessionsListeners.Add(listener)
	return newSub(func() { self.networkSessionsListeners.Remove(id) })
}
func (self *Api) networkSessionsChanged(revision *NetworkSessionsRevision) {
	for _, listener := range self.networkSessionsListeners.Get() {
		value := *revision
		connect.HandleError(func() { listener.NetworkSessionsChanged(&value) })
	}
}
func (self *Api) sessionCredentialGeneration() uint64 {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return self.networkByJwtGeneration
}

func (self *Api) GetNetworkSessions(callback GetNetworkSessionsCallback) {
	runAsyncApiRequest[*NetworkSessionsResult](callback, func(cb connect.ApiCallback[*NetworkSessionsResult]) {
		value, err := self.networkSessions(self.ctx)
		cb.Result(value, err)
	})
}
func (self *Api) networkSessions(ctx context.Context) (*NetworkSessionsResult, error) {
	return self.networkSessionsFor(ctx, self.captureNetworkTarget())
}
func (self *Api) networkSessionsFor(ctx context.Context, target networkRenewalTarget) (*NetworkSessionsResult, error) {
	return self.networkSessionsPageFor(ctx, target, "")
}

// One page of the list: the first for an empty cursor, else the page that the
// previous page's NextCursor names.
func (self *Api) networkSessionsPageFor(ctx context.Context, target networkRenewalTarget, cursor string) (*NetworkSessionsResult, error) {
	var current bool
	target, current = self.currentNetworkTarget(target)
	if !current {
		return nil, fmt.Errorf("%w: GET /network/sessions", ErrNetworkCredentialRequired)
	}
	requestUrl := self.apiUrl + "/network/sessions"
	if cursor != "" {
		requestUrl += "?cursor=" + url.QueryEscape(cursor)
	}
	raw, err := self.getHttpGetRaw()(ctx, requestUrl, target.byJwt)
	if err != nil {
		return nil, err
	}
	var result NetworkSessionsResult
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result.Sessions == nil {
		result.Sessions = NewNetworkSessionInfoList()
	}
	for _, info := range result.Sessions.values {
		if info != nil && info.LastUsed != nil {
			info.LastUsed.DeviceKind = sessionDeviceKind(info.LastUsed)
		}
	}
	if result.Generation == "" || result.EventId < 1 {
		return nil, errApiRequestFailed
	}
	return &result, nil
}
func (self *Api) captureNetworkTarget() networkRenewalTarget {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	return networkRenewalTarget{byJwt: self.networkByJwt, generation: self.networkByJwtGeneration, store: self.networkByJwtStore}
}

// The session of this device's client where it isn't target's: after a restart
// the app asks for a new sign-in for the account's pages, and the device goes on
// by the client of the one before (api_account_sign_in.go), which another process
// may hold as well, so it is not moved to the new one. This computer has both
// then, and they are shown, kept and signed out as one. nil where they are one,
// and for another person's client.
func (self *Api) deviceSessionId(target networkRenewalTarget) *Id {
	self.mutex.Lock()
	byJwt := self.byJwt
	self.mutex.Unlock()
	if !credentialNamesClient(byJwt) || !samePerson(target.byJwt, byJwt) {
		return nil
	}
	device, current := credentialSessionId(byJwt), credentialSessionId(target.byJwt)
	if device == nil || current == nil || *current == *device {
		return nil
	}
	return newId(*device)
}
func (self *Api) networkTargetCurrent(target networkRenewalTarget) bool {
	_, ok := self.currentNetworkTarget(target)
	return ok
}
func (self *Api) currentNetworkTarget(target networkRenewalTarget) (networkRenewalTarget, bool) {
	self.mutex.Lock()
	defer self.mutex.Unlock()
	// a session-only credential leaves its store without a new sign-in (settleStoredSignIn)
	if target.byJwt == "" || target.generation != self.networkByJwtGeneration ||
		(target.store != self.networkByJwtStore && !self.networkByJwtSessionOnly) {
		return target, false
	}
	if target.byJwt == self.networkByJwt {
		return target, true
	}
	// Renewal retains the login generation. Reuse the new token only with
	// positive account/session proof; an unrelated login always changes epoch.
	if sameTaggedSession(target.byJwt, self.networkByJwt) {
		target.byJwt = self.networkByJwt
		return target, true
	}
	return target, false
}

func (self *Api) sessionOperation(ctx context.Context, path string, args any) (*SessionOperationResult, error) {
	return self.sessionOperationFor(ctx, path, args, self.captureNetworkTarget())
}
func (self *Api) sessionOperationFor(ctx context.Context, path string, args any, target networkRenewalTarget) (*SessionOperationResult, error) {
	var current bool
	target, current = self.currentNetworkTarget(target)
	if !current {
		method := "POST"
		if args == nil {
			method = "GET"
		}
		return nil, fmt.Errorf("%w: %s %s", ErrNetworkCredentialRequired, method, path)
	}
	// Revoking the session of the sent credential signs this API out: its
	// later session_revoked answers are this sign-out, not another device's.
	if revoke, ok := args.(*RevokeNetworkSessionArgs); ok && revoke != nil {
		self.noteSelfRevocation(target.byJwt, revoke.SessionId)
	}
	if others, ok := args.(*RevokeOtherNetworkSessionsArgs); ok && others != nil && others.DeviceSessionId == nil {
		withDevice := *others
		withDevice.DeviceSessionId = self.deviceSessionId(target)
		args = &withDevice
	}
	var raw []byte
	var err error
	if args == nil {
		raw, err = self.getHttpGetRaw()(ctx, self.apiUrl+path, target.byJwt)
	} else {
		var body []byte
		body, err = json.Marshal(args)
		if err == nil {
			raw, err = self.getHttpPostRaw()(ctx, self.apiUrl+path, body, target.byJwt)
		}
	}
	if err != nil {
		var status *connect.HttpStatusError
		if errors.As(err, &status) && status.StatusCode == 202 {
			raw = status.Body
		} else {
			return nil, err
		}
	}
	var result SessionOperationResult
	if err = json.Unmarshal(raw, &result); err != nil {
		return nil, err
	}
	if result.OperationId == nil {
		return nil, errApiRequestFailed
	}
	return &result, nil
}
func (self *Api) RevokeNetworkSession(args *RevokeNetworkSessionArgs, callback SessionOperationCallback) {
	target := self.captureNetworkTarget()
	if args != nil {
		copy := *args
		if copy.OperationId == nil {
			copy.OperationId = newId(connect.NewId())
		}
		args = &copy
	}
	runAsyncApiRequest[*SessionOperationResult](callback, func(cb connect.ApiCallback[*SessionOperationResult]) {
		value, err := self.sessionOperationFor(self.ctx, "/network/revoke-session", args, target)
		cb.Result(value, err)
	})
}
func (self *Api) RevokeOtherNetworkSessions(args *RevokeOtherNetworkSessionsArgs, callback SessionOperationCallback) {
	target := self.captureNetworkTarget()
	if args == nil {
		args = &RevokeOtherNetworkSessionsArgs{}
	}
	copy := *args
	if copy.OperationId == nil {
		copy.OperationId = newId(connect.NewId())
	}
	runAsyncApiRequest[*SessionOperationResult](callback, func(cb connect.ApiCallback[*SessionOperationResult]) {
		value, err := self.sessionOperationFor(self.ctx, "/network/revoke-other-sessions", &copy, target)
		cb.Result(value, err)
	})
}
func (self *Api) GetNetworkSessionOperation(operationId *Id, callback SessionOperationCallback) {
	target := self.captureNetworkTarget()
	runAsyncApiRequest[*SessionOperationResult](callback, func(cb connect.ApiCallback[*SessionOperationResult]) {
		if operationId == nil {
			cb.Result(nil, errApiRequestFailed)
			return
		}
		value, err := self.sessionOperationFor(self.ctx, fmt.Sprintf("/network/session-operations/%s", operationId.String()), nil, target)
		cb.Result(value, err)
	})
}
