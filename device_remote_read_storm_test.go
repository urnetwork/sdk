//go:build !ios_extension

// A listener of a DeviceRemote reads the value again as it is told, and each
// read asks the device process again, so a read that tells a change which is
// none starts the next one: about a thousand requests a second between the ios
// app and its packet tunnel, which ios kills at 50 MB (owner 2026-12-18). These
// count the requests of an app that reads every value again as it is told, over
// a device service that answers as a device does.
//
// The clock is the test's own (testing/synctest), so a pace is exact. A storm
// never lets that clock move: the service ends it by answering one value from
// stormTestCallCap calls on, and the count shows it.
package sdk

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/rpc"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

const stormTestCallCap = 200

// The pace of the reads of a value that keeps changing, the device's own pace
// of its reports (GetterReadChangedInterval).
const stormTestChangedInterval = 1 * time.Second

// A device service that counts its calls. Each answer is of the count of the
// calls of its method so far, from 0.
type stormTestDeviceRpc struct {
	stateLock          sync.Mutex
	methodCalls        map[string]int
	provideShareLimits ProvideShareLimits

	providerIdentities func(call int) []*ProviderIdentityRpc
	networkPeers       func(call int) *NetworkPeersRpc
	contractDetails    func(call int) []*ContractDetailsRpc
	// nil for one key
	publicIdentityKey func() []byte
	overrides         func() []*BlockActionOverrideRpc
	// a value that differs for each call, as a count that grows does
	count func(call int) int64
}

func (self *stormTestDeviceRpc) nextCall(method string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	call := self.methodCalls[method]
	self.methodCalls[method] += 1
	return min(call, stormTestCallCap)
}

func (self *stormTestDeviceRpc) callCount(method string) int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.methodCalls[method]
}

func (self *stormTestDeviceRpc) GetPublicIdentityKey(_ RpcNoArg, key **DevicePublicIdentityKey) error {
	self.nextCall("GetPublicIdentityKey")
	*key = &DevicePublicIdentityKey{PublicKey: testing_identityKey(9)}
	if self.publicIdentityKey != nil {
		(*key).PublicKey = self.publicIdentityKey()
	}
	return nil
}

func (self *stormTestDeviceRpc) GetProviderIdentities(_ RpcNoArg, identities **DeviceProviderIdentities) error {
	*identities = &DeviceProviderIdentities{
		ProviderIdentities: self.providerIdentities(self.nextCall("GetProviderIdentities")),
	}
	return nil
}

func (self *stormTestDeviceRpc) GetNetworkPeers(_ RpcNoArg, peers **DeviceRemoteNetworkPeers) error {
	*peers = &DeviceRemoteNetworkPeers{
		NetworkPeers: self.networkPeers(self.nextCall("GetNetworkPeers")),
	}
	return nil
}

func (self *stormTestDeviceRpc) contractDetailsList(method string) *DeviceRemoteContractDetailsList {
	return &DeviceRemoteContractDetailsList{
		ContractDetailsList: self.contractDetails(self.nextCall(method)),
	}
}

func (self *stormTestDeviceRpc) GetEgressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	*details = self.contractDetailsList("GetEgressContractDetails")
	return nil
}

func (self *stormTestDeviceRpc) GetIngressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	*details = self.contractDetailsList("GetIngressContractDetails")
	return nil
}

func (self *stormTestDeviceRpc) GetProviderEgressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	*details = self.contractDetailsList("GetProviderEgressContractDetails")
	return nil
}

func (self *stormTestDeviceRpc) GetProviderIngressContractDetails(_ RpcNoArg, details **DeviceRemoteContractDetailsList) error {
	*details = self.contractDetailsList("GetProviderIngressContractDetails")
	return nil
}

func (self *stormTestDeviceRpc) GetProvideShareStatus(_ RpcNoArg, status **ProvideShareStatus) error {
	limits := self.shareLimits()
	*status = &ProvideShareStatus{
		ByteCount:         self.count(self.nextCall("GetProvideShareStatus")),
		MaxBytesPerSecond: limits.MaxBytesPerSecond,
		MonthlyByteCount:  limits.MonthlyByteCount,
	}
	return nil
}

func (self *stormTestDeviceRpc) shareLimits() ProvideShareLimits {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.provideShareLimits
}

func (self *stormTestDeviceRpc) GetProvideShareLimits(_ RpcNoArg, limits **ProvideShareLimits) error {
	self.nextCall("GetProvideShareLimits")
	current := self.shareLimits()
	*limits = &current
	return nil
}

func (self *stormTestDeviceRpc) SetProvideShareLimits(limits *ProvideShareLimits, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideShareLimits = *limits
	return nil
}

func (self *stormTestDeviceRpc) GetExtenderStatus(_ RpcNoArg, status **DeviceRemoteExtenderStatus) error {
	count := self.count(self.nextCall("GetExtenderStatus"))
	*status = &DeviceRemoteExtenderStatus{ExtenderStatus: &ExtenderStatusRpc{EventCountLastMinute: int(count)}}
	return nil
}

