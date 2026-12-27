//go:build !js

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// A bridge that keeps the callbacks its owner registered for what it refuses, so a test refuses for it. Safe for
// concurrent use.
type testingForwardRefusingBridge struct {
	*sidecardevice.Bridge

	stateLock      sync.Mutex
	clientCallback sidecardevice.BridgeRefusedClientFunction
	targetCallback sidecardevice.BridgeRefusedTargetFunction
}

func (self *testingForwardRefusingBridge) AddRefusedClientCallback(callback sidecardevice.BridgeRefusedClientFunction) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.clientCallback = callback
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.clientCallback = nil
	}
}

func (self *testingForwardRefusingBridge) AddRefusedTargetCallback(callback sidecardevice.BridgeRefusedTargetFunction) func() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.targetCallback = callback
	return func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.targetCallback = nil
	}
}

// The callbacks registered now, nil for none.
func (self *testingForwardRefusingBridge) callbacks() (sidecardevice.BridgeRefusedClientFunction, sidecardevice.BridgeRefusedTargetFunction) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.clientCallback, self.targetCallback
}

// A peer whose binding a role's Forwarder was asked to read again.
type testingForwardAsk struct {
	networkId connect.Id
	sidecarId connect.Id
}

// Fails the test unless the next ask waiting is want, or, for nil, none waits.
func testingForwardAsked(t *testing.T, asks chan testingForwardAsk, want *testingForwardAsk, what string) {
	t.Helper()
	select {
	case ask := <-asks:
		if want == nil || ask != *want {
			t.Errorf("%s: the Forwarder was asked for %+v, want %+v", what, ask, want)
		}
	default:
		if want != nil {
			t.Errorf("%s: the Forwarder was not asked for %+v", what, *want)
		}
	}
}

// A phone whose peer paired again (sidecar's DESIGN-DETAILS 12.2.4): each peer the role's bridge names, for a client it
// refused or for a contract of its link to the peer, is one whose binding the role's Forwarder reads again, and a closed
// device hears no more of them.
func TestForwardBridgeRefusalsReachTheForwarder(t *testing.T) {
	forward := newTestingForwardDevice(t)
	asks := make(chan testingForwardAsk, 4)
	device, role := testingForwardLapseRole(t, forward, time.Now(), int64(7*24*60*60), func(settings *DeviceLocalSettings, forwarding *deviceForwardingSettings) {
		settings.testingNewDeviceBridge = func(ctx context.Context, store sidecardevice.PostureStore, bridgeSettings *sidecardevice.BridgeSettings) (deviceBridgeOwned, error) {
			bridge, err := sidecardevice.NewBridge(ctx, store, nil, bridgeSettings)
			if err != nil {
				return nil, err
			}
			return &testingForwardRefusingBridge{Bridge: bridge}, nil
		}
	}, func(deps *deviceForwardingDeps) {
		deps.testingReadBindingAgain = func(networkId connect.Id, sidecarId connect.Id) {
			asks <- testingForwardAsk{networkId: networkId, sidecarId: sidecarId}
		}
	})
	refusing := func() *testingForwardRefusingBridge {
		device.bridgeOwner.operationLock.Lock()
		defer device.bridgeOwner.operationLock.Unlock()
		refusing, _ := device.bridgeOwner.bridge.(*testingForwardRefusingBridge)
		return refusing
	}()
	if refusing == nil {
		t.Fatal("the role's posture is on no bridge the test built")
	}
	refuseClient, refuseTarget := refusing.callbacks()
	if refuseClient == nil || refuseTarget == nil {
		t.Fatalf("the role's bridge tells nobody of what it refuses: clients %t, targets %t", refuseClient != nil, refuseTarget != nil)
	}
	subject, target := connect.NewId(), connect.NewId()
	refuseClient(connect.NewId(), subject)
	testingForwardAsked(t, asks, &testingForwardAsk{networkId: role.networkId, sidecarId: subject}, "a refused client")
	refuseTarget(target)
	testingForwardAsked(t, asks, &testingForwardAsk{networkId: role.networkId, sidecarId: target}, "a refused link target")
	testingJoinDeviceRole(t, device)
	if refuseClient, refuseTarget := refusing.callbacks(); refuseClient != nil || refuseTarget != nil {
		t.Error("a closed device still hears what its bridge refuses")
	}
}

// Answers GET /sidecar/identity/<sidecar_id> for one sidecar with the binding it holds, and every other request 503.
type testingForwardIdentityTransport struct {
	sidecarId connect.Id

	stateLock sync.Mutex
	body      []byte
}

func (self *testingForwardIdentityTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method != http.MethodGet || !strings.HasSuffix(request.URL.Path, "/sidecar/identity/"+self.sidecarId.String()) {
		return testingForwardTransport{}.RoundTrip(request)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     "200 OK",
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(self.body)),
		Request:    request,
	}, nil
}

// Binds the sidecar to a new client of generation in networkId, as api then answers, and answers the client.
func (self *testingForwardIdentityTransport) pair(t *testing.T, networkId connect.Id, generation int64) connect.Id {
	t.Helper()
	clientId := connect.NewId()
	signed, err := sidecar.NewSidecarIdentityBinding(&sidecar.SidecarIdentityBinding{
		NetworkId: sidecar.Id(networkId), SidecarId: sidecar.Id(self.sidecarId), ClientId: sidecar.Id(clientId), Generation: generation, IssuedAt: time.Now(),
	}, bytes.Repeat([]byte{0x31}, 32), bytes.Repeat([]byte{byte(generation)}, 32))
	if err != nil {
		t.Fatal(err)
	}
	binding, err := sidecar.VerifySidecarIdentityBinding(signed)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"sidecar_id":          sidecar.Id(self.sidecarId),
		"identity_public_key": binding.IdentityPublicKey,
		"identity_alg":        "mldsa65-ed25519",
		"status":              "active",
		"binding":             signed,
	})
	if err != nil {
		t.Fatal(err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.body = body
	return clientId
}

// The first a phone meets of a peer that paired again is the binding a build of its link fetches, which names another
// client than the link's, so the link is refused before it opens a contract and its bridge tells of nothing: the fetch has
// the role's Forwarder read the peer's binding again. A binding of the link's own client asks for nothing.
func TestForwardLinkToAReplacedClientReachesTheForwarder(t *testing.T) {
	forward := newTestingForwardDevice(t)
	api := &testingForwardIdentityTransport{sidecarId: connect.NewId()}
	forward.transport = api
	asks := make(chan testingForwardAsk, 4)
	_, role := testingForwardLapseRole(t, forward, time.Now(), int64(7*24*60*60), nil, func(deps *deviceForwardingDeps) {
		deps.testingReadBindingAgain = func(networkId connect.Id, sidecarId connect.Id) {
			asks <- testingForwardAsk{networkId: networkId, sidecarId: sidecarId}
		}
	})
	linked := api.pair(t, role.networkId, 1)
	fetch := func(what string) {
		t.Helper()
		signedBinding, err := role.targetBinding(context.Background(), api.sidecarId, linked)
		if err != nil || len(signedBinding) == 0 {
			t.Fatalf("%s: the target's binding %d bytes, %v", what, len(signedBinding), err)
		}
	}
	fetch("the link's client")
	testingForwardAsked(t, asks, nil, "the link's client")
	api.pair(t, role.networkId, 2)
	fetch("another client")
	testingForwardAsked(t, asks, &testingForwardAsk{networkId: role.networkId, sidecarId: api.sidecarId}, "another client")
}
