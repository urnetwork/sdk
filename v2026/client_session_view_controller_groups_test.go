// The Sessions screen's layout of a long list: device sign-ins first, then
// collapsed client groups, a page of rows at a time, read over the list's
// pages. The controllers stay unstarted; each reload is called directly.
package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A synthetic list endpoint that answers in pages of pageSize rows, naming
// each next page by its offset.
type clientSessionPagedTestEndpoint struct {
	stateLock        sync.Mutex
	currentSessionId *Id
	sessions         []*NetworkSessionInfo
	pageSize         int
	cursors          []string
	// answers the page at this index with an error instead
	failPage  int
	failError error
	// answers every page with this cursor
	repeatCursor string
}

func (self *clientSessionPagedTestEndpoint) get(_ context.Context, requestUrl string, _ string) ([]byte, error) {
	parsed, err := url.Parse(requestUrl)
	if err != nil || parsed.Path != "/network/sessions" {
		return nil, fmt.Errorf("unexpected synthetic endpoint URL: %s", requestUrl)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	cursor := parsed.Query().Get("cursor")
	page := len(self.cursors)
	self.cursors = append(self.cursors, cursor)
	if self.failError != nil && page == self.failPage {
		return nil, self.failError
	}
	offset := 0
	if cursor != "" && cursor != self.repeatCursor {
		if _, err := fmt.Sscanf(cursor, "offset %d", &offset); err != nil {
			return nil, &connect.HttpStatusError{StatusCode: http.StatusBadRequest}
		}
	}
	end := min(offset+self.pageSize, len(self.sessions))
	result := &NetworkSessionsResult{
		Sessions:         NewNetworkSessionInfoList(),
		CurrentSessionId: self.currentSessionId,
		LegacyCoverage:   "partial",
		Generation:       "synthetic",
		EventId:          int64(1 + page),
	}
	result.Sessions.addAll(self.sessions[offset:end]...)
	if end < len(self.sessions) {
		// a reserved character, so the cursor must be escaped in the query
		result.NextCursor = fmt.Sprintf("offset %d", end)
	}
	if self.repeatCursor != "" {
		result.NextCursor = self.repeatCursor
	}
	return json.Marshal(result)
}

func (self *clientSessionPagedTestEndpoint) requestedCursors() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.cursors...)
}

// One row of each kind a server lists: an older server's ways a session began
// and a newer server's kinds.
func clientSessionGroupsTestSessions(currentSessionId *Id) []*NetworkSessionInfo {
	session := func(kind, clientKind string) *NetworkSessionInfo {
		return &NetworkSessionInfo{SessionId: newId(connect.NewId()), Kind: kind, ClientKind: clientKind}
	}
	return []*NetworkSessionInfo{
		{SessionId: currentSessionId, Current: true, Kind: "password"},
		session("legacy_proxy", ""),
		session("google", ""),
		session("api_key_client", ""),
		session("client", "hosted_proxy"),
		session("auth_code", ""),
		session("device_adopt", ""),
		session("client", "legacy"),
		session("legacy", ""),
		session("hosted_proxy", "hosted_proxy"),
		session("code", ""),
		session("client", "future_kind"),
		session("signin", ""),
		session("client", "api_key"),
		// a server that names the kind in session_kind and keeps the way
		// the session began in kind
		{SessionId: newId(connect.NewId()), Kind: "hosted_proxy", SessionKind: "client", ClientKind: "hosted_proxy"},
		{SessionId: newId(connect.NewId()), Kind: "legacy", SessionKind: "client", ClientKind: "legacy"},
		{SessionId: newId(connect.NewId()), Kind: "legacy", SessionKind: "signin"},
		{SessionId: newId(connect.NewId()), Kind: "auth_code", SessionKind: "code"},
	}
}

func clientSessionTestKinds(list *NetworkSessionInfoList) []string {
	kinds := []string{}
	for _, info := range list.values {
		kinds = append(kinds, info.Kind+"/"+info.ClientKind)
	}
	return kinds
}