func (self *stormTestDeviceRpc) GetExtenderProvideStatus(_ RpcNoArg, status **ExtenderProvideStatus) error {
	count := self.count(self.nextCall("GetExtenderProvideStatus"))
	*status = &ExtenderProvideStatus{Supported: true, ConnectionCount: int(count)}
	return nil
}

func (self *stormTestDeviceRpc) GetSupportsExtenderPin(_ RpcNoArg, supports *bool) error {
	self.nextCall("GetSupportsExtenderPin")
	*supports = true
	return nil
}

func (self *stormTestDeviceRpc) GetBlockActionOverrides(_ RpcNoArg, overrides **DeviceRemoteBlockActionOverrides) error {
	self.nextCall("GetBlockActionOverrides")
	*overrides = &DeviceRemoteBlockActionOverrides{BlockActionOverrides: self.overrides()}
	return nil
}

func (self *stormTestDeviceRpc) GetLocalOverrideAppIds(_ RpcNoArg, appIds **DeviceRemoteLocalOverrideAppIds) error {
	self.nextCall("GetLocalOverrideAppIds")
	device := &DeviceLocal{blockActionOverrides: toBlockActionOverrideList(self.overrides()).getAll()}
	*appIds = &DeviceRemoteLocalOverrideAppIds{
		LocalOverrideAppIds: newOverrideLocalAppIdsRpc(device.GetLocalOverrideAppIds()),
	}
	return nil
}

// The settings of the device, each the other way from the remote's default.
func (self *stormTestDeviceRpc) GetProvideExtender(_ RpcNoArg, provideExtender *bool) error {
	self.nextCall("GetProvideExtender")
	*provideExtender = false
	return nil
}

func (self *stormTestDeviceRpc) GetMeasurementsEnabled(_ RpcNoArg, measurementsEnabled *bool) error {
	self.nextCall("GetMeasurementsEnabled")
	*measurementsEnabled = false
	return nil
}

func (self *stormTestDeviceRpc) GetProvideExtenderPortMapping(_ RpcNoArg, portMapping *bool) error {
	self.nextCall("GetProvideExtenderPortMapping")
	*portMapping = true
	return nil
}

func (self *stormTestDeviceRpc) GetAlwaysUseExtenders(_ RpcNoArg, alwaysUseExtenders *bool) error {
	self.nextCall("GetAlwaysUseExtenders")
	*alwaysUseExtenders = true
	return nil
}

func (self *stormTestDeviceRpc) GetHotspotProxyDevices(_ RpcNoArg, devices **HotspotProxyDevicesRpc) error {
	*devices = &HotspotProxyDevicesRpc{TotalBytesUp: self.count(self.nextCall("GetHotspotProxyDevices"))}
	return nil
}

// The rates and the queues move at every call, the level not.
func (self *stormTestDeviceRpc) GetTransportDelay(_ RpcNoArg, delay **TransportDelay) error {
	count := self.count(self.nextCall("GetTransportDelay"))
	*delay = &TransportDelay{UpQuality: 0.5, DownBitsPerSecond: 1 + count, UpQueueDelayMillis: 1 + count}
	return nil
}

func (self *stormTestDeviceRpc) GetDnsResolverStatus(_ RpcNoArg, status **DnsResolverStatus) error {
	*status = &DnsResolverStatus{
		State:        DnsResolverStateOk,
		Verification: DnsResolverVerificationNone,
		BlockedCount: self.count(self.nextCall("GetDnsResolverStatus")),
	}
	return nil
}

// The listener changes a remote with one of these sends. The compatible ones
// need no method.
func (self *stormTestDeviceRpc) AddProviderIdentityChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) RemoveProviderIdentityChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) AddNetworkPeersChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) RemoveNetworkPeersChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) AddBlockActionOverridesChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) RemoveBlockActionOverridesChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) AddEgressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) RemoveEgressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) AddIngressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) RemoveIngressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) AddProviderEgressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) RemoveProviderEgressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) AddProviderIngressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}
func (self *stormTestDeviceRpc) RemoveProviderIngressContractDetailsChangeListener(_ connect.Id, _ RpcVoid) error {
	return nil
}

