//go:build !ios_extension && !js

package sdk

// The storage component on every host (QD-1887): the core's storage component asks api for the network's limits at each
// generation and each LimitsRefreshInterval, so an app learns its tier as a daemon does: Pro reads hosted with the
// store in use known, so T56's history may leave the device, and Community's island turns D-PROTO-25's restricted
// sessions on, which a host handed no storage engines does while no store opens there. The api is in process; the
// clock is real time but for the refresh waits, which the test releases. An app's own island, on the engines this sdk
// hands the core, is sidecar_storage_engines_test.go's. Synthetic values only.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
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

// A local Sidecar, composed as an app's with its storage engines taken away, enrolls; its generation asks api for the limits on
// the child's token and keeps the tier.
func TestSdkLocalSidecarWithNoEnginesLearnsItsStorageTier(t *testing.T) {
	networkId, parentId, childId := sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	childToken := testSidecarChildToken(t, networkId.String(), childId.String(), 0)
	clock := &testStorageLimitsClock{armed: sidecar.NewMonitorValue(0)}
	var tierLock sync.Mutex
	tier := "pro"
	asks := 0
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
		tierLock.Lock()
		defer tierLock.Unlock()
		asks += 1
		return http.StatusOK, &sidecar.QuotaLimits{Tier: tier, Limits: map[string]int64{}}
	}))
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
	if !engines {
		t.Fatal("the sdk handed the core no storage engines")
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
