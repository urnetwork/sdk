//go:build !js

package sdk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// How long a test waits on a Sidecar before calling itself broken. Every wait is on an event or a channel.
var testSidecarTimeout = testingScaled(30 * time.Second)

// Answers every request 503, so a test's Forwarders follow nothing and dial nothing real.
type testingForwardTransport struct{}

func (self testingForwardTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Body != nil {
		request.Body.Close()
	}
	return &http.Response{
		StatusCode: 503,
		Status:     "503 Service Unavailable",
		Header:     http.Header{},
		Body:       io.NopCloser(bytes.NewReader(nil)),
		Request:    request,
	}, nil
}

// Answers a read of the config log with a page that has nothing after the reader's pin, and every other request 503.
type testingForwardEmptyLogTransport struct{}

func (self testingForwardEmptyLogTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet || !strings.HasSuffix(request.URL.Path, "/network/config/projection") {
		return testingForwardTransport{}.RoundTrip(request)
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"entries":[],"rows":[],"more":false}`)),
		Request:    request,
	}, nil
}

// A device role with forwarding on: the VPN component's key store and its own directory.
type testingForwardDevice struct {
	role      *testingDeviceRole
	store     *testingForwardKeyStore
	stateDir  string
	identity  *testingForwardIdentity
	transport http.RoundTripper
	// the role's clock, nil for real time
	clock sidecar.Clock
}

func newTestingForwardDevice(t *testing.T) *testingForwardDevice {
	t.Helper()
	return &testingForwardDevice{
		role:      newTestingDeviceRole(t),
		store:     newTestingForwardKeyStore(),
		stateDir:  t.TempDir(),
		identity:  newTestingForwardIdentity(t),
		transport: testingForwardTransport{},
	}
}

// A device on the role's space with forwarding on, settings adjusted by adjust.
func (self *testingForwardDevice) device(t *testing.T, adjust func(settings *DeviceLocalSettings)) *DeviceLocal {
	t.Helper()
	return self.role.device(t, func(settings *DeviceLocalSettings) {
		settings.ForwardStateDir = self.stateDir
		settings.SetForwardKeyStore(self.store)
		settings.testingForwardingDeps = func(deps *deviceForwardingDeps) {
			deps.apiUrl = "https://api.forward.test"
			deps.platformUrl = "wss://platform.forward.test"
			deps.transport = self.transport
			deps.clock = self.clock
		}
		if adjust != nil {
			adjust(settings)
		}
	})
}

// The vectors' network's Pending, naming this test's identity.
func (self *testingForwardDevice) pending() *bridge.Pending {
	return self.identity.pending(self.role.vectors.networkId(), self.role.vectors.pending.GetGenesisSha256())
}

// keys then a hand-off for networkId through device's forwarding host, change altering the hand-off.
func (self *testingForwardDevice) setUp(t *testing.T, device *DeviceLocal, pending *bridge.Pending, change *testingForwardHandOffChange) error {
	t.Helper()
	networkId := connect.Id(pending.GetNetworkId())
	keys, err := device.forwardingHost().keys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	return device.forwardingHost().handOff(self.identity.handOff(t, keys, pending, change))
}

// Waits until networkId's Forwarder has run its start, which anchors a legacy posture: a witness is answered only
// once its loop runs.
func testingForwardStarted(t *testing.T, device *DeviceLocal, networkId connect.Id) {
	t.Helper()
	if err := device.forwardingHost().witness(networkId, nil, false, nil); err != nil {
		t.Fatalf("no forwarder answered: %v", err)
	}
}

// The device refuses a hand-off with invalid anchors, keys, signer, host or token before storing the setup or
// token, listing its network, or advancing its posture.
func TestForwardHandOffNamingOtherKeysRefused(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	otherSigner := bridge.TestSigningKey("another forward identity")
	// another forwarding key, a double signing key as every forwarding key is
	otherForwardKey, err := bridge.NewSigningKey(bytes.Repeat([]byte{0x6f}, bridge.SigningKeySeedSize))
	if err != nil {
		t.Fatal(err)
	}
	otherReader := make([]byte, 1216)
	for name, change := range map[string]*testingForwardHandOffChange{
		"another forwarding key": {forwardPublicKey: otherForwardKey.PublicKey()},
		"another reader key":     {readerXwingPublicKey: otherReader},
		"forward names another":  {forwardSidecarId: connect.NewId().Bytes()},
		"another host client":    {hostClientId: connect.NewId().Bytes(), hostClientPublicKey: otherKey.Public().(ed25519.PublicKey)},
		"signed by another key":  {signer: otherSigner},
		"signed by another id":   {signerId: connect.NewId().Bytes()},
		"nonempty signer key id": {signerKeyId: testingForwardKeyHash(otherSigner.PublicKey())},
		"another signed network": {headerNetworkId: connect.NewId().Bytes()},
		"another delegation id":  {pendingDelegationId: testingForwardKeyHash(otherSigner.PublicKey())},
		"no delegation id":       {pendingDelegationId: []byte{}},
	} {
		if err := forward.setUp(t, device, forward.pending(), change); !errors.Is(err, errDeviceForwardHandOffRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	keys, err := device.forwardingHost().keys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	for _, testCase := range []struct {
		name   string
		change func(*bridge.ForwardingHandOff)
	}{
		{name: "another key set", change: func(handOff *bridge.ForwardingHandOff) {
			handOff.KeySetId = connect.NewId().Bytes()
		}},
		{name: "no token", change: func(handOff *bridge.ForwardingHandOff) {
			handOff.ForwardClientJwt = ""
		}},
		{name: "a short Genesis hash", change: func(handOff *bridge.ForwardingHandOff) {
			handOff.Pending.GenesisSha256 = handOff.GetPending().GetGenesisSha256()[:1]
		}},
		{name: "a filing pin at position zero", change: func(handOff *bridge.ForwardingHandOff) {
			handOff.DelegationAt.Version = 0
		}},
		{name: "a short filing chain", change: func(handOff *bridge.ForwardingHandOff) {
			handOff.DelegationAt.Chain = handOff.GetDelegationAt().GetChain()[:1]
		}},
		{name: "a name zone that is no label under a root", change: func(handOff *bridge.ForwardingHandOff) {
			handOff.NameZones = []string{"zone.example."}
		}},
		{name: "more name zones than a role takes", change: func(handOff *bridge.ForwardingHandOff) {
			for i := range sidecar.DefaultForwarderSettings(deviceForwarderHostClass()).NameZoneMaxCount + 1 {
				handOff.NameZones = append(handOff.NameZones, fmt.Sprintf("net%d.zone.example", i))
			}
		}},
	} {
		handOff := forward.identity.handOff(t, keys, forward.pending(), nil)
		testCase.change(handOff)
		if err := device.forwardingHost().handOff(handOff); !errors.Is(err, errDeviceForwardHandOffRefused) {
			t.Errorf("%s: %v", testCase.name, err)
		}
	}
	role, _ := device.forwardingHost().role(networkId, false)
	if token, _ := role.keys.token(); token != "" {
		t.Error("a refused hand-off's token was kept")
	}
	if networkIds, _ := device.forwardingHost().networks.list(); len(networkIds) != 0 {
		t.Errorf("a refused hand-off listed %v", networkIds)
	}
	if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PostureLegacy {
		t.Errorf("a refused hand-off left the posture %v", state)
	}
}

// A hand-off accepted keeps F's token in the key store and the hand-off without it sealed, records the Delegation beside
// next, lists the network, and the Forwarder anchors the posture; a restart restores it pending from the sealed store
// before the first packet, and the key set is promoted only by a state that shows the Delegation live.
func TestForwardHandOffAnchorsThePostureAndSurvivesARestart(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
		t.Fatalf("after the hand-off the posture is %v", state)
	}
	role, _ := device.forwardingHost().role(networkId, false)
	if token, _ := role.keys.token(); token == "" {
		t.Error("F's token was not kept")
	}
	setup, err := role.readSetup()
	if err != nil || setup == nil || setup.GetForwardClientJwt() != "" || len(setup.GetSignedDelegation()) == 0 {
		t.Errorf("the kept setup %v, %v", setup, err)
	}
	status := role.status()
	if status.KeySet != deviceForwardKeySetDelegated || !status.Hosting || status.Posture != sidecardevice.PosturePending {
		t.Errorf("status %+v", status)
	}
	if role.checkPromotion() {
		t.Error("the set was promoted with no state showing its Delegation")
	}
	if _, _, ok := role.keys.Delegation(); ok {
		t.Error("a set not yet promoted signs")
	}
	for _, path := range []string{"posture", "setup"} {
		matches, _ := filepath.Glob(filepath.Join(forward.stateDir, deviceForwardDirectoryName, "*", path+"*"))
		if len(matches) == 0 {
			t.Errorf("no %s record under the component's directory", path)
		}
	}
	if _, err := os.Stat(forward.role.postureDirectory()); !errors.Is(err, os.ErrNotExist) {
		t.Error("the posture went under the network space's storage, beside the app's")
	}
	testingJoinDeviceRole(t, device)

	restarted := forward.device(t, nil)
	if state := restarted.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
		t.Errorf("after a restart the posture is %v", state)
	}
	if restarted.sendRoute.Load().bridge == nil {
		t.Error("the restored posture is not in the first send route")
	}
}

// A set handed off becomes current with the compile that shows its Delegation live, which the Forwarder tells the role of,
// and not a check interval later: a posture has its new state before any status shows its compile, so a look at the
// status from the sink finds nothing and the role's links would be refused until the next look (4.2.6's C8). The clock
// stands still, so no interval ends here.
func TestForwardKeySetIsCurrentWithTheCompileThatShowsIt(t *testing.T) {
	forward := newTestingForwardDevice(t)
	forward.clock = newTestingForwardClock(time.Now())
	built := make(chan *sidecar.ForwarderArgs, 1)
	device := forward.device(t, func(settings *DeviceLocalSettings) {
		deps := settings.testingForwardingDeps
		settings.testingForwardingDeps = func(forwardingDeps *deviceForwardingDeps) {
			deps(forwardingDeps)
			forwardingDeps.testingForwarderArgs = func(args *sidecar.ForwarderArgs) { built <- args }
		}
	})
	networkId, vectors := forward.role.vectors.networkId(), forward.role.vectors
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	args := <-built
	role, _ := device.forwardingHost().role(networkId, false)
	setup, err := role.readSetup()
	if err != nil {
		t.Fatal(err)
	}
	delegationId, err := sidecar.DelegationId(setup.GetSignedDelegation())
	if err != nil {
		t.Fatal(err)
	}

	log := vectors.log(1, 6)
	if err := args.Sink.SetState(vectors.state(t, 6, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatal(err)
	}
	decision := args.Sink.Decision()
	if decision.State != sidecar.BridgeSinkEnforcing || decision.StatePin.GetVersion() < setup.GetDelegationAt().GetVersion() {
		t.Fatalf("CONTROL FAILED: after its state the sink reads %+v, the Delegation filed at %v", decision, setup.GetDelegationAt())
	}
	if _, _, current := role.keys.Delegation(); current || role.checkPromotion() {
		t.Fatal("CONTROL FAILED: the set is current with no status that shows the compile")
	}

	args.Compiled(sidecar.ForwarderStatus{Decision: decision, CompiledPin: decision.StatePin})
	if _, _, current := role.keys.Delegation(); current {
		t.Fatal("a compile that shows no Delegation made the set current")
	}
	args.Compiled(sidecar.ForwarderStatus{Decision: decision, CompiledPin: decision.StatePin, ForwardDelegationId: delegationId[:]})
	if current, _, ok := role.keys.Delegation(); !ok || current != delegationId {
		t.Fatalf("with the compile that shows its Delegation the set is not current: %x, %v", current, ok)
	}
	if status := role.status(); status.KeySet != deviceForwardKeySetActive {
		t.Errorf("the role shows the key set %q", status.KeySet)
	}
}

// The zones a component's names answer under come with the hand-off, are kept with it across a restart, and change alone
// once the network's label lands or its alias moves; the Forwarder running takes each. A hand-off that names none, as an
// older sidecar role's, starts with none, and after one that named some leaves those answering. Zones before a hand-off,
// none at all, or in a form no zone has are refused and change nothing.
func TestForwardNameZonesAreKeptAndReplaced(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	labelZone, aliasZone, nextAliasZone := "a7q2m9x4k1.zone.example", "team-alpha.zone.example", "team-omega.zone.example"
	hand := func(device *DeviceLocal, zones ...string) error {
		return device.forwardingNameZones(&DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: zones})
	}
	if err := hand(device, labelZone); err == nil {
		t.Fatal("a component with no hand-off took name zones")
	}
	// the zones the store keeps and those the running Forwarder answers under, which are always the same
	held := func(device *DeviceLocal) []string {
		t.Helper()
		testingForwardStarted(t, device, networkId)
		role, _ := device.forwardingHost().role(networkId, false)
		setup, err := role.readSetup()
		if err != nil || setup == nil {
			t.Fatalf("the kept setup: %v, %v", setup, err)
		}
		zonesOf := func(names *sidecar.BridgeNameZones) []string {
			if names == nil {
				return nil
			}
			return names.Zones
		}
		role.stateLock.Lock()
		sealed := role.sealed
		role.stateLock.Unlock()
		kept := zonesOf(role.keptNameZones(sealed))
		if running := zonesOf(role.currentForwarder().NameZones()); !slices.Equal(running, kept) {
			t.Fatalf("the forwarder answers under %v, the store keeps %v", running, kept)
		}
		return kept
	}
	handOff := func(zones ...string) {
		t.Helper()
		keys, err := device.forwardingHost().keys(networkId)
		if err != nil {
			t.Fatal(err)
		}
		handOff := forward.identity.handOff(t, keys, forward.pending(), nil)
		handOff.NameZones = zones
		if err := device.forwardingHost().handOff(handOff); err != nil {
			t.Fatal(err)
		}
	}
	handOff()
	if zones := held(device); len(zones) != 0 {
		t.Fatalf("an old hand-off names %v", zones)
	}
	if err := hand(device, labelZone); err != nil || !slices.Equal(held(device), []string{labelZone}) {
		t.Fatalf("the label's landing left %v: %v", held(device), err)
	}
	handOff()
	if zones := held(device); !slices.Equal(zones, []string{labelZone}) {
		t.Fatalf("a hand-off that names none left %v", zones)
	}
	handOff(labelZone, aliasZone)
	for _, refused := range [][]string{{}, {"Net.zone.example"}, {labelZone, labelZone}} {
		if err := hand(device, refused...); !errors.Is(err, sidecar.ErrForwarderNameZones) {
			t.Errorf("%q was answered %v", refused, err)
		}
	}
	if zones := held(device); !slices.Equal(zones, []string{labelZone, aliasZone}) {
		t.Fatalf("after the refusals the zones are %v", zones)
	}
	rpc := &DeviceLocalRpc{deviceLocal: device}
	if err := rpc.ForwardingNameZones(nil, nil); err == nil {
		t.Error("name zones for no network were taken")
	}
	if err := rpc.ForwardingNameZones(&DeviceRemoteForwardingNameZones{NetworkId: networkId, Zones: []string{labelZone, nextAliasZone}}, nil); err != nil {
		t.Fatal(err)
	}
	if zones := held(device); !slices.Equal(zones, []string{labelZone, nextAliasZone}) {
		t.Fatalf("after the alias moved the zones are %v", zones)
	}
	testingJoinDeviceRole(t, device)
	if zones := held(forward.device(t, nil)); !slices.Equal(zones, []string{labelZone, nextAliasZone}) {
		t.Fatalf("after a restart the zones are %v", zones)
	}
}

// A sealed record with a flipped byte, or a key store that cannot answer, restores the posture pending, never legacy,
// and nothing is reset.
func TestForwardDamagedStoreRestoresPending(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	testingJoinDeviceRole(t, device)

	forward.store.setMode(testingForwardKeyStoreLocked)
	locked := forward.device(t, nil)
	if state := locked.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
		t.Errorf("with the key store locked the posture is %v", state)
	}
	testingJoinDeviceRole(t, locked)
	forward.store.setMode(testingForwardKeyStoreWorking)

	matches, _ := filepath.Glob(filepath.Join(forward.stateDir, deviceForwardDirectoryName, "*", "posture", "*"))
	if len(matches) == 0 {
		t.Fatal("CONTROL FAILED: no posture record to damage")
	}
	for _, path := range matches {
		onDisk, _ := os.ReadFile(path)
		onDisk[len(onDisk)-1] ^= 1
		os.WriteFile(path, onDisk, 0600)
	}
	damaged := forward.device(t, nil)
	if state := damaged.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
		t.Errorf("with a damaged record the posture is %v", state)
	}
}

// States move the posture through the sink and raise the floor; a copy of the store put back from below the floor is
// pending (store_rolled_back), never the older state.
func TestForwardRolledBackStoreRestoresPending(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	vectors := forward.role.vectors
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	role.stop()
	stateLog := func(from uint64, through uint64) *sidecar.BridgeStateLog {
		log := vectors.log(from, through)
		return &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}
	}
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), stateLog(1, 3)); err != nil {
		t.Fatalf("state 3: %v", err)
	}
	if decision := role.sink.Decision(); decision.State != sidecar.BridgeSinkEnforcing || decision.StatePin.GetVersion() != 3 {
		t.Fatalf("after state 3 the sink reads %+v", decision)
	}
	directory := filepath.Join(forward.stateDir, deviceForwardDirectoryName)
	copied := t.TempDir()
	if err := os.CopyFS(copied, os.DirFS(directory)); err != nil {
		t.Fatal(err)
	}
	if err := role.sink.SetState(vectors.state(t, 6, testingBridgeRules()), stateLog(1, 6)); err != nil {
		t.Fatalf("state 6: %v", err)
	}
	if n, _, _ := role.keys.floor(deviceForwardFloorItem).Load(); n != 6 {
		t.Errorf("the floor stands at %d after state 6", n)
	}
	testingJoinDeviceRole(t, device)
	os.RemoveAll(directory)
	if err := os.CopyFS(directory, os.DirFS(copied)); err != nil {
		t.Fatal(err)
	}
	restored := forward.device(t, nil)
	decision := restored.bridgeOwner.roleDecision(networkId)
	if decision.State != sidecardevice.PosturePending {
		t.Errorf("a store put back below the floor restored %v", decision.State)
	}
}

// Answers a projection read as api does for a network whose own devices hold its log.
type testingLocalStoreProjection struct{}

func (self testingLocalStoreProjection) ReadConfigProjection(ctx context.Context, after uint64) (*sidecar.ConfigProjection, error) {
	return nil, &sidecar.SidecarApiError{Status: http.StatusConflict, Code: "local_store"}
}

// Answers a projection read as api does for a network whose log it serves, with nothing past the position asked for.
type testingHostedProjection struct{}

func (self testingHostedProjection) ReadConfigProjection(ctx context.Context, after uint64) (*sidecar.ConfigProjection, error) {
	return &sidecar.ConfigProjection{}, nil
}

// Has role's feed hear api's local_store marker through its own reader, then stops the Forwarder, so nothing but the
// test moves the posture. Answers the feed, which the stopped role no longer shows.
func testingForwardMarkLocal(t *testing.T, role *deviceLocalForwarding) *sidecar.ForwarderCommunity {
	t.Helper()
	_, community := role.currentCommunity()
	if community == nil {
		t.Fatal("no feed runs for the network")
	}
	community.Projection(testingLocalStoreProjection{}).ReadConfigProjection(context.Background(), 0)
	if !community.Community() {
		t.Fatal("CONTROL FAILED: the feed did not take api's marker")
	}
	role.stop()
	return community
}

// The names under the network's directory that match pattern.
func (self *testingForwardDevice) records(pattern string) []string {
	matches, _ := filepath.Glob(filepath.Join(self.stateDir, deviceForwardDirectoryName, "*", pattern))
	return matches
}

// A phone whose VPN ran on its own island joins another store of its Community network: the hand-off anchored there
// takes a posture and records of that store's, pending, with the island's floor left behind, and a restart restores it.
// The island's posture is found again as it was left, floor and all, if the phone goes back, and the sidecar's own
// sign-out leaves nothing of either.
func TestForwardMovesToAnotherStoreOfItsNetworkAndBack(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	vectors := forward.role.vectors
	networkId := vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	testingForwardMarkLocal(t, role)
	log := vectors.log(1, 3)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatal(err)
	}

	joined := bytes.Repeat([]byte{0x5a}, sha256.Size)
	if err := forward.setUp(t, device, forward.identity.pending(networkId, joined), nil); err != nil {
		t.Fatalf("the hand-off of the store the phone joined: %v", err)
	}
	testingForwardStarted(t, device, networkId)
	anchored := func(device *DeviceLocal, genesisSha256 []byte) *deviceLocalForwarding {
		t.Helper()
		role, _ := device.forwardingHost().role(networkId, false)
		setup, err := role.readSetup()
		if err != nil || !bytes.Equal(setup.GetPending().GetGenesisSha256(), genesisSha256) {
			t.Fatalf("the kept hand-off is anchored at %x, %v", setup.GetPending().GetGenesisSha256(), err)
		}
		return role
	}
	role = anchored(device, joined)
	if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
		t.Errorf("in the store joined the posture is %v", state)
	}
	if device.sendRoute.Load().bridge == nil {
		t.Error("the moved posture is not in the send route")
	}
	if n, _, err := role.keys.floor(role.floorItem).Load(); n != 0 || err != nil {
		t.Errorf("the store joined starts at the floor %d, %v", n, err)
	}
	if n, _, _ := role.keys.floor(deviceForwardFloorItem).Load(); n != 3 {
		t.Errorf("the store left keeps the floor %d", n)
	}
	if records := forward.records("at-5a5a5a5a5a5a5a5a-posture/*"); len(records) == 0 {
		t.Error("the store joined has no posture record of its own")
	}
	testingJoinDeviceRole(t, device)

	restarted := forward.device(t, nil)
	if state := restarted.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
		t.Errorf("after a restart in the store joined the posture is %v", state)
	}
	testingForwardStarted(t, restarted, networkId)
	testingForwardMarkLocal(t, anchored(restarted, joined))
	if err := forward.setUp(t, restarted, forward.pending(), nil); err != nil {
		t.Fatalf("the hand-off of the store the phone went back to: %v", err)
	}
	testingForwardStarted(t, restarted, networkId)
	role = anchored(restarted, vectors.pending.GetGenesisSha256())
	if decision := role.sink.Decision(); decision.State != sidecar.BridgeSinkEnforcing || decision.StatePin.GetVersion() != 3 {
		t.Errorf("back in the first store the posture is %+v", decision)
	}

	restarted.forwardingHost().wipe(role)
	restarted.forwardingHost().wipes.Wait()
	if records := forward.records("*"); len(records) != 0 {
		t.Errorf("the sign-out left %v", records)
	}
	forward.store.stateLock.Lock()
	defer forward.store.stateLock.Unlock()
	if len(forward.store.items) != 0 {
		t.Errorf("the sign-out left %d keys", len(forward.store.items))
	}
}

// A network's role beside the device client's moves the same way, and the router holds its new posture.
func TestForwardAnotherNetworksRoleMovesBetweenItsStores(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := connect.NewId()
	for _, genesis := range [][]byte{bytes.Repeat([]byte{0x31}, sha256.Size), bytes.Repeat([]byte{0x32}, sha256.Size)} {
		if err := forward.setUp(t, device, forward.identity.pending(networkId, genesis), nil); err != nil {
			t.Fatal(err)
		}
		testingForwardStarted(t, device, networkId)
		role, _ := device.forwardingHost().role(networkId, false)
		if setup, err := role.readSetup(); err != nil || !bytes.Equal(setup.GetPending().GetGenesisSha256(), genesis) {
			t.Fatalf("the kept hand-off is anchored at %x, %v", setup.GetPending().GetGenesisSha256(), err)
		}
		if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
			t.Errorf("the posture is %v", state)
		}
		router, ok := device.sendRoute.Load().bridge.(*deviceBridgeRouter)
		if !ok || len(router.roles) != 1 || router.roles[0].bridge != device.bridgeOwner.others[0].bridge {
			t.Fatalf("the send route holds %T, not the role's bridge", device.sendRoute.Load().bridge)
		}
		testingForwardMarkLocal(t, role)
	}
	if records := forward.records("at-3232323232323232-posture/*"); len(records) == 0 {
		t.Error("the second store has no posture record of its own")
	}
}

// A hosted network has one log: while its posture enforces, a hand-off anchored elsewhere is refused before anything is
// kept, the posture and the hand-off it runs on standing as they were.
func TestForwardRefusesAnotherAnchorOfAHostedNetwork(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	vectors := forward.role.vectors
	networkId := vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	log := vectors.log(1, 3)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatal(err)
	}
	other := forward.identity.pending(networkId, bytes.Repeat([]byte{0x5a}, sha256.Size))
	if err := forward.setUp(t, device, other, nil); !errors.Is(err, errDeviceForwardHandOffRefused) {
		t.Fatalf("another anchor of a hosted network: %v", err)
	}
	if decision := role.sink.Decision(); decision.State != sidecar.BridgeSinkEnforcing || decision.StatePin.GetVersion() != 3 {
		t.Errorf("after the refusal the posture is %+v", decision)
	}
	if setup, err := role.readSetup(); err != nil || !bytes.Equal(setup.GetPending().GetGenesisSha256(), vectors.pending.GetGenesisSha256()) {
		t.Errorf("the refused hand-off was kept: %v, %v", setup, err)
	}
	if records := forward.records("at-*"); len(records) != 0 {
		t.Errorf("a refused hand-off made %v", records)
	}
}

// A lapsed client's hold is no way out of a hosted network's log: the posture shows pending, but it held a state.
func TestForwardRefusesAnotherAnchorOfAHostedNetworkWhileLapsed(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	vectors := forward.role.vectors
	networkId := vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	log := vectors.log(1, 3)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatal(err)
	}
	if !role.markLapsed() || role.sink.Decision().State != sidecar.BridgeSinkPending {
		t.Fatal("CONTROL FAILED: the lapse does not hold the posture pending")
	}
	other := forward.identity.pending(networkId, bytes.Repeat([]byte{0x5a}, sha256.Size))
	if err := forward.setUp(t, device, other, nil); !errors.Is(err, errDeviceForwardHandOffRefused) {
		t.Fatalf("another anchor of a hosted network while its client is lapsed: %v", err)
	}
	if setup, err := role.readSetup(); err != nil || !bytes.Equal(setup.GetPending().GetGenesisSha256(), vectors.pending.GetGenesisSha256()) {
		t.Errorf("the refused hand-off was kept: %v, %v", setup, err)
	}
}

// A Community network's phone and NAS each hold an island; the plan becomes a hosted one and the NAS's log moves up, so
// api serves that log to the phone's component, which still enforces the island's state, before the phone joins it. The
// hand-off the joined phone then makes, anchored in the hosted log, is taken all the same, its posture pending on records
// and a floor of its own, after a restart too.
func TestForwardJoinsTheHostedLogAnotherStoreBecame(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	vectors := forward.role.vectors
	networkId := vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	community := testingForwardMarkLocal(t, role)
	log := vectors.log(1, 3)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatal(err)
	}
	if _, err := community.Projection(testingHostedProjection{}).ReadConfigProjection(context.Background(), 3); err != nil || community.Community() {
		t.Fatalf("CONTROL FAILED: the feed did not take api's serving the log: %v", err)
	}

	hosted := vectors.pending.GetGenesisSha256()
	hosted = bytes.Repeat([]byte{hosted[0] ^ 0xff}, sha256.Size)
	if err := forward.setUp(t, device, forward.identity.pending(networkId, hosted), nil); err != nil {
		t.Fatalf("the hand-off of the hosted log the phone joined: %v", err)
	}
	joined := func(device *DeviceLocal, when string) {
		t.Helper()
		testingForwardStarted(t, device, networkId)
		role, _ := device.forwardingHost().role(networkId, false)
		if setup, err := role.readSetup(); err != nil || !bytes.Equal(setup.GetPending().GetGenesisSha256(), hosted) {
			t.Errorf("%s the kept hand-off is anchored at %x, %v", when, setup.GetPending().GetGenesisSha256(), err)
		}
		if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
			t.Errorf("%s the posture is %v", when, state)
		}
		if n, _, err := role.keys.floor(role.floorItem).Load(); role.floorItem == deviceForwardFloorItem || n != 0 || err != nil {
			t.Errorf("%s the floor %s stands at %d, %v", when, role.floorItem, n, err)
		}
	}
	joined(device, "after the hand-off")
	testingJoinDeviceRole(t, device)
	joined(forward.device(t, nil), "after a restart")
}

// A hand-off anchored elsewhere while the kept one's posture is pending, api not yet heard, moves the role at once: the
// states of the log joined are taken, and a restart restores them. Nothing of the first log's was in force.
func TestForwardLeavesAPendingAnchorForAnother(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	vectors := forward.role.vectors
	networkId := vectors.networkId()
	for _, genesis := range []byte{0x31, 0x32} {
		if err := forward.setUp(t, device, forward.identity.pending(networkId, bytes.Repeat([]byte{genesis}, sha256.Size)), nil); err != nil {
			t.Fatalf("the hand-off anchored at %x: %v", genesis, err)
		}
		testingForwardStarted(t, device, networkId)
		if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PosturePending {
			t.Fatalf("CONTROL FAILED: the posture anchored at %x is %v", genesis, state)
		}
	}
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	log := vectors.log(1, 3)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatalf("a state of the log handed off last: %v", err)
	}
	if decision := role.sink.Decision(); decision.State != sidecar.BridgeSinkEnforcing || decision.StatePin.GetVersion() != 3 {
		t.Errorf("the posture is %+v", decision)
	}
	testingJoinDeviceRole(t, device)
	restarted := forward.device(t, nil)
	if decision := restarted.bridgeOwner.roleDecision(networkId); !decision.State.Enforcing() || decision.Pin.GetVersion() != 3 {
		t.Errorf("after a restart the posture is %+v", decision)
	}
}

// A posture whose manifest was lost restores pending with no anchor, so it refuses every state until the next hand-off,
// which anchors it again.
func TestForwardHandOffAnchorsADamagedPosture(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	vectors := forward.role.vectors
	networkId := vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	testingJoinDeviceRole(t, device)
	matches, _ := filepath.Glob(filepath.Join(forward.stateDir, deviceForwardDirectoryName, "*", "posture", "*"))
	if len(matches) == 0 {
		t.Fatal("CONTROL FAILED: no posture record to damage")
	}
	for _, path := range matches {
		onDisk, _ := os.ReadFile(path)
		onDisk[len(onDisk)-1] ^= 1
		os.WriteFile(path, onDisk, 0600)
	}

	damaged := forward.device(t, nil)
	testingForwardStarted(t, damaged, networkId)
	role, _ := damaged.forwardingHost().role(networkId, false)
	log := vectors.log(1, 3)
	stateLog := &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), stateLog); !errors.Is(err, sidecardevice.ErrPostureRefused) {
		t.Fatalf("CONTROL FAILED: a posture with no anchor took a state: %v", err)
	}
	if err := forward.setUp(t, damaged, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, damaged, networkId)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), stateLog); err != nil {
		t.Errorf("after the hand-off the posture refused a state: %v", err)
	}
	if decision := role.sink.Decision(); decision.State != sidecar.BridgeSinkEnforcing {
		t.Errorf("after the hand-off the posture is %+v", decision)
	}
}

// A token past its exp at start holds the posture pending, a state notwithstanding, until a new hand-off.
func TestForwardLapsedClientHoldsPending(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	vectors := forward.role.vectors
	keys, err := device.forwardingHost().keys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	handOff := forward.identity.handOff(t, keys, forward.pending(), nil)
	handOff.ForwardClientJwt = testingForwardJwt(t, 1000, 60)
	if err := device.forwardingHost().handOff(handOff); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	if !role.status().Lapsed {
		t.Error("a token past its exp did not lapse")
	}
	log := vectors.log(1, 3)
	role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows})
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing {
		t.Errorf("a lapsed forwarding client's posture enforces: %+v", decision)
	}
	// a witness that clears a fork does not clear the lapse
	role.sink.SetFork(false)
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing {
		t.Error("a witness lifted the lapse's hold")
	}
}

// Two networks forward at once, each on its own posture: the other network's role has its own bridge, the send route
// holds a router whose hook is the device client's network's alone, so nothing is hosted outside it, and a packet goes
// to the role whose routes hold it.
func TestForwardTwoNetworksEachOnItsOwnPosture(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	vectors := forward.role.vectors
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	log := vectors.log(1, 3)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatal(err)
	}

	otherNetworkId := connect.NewId()
	otherGenesis := make([]byte, 32)
	rand.Read(otherGenesis)
	otherPending := forward.identity.pending(otherNetworkId, otherGenesis)
	if err := forward.setUp(t, device, otherPending, nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, otherNetworkId)
	if state := device.bridgeOwner.roleDecision(otherNetworkId).State; state != sidecardevice.PosturePending {
		t.Errorf("the other network's posture is %v", state)
	}
	if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PostureEnforcingDocument {
		t.Errorf("the device client's network's posture moved to %v", state)
	}
	router, ok := device.sendRoute.Load().bridge.(*deviceBridgeRouter)
	if !ok {
		t.Fatalf("the send route holds %T, not a router over both roles", device.sendRoute.Load().bridge)
	}
	if router.primary == nil || router.EgressHook() != router.primary.EgressHook() {
		t.Error("the router's hook is not the device client's network's")
	}
	for _, role := range router.roles {
		if !role.primary && role.networkId != otherNetworkId {
			t.Errorf("a role of %s in the router", role.networkId)
		}
	}
	inBlock := testingDeviceRolePacket(t, testingDeviceRoleUnassigned, 17, 9, nil)
	if target := router.target(inBlock); target != router.primary {
		t.Error("a packet in the device client's block went elsewhere")
	}
	// with no local addresses set, the primary exports its per-peer /32s, its resolver among them (D-BRIDGE-12)
	if routes := router.Routes(); len(routes) == 0 || !routes[0].Contains(testingDeviceRoleResolver) {
		t.Errorf("the router routes %v", routes)
	}
	if target := router.target(testingDeviceRolePacket(t, testingDeviceRoleResolver, 17, 53, nil)); target != router.primary {
		t.Error("the resolver's packet went elsewhere")
	}
	statuses := device.forwardingHost().status()
	if len(statuses) != 2 || statuses[0].NetworkId != networkId || !statuses[0].Hosting || statuses[1].Hosting {
		t.Errorf("statuses %+v", statuses)
	}
}

// The sink reads a posture's decision as the Forwarder needs it.
func TestForwardSinkDecisionMapping(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	if decision := deviceForwardSinkDecisionOf(sidecardevice.PostureDecision{State: sidecardevice.PostureLegacy}, time.Minute); decision.State != sidecar.BridgeSinkLegacy {
		t.Errorf("legacy read %v", decision.State)
	}
	enforcing := sidecardevice.PostureDecision{
		State:       sidecardevice.PostureEnforcingDocument,
		Pin:         &bridge.AuthPin{Version: 7},
		BridgeState: &bridge.BridgeState{Auth: &bridge.AuthPin{Version: 5}},
		Waiting:     []sidecardevice.PostureWaitingEntry{{N: 6, ThroughN: 6, FirstSeen: now}},
	}
	decision := deviceForwardSinkDecisionOf(enforcing, 10*time.Minute)
	if decision.State != sidecar.BridgeSinkEnforcing || decision.Pin.GetVersion() != 7 || decision.StatePin.GetVersion() != 5 ||
		decision.WaitingCount != 1 || !decision.NextAlarmAt.Equal(now.Add(10*time.Minute)) {
		t.Errorf("enforcing read %+v", decision)
	}
	forked := enforcing
	forked.Fork = true
	if decision := deviceForwardSinkDecisionOf(forked, time.Minute); decision.State != sidecar.BridgeSinkPending || !decision.Fork {
		t.Errorf("a fork read %+v", decision)
	}
	full := enforcing
	full.OverlayFullThroughN = 9
	if decision := deviceForwardSinkDecisionOf(full, time.Minute); decision.State != sidecar.BridgeSinkPending {
		t.Errorf("a full overlay read %v", decision.State)
	}
	overdue := enforcing
	overdue.Overdue = &sidecardevice.PostureOverdue{N: 6, Age: 11 * time.Minute, NextAlarmAt: now.Add(time.Hour)}
	overdue.Alarms = []sidecardevice.PostureAlarm{{Kind: sidecardevice.PostureAlarmCompileOverdue, N: 6}}
	if decision := deviceForwardSinkDecisionOf(overdue, time.Minute); decision.Overdue == nil || !decision.Overdue.Raised ||
		decision.Overdue.N != 6 || !decision.NextAlarmAt.Equal(now.Add(time.Hour)) {
		t.Errorf("overdue read %+v", decision)
	}
}

// The sink reports a posture's overdue raise once: a later read finding the same raise among the alarms is no new
// raise, and a raise at the next point, or naming a further entry, is (QD-696; BRIDGE-M8-07's app host schedules
// found the Forwarder raising one point's bridge_alarm at every later read).
func TestForwardSinkReportsEachOverdueRaiseOnce(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	decisionAt := func(n uint64, age time.Duration) sidecardevice.PostureDecision {
		return sidecardevice.PostureDecision{
			State:       sidecardevice.PostureEnforcingDocument,
			BridgeState: &bridge.BridgeState{Auth: &bridge.AuthPin{Version: 5}},
			Waiting:     []sidecardevice.PostureWaitingEntry{{N: 6, ThroughN: 6, FirstSeen: now}, {N: 7, ThroughN: 7, FirstSeen: now.Add(time.Minute)}},
			Overdue:     &sidecardevice.PostureOverdue{N: 6, Age: age, NextAlarmAt: now.Add(time.Hour)},
			Alarms:      []sidecardevice.PostureAlarm{{Kind: sidecardevice.PostureAlarmCompileOverdue, N: n, Age: age}},
		}
	}
	raises := &deviceForwardRaises{}
	for i, step := range []struct {
		decision sidecardevice.PostureDecision
		raised   bool
	}{
		{decisionAt(6, 10*time.Minute), true},
		{decisionAt(6, 10*time.Minute), false},
		{decisionAt(6, 10*time.Minute), false},
		{decisionAt(7, 10*time.Minute), true},
		{decisionAt(6, 30*time.Minute), true},
		{decisionAt(6, 30*time.Minute), false},
	} {
		sink := deviceForwardSinkDecisionOf(step.decision, 10*time.Minute)
		raises.once(step.decision, &sink)
		if sink.Overdue == nil || sink.Overdue.Raised != step.raised {
			t.Fatalf("read %d: overdue %+v, want raised %t", i, sink.Overdue, step.raised)
		}
	}
	// a decision with no raise among its alarms reports none, and leaves the last raise as it was
	quiet := decisionAt(6, 30*time.Minute)
	quiet.Alarms = nil
	sink := deviceForwardSinkDecisionOf(quiet, 10*time.Minute)
	raises.once(quiet, &sink)
	if sink.Overdue == nil || sink.Overdue.Raised {
		t.Fatalf("a read with no raise: %+v", sink.Overdue)
	}
}

// F refreshes at a point between 40% and 50% of its lifetime, the same point for one token, and a token that does not
// read has none.
func TestForwardRefreshPointInWindow(t *testing.T) {
	settings := defaultDeviceForwardingSettings()
	lifetime := int64(7 * 24 * 60 * 60)
	for iat := int64(1000); iat < 1010; iat += 1 {
		byJwt := testingForwardJwt(t, iat, lifetime)
		at, ok := deviceForwardRefreshAt(byJwt, settings)
		if !ok {
			t.Fatal("a token's point did not read")
		}
		fraction := float64(at.Unix()-iat) / float64(lifetime)
		if fraction < 0.4 || 0.5 < fraction {
			t.Errorf("a refresh at %.3f of the lifetime", fraction)
		}
		if again, _ := deviceForwardRefreshAt(byJwt, settings); !again.Equal(at) {
			t.Error("one token took two points")
		}
	}
	if _, ok := deviceForwardRefreshAt("not.a.token", settings); ok {
		t.Error("a token that does not read has a point")
	}
	if expiry := deviceForwardTokenExpiry(testingForwardJwt(t, 10, 20)); expiry.Unix() != 30 {
		t.Errorf("exp read %v", expiry)
	}
	if deviceForwardBackoff(time.Second, time.Minute, 1) != time.Second || deviceForwardBackoff(time.Second, time.Minute, 10) != time.Minute {
		t.Error("the backoff does not double to its cap")
	}
}

// What a forwarding role answers out of the package is public: no hand-off's token reaches a status or an error.
func TestForwardStatusAndErrorsHoldNoToken(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	keys, err := device.forwardingHost().keys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	handOff := forward.identity.handOff(t, keys, forward.pending(), &testingForwardHandOffChange{signerId: connect.NewId().Bytes()})
	err = device.forwardingHost().handOff(handOff)
	if err == nil || strings.Contains(err.Error(), handOff.GetForwardClientJwt()) {
		t.Errorf("a refusal named the token: %v", err)
	}
	encoded, _ := proto.Marshal(keys)
	if bytes.Contains(encoded, []byte(handOff.GetForwardClientJwt())) {
		t.Error("the keys carry a token")
	}
}

// Deltas a legacy posture cannot take wipe nothing: a role whose anchor never took keeps its keys and store.
func TestForwardLegacyDeltasWipeNothing(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if _, err := device.forwardingHost().keys(networkId); err != nil {
		t.Fatal(err)
	}
	role, _ := device.forwardingHost().role(networkId, false)
	log := forward.role.vectors.log(1, 1)
	if err := role.sink.ApplyDeltas(&sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); !errors.Is(err, errDeviceBridgeLegacy) {
		t.Errorf("a legacy posture's deltas answered %v", err)
	}
	if _, status := role.keys.loadSet(deviceForwardSlotNext); status != deviceForwardSecretPresent {
		t.Error("the generated key set went with a legacy posture's deltas")
	}
	if rootKey, err := role.keys.rootKey(false); err != nil || len(rootKey) != 32 {
		t.Errorf("the root key went: %v", err)
	}
}

// A role's Forwarder reads each base's config head through F's head reader, whose keys are the generations that
// Forwarder keeps (SDK-M8-16; QD-814; QD-839, QD-973): on every leg, the Apple extensions' among them, the role holds
// one, an anchoring reader the Forwarder reads at the state at each base.
func TestForwardRoleReadsHeadsThroughF(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	role.stateLock.Lock()
	heads := role.heads
	role.stateLock.Unlock()
	if _, anchors := heads.(sidecar.ConfigHeadAnchorReader); heads == nil || !anchors {
		t.Fatalf("the role's Forwarder reads heads through %T", heads)
	}
}

// A head_alarm the role's Forwarder raises reaches the status mirror, the newest with its two pins' positions, and
// tells the status listeners (§18.6's witness row): a witness past what the component holds is withheld, once api has
// answered that its log has no more.
func TestForwardHeadAlarmReachesTheStatusMirror(t *testing.T) {
	forward := newTestingForwardDevice(t)
	forward.transport = testingForwardEmptyLogTransport{}
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	changed := make(chan *BridgeStatus, 64)
	sub := device.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()
	if err := device.forwardingHost().witness(networkId, &bridge.AuthPin{Version: 9, Chain: make([]byte, 32)}, false, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(testSidecarTimeout)
	for {
		select {
		case status := <-changed:
			if status.Networks == nil || status.Networks.Len() != 1 || status.Networks.Get(0).HeadAlarm == "" {
				continue
			}
			network := status.Networks.Get(0)
			if network.HeadAlarm != string(sidecar.SidecarHeadAlarmWithheld) || network.HeadAlarmOtherN != 9 || network.HeadAlarmN != 0 || network.HeadAlarmMillis == 0 {
				t.Errorf("the status's head alarm %+v", network)
			}
			mirrored := newDeviceRemoteBridgeStatus(status).toBridgeStatus().Networks.Get(0)
			if mirrored.HeadAlarm != network.HeadAlarm || mirrored.HeadAlarmOtherN != network.HeadAlarmOtherN {
				t.Errorf("the RPC's copy carries %+v", mirrored)
			}
			return
		case <-deadline:
			t.Fatal("no status carried the head alarm")
		}
	}
}

// A clock a test moves: each After and AfterFunc fires once Advance reaches its time, never on its own.
type testingForwardClock struct {
	stateLock sync.Mutex
	now       time.Time
	timers    []*testingForwardTimer
}

type testingForwardTimer struct {
	at       time.Time
	fired    chan time.Time
	function func()
}

func newTestingForwardClock(now time.Time) *testingForwardClock {
	return &testingForwardClock{now: now}
}

func (self *testingForwardClock) Now() time.Time {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.now
}

func (self *testingForwardClock) After(timeout time.Duration) <-chan time.Time {
	fired := make(chan time.Time, 1)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if timeout <= 0 {
		fired <- self.now
		return fired
	}
	self.timers = append(self.timers, &testingForwardTimer{at: self.now.Add(timeout), fired: fired})
	return fired
}

func (self *testingForwardClock) AfterFunc(timeout time.Duration, function func()) func() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	timer := &testingForwardTimer{at: self.now.Add(timeout), function: function}
	self.timers = append(self.timers, timer)
	return func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		held := slices.Contains(self.timers, timer)
		self.timers = slices.DeleteFunc(self.timers, func(other *testingForwardTimer) bool { return other == timer })
		return held
	}
}

// Moves the clock by by and fires every timer it reaches.
func (self *testingForwardClock) Advance(by time.Duration) {
	self.stateLock.Lock()
	self.now = self.now.Add(by)
	now := self.now
	due := []*testingForwardTimer{}
	self.timers = slices.DeleteFunc(self.timers, func(timer *testingForwardTimer) bool {
		if timer.at.After(now) {
			return false
		}
		due = append(due, timer)
		return true
	})
	self.stateLock.Unlock()
	for _, timer := range due {
		if timer.fired != nil {
			timer.fired <- now
		} else {
			go timer.function()
		}
	}
}

// api as F's refresh reaches it: each GET /auth/refresh is handed to the test, which answers it with a token, an
// empty one answering 503; every other request is 503.
type testingForwardRefreshTransport struct {
	requests chan *testingForwardRefresh
}

type testingForwardRefresh struct {
	request *http.Request
	answer  chan string
}

func (self *testingForwardRefreshTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet || !strings.HasSuffix(request.URL.Path, "/auth/refresh") {
		return testingForwardTransport{}.RoundTrip(request)
	}
	refresh := &testingForwardRefresh{request: request, answer: make(chan string, 1)}
	select {
	case self.requests <- refresh:
	case <-request.Context().Done():
		return nil, request.Context().Err()
	}
	var byJwt string
	select {
	case byJwt = <-refresh.answer:
	case <-request.Context().Done():
		return nil, request.Context().Err()
	}
	if byJwt == "" {
		return testingForwardTransport{}.RoundTrip(request)
	}
	return &http.Response{
		StatusCode: 200,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"by_jwt":"` + byJwt + `"}`)),
		Request:    request,
	}, nil
}