// Runs `test` in a synctest bubble with a remote connected to `backend`, whose
// reports arrive as a connection's do.
func runStormTest(t *testing.T, backend *stormTestDeviceRpc, test func(t *testing.T, remote *DeviceRemote)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		clientConn, serverConn := net.Pipe()
		backend.methodCalls = map[string]int{}
		if backend.count == nil {
			backend.count = func(call int) int64 { return int64(call) }
		}
		server := rpc.NewServer()
		if err := server.RegisterName("DeviceLocalRpc", backend); err != nil {
			t.Fatal(err)
		}
		go server.ServeConn(serverConn)
		service := &rpcClientWithTimeout{
			ctx:         ctx,
			log:         connect.NewNoopLogger(),
			timeout:     time.Minute,
			closeClient: clientConn.Close,
			client:      newDeviceRpcClient(clientConn),
		}
		remote := &DeviceRemote{
			ctx:             ctx,
			log:             connect.NewNoopLogger(),
			settings:        defaultDeviceRpcSettings(),
			service:         service,
			remoteConnected: true,

			providerIdentityChangeListeners:               map[connect.Id]ProviderIdentityChangeListener{},
			networkPeersChangeListeners:                   map[connect.Id]NetworkPeersChangeListener{},
			egressContractDetailsChangeListeners:          map[connect.Id]ContractDetailsChangeListener{},
			ingressContractDetailsChangeListeners:         map[connect.Id]ContractDetailsChangeListener{},
			providerEgressContractDetailsChangeListeners:  map[connect.Id]ContractDetailsChangeListener{},
			providerIngressContractDetailsChangeListeners: map[connect.Id]ContractDetailsChangeListener{},
			provideShareStatusChangeListeners:             map[connect.Id]ProvideShareStatusChangeListener{},
			extenderStatusChangeListeners:                 map[connect.Id]ExtenderStatusChangeListener{},
			extenderProvideStatusChangeListeners:          map[connect.Id]ExtenderProvideStatusChangeListener{},
			hotspotProxyDevicesChangeListeners:            map[connect.Id]HotspotProxyDevicesChangeListener{},
			transportDelayChangeListeners:                 map[connect.Id]TransportDelayChangeListener{},
			dnsResolverStatusChangeListeners:              map[connect.Id]DnsResolverStatusChangeListener{},
			blockActionOverridesChangeListeners:           map[connect.Id]BlockActionOverridesChangeListener{},
			connectedProviderLocationChangeListeners:      connect.NewCallbackList[ConnectedProviderLocationChangeListener](),
		}
		remote.reports = newDeviceRemoteRpc(ctx, remote)
		defer func() {
			// the reads waiting for their time end with the remote
			closeTime := time.Now()
			remote.stateLock.Lock()
			remote.closed = true
			remote.stateLock.Unlock()
			cancel()
			service.Close()
			serverConn.Close()
			remote.backgroundWorkers.Wait()
			if elapsed := time.Since(closeTime); 0 < elapsed {
				t.Errorf("a closed remote waited %s for its reads", elapsed)
			}
			synctest.Wait()
		}()
		test(t, remote)
	})
}

// What a device with `count` providers answers: the same providers, the list
// turned by one at each call, so no two answers in a row have one order.
func stormTestProviderIdentities(count int) func(call int) []*ProviderIdentityRpc {
	identities := []*ProviderIdentityRpc{}
	for i := range count {
		identities = append(identities, &ProviderIdentityRpc{
			ClientId:  connect.NewId(),
			PublicKey: testing_identityKey(byte(1 + i)),
		})
	}
	return func(call int) []*ProviderIdentityRpc {
		return stormTestTurned(identities, call)
	}
}

func stormTestTurned[T any](values []T, call int) []T {
	if len(values) == 0 {
		return values
	}
	i := call % len(values)
	return slices.Concat(values[i:], values[:i])
}

type stormTestListener func()

func (self stormTestListener) ProviderIdentitiesChanged()                           { self() }
func (self stormTestListener) NetworkPeersChanged(*NetworkPeers)                    { self() }
func (self stormTestListener) PeersChanged(*NetworkPeerList)                        { self() }
func (self stormTestListener) ContractDetailsChanged(*ContractDetails)              { self() }
func (self stormTestListener) ProvideShareStatusChanged(*ProvideShareStatus)        { self() }
func (self stormTestListener) ExtenderStatusChanged(*ExtenderStatus)                { self() }
func (self stormTestListener) ExtenderProvideStatusChanged(*ExtenderProvideStatus)  { self() }
func (self stormTestListener) HotspotProxyDevicesChanged(*HotspotProxyDevices)      { self() }
func (self stormTestListener) TransportDelayChanged(*TransportDelay)                { self() }
func (self stormTestListener) ConnectedProviderLocationsChanged()                   { self() }
func (self stormTestListener) BlockActionOverridesChanged(*BlockActionOverrideList) { self() }
func (self stormTestListener) DnsResolverStatusChanged(*DnsResolverStatus)          { self() }

// A value the test shares with a listener, or with the device service's
// answers. A listener is told on the report dispatcher's goroutine, and on the
// test's own as a view controller starts, and the service answers each call on
// a goroutine of its own. The bubble's clock orders most of their accesses,
// but the race detector does not see that order, so a lock holds the value.
// The counts are atomics for the same reason.
type stormTestShared[T any] struct {
	stateLock sync.Mutex
	value     T
}

func (self *stormTestShared[T]) get() T {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.value
}

func (self *stormTestShared[T]) set(value T) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.value = value
}

// Sets what `update` makes of the value, which it reads and keeps under the
// lock, and returns it. So of two tells at once the one that read later is
// kept, and a tell that lands as the test reads the first value waits for it,
// as on an app's main thread, which runs one at a time.
func (self *stormTestShared[T]) update(update func(value T) T) T {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.value = update(self.value)
	return self.value
}

// The values a listener was told, in order, shared as stormTestShared is.
type stormTestTold[T any] struct {
	stateLock sync.Mutex
	values    []T
}

func (self *stormTestTold[T]) add(value T) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.values = append(self.values, value)
}

// A copy of the values so far.
func (self *stormTestTold[T]) get() []T {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.values)
}

