//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

func TestForwardDirectorySeparatesStateAndMatchesAliases(t *testing.T) {
	root := t.TempDir()
	request := func(t *testing.T, path string) deviceForwardDirectoryRequest {
		t.Helper()
		want, err := newDeviceForwardDirectoryRequest(path)
		if err != nil {
			t.Fatal(err)
		}
		return want
	}
	missing := filepath.Join(root, "missing")
	first := request(t, missing)
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preparing the directory changed storage: %v", err)
	}
	owner, _ := testingClaimForwardDirectory(t, first)
	if owner == nil {
		t.Fatal("an unused state directory was busy")
	}
	if info, err := os.Stat(filepath.Join(missing, deviceForwardDirectoryName)); err != nil || !info.IsDir() {
		t.Fatalf("admitting the directory did not materialize the store: %v", err)
	}
	if lease, busy := testingClaimForwardDirectory(t, request(t, missing)); lease != nil || busy != owner {
		t.Fatal("an identical directory had a second owner")
	}
	if lease, _ := testingClaimForwardDirectory(t, request(t, t.TempDir())); lease == nil {
		t.Fatal("an unrelated state directory was busy")
	}

	t.Run("initial case alias", func(t *testing.T) {
		lower, upper := filepath.Join(root, "case"), filepath.Join(root, "CASE")
		lowerRequest, upperRequest := request(t, lower), request(t, upper)
		owner, _ := testingClaimForwardDirectory(t, lowerRequest)
		if owner == nil {
			t.Fatal("the first directory was busy")
		}
		if _, err := os.Stat(upper); errors.Is(err, os.ErrNotExist) {
			t.Skip("this volume distinguishes names by case")
		} else if err != nil {
			t.Fatal(err)
		}
		if lease, busy := testingClaimForwardDirectory(t, upperRequest); lease != nil || busy != owner {
			t.Fatal("the second original request bypassed the opened directory's identity")
		}
	})

	t.Run("symlink", func(t *testing.T) {
		first, second := t.TempDir(), t.TempDir()
		alias := filepath.Join(root, "alias")
		if err := os.Symlink(first, alias); err != nil {
			t.Skipf("directory symlinks unavailable: %v", err)
		}
		pinned, _ := testingClaimForwardDirectory(t, request(t, alias))
		if pinned == nil {
			t.Fatal("the alias of an unused state directory was busy")
		}
		waiting := request(t, alias)
		if lease, busy := testingClaimForwardDirectory(t, waiting); lease != nil || busy != pinned {
			t.Fatal("a directory opened through an alias had a second owner")
		}
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(second, alias); err != nil {
			t.Fatal(err)
		}
		replacement, _ := testingClaimForwardDirectory(t, request(t, alias))
		if replacement == nil || pinned.store.path == replacement.store.path {
			t.Fatal("retargeting an alias changed the existing owner's directory")
		}
		if lease, busy := testingClaimForwardDirectory(t, waiting); lease != nil || busy != pinned {
			t.Fatal("the pending request changed targets when its alias changed")
		}
	})
}