// The next refresh F asks, within the test's bound.
func (self *testingForwardRefreshTransport) next(t *testing.T) *testingForwardRefresh {
	t.Helper()
	select {
	case refresh := <-self.requests:
		return refresh
	case <-time.After(testSidecarTimeout):
		t.Fatal("F asked for no refresh")
		return nil
	}
}

// The jwk x of a DPoP proof's header, empty for one that does not read.
func testingForwardProofKey(proof string) string {
	parts := strings.Split(proof, ".")
	if len(parts) != 3 {
		return ""
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ""
	}
	header := struct {
		Jwk struct {
			X string `json:"x"`
		} `json:"jwk"`
	}{}
	if json.Unmarshal(headerBytes, &header) != nil {
		return ""
	}
	return header.Jwk.X
}

// F refreshes itself at its window's point by proofs of its own ClientKey, which the component generated, keeps the
// new token before it presents it, and presents it at the next refresh, all on the role's clock with no app running.
func TestForwardClientRefreshesByItsOwnProofs(t *testing.T) {
	forward := newTestingForwardDevice(t)
	start := time.Unix(1800000000, 0)
	clock := newTestingForwardClock(start)
	transport := &testingForwardRefreshTransport{requests: make(chan *testingForwardRefresh)}
	forward.clock, forward.transport = clock, transport
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	keys, err := device.forwardingHost().keys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	lifetime := int64(7 * 24 * 60 * 60)
	first := testingForwardJwt(t, start.Unix(), lifetime)
	handOff := forward.identity.handOff(t, keys, forward.pending(), nil)
	handOff.ForwardClientJwt = first
	if err := device.forwardingHost().handOff(handOff); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)

	// nothing before 40% of the lifetime; by 50% the refresh is asked
	clock.Advance(time.Duration(lifetime) * time.Second / 2)
	refresh := transport.next(t)
	if bearer := refresh.request.Header.Get("Authorization"); bearer != "Bearer "+first {
		t.Errorf("the refresh presented %q", bearer)
	}
	if proofKey := testingForwardProofKey(refresh.request.Header.Get("DPoP")); proofKey != base64.RawURLEncoding.EncodeToString(keys.GetClientPublicKey()) {
		t.Errorf("the refresh's proof is by %q, not F's own ClientKey", proofKey)
	}
	second := testingForwardJwt(t, start.Unix()+lifetime/2, lifetime)
	refresh.answer <- second

	// the next refresh, at the new token's point, presents the new token, which was kept first
	clock.Advance(time.Duration(lifetime) * time.Second / 2)
	refresh = transport.next(t)
	if bearer := refresh.request.Header.Get("Authorization"); bearer != "Bearer "+second {
		t.Errorf("the next refresh presented %q", bearer)
	}
	if kept, _ := role.keys.token(); kept != second {
		t.Error("the new token was presented before it was kept")
	}
	if status := role.status(); status.Lapsed || status.ForwardClientExpiresAt.Unix() != start.Unix()+lifetime/2+lifetime {
		t.Errorf("status %+v", status)
	}
	refresh.answer <- testingForwardJwt(t, start.Unix()+lifetime, lifetime)
}