// The ios log: an app with the identity view controller open, whose store reads
// the own identity and the rows again at each tell, and several providers that
// stay as they are. The requests end once the app has them.
func TestDeviceRemoteIdentityViewControllerEndsItsReadsWithSeveralProviders(t *testing.T) {
	backend := &stormTestDeviceRpc{providerIdentities: stormTestProviderIdentities(5)}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		vc := newPostQuantumIdentityViewController(remote.ctx, remote)
		defer vc.Close()
		var rows stormTestShared[*PostQuantumIdentityRowList]
		sub := vc.AddPostQuantumIdentityListener(stormTestListener(func() {
			rows.update(func(*PostQuantumIdentityRowList) *PostQuantumIdentityRowList {
				vc.GetOwnIdentity()
				return vc.GetProviderIdentityRows()
			})
		}))
		defer sub.Close()
		vc.Start()

		time.Sleep(5 * stormTestChangedInterval)
		synctest.Wait()
		settledIdentityCalls := backend.callCount("GetProviderIdentities")
		settledKeyCalls := backend.callCount("GetPublicIdentityKey")
		if rows := rows.get(); rows == nil || rows.Len() != 5 {
			t.Fatal("the app does not have the 5 providers")
		}
		// the first read, and the one after its tell
		if settledIdentityCalls != 2 || settledKeyCalls != 2 {
			t.Errorf("the app asked for the providers %d times and for its key %d times while nothing changed, want 2 of each",
				settledIdentityCalls, settledKeyCalls)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if calls := backend.callCount("GetProviderIdentities"); calls != settledIdentityCalls {
			t.Errorf("the app asked for the providers %d more times in a minute while nothing changed", calls-settledIdentityCalls)
		}
	})
}

// The same loop of the peer list: the peer view controller reads the peers in
// the tell itself.
func TestDeviceRemotePeerViewControllerEndsItsReadsWithSeveralPeers(t *testing.T) {
	peers := []*NetworkPeerRpc{}
	for i := range 4 {
		peers = append(peers, &NetworkPeerRpc{ClientId: connect.NewId(), ProvideEnabled: true, DeviceName: fmt.Sprintf("device %d", i)})
	}
	backend := &stormTestDeviceRpc{networkPeers: func(call int) *NetworkPeersRpc {
		return &NetworkPeersRpc{Connected: stormTestTurned(peers, call), DisconnectedCount: 1}
	}}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		vc := newPeerViewController(remote.ctx, remote)
		defer vc.Close()
		var redraws atomic.Int32
		sub := vc.AddPeersListener(stormTestListener(func() { redraws.Add(1) }))
		defer sub.Close()
		vc.Start()

		time.Sleep(time.Minute)
		synctest.Wait()
		if count := vc.GetPeerCount(); count != 4 {
			t.Fatalf("the app has %d peers, want 4", count)
		}
		// the first read only: a tell hands the view its peers
		// (PeerViewController.update); the empty list, then the peers
		if calls := backend.callCount("GetNetworkPeers"); calls != 1 {
			t.Errorf("the app asked for the peers %d times in a minute while nothing changed, want 1", calls)
		}
		if redraws := redraws.Load(); redraws != 2 {
			t.Errorf("the app drew the peers %d times while nothing changed, want 2", redraws)
		}
	})
}

// The contract details screen, which reads both directions at each tell, at
// most once a second: it read and drew every second with no traffic at all.
func TestDeviceRemoteContractDetailsEndTheirReadsWithSeveralContracts(t *testing.T) {
	contracts := []*ContractDetailsRpc{}
	for range 3 {
		contractId := connect.NewId()
		contracts = append(contracts, &ContractDetailsRpc{
			ContractId:            &contractId,
			ContractUsedByteCount: 1024,
			ContractByteCount:     4096,
			Status:                ContractStatusOpen,
		})
	}
	for _, provider := range []bool{false, true} {
		backend := &stormTestDeviceRpc{contractDetails: func(call int) []*ContractDetailsRpc {
			return stormTestTurned(contracts, call)
		}}
		egressMethod, ingressMethod := "GetEgressContractDetails", "GetIngressContractDetails"
		if provider {
			egressMethod, ingressMethod = "GetProviderEgressContractDetails", "GetProviderIngressContractDetails"
		}
		runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
			vc := newContractDetailsViewController(remote.ctx, remote, provider)
			defer vc.Close()
			vc.Start()

			time.Sleep(time.Minute)
			synctest.Wait()
			for _, method := range []string{egressMethod, ingressMethod} {
				// the first read, the recompute after its tell, and at most one
				// for the other direction's
				if calls := backend.callCount(method); calls < 1 || 3 < calls {
					t.Errorf("the contract details called %s %d times in a minute while nothing changed, want at most 3", method, calls)
				}
			}
		})
	}
}

