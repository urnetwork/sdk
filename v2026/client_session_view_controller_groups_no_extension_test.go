//go:build !ios_extension

// The tests of client_session_view_controller_groups_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of client_session_view_controller_groups_test.go
// builds there.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect/v2026"
)

func newClientSessionGroupsTestController(t *testing.T, endpoint *clientSessionPagedTestEndpoint) *ClientSessionViewController {
	t.Helper()
	api := newApi(t.Context(), nil, "https://api.example")
	api.SetByJwt(taggedSessionTestJwt(t, endpoint.currentSessionId.String(), ""))
	api.setHttpGetRaw(endpoint.get)
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		return nil, errors.New("unexpected synthetic session POST")
	})
	vc := NewClientSessionViewControllerWithApi(t.Context(), api)
	t.Cleanup(func() {
		vc.Close()
		api.Close()
	})
	return vc
}

// Every client session moved out of the device sign-ins into a collapsed
// group of its kind. The screen listed every session in one list before, so
// a Pro network's thousands of proxy sessions buried its devices.
func TestClientSessionGroupsClientSessionsBelowTheDeviceSignIns(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	endpoint := &clientSessionPagedTestEndpoint{currentSessionId: currentSessionId, pageSize: 100}
	endpoint.sessions = clientSessionGroupsTestSessions(currentSessionId)
	vc := newClientSessionGroupsTestController(t, endpoint)
	vc.refresh()
	snapshot := vc.GetSnapshot()
	if !snapshot.Loaded || snapshot.Error != nil {
		t.Fatalf("not loaded: %+v", snapshot)
	}
	signIns := strings.Join(clientSessionTestKinds(snapshot.Sessions), " ")
	if signIns != "password/ google/ auth_code/ legacy/ code/ signin/ legacy/ auth_code/" {
		t.Fatalf("device sign-ins: %s", signIns)
	}
	if snapshot.SessionCount != 8 || snapshot.SessionsHasMore {
		t.Fatalf("sign-in count %d, more %v", snapshot.SessionCount, snapshot.SessionsHasMore)
	}
	groups := []string{}
	for _, group := range snapshot.Groups.values {
		if group.Expanded || group.HasMore || group.Sessions.Len() != 0 {
			t.Fatalf("group not collapsed: %+v", group)
		}
		groups = append(groups, fmt.Sprintf("%s:%d", group.Kind, group.Count))
	}
	if strings.Join(groups, " ") != "hosted_proxies:4 api_clients:2 paired_devices:1 other_clients:3" {
		t.Fatalf("groups: %v", groups)
	}
	// everything but the current session and the 4 hosted proxies
	if snapshot.OtherSessionCount != 18-1-4 || snapshot.Truncated {
		t.Fatalf("other sessions %d, truncated %v", snapshot.OtherSessionCount, snapshot.Truncated)
	}
}

// The current session stays among the device sign-ins whatever its kind.
func TestClientSessionCurrentSessionIsAlwaysASignIn(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	endpoint := &clientSessionPagedTestEndpoint{currentSessionId: currentSessionId, pageSize: 100}
	endpoint.sessions = []*NetworkSessionInfo{
		{SessionId: currentSessionId, Current: true, Kind: "client", ClientKind: "api_key"},
		{SessionId: newId(connect.NewId()), Kind: "client", ClientKind: "api_key"},
	}
	vc := newClientSessionGroupsTestController(t, endpoint)
	vc.refresh()
	snapshot := vc.GetSnapshot()
	if snapshot.Sessions.Len() != 1 || !snapshot.Sessions.Get(0).Current {
		t.Fatalf("current session not a sign-in: %v", clientSessionTestKinds(snapshot.Sessions))
	}
	if snapshot.Groups.Len() != 1 || snapshot.Groups.Get(0).Kind != ClientSessionGroupApiClients || snapshot.Groups.Get(0).Count != 1 {
		t.Fatalf("groups: %+v", snapshot.Groups.values)
	}
}

