//go:build !ios_extension && !js

package sdk

// The storage component on every host (QD-1887): only an app's own build links storage engines, yet the core's storage component
// asks api for the network's limits at each generation and each LimitsRefreshInterval, so an app learns its tier as a
// daemon does: Pro reads hosted with the store in use known, so T56's history may leave the device, and Community's
// island turns D-PROTO-25's restricted sessions on while no store opens here. The api is in process; the clock is
// real time but for the refresh waits, which the test releases. A phone's store that opens late is here too, since the
// mode it opens by is one of these limits. An app's own island, on the engines this sdk hands the core, is
// sidecar_storage_engines_test.go's. Synthetic values only.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
)

// A refresh interval no other wait of the core uses.
const testStorageLimitsInterval = 7*time.Hour + 13*time.Minute + 17*time.Second

// Real time, except that each wait of the refresh interval fires only when the test releases it, oldest first.
type testStorageLimitsClock struct {
	sidecar.RealClock
	armed *sidecar.MonitorValue[int]

	stateLock sync.Mutex
	waits     []chan time.Time
}

func (self *testStorageLimitsClock) After(timeout time.Duration) <-chan time.Time {
	if timeout != testStorageLimitsInterval {
		return self.RealClock.After(timeout)
	}
	fire := make(chan time.Time, 1)
	self.stateLock.Lock()
	self.waits = append(self.waits, fire)
	self.stateLock.Unlock()
	self.armed.Update(func(count int) int { return count + 1 })
	return fire
}

// Waits until count refresh waits were armed: the core kept count answers and ran what follows each.
func (self *testStorageLimitsClock) awaitArmed(t *testing.T, count int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	for {
		armed, changed := self.armed.Get()
		if count <= armed {
			return
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatalf("%d limits refresh waits armed, want %d", armed, count)
		}
	}
}

// Fires the oldest refresh wait still armed.
func (self *testStorageLimitsClock) release(t *testing.T) {
	t.Helper()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.waits) == 0 {
		t.Fatal("no limits refresh wait is armed")
	}
	self.waits[0] <- self.Now()
	self.waits = self.waits[1:]
}

// A platform whose generations run on a connect client that makes no contract and never connects, and whose api is
// the test's handler in process.
type testStorageLimitsPlatform struct {
	api http.Handler
}

func (self testStorageLimitsPlatform) OpenClient(ctx context.Context, args *sidecar.SidecarPlatformClientArgs) (*sidecar.SidecarPlatformClient, error) {
	client := connect.NewClient(ctx, args.ClientId, connect.NewNoContractClientOob(), args.ClientSettings)
	args.ApplyProvide(client)
	unchanged := make(chan struct{})
	return &sidecar.SidecarPlatformClient{
		Client:       client,
		SetAuth:      func(*connect.ClientAuth) {},
		Connected:    func() (bool, <-chan struct{}) { return false, unchanged },
		CloseAndWait: client.CloseAndWait,
	}, nil
}

func (self testStorageLimitsPlatform) ApiTransport() http.RoundTripper {
	return self
}

// Serves the request through the test's handler, a GET's absent body read as empty, as a server reads it.
func (self testStorageLimitsPlatform) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body == nil {
		request = request.Clone(request.Context())
		request.Body = http.NoBody
	}
	defer request.Body.Close()
	reply := httptest.NewRecorder()
	self.api.ServeHTTP(reply, request)
	return reply.Result(), nil
}