// F left unrefreshed past its exp lapses with no grace: its refreshes failing, the role holds its posture pending.
func TestForwardClientLapsesUnrefreshed(t *testing.T) {
	forward := newTestingForwardDevice(t)
	start := time.Unix(1800000000, 0)
	clock := newTestingForwardClock(start)
	transport := &testingForwardRefreshTransport{requests: make(chan *testingForwardRefresh)}
	forward.clock, forward.transport = clock, transport
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	keys, err := device.forwardingHost().keys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	lifetime := int64(7 * 24 * 60 * 60)
	handOff := forward.identity.handOff(t, keys, forward.pending(), nil)
	handOff.ForwardClientJwt = testingForwardJwt(t, start.Unix(), lifetime)
	if err := device.forwardingHost().handOff(handOff); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	changed := make(chan *BridgeStatus, 64)
	sub := device.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()
	clock.Advance(time.Duration(lifetime) * time.Second / 2)
	refresh := transport.next(t)
	// the clock passes the exp while the refresh is in flight, which then fails: the role lapses, and the status says
	// so
	clock.Advance(time.Duration(lifetime) * time.Second)
	if role.status().Lapsed {
		t.Fatal("the role lapsed before a refresh failed")
	}
	refresh.answer <- ""
	deadline := time.After(testSidecarTimeout)
	for lapsed := false; !lapsed; {
		select {
		case status := <-changed:
			lapsed = status.Networks != nil && status.Networks.Len() == 1 && status.Networks.Get(0).Lapsed
		case <-deadline:
			t.Fatal("no status carried the lapse")
		}
	}
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing || !decision.Fork {
		t.Errorf("a lapsed role's decision %+v", decision)
	}
}