// A group opens to a page of rows and shows another page at a time; the
// device sign-ins show a page at a time too. Opening, closing and showing
// more read nothing.
func TestClientSessionGroupOpensAndShowsAPageAtATime(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	endpoint := &clientSessionPagedTestEndpoint{currentSessionId: currentSessionId, pageSize: 1000}
	endpoint.sessions = []*NetworkSessionInfo{{SessionId: currentSessionId, Current: true, Kind: "password"}}
	for i := 0; i < 5; i++ {
		endpoint.sessions = append(endpoint.sessions, &NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "legacy_proxy"})
		endpoint.sessions = append(endpoint.sessions, &NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "verify"})
	}
	vc := newClientSessionGroupsTestController(t, endpoint)
	vc.settings.pageSize = 2
	vc.refresh()
	requests := len(endpoint.requestedCursors())

	snapshot := vc.GetSnapshot()
	if snapshot.Sessions.Len() != 2 || !snapshot.Sessions.Get(0).Current || snapshot.SessionCount != 6 || !snapshot.SessionsHasMore {
		t.Fatalf("first page of sign-ins: %d of %d, more %v", snapshot.Sessions.Len(), snapshot.SessionCount, snapshot.SessionsHasMore)
	}
	vc.ShowMoreSessions(ClientSessionGroupSignIns)
	vc.ShowMoreSessions(ClientSessionGroupSignIns)
	if snapshot = vc.GetSnapshot(); snapshot.Sessions.Len() != 6 || snapshot.SessionsHasMore {
		t.Fatalf("every sign-in: %d, more %v", snapshot.Sessions.Len(), snapshot.SessionsHasMore)
	}

	// a closed group does not grow
	vc.ShowMoreSessions(ClientSessionGroupHostedProxies)
	if group := vc.GetSnapshot().Groups.Get(0); group.Expanded || group.Sessions.Len() != 0 {
		t.Fatalf("closed group grew: %+v", group)
	}
	vc.SetGroupExpanded(ClientSessionGroupHostedProxies, true)
	group := vc.GetSnapshot().Groups.Get(0)
	if group.Kind != ClientSessionGroupHostedProxies || !group.Expanded || group.Count != 5 || group.Sessions.Len() != 2 || !group.HasMore {
		t.Fatalf("opened group: %+v", group)
	}
	vc.ShowMoreSessions(ClientSessionGroupHostedProxies)
	vc.ShowMoreSessions(ClientSessionGroupHostedProxies)
	if group = vc.GetSnapshot().Groups.Get(0); group.Sessions.Len() != 5 || group.HasMore {
		t.Fatalf("every proxy: %+v", group)
	}
	// the open group and its rows outlive a reload
	vc.refresh()
	if group = vc.GetSnapshot().Groups.Get(0); !group.Expanded || group.Sessions.Len() != 5 {
		t.Fatalf("reload closed the group: %+v", group)
	}
	vc.SetGroupExpanded(ClientSessionGroupHostedProxies, false)
	if group = vc.GetSnapshot().Groups.Get(0); group.Expanded || group.Sessions.Len() != 0 || group.HasMore {
		t.Fatalf("closed group: %+v", group)
	}
	// unknown kinds change nothing
	vc.SetGroupExpanded("unknown", true)
	vc.SetGroupExpanded(ClientSessionGroupSignIns, false)
	vc.ShowMoreSessions("unknown")
	if snapshot = vc.GetSnapshot(); snapshot.Sessions.Len() != 6 || snapshot.Groups.Get(0).Expanded {
		t.Fatalf("an unknown kind changed the layout: %+v", snapshot)
	}
	if len(endpoint.requestedCursors()) != requests+1 {
		t.Fatalf("presentation read the list: %v", endpoint.requestedCursors())
	}
}

