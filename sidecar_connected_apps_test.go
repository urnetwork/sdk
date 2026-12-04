//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"
)

type testConnectedAppsListener struct {
	apps   *SidecarConnectedApps
	states chan string
}

func (self *testConnectedAppsListener) OnConnectedAppsChanged() {
	state, _ := self.apps.State()
	self.states <- state
}

func testConnectedApps(t *testing.T, ctx context.Context, networkId string) (*SidecarConnectedApps, <-chan string) {
	t.Helper()
	settings := defaultSidecarConnectedAppsSettings()
	settings.RefreshInterval = 0
	apps := newSidecarConnectedApps(ctx, func() (string, uint64) { return networkId, 1 }, settings)
	t.Cleanup(apps.close)
	listener := &testConnectedAppsListener{apps: apps, states: make(chan string, 16)}
	sub := apps.AddListener(listener)
	t.Cleanup(sub.Close)
	return apps, listener.states
}

func testAwaitConnectedApps(t *testing.T, states <-chan string, match func(string) bool) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	for {
		select {
		case state := <-states:
			if match(state) {
				return state
			}
		case <-ctx.Done():
			t.Fatal("the expected connected-apps state was not published")
		}
	}
}

func testConnectedAppsAction(t *testing.T, call func() (string, error), wantOk bool, wantCode string) {
	t.Helper()
	state, err := call()
	if err != nil {
		t.Fatal(err)
	}
	var answer SidecarResult
	if err := json.Unmarshal([]byte(state), &answer); err != nil || answer.Ok != wantOk || answer.Code != wantCode {
		t.Fatalf("the action answered ok=%t code=%s, decode error=%v", answer.Ok, answer.Code, err)
	}
}

// The API holds a device client alongside the network sign-in. Both routes carry the signed-in person and the
// view renders the landed timestamp, optional fields and byte count shapes.
func TestSidecarConnectedAppsReadsAndActsAsThePerson(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	token := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(token)
	device := credentialTestClientJwt(t, credentialTestNetworkId, "connected-apps")
	installTestDeviceByJwt(t, api, nil, device, nil)
	if api.GetByJwt() != device {
		t.Fatal("the fixture did not install its device credential")
	}
	grantId, clientId := NewId(), NewId()
	reply := fmt.Sprintf(`{"sites":[
		{"origin":"https://shop.example:8443","host":"shop.example","port":8443,
		"first_sign_in_time":"2026-12-01T02:03:04Z","last_sign_in_time":"2026-12-02T02:03:04.123Z","client_id":"%s",
		"charge":{"grant_id":"%s","visitor_pays":"ask","issue_time":"2026-12-01T02:03:04Z",
		"renew_time":"2026-12-02T02:03:04.123Z","expire_time":"2027-01-01T02:03:04Z","revoked":true,
		"month_start":"2026-12-01","month_byte_count":42000}},
		{"origin":"https://bare.example","host":"bare.example","port":443}]}`, clientId.String(), grantId.String())
	var forgotten atomic.Bool
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, credential string) ([]byte, error) {
		if requestUrl != api.apiUrl+apiChargeGrantsPath || credential != token {
			t.Error("the listing used the wrong route or credential")
		}
		if forgotten.Load() {
			return []byte(`{"sites":[]}`), nil
		}
		return []byte(reply), nil
	})
	writes := make(chan apiChargeGrantRevokeArgs, 2)
	api.setHttpPostRaw(func(_ context.Context, requestUrl string, body []byte, credential string) ([]byte, error) {
		if requestUrl != api.apiUrl+apiChargeGrantRevokePath || credential != token {
			t.Error("the action used the wrong route or credential")
		}
		var args apiChargeGrantRevokeArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		if args.Origin != "" {
			forgotten.Store(true)
		}
		writes <- args
		return []byte(`{"grant_ids":[],"forgotten":false}`), nil
	})
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	encoded := testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, "shop.example") })
	var state sidecarConnectedAppsState
	if err := json.Unmarshal([]byte(encoded), &state); err != nil || !state.SignedIn || len(state.Sites) != 2 ||
		len(state.Unavailable) != 0 || strings.Contains(encoded, token) || strings.Contains(encoded, device) {
		t.Fatalf("the listing did not expose two sites safely, decode error=%v", err)
	}
	site := state.Sites[0]
	first := time.Date(2026, 12, 1, 2, 3, 4, 0, time.UTC).UnixMilli()
	last := time.Date(2026, 12, 2, 2, 3, 4, 123_000_000, time.UTC).UnixMilli()
	expire := time.Date(2027, 1, 1, 2, 3, 4, 0, time.UTC).UnixMilli()
	if site.Origin != "https://shop.example:8443" || site.Host != "shop.example" || site.Port != 8443 ||
		site.FirstSignInMs == nil || *site.FirstSignInMs != first || site.LastSignInMs == nil || *site.LastSignInMs != last ||
		site.ClientId == nil || site.ClientId.Cmp(clientId) != 0 {
		t.Fatal("the site's sign-in was not mapped from the server reply")
	}
	charge := site.Charge
	if charge == nil || charge.GrantId == nil || charge.GrantId.Cmp(grantId) != 0 || charge.VisitorPays != "ask" ||
		charge.IssueMs != first || charge.RenewMs != last || charge.ExpireMs != expire || !charge.Revoked ||
		charge.MonthStart != "2026-12-01" || charge.MonthByteCount != 42000 {
		t.Fatal("the site's charge was not mapped from the server reply")
	}
	if bare := state.Sites[1]; bare.Charge != nil || bare.ClientId != nil || bare.FirstSignInMs != nil || bare.LastSignInMs != nil {
		t.Fatal("absent charge and sign-in fields were invented")
	}
	testConnectedAppsAction(t, func() (string, error) { return apps.Revoke(grantId.String()) }, true, "")
	testConnectedAppsAction(t, func() (string, error) { return apps.Forget(site.Origin) }, true, "")
	revoke, forget := <-writes, <-writes
	if revoke.GrantId == nil || revoke.GrantId.Cmp(grantId) != 0 || revoke.Origin != "" ||
		forget.GrantId != nil || forget.Origin != site.Origin {
		t.Fatal("revoke or forget carried an unexpected identifier")
	}
	testAwaitConnectedApps(t, states, func(state string) bool { return state == `{"signed_in":true,"sites":[]}` })
}