// A role handed F's token, issued at start for lifetime s, its Forwarder started, on the device's settings and the
// desktop class's Forwarder settings as adjust leaves them and with the hooks hooks sets, either nil for none.
func testingForwardLapseRole(
	t *testing.T,
	forward *testingForwardDevice,
	start time.Time,
	lifetime int64,
	adjust func(settings *DeviceLocalSettings, forwarding *deviceForwardingSettings),
	hooks func(deps *deviceForwardingDeps),
) (*DeviceLocal, *deviceLocalForwarding) {
	t.Helper()
	device := forward.device(t, func(settings *DeviceLocalSettings) {
		forwardingSettings := defaultDeviceForwardingSettings()
		forwardingSettings.Forwarder = sidecar.DefaultForwarderSettings(sidecar.ForwarderHostDesktop)
		if adjust != nil {
			adjust(settings, forwardingSettings)
		}
		settings.forwardingSettings = forwardingSettings
		forwardingDeps := settings.testingForwardingDeps
		settings.testingForwardingDeps = func(deps *deviceForwardingDeps) {
			forwardingDeps(deps)
			if hooks != nil {
				hooks(deps)
			}
		}
	})
	networkId := forward.role.vectors.networkId()
	keys, err := device.forwardingHost().keys(networkId)
	if err != nil {
		t.Fatal(err)
	}
	handOff := forward.identity.handOff(t, keys, forward.pending(), nil)
	handOff.ForwardClientJwt = testingForwardJwt(t, start.Unix(), lifetime)
	if err := device.forwardingHost().handOff(handOff); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	return device, role
}