// A reload reads every page of the list, each by the cursor its previous page
// named, once per row. Before, the screen read the first page only.
func TestClientSessionReloadReadsEveryPage(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	endpoint := &clientSessionPagedTestEndpoint{currentSessionId: currentSessionId, pageSize: 3}
	endpoint.sessions = []*NetworkSessionInfo{{SessionId: currentSessionId, Current: true, Kind: "password"}}
	for i := 0; i < 7; i++ {
		endpoint.sessions = append(endpoint.sessions, &NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "client", ClientKind: "hosted_proxy"})
	}
	// a later page repeats a row an earlier page had: it is read once
	endpoint.sessions = append(endpoint.sessions, endpoint.sessions[2])
	vc := newClientSessionGroupsTestController(t, endpoint)
	vc.refresh()
	if cursors := strings.Join(endpoint.requestedCursors(), "|"); cursors != "|offset 3|offset 6" {
		t.Fatalf("pages: %s", cursors)
	}
	snapshot := vc.GetSnapshot()
	if snapshot.Groups.Len() != 1 || snapshot.Groups.Get(0).Count != 7 || snapshot.SessionCount != 1 || snapshot.Truncated {
		t.Fatalf("whole list: %+v", snapshot.Groups.values)
	}
	// the revision is the first page's, so a hint newer than it reloads
	if snapshot.EventId != 1 {
		t.Fatalf("revision %d", snapshot.EventId)
	}
}

// A reload stops at its page and session bounds, and at a server that names
// the same page again; the counts are then lower bounds.
func TestClientSessionReloadStopsAtItsBounds(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	sessions := []*NetworkSessionInfo{{SessionId: currentSessionId, Current: true, Kind: "password"}}
	for i := 0; i < 20; i++ {
		sessions = append(sessions, &NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "api_key_client"})
	}
	for _, c := range []struct {
		maxPages, maxSessions int
		repeatCursor          string
		pages                 int
	}{
		{maxPages: 3, maxSessions: 1000, pages: 3},
		{maxPages: 100, maxSessions: 4, pages: 2},
		{maxPages: 100, maxSessions: 1000, repeatCursor: "again", pages: 2},
	} {
		endpoint := &clientSessionPagedTestEndpoint{currentSessionId: currentSessionId, pageSize: 2, sessions: sessions, repeatCursor: c.repeatCursor}
		vc := newClientSessionGroupsTestController(t, endpoint)
		vc.settings.maxPages = c.maxPages
		vc.settings.maxSessions = c.maxSessions
		vc.refresh()
		snapshot := vc.GetSnapshot()
		if len(endpoint.requestedCursors()) != c.pages || !snapshot.Truncated || !snapshot.Loaded {
			t.Fatalf("%+v: pages %v, truncated %v", c, endpoint.requestedCursors(), snapshot.Truncated)
		}
	}
}

// A later page's failure fails the reload but keeps the last list, and only
// the first page's 404 means a server without the list.
func TestClientSessionLaterPageFailureKeepsTheList(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	endpoint := &clientSessionPagedTestEndpoint{currentSessionId: currentSessionId, pageSize: 2}
	endpoint.sessions = []*NetworkSessionInfo{{SessionId: currentSessionId, Current: true, Kind: "password"}}
	for i := 0; i < 3; i++ {
		endpoint.sessions = append(endpoint.sessions, &NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "legacy_proxy"})
	}
	vc := newClientSessionGroupsTestController(t, endpoint)
	vc.refresh()
	if snapshot := vc.GetSnapshot(); snapshot.Groups.Len() != 1 || snapshot.Groups.Get(0).Count != 3 {
		t.Fatalf("first reload: %+v", snapshot)
	}
	endpoint.stateLock.Lock()
	endpoint.failPage = len(endpoint.cursors) + 1
	endpoint.failError = &connect.HttpStatusError{StatusCode: http.StatusNotFound}
	endpoint.stateLock.Unlock()
	vc.refresh()
	snapshot := vc.GetSnapshot()
	if !snapshot.Supported || snapshot.Error == nil || snapshot.Error.Unsupported || !snapshot.Error.Retryable && snapshot.Error.SignInRequired {
		t.Fatalf("a later page's 404 hid the screen: %+v", snapshot.Error)
	}
	if snapshot.Groups.Len() != 1 || snapshot.Groups.Get(0).Count != 3 || snapshot.SessionCount != 1 {
		t.Fatalf("the failed reload lost the list: %+v", snapshot)
	}
	endpoint.stateLock.Lock()
	endpoint.failPage = len(endpoint.cursors)
	endpoint.stateLock.Unlock()
	vc.refresh()
	if snapshot = vc.GetSnapshot(); snapshot.Supported || !snapshot.Error.Unsupported {
		t.Fatalf("the first page's 404 is a server without the list: %+v", snapshot.Error)
	}
}