// The account's sign-in revoked from another device while this device's
// client is of another session: the sdk keeps the device, says the account
// needs a sign-in (AccountSignInRequired, not AuthLogout), and gives the app
// the trusted cause for its notice; any other rejection has none, and a new
// login clears it (server session/REVOKE-FINAL.md R9).
func TestAccountSignInRequiredCarriesTheTrustedCause(t *testing.T) {
	for _, c := range []struct {
		body  string
		cause string
	}{
		{body: testingSessionRevokedBody, cause: AuthLogoutCauseSessionRevoked},
		{body: `{"error":"Not authorized."}`, cause: ""},
	} {
		sessionId := newId(connect.NewId())
		api := newApi(t.Context(), nil, "https://api.example")
		network := taggedSessionTestJwt(t, sessionId.String(), "")
		api.SetByJwt(network)
		client := taggedSessionTestJwt(t, "another-session", credentialTestClientId)
		func() {
			api.authMutationLock.Lock()
			defer api.authMutationLock.Unlock()
			api.mutex.Lock()
			defer api.mutex.Unlock()
			api.byJwt = client
		}()
		api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized", Body: []byte(c.body)}
		})
		var logouts atomic.Int32
		causes := make(chan string, 2)
		api.AddAuthLogoutListener(authLogoutListenerFunc(func() { logouts.Add(1) }))
		api.AddAccountSignInRequiredListener(accountSignInRequiredFunc(func() { causes <- api.GetAccountSignInRequiredCause() }))
		if _, err := api.networkSessions(t.Context()); err == nil {
			t.Fatal("the rejected list answered")
		}
		select {
		case cause := <-causes:
			if cause != c.cause {
				t.Fatalf("cause %q, want %q", cause, c.cause)
			}
		default:
			t.Fatal("no AccountSignInRequired for the rejected account sign-in")
		}
		if logouts.Load() != 0 || api.GetByJwt() != client || api.HasNetworkCredential() {
			t.Fatal("the unrelated device client was not kept, or the account credential was")
		}
		api.SetByJwt(taggedSessionTestJwt(t, newId(connect.NewId()).String(), ""))
		if api.GetAccountSignInRequiredCause() != "" {
			t.Fatal("a new login kept the old cause")
		}
		api.Close()
	}
}

// A device whose account sign-in the server rejected while its client stayed
// signed in, started from the same LocalState after a restart, as a new
// process would: a new LocalState over the same files and a new Api.
func restartAccountSignInTestDevice(t *testing.T, dir string, client string) (*Api, *LocalState) {
	t.Helper()
	localState := newLocalState(context.Background(), dir)
	api := newApi(t.Context(), nil, "https://api.example")
	t.Cleanup(api.Close)
	installTestDeviceByJwt(t, api, localState, client, localState.GetInstanceId())
	return api, localState
}

// Signs a device in on dir, with the account's sign-in and a client of
// another session, and has the server reject the account's sign-in as one
// another device signed out: the device stays signed in on its client, and the
// account sign-in notice is raised. Returns the client token.
func raiseAccountSignInNotice(t *testing.T, dir string) string {
	t.Helper()
	network := taggedSessionTestJwt(t, newId(connect.NewId()).String(), "")
	client := taggedSessionTestJwt(t, "another-session", credentialTestClientId)
	localState := newLocalState(context.Background(), dir)
	if err := localState.SetByJwt(network); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetByClientJwt(client); err != nil {
		t.Fatal(err)
	}
	api := newApi(t.Context(), nil, "https://api.example")
	defer api.Close()
	installTestDeviceByJwt(t, api, localState, client, localState.GetInstanceId())
	if !api.HasNetworkCredential() {
		t.Fatal("the device did not take up the account's sign-in")
	}
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Status: "401 Unauthorized", Body: []byte(testingSessionRevokedBody)}
	})
	var notices atomic.Int32
	api.AddAccountSignInRequiredListener(accountSignInRequiredFunc(func() { notices.Add(1) }))
	if _, err := api.networkSessions(t.Context()); err == nil {
		t.Fatal("the revoked sign-in was accepted")
	}
	if notices.Load() != 1 || !api.HasAccountSignInNotice() || api.GetAccountSignInRequiredCause() != AuthLogoutCauseSessionRevoked {
		t.Fatalf("%d notices, pending %t, cause %q", notices.Load(), api.HasAccountSignInNotice(), api.GetAccountSignInRequiredCause())
	}
	if api.GetByJwt() != client {
		t.Fatal("the device did not stay signed in on its client")
	}
	return client
}