// The first status a listener is told that shows the role's network as fits answers, within the test's bound.
func testingForwardStatusWhere(t *testing.T, changed chan *BridgeStatus, fits func(network *BridgeNetworkStatus) bool, what string) *BridgeNetworkStatus {
	t.Helper()
	deadline := time.After(testSidecarTimeout)
	for {
		select {
		case status := <-changed:
			if status.Networks != nil && status.Networks.Len() == 1 && fits(status.Networks.Get(0)) {
				return status.Networks.Get(0)
			}
		case <-deadline:
			t.Fatalf("no status %s", what)
			return nil
		}
	}
}

// A refresh failing past F's exp lapses the role, which shows the lapse only once the posture holds it: held between
// the refresh's failure and the posture's hold, the role already refuses to sign, its posture serves as it did, and no
// status shows the lapse, the role's, the device's or one a listener is told; let go, the status that first shows the
// lapse finds the posture pending on the fork hold (tip-check at sidecar 901a06b7 read the decision of a status that
// showed it, the hold not yet on).
func TestForwardLapseShowsOnlyOnceThePostureHoldsIt(t *testing.T) {
	forward := newTestingForwardDevice(t)
	start := time.Unix(1800000000, 0)
	clock := newTestingForwardClock(start)
	transport := &testingForwardRefreshTransport{requests: make(chan *testingForwardRefresh)}
	forward.clock, forward.transport = clock, transport
	atHold := make(chan struct{})
	releaseHold := make(chan struct{})
	atHoldOnce := &sync.Once{}
	lifetime := int64(7 * 24 * 60 * 60)
	device, role := testingForwardLapseRole(t, forward, start, lifetime, func(_ *DeviceLocalSettings, settings *deviceForwardingSettings) {
		// the Forwarder follows at its start alone, so the refresh is what finds the lapse
		settings.Forwarder.FollowInterval = 1000 * time.Hour
		settings.Forwarder.FollowRetryInterval = 1000 * time.Hour
	}, func(deps *deviceForwardingDeps) {
		deps.testingBeforeLapseHold = func() {
			atHoldOnce.Do(func() {
				close(atHold)
			})
			<-releaseHold
		}
	})
	changed := make(chan *BridgeStatus, 64)
	sub := device.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()

	clock.Advance(time.Duration(lifetime) * time.Second / 2)
	refresh := transport.next(t)
	clock.Advance(time.Duration(lifetime) * time.Second)
	refresh.answer <- ""
	select {
	case <-atHold:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the refresh that failed past the exp lapsed nothing")
	}
	if decision := role.sink.Decision(); decision.Fork {
		t.Fatalf("the posture held the lapse before its hold was put on: %+v", decision)
	}
	if role.status().Lapsed {
		t.Error("the role shows the lapse while its posture does not hold it")
	}
	if network := device.GetBridgeStatus().Networks.Get(0); network.Lapsed {
		t.Error("the device's status shows the lapse while the posture does not hold it")
	}
	if _, err := role.signWindowDelegation(context.Background(), &bridge.WindowDelegation{}); !errors.Is(err, errDeviceForwardLinkLapsed) {
		t.Errorf("the lapsed role signed for a link: %v", err)
	}
	// every status a listener is told while the hold waits was read while it waits
	device.notifyBridgeStatus()
	testingForwardStatusWhere(t, changed, func(network *BridgeNetworkStatus) bool {
		if network.Lapsed {
			t.Error("a listener was told of the lapse while the posture did not hold it")
		}
		return true
	}, "came while the hold waited")
	for drained := false; !drained; {
		select {
		case status := <-changed:
			if status.Networks != nil && status.Networks.Len() == 1 && status.Networks.Get(0).Lapsed {
				t.Error("a listener was told of the lapse while the posture did not hold it")
			}
		default:
			drained = true
		}
	}

	close(releaseHold)
	testingForwardStatusWhere(t, changed, func(network *BridgeNetworkStatus) bool {
		return network.Lapsed
	}, "carried the lapse")
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing || !decision.Fork {
		t.Errorf("the status showed the lapse with the posture's decision %+v", decision)
	}
}

