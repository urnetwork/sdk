//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testConnectedAppsListener struct {
	apps   *SidecarConnectedApps
	states chan string
}

const testConnectedAppsEmptyList = `{"signed_in":true,"sites":[]}`

func (self *testConnectedAppsListener) OnConnectedAppsChanged() {
	state, _ := self.apps.State()
	self.states <- state
}

func testConnectedApps(t *testing.T, ctx context.Context, networkId string) (*SidecarConnectedApps, <-chan string) {
	t.Helper()
	return testConnectedAppsWithNetwork(t, ctx, func() (string, uint64) { return networkId, 1 })
}

func testConnectedAppsWithNetwork(t *testing.T, ctx context.Context, network func() (string, uint64)) (*SidecarConnectedApps, <-chan string) {
	t.Helper()
	settings := defaultSidecarConnectedAppsSettings()
	settings.RefreshInterval = 0
	apps := newSidecarConnectedApps(ctx, nil, network, settings)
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
		"first_sign_in_time":"2026-12-01T02:03:04Z","last_sign_in_time":"2026-12-02T02:03:04.123Z","client_id":"%s","accept_charge":true,
		"charge":{"grant_id":"%s","visitor_pays":"ask","issue_time":"2026-12-01T02:03:04Z",
		"renew_time":"2026-12-02T02:03:04.123Z","expire_time":"2027-01-01T02:03:04Z","revoked":true,
		"month_start":"2026-12-01","month_byte_count":42000}},
		{"origin":"https://bare.example","host":"bare.example","port":443,"accept_charge":false}]}`, clientId.String(), grantId.String())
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
		site.ClientId == nil || site.ClientId.Cmp(clientId) != 0 || !site.AcceptCharge {
		t.Fatal("the site's sign-in was not mapped from the server reply")
	}
	charge := site.Charge
	if charge == nil || charge.GrantId == nil || charge.GrantId.Cmp(grantId) != 0 || charge.VisitorPays != "ask" ||
		charge.IssueMs != first || charge.RenewMs != last || charge.ExpireMs != expire || !charge.Revoked ||
		charge.MonthStart != "2026-12-01" || charge.MonthByteCount != 42000 {
		t.Fatal("the site's charge was not mapped from the server reply")
	}
	if bare := state.Sites[1]; bare.AcceptCharge || bare.Charge != nil || bare.ClientId != nil || bare.FirstSignInMs != nil || bare.LastSignInMs != nil {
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
	var firstReads atomic.Int32
	api.setHttpGetRaw(func(ctx context.Context, _ string, credential string) ([]byte, error) {
		if credential == first {
			if firstReads.Add(1) == 1 {
				return []byte(`{"sites":[{"origin":"https://cached.example","host":"cached.example","port":443,"accept_charge":false}]}`), nil
			}
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []byte(`{"sites":[{"origin":"https://former.example","host":"former.example","port":443,"accept_charge":false}]}`), nil
		}
		if credential != second {
			t.Error("the read did not carry a captured sign-in")
		}
		return []byte(`{"sites":[{"origin":"https://current.example","host":"current.example","port":443,"accept_charge":false}]}`), nil
	})
	api.SetByJwt(first)
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, "cached.example") })
	apps.Refresh()
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-started:
	case <-wait.Done():
		t.Fatal("the former account did not reach the read barrier")
	}
	api.SetByJwt(second)
	testAwaitConnectedApps(t, states, func(state string) bool { return state == sidecarConnectedAppsEmptyState })
	close(release)
	testAwaitConnectedApps(t, states, func(state string) bool {
		if strings.Contains(state, "former.example") {
			t.Fatal("the former account's read reached a listener")
		}
		return strings.Contains(state, "current.example")
	})
}

// Installing a device of another network withdraws the person's sign-in even when the API and Sidecar selection stay put.
func TestSidecarConnectedAppsClearsCredentialWithdrawnByDevice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		api := NewApi(ctx, nil, "https://api.connected.example")
		defer api.Close()
		person := credentialTestNetworkJwt(t, credentialTestNetworkId)
		api.SetByJwt(person)
		release := make(chan struct{})
		var reads atomic.Int32
		api.setHttpGetRaw(func(ctx context.Context, _ string, credential string) ([]byte, error) {
			if credential != person {
				t.Error("the list used a credential other than the person who was signed in")
			}
			if reads.Add(1) == 1 {
				return []byte(`{"sites":[{"origin":"https://cached.example","host":"cached.example","port":443,"accept_charge":false}]}`), nil
			}
			select {
			case <-release:
				return []byte(`{"sites":[{"origin":"https://former.example","host":"former.example","port":443,"accept_charge":false}]}`), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
		synctest.Wait()
		apps.SetApi(api)
		synctest.Wait()
		testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, "cached.example") })
		apps.Refresh()
		synctest.Wait()
		if reads.Load() != 2 {
			t.Fatal("the former account did not reach its second read")
		}

		device := credentialTestClientJwt(t, credentialTestOtherNetworkId, "other network")
		installTestDeviceByJwt(t, api, nil, device, nil)
		if api.HasNetworkCredential() {
			t.Fatal("the device installation retained another network's credential")
		}
		synctest.Wait()
		testAwaitConnectedApps(t, states, func(state string) bool { return state == sidecarConnectedAppsEmptyState })

		close(release)
		synctest.Wait()
		testAwaitConnectedApps(t, states, func(state string) bool {
			if strings.Contains(state, "former.example") || strings.Contains(state, "cached.example") {
				t.Fatal("sites of the withdrawn credential reached a listener")
			}
			return strings.Contains(state, `"code":"credential"`)
		})
		if reads.Load() != 2 {
			t.Fatal("a list used the device credential after the person's credential was withdrawn")
		}
	})
}

// The selected Sidecar network can change before the API follows it. Refresh clears the former selection as soon
// as the host reports the switch, even while the worker is waiting for a reply of that selection.
func TestSidecarConnectedAppsRefreshClearsAFormerNetwork(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	const original = `{"sites":[{"origin":"https://old-network.example","host":"old-network.example","port":443,"accept_charge":false}]}`
	started, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	api.setHttpGetRaw(func(ctx context.Context, _, _ string) ([]byte, error) {
		if reads.Add(1) == 2 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return []byte(original), nil
	})
	nextNetworkId := NewId().String()
	var changed atomic.Bool
	apps, states := testConnectedAppsWithNetwork(t, ctx, func() (string, uint64) {
		if changed.Load() {
			return nextNetworkId, 2
		}
		return credentialTestNetworkId, 1
	})
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, "old-network.example") })
	apps.Refresh()
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-started:
	case <-wait.Done():
		t.Fatal("the former network did not reach its read barrier")
	}
	changed.Store(true)
	apps.Refresh()
	testAwaitConnectedApps(t, states, func(state string) bool { return state == sidecarConnectedAppsEmptyState })
	close(release)
	testAwaitConnectedApps(t, states, func(state string) bool {
		if strings.Contains(state, "old-network.example") {
			t.Fatal("the former network's sites returned after its selection was cleared")
		}
		return strings.Contains(state, `"code":"wrong_network"`)
	})
}

// A real local enrollment selects the network. A re-enrollment clears that generation's view while its read waits.
func TestSidecarConnectedAppsFollowsLocalEnrollment(t *testing.T) {
	coreServer := httptest.NewServer(newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/sidecar/bind":
			var body struct{ Binding []byte }
			if err := json.Unmarshal(request.body, &body); err == nil {
				if binding, err := sidecar.VerifySidecarIdentityBinding(body.Binding); err == nil {
					return http.StatusOK, map[string]int64{"generation": binding.Generation}
				}
			}
			return http.StatusBadRequest, nil
		case "/network/remove-client":
			return http.StatusOK, map[string]any{}
		}
		return http.StatusNotFound, nil
	}))
	t.Cleanup(coreServer.Close)
	childIds := []sidecar.Id{sidecar.NewId(), sidecar.NewId()}
	children := []string{
		testSidecarChildToken(t, credentialTestNetworkId, childIds[0].String(), 0),
		testSidecarChildToken(t, credentialTestNetworkId, childIds[1].String(), 0),
	}
	var mints atomic.Int32
	deviceServer := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			index := int(mints.Add(1)) - 1
			if index < len(children) {
				return http.StatusOK, map[string]any{
					"by_client_jwt": children[index], "client_id": childIds[index],
					"admin_refused": true, "strict_exp": true,
				}
			}
		case "/auth/refresh":
			for _, child := range children {
				if request.authorization == "Bearer "+child {
					return http.StatusOK, map[string]string{"by_jwt": child}
				}
			}
		}
		return http.StatusNotFound, nil
	})
	_, deviceApi := newTestApi(t, deviceServer)
	deviceApi.SetByJwt(dpopTestClientToken(t))

	local := openTestEnrollingSidecar(t, newTestSidecarWorld(t), coreServer.URL)
	apps := local.ConnectedApps()
	if apps == nil || apps != local.ConnectedApps() {
		t.Fatal("a local Sidecar did not return its one Connected apps controller")
	}
	states := make(chan string, 16)
	sub := apps.AddListener(&testConnectedAppsListener{apps: apps, states: states})
	defer sub.Close()

	_, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	var reads, writes atomic.Int32
	held, releaseHeld := make(chan struct{}), make(chan struct{})
	replacement, releaseReplacement := make(chan struct{}), make(chan struct{})
	resumeHeld := sync.OnceFunc(func() { close(releaseHeld) })
	resumeReplacement := sync.OnceFunc(func() { close(releaseReplacement) })
	t.Cleanup(resumeHeld)
	t.Cleanup(resumeReplacement)
	api.setHttpGetRaw(func(ctx context.Context, _, _ string) ([]byte, error) {
		switch reads.Add(1) {
		case 1:
			return []byte(`{"sites":[{"origin":"https://first.example","host":"first.example","port":443,"accept_charge":false}]}`), nil
		case 2:
			close(held)
			select {
			case <-releaseHeld:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return []byte(`{"sites":[{"origin":"https://late.example","host":"late.example","port":443,"accept_charge":false}]}`), nil
		case 3:
			close(replacement)
			select {
			case <-releaseReplacement:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return []byte(`{"sites":[{"origin":"https://next.example","host":"next.example","port":443,"accept_charge":false}]}`), nil
	})
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		writes.Add(1)
		return []byte(`{"grant_ids":[],"forgotten":true}`), nil
	})
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool {
		return strings.Contains(state, `"code":"unavailable"`)
	})
	forget := func() (string, error) { return apps.Forget("https://first.example") }
	testConnectedAppsAction(t, forget, false, "unavailable")
	if reads.Load() != 0 || writes.Load() != 0 {
		t.Fatal("Connected apps sent a call before the local network was selected")
	}

	waitForRead := func(started <-chan struct{}, description string) {
		t.Helper()
		wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
		defer cancel()
		select {
		case <-started:
		case <-wait.Done():
			t.Fatalf("timed out waiting for %s", description)
		}
	}

	enroll := func() {
		t.Helper()
		wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
		defer cancel()
		callback, results := testSidecarResultCallback()
		local.EnrollWithDevice(&testSidecarEnrollmentDevice{api: deviceApi}, callback)
		select {
		case result := <-results:
			if !result.Ok {
				t.Fatalf("local enrollment failed: %s", result.Message)
			}
		case <-wait.Done():
			t.Fatal("local enrollment did not finish")
		}
	}
	enroll()
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, "first.example") })
	first := local.Core().Identity()
	if first == nil || first.NetworkId.String() != credentialTestNetworkId || first.Generation != 1 {
		t.Fatal("the local core did not install the first enrollment")
	}
	apps.Refresh()
	waitForRead(held, "the first generation's second read")
	enroll()
	testAwaitConnectedApps(t, states, func(state string) bool { return state == sidecarConnectedAppsEmptyState })
	next := local.Core().Identity()
	if next == nil || next.NetworkId != first.NetworkId || next.SidecarId != first.SidecarId || next.Generation != 2 {
		t.Fatal("the local core did not install the replacement generation")
	}
	resumeHeld()
	waitForRead(replacement, "the replacement generation's read")
	if state, _ := apps.State(); state != sidecarConnectedAppsEmptyState {
		t.Fatal("the held read came back after the generation changed")
	}
	resumeReplacement()
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, "next.example") })

	var removals atomic.Int32
	apps.stateLock.Lock()
	remove := apps.removeLocalWatch
	if remove != nil {
		apps.removeLocalWatch = func() {
			remove()
			removals.Add(1)
		}
	}
	apps.stateLock.Unlock()
	if remove == nil {
		t.Fatal("the local controller had no selection observer")
	}
	local.Close()
	local.Close()
	if removals.Load() != 1 || local.ConnectedApps() != apps {
		t.Fatal("closing the Sidecar did not remove its observer and keep its controller")
	}
	if state, _ := apps.State(); state != sidecarConnectedAppsEmptyState {
		t.Fatal("the closed controller retained state")
	}
	testConnectedAppsAction(t, forget, false, "closed")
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
	badId := strings.ReplaceAll(target, "-", "x")
	testConnectedAppsAction(t, func() (string, error) { return apps.Revoke(badId) }, false, "request")
	select {
	case <-writes:
		t.Fatal("an invalid UUID reached the server")
	default:
	}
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

// A response read before a forget cannot put the removed site back, even when the replacement read is still held.
func TestSidecarConnectedAppsFencesReadsBeforeForget(t *testing.T) {
	testConnectedAppsMutationWhileReading(t, true)
}

// A revoke preserves the remembered sign-in and the other site's state while the charge refresh is held.
func TestSidecarConnectedAppsKeepsSignInsAfterRevoke(t *testing.T) {
	testConnectedAppsMutationWhileReading(t, false)
}

// Holds both generations of the sites read around a real controller action.
func testConnectedAppsMutationWhileReading(t *testing.T, forget bool) {
	t.Helper()
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	grantId := NewId()
	original := fmt.Sprintf(`{"sites":[
		{"origin":"https://target.example","host":"target.example","port":443,"accept_charge":true,
		"first_sign_in_time":"2026-12-01T02:03:04Z","last_sign_in_time":"2026-12-01T02:03:04Z",
		"charge":{"grant_id":"%s","visitor_pays":"ask","issue_time":"2026-12-01T02:03:04Z",
		"renew_time":"2026-12-01T02:03:04Z","expire_time":"2027-01-01T02:03:04Z","revoked":false,
		"month_start":"2026-12-01","month_byte_count":42}},
		{"origin":"https://other.example","host":"other.example","port":443,"accept_charge":false}]}`, grantId.String())
	const otherOnly = `{"sites":[{"origin":"https://other.example","host":"other.example","port":443,"accept_charge":false}]}`
	fresh := otherOnly
	reply := `{"grant_ids":[],"forgotten":true}`
	if !forget {
		fresh = strings.NewReplacer(
			`"revoked":false`, `"revoked":true`,
			`"accept_charge":true`, `"accept_charge":false`,
			`"month_byte_count":42`, `"month_byte_count":51`,
		).Replace(original)
		reply = fmt.Sprintf(`{"grant_ids":["%s"],"forgotten":false}`, grantId.String())
	}
	oldStarted, releaseOld := make(chan struct{}), make(chan struct{})
	freshStarted, releaseFresh := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	api.setHttpGetRaw(func(ctx context.Context, _, _ string) ([]byte, error) {
		switch reads.Add(1) {
		case 1:
			return []byte(original), nil
		case 2:
			close(oldStarted)
			select {
			case <-releaseOld:
				return []byte(original), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case 3:
			close(freshStarted)
			select {
			case <-releaseFresh:
				return []byte(fresh), nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			return []byte(fresh), nil
		}
	})
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		return []byte(reply), nil
	})
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, "target.example") })
	apps.Refresh()
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-oldStarted:
	case <-wait.Done():
		t.Fatal("the pre-mutation read did not reach its barrier")
	}
	testConnectedAppsAction(t, func() (string, error) {
		if forget {
			return apps.Forget("https://target.example")
		}
		return apps.Revoke(grantId.String())
	}, true, "")
	preview := testAwaitConnectedApps(t, states, func(state string) bool {
		return strings.Contains(state, "other.example") && (!strings.Contains(state, "target.example") ||
			strings.Contains(state, `"charge_refreshing":true`))
	})
	var state sidecarConnectedAppsState
	if json.Unmarshal([]byte(preview), &state) != nil || !state.SignedIn {
		t.Fatal("the mutation made an invalid view")
	}
	switch {
	case forget:
		if len(state.Sites) != 1 || state.Sites[0].Host != "other.example" {
			t.Fatal("the forget did not retain the unaffected site")
		}
	default:
		if len(state.Sites) != 2 || state.Sites[1].Host != "other.example" || state.Sites[0].FirstSignInMs == nil ||
			state.Sites[0].Charge == nil || !state.Sites[0].Charge.Revoked || !state.Sites[0].ChargeRefreshing {
			t.Fatal("the revoke did not retain both sign-ins and mark the affected charge")
		}
	}
	close(releaseOld)
	select {
	case <-freshStarted:
	case <-wait.Done():
		t.Fatal("the action did not start a replacement read")
	}
	if current, err := apps.State(); err != nil || current != preview {
		t.Fatal("the old sites were published while the replacement read was held")
	}
	close(releaseFresh)
	if !forget {
		after := testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, `"month_byte_count":51`) })
		var refreshed sidecarConnectedAppsState
		if json.Unmarshal([]byte(after), &refreshed) != nil || len(refreshed.Sites) != 2 ||
			refreshed.Sites[0].ChargeRefreshing || refreshed.Sites[0].AcceptCharge || refreshed.Sites[0].Charge == nil ||
			refreshed.Sites[0].Charge.MonthByteCount != 51 || !refreshed.Sites[0].Charge.Revoked {
			t.Fatal("the replacement list did not supply the current grant and renewal decision")
		}
	}
}

// The API can close while its Sidecar stays open. This cancels an in-flight action and refuses further writes.
func TestSidecarConnectedAppsHonorsApiOnlyClose(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	started, canceled := make(chan struct{}, 2), make(chan struct{}, 2)
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(`{"sites":[]}`), nil })
	api.setHttpPostRaw(func(ctx context.Context, _ string, _ []byte, _ string) ([]byte, error) {
		started <- struct{}{}
		<-ctx.Done()
		canceled <- struct{}{}
		return []byte(`{"grant_ids":[],"forgotten":true}`), nil
	})
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool { return state == testConnectedAppsEmptyList })
	var answer string
	var err error
	finished := make(chan struct{})
	forget := func() (string, error) { return apps.Forget("https://site.example") }
	go func() {
		defer close(finished)
		answer, err = forget()
	}()
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-started:
	case <-wait.Done():
		t.Fatal("the action did not reach its transport")
	}
	api.Close()
	select {
	case <-canceled:
	case <-wait.Done():
		t.Fatal("the transport did not observe the API close")
	}
	select {
	case <-finished:
	case <-wait.Done():
		t.Fatal("the action outlived its API")
	}
	testConnectedAppsAction(t, func() (string, error) { return answer, err }, false, "closed")
	testConnectedAppsAction(t, forget, false, "closed")
	select {
	case <-started:
		t.Fatal("a closed API dispatched a second action")
	default:
	}
}

// A person's credential refusal is distinct from a service refusal. The raw response body carries no view text.
func TestSidecarConnectedAppsRedactsTheCredentialRefusal(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	token := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(token)
	started, release := make(chan struct{}, 1), make(chan struct{})
	api.setHttpGetRaw(func(ctx context.Context, _, _ string) ([]byte, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return nil, &connect.HttpStatusError{StatusCode: http.StatusForbidden, Body: []byte(token)}
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable, Body: []byte(token)}
	})
	settings := defaultSidecarConnectedAppsSettings()
	settings.RefreshInterval = 0
	apps := newSidecarConnectedApps(ctx, nil, func() (string, uint64) { return credentialTestNetworkId, 1 }, settings)
	defer apps.close()
	apps.SetApi(api)
	listener := &testConnectedAppsListener{apps: apps, states: make(chan string, 8)}
	sub := apps.AddListener(listener)
	defer sub.Close()
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-started:
	case <-wait.Done():
		t.Fatal("the refused listing did not reach the server")
	}
	close(release)
	encoded := testAwaitConnectedApps(t, listener.states, func(state string) bool { return strings.Contains(state, `"code":"credential"`) })
	var state sidecarConnectedAppsState
	if json.Unmarshal([]byte(encoded), &state) != nil || state.SignedIn || strings.Contains(encoded, token) || api.GetByJwt() != token {
		t.Fatal("the credential refusal exposed an invalid view or changed the API's sign-in")
	}
	testConnectedAppsAction(t, func() (string, error) {
		encoded, err := apps.Forget("https://site.example")
		if strings.Contains(encoded, token) {
			t.Fatal("the service refusal exposed the credential")
		}
		return encoded, err
	}, false, "unavailable")
}

// The required reply fields distinguish a real empty answer from malformed sites or mutation receipts.
func TestSidecarConnectedAppsRefusesMalformedReplies(t *testing.T) {
	malformedId := strings.ReplaceAll(NewId().String(), "-", "x")
	badGrant := fmt.Sprintf(`{"sites":[{"origin":"https://site.example","host":"site.example","port":443,"accept_charge":true,
		"charge":{"grant_id":"%s","visitor_pays":"ask","issue_time":"2026-12-01T02:03:04Z","renew_time":"2026-12-01T02:03:04Z",
		"expire_time":"2027-01-01T02:03:04Z","revoked":false,"month_start":"2026-12-01","month_byte_count":1}}]}`, malformedId)
	for _, encoded := range []string{
		`{}`, `{"sites":[null]}`,
		`{"sites":[{"origin":"https://site.example","host":"site.example","port":443}]}`,
		`{"sites":[{"origin":"https://site.example","host":"site.example","port":443,"accept_charge":true,"charge":{}}]}`,
		badGrant,
	} {
		var result apiChargeGrantsResult
		if err := json.Unmarshal([]byte(encoded), &result); err == nil && result.valid() {
			t.Fatal("a malformed sites reply was accepted")
		}
	}
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return []byte(badGrant), nil })
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool {
		return strings.Contains(state, `"sites":[],"unavailable":[{"part":"sites","code":"unavailable"`)
	})
	for _, encoded := range []string{
		`{"grant_ids":[]}`, `{"grant_ids":[null],"forgotten":true}`,
		fmt.Sprintf(`{"grant_ids":["%s"],"forgotten":true}`, malformedId),
	} {
		api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) { return []byte(encoded), nil })
		testConnectedAppsAction(t, func() (string, error) { return apps.Forget("https://site.example") }, false, "unavailable")
	}
}

// An armed cadence tick is checked again after the last listener has been removed.
func TestSidecarConnectedAppsStopsCadenceAfterLastListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := NewApi(t.Context(), nil, "https://api.connected.example")
		defer api.Close()
		api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
		var reads atomic.Int32
		api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			reads.Add(1)
			return []byte(`{"sites":[]}`), nil
		})
		clock := newTestingForwardClock(time.Now())
		settings := defaultSidecarConnectedAppsSettings()
		apps := newSidecarConnectedAppsWith(t.Context(), nil, func() (string, uint64) { return credentialTestNetworkId, 1 }, settings, clock.After)
		defer apps.close()
		apps.SetApi(api)
		synctest.Wait()
		listener := &testConnectedAppsListener{apps: apps, states: make(chan string, 8)}
		sub := apps.AddListener(listener)
		synctest.Wait()
		clock.Advance(settings.RefreshInterval)
		synctest.Wait()
		before := reads.Load()
		if before != 3 {
			t.Fatalf("the listener's cadence ran %d reads, want 3", before)
		}
		sub.Close()
		apps.AddListener(nil).Close()
		clock.Advance(settings.RefreshInterval)
		synctest.Wait()
		if reads.Load() != before {
			t.Fatal("the view made a read after its last subscription was closed")
		}
	})
}

// A listener whose callback and retirement can be observed independently.
type testConnectedAppsOwnedListener struct {
	changed  func()
	detached func()
}

func (self *testConnectedAppsOwnedListener) OnConnectedAppsChanged() {
	if self.changed != nil {
		self.changed()
	}
}

func (self *testConnectedAppsOwnedListener) ConnectedAppsListenerDetached() {
	self.detached()
}

// Each registration retires once, and its retirement callback can reenter the controller.
func TestSidecarConnectedAppsRetiresEachSubscription(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings := defaultSidecarConnectedAppsSettings()
		settings.RefreshInterval = 0
		apps := newSidecarConnectedApps(t.Context(), nil, nil, settings)
		defer apps.close()
		var detached atomic.Int32
		listener := &testConnectedAppsOwnedListener{detached: func() {
			if _, err := apps.State(); err != nil {
				t.Errorf("reading state on retirement: %v", err)
			}
			detached.Add(1)
		}}
		first, second := apps.AddListener(listener), apps.AddListener(listener)
		first.Close()
		first.Close()
		if detached.Load() != 1 || !apps.listening() {
			t.Fatalf("one subscription closed with %d retirements, listening=%t", detached.Load(), apps.listening())
		}
		reentrant := apps.AddListener(&testConnectedAppsOwnedListener{detached: func() {
			apps.close()
			detached.Add(1)
		}})
		apps.close()
		second.Close()
		reentrant.Close()
		synctest.Wait()
		if detached.Load() != 3 || apps.listening() {
			t.Fatalf("controller closed with %d retirements, listening=%t", detached.Load(), apps.listening())
		}

		rejected := apps.AddListener(listener)
		rejected.Close()
		if detached.Load() != 4 || apps.listening() {
			t.Errorf("rejected subscription left %d retirements, listening=%t", detached.Load(), apps.listening())
		}
	})
}

// A concurrent public Close can return before the first caller tears down the controller.
func TestSidecarConnectedAppsStopsAtConcurrentPublicClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local := newTestSidecarWorld(t).open(t)
		apps := local.ConnectedApps()
		if apps == nil {
			t.Fatal("the local Sidecar returned no controller")
		}
		removing, releaseRemoval := make(chan struct{}), make(chan struct{})
		unblockRemoval := sync.OnceFunc(func() { close(releaseRemoval) })
		defer unblockRemoval()
		local.stateLock.Lock()
		remove := local.removeEventCallback
		local.removeEventCallback = func() {
			close(removing)
			<-releaseRemoval
			remove()
		}
		local.stateLock.Unlock()

		entered, releaseCallback := make(chan struct{}), make(chan struct{})
		detached := make(chan struct{})
		unblockCallback := sync.OnceFunc(func() { close(releaseCallback) })
		defer unblockCallback()
		var calls atomic.Int32
		sub := apps.AddListener(&testConnectedAppsOwnedListener{
			changed: func() {
				if calls.Add(1) == 1 {
					close(entered)
					<-releaseCallback
				}
			},
			detached: func() { close(detached) },
		})
		defer sub.Close()
		awaitTestSidecarCloseValue(t, entered)
		synctest.Wait()
		apps.stateLock.Lock()
		apps.setStateWithLock(apps.scopeWithLock(), testConnectedAppsEmptyList)
		apps.stateLock.Unlock()
		if state, err := apps.State(); err != nil || state != testConnectedAppsEmptyList {
			t.Fatalf("the fixture did not queue its new state: %q, %v", state, err)
		}

		firstReturned, secondReturned := make(chan struct{}), make(chan struct{})
		go func() {
			local.Close()
			close(firstReturned)
		}()
		awaitTestSidecarCloseValue(t, removing)
		go func() {
			local.Close()
			close(secondReturned)
		}()
		awaitTestSidecarCloseValue(t, secondReturned)
		if apps.ctx.Err() != nil {
			t.Fatal("the first closer already canceled the controller")
		}
		if state, err := apps.State(); err != nil || state != sidecarConnectedAppsEmptyState {
			t.Errorf("the closing owner answered %q, %v", state, err)
		}
		testConnectedAppsAction(t, func() (string, error) {
			return apps.Forget("https://site.example")
		}, false, "closed")
		rejected := make(chan struct{})
		late := apps.AddListener(&testConnectedAppsOwnedListener{
			changed:  func() { t.Error("the closing owner delivered to a new listener") },
			detached: func() { close(rejected) },
		})
		defer late.Close()
		select {
		case <-rejected:
		default:
			t.Error("the closing owner admitted a new listener")
		}

		unblockCallback()
		synctest.Wait()
		if calls.Load() != 1 {
			t.Errorf("the closing owner delivered the queued change, total calls %d", calls.Load())
		}
		unblockRemoval()
		awaitTestSidecarCloseValue(t, firstReturned)
		awaitTestSidecarCloseValue(t, detached)
	})
}

// Waiting for the Sidecar owner must not extend the life of a previous account's scope proof.
func TestSidecarConnectedAppsResamplesCredentialAfterOwnerWait(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	owner := &Sidecar{}
	const cached = `{"signed_in":true,"sites":[{"origin":"https://former.example","host":"former.example","port":443,"accept_charge":false}]}`
	apps := &SidecarConnectedApps{
		ctx: ctx, owner: owner, api: api, stateJson: cached,
		network: func() (string, uint64) { return credentialTestNetworkId, 1 },
	}
	apps.stateScope = apps.scopeWithLock()
	if state, err := apps.State(); err != nil || state != cached {
		t.Fatalf("the controller did not return its initial cached state: %q, %v", state, err)
	}
	initialGeneration := api.sessionCredentialGeneration()
	owner.stateLock.Lock()
	releaseOwner := sync.OnceFunc(owner.stateLock.Unlock)
	defer releaseOwner()
	type stateResult struct {
		json string
		err  error
	}
	results := make(chan stateResult, 1)
	go func() {
		state, err := apps.State()
		results <- stateResult{json: state, err: err}
	}()

	// The owner wait follows the scope sample. Observe the actual mutex wait
	// before changing the credential, which has its own lock.
	waitingForOwner := func() bool {
		for stack := range captureGoroutineStacks() {
			if strings.Contains(stack, "(*SidecarConnectedApps).closedWithLock") &&
				strings.Contains(stack, "(*Mutex).lockSlow") &&
				strings.Contains(stack, "TestSidecarConnectedAppsResamplesCredentialAfterOwnerWait.func") {
				return true
			}
		}
		return false
	}
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	probe := time.NewTicker(10 * time.Millisecond)
	defer probe.Stop()
	for !waitingForOwner() {
		select {
		case result := <-results:
			t.Fatalf("the cached-state read bypassed the held owner lock: %q, %v", result.json, result.err)
		case <-wait.Done():
			t.Fatal("the cached-state read did not reach the owner lock after sampling its scope")
		case <-probe.C:
		}
	}

	api.SetByJwt(credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": connect.NewId().String(),
	}))
	if api.sessionCredentialGeneration() <= initialGeneration {
		t.Fatal("installing the replacement account did not advance the same API's credential generation")
	}
	releaseOwner()
	select {
	case result := <-results:
		if result.err != nil || result.json != sidecarConnectedAppsEmptyState {
			t.Errorf("the waiting read returned the former scope: %q, %v", result.json, result.err)
		}
	case <-wait.Done():
		t.Fatal("the cached-state read did not complete after releasing the owner")
	}
}

// Both people can remember this site. Only the sign-in and its grant change.
const testConnectedAppsOrigin = "https://shared.example"

// Represents a remembered site with a current or revoked grant.
func testConnectedAppsMemberSite(grantId *Id, revoked bool) []byte {
	return fmt.Appendf(nil, `{"sites":[{"origin":"https://shared.example","host":"shared.example","port":443,"accept_charge":true,
        "first_sign_in_time":"2026-12-01T02:03:04Z","last_sign_in_time":"2026-12-01T02:03:04Z",
        "charge":{"grant_id":"%s","visitor_pays":"ask","issue_time":"2026-12-01T02:03:04Z",
        "renew_time":"2026-12-01T02:03:04Z","expire_time":"2027-01-01T02:03:04Z","revoked":%t,
        "month_start":"2026-12-01","month_byte_count":42}}]}`, grantId.String(), revoked)
}

// Reads exactly the snapshot the app could use to open a dialog.
func testConnectedAppsConfirmation(t *testing.T, apps *SidecarConnectedApps, memberId string) string {
	t.Helper()
	encoded, err := apps.StateForMember(memberId)
	var state sidecarConnectedAppsState
	if err != nil || json.Unmarshal([]byte(encoded), &state) != nil || !state.SignedIn ||
		len(state.Sites) != 1 || state.Sites[0].Origin != testConnectedAppsOrigin ||
		state.ConfirmationScope == "" || strings.Contains(encoded, memberId) {
		t.Fatal("missing member snapshot or unexpected identity in the displayed sites")
	}
	return state.ConfirmationScope
}

// A new sign-in can see the same site in the same network. A confirmation
// from the old page cannot revoke or forget anything for that new member.
func TestSidecarConnectedAppsActsForDisplayedMember(t *testing.T) {
	t.Run("team", func(t *testing.T) {
		second := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestOtherMemberId)
		testConnectedAppsReplacement(t, second, teamTestOtherMemberId)
	})
	t.Run("personal", func(t *testing.T) {
		second := credentialTestNetworkJwt(t, credentialTestNetworkId)
		testConnectedAppsReplacement(t, second, credentialTestUserId)
	})
}

// Uses the new member's own id in a team and the owner's user id in a personal network.
func testConnectedAppsReplacement(t *testing.T, second string, secondMemberId string) {
	t.Helper()
	ctx, api := newTestApi(t, http.NotFoundHandler())
	first := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	firstGrant, secondGrant := NewId(), NewId()
	var revoked atomic.Bool
	api.setHttpGetRaw(func(_ context.Context, _ string, credential string) ([]byte, error) {
		if credential == first {
			return testConnectedAppsMemberSite(firstGrant, false), nil
		}
		return testConnectedAppsMemberSite(secondGrant, revoked.Load()), nil
	})
	var writes []apiChargeGrantRevokeArgs
	api.setHttpPostRaw(func(_ context.Context, url string, body []byte, credential string) ([]byte, error) {
		if url != api.apiUrl+apiChargeGrantRevokePath || credential != second {
			t.Error("unexpected route or member")
		}
		var args apiChargeGrantRevokeArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		if string(body) != fmt.Sprintf(`{"grant_id":"%s"}`, secondGrant.String()) && string(body) != `{"origin":"https://shared.example"}` {
			t.Error("the submitted request should contain only the grant or site")
		}
		writes = append(writes, args)
		if args.GrantId != nil {
			revoked.Store(true)
		}
		return []byte(`{"grant_ids":[],"forgotten":false}`), nil
	})
	api.SetByJwt(first)
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	legacy := testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, firstGrant.String()) })
	if strings.Contains(legacy, "confirmation_scope") {
		t.Fatal("legacy read changed")
	}
	oldScope := testConnectedAppsConfirmation(t, apps, teamTestMemberId)
	api.SetByJwt(second)
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, secondGrant.String()) })
	oldPage, err := apps.StateForMember(teamTestMemberId)
	if err != nil || !strings.Contains(oldPage, `"code":"wrong_member"`) || strings.Contains(oldPage, testConnectedAppsOrigin) || strings.Contains(oldPage, "confirmation_scope") {
		t.Fatal("the old member could see the replacement account")
	}
	testConnectedAppsAction(t, func() (string, error) {
		return apps.RevokeForMember(teamTestMemberId, oldScope, firstGrant.String())
	}, false, "wrong_member")
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(teamTestMemberId, oldScope, testConnectedAppsOrigin)
	}, false, "wrong_member")
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(secondMemberId, oldScope, testConnectedAppsOrigin)
	}, false, "session_changed")

	scope := testConnectedAppsConfirmation(t, apps, secondMemberId)
	testConnectedAppsAction(t, func() (string, error) {
		return apps.RevokeForMember(secondMemberId, scope, firstGrant.String())
	}, false, "session_changed")
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(secondMemberId, scope, "https://unlisted.example")
	}, false, "session_changed")
	if len(writes) != 0 {
		t.Fatal("a stale confirmation reached the replacement account")
	}
	testConnectedAppsAction(t, func() (string, error) {
		return apps.RevokeForMember(secondMemberId, scope, secondGrant.String())
	}, true, "")
	testAwaitConnectedApps(t, states, func(state string) bool {
		return strings.Contains(state, `"revoked":true`) && !strings.Contains(state, "charge_refreshing")
	})
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(secondMemberId, scope, testConnectedAppsOrigin)
	}, false, "session_changed")
	refreshed := testConnectedAppsConfirmation(t, apps, secondMemberId)
	testConnectedAppsAction(t, func() (string, error) {
		return apps.RevokeForMember(secondMemberId, refreshed, secondGrant.String())
	}, false, "session_changed")
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(secondMemberId, refreshed, testConnectedAppsOrigin)
	}, true, "")
	if len(writes) != 2 || writes[0].GrantId == nil || writes[0].GrantId.Cmp(secondGrant) != 0 ||
		writes[0].Origin != "" || writes[1].GrantId != nil || writes[1].Origin != testConnectedAppsOrigin {
		t.Fatal("the confirmed actions did not send their original grant and site")
	}
}

// A fresh reading of an unchanged list leaves a dialog open. Changing a
// selection invalidates it even when all the displayed bytes are identical.
func TestSidecarConnectedAppsConfirmationScope(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	_, another := newTestApi(t, http.NotFoundHandler())
	token := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	grant := NewId()
	var revoked atomic.Bool
	for _, client := range []*Api{api, another} {
		client.SetByJwt(token)
		client.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			return testConnectedAppsMemberSite(grant, revoked.Load()), nil
		})
		client.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
			t.Error("stale confirmation submitted")
			return nil, context.Canceled
		})
	}
	var enrollment atomic.Uint64
	enrollment.Store(1)
	apps, states := testConnectedAppsWithNetwork(t, ctx, func() (string, uint64) { return credentialTestNetworkId, enrollment.Load() })
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, grant.String()) })
	scope := testConnectedAppsConfirmation(t, apps, teamTestMemberId)
	apps.refresh()
	if testConnectedAppsConfirmation(t, apps, teamTestMemberId) != scope {
		t.Fatal("unchanged refresh invalidated a confirmation")
	}
	replaced := func() {
		t.Helper()
		apps.refresh()
		next := testConnectedAppsConfirmation(t, apps, teamTestMemberId)
		if scope == next {
			t.Fatal("replacement selection retained confirmation scope")
		}
		testConnectedAppsAction(t, func() (string, error) {
			return apps.RevokeForMember(teamTestMemberId, scope, grant.String())
		}, false, "session_changed")
		testConnectedAppsAction(t, func() (string, error) {
			return apps.ForgetForMember(teamTestMemberId, scope, testConnectedAppsOrigin)
		}, false, "session_changed")
		scope = next
	}
	api.SetByJwt("")
	api.SetByJwt(token)
	replaced()
	enrollment.Add(1)
	replaced()
	apps.SetApi(another)
	replaced()

	revoked.Store(true)
	apps.Refresh()
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, `"revoked":true`) })
	if testConnectedAppsConfirmation(t, apps, teamTestMemberId) == scope {
		t.Fatal("a changed site retained the old confirmation scope")
	}
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(teamTestMemberId, scope, testConnectedAppsOrigin)
	}, false, "session_changed")
}

// Empty confirmations must not select the compatibility path. A user claim
// cannot stand in for an explicit team membership, even in the same network.
func TestSidecarConnectedAppsRequiresExpectedMember(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return []byte(`{"sites":[]}`), nil
	})
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
		t.Error("refused action reached the server")
		return nil, context.Canceled
	})
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	apps := newSidecarConnectedApps(ctx, nil, func() (string, uint64) { return credentialTestNetworkId, 1 }, defaultSidecarConnectedAppsSettings())
	t.Cleanup(apps.close)
	apps.SetApi(api)
	grantId := NewId().String()
	const origin = "https://shared.example"
	refused := func(expectedMemberId string, code string) {
		t.Helper()
		page, err := apps.StateForMember(expectedMemberId)
		var state sidecarConnectedAppsState
		if err != nil || json.Unmarshal([]byte(page), &state) != nil || state.SignedIn || state.ConfirmationScope != "" || len(state.Sites) != 0 ||
			len(state.Unavailable) != 1 || state.Unavailable[0].Code != code {
			t.Fatalf("the displayed sites did not refuse with %s", code)
		}
		testConnectedAppsAction(t, func() (string, error) {
			return apps.RevokeForMember(expectedMemberId, "scope", grantId)
		}, false, code)
		testConnectedAppsAction(t, func() (string, error) {
			return apps.ForgetForMember(expectedMemberId, "scope", origin)
		}, false, code)
	}
	badSeparators := strings.ReplaceAll(teamTestMemberId, "-", "_")
	for _, invalid := range []string{"", "bad-id", badSeparators, "00000000-0000-0000-0000-000000000000"} {
		refused(invalid, "request")
	}
	testConnectedAppsAction(t, func() (string, error) {
		return apps.RevokeForMember(teamTestMemberId, "scope", "bad-id")
	}, false, "request")
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(teamTestMemberId, "scope", "")
	}, false, "request")
	testConnectedAppsAction(t, func() (string, error) {
		return apps.RevokeForMember(teamTestMemberId, "", grantId)
	}, false, "request")
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(teamTestMemberId, "", origin)
	}, false, "request")
	refused(credentialTestUserId, "wrong_member")
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	refused(teamTestMemberId, "wrong_member")
	for _, invalid := range []any{"bad-id", badSeparators, "", "00000000-0000-0000-0000-000000000000", nil, false} {
		api.SetByJwt(credentialTestJwt(t, gojwt.MapClaims{
			"network_id": credentialTestNetworkId, "user_id": credentialTestUserId, "member_id": invalid,
		}))
		refused(teamTestMemberId, "wrong_member")
		refused(credentialTestUserId, "wrong_member")
	}
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestMemberId))
	refused(teamTestMemberId, "wrong_network")
	apps.SetApi(nil)
	refused(teamTestMemberId, "credential")
}

// A replacement sign-in during dispatch must not receive the old receipt or
// cause a retry under the new credential.
func TestSidecarConnectedAppsMemberChangesDuringDispatch(t *testing.T) {
	ctx, api := newTestApi(t, http.NotFoundHandler())
	first := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	second := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestOtherMemberId)
	api.SetByJwt(first)
	grant := NewId()
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
		return testConnectedAppsMemberSite(grant, false), nil
	})
	writes := 0
	api.setHttpPostRaw(func(_ context.Context, _ string, _ []byte, credential string) ([]byte, error) {
		writes++
		if credential != first {
			t.Error("dispatched the old decision as the new member")
		}
		api.SetByJwt(second)
		return []byte(`{"grant_ids":[],"forgotten":true}`), nil
	})
	apps, states := testConnectedApps(t, ctx, credentialTestNetworkId)
	apps.SetApi(api)
	testAwaitConnectedApps(t, states, func(state string) bool { return strings.Contains(state, grant.String()) })
	scope := testConnectedAppsConfirmation(t, apps, teamTestMemberId)
	testConnectedAppsAction(t, func() (string, error) {
		return apps.ForgetForMember(teamTestMemberId, scope, testConnectedAppsOrigin)
	}, false, "session_changed")
	if writes != 1 {
		t.Fatalf("got %d posts, want one", writes)
	}
}

// What the server holds of one site that charges, for a page over it. Safe for concurrent use.
type testConnectedAppsServer struct {
	stateLock sync.Mutex
	grantId   *Id
	revoked   bool
	writes    []apiChargeGrantRevokeArgs
	// someone else may read too, and has no sites
	others bool
	// each revoke says that it came, then waits to be answered; nil answers at once
	asked  chan struct{}
	answer chan struct{}
}

func newTestConnectedAppsServer(t *testing.T, api *Api, token string) *testConnectedAppsServer {
	t.Helper()
	self := &testConnectedAppsServer{grantId: NewId()}
	api.setHttpGetRaw(func(_ context.Context, requestUrl string, credential string) ([]byte, error) {
		if requestUrl != api.apiUrl+apiChargeGrantsPath {
			return []byte(`{}`), nil
		}
		if credential != token {
			if !self.others {
				t.Error("the listing used another credential than the person's")
			}
			return []byte(`{"sites":[]}`), nil
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return []byte(fmt.Sprintf(`{"sites":[{"origin":"https://shop.example","host":"shop.example","port":443,
			"first_sign_in_time":"2026-12-01T02:03:04Z","last_sign_in_time":"2026-12-02T02:03:04Z","accept_charge":%t,
			"charge":{"grant_id":"%s","visitor_pays":"ask","issue_time":"2026-12-01T02:03:04Z","renew_time":"2026-12-02T02:03:04Z",
			"expire_time":"2099-01-01T02:03:04Z","revoked":%t,"month_start":"2026-12-01","month_byte_count":42000}}]}`,
			!self.revoked, self.grantId.String(), self.revoked)), nil
	})
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, credential string) ([]byte, error) {
		if requestUrl != api.apiUrl+apiChargeGrantRevokePath || credential != token {
			t.Error("the revoke used another route or credential than the person's")
		}
		if self.asked != nil {
			self.asked <- struct{}{}
			select {
			case <-self.answer:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		var args apiChargeGrantRevokeArgs
		if err := json.Unmarshal(body, &args); err != nil {
			return nil, err
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.writes, self.revoked = append(self.writes, args), true
		return []byte(fmt.Sprintf(`{"grant_ids":["%s"],"forgotten":false}`, self.grantId.String())), nil
	})
	return self
}

// Follows the page until its snapshot is as the test expects.
func testConnectedAppsPage(t *testing.T, controller *SidecarConnectedAppsViewController) (until func(what string, match func(*SidecarConnectedAppsSnapshot) bool) *SidecarConnectedAppsSnapshot) {
	t.Helper()
	changed := make(chan struct{}, 1)
	sub := controller.AddListener(testConnectedAppsViewListener(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(sub.Close)
	t.Cleanup(controller.Close)
	controller.Start()
	return func(what string, match func(*SidecarConnectedAppsSnapshot) bool) *SidecarConnectedAppsSnapshot {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
		defer cancel()
		for {
			if snapshot := controller.GetSnapshot(); match(snapshot) {
				return snapshot
			}
			select {
			case <-changed:
			case <-ctx.Done():
				snapshot := controller.GetSnapshot()
				t.Fatalf("%s: the page has read %+v, %d rows and change %+v", what, snapshot.Read, snapshot.Rows.Len(), snapshot.Change)
			}
		}
	}
}

// The site of server is shown with its charge, and its charge is stopped once.
func testConnectedAppsRevokes(t *testing.T, controller *SidecarConnectedAppsViewController,
	until func(string, func(*SidecarConnectedAppsSnapshot) bool) *SidecarConnectedAppsSnapshot, server *testConnectedAppsServer) {
	t.Helper()
	snapshot := until("open", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Rows.Len() == 1 })
	if row := snapshot.Rows.Get(0); row.Address != "shop.example" || !row.Paying || !row.CanRevoke || row.ByteCount != 42000 {
		t.Fatalf("the site reads %+v", row)
	}
	controller.OpenSite("https://shop.example")
	controller.OpenChange(SidecarConnectedAppsRevoke)
	change := until("ask", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Change != nil }).Change
	controller.ConfirmChange(change.Id)
	until("revoke", func(snapshot *SidecarConnectedAppsSnapshot) bool {
		return snapshot.Change != nil && snapshot.Change.StateId == SidecarConnectedAppsDone && snapshot.Site != nil && !snapshot.Site.Paying
	})
	server.stateLock.Lock()
	defer server.stateLock.Unlock()
	if len(server.writes) != 1 || server.writes[0].GrantId == nil || server.writes[0].GrantId.Cmp(server.grantId) != 0 {
		t.Fatalf("the server was asked %+v", server.writes)
	}
}

// A person whose device runs no Sidecar sees the sites and stops one's charge with their sign-in alone. The page ends
// with that sign-in.
func TestSidecarConnectedAppsOpensWithoutASidecar(t *testing.T) {
	_, api := newTestApi(t, http.NotFoundHandler())
	token := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(token)
	installTestDeviceByJwt(t, api, nil, credentialTestClientJwt(t, credentialTestNetworkId, "no-sidecar"), nil)
	server := newTestConnectedAppsServer(t, api, token)

	controller := NewSidecarConnectedAppsViewController(api)
	until := testConnectedAppsPage(t, controller)
	testConnectedAppsRevokes(t, controller, until, server)

	api.SetByJwt("")
	until("sign out", func(snapshot *SidecarConnectedAppsSnapshot) bool {
		return snapshot.Rows.Len() == 0 && snapshot.Site == nil && snapshot.Read.ErrorId == SidecarViewNotReady
	})
	none := NewSidecarConnectedAppsViewController(nil)
	defer none.Close()
	if snapshot := none.GetSnapshot(); snapshot.Rows.Len() != 0 || snapshot.Read.ErrorId != SidecarViewNotReady {
		t.Fatalf("with no sign-in at all it reads %+v", snapshot.Read)
	}
}

// What the person confirmed is still made where they leave the page before its answer.
func TestSidecarConnectedAppsRevokeOutlivesItsPage(t *testing.T) {
	_, api := newTestApi(t, http.NotFoundHandler())
	token := credentialTestNetworkJwt(t, credentialTestNetworkId)
	api.SetByJwt(token)
	server := newTestConnectedAppsServer(t, api, token)
	server.asked, server.answer = make(chan struct{}, 1), make(chan struct{})

	controller := NewSidecarConnectedAppsViewController(api)
	until := testConnectedAppsPage(t, controller)
	until("open", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Rows.Len() == 1 })
	controller.OpenSite("https://shop.example")
	controller.OpenChange(SidecarConnectedAppsRevoke)
	change := until("ask", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Change != nil }).Change
	controller.ConfirmChange(change.Id)
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-server.asked:
	case <-ctx.Done():
		t.Fatal("the revoke was not sent")
	}
	controller.Close()
	// long enough for a close that ends the page's requests to reach this one
	time.Sleep(100 * time.Millisecond)
	select {
	case server.answer <- struct{}{}:
	case <-ctx.Done():
		t.Fatal("the revoke ended with its page")
	}
	for {
		server.stateLock.Lock()
		revoked, count := server.revoked, len(server.writes)
		server.stateLock.Unlock()
		if revoked && count == 1 {
			return
		}
		if ctx.Err() != nil {
			t.Fatalf("revoked=%t after %d requests", revoked, count)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The person signs out, or someone else signs in, while a stop is confirmed or on its way: it is made with the sign-in of
// the person who confirmed it or not at all, and once. newTestConnectedAppsServer checks the sign-in of each request.
func TestSidecarConnectedAppsRevokeKeepsToThePersonWhoConfirmed(t *testing.T) {
	first := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	for _, next := range []struct{ name, token string }{
		{"signed out", ""},
		{"another member", teamTestNetworkJwt(t, credentialTestNetworkId, teamTestOtherMemberId)},
		{"another network", teamTestNetworkJwt(t, credentialTestOtherNetworkId, teamTestOtherMemberId)},
	} {
		for _, sent := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, sent=%t", next.name, sent), func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
				defer cancel()
				_, api := newTestApi(t, http.NotFoundHandler())
				api.SetByJwt(first)
				server := newTestConnectedAppsServer(t, api, first)
				server.others = true
				server.asked, server.answer = make(chan struct{}, 4), make(chan struct{})

				controller := NewSidecarConnectedAppsViewController(api)
				until := testConnectedAppsPage(t, controller)
				until("open", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Rows.Len() == 1 })
				controller.OpenSite("https://shop.example")
				controller.OpenChange(SidecarConnectedAppsRevoke)
				change := until("ask", func(snapshot *SidecarConnectedAppsSnapshot) bool { return snapshot.Change != nil }).Change
				if sent {
					controller.ConfirmChange(change.Id)
					select {
					case <-server.asked:
					case <-ctx.Done():
						t.Fatal("the revoke was not sent")
					}
				}
				api.SetByJwt(next.token)
				if !sent {
					controller.ConfirmChange(change.Id)
				}
				until("the person left", func(snapshot *SidecarConnectedAppsSnapshot) bool {
					return snapshot.Rows.Len() == 0 && snapshot.Site == nil && snapshot.Change == nil && snapshot.Read.ErrorId == SidecarViewNotReady
				})
				if sent {
					select {
					case server.answer <- struct{}{}:
					case <-ctx.Done():
						t.Fatal("the revoke was not answered")
					}
				}
				// long enough for a request that is made again, or for the one that must not be made at all
				time.Sleep(200 * time.Millisecond)
				server.stateLock.Lock()
				defer server.stateLock.Unlock()
				if expected := map[bool]int{true: 1}[sent]; len(server.writes) != expected || len(server.asked) != 0 {
					t.Fatalf("%d revokes made and %d more asked for, want %d in all", len(server.writes), len(server.asked), expected)
				}
			})
		}
	}
}
