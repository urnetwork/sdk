//go:build !ios_extension && !js && !sidecar_http

package sdk

import (
	"bytes"
	"net"
	"net/rpc"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// Exercise the exact VPN role, local caller and private wire. The
// responder can invalidate the device generation before replying.
type testingHarnessRouteRpc struct {
	local  *DeviceLocalRpc
	remote *DeviceRemote
	rotate bool
}

// The simulated invalidation runs between reading and delivering the reply.
func (self *testingHarnessRouteRpc) HarnessRoute(args *DeviceHarnessRouteArgs, reply *sidecardevice.BridgeSshRoute) error {
	if err := self.local.HarnessRoute(args, reply); err != nil {
		return err
	}
	if self.rotate {
		self.remote.stateLock.Lock()
		self.remote.deviceGeneration = "new"
		self.remote.stateLock.Unlock()
	}
	return nil
}

// A private, in-memory service with no device socket or fallback.
func testingHarnessRouteRemote(t *testing.T, local *DeviceLocal, rotate bool) *DeviceRemote {
	t.Helper()
	client, server := net.Pipe()
	service := &rpcClient{ctx: t.Context(), log: connect.DefaultLogger(), timeout: 10 * time.Second, closeClient: client.Close, client: newDeviceRpcClient(client)}
	remote := testingCheckedLocationRemote(service)
	remote.hasDeviceGeneration = true
	remote.deviceGeneration = "original"
	endpoint := &testingHarnessRouteRpc{local: &DeviceLocalRpc{ctx: t.Context(), deviceLocal: local}, remote: remote, rotate: rotate}
	serverRpc := rpc.NewServer()
	if err := serverRpc.RegisterName("DeviceLocalRpc", endpoint); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); serverRpc.ServeConn(server) }()
	t.Cleanup(func() {
		service.Close()
		client.Close()
		server.Close()
		testingAwaitCheckedLocation(t, done)
	})
	return remote
}

// Verify the actual posture installation and tunnel, exact peer and
// service lifetime. A changing remote cannot answer the original ask.
func TestDeviceHarnessRoute(t *testing.T) {
	role := newTestingDeviceRole(t)
	local := role.device(t, nil)
	local.bridgeOwner.operationLock.Lock()
	local.bridgeOwner.settings = deviceBridgeHostingSettings(local.bridgeOwner.settings, true)
	local.bridgeOwner.operationLock.Unlock()
	peer := sidecar.NewId()
	network := sidecar.Id(role.vectors.networkId())
	rules := testingBridgeRules()
	rules.Entries = append(rules.Entries, &bridge.BridgeRuleEntry{
		Prefix: &bridge.BridgeIpv4Prefix{Address: 0x64400709, Length: 32}, Kind: bridge.BridgeRuleEntryKind_BRIDGE_RULE_ENTRY_KIND_LINK,
		Links: []*bridge.BridgeRuleLink{{TargetSidecarId: peer.Bytes(), TargetClientId: sidecar.NewId().Bytes(), TargetMemberId: sidecar.NewId().Bytes(), TargetIdentityKeySha256: bytes.Repeat([]byte{8}, bridge.SigningKeyHashSize), Weight: 1}},
	})
	role.enforce(t, local, rules)
	ctx := t.Context()
	if _, err := readAppHarnessRoute(ctx, local, network, peer); err == nil {
		t.Fatal("answered before the tunnel started")
	}
	local.SetTunnelStarted(true)
	direct, err := readAppHarnessRoute(ctx, local, network, peer)
	if err != nil || !direct.Current() || direct.Address.String() != "100.64.7.9:22" {
		t.Fatalf("local route: %v %v", direct, err)
	}
	if _, err := readAppHarnessRoute(ctx, local, sidecar.NewId(), peer); err == nil {
		t.Fatal("wrong network")
	}
	if _, err := readAppHarnessRoute(ctx, local, network, sidecar.NewId()); err == nil {
		t.Fatal("wrong peer")
	}
	if _, err := local.harnessRoute(&DeviceHarnessRouteArgs{NetworkId: connect.Id(network), TargetSidecarId: connect.Id(peer), Role: "enclave"}); err == nil {
		t.Fatal("device route used for an enclave")
	}
	remote := testingHarnessRouteRemote(t, local, false)
	paired, err := readAppHarnessRoute(ctx, remote, network, peer)
	if err != nil || paired.Address != direct.Address || !paired.Current() {
		t.Fatalf("private channel: %v", err)
	}
	if _, err := readAppHarnessRoute(ctx, testingHarnessRouteRemote(t, local, true), network, peer); err == nil {
		t.Fatal("mid-call device replacement")
	}
	remote.stateLock.Lock()
	remote.browserService = remote.service
	remote.service = nil
	remote.stateLock.Unlock()
	if paired.Current() {
		t.Fatal("browser replaced the original device")
	}
	local.SetTunnelStarted(false)
	if direct.Current() {
		t.Fatal("retained a route with the tunnel down")
	}
}