// A change of provider identities is a provider that came or went, or a field
// of one, whether the app's read or the device's report brings it. The same
// providers in another order are none: nobody is told, the app keeps the list
// it has, and no request follows.
func TestDeviceRemoteTellsProviderIdentitiesOnlyWhenTheyChange(t *testing.T) {
	first := &ProviderIdentityRpc{ClientId: connect.NewId(), PublicKey: testing_identityKey(1)}
	second := &ProviderIdentityRpc{
		ClientId:            connect.NewId(),
		PublicKey:           testing_identityKey(2),
		PostQuantumVerified: true,
		PostQuantumKeyHash:  bytes.Repeat([]byte{2}, 32),
	}
	third := &ProviderIdentityRpc{ClientId: connect.NewId(), PublicKey: testing_identityKey(3)}
	fourth := &ProviderIdentityRpc{ClientId: connect.NewId(), PublicKey: testing_identityKey(4)}
	with := func(identity *ProviderIdentityRpc, change func(identity *ProviderIdentityRpc)) *ProviderIdentityRpc {
		changed := *identity
		change(&changed)
		return &changed
	}
	known := []*ProviderIdentityRpc{first, second, third}
	cases := []struct {
		name    string
		next    []*ProviderIdentityRpc
		changed bool
	}{
		{name: "the same", next: known},
		{name: "another order", next: []*ProviderIdentityRpc{third, first, second}},
		{name: "a provider came", changed: true, next: []*ProviderIdentityRpc{third, fourth, first, second}},
		{name: "a provider went", changed: true, next: []*ProviderIdentityRpc{third, first}},
		{name: "every provider went", changed: true, next: nil},
		{name: "a provider replaced another", changed: true, next: []*ProviderIdentityRpc{first, second, fourth}},
		{name: "a new key", changed: true, next: []*ProviderIdentityRpc{second, third, with(first, func(identity *ProviderIdentityRpc) {
			identity.PublicKey = testing_identityKey(8)
		})}},
		{name: "no longer post-quantum verified", changed: true, next: []*ProviderIdentityRpc{first, third, with(second, func(identity *ProviderIdentityRpc) {
			identity.PostQuantumVerified = false
		})}},
		{name: "another post-quantum key", changed: true, next: []*ProviderIdentityRpc{first, third, with(second, func(identity *ProviderIdentityRpc) {
			identity.PostQuantumKeyHash = bytes.Repeat([]byte{7}, 32)
		})}},
	}
	for _, reported := range []bool{false, true} {
		for _, c := range cases {
			name := "read: " + c.name
			if reported {
				name = "report: " + c.name
			}
			var answer stormTestShared[[]*ProviderIdentityRpc]
			answer.set(known)
			backend := &stormTestDeviceRpc{providerIdentities: func(int) []*ProviderIdentityRpc { return answer.get() }}
			runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
				var tells atomic.Int32
				sub := remote.AddProviderIdentityChangeListener(stormTestListener(func() {
					tells.Add(1)
					remote.GetProviderIdentities()
				}))
				defer sub.Close()
				remote.GetProviderIdentities()
				time.Sleep(2 * stormTestChangedInterval)
				synctest.Wait()
				if tells := tells.Load(); tells != 1 {
					t.Fatalf("%s: the listener was told %d times of the first providers, want 1", name, tells)
				}
				tells.Store(0)
				calls := backend.callCount("GetProviderIdentities")

				answer.set(c.next)
				if reported {
					if err := remote.reports.ProviderIdentitiesChanged(&DeviceProviderIdentities{ProviderIdentities: c.next}, nil); err != nil {
						t.Fatal(err)
					}
				} else {
					remote.GetProviderIdentities()
				}
				time.Sleep(2 * stormTestChangedInterval)
				synctest.Wait()

				wantTells, wantIdentities := 0, known
				if c.changed {
					wantTells, wantIdentities = 1, c.next
				}
				if tells := int(tells.Load()); tells != wantTells {
					t.Errorf("%s: the listener was told %d times, want %d", name, tells, wantTells)
				}
				// the read asked for here, and the listener's own
				wantCalls := wantTells
				if !reported {
					wantCalls += 1
				}
				if count := backend.callCount("GetProviderIdentities") - calls; count != wantCalls {
					t.Errorf("%s: %d requests followed, want %d", name, count, wantCalls)
				}
				remote.stateLock.Lock()
				identities := remote.lastProviderIdentities
				remote.stateLock.Unlock()
				same := slices.EqualFunc(identities, wantIdentities, func(identity *ProviderIdentity, want *ProviderIdentityRpc) bool {
					return identity.ClientId.toConnectId() == want.ClientId &&
						bytes.Equal(identity.PublicKey, want.PublicKey) &&
						identity.PostQuantumVerified == want.PostQuantumVerified &&
						bytes.Equal(identity.PostQuantumKeyHash, want.PostQuantumKeyHash)
				})
				if !same {
					t.Errorf("%s: the app does not have the providers it was told, in their order", name)
				}
			})
		}
	}
}

