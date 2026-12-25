package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
)

type sessionSignOutCallbackFunc func(*SessionSignOutResult, error)

func (self sessionSignOutCallbackFunc) Result(result *SessionSignOutResult, err error) {
	self(result, err)
}
func TestExplicitSessionSignOutBoundedOfflineAndGeneration(t *testing.T) {
	for _, newLogin := range []bool{false, true} {
		t.Run(map[bool]string{false: "offline", true: "new-login"}[newLogin], func(t *testing.T) {
			api := newApi(t.Context(), nil, "https://api.test")
			defer testingCloseAndJoin(t, "api", api)
			token := taggedSessionTestJwt(t, NewId().String(), "")
			api.SetByJwt(token)
			target := api.captureNetworkTarget()
			entered, release := make(chan struct{}), make(chan struct{})
			api.setHttpPostRaw(func(ctx context.Context, _ string, body []byte, _ string) ([]byte, error) {
				close(entered)
				<-release
				return nil, context.Canceled
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan *SessionSignOutResult, 1)
			go api.signOutCaptured(ctx, target, sessionSignOutCallbackFunc(func(result *SessionSignOutResult, err error) {
				if err != nil {
					t.Error(err)
				}
				done <- result
			}))
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("sign-out not submitted")
			}
			newer := taggedSessionTestJwt(t, NewId().String(), "")
			if newLogin {
				api.SetByJwt(newer)
			}
			cancel()
			select {
			case result := <-done:
				if result.RevocationConfirmed || result.CredentialCleared == newLogin {
					t.Fatal("offline/late sign-out misreported", result)
				}
			case <-time.After(time.Second):
				t.Fatal("offline sign-out waited on an uncooperative request")
			}
			close(release)
			if newLogin && api.GetByJwt() != newer || !newLogin && api.HasNetworkCredential() {
				t.Fatal("sign-out cleared wrong generation")
			}
		})
	}
}

