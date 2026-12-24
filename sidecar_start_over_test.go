//go:build !ios_extension && !js

package sdk

// StartOverAsNewDevice end to end on a local Sidecar (QD-1764): a phone enrolls through EnrollWithDevice, its network's
// keychain wrap is lost, and the bound call starts it over. The answer names the old device, the state listeners read
// unenrolled with no reason, the old sealed files wait beside the live tree, and the next EnrollWithDevice enrolls a
// new device of the same network, beside which they stay until the network lets it in (sidecar_start_over_back_test.go). A restart between the two still finds the network, and a
// phone that lost its whole key store starts over the same way. The call is refused, changing no file, when nothing was
// lost, while the store is locked, once closed, and on the remote backend. Two local servers stand in for api, and the
// platform is a closed loopback port, so nothing leaves the machine.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/sidecar"
)

// A phone's app for a start over: its state directory and key store, the core's api, which binds whatever generation
// the binding names, and the device's api, which mints a new child of the device's client at each enrollment.
type testStartOverWorld struct {
	*testSidecarWorld
	coreUrl   string
	deviceApi *Api
	ctx       context.Context

	stateLock sync.Mutex
	children  []sidecar.Id
}

func newTestStartOverWorld(t *testing.T) *testStartOverWorld {
	t.Helper()
	world := &testStartOverWorld{testSidecarWorld: newTestSidecarWorld(t)}
	core := httptest.NewServer(newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/sidecar/bind":
			var args struct{ Binding []byte }
			if err := json.Unmarshal(request.body, &args); err == nil {
				if binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding); err == nil {
					return http.StatusOK, map[string]int64{"generation": binding.Generation}
				}
			}
			return http.StatusBadRequest, nil
		case "/sidecar/push-token", "/network/remove-client":
			return http.StatusOK, map[string]any{}
		}
		return http.StatusNotFound, nil
	}))
	t.Cleanup(core.Close)
	world.coreUrl = core.URL
	deviceToken := dpopTestClientToken(t)
	device := newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			if request.authorization != "Bearer "+deviceToken || !testSidecarMintHasDeviceParent(request) {
				return http.StatusBadRequest, nil
			}
			child := sidecar.NewId()
			world.stateLock.Lock()
			world.children = append(world.children, child)
			world.stateLock.Unlock()
			token := testSidecarChildToken(t, credentialTestNetworkId, child.String(), 0)
			return http.StatusOK, map[string]any{"by_client_jwt": token, "client_id": child.String(), "admin_refused": true, "strict_exp": true}
		case "/auth/refresh":
			return http.StatusOK, map[string]string{"by_jwt": request.authorization[len("Bearer "):]}
		}
		return http.StatusNotFound, nil
	})
	world.ctx, world.deviceApi = newTestApi(t, device)
	world.deviceApi.SetByJwt(deviceToken)
	state := NewAsyncLocalState(t.TempDir())
	t.Cleanup(state.Close)
	world.space.asyncLocalState = state
	// the person whose device client that is
	world.signIn(t, credentialTestUserId)
	return world
}

// A local Sidecar on the world's state directory, reaching the world's core api, whose host finds no readable network
// credential.
func (self *testStartOverWorld) openPhone(t *testing.T) *Sidecar {
	t.Helper()
	return self.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.ApiUrl = self.coreUrl
			settings.PlatformUrl = "wss://127.0.0.1:1"
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
}

// Enrolls local through the bound EnrollWithDevice and answers its sidecar_id, which the core now holds.
func (self *testStartOverWorld) enroll(t *testing.T, local *Sidecar) string {
	t.Helper()
	callback, results := testSidecarResultCallback()
	local.EnrollWithDevice(&testSidecarEnrollmentDevice{api: self.deviceApi}, callback)
	result := self.await(t, results, "the enrollment")
	if !result.Ok || result.Value == "" {
		t.Fatalf("the enrollment: %+v", result)
	}
	if identity := local.Core().Identity(); identity == nil || identity.SidecarId.String() != result.Value ||
		identity.NetworkId.String() != credentialTestNetworkId {
		t.Fatalf("the identity %+v for %s", identity, result.Value)
	}
	if sidecarId := local.GetSidecarId(); sidecarId == nil || sidecarId.String() != result.Value {
		t.Fatalf("GetSidecarId %v for %s", sidecarId, result.Value)
	}
	return result.Value
}