// A change whose tell ended with its connection is told by the next
// connection's report of the same providers or peers: the app is not left with
// the old ones because the remote already knew.
func TestDeviceRemoteTellsAChangeWhoseTellItsConnectionDropped(t *testing.T) {
	identities := stormTestProviderIdentities(3)(0)
	peers := &NetworkPeersRpc{Connected: []*NetworkPeerRpc{{ClientId: connect.NewId()}}}
	backend := &stormTestDeviceRpc{
		providerIdentities: func(int) []*ProviderIdentityRpc { return identities },
		networkPeers:       func(int) *NetworkPeersRpc { return peers },
	}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		var identityTells atomic.Int32
		identitySub := remote.AddProviderIdentityChangeListener(stormTestListener(func() { identityTells.Add(1) }))
		defer identitySub.Close()
		var peerTells atomic.Int32
		peerSub := remote.AddNetworkPeersChangeListener(stormTestListener(func() { peerTells.Add(1) }))
		defer peerSub.Close()

		// the connection ends between the reads and their tells
		remote.reports.Close()
		<-remote.reports.done
		remote.GetProviderIdentities()
		remote.GetNetworkPeers()
		synctest.Wait()
		if identityTells.Load() != 0 || peerTells.Load() != 0 {
			t.Fatal("the tells were not dropped: the test tells nothing")
		}

		reports := newDeviceRemoteRpc(remote.ctx, remote)
		remote.stateLock.Lock()
		remote.reports = reports
		remote.stateLock.Unlock()
		for range 2 {
			if err := reports.ProviderIdentitiesChanged(&DeviceProviderIdentities{ProviderIdentities: identities}, nil); err != nil {
				t.Fatal(err)
			}
			if err := reports.NetworkPeersChanged(&DeviceRemoteNetworkPeers{NetworkPeers: peers}, nil); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if identityTells := identityTells.Load(); identityTells != 1 {
			t.Errorf("the listener was told %d times of the providers after its first tell was dropped, want 1", identityTells)
		}
		if peerTells := peerTells.Load(); peerTells != 1 {
			t.Errorf("the listener was told %d times of the peers after its first tell was dropped, want 1", peerTells)
		}
	})
}

// The network's peers, as the identities: a change is a peer that came or went,
// a field of one, or the count of the disconnected ones, and not the order.
func TestDeviceRemoteTellsNetworkPeersOnlyWhenTheyChange(t *testing.T) {
	first := &NetworkPeerRpc{ClientId: connect.NewId(), ProvideEnabled: true, DeviceName: "first"}
	second := &NetworkPeerRpc{ClientId: connect.NewId(), DeviceName: "second"}
	third := &NetworkPeerRpc{ClientId: connect.NewId(), DeviceName: "third"}
	renamed := *second
	renamed.DeviceName = "renamed"
	known := &NetworkPeersRpc{Connected: []*NetworkPeerRpc{first, second}, DisconnectedCount: 1}
	cases := []struct {
		name  string
		next  *NetworkPeersRpc
		tells int
	}{
		{name: "another order", next: &NetworkPeersRpc{Connected: []*NetworkPeerRpc{second, first}, DisconnectedCount: 1}},
		{name: "a peer came", tells: 1, next: &NetworkPeersRpc{Connected: []*NetworkPeerRpc{second, third, first}, DisconnectedCount: 1}},
		{name: "a peer went", tells: 1, next: &NetworkPeersRpc{Connected: []*NetworkPeerRpc{second}, DisconnectedCount: 1}},
		{name: "a peer was renamed", tells: 1, next: &NetworkPeersRpc{Connected: []*NetworkPeerRpc{&renamed, first}, DisconnectedCount: 1}},
		{name: "one more disconnected", tells: 1, next: &NetworkPeersRpc{Connected: []*NetworkPeerRpc{first, second}, DisconnectedCount: 2}},
		{name: "no provider", tells: 1, next: nil},
	}
	for _, reported := range []bool{false, true} {
		for _, c := range cases {
			name := "read: " + c.name
			if reported {
				name = "report: " + c.name
			}
			var answer stormTestShared[*NetworkPeersRpc]
			answer.set(known)
			backend := &stormTestDeviceRpc{networkPeers: func(int) *NetworkPeersRpc { return answer.get() }}
			runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
				var tells atomic.Int32
				sub := remote.AddNetworkPeersChangeListener(stormTestListener(func() {
					tells.Add(1)
					remote.GetNetworkPeers()
				}))
				defer sub.Close()
				remote.GetNetworkPeers()
				time.Sleep(2 * stormTestChangedInterval)
				synctest.Wait()
				tells.Store(0)
				calls := backend.callCount("GetNetworkPeers")

				answer.set(c.next)
				wantCalls := c.tells
				if reported {
					if err := remote.reports.NetworkPeersChanged(&DeviceRemoteNetworkPeers{NetworkPeers: c.next}, nil); err != nil {
						t.Fatal(err)
					}
				} else {
					remote.GetNetworkPeers()
					wantCalls += 1
				}
				time.Sleep(2 * stormTestChangedInterval)
				synctest.Wait()
				if tells := int(tells.Load()); tells != c.tells {
					t.Errorf("%s: the listener was told %d times, want %d", name, tells, c.tells)
				}
				if count := backend.callCount("GetNetworkPeers") - calls; count != wantCalls {
					t.Errorf("%s: %d requests followed, want %d", name, count, wantCalls)
				}
			})
		}
	}
}