// The api of one device's child: its bind, and the limits of the tier that tier answers.
func newTestStorageLimitsApi(networkId sidecar.Id, childId sidecar.Id, childToken string, tier func() string) http.Handler {
	api := http.NewServeMux()
	api.Handle("POST /sidecar/bind", newTestSessionServer(func(request testSessionRequest) (int, any) {
		if request.authorization != "Bearer "+childToken {
			return http.StatusUnauthorized, nil
		}
		var args struct {
			Binding []byte `json:"binding"`
		}
		if err := json.Unmarshal(request.body, &args); err != nil {
			return http.StatusBadRequest, nil
		}
		binding, err := sidecar.VerifySidecarIdentityBinding(args.Binding)
		if err != nil || binding == nil || binding.NetworkId != networkId || binding.ClientId != childId {
			return http.StatusBadRequest, nil
		}
		return http.StatusOK, map[string]int64{"generation": binding.Generation}
	}))
	api.Handle("GET /sidecar/limits", newTestSessionServer(func(request testSessionRequest) (int, any) {
		if request.authorization != "Bearer "+childToken {
			return http.StatusUnauthorized, nil
		}
		return http.StatusOK, &sidecar.QuotaLimits{Tier: tier(), Limits: map[string]int64{}}
	}))
	return api
}