func testStartOverId(text string) sidecar.Id {
	id, _ := sidecar.ParseId(text)
	return id
}

// The app is signed in as memberId, "" for a sign-in that names nobody.
func (self *testStartOverWorld) signIn(t *testing.T, memberId string) {
	t.Helper()
	signInTestSidecarWorld(t, self.testSidecarWorld, testStartOverId(credentialTestNetworkId), memberId)
}

// Calls the bound StartOverAsNewDevice and answers its one result.
func (self *testStartOverWorld) startOver(t *testing.T, local *Sidecar) *SidecarResult {
	t.Helper()
	callback, results := testSidecarResultCallback()
	local.StartOverAsNewDevice(callback)
	return self.await(t, results, "the start over")
}

func (self *testStartOverWorld) await(t *testing.T, results chan *SidecarResult, what string) *SidecarResult {
	t.Helper()
	select {
	case result := <-results:
		return result
	case <-self.ctx.Done():
		t.Fatalf("%s did not answer", what)
	case <-time.After(testSidecarTimeout):
		t.Fatalf("%s did not answer", what)
	}
	return nil
}

// The network's keychain wrap on disk, which a phone loses when its key store forgets the network's key.
func (self *testStartOverWorld) keychainWrapPath() string {
	return filepath.Join(self.stateDir, "net", credentialTestNetworkId, "keychain.wrap")
}

// Where the core keeps the old device's sealed files until the network lets the new device in.
func (self *testStartOverWorld) retainedPath(oldSidecarId string) string {
	return filepath.Join(self.stateDir, "retained-net", credentialTestNetworkId, oldSidecarId)
}

// A phone enrolled once, closed, its network's keychain wrap lost and reopened: Unenrolled(keystore_lost). Answers
// the reopened Sidecar and the old device's sidecar_id.
func (self *testStartOverWorld) lose(t *testing.T) (*Sidecar, string) {
	t.Helper()
	first := self.openPhone(t)
	awaitTestSidecarState(t, first, sidecar.SidecarStateUnenrolled, "")
	oldSidecarId := self.enroll(t, first)
	self.close(t, first)
	if _, err := os.Stat(self.keychainWrapPath()); err != nil {
		t.Fatalf("the enrolled network has no keychain wrap at the expected path: %v", err)
	}
	if err := os.Remove(self.keychainWrapPath()); err != nil {
		t.Fatal(err)
	}
	lost := self.openPhone(t)
	awaitTestSidecarState(t, lost, sidecar.SidecarStateUnenrolled, sidecar.SidecarReasonKeystoreLost)
	if sidecarId := lost.GetSidecarId(); sidecarId != nil {
		t.Fatalf("a lost keychain still names %s", sidecarId)
	}
	return lost, oldSidecarId
}

// Fails unless local reads unenrolled with no reason and names no device, with the network waiting for its new device
// and the old device's files retained.
func (self *testStartOverWorld) requireWaiting(t *testing.T, local *Sidecar, oldSidecarId string) {
	t.Helper()
	if state, reason := local.GetState(), local.GetStateReason(); state != string(sidecar.SidecarStateUnenrolled) || reason != "" {
		t.Fatalf("the state after the start over: %s %q", state, reason)
	}
	if sidecarId := local.GetSidecarId(); sidecarId != nil {
		t.Fatalf("a started-over phone still names %s", sidecarId)
	}
	pending := local.instance.PendingStartOverNetworks()
	if len(pending) != 1 || pending[0].NetworkId.String() != credentialTestNetworkId || pending[0].OldSidecarId.String() != oldSidecarId {
		t.Fatalf("the networks waiting for a new device: %+v", pending)
	}
	if _, err := os.Stat(self.retainedPath(oldSidecarId)); err != nil {
		t.Fatalf("the old device's sealed files are not retained: %v", err)
	}
}