// The values the device reports that differ at nearly every read: the data
// shared, and the counts of the extenders and of the hotspot's devices. A
// listener that reads them back reads at the device's own pace, and still sees
// each count move.
func TestDeviceRemoteReadsAValueThatAlwaysDiffersAtTheDevicePace(t *testing.T) {
	cases := []struct {
		method string
		listen func(remote *DeviceRemote, listener stormTestListener) Sub
		read   func(remote *DeviceRemote) int64
	}{
		{
			method: "GetProvideShareStatus",
			listen: func(remote *DeviceRemote, listener stormTestListener) Sub {
				return remote.AddProvideShareStatusChangeListener(listener)
			},
			read: func(remote *DeviceRemote) int64 { return remote.GetProvideShareStatus().ByteCount },
		},
		{
			method: "GetExtenderStatus",
			listen: func(remote *DeviceRemote, listener stormTestListener) Sub {
				return remote.AddExtenderStatusChangeListener(listener)
			},
			read: func(remote *DeviceRemote) int64 { return int64(remote.GetExtenderStatus().EventCountLastMinute) },
		},
		{
			method: "GetExtenderProvideStatus",
			listen: func(remote *DeviceRemote, listener stormTestListener) Sub {
				return remote.AddExtenderProvideStatusChangeListener(listener)
			},
			read: func(remote *DeviceRemote) int64 { return int64(remote.GetExtenderProvideStatus().ConnectionCount) },
		},
		{
			method: "GetHotspotProxyDevices",
			listen: func(remote *DeviceRemote, listener stormTestListener) Sub {
				return remote.AddHotspotProxyDevicesChangeListener(listener)
			},
			read: func(remote *DeviceRemote) int64 { return remote.GetHotspotProxyDevices().TotalBytesUp },
		},
	}
	for _, c := range cases {
		backend := &stormTestDeviceRpc{count: func(call int) int64 { return 1000 * int64(1+call) }}
		runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
			var told stormTestTold[int64]
			sub := c.listen(remote, func() { told.add(c.read(remote)) })
			defer sub.Close()
			c.read(remote)

			const seconds = 30
			time.Sleep(seconds*time.Second + time.Second/2)
			synctest.Wait()
			// one at the start of each second, and the first
			if calls := backend.callCount(c.method); calls != seconds+1 {
				t.Errorf("%s: %d requests in %d seconds, want %d", c.method, calls, seconds, seconds+1)
			}
			seen := told.get()
			if len(seen) != seconds+1 || !slices.IsSorted(seen) || len(slices.Compact(slices.Clone(seen))) != len(seen) {
				t.Errorf("%s: the listener saw the count move %d times in %d seconds, want %d: %v", c.method, len(seen), seconds, seconds+1, seen)
			}
		})
	}
}

// A change the device does not report, made after the read that told the one
// before it, still reaches the listener, though the listener read nothing since
// and its last read was held back.
func TestDeviceRemoteTellsAChangeMadeAfterTheLastRead(t *testing.T) {
	var byteCount atomic.Int64
	byteCount.Store(1000)
	backend := &stormTestDeviceRpc{count: func(int) int64 { return byteCount.Load() }}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		var told stormTestTold[int64]
		var toldTimes stormTestTold[time.Time]
		sub := remote.AddProvideShareStatusChangeListener(stormTestListener(func() {
			told.add(remote.GetProvideShareStatus().ByteCount)
			toldTimes.add(time.Now())
		}))
		defer sub.Close()
		remote.GetProvideShareStatus()
		time.Sleep(stormTestChangedInterval / 2)
		synctest.Wait()
		if told := told.get(); !slices.Equal(told, []int64{1000}) {
			t.Fatalf("the listener was told %v, want the first count", told)
		}

		// the listener has read the value it was told, and reads no more
		changeTime := time.Now()
		byteCount.Store(2000)
		time.Sleep(time.Minute)
		synctest.Wait()
		if told := told.get(); !slices.Equal(told, []int64{1000, 2000}) {
			t.Fatalf("the listener was told %v, want the change after its last read too", told)
		}
		if late := toldTimes.get()[1].Sub(changeTime); stormTestChangedInterval < late {
			t.Errorf("the listener was told the change %s after it, want within %s", late, stormTestChangedInterval)
		}
	})
}

// A chart that samples a count once a second, as the throughput chart does,
// gets a new answer at every sample, though each read changed the count.
func TestDeviceRemoteReadsOnTimeForACallerAtTheDevicePace(t *testing.T) {
	backend := &stormTestDeviceRpc{}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		sub := remote.AddProvideShareStatusChangeListener(stormTestListener(func() {}))
		defer sub.Close()
		last := int64(-1)
		for i := range 120 {
			byteCount := remote.GetProvideShareStatus().ByteCount
			if 1 < i && byteCount != last+1 {
				t.Fatalf("sample %d answered %d after %d: a read was missed", i, byteCount, last)
			}
			last = byteCount
			time.Sleep(time.Second)
		}
	})
}