// A local Sidecar, composed as an app's with its storage engines taken away, enrolls; its generation asks api for the limits on
// the child's token and keeps the tier.
func TestSdkLocalSidecarWithNoEnginesLearnsItsStorageTier(t *testing.T) {
	networkId, parentId, childId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	childToken := testSidecarChildToken(t, networkId.String(), childId.String(), 0)
	clock := &testStorageLimitsClock{armed: sidecar.NewMonitorValue(0)}
	var tierLock sync.Mutex
	tier := "pro"
	asks := 0
	api := newTestStorageLimitsApi(networkId, childId, childToken, func() string {
		tierLock.Lock()
		defer tierLock.Unlock()
		asks += 1
		return tier
	})
	engines := false
	local := newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Connect.Platform = testStorageLimitsPlatform{api: api}
			settings.Clock = clock
			settings.Storage.Device.LimitsRefreshInterval = testStorageLimitsInterval
			engines = settings.Connect.StorageEngines != nil
			settings.Connect.StorageEngines = nil
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	if linked := sidecarAppStorageEngines != nil; engines != linked {
		t.Fatalf("the core has storage engines: %t, and this build links them: %t", engines, linked)
	}
	awaitTestSidecarState(t, local, sidecar.SidecarStateUnenrolled, "")
	core := local.Core()
	if mode := core.PairedBridgeStorageMode(); mode != "" {
		t.Fatalf("an unenrolled app reads the storage mode %q", mode)
	}
	if err := core.Enroll(t.Context(), &sidecar.SidecarEnrollCredential{
		ParentClientId: parentId,
		MintChild: func(context.Context, []byte) (*sidecar.SidecarAuthClientResult, error) {
			return &sidecar.SidecarAuthClientResult{
				ByClientJwt: childToken, ClientId: childId, AdminRefused: true, StrictExp: true,
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}

	// the first generation's ask: Pro, hosted, and the store in use known
	clock.awaitArmed(t, 1)
	if limits, ok := core.StorageLimits(); !ok || limits.Tier != "pro" {
		t.Fatalf("the app kept limits %+v, %t", limits, ok)
	}
	if mode := core.PairedBridgeStorageMode(); mode != sidecar.StorageModeHosted {
		t.Fatalf("Pro reads %q on an app", mode)
	}
	if ref := core.CurrentStore().Ref(); ref.Mode != sidecar.StorageModeHosted {
		t.Fatalf("the app's store in use is %q on Pro", ref.Mode)
	}
	if core.RestrictedSessions() {
		t.Fatal("restricted sessions are on for Pro")
	}

	// Community at the next refresh: the app's island, which it does not hold, and restricted sessions on
	tierLock.Lock()
	tier = "free"
	tierLock.Unlock()
	clock.release(t)
	clock.awaitArmed(t, 2)
	if mode := core.StorageMode(); mode != sidecar.StorageModeIsland {
		t.Fatalf("Community reads %q on an app", mode)
	}
	if !core.RestrictedSessions() {
		t.Fatal("restricted sessions stayed off for Community")
	}
	if state := core.StorageStatus(); state.HolderReachable || state.StoreBytes != 0 {
		t.Fatalf("an app with no engines reports a store: %+v", state)
	}
	tierLock.Lock()
	defer tierLock.Unlock()
	if asks != 2 {
		t.Fatalf("%d limits asks, want one per generation start and refresh", asks)
	}
}

// An engine that serves nothing, for a store that only has to open.
type testStorageNoEngine struct{}

func (testStorageNoEngine) Ready() bool { return true }

func (testStorageNoEngine) Drain() {}

func (testStorageNoEngine) Close() {}

func (testStorageNoEngine) Handler() http.Handler { return http.NotFoundHandler() }

// A phone starts while its own store stays closed, as after a restore that was cut. The parts that read the network's
// data are there as soon as the store opens, in the same run of the app.
func TestAPhoneWhoseStoreOpensLateReadsItWithoutARestart(t *testing.T) {
	// as a phone's build links it with its engines
	sidecar.LinkStorageService()
	networkId, parentId, childId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	childToken := testSidecarChildToken(t, networkId.String(), childId.String(), 0)
	api := newTestStorageLimitsApi(networkId, childId, childToken, func() string { return "free" })
	world := newTestSidecarWorld(t)
	var opens atomic.Bool
	open := func() (*Sidecar, *testStorageLimitsClock, <-chan struct{}) {
		clock := &testStorageLimitsClock{armed: sidecar.NewMonitorValue(0)}
		built := make(chan struct{})
		settings := DefaultSidecarSettings()
		settings.HostClass = SidecarHostClassAndroid
		settings.Components.Add(SidecarComponentEvs)
		return world.openWith(t, settings, &sidecarLocalOptions{
			adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
				settings.Connect.Platform = testStorageLimitsPlatform{api: api}
				settings.Clock = clock
				settings.Storage.Device.LimitsRefreshInterval = testStorageLimitsInterval
			},
			hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
			storageEngines: func(*sidecar.SidecarStorageSettings) sidecar.SidecarStorageEngines {
				return func(*sidecar.ServiceHost) (sidecar.HttpEngine, sidecar.HttpEngine, error) {
					if !opens.Load() {
						return nil, nil, sidecar.ErrStorageRecoveryUnfinished
					}
					return testStorageNoEngine{}, testStorageNoEngine{}, nil
				}
			},
			deferredComponentsBuilt: func() { close(built) },
		}), clock, built
	}

	first, clock, _ := open()
	awaitTestSidecarState(t, first, sidecar.SidecarStateUnenrolled, "")
	if err := first.Core().Enroll(t.Context(), &sidecar.SidecarEnrollCredential{
		ParentClientId: parentId,
		MintChild: func(context.Context, []byte) (*sidecar.SidecarAuthClientResult, error) {
			return &sidecar.SidecarAuthClientResult{
				ByClientJwt: childToken, ClientId: childId, AdminRefused: true, StrictExp: true,
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	// it knows now that its storage is its own
	clock.awaitArmed(t, 1)
	world.close(t, first)

	local, clock, built := open()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	select {
	case <-built:
	case <-ctx.Done():
		t.Fatal("the app's parts were not built")
	}
	core := local.Core()
	clock.awaitArmed(t, 1)
	if mode := core.StorageMode(); mode != sidecar.StorageModeIsland {
		t.Fatalf("the phone's storage is %q", mode)
	}
	if core.MemberReplica() != nil || local.GetEvs() != nil {
		t.Fatal("something reads a store that is closed")
	}

	opens.Store(true)
	clock.release(t)
	for core.MemberReplica() == nil || local.GetEvs() == nil {
		select {
		case <-time.After(10 * time.Millisecond):
		case <-ctx.Done():
			t.Fatalf("the store is open (%v), and nothing reads it: replica %t, files %t", core.CurrentStore().Err(), core.MemberReplica() != nil, local.GetEvs() != nil)
		}
	}
}