// A sign-out of other sessions keeps the hosted proxies (server owner
// decision 4), so they stay listed until the reload says otherwise. They
// left the list with every other session before.
func TestClientSessionSignOutOfOthersKeepsTheHostedProxies(t *testing.T) {
	fixture := newClientSessionOperationTestFixture(t)
	vc := fixture.controller
	endpoint := newClientSessionIdempotentTestEndpoint(fixture.currentSessionId, "revoked", "enforced")
	endpoint.sessions = append(endpoint.sessions,
		&NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "legacy_proxy"},
		&NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "client", ClientKind: "hosted_proxy"},
		&NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "api_key_client"},
	)
	fixture.api.setHttpGetRaw(endpoint.get)
	// the reload after the action fails, so the snapshot is the controller's own
	posts := 0
	fixture.api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		posts++
		fixture.api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			return nil, &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable}
		})
		return endpoint.post(ctx, requestUrl, body, byJwt)
	})
	vc.refresh()
	snapshot := vc.GetSnapshot()
	if snapshot.OtherSessionCount != 2 || snapshot.Groups.Len() != 2 {
		t.Fatalf("before: other sessions %d, groups %+v", snapshot.OtherSessionCount, snapshot.Groups.values)
	}
	vc.RevokeOtherSessions()
	awaitClientSessionOperationTestSignal(t, fixture.completed)
	snapshot = vc.GetSnapshot()
	if posts != 1 || snapshot.BulkAction == nil || snapshot.BulkAction.Pending || snapshot.BulkAction.Error != nil {
		t.Fatalf("action: %+v", snapshot.BulkAction)
	}
	if snapshot.SessionCount != 1 || snapshot.OtherSessionCount != 0 {
		t.Fatalf("sign-ins after: %d, other sessions %d", snapshot.SessionCount, snapshot.OtherSessionCount)
	}
	if snapshot.Groups.Len() != 1 || snapshot.Groups.Get(0).Kind != ClientSessionGroupHostedProxies || snapshot.Groups.Get(0).Count != 2 {
		t.Fatalf("hosted proxies left the list: %+v", snapshot.Groups.values)
	}
}

// A hint reloads at once after the hint spacing and waits out the rest of it
// before; the spacing is the settings'. A hint while the screen is hidden
// reads nothing: a controller kept open in the background (android, since
// W15) read the whole list again at every change.
func TestClientSessionHintWaitsOutTheHintSpacing(t *testing.T) {
	api := newApi(t.Context(), nil, "https://api.example")
	defer api.Close()
	vc := NewClientSessionViewControllerWithApi(t.Context(), api)
	defer vc.Close()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	if delay := vc.hintRefreshDelay(now); delay != 0 {
		t.Fatalf("before any reload: %v", delay)
	}
	vc.settings.hintRefreshInterval = 10 * time.Second
	vc.lastRefreshTime = now
	if delay := vc.hintRefreshDelay(now.Add(3 * time.Second)); delay != 7*time.Second {
		t.Fatalf("within the spacing: %v", delay)
	}
	if delay := vc.hintRefreshDelay(now.Add(11 * time.Second)); delay != 0 {
		t.Fatalf("after the spacing: %v", delay)
	}
	vc.settings.hintRefreshInterval = 0
	if delay := vc.hintRefreshDelay(now.Add(time.Second)); delay != 0 {
		t.Fatalf("without spacing: %v", delay)
	}
	// a hint no newer than the list starts nothing
	vc.state.Generation = "g"
	vc.state.EventId = 5
	vc.NetworkSessionsChanged(&NetworkSessionsRevision{Generation: "g", EventId: 5})
	select {
	case <-vc.hints:
		t.Fatal("a current hint queued a reload")
	default:
	}
	// hidden: a newer hint is dropped, since showing the screen reloads
	vc.NetworkSessionsChanged(&NetworkSessionsRevision{Generation: "g", EventId: 6})
	select {
	case <-vc.hints:
		t.Fatal("a hint queued a reload while the screen was hidden")
	default:
	}
	vc.SetVisible(true)
	select {
	case <-vc.requests:
	default:
		t.Fatal("showing the screen did not reload the list")
	}
	vc.NetworkSessionsChanged(&NetworkSessionsRevision{Generation: "g", EventId: 6})
	select {
	case <-vc.hints:
	default:
		t.Fatal("a newer hint queued no reload")
	}
}