// An old receiver knows no such operation. Do not retry a different
// method, synthesize a default route or use a disconnected device.
func TestDeviceHarnessRouteOldReader(t *testing.T) {
	service := testingCheckedLocationService(t, t.Context(), &testingCheckedLocationRpc{})
	remote := testingCheckedLocationRemote(service)
	remote.hasDeviceGeneration = true
	if _, err := readAppHarnessRoute(t.Context(), remote, sidecar.NewId(), sidecar.NewId()); err == nil {
		t.Fatal("older VPN gave a role witness")
	}
}

// A typed role and signed compile are both mandatory, including
// on the private paired channel through the real VPN posture.
func TestDeviceHarnessEnclaveRoute(t *testing.T) {
	role := newTestingDeviceRole(t)
	local := role.device(t, nil)
	local.bridgeOwner.operationLock.Lock()
	local.bridgeOwner.settings = deviceBridgeHostingSettings(local.bridgeOwner.settings, true)
	local.bridgeOwner.operationLock.Unlock()
	peer := sidecar.NewId()
	network := sidecar.Id(role.vectors.networkId())
	rules := testingBridgeRules()
	rules.HarnessTargets = []*bridge.BridgeRuleEntry{{
		Prefix: &bridge.BridgeIpv4Prefix{Address: 0x64400909, Length: 32}, Kind: bridge.BridgeRuleEntryKind_BRIDGE_RULE_ENTRY_KIND_LINK,
		Links: []*bridge.BridgeRuleLink{{TargetSidecarId: peer.Bytes(), TargetClientId: sidecar.NewId().Bytes(), TargetIdentityKeySha256: bytes.Repeat([]byte{8}, bridge.SigningKeyHashSize), Weight: 1}},
	}}
	role.enforce(t, local, rules)
	sink := &deviceForwardSink{role: &deviceLocalForwarding{networkId: connect.Id(network), hosting: true, host: &deviceLocalForwardingHost{owner: local.bridgeOwner}}}
	if !sink.SupportsDedicatedHarness() {
		t.Fatal("current host could not accept the typed rules")
	}
	sink.role.hosting = false
	if sink.SupportsDedicatedHarness() {
		t.Fatal("provider received private rules")
	}
	sink.role.hosting = true
	sink.role.networkId = connect.Id(sidecar.NewId())
	if sink.SupportsDedicatedHarness() {
		t.Fatal("other network received private rules")
	}
	ctx := t.Context()
	if _, err := readAppHarnessRole(ctx, local, network, peer, true); err == nil {
		t.Fatal("no tunnel")
	}
	local.SetTunnelStarted(true)
	for _, device := range []sidecarListenersDevice{local, testingHarnessRouteRemote(t, local, false)} {
		if _, err := readAppHarnessRoute(ctx, device, network, peer); err == nil {
			t.Fatal("enclave route used for an ordinary device")
		}
		if _, err := readAppHarnessRole(ctx, device, network, sidecar.NewId(), true); err == nil {
			t.Fatal("other peer")
		}
		direct, err := readAppHarnessRole(ctx, device, network, peer, true)
		if err != nil || direct == nil || !direct.Agents || !direct.Current() || direct.Address.String() != "100.64.9.9:22" || !bytes.Equal(direct.Link.GetTargetSidecarId(), peer.Bytes()) || len(direct.Link.GetTargetMemberId()) != 0 {
			t.Fatalf("private route: %v %v", direct, err)
		}
	}
	if _, err := readAppHarnessRole(ctx, testingHarnessRouteRemote(t, local, true), network, peer, true); err == nil {
		t.Fatal("mid-call device replacement")
	}
}