// An explicit sign-out removes the device's own client before the session
// cutoff, with the network credential the cutoff then refuses. Sign-out used
// to revoke the session only, which left the client active: with
// enforce_concurrent_clients on, each sign-in's abandoned client counts
// toward the network's cap of active top-level clients (server
// LimitTopLevelClientIdsPerNetwork) until the idle reap, about 30 days later.
// A client of another network is never removed, a failed removal does not
// hold up the cutoff, and an API that serves no client token removes nothing.
func TestExplicitSessionSignOutRemovesDeviceClientFirst(t *testing.T) {
	type post struct {
		path    string
		byJwt   string
		removed *Id
		revoked *Id
	}
	sessionId := NewId()
	signOut := func(t *testing.T, deviceByJwt string, removeFails bool) (*SessionSignOutResult, []post, string) {
		api := newApi(t.Context(), nil, "https://api.test")
		defer testingCloseAndJoin(t, "api", api)
		networkByJwt := taggedSessionTestJwt(t, sessionId.String(), "")
		api.SetByJwt(networkByJwt)
		if deviceByJwt != "" {
			// a device installs its client token beside the kept network credential
			// (keepNetworkByJwtForDeviceWithLock)
			func() {
				api.authMutationLock.Lock()
				defer api.authMutationLock.Unlock()
				api.mutex.Lock()
				defer api.mutex.Unlock()
				api.byJwt = deviceByJwt
			}()
		}
		var postsLock sync.Mutex
		posts := []post{}
		api.setHttpPostRaw(func(_ context.Context, url string, body []byte, byJwt string) ([]byte, error) {
			path := strings.TrimPrefix(url, "https://api.test")
			p := post{path: path, byJwt: byJwt}
			if path == "/network/remove-client" {
				var args RemoveNetworkClientArgs
				if err := json.Unmarshal(body, &args); err != nil {
					return nil, err
				}
				p.removed = args.ClientId
			}
			if path == "/network/revoke-session" {
				var args RevokeNetworkSessionArgs
				if err := json.Unmarshal(body, &args); err != nil {
					return nil, err
				}
				p.revoked = args.SessionId
			}
			func() {
				postsLock.Lock()
				defer postsLock.Unlock()
				posts = append(posts, p)
			}()
			switch path {
			case "/network/remove-client":
				if removeFails {
					return nil, errors.New("remove-client unavailable")
				}
				return json.Marshal(&RemoveNetworkClientResult{})
			case "/network/revoke-session":
				var args RevokeNetworkSessionArgs
				if err := json.Unmarshal(body, &args); err != nil {
					return nil, err
				}
				return json.Marshal(&SessionOperationResult{OperationId: args.OperationId, State: "enforced", Status: "revoked"})
			}
			return nil, errors.New("unexpected post " + path)
		})
		done := make(chan *SessionSignOutResult, 1)
		api.SignOut(sessionSignOutCallbackFunc(func(result *SessionSignOutResult, err error) {
			if err != nil {
				t.Error(err)
			}
			done <- result
		}))
		select {
		case result := <-done:
			postsLock.Lock()
			defer postsLock.Unlock()
			return result, slices.Clone(posts), networkByJwt
		case <-time.After(time.Second):
			t.Fatal("sign-out not completed")
			return nil, nil, ""
		}
	}

	t.Run("device client", func(t *testing.T) {
		clientId := NewId()
		result, posts, networkByJwt := signOut(t, taggedSessionTestJwt(t, sessionId.String(), clientId.String()), false)
		if len(posts) != 2 || posts[0].path != "/network/remove-client" || posts[1].path != "/network/revoke-session" {
			t.Fatal("sign-out did not remove the device's client before the cutoff", posts)
		}
		if posts[0].removed == nil || *posts[0].removed != *clientId || posts[0].byJwt != networkByJwt {
			t.Fatal("sign-out removed the wrong client, or with the wrong credential", posts[0])
		}
		if !result.ClientRemoved || !result.RevocationConfirmed || !result.CredentialCleared {
			t.Fatal(result)
		}
	})
	t.Run("client of an earlier sign-in", func(t *testing.T) {
		// its session ends too, by the sign-in that then ends itself
		deviceSessionId := NewId()
		result, posts, networkByJwt := signOut(t, taggedSessionTestJwt(t, deviceSessionId.String(), NewId().String()), false)
		if len(posts) != 3 || posts[0].path != "/network/remove-client" || posts[1].revoked == nil || posts[2].revoked == nil {
			t.Fatal("sign-out left one of this device's two sessions", posts)
		}
		if posts[1].revoked.Cmp(deviceSessionId) != 0 || posts[2].revoked.Cmp(sessionId) != 0 || posts[1].byJwt != networkByJwt {
			t.Fatal("sign-out ended the sessions in the wrong order", posts)
		}
		if !result.ClientRemoved || !result.RevocationConfirmed || !result.CredentialCleared {
			t.Fatal(result)
		}
	})
	t.Run("removal fails", func(t *testing.T) {
		result, posts, _ := signOut(t, taggedSessionTestJwt(t, sessionId.String(), NewId().String()), true)
		if len(posts) != 2 || posts[1].path != "/network/revoke-session" {
			t.Fatal("a failed removal held up the cutoff", posts)
		}
		if result.ClientRemoved || !result.RevocationConfirmed || !result.CredentialCleared {
			t.Fatal(result)
		}
	})
	t.Run("client of another network", func(t *testing.T) {
		otherByJwt := credentialTestJwt(t, gojwt.MapClaims{
			"network_id": NewId().String(),
			"user_id":    credentialTestUserId,
			"session_id": NewId().String(),
			"client_id":  NewId().String(),
			"device_id":  credentialTestDeviceId,
		})
		result, posts, _ := signOut(t, otherByJwt, false)
		if len(posts) != 1 || posts[0].path != "/network/revoke-session" || result.ClientRemoved {
			t.Fatal("sign-out removed a client of another network", posts, result)
		}
	})
	t.Run("no client token", func(t *testing.T) {
		result, posts, _ := signOut(t, "", false)
		if len(posts) != 1 || posts[0].path != "/network/revoke-session" || result.ClientRemoved {
			t.Fatal("sign-out removed a client the API does not serve", posts, result)
		}
	})
}