// Signing out this app's own session from the Sessions screen signs the app
// out, whatever session its client credential carries. A client credential
// of another session (not yet renewed into the session after sessions turned
// on, or an older lineage) is not revoked with this one, and the sdk reported
// the rejection only as AccountSignInRequired: the app stayed signed in on
// its client after a confirmation that said "This app will be signed out".
func TestClientSessionSelfSignOutSignsTheAppOutWhateverItsClientSession(t *testing.T) {
	for _, clientSession := range []string{"another-session", ""} {
		currentSessionId := newId(connect.NewId())
		endpoint := newClientSessionIdempotentTestEndpoint(currentSessionId, "revoked", "enforced")
		api := newApi(t.Context(), nil, "https://api.example")
		api.SetByJwt(taggedSessionTestJwt(t, currentSessionId.String(), ""))
		client := credentialTestJwt(t, gojwt.MapClaims{"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "client_id": credentialTestClientId, "device_id": credentialTestDeviceId})
		if clientSession != "" {
			client = taggedSessionTestJwt(t, clientSession, credentialTestClientId)
		}
		// a device installs its client token beside the kept network credential
		func() {
			api.authMutationLock.Lock()
			defer api.authMutationLock.Unlock()
			api.mutex.Lock()
			defer api.mutex.Unlock()
			api.byJwt = client
		}()
		api.setHttpGetRaw(endpoint.get)
		api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, _ string) ([]byte, error) {
			if !strings.HasSuffix(requestUrl, "/network/revoke-session") {
				return nil, fmt.Errorf("unexpected synthetic endpoint URL: %s", requestUrl)
			}
			var args RevokeNetworkSessionArgs
			if err := json.Unmarshal(body, &args); err != nil {
				return nil, err
			}
			return json.Marshal(&SessionOperationResult{OperationId: args.OperationId, SessionId: args.SessionId, Status: "revoked", State: "enforced"})
		})
		var logouts, accountSignIns atomic.Int32
		api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts.Add(1) }))
		api.AddAccountSignInRequiredListener(accountSignInRequiredFunc(func() { accountSignIns.Add(1) }))
		vc := NewClientSessionViewControllerWithApi(t.Context(), api)
		completed := make(chan struct{}, 1)
		vc.testingAfterAction = func() { completed <- struct{}{} }
		vc.refresh()
		vc.RevokeSession(currentSessionId)
		awaitClientSessionOperationTestSignal(t, completed)
		if logouts.Load() != 1 || accountSignIns.Load() != 0 {
			t.Fatalf("client session %q: %d logouts, %d account sign-in notices; want the app signed out once", clientSession, logouts.Load(), accountSignIns.Load())
		}
		if api.GetByJwt() != "" || api.HasNetworkCredential() {
			t.Fatalf("client session %q: the app kept a credential after signing its own session out", clientSession)
		}
		vc.Close()
		api.Close()
	}
}