// A follow finding F past its exp, no refresh in flight, lapses the role, the posture taking the hold before the
// Forwarder raises forward_client_lapsed: the status that first carries the alarm shows the lapse, and the posture is
// pending on the fork hold, though no refresh failed (the Forwarder raised the alarm by the clock alone, while the
// posture served on until a refresh failed).
func TestForwardFollowFindingFLapsedHoldsBeforeTheAlarm(t *testing.T) {
	forward := newTestingForwardDevice(t)
	start := time.Unix(1800000000, 0)
	clock := newTestingForwardClock(start)
	transport := &testingForwardRefreshTransport{requests: make(chan *testingForwardRefresh)}
	forward.clock, forward.transport = clock, transport
	lifetime := int64(7 * 24 * 60 * 60)
	device, role := testingForwardLapseRole(t, forward, start, lifetime, func(_ *DeviceLocalSettings, settings *deviceForwardingSettings) {
		// F's refresh point past its exp, so no refresh is in flight or has failed when a follow finds F lapsed
		settings.RefreshWindowStart, settings.RefreshWindowEnd = 2, 2
	}, nil)
	changed := make(chan *BridgeStatus, 64)
	sub := device.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()

	clock.Advance(time.Duration(lifetime) * time.Second * 3 / 2)
	network := testingForwardStatusWhere(t, changed, func(network *BridgeNetworkStatus) bool {
		return network.Alarms != nil && network.Alarms.Contains(sidecar.ForwarderAlarmForwardClientLapsed)
	}, "carried forward_client_lapsed")
	if !network.Lapsed {
		t.Error("a status carried forward_client_lapsed without the lapse")
	}
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing || !decision.Fork {
		t.Errorf("forward_client_lapsed was raised with the posture's decision %+v", decision)
	}
	select {
	case refresh := <-transport.requests:
		t.Errorf("a refresh was asked at %v", refresh.request.URL)
	default:
	}
}