// Selection changes before a response can publish. Reusing an API with a different account clears its old state
// and the eventual callback carries the new account's sites.
func TestSidecarConnectedAppsDiscardsAFormerAccountsRead(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	first := credentialTestNetworkJwt(t, credentialTestNetworkId)
	second := credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": connect.NewId().String(),
	})
	started, release := make(chan struct{}), make(chan struct{})
	api.setHttpGetRaw(func(ctx context.Context, _ string, credential string) ([]byte, error) {
		if credential == first {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []byte(`{"sites":[{"origin":"https://former.example","host":"former.example","port":443}]}`), nil
		}
		if credential != second {
			t.Error("the read did not carry a captured sign-in")
		}
		return []byte(`{"sites":[{"origin":"https://current.example","host":"current.example","port":443}]}`), nil
	})
	api.SetByJwt(first)
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-started:
	case <-wait.Done():
		t.Fatal("the former account did not reach the read barrier")
	}
	api.SetByJwt(second)
	apps.Refresh()
	close(release)
	testAwaitConnectedApps(t, states, func(state string) bool {
		if strings.Contains(state, "former.example") {
			t.Fatal("the former account's read reached a listener")
		}
		return strings.Contains(state, "current.example")
	})
}

// An API key or a sign-in of another network cannot send the person's action. A typed server refusal is safe to
// return and an action after close answers closed.
func TestSidecarConnectedAppsRefusesWrongNetworkAndClosedActions(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	target := NewId().String()
	writes := make(chan struct{}, 4)
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(`{"sites":[]}`), nil })
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		writes <- struct{}{}
		return []byte(`{"grant_ids":[],"forgotten":false,"error":{"code":"unknown_grant","message":"opaque server text"}}`), nil
	})
	apps, _ := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	revoke := func() (string, error) { return apps.Revoke(target) }
	api.SetByJwt("urn_fixture")
	testConnectedAppsAction(t, revoke, false, "credential")
	api.SetByJwt(credentialTestNetworkJwt(t, NewId().String()))
	testConnectedAppsAction(t, revoke, false, "wrong_network")
	select {
	case <-writes:
		t.Fatal("a refused action reached the server")
	default:
	}
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	testConnectedAppsAction(t, func() (string, error) {
		result, err := revoke()
		if strings.Contains(result, "opaque server text") {
			t.Fatal("the action copied arbitrary server text")
		}
		return result, err
	}, false, "unknown_grant")
	select {
	case <-writes:
	default:
		t.Fatal("the person's action did not reach the server")
	}
	apps.close()
	testConnectedAppsAction(t, revoke, false, "closed")
}