// This app's own sign-out from the Sessions screen, when the rejection of
// another request lands after the server enforced the revoke and before the
// revoke's answer (session1118 Windows report): the sdk took that rejection
// for another device's (AccountSignInRequired, no cause), the app showed its
// notice instead of signing out, and the revoke's answer then found no
// credential to end. The rejection of the session this API asked to revoke is
// now that sign-out, whichever comes first.
func TestClientSessionSelfSignOutRacingARejectionSignsTheAppOut(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	endpoint := newClientSessionIdempotentTestEndpoint(currentSessionId, "revoked", "enforced")
	api := newApi(t.Context(), nil, "https://api.example")
	defer api.Close()
	api.SetByJwt(taggedSessionTestJwt(t, currentSessionId.String(), ""))
	client := taggedSessionTestJwt(t, "another-session", credentialTestClientId)
	func() {
		api.authMutationLock.Lock()
		defer api.authMutationLock.Unlock()
		api.mutex.Lock()
		defer api.mutex.Unlock()
		api.byJwt = client
	}()
	var enforced atomic.Bool
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if enforced.Load() {
			return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized", Body: []byte(`{"error":"Not authorized."}`)}
		}
		return endpoint.get(ctx, requestUrl, byJwt)
	})
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, _ string) ([]byte, error) {
		if !strings.HasSuffix(requestUrl, "/network/revoke-session") {
			return nil, fmt.Errorf("unexpected synthetic endpoint URL: %s", requestUrl)
		}
		var args RevokeNetworkSessionArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		// the server enforced the revoke; another request's rejection lands
		// before this answer does
		enforced.Store(true)
		if _, err := api.networkSessions(ctx); err == nil {
			return nil, errors.New("the revoked credential was accepted")
		}
		return json.Marshal(&SessionOperationResult{OperationId: args.OperationId, SessionId: args.SessionId, Status: "revoked", State: "enforced"})
	})
	var logouts, accountSignIns atomic.Int32
	api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts.Add(1) }))
	api.AddAccountSignInRequiredListener(accountSignInRequiredFunc(func() { accountSignIns.Add(1) }))
	vc := NewClientSessionViewControllerWithApi(t.Context(), api)
	defer vc.Close()
	completed := make(chan struct{}, 1)
	vc.testingAfterAction = func() { completed <- struct{}{} }
	vc.refresh()
	vc.RevokeSession(currentSessionId)
	awaitClientSessionOperationTestSignal(t, completed)
	if logouts.Load() != 1 || accountSignIns.Load() != 0 {
		t.Fatalf("%d logouts, %d account sign-in notices; want the app signed out once", logouts.Load(), accountSignIns.Load())
	}
	if api.GetByJwt() != "" || api.HasNetworkCredential() || api.GetAuthLogoutCause() != "" {
		t.Fatal("the app kept a credential, or a cause, after signing its own session out")
	}
}

// The browser extension signs in with a session of its own and reports device
// type web from an extension build: the Sessions row names it as the
// extension (DeviceKind extension), not as the web; every other use keeps its
// device type, and a server that keeps no distribution keeps web.
func TestClientSessionLastUseNamesTheBrowserExtension(t *testing.T) {
	currentSessionId := newId(connect.NewId())
	endpoint := &clientSessionPagedTestEndpoint{currentSessionId: currentSessionId, pageSize: 100}
	use := func(deviceType, distribution string) *NetworkSessionInfo {
		return &NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: "auth_code", LastUsed: &SessionLastUsed{DeviceType: deviceType, Distribution: distribution, AppVersion: "1.2.3"}}
	}
	endpoint.sessions = []*NetworkSessionInfo{
		{SessionId: currentSessionId, Current: true, Kind: "password", LastUsed: &SessionLastUsed{DeviceType: "android", Distribution: "play"}},
		use("web", "extension_chrome"),
		use("web", "extension_firefox"),
		use("web", "web"),
		use("web", ""),
		use("android", "extension_chrome"),
		{SessionId: newId(connect.NewId()), Kind: "verify"},
	}
	vc := newClientSessionGroupsTestController(t, endpoint)
	vc.refresh()
	kinds := []string{}
	for _, info := range vc.GetSnapshot().Sessions.values {
		if info.LastUsed == nil {
			kinds = append(kinds, "none")
			continue
		}
		kinds = append(kinds, info.LastUsed.DeviceKind)
	}
	if strings.Join(kinds, " ") != "android extension extension web web android none" {
		t.Fatalf("device kinds: %v", kinds)
	}
}