// A follow that fails past F's exp while a refresh is in flight leaves the lapse to the refresh: api, its clock behind
// this device's, takes it, F holds the new token, and the role never lapsed nor raised forward_client_lapsed.
func TestForwardFollowDuringARefreshLeavesTheLapseToIt(t *testing.T) {
	forward := newTestingForwardDevice(t)
	start := time.Unix(1800000000, 0)
	clock := newTestingForwardClock(start)
	transport := &testingForwardRefreshTransport{requests: make(chan *testingForwardRefresh)}
	forward.clock, forward.transport = clock, transport
	lifetime := int64(7 * 24 * 60 * 60)
	device, role := testingForwardLapseRole(t, forward, start, lifetime, nil, nil)

	clock.Advance(time.Duration(lifetime) * time.Second / 2)
	refresh := transport.next(t)
	// this device's clock passes the exp while the refresh waits
	clock.Advance(time.Duration(lifetime)*time.Second/2 + time.Minute)
	// a witness follows, and fails, before it returns
	if err := device.forwardingHost().witness(role.networkId, nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if status := role.status(); status.Lapsed || slices.Contains(status.Alarms, sidecar.ForwarderAlarmForwardClientLapsed) {
		t.Errorf("a follow lapsed the role while its refresh was in flight: %+v", status)
	}
	if decision := role.sink.Decision(); decision.Fork {
		t.Errorf("a follow put the lapse's hold on while the refresh was in flight: %+v", decision)
	}
	renewed := testingForwardJwt(t, clock.Now().Unix(), lifetime)
	refresh.answer <- renewed

	// the next refresh presents the new token, which the refresh kept as F's, and the role stands unlapsed
	clock.Advance(time.Duration(lifetime) * time.Second / 2)
	refresh = transport.next(t)
	if bearer := refresh.request.Header.Get("Authorization"); bearer != "Bearer "+renewed {
		t.Errorf("the next refresh presented %q", bearer)
	}
	if err := device.forwardingHost().witness(role.networkId, nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if status := role.status(); status.Lapsed || slices.Contains(status.Alarms, sidecar.ForwarderAlarmForwardClientLapsed) {
		t.Errorf("the renewed role lapsed: %+v", status)
	}
	refresh.answer <- testingForwardJwt(t, clock.Now().Unix(), lifetime)
}

// A refresh api never answers ends at RefreshTimeout as a failure, so past F's exp it lapses the role and the posture
// holds it, where no bound held one before and the role served on while the refresh waited.
func TestForwardRefreshNeverAnsweredEndsAndLapses(t *testing.T) {
	forward := newTestingForwardDevice(t)
	start := time.Unix(1800000000, 0)
	clock := newTestingForwardClock(start)
	// asked refreshes wait for an answer that never comes
	transport := &testingForwardRefreshTransport{requests: make(chan *testingForwardRefresh)}
	forward.clock, forward.transport = clock, transport
	lifetime := int64(7 * 24 * 60 * 60)
	device, role := testingForwardLapseRole(t, forward, start, lifetime, func(_ *DeviceLocalSettings, settings *deviceForwardingSettings) {
		settings.RefreshTimeout = time.Millisecond
		// F's refresh point past its exp, and the Forwarder following at its start alone, so the refresh is what
		// finds the lapse
		settings.RefreshWindowStart, settings.RefreshWindowEnd = 2, 2
		settings.Forwarder.FollowInterval = 1000 * time.Hour
		settings.Forwarder.FollowRetryInterval = 1000 * time.Hour
	}, nil)
	changed := make(chan *BridgeStatus, 64)
	sub := device.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()

	clock.Advance(2*time.Duration(lifetime)*time.Second + time.Minute)
	testingForwardStatusWhere(t, changed, func(network *BridgeNetworkStatus) bool {
		return network.Lapsed
	}, "carried the lapse")
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing || !decision.Fork {
		t.Errorf("the refresh that never answered lapsed the role with the posture's decision %+v", decision)
	}
}

// A bridge whose posture refuses to put the fork hold on while refusals are left, as one whose store fails the commit
// does, keeping what it held. Safe for concurrent use.
type testingRefusingForkBridge struct {
	*sidecardevice.Bridge

	stateLock sync.Mutex
	refusals  int
}

func (self *testingRefusingForkBridge) SetFork(fork bool) error {
	refused := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !fork || self.refusals <= 0 {
			return false
		}
		self.refusals -= 1
		return true
	}()
	if refused {
		return sidecardevice.ErrPostureStore
	}
	return self.Bridge.SetFork(fork)
}

// The refusals left.
func (self *testingRefusingForkBridge) refusalsLeft() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.refusals
}