// After a restart of an app that keeps no sign-in to the account
// (api_account_sign_in.go), a sign-out has only the device's client, which
// removes itself. No session is asked to end: only a sign-in may.
func TestExplicitSessionSignOutWithoutTheAccountsSignInRemovesTheClient(t *testing.T) {
	api := newApi(t.Context(), nil, "https://api.test")
	defer testingCloseAndJoin(t, "api", api)
	clientId := NewId()
	deviceByJwt := taggedSessionTestJwt(t, NewId().String(), clientId.String())
	func() {
		api.authMutationLock.Lock()
		defer api.authMutationLock.Unlock()
		api.mutex.Lock()
		defer api.mutex.Unlock()
		api.byJwt = deviceByJwt
	}()
	posts := make(chan string, 4)
	api.setHttpPostRaw(func(_ context.Context, url string, body []byte, byJwt string) ([]byte, error) {
		var args RemoveNetworkClientArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		if byJwt != deviceByJwt || args.ClientId == nil || args.ClientId.Cmp(clientId) != 0 {
			t.Error("the removal of", args.ClientId, "carries another credential")
		}
		posts <- strings.TrimPrefix(url, "https://api.test")
		return json.Marshal(&RemoveNetworkClientResult{})
	})
	done := make(chan *SessionSignOutResult, 1)
	api.SignOut(sessionSignOutCallbackFunc(func(result *SessionSignOutResult, _ error) { done <- result }))
	select {
	case result := <-done:
		if !result.ClientRemoved || result.RevocationConfirmed {
			t.Fatal(result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("sign-out not completed")
	}
	close(posts)
	sent := []string{}
	for path := range posts {
		sent = append(sent, path)
	}
	if !slices.Equal(sent, []string{"/network/remove-client"}) {
		t.Fatal(sent)
	}
}

func TestExplicitSessionSignOutConfirmsServerCutoff(t *testing.T) {
	api := newApi(t.Context(), nil, "https://api.test")
	defer testingCloseAndJoin(t, "api", api)
	api.SetByJwt(taggedSessionTestJwt(t, NewId().String(), ""))
	api.setHttpPostRaw(func(_ context.Context, _ string, body []byte, _ string) ([]byte, error) {
		var args RevokeNetworkSessionArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		return json.Marshal(&SessionOperationResult{OperationId: args.OperationId, State: "enforced", Status: "revoked"})
	})
	done := make(chan *SessionSignOutResult, 1)
	api.SignOut(sessionSignOutCallbackFunc(func(result *SessionSignOutResult, err error) {
		if err != nil {
			t.Error(err)
		}
		done <- result
	}))
	select {
	case result := <-done:
		if !result.RevocationConfirmed || !result.CredentialCleared {
			t.Fatal(result)
		}
	case <-time.After(time.Second):
		t.Fatal("sign-out not completed")
	}
}

// A removal of the device's client that takes its whole budget still leaves
// the cutoff its own (S1 W14). The two shared one 2 s budget, so a removal
// that did not answer spent the cutoff's time too: the session stayed
// unrevoked, listed and accepted on the server, after a sign-out that cleared
// the local login. The removal waits for its own budget to end, not a sleep,
// and the budget runs on the bubble's clock, so it cannot end before the
// removal has been sent.
func TestExplicitSessionSignOutRevokesAfterAnUnansweredClientRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := newApi(t.Context(), nil, "https://api.test")
		defer api.Close()
		api.signOutSettings = &apiSignOutSettings{removeClientTimeout: 20 * time.Millisecond, revokeTimeout: time.Minute}
		sessionId := NewId().String()
		api.SetByJwt(taggedSessionTestJwt(t, sessionId, ""))
		func() {
			api.authMutationLock.Lock()
			defer api.authMutationLock.Unlock()
			api.mutex.Lock()
			defer api.mutex.Unlock()
			api.byJwt = taggedSessionTestJwt(t, sessionId, NewId().String())
		}()
		var pathsLock sync.Mutex
		paths := []string{}
		api.setHttpPostRaw(func(ctx context.Context, url string, body []byte, _ string) ([]byte, error) {
			path := strings.TrimPrefix(url, "https://api.test")
			func() {
				pathsLock.Lock()
				defer pathsLock.Unlock()
				paths = append(paths, path)
			}()
			switch path {
			case "/network/remove-client":
				// never answers within its budget
				<-ctx.Done()
				return nil, ctx.Err()
			case "/network/revoke-session":
				if err := ctx.Err(); err != nil {
					// the cutoff was sent without any time left
					return nil, err
				}
				var args RevokeNetworkSessionArgs
				if err := json.Unmarshal(body, &args); err != nil {
					return nil, err
				}
				return json.Marshal(&SessionOperationResult{OperationId: args.OperationId, State: "enforced", Status: "revoked"})
			}
			return nil, errors.New("unexpected post " + path)
		})
		done := make(chan *SessionSignOutResult, 1)
		api.SignOut(sessionSignOutCallbackFunc(func(result *SessionSignOutResult, err error) {
			if err != nil {
				t.Error(err)
			}
			done <- result
		}))
		select {
		case result := <-done:
			pathsLock.Lock()
			defer pathsLock.Unlock()
			if strings.Join(paths, " ") != "/network/remove-client /network/revoke-session" {
				t.Fatal(paths)
			}
			if result.ClientRemoved || !result.RevocationConfirmed || !result.CredentialCleared {
				t.Fatalf("the unanswered removal spent the cutoff's budget: %+v", result)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("sign-out not completed")
		}
	})
}