// Enrolls local as the network's new device and fails unless it is a new device, with the old one's files still kept.
func (self *testStartOverWorld) requireNewDevice(t *testing.T, local *Sidecar, oldSidecarId string) {
	t.Helper()
	newSidecarId := self.enroll(t, local)
	if newSidecarId == oldSidecarId {
		t.Fatal("the new enrollment kept the old device's sidecar_id")
	}
	// the core adopts the identity a moment after the enrollment answers
	awaitTestSidecarStateMoved(t, local, sidecar.SidecarStateUnenrolled)
	if state := local.GetState(); state != string(sidecar.SidecarStateOffline) && state != string(sidecar.SidecarStateOnline) {
		t.Fatalf("the state after the new enrollment: %s %q", state, local.GetStateReason())
	}
	if pending := local.instance.PendingStartOverNetworks(); len(pending) != 0 {
		t.Fatalf("a network still waits after its new enrollment: %+v", pending)
	}
	if _, err := os.Stat(self.retainedPath(oldSidecarId)); err != nil {
		t.Fatalf("the old device's sealed files went before anybody let the new one in: %v", err)
	}
	if _, err := os.Stat(self.keychainWrapPath()); err != nil {
		t.Fatalf("the new device has no keychain wrap: %v", err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.children) != 2 || self.children[0] == self.children[1] {
		t.Fatalf("the device minted %d children", len(self.children))
	}
}

// The lost network starts over through the bound call, the listeners hear unenrolled with no reason, and the same
// Sidecar's EnrollWithDevice enrolls a new device of the same network.
func TestSidecarStartOverAsNewDeviceThenEnrollsANewDevice(t *testing.T) {
	world := newTestStartOverWorld(t)
	local, oldSidecarId := world.lose(t)
	listener := &testSidecarListener{events: make(chan *SidecarEvent, 64)}
	sub := local.AddEventListener(listener)
	defer sub.Close()

	result := world.startOver(t, local)
	if !result.Ok || result.Value != oldSidecarId || result.Code != "" {
		t.Fatalf("the start over: %+v, the old device %s", result, oldSidecarId)
	}
	world.requireWaiting(t, local, oldSidecarId)
	deadline := time.After(testSidecarTimeout)
	for heard := false; !heard; {
		select {
		case event := <-listener.events:
			heard = event.Kind == "state" && event.State == string(sidecar.SidecarStateUnenrolled) && event.Reason == ""
		case <-deadline:
			t.Fatal("no listener heard unenrolled with no reason")
		}
	}
	// a second confirmation finds nothing lost: the network already waits for its new device
	if again := world.startOver(t, local); again.Ok || again.Code != SidecarCodeStartOverNothingLost {
		t.Fatalf("a second start over: %+v", again)
	}

	world.requireNewDevice(t, local, oldSidecarId)
}

// A lost sidecar is started over for its own person alone, and so is its new device enrolled.
func TestSidecarStartOverAsNewDeviceIsForThePersonSignedIn(t *testing.T) {
	world := newTestStartOverWorld(t)
	local, oldSidecarId := world.lose(t)
	for _, memberId := range []string{sidecar.NewId().String(), ""} {
		world.signIn(t, memberId)
		requireTestStartOverRefused(t, world, local, SidecarErrorOtherMember)
	}
	world.signIn(t, credentialTestUserId)
	if result := world.startOver(t, local); !result.Ok || result.Value != oldSidecarId {
		t.Fatalf("its own person's start over: %+v", result)
	}

	own := world.deviceApi
	_, world.deviceApi = newTestApi(t, newTestSessionServer(func(request testSessionRequest) (int, any) {
		t.Errorf("%s was asked for another member", request.path)
		return http.StatusNotFound, nil
	}))
	world.deviceApi.SetByJwt(credentialTestJwt(t, gojwt.MapClaims{
		"network_id": credentialTestNetworkId, "user_id": sidecar.NewId().String(), "client_id": sidecar.NewId().String(),
		"device_id": credentialTestDeviceId,
	}))
	before := world.startOverFiles(t)
	if _, err := local.enrollWithDeviceApi(t.Context(), world.deviceApi); !errors.Is(err, sidecar.ErrSidecarOtherMember) {
		t.Fatalf("another member's enrollment answered %v", err)
	}
	requireSameTestStateFiles(t, before, world.startOverFiles(t))
	world.requireWaiting(t, local, oldSidecarId)

	world.deviceApi = own
	world.requireNewDevice(t, local, oldSidecarId)
}

// The core asks for the client beside the person, and takes a client of no other sign-in.
func TestSidecarSignedInPersonHoldsItsOwnClient(t *testing.T) {
	world := newTestStartOverWorld(t)
	state := world.space.GetAsyncLocalState().GetLocalState()
	for _, c := range []struct {
		networkId string
		clientId  string
	}{
		{networkId: credentialTestNetworkId, clientId: credentialTestClientId},
		{networkId: sidecar.NewId().String()},
	} {
		if err := state.SetByClientJwt(credentialTestJwt(t, gojwt.MapClaims{
			"network_id": c.networkId, "user_id": credentialTestUserId, "client_id": credentialTestClientId, "device_id": credentialTestDeviceId,
		})); err != nil {
			t.Fatal(err)
		}
		networkId, signIn := sidecarSignedInPerson(world.space)
		want := sidecar.SidecarSignIn{MemberId: testStartOverId(credentialTestUserId)}
		if c.clientId != "" {
			want.ClientId = testStartOverId(c.clientId)
		}
		if networkId.String() != credentialTestNetworkId || signIn != want {
			t.Errorf("signed in as %+v of %s, not %+v", signIn, networkId, want)
		}
	}
}

// An app closed between the confirmation and the new enrollment reopens on the network that waits for its new device,
// whose enrollment then commits.
func TestSidecarStartOverAsNewDeviceSurvivesARestartBeforeEnrolling(t *testing.T) {
	world := newTestStartOverWorld(t)
	local, oldSidecarId := world.lose(t)
	if result := world.startOver(t, local); !result.Ok || result.Value != oldSidecarId {
		t.Fatalf("the start over: %+v", result)
	}
	world.close(t, local)

	reopened := world.openPhone(t)
	awaitTestSidecarState(t, reopened, sidecar.SidecarStateUnenrolled, "")
	world.requireWaiting(t, reopened, oldSidecarId)
	world.requireNewDevice(t, reopened, oldSidecarId)
}

// The usual loss on a phone is the whole key store's, with the network's keychain.wrap still there: the same call answers
// it, for its own person alone, and the new device opens after a restart.
func TestSidecarStartOverAsNewDeviceWhereTheKeyStoreIsLost(t *testing.T) {
	world := newTestStartOverWorld(t)
	first := world.openPhone(t)
	awaitTestSidecarState(t, first, sidecar.SidecarStateUnenrolled, "")
	oldSidecarId := world.enroll(t, first)
	world.close(t, first)
	world.keyStore.lose()
	local := world.openPhone(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, sidecar.SidecarReasonKeystoreLost)
	world.signIn(t, sidecar.NewId().String())
	requireTestStartOverRefused(t, world, local, SidecarErrorOtherMember)
	world.signIn(t, credentialTestUserId)

	if result := world.startOver(t, local); !result.Ok || result.Value != oldSidecarId || result.Code != "" {
		t.Fatalf("the start over: %+v, the old device %s", result, oldSidecarId)
	}
	world.requireWaiting(t, local, oldSidecarId)
	world.requireNewDevice(t, local, oldSidecarId)
	newSidecarId := local.GetSidecarId().String()
	world.close(t, local)
	reopened := world.openPhone(t)
	awaitSidecarId := time.Now().Add(testSidecarTimeout)
	for reopened.GetSidecarId() == nil && time.Now().Before(awaitSidecarId) {
		time.Sleep(10 * time.Millisecond)
	}
	if sidecarId := reopened.GetSidecarId(); sidecarId == nil || sidecarId.String() != newSidecarId {
		t.Fatalf("after a restart the phone names %v, not %s", sidecarId, newSidecarId)
	}
}

// With nothing lost the call is refused and changes no file: a phone never enrolled, an enrolled phone whose keychain
// opens and one whose key store is locked. A closed Sidecar refuses before reaching the core.
func TestSidecarStartOverAsNewDeviceRefusedWhenNothingIsLost(t *testing.T) {
	world := newTestStartOverWorld(t)
	local := world.openPhone(t)
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	requireTestStartOverRefused(t, world, local, SidecarCodeStartOverNothingLost)

	world.enroll(t, local)
	requireTestStartOverRefused(t, world, local, SidecarCodeStartOverNothingLost)
	if local.GetSidecarId() == nil {
		t.Fatal("a refused start over dropped the identity")
	}
	world.close(t, local)

	world.keyStore.setMode(testKeyStoreLocked)
	locked := world.openPhone(t)
	awaitTestSidecarState(t, locked, sidecar.SidecarStateLocked, "")
	requireTestStartOverRefused(t, world, locked, SidecarCodeStartOverLocked)
	world.close(t, locked)
	world.keyStore.setMode(testKeyStoreWorking)

	if result := world.startOver(t, locked); result.Ok || result.Code != SidecarCodeStartOverNotReady {
		t.Fatalf("a closed Sidecar's start over: %+v", result)
	}
}

// The state files a start over would move or write. A running enrolled generation writes its keychain's records as its
// token refreshes, through the backend's tmp directory, so keychain.ur is held to being there and those are left out.
func (self *testStartOverWorld) startOverFiles(t *testing.T) map[string][]byte {
	t.Helper()
	files := self.stateFiles(t)
	for name := range files {
		switch {
		case strings.HasPrefix(name, "tmp"+string(filepath.Separator)):
			delete(files, name)
		case filepath.Base(name) == "keychain.ur":
			files[name] = nil
		}
	}
	return files
}

// Fails unless the bound call refuses with code and leaves the state directory as it was.
func requireTestStartOverRefused(t *testing.T, world *testStartOverWorld, local *Sidecar, code string) {
	t.Helper()
	before := world.startOverFiles(t)
	result := world.startOver(t, local)
	if result.Ok || result.Value != "" || result.Code != code || result.Message == "" {
		t.Fatalf("the start over answered %+v, not %s", result, code)
	}
	requireSameTestStateFiles(t, before, world.startOverFiles(t))
	if pending := local.instance.PendingStartOverNetworks(); len(pending) != 0 {
		t.Fatalf("a refused start over left a network waiting: %+v", pending)
	}
}

type testSidecarStartOverRemote struct {
	sidecarBackend
	calls atomic.Int64
}

func (self *testSidecarStartOverRemote) call(context.Context, string, any, bool, any) error {
	self.calls.Add(1)
	return errors.New("a start over must not reach control mode")
}

// While nobody is signed in the daemon hears nothing.
func TestSidecarStartOverOverADaemonNeedsAPerson(t *testing.T) {
	remote := &testSidecarStartOverRemote{}
	app := &Sidecar{ctx: t.Context(), remote: remote}
	callback, results := testSidecarResultCallback()
	app.StartOverAsNewDevice(callback)
	var result *SidecarResult
	select {
	case result = <-results:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the start over did not answer")
	}
	if result.Ok || result.Value != "" || result.Code != SidecarCodeStartOverNotReady {
		t.Fatalf("the remote start over: %+v", result)
	}
	if calls := remote.calls.Load(); calls != 0 {
		t.Fatalf("the remote start over made %d control calls", calls)
	}
}

// Each of the core's refusals has its code, a wrapped one included, and an answer with neither result nor error is
// not a success.
func TestSidecarStartOverResultCodes(t *testing.T) {
	for _, test := range []struct {
		err  error
		code string
	}{
		{sidecar.ErrSidecarStartOverNothingLost, SidecarCodeStartOverNothingLost},
		{sidecar.ErrSidecarStoreLocked, SidecarCodeStartOverLocked},
		{sidecar.ErrSidecarStoreFailed, SidecarCodeStartOverStoreFailed},
		{sidecar.ErrSidecarRevoked, SidecarCodeStartOverRevoked},
		{sidecar.ErrSidecarActMode, SidecarCodeStartOverRefused},
		{sidecar.ErrDaemonMethodPersonOnly, SidecarCodeStartOverRefused},
		{fmt.Errorf("start over: %w", sidecar.ErrSidecarOtherMember), SidecarErrorOtherMember},
		{sidecar.ErrSidecarClosed, SidecarCodeStartOverNotReady},
		{fmt.Errorf("moving the network: %w", sidecar.ErrSidecarRevoked), SidecarCodeStartOverRevoked},
		{context.Canceled, SidecarCodeStartOverRetry},
		{nil, SidecarCodeStartOverRetry},
	} {
		result := sidecarStartOverResultOf(nil, test.err)
		if result.Ok || result.Value != "" || result.Code != test.code || result.Message == "" {
			t.Errorf("%v answered %+v, not %s", test.err, result, test.code)
		}
	}
	oldSidecarId := sidecar.NewId()
	result := sidecarStartOverResultOf(&sidecar.SidecarStartOverResult{NetworkId: sidecar.NewId(), OldSidecarId: oldSidecarId}, nil)
	if !result.Ok || result.Value != oldSidecarId.String() || result.Code != "" {
		t.Fatalf("a start over answered %+v", result)
	}
}