// A lapse the posture refused to hold shows nothing, no lapse and no forward_client_lapsed, and the next follow that
// finds F lapsed puts the hold on again, then shows it; a witness clearing its fork then leaves the hold on (the role
// showed a refused lapse, and tried the hold no more).
func TestForwardRefusedLapseHoldShowsNothingAndIsPutOnAgain(t *testing.T) {
	forward := newTestingForwardDevice(t)
	start := time.Unix(1800000000, 0)
	clock := newTestingForwardClock(start)
	transport := &testingForwardRefreshTransport{requests: make(chan *testingForwardRefresh)}
	forward.clock, forward.transport = clock, transport
	lifetime := int64(7 * 24 * 60 * 60)
	device, role := testingForwardLapseRole(t, forward, start, lifetime, func(settings *DeviceLocalSettings, forwarding *deviceForwardingSettings) {
		// no refresh before the test is done, and follows only at the witnesses, so each witness is one look at F
		forwarding.RefreshWindowStart, forwarding.RefreshWindowEnd = 2, 2
		forwarding.Forwarder.FollowInterval = 1000 * time.Hour
		forwarding.Forwarder.FollowRetryInterval = 1000 * time.Hour
		settings.testingNewDeviceBridge = func(ctx context.Context, store sidecardevice.PostureStore, bridgeSettings *sidecardevice.BridgeSettings) (deviceBridgeOwned, error) {
			bridge, err := sidecardevice.NewBridge(ctx, store, nil, bridgeSettings)
			if err != nil {
				return nil, err
			}
			return &testingRefusingForkBridge{Bridge: bridge}, nil
		}
	}, nil)
	if !role.hosting {
		t.Fatal("the role is not the device client's network's, whose posture is the primary's")
	}
	// the role's posture: the primary's bridge, which its anchor built
	refusing := func() *testingRefusingForkBridge {
		device.bridgeOwner.operationLock.Lock()
		defer device.bridgeOwner.operationLock.Unlock()
		refusing, _ := device.bridgeOwner.bridge.(*testingRefusingForkBridge)
		return refusing
	}()
	if refusing == nil {
		t.Fatal("the role's posture is on no bridge the test built")
	}
	func() {
		refusing.stateLock.Lock()
		defer refusing.stateLock.Unlock()
		refusing.refusals = 1
	}()

	clock.Advance(time.Duration(lifetime) * time.Second * 3 / 2)
	if err := device.forwardingHost().witness(role.networkId, nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if refusing.refusalsLeft() != 0 {
		t.Fatal("the follow that found F lapsed asked the posture for no hold")
	}
	if status := role.status(); status.Lapsed || slices.Contains(status.Alarms, sidecar.ForwarderAlarmForwardClientLapsed) {
		t.Errorf("a lapse the posture refused to hold is shown: %+v", status)
	}
	if decision := role.sink.Decision(); decision.Fork {
		t.Fatalf("the refused hold is on: %+v", decision)
	}

	if err := device.forwardingHost().witness(role.networkId, nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if status := role.status(); !status.Lapsed || !slices.Contains(status.Alarms, sidecar.ForwarderAlarmForwardClientLapsed) {
		t.Errorf("the lapse held at the next follow is not shown: %+v", status)
	}
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing || !decision.Fork {
		t.Errorf("the next follow did not put the hold on: %+v", decision)
	}
}

// A witness clearing its fork while F lapses leaves the posture holding the lapse: the fork hold is read under the lock
// that orders the posture's writes, so the witness's write, its hold read before the lapse, comes before the lapse's
// own and never after it (the hold was read before that lock, so a lapse put on between the read and the write was
// written over).
func TestForwardForkHoldReadUnderThePostureWrite(t *testing.T) {
	forward := newTestingForwardDevice(t)
	atWrite := make(chan struct{}, 1)
	releaseWrite := make(chan struct{})
	armed := &atomic.Bool{}
	device, role := testingForwardLapseRole(t, forward, time.Now(), int64(7*24*60*60), nil, func(deps *deviceForwardingDeps) {
		deps.testingBeforeForkWrite = func() {
			if armed.CompareAndSwap(true, false) {
				atWrite <- struct{}{}
				<-releaseWrite
			}
		}
	})
	// nothing of the role calls the posture meanwhile
	role.stop()
	// a fork the app's sidecar role reported stands
	if err := role.sink.SetFork(true); err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	cleared := make(chan error, 1)
	go func() {
		cleared <- role.sink.SetFork(false)
	}()
	select {
	case <-atWrite:
	case <-time.After(testSidecarTimeout):
		t.Fatal("the witness's write never came")
	}
	if device.bridgeOwner.operationLock.TryLock() {
		device.bridgeOwner.operationLock.Unlock()
		t.Error("the fork hold was read outside the lock that orders the posture's writes")
	}
	held := make(chan bool, 1)
	go func() {
		held <- role.markLapsed()
	}()
	close(releaseWrite)
	for _, wait := range []func() bool{
		func() bool {
			select {
			case err := <-cleared:
				if err != nil {
					t.Errorf("the witness's write: %v", err)
				}
				return true
			case <-time.After(testSidecarTimeout):
				return false
			}
		},
		func() bool {
			select {
			case ok := <-held:
				if !ok {
					t.Error("the posture did not take the lapse")
				}
				return true
			case <-time.After(testSidecarTimeout):
				return false
			}
		},
	} {
		if !wait() {
			t.Fatal("a write of the fork hold never returned")
		}
	}
	if decision := role.sink.Decision(); decision.State == sidecar.BridgeSinkEnforcing || !decision.Fork {
		t.Errorf("the witness's write lost the lapse's hold: %+v", decision)
	}
	if !role.status().Lapsed {
		t.Error("the held lapse is not shown")
	}
}

// The sidecar's own sign-out, a SidecarRevoke Pending's identity key verifies, moves the role's posture from past legacy
// back to legacy, and the role is wiped (4.2.6's wiped): its Forwarder stops, its key store items, sealed files and
// listing go, and the host holds the role no more.
func TestForwardSignOutWipesTheRole(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	vectors := forward.role.vectors
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	host := device.forwardingHost()
	role, _ := host.role(networkId, false)
	// the vectors' sidecar's Pending, on the same network and anchor, replaces the hand-off's id and key
	if err := role.sink.SetPending(vectors.pending); err != nil {
		t.Fatal(err)
	}
	log := vectors.log(1, 3)
	if err := role.sink.SetState(vectors.state(t, 3, testingBridgeRules()), &sidecar.BridgeStateLog{Entries: log.Entries, OpenRows: log.OpenRows}); err != nil {
		t.Fatal(err)
	}
	if state := device.bridgeOwner.roleDecision(networkId).State; !state.Enforcing() {
		t.Fatalf("the role's posture is %v before the sign-out", state)
	}
	forward.store.stateLock.Lock()
	heldBefore := len(forward.store.items)
	forward.store.stateLock.Unlock()
	if heldBefore == 0 {
		t.Fatal("the key store holds nothing of the role before the sign-out")
	}
	deltas := vectors.log(4, 7)
	if err := role.sink.ApplyDeltas(&sidecar.BridgeStateLog{Entries: deltas.Entries, OpenRows: deltas.OpenRows}); err != nil {
		t.Fatalf("the deltas to the sign-out: %v", err)
	}
	host.wipes.Wait()
	if state := device.bridgeOwner.roleDecision(networkId).State; state != sidecardevice.PostureLegacy {
		t.Errorf("the role's posture is %v after its sidecar's sign-out", state)
	}
	if role.currentForwarder() != nil {
		t.Error("the wiped role's Forwarder still runs")
	}
	forward.store.stateLock.Lock()
	items := slices.Collect(maps.Keys(forward.store.items))
	forward.store.stateLock.Unlock()
	if len(items) != 0 {
		t.Errorf("the key store holds %v after the wipe", items)
	}
	if _, err := os.Stat(role.files.directoryPath); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the role's sealed files remain: %v", err)
	}
	if networkIds, _ := host.networks.list(); slices.Contains(networkIds, networkId) {
		t.Error("the wiped network is still listed")
	}
	if held, _ := host.role(networkId, false); held != nil {
		t.Error("the host still holds the wiped role")
	}
}

// A remote's bridge status listener keeps hearing the VPN component's process across a reconnect: each connection's
// rpc starts with no listener, so the sync re-adds the ids the remote holds, and the reverse sync sends the current
// status. Over a real device RPC pair, each end on its own port.
func TestBridgeStatusMirrorFollowsAResync(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	settings := defaultDeviceRpcSettings()
	settings.DisableLogging = true
	address, err := parseDeviceRemoteAddress(testing_freeHostPort())
	if err != nil {
		t.Fatal(err)
	}
	settings.Address = address
	if err := device.SetRpcServer("", "", settings.Address.HostPort()); err != nil {
		t.Fatal(err)
	}
	remoteSpace, remoteState := testingLogoutCauseSpace(t, "http://127.0.0.1:1")
	_, remoteClientJwt := testingLogoutCauseLogin(t, remoteState, forward.role.instanceId)
	remote, err := newDeviceRemoteWithOverrides(remoteSpace, remoteClientJwt, forward.role.instanceId, settings, connect.NewId(), testing_deviceRpcDialer(settings))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote", remote) })
	remote.Sync()
	if !remote.waitForSync(testSidecarTimeout) {
		t.Fatal("the remote did not sync with the device")
	}
	changed := make(chan *BridgeStatus, 64)
	sub := remote.AddBridgeStatusChangeListener(&testingBridgeStatusListener{changed: changed})
	defer sub.Close()

	testingForceDeviceRpcResync(remote)
	if !remote.waitForSync(testSidecarTimeout) {
		t.Fatal("the remote did not sync again")
	}
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	deadline := time.After(testSidecarTimeout)
	for {
		select {
		case status := <-changed:
			if status.Networks != nil && status.Networks.Len() == 1 && status.Networks.Get(0).Posture == "pending" {
				return
			}
		case <-deadline:
			t.Fatal("the remote's listener heard no status after the reconnect")
		}
	}
}

// Closing a connection's service drops that rpc's subscription on the device, so a reconnect leaves no rpc of a dead
// connection subscribed.
func TestBridgeStatusListenerLeavesWithItsConnection(t *testing.T) {
	forward := newTestingForwardDevice(t)
	device := forward.device(t, nil)
	rpc := &DeviceLocalRpc{deviceLocal: device}
	if err := rpc.AddBridgeStatusChangeListener(connect.NewId(), nil); err != nil {
		t.Fatal(err)
	}
	if count := len(device.bridgeStatusListeners().Get()); count != 1 {
		t.Fatalf("%d status listeners on the device, want 1", count)
	}
	func() {
		rpc.stateLock.Lock()
		defer rpc.stateLock.Unlock()
		rpc.closeService()
	}()
	if count := len(device.bridgeStatusListeners().Get()); count != 0 {
		t.Errorf("%d status listeners on the device after its connection closed", count)
	}
	if len(rpc.bridgeStatusChangeListenerIds) != 0 || rpc.bridgeStatusChangeListenerSub != nil {
		t.Error("the closed rpc still holds a listener")
	}
}

// Collects status changes.
type testingBridgeStatusListener struct {
	changed chan *BridgeStatus
}

func (self *testingBridgeStatusListener) BridgeStatusChanged(status *BridgeStatus) {
	select {
	case self.changed <- status:
	default:
	}
}