// A getter called as the run of the read before it ends, once the run has
// checked whether it runs again: the call starts a read. It was counted on the
// run that had ended, and the app kept the old value until it asked again.
func TestDeviceRemoteReadAskedForAsTheRunBeforeItEndsStarts(t *testing.T) {
	backend := &stormTestDeviceRpc{}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		var asked atomic.Bool
		remote.testingBackgroundChecked = func(string) {
			if asked.CompareAndSwap(false, true) {
				remote.GetProvideShareStatus()
			}
		}
		remote.GetProvideShareStatus()
		time.Sleep(time.Minute)
		synctest.Wait()
		if calls := backend.callCount("GetProvideShareStatus"); calls != 2 {
			t.Errorf("%d reads, want the first and the one asked for as it ended", calls)
		}
	})
}

// What the device does not report, a read does not tell: the rates and queues
// beside the transport delay's levels, and the dns resolver's blocked count.
// The getters answer them, and a change of what is reported is told.
func TestDeviceRemoteTellsNoMeasurementTheDeviceDoesNotReport(t *testing.T) {
	backend := &stormTestDeviceRpc{}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		var delayTells atomic.Int32
		delaySub := remote.AddTransportDelayChangeListener(stormTestListener(func() {
			delayTells.Add(1)
			remote.GetTransportDelay()
		}))
		defer delaySub.Close()
		var dnsTells atomic.Int32
		dnsSub := remote.AddDnsResolverStatusChangeListener(stormTestListener(func() {
			dnsTells.Add(1)
			remote.GetDnsResolverStatus()
		}))
		defer dnsSub.Close()
		for range 5 {
			remote.GetTransportDelay()
			remote.GetDnsResolverStatus()
			time.Sleep(2 * stormTestChangedInterval)
			synctest.Wait()
		}
		// the level and the state of the first answers
		if delayTells := delayTells.Load(); delayTells != 1 {
			t.Errorf("the listener was told %d times of one transport delay level, want 1", delayTells)
		}
		if dnsTells := dnsTells.Load(); dnsTells != 1 {
			t.Errorf("the listener was told %d times of one dns resolver state, want 1", dnsTells)
		}
		// five reads of the app's, and the listener's one
		for _, method := range []string{"GetTransportDelay", "GetDnsResolverStatus"} {
			if calls := backend.callCount(method); calls != 6 {
				t.Errorf("%s was called %d times, want 6", method, calls)
			}
		}
		if bitsPerSecond := remote.GetTransportDelay().DownBitsPerSecond; bitsPerSecond != 6 {
			t.Errorf("the getter answered the rate %d, want the last read's 6", bitsPerSecond)
		}
		if blockedCount := remote.GetDnsResolverStatus().BlockedCount; blockedCount != 5 {
			t.Errorf("the getter answered a blocked count of %d, want the last read's 5", blockedCount)
		}
	})
}

// A provider in two windows has an event of each window client, which can have
// become routing-eligible in the same millisecond. They are listed in one
// order, which the events' map does not choose.
func TestConnectedProviderLocationsOfOneProviderKeepTheirOrder(t *testing.T) {
	providerId := connect.NewId()
	eventTime := time.UnixMilli(1_700_000_000_000)
	providerEvents := map[connect.Id]*connect.ProviderEvent{}
	for i := range 6 {
		clientId := connect.NewId()
		providerEvents[clientId] = &connect.ProviderEvent{
			EventTime:      eventTime,
			ClientId:       clientId,
			State:          connect.ProviderStateAdded,
			EgressClientId: providerId,
			Location:       &connect.ProviderLocation{City: fmt.Sprintf("city %d", i)},
		}
	}
	cities := func() []string {
		cities := []string{}
		for _, location := range deriveConnectedProviderLocations(providerEvents).getAll() {
			cities = append(cities, location.City)
		}
		return cities
	}
	first := cities()
	if len(first) != 6 {
		t.Fatalf("%d locations, want 6", len(first))
	}
	for i := range 64 {
		if next := cities(); !slices.Equal(next, first) {
			t.Fatalf("derivation %d lists %v, want %v", i, next, first)
		}
	}
}

// A call logs nothing while level 1 is off, in either direction, and a failed
// one its error.
func TestDeviceRpcLogsACallOnlyWhenItFails(t *testing.T) {
	backend := &stormTestDeviceRpc{}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		log := &testingDeviceRpcAttemptLogger{}
		remote.service.log = log
		cleanup := func() {}
		if _, err := rpcCallNoArg[*TransportDelay](remote.service, "DeviceLocalRpc.GetTransportDelay", cleanup); err != nil {
			t.Fatal(err)
		}
		if err := rpcCallVoid(remote.service, "DeviceLocalRpc.AddNetworkPeersChangeListener", connect.NewId(), cleanup); err != nil {
			t.Fatal(err)
		}
		if !(&DeviceLocalRpc{}).reverseCallOn(remote.service, "DeviceLocalRpc.AddNetworkPeersChangeListener", connect.NewId(), new(RpcVoid)) {
			t.Fatal("the reverse call failed")
		}
		if 0 < len(log.lines) {
			t.Errorf("calls that succeeded logged %q, want nothing", log.lines)
		}
		if _, err := rpcCallNoArgAllowMissingMethod[bool](remote.service, "DeviceLocalRpc.NoSuchMethod", cleanup); err == nil {
			t.Fatal("a call of no method succeeded")
		}
		if len(log.lines) != 1 {
			t.Errorf("a failed call logged %q, want its error alone", log.lines)
		}
	})
}
