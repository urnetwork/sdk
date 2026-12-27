//go:build !ios_extension

// The tests of api_auth_logout_cause_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_auth_logout_cause_test.go
// builds there.
package sdk

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

type testingClientSessionSnapshots chan *ClientSessionSnapshot

func (self testingClientSessionSnapshots) ClientSessionsChanged(snapshot *ClientSessionSnapshot) {
	select {
	case self <- snapshot:
	default:
	}
}

// The first published snapshot with an error that is not still loading.
func testingAwaitClientSessionError(t *testing.T, snapshots testingClientSessionSnapshots) *ClientSessionError {
	t.Helper()
	deadline := time.After(testingLogoutCauseStepLimit)
	for {
		select {
		case snapshot := <-snapshots:
			if snapshot.Error != nil && !snapshot.Loading {
				return snapshot.Error
			}
		case <-deadline:
			t.Fatal("the controller published no error")
			return nil
		}
	}
}

// The controller reports SessionRevoked only for the server's structured code,
// never for a generic 401, another status, or a revocation of this session
// that the controller itself made.
func TestClientSessionErrorReportsSessionRevokedOnlyForTheTrustedCode(t *testing.T) {
	for _, revokedSession := range []bool{true, false} {
		_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if revokedSession {
				testingWriteSessionRevoked(w)
				return
			}
			http.Error(w, "Not authorized.", http.StatusUnauthorized)
		}))
		api.SetByJwt(taggedSessionTestJwt(t, testingSessionId(), ""))
		recorder := newTestingLogoutRecorder()
		api.AddAuthLogoutListener(recorder.listener(api.GetAuthLogoutCause))
		vc := NewClientSessionViewControllerWithApi(t.Context(), api)
		t.Cleanup(vc.Close)
		snapshots := make(testingClientSessionSnapshots, 64)
		sub := vc.AddClientSessionListener(snapshots)
		t.Cleanup(sub.Close)
		vc.Start()

		sessionError := testingAwaitClientSessionError(t, snapshots)
		if !sessionError.SignInRequired || sessionError.Retryable || sessionError.SessionRevoked != revokedSession {
			t.Fatalf("revoked session %t: error %+v", revokedSession, sessionError)
		}
		if revokedSession {
			recorder.requireCauses(t, AuthLogoutCauseSessionRevoked)
		} else {
			recorder.requireCauses(t, "")
		}
	}

	// statuses other than 401 never report a revoked session
	api := newApi(t.Context(), nil, "https://api.test")
	defer testingCloseAndJoin(t, "api", api)
	vc := NewClientSessionViewControllerWithApi(t.Context(), api)
	defer vc.Close()
	sent := taggedSessionTestJwt(t, testingSessionId(), "")
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable} {
		sessionError := vc.clientSessionError(&connect.HttpStatusError{StatusCode: status, Body: []byte(testingSessionRevokedBody)}, true, sent)
		if sessionError.SessionRevoked || sessionError.SignInRequired {
			t.Fatalf("status %d: error %+v", status, sessionError)
		}
	}
	sessionError := vc.clientSessionError(&connect.HttpStatusError{StatusCode: http.StatusUnauthorized, Body: []byte(testingSessionRevokedBody)}, true, sent)
	if !sessionError.SessionRevoked || !sessionError.SignInRequired {
		t.Fatalf("the structured 401: error %+v", sessionError)
	}
}

// Revoking the current session from the controller signs this app out. The
// server answers 202 while the cutoff is enforced, so the controller's next
// requests meet session_revoked: that is this sign-out, reported without the
// cause.
func TestClientSessionSelfRevokeIsNotReportedAsRevokedElsewhere(t *testing.T) {
	session := testingSessionId()
	sessionId, err := ParseId(session)
	if err != nil {
		t.Fatal(err)
	}
	var revoked atomic.Bool
	_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case revoked.Load():
			testingWriteSessionRevoked(w)
		case r.URL.Path == "/network/sessions":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"sessions":[{"session_id":%q,"current":true,"kind":"password"}],"generation":"g","event_id":1,"current_session_id":%q,"legacy_coverage":"complete"}`, session, session)
		case r.URL.Path == "/network/revoke-session":
			var args RevokeNetworkSessionArgs
			_ = json.NewDecoder(r.Body).Decode(&args)
			revoked.Store(true)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(&SessionOperationResult{OperationId: args.OperationId, SessionId: args.SessionId, Status: "pending", State: "prepared"})
		default:
			http.Error(w, "unexpected request", http.StatusBadRequest)
		}
	}))
	api.SetByJwt(taggedSessionTestJwt(t, session, ""))
	recorder := newTestingLogoutRecorder()
	api.AddAuthLogoutListener(recorder.listener(api.GetAuthLogoutCause))
	vc := NewClientSessionViewControllerWithApi(t.Context(), api)
	t.Cleanup(vc.Close)
	snapshots := make(testingClientSessionSnapshots, 64)
	sub := vc.AddClientSessionListener(snapshots)
	t.Cleanup(sub.Close)
	vc.Start()
	deadline := time.After(testingLogoutCauseStepLimit)
	for loaded := false; !loaded; {
		select {
		case snapshot := <-snapshots:
			loaded = snapshot.Loaded && snapshot.CurrentSessionId != nil && snapshot.CurrentSessionId.Cmp(sessionId) == 0
		case <-deadline:
			t.Fatal("the controller did not load the current session")
		}
	}

	vc.RevokeSession(sessionId)
	sessionError := testingAwaitClientSessionError(t, snapshots)
	if !sessionError.SignInRequired || sessionError.SessionRevoked {
		t.Fatalf("this session's own sign-out: error %+v", sessionError)
	}
	recorder.requireCauses(t, "")
	if api.GetAuthLogoutCause() != "" || api.GetByJwt() != "" {
		t.Fatal("the self sign-out was reported as revoked elsewhere")
	}
}