// Whether a listener added to api hears the account sign-in notice.
func hearsAccountSignInNotice(api *Api, wait time.Duration) bool {
	heard := make(chan struct{}, 1)
	sub := api.AddAccountSignInRequiredListener(accountSignInRequiredFunc(func() {
		select {
		case heard <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	select {
	case <-heard:
		return true
	case <-time.After(wait):
		return false
	}
}

// The account sign-in notice shows until it is dismissed, or the next sign-in
// or sign-out (coordinator, session1118). It lived in each app's memory, so a
// restart cleared it while the account still needed its sign-in, and the
// Sessions screen then failed to load instead of asking for a sign-in. The
// sdk now keeps the account's sign-in requirement with the LocalState, and the
// notice's dismissal beside it: after a restart the API reports the notice
// again, from the network space's start (before a device) and from the
// device's, to listeners added later too, and the Sessions screen needs a
// sign-in; once dismissed, a restart reports no notice, but the account
// still needs its sign-in.
func TestAccountSignInNoticeOutlivesARestartUntilDismissed(t *testing.T) {
	dir := t.TempDir()
	client := raiseAccountSignInNotice(t, dir)

	// restart, before any device (a desktop app's start): the network space's
	// API reports it from its start
	{
		localState := newLocalState(context.Background(), dir)
		api := newApi(t.Context(), nil, "https://api.example")
		defer api.Close()
		api.adoptStoredAccountSignInRequired(localState)
		if !api.HasAccountSignInNotice() || api.GetAccountSignInRequiredCause() != AuthLogoutCauseSessionRevoked {
			t.Fatalf("at the space's start: pending %t, cause %q", api.HasAccountSignInNotice(), api.GetAccountSignInRequiredCause())
		}
		if rejected, _ := api.sessionSignInRejection(); !rejected {
			t.Fatal("at the space's start the Sessions screen did not need a sign-in")
		}
		if !hearsAccountSignInNotice(api, 5*time.Second) {
			t.Fatal("a listener added at the space's start did not hear the notice")
		}
		snapshot, err := localState.GetAuthStateSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		if !snapshot.GetAccountSignInRequired() || snapshot.GetByJwt() != "" || snapshot.GetByClientJwt() != client {
			t.Fatal("the stored state is not a device signed in on its client that needs the account's sign-in")
		}
	}

	// restart with the device: reported, to a listener added after the start
	// too, with its cause, and the Sessions screen needs a sign-in
	api, _ := restartAccountSignInTestDevice(t, dir, client)
	if !hearsAccountSignInNotice(api, 5*time.Second) {
		t.Fatal("the notice was lost with the restart")
	}
	if api.GetAccountSignInRequiredCause() != AuthLogoutCauseSessionRevoked {
		t.Fatalf("cause after the restart %q", api.GetAccountSignInRequiredCause())
	}
	if rejected, _ := api.sessionSignInRejection(); !rejected {
		t.Fatal("after the restart the Sessions screen did not need a sign-in")
	}
	api.DismissAccountSignInNotice()
	if api.HasAccountSignInNotice() {
		t.Fatal("the dismissed notice is still pending")
	}
	if rejected, _ := api.sessionSignInRejection(); !rejected {
		t.Fatal("the dismissal ended the account's sign-in requirement")
	}

	// restart: the dismissed notice is not reported; the account still needs
	// its sign-in, and the device still starts on its client
	api, localState := restartAccountSignInTestDevice(t, dir, client)
	if api.HasAccountSignInNotice() || hearsAccountSignInNotice(api, 200*time.Millisecond) {
		t.Fatal("a dismissed notice came back after a restart")
	}
	if rejected, cause := api.sessionSignInRejection(); !rejected || cause != AuthLogoutCauseSessionRevoked {
		t.Fatal("after a dismissal and a restart the Sessions screen did not need a sign-in")
	}
	if snapshot, err := localState.GetAuthStateSnapshot(); err != nil || !snapshot.GetAccountSignInRequired() {
		t.Fatal("the dismissal ended the stored requirement")
	}

	// a sign-in and a sign-out end the requirement and its notice
	for _, end := range []func(*LocalState) error{
		func(localState *LocalState) error {
			return localState.SetByJwt(taggedSessionTestJwt(t, newId(connect.NewId()).String(), ""))
		},
		func(localState *LocalState) error { return localState.Logout() },
	} {
		if err := localState.updateAuthState(func(state *persistedLocalAuthState) (bool, error) {
			state.ByJwt = ""
			state.ByClientJwt = client
			state.setAccountSignInRequired(true, AuthLogoutCauseSessionRevoked)
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := end(localState); err != nil {
			t.Fatal(err)
		}
		state, err := newLocalState(context.Background(), dir).loadAuthState()
		if err != nil {
			t.Fatal(err)
		}
		if state.AccountSignInRequired || state.AccountSignInRequiredCause != "" || state.AccountSignInNoticeDismissed {
			t.Fatal("a sign-in or a sign-out left the requirement or its notice")
		}
	}
}

// A dismissal changes no sign-in: a device that starts while the user
// dismisses the notice is not superseded, and takes up the dismissal.
func TestDismissingTheAccountSignInNoticeSupersedesNoDeviceStart(t *testing.T) {
	dir := t.TempDir()
	client := raiseAccountSignInNotice(t, dir)
	localState := newLocalState(context.Background(), dir)
	localState.testingAfterDeviceAuthPrepare = func(*deviceAuthPublicationGate) {
		if err := localState.dismissAccountSignInNotice(); err != nil {
			t.Error(err)
		}
	}
	api := newApi(t.Context(), nil, "https://api.example")
	defer api.Close()
	installTestDeviceByJwt(t, api, localState, client, localState.GetInstanceId())
	if api.GetByJwt() != client {
		t.Fatal("the device did not start on its client")
	}
	if api.HasAccountSignInNotice() {
		t.Fatal("the device took up a notice dismissed while it started")
	}
	if rejected, _ := api.sessionSignInRejection(); !rejected {
		t.Fatal("the device did not take up the account's sign-in requirement")
	}
}