func testingClaimForwardDirectory(t *testing.T, request deviceForwardDirectoryRequest) (*deviceForwardDirectory, *deviceForwardDirectory) {
	t.Helper()
	lease, busy, err := request.try(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if lease != nil {
		t.Cleanup(lease.finish)
	}
	return lease, busy
}

func TestForwardDirectoryKeepsRootedStoreOnReplacement(t *testing.T) {
	stateDir := t.TempDir()
	request, err := newDeviceForwardDirectoryRequest(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	owner, _ := testingClaimForwardDirectory(t, request)
	if owner == nil {
		t.Fatal("the unused forwarding store was busy")
	}
	waiting, err := newDeviceForwardDirectoryRequest(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	storePath, oldPath := filepath.Join(stateDir, deviceForwardDirectoryName), filepath.Join(stateDir, "retired")
	if err := os.Rename(storePath, oldPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("the filesystem prevents replacing an open directory: %v", err)
		}
		t.Fatal(err)
	}
	if err := os.Mkdir(storePath, 0700); err != nil {
		t.Fatal(err)
	}
	files := newRootedSdkForwardFileStore(owner.root, owner.ops, ".")
	if err := files.Write("setup", func(writer io.Writer) error {
		_, err := io.WriteString(writer, "old")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(oldPath, "setup")); err != nil || string(data) != "old" {
		t.Fatalf("the admitted handle did not retain the original store: %v", err)
	}
	if _, err := os.Stat(filepath.Join(storePath, "setup")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the incumbent followed its replaced path: %v", err)
	}
	if lease, busy := testingClaimForwardDirectory(t, waiting); lease != nil || busy != owner {
		t.Fatal("the replaced path escaped the incumbent's lease")
	}
	owner.finish()
	if lease, _, err := waiting.try(t.Context()); !errors.Is(err, errDeviceForwardDirectoryUnavailable) || lease != nil {
		if lease != nil {
			lease.finish()
		}
		t.Fatalf("an old request treated a replaced store as its original target: %v", err)
	}
}

func TestForwardDirectoryRefusesExternallyRedirectedStore(t *testing.T) {
	stateDir, external := t.TempDir(), t.TempDir()
	if err := os.Symlink(external, filepath.Join(stateDir, deviceForwardDirectoryName)); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	request, err := newDeviceForwardDirectoryRequest(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if lease, _, err := request.try(t.Context()); !errors.Is(err, errDeviceForwardDirectoryUnavailable) || lease != nil {
		if lease != nil {
			lease.finish()
		}
		t.Fatalf("an external forwarding store was admitted: %v", err)
	}
}

func TestForwardDirectoryRejectsNewInTreeAliases(t *testing.T) {
	for _, tc := range []struct {
		name, state, link string
	}{
		{"state component", filepath.Join("missing", "state"), "missing"},
		{"forwarding child", "state", filepath.Join("state", deviceForwardDirectoryName)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			link := filepath.Join(root, tc.link)
			target := filepath.Join(filepath.Dir(link), "sibling")
			if err := os.MkdirAll(target, 0700); err != nil {
				t.Fatal(err)
			}
			request, err := newDeviceForwardDirectoryRequest(filepath.Join(root, tc.state))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("sibling", link); err != nil {
				t.Skipf("directory symlinks unavailable: %v", err)
			}
			if lease, _, err := request.try(t.Context()); !errors.Is(err, errDeviceForwardDirectoryUnavailable) || lease != nil {
				if lease != nil {
					lease.finish()
				}
				t.Fatalf("a newly redirected directory was admitted: %v", err)
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
				t.Fatalf("rejected activation changed the sibling directory: %v, %v", entries, err)
			}
		})
	}
}

func TestForwardDirectoryKeepsCapturedInTreeStoreAlias(t *testing.T) {
	stateDir := t.TempDir()
	target := filepath.Join(stateDir, "sibling")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("sibling", filepath.Join(stateDir, deviceForwardDirectoryName)); err != nil {
		t.Skipf("directory symlinks unavailable: %v", err)
	}
	request, err := newDeviceForwardDirectoryRequest(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	lease, _ := testingClaimForwardDirectory(t, request)
	if lease == nil {
		t.Fatal("the captured directory alias was refused")
	}
	actual, err := lease.root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := os.Stat(target)
	if err != nil || !os.SameFile(actual, expected) {
		t.Fatalf("the lease did not capture the existing alias target: %v", err)
	}
}

type testingForwardDirectoryCloseBridge struct {
	deviceBridgeOwned
	beforeClose func()
}

func (self *testingForwardDirectoryCloseBridge) Close() {
	self.beforeClose()
	self.deviceBridgeOwned.Close()
}

type testingForwardDirectoryLinkGenerator struct {
	*connect.ApiMultiClientGenerator
	ctx     context.Context
	atJoin  chan struct{}
	release chan struct{}
}

func (self *testingForwardDirectoryLinkGenerator) CloseAndWait(ctx context.Context) error {
	if err := self.ApiMultiClientGenerator.CloseAndWait(ctx); err != nil {
		return err
	}
	close(self.atJoin)
	select {
	case <-self.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type testingForwardDirectoryLinkCredentials struct {
	*deviceForwardLinkCredentials
	removals chan error
}

func (self *testingForwardDirectoryLinkCredentials) RemoveNetworkClient(ctx context.Context, args *connect.RemoveNetworkClientArgs) (*connect.RemoveNetworkClientResult, error) {
	result, err := self.deviceForwardLinkCredentials.RemoveNetworkClient(ctx, args)
	self.removals <- err
	return result, err
}

// The first device has a verified hand-off. The replacement cannot touch its store
// through local or RPC setup while the first device holds its bridge or link teardown.
func TestForwardDirectoryStartsReplacementAfterBridgeClose(t *testing.T) {
	forward := newTestingForwardDevice(t)
	firstSettings := forward.settingsWithNoKeyStore()
	atClose, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	generation := &testingForwardDirectoryLinkGenerator{
		atJoin:  make(chan struct{}),
		release: make(chan struct{}),
	}
	unblockLink := sync.OnceFunc(func() { close(generation.release) })
	defer unblockLink()
	credentials := &testingForwardDirectoryLinkCredentials{removals: make(chan error, 2)}
	atRemoval, releaseRemoval := make(chan struct{}), make(chan struct{})
	unblockRemoval := sync.OnceFunc(func() { close(releaseRemoval) })
	defer unblockRemoval()
	var removalCalls atomic.Int64
	transport := &testingLinkApi{answer: func(path string, _ []byte) (int, any) {
		if path == "/network/remove-client" {
			if removalCalls.Add(1) == 1 {
				close(atRemoval)
				<-releaseRemoval
			}
			return http.StatusOK, struct{}{}
		}
		return http.StatusServiceUnavailable, struct{}{}
	}}
	defaultDeps := firstSettings.testingForwardingDeps
	firstSettings.testingForwardingDeps = func(deps *deviceForwardingDeps) {
		defaultDeps(deps)
		deps.transport = transport
		deps.linkGenerator = func(ctx context.Context, source *deviceForwardLinkSource, linkCredentials connect.NetworkClientCredentials, target connect.Id) connect.MultiClientGenerator {
			generation.ctx = ctx
			credentials.deviceForwardLinkCredentials = linkCredentials.(*deviceForwardLinkCredentials)
			settings := sidecardevice.BridgeLinkApiMultiClientGeneratorSettings(nil)
			settings.ClientCredentials = credentials
			space := forward.role.space
			generation.ApiMultiClientGenerator = connect.NewApiMultiClientGenerator(
				ctx, sidecardevice.BridgeLinkProviderSpecs(target), space.clientStrategy, nil,
				space.GetApiUrl(), source.byJwt, space.GetPlatformUrl(), "link", "test", "0",
				&source.forwardClientId, connect.DefaultClientSettings, settings,
			)
			return generation
		}
	}
	var armed atomic.Bool
	firstSettings.testingNewDeviceBridge = func(ctx context.Context, store sidecardevice.PostureStore, settings *sidecardevice.BridgeSettings) (deviceBridgeOwned, error) {
		bridge, err := newDeviceBridge(ctx, store, settings)
		if err != nil {
			return nil, err
		}
		return &testingForwardDirectoryCloseBridge{deviceBridgeOwned: bridge, beforeClose: func() {
			if armed.CompareAndSwap(true, false) {
				close(atClose)
				<-release
			}
		}}, nil
	}
	first := forward.deviceWithKeyStore(t, firstSettings, forward.store)
	networkId := forward.role.vectors.networkId()
	pending := forward.pending()
	keys, err := first.forwardingKeys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	handOff := forward.identity.handOff(t, keys, pending, nil)
	handOff.StrictExpMs = time.Now().Add(time.Hour).UnixMilli()
	if err := first.forwardingHandOff(handOff); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, first, networkId)
	firstRole, err := first.forwardingHost().role(networkId, false)
	if err != nil || firstRole == nil {
		t.Fatalf("first forwarding role = %v, %v", firstRole, err)
	}
	vectors := forward.role.vectors
	log := vectors.log(1, 3)
	if err := firstRole.sink.SetState(vectors.state(t, 3, testingExitAvoidRules()), &sidecar.BridgeStateLog{
		Entries: log.Entries, OpenRows: log.OpenRows,
	}); err != nil {
		t.Fatalf("installing the verified first posture: %v", err)
	}
	type contextKey struct{}
	caller, cancelCaller := context.WithTimeout(context.WithValue(t.Context(), contextKey{}, "caller"), 2*testSidecarTimeout)
	defer cancelCaller()
	link, err := first.NewBridgeLink(caller, connect.NewId(), connect.Id(pending.GetSidecarId()), nil, testingRefusingLinkSign)
	if err != nil {
		t.Fatal(err)
	}
	defer link.Close()
	callerDeadline, _ := caller.Deadline()
	if deadline, _ := generation.ctx.Deadline(); deadline != callerDeadline || generation.ctx.Value(contextKey{}) != "caller" {
		t.Fatal("the link lost the caller's context")
	}
	if _, ok := link.(connect.UserNatBatchClient); !ok {
		t.Fatal("the owned link lost batch admission")
	}

	secondStore := &testingCountingForwardKeyStore{store: forward.store}
	secondSettings := forward.settingsWithNoKeyStore()
	secondSettings.forwardingSettings = defaultDeviceForwardingSettings()
	secondSettings.forwardingSettings.StateDirCloseWait = testingScaled(25 * time.Millisecond)
	safeAddress := netip.MustParseAddr("10.250.2.17")
	secondSettings.testingTunnelLocalIpv4 = func(avoid []netip.Prefix) netip.Addr {
		if slices.Contains(avoid, testingExitBlock) {
			return safeAddress
		}
		return testingExitBlock.Addr().Next()
	}
	second := forward.deviceWithKeyStore(t, secondSettings, secondStore)
	if got := second.TunnelLocalAddress(); got != safeAddress.String() {
		t.Fatalf("pending construction chose a tunnel address inside the incumbent's scope: %s", got)
	}
	if status := second.GetBridgeStatus(); status.State != "pending" || status.Networks.Len() != 0 {
		t.Fatalf("waiting device advertised forwarding state: %+v", status)
	}
	if _, err := second.forwardingKeys(networkId); !errors.Is(err, errDeviceForwardingDirectoryBusy) {
		t.Fatalf("waiting setup keys returned %v", err)
	}
	if err := second.forwardingWitness(networkId, &bridge.AuthPin{}, false, nil); !errors.Is(err, errDeviceForwardingDirectoryBusy) {
		t.Fatalf("waiting witness returned %v", err)
	}
	if got := second.GetBridgeRoutes().Len(); got != 0 {
		t.Fatalf("waiting device advertises %d routes", got)
	}

	armed.Store(true)
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		first.Close()
	}()
	testingForwardDirectorySignal(t, closed, "DeviceLocal.Close returning")
	testingForwardDirectorySignal(t, atClose, "the previous bridge reaching close")
	testingForwardDirectorySignal(t, generation.atJoin, "the existing direct link reaching generator join")
	if generation.ctx.Err() == nil || caller.Err() != nil {
		t.Fatal("closing the device did not cancel only the role-owned link")
	}
	// A discarded mint that arrives after the Connect join uses this same asynchronous retirement path.
	generation.RemoveClientArgs(&connect.MultiClientGeneratorClientArgs{ClientId: connect.NewId()})
	testingForwardDirectorySignal(t, atRemoval, "the detached retirement reaching transport")
	if firstRole.currentForwarder() != nil {
		t.Fatal("the forwarding client is still running inside bridge close")
	}
	if link, err := first.NewBridgeLink(t.Context(), connect.NewId(), connect.Id(pending.GetSidecarId()), nil, nil); !errors.Is(err, errDeviceBridgeClosed) {
		if link != nil {
			link.Close()
		}
		t.Fatalf("a direct link during close returned %v", err)
	}

	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	rpcSettings.Address, err = parseDeviceRemoteAddress(testing_freeHostPort())
	if err != nil {
		t.Fatal(err)
	}
	if err := second.SetRpcServer("", "", rpcSettings.Address.HostPort()); err != nil {
		t.Fatal(err)
	}
	remote := testing_newRpcDeviceRemote(t, second, rpcSettings, forward.role.instanceId, rpcSettings.RpcVersion)
	remote.Sync()
	if !remote.waitForSync(testSidecarTimeout) {
		t.Fatal("the remote did not sync")
	}
	if _, err := remote.forwardingKeys(networkId); !errors.Is(err, errDeviceForwardingDirectoryBusy) {
		t.Fatalf("waiting remote setup keys returned %v", err)
	}
	relay := &sidecarForwarding{device: remote}
	if err := relay.deliver(remote, handOff); !errors.Is(err, errDeviceForwardingDirectoryBusy) || relay.pendingHandOff != handOff {
		t.Fatalf("the busy remote did not defer its signed hand-off: %v", err)
	}
	if calls := secondStore.callCount.Load(); calls != 0 {
		t.Fatalf("a waiting device took %d key-store calls", calls)
	}

	testingForwardDirectoryUntil(t, "the bounded wait registering a release wake", func() bool {
		host := second.forwardingHost()
		host.stateLock.Lock()
		defer host.stateLock.Unlock()
		return !host.waiting && host.cancelReleaseWake != nil
	})
	testingForceDeviceRpcResync(remote)
	if !remote.waitForSync(testSidecarTimeout) {
		t.Fatal("the remote did not resync while forwarding waited on the same posture")
	}
	unblock()
	if status := second.GetBridgeStatus(); status.State != "pending" || status.Networks.Len() != 0 {
		t.Fatal("the directory was released before the direct link joined")
	}
	unblockLink()
	testingForwardDirectoryUntil(t, "the old link sealing its credentials", func() bool {
		credentials.stateLock.Lock()
		defer credentials.stateLock.Unlock()
		return credentials.closed
	})
	if status := second.GetBridgeStatus(); status.State != "pending" || status.Networks.Len() != 0 {
		t.Fatal("the directory was released before the admitted detached retirement drained")
	}
	unblockRemoval()
	select {
	case err := <-credentials.removals:
		if err != nil {
			t.Fatalf("the admitted detached retirement did not finish: %v", err)
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("the admitted detached retirement did not finish")
	}
	testingJoinDeviceRole(t, first)
	generation.RemoveClientArgs(&connect.MultiClientGeneratorClientArgs{ClientId: connect.NewId()})
	select {
	case err := <-credentials.removals:
		if !errors.Is(err, errDeviceBridgeClosed) || removalCalls.Load() != 1 {
			t.Fatalf("a detached result used retired link credentials: %v, %d requests", err, removalCalls.Load())
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("the late result never reached the credential fence")
	}
	testingForwardDirectoryUntil(t, "the replacement restoring the leased role", func() bool {
		return remote.GetBridgeStatus().Networks.Len() == 1
	})
	testingForwardStarted(t, second, networkId)
	if !relay.deliverPending(remote) || relay.pendingHandOff != nil {
		t.Fatal("the kept hand-off did not reach the replacement after the directory was released")
	}
}

type testingForwardDirectoryBlockingStore struct {
	SidecarForwardKeyStore
	atRead  chan struct{}
	release chan struct{}
	armed   atomic.Bool
}

func (self *testingForwardDirectoryBlockingStore) GetSecret(name string) *SidecarForwardSecret {
	if self.armed.CompareAndSwap(true, false) {
		close(self.atRead)
		<-self.release
	}
	return self.SidecarForwardKeyStore.GetSecret(name)
}

func TestForwardDirectoryJoinsAdmittedSetup(t *testing.T) {
	forward := newTestingForwardDevice(t)
	store := &testingForwardDirectoryBlockingStore{
		SidecarForwardKeyStore: forward.store,
		atRead:                 make(chan struct{}),
		release:                make(chan struct{}),
	}
	unblock := sync.OnceFunc(func() { close(store.release) })
	defer unblock()
	first := forward.deviceWithKeyStore(t, forward.settingsWithNoKeyStore(), store)
	networkId := forward.role.vectors.networkId()
	store.armed.Store(true)
	setupDone := make(chan struct{})
	go func() {
		defer close(setupDone)
		_, _ = first.forwardingKeys(networkId)
	}()
	testingForwardDirectorySignal(t, store.atRead, "the old device reading its setup keys")
	first.Close()
	second := forward.device(t, nil)
	if _, err := second.forwardingKeys(networkId); !errors.Is(err, errDeviceForwardingDirectoryBusy) {
		t.Fatalf("setup overlapped the old device's admitted work: %v", err)
	}
	unblock()
	testingForwardDirectorySignal(t, setupDone, "the old device finishing setup")
	testingJoinDeviceRole(t, first)
	testingForwardDirectoryUntil(t, "the replacement accepting a setup", func() bool {
		_, err := second.forwardingKeys(networkId)
		return err == nil
	})
}

// A device waits for a directory that another one holds: as it was before, holding no bridge, where no forwarding was
// ever set up (device_sidecar_forward_plain.go), and pending where one was.
func TestForwardDirectoryTimeoutRetriesAndCloseCancels(t *testing.T) {
	forward := newTestingForwardDevice(t)
	first := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	canceled := forward.device(t, func(settings *DeviceLocalSettings) {
		settings.forwardingSettings = defaultDeviceForwardingSettings()
		settings.forwardingSettings.StateDirCloseWait = time.Hour
	})
	if status := canceled.GetBridgeStatus(); status.State != "legacy" || canceled.sendRoute.Load().bridge != nil {
		t.Fatalf("with no forwarding ever set up, the waiting device is %q", status.State)
	}
	testingJoinDeviceRole(t, canceled)
	if _, err := canceled.forwardingKeys(networkId); !errors.Is(err, errDeviceBridgeClosed) {
		t.Fatalf("the canceled waiting device returned %v", err)
	}

	if err := forward.setUp(t, first, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, first, networkId)
	second := forward.device(t, func(settings *DeviceLocalSettings) {
		settings.forwardingSettings = defaultDeviceForwardingSettings()
		settings.forwardingSettings.StateDirCloseWait = testingScaled(25 * time.Millisecond)
	})
	host := second.forwardingHost()
	testingForwardDirectoryUntil(t, "the configured directory wait expiring", func() bool {
		host.stateLock.Lock()
		defer host.stateLock.Unlock()
		return !host.waiting
	})
	if status := second.GetBridgeStatus(); status.State != "pending" {
		t.Fatalf("the timed-out device reached %q", status.State)
	}
	testingJoinDeviceRole(t, first)
	testingForwardDirectoryUntil(t, "release starting a fresh bounded wait", func() bool {
		host.stateLock.Lock()
		defer host.stateLock.Unlock()
		return host.ready
	})
}

func TestForwardDirectoryKeepsMalformedInventoryPending(t *testing.T) {
	forward := newTestingForwardDevice(t)
	first := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	// there before the second device starts: a directory with nothing in it would keep that one from no route
	inventory := filepath.Join(forward.stateDir, deviceForwardDirectoryName, deviceForwardNetworksFileName)
	if err := os.WriteFile(inventory, []byte("malformed network id\n"), 0600); err != nil {
		t.Fatal(err)
	}
	secondStore := &testingCountingForwardKeyStore{store: forward.store}
	second := forward.deviceWithKeyStore(t, forward.settingsWithNoKeyStore(), secondStore)
	testingJoinDeviceRole(t, first)
	testingForwardDirectoryUntil(t, "the malformed inventory failing takeover", func() bool {
		host := second.forwardingHost()
		host.stateLock.Lock()
		defer host.stateLock.Unlock()
		return !host.waiting && host.directory == nil && host.cancelReleaseWake == nil
	})
	if status := second.GetBridgeStatus(); status.State != "pending" || status.Networks.Len() != 0 || secondStore.callCount.Load() != 0 {
		t.Fatalf("an invalid inventory opened forwarding: %+v", status)
	}
	if err := os.Remove(inventory); err != nil {
		t.Fatal(err)
	}
	testingForwardDirectoryUntil(t, "setup succeeding after durable inventory repair", func() bool {
		_, err := second.forwardingKeys(networkId)
		return err == nil
	})
}

func TestForwardDirectoryKeepsLateTunnelConflictPending(t *testing.T) {
	forward := newTestingForwardDevice(t)
	first := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, first, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, first, networkId)
	address := netip.MustParseAddr("10.1.0.20")
	peerRoute := netip.MustParsePrefix("10.1.0.30/32")
	second := forward.device(t, func(settings *DeviceLocalSettings) {
		settings.testingTunnelLocalIpv4 = func([]netip.Prefix) netip.Addr { return address }
	})
	if second.TunnelLocalAddress() != address.String() || peerRoute.Contains(address) {
		t.Fatal("the fixture did not allocate the neighboring address")
	}
	role, err := first.forwardingHost().role(networkId, false)
	if err != nil || role == nil {
		t.Fatalf("first forwarding role = %v, %v", role, err)
	}
	vectors := forward.role.vectors
	log := vectors.log(1, 3)
	rules := testingExitAvoidRules()
	rules.Entries[1].Prefix = &bridge.BridgeIpv4Prefix{Address: testingExitIpv4Value(peerRoute.Addr()), Length: 32}
	if err := role.sink.SetState(vectors.state(t, 3, rules), &sidecar.BridgeStateLog{
		Entries: log.Entries, OpenRows: log.OpenRows,
	}); err != nil {
		t.Fatal(err)
	}
	exclusions := first.bridgeOwner.forwardingTunnelExclusions()
	if !slices.Contains(exclusions, peerRoute) {
		t.Fatalf("the incumbent did not hold the signed neighbor route: %v", exclusions)
	}
	for _, prefix := range exclusions {
		if prefix.Contains(address) {
			t.Fatal("the fixture also covers the host address itself")
		}
	}
	testingJoinDeviceRole(t, first)
	testingForwardDirectoryUntil(t, "the new route overlapping the allocated tunnel subnet", func() bool {
		host := second.forwardingHost()
		host.stateLock.Lock()
		defer host.stateLock.Unlock()
		return !host.waiting && host.directory == nil && host.cancelReleaseWake == nil
	})
	if status := second.GetBridgeStatus(); status.State != "pending" || second.GetBridgeRoutes().Len() != 0 {
		t.Fatalf("a conflicting restored route took effect: %+v", status)
	}
}

func testingForwardDirectorySignal(t *testing.T, signal <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(testSidecarTimeout):
		t.Fatalf("timed out waiting for %s", what)
	}
}

func testingForwardDirectoryUntil(t *testing.T, what string, ready func() bool) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	deadline := time.NewTimer(testSidecarTimeout)
	defer deadline.Stop()
	for !ready() {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}
