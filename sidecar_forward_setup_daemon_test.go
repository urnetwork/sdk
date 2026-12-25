//go:build !ios_extension && !js && !ios && !android

package sdk

// Forwarding's setup for a remote-mode app, through a fake ur daemon (SDK-M8-07, sidecar §18.6's setup row): phones run
// no daemon and their builds link none of its types, so these cases run on desktops alone, beside
// sidecar_forward_setup_test.go's, which every app leg builds.

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A remote-mode app's setup runs through its daemon: the daemon's witness says what is due, bridge.forwarding.setup
// takes the component's public keys and answers the hand-off, which the app relays to its component, confirmed only
// by the person's confirmation. The daemon hears that nobody waits for a setup the app runs by itself, so it redials no
// absent holder soon for it, and that somebody may for the one the person confirmed.
func TestDesktopPathThroughControl(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	keys := &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes(), ForwardPublicKey: make([]byte, bridge.SigningPublicKeySize)}
	handOff := &bridge.ForwardingHandOff{KeySetId: keys.GetKeySetId(), ForwardClientJwt: "synthetic-forward-jwt"}
	handOffBytes, _ := proto.Marshal(handOff)
	pinBytes, _ := proto.Marshal(&bridge.AuthPin{Version: 4})
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodForwardingWitness:
			return map[string]any{"pin": pinBytes, "witnessed": true, "setup_due": "new_client_generation"}, nil, true
		case sidecar.DaemonMethodForwardingSetup:
			params := &sidecarControlForwardingSetupParams{}
			if err := json.Unmarshal(request.Params, params); err != nil {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "params"}, true
			}
			sent := &bridge.ForwardingKeys{}
			if err := proto.Unmarshal(params.Keys, sent); err != nil || !proto.Equal(sent, keys) {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "keys"}, true
			}
			return map[string]any{"hand_off": handOffBytes}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	backend.stateLock.Lock()
	networkId := daemon.networkId
	backend.networkId = newId([16]byte(networkId))
	backend.stateLock.Unlock()
	channel := &testingForwardingChannel{keys: keys}
	forwarding := remote.forwardingState()
	forwarding.stateLock.Lock()
	forwarding.device = channel
	forwarding.stateLock.Unlock()
	if err := remote.runForwardingSetup(false); err != nil {
		t.Fatal(err)
	}
	if channel.handOffCount() != 1 || channel.handOffs[0].GetForwardClientJwt() != "synthetic-forward-jwt" {
		t.Fatal("the daemon's hand-off did not reach the component")
	}
	if err := remote.runForwardingSetup(true); err != nil {
		t.Fatal(err)
	}
	setupCount := 0
	for _, request := range daemon.seen() {
		if request.Method != sidecar.DaemonMethodForwardingSetup && request.Method != sidecar.DaemonMethodForwardingWitness {
			continue
		}
		// each run asks for the witness and then for the setup
		confirmed := 0 < setupCount
		if request.Method == sidecar.DaemonMethodForwardingSetup {
			setupCount += 1
			if request.UrConfirmed != confirmed {
				t.Errorf("setup %d went confirmed %t", setupCount, request.UrConfirmed)
			}
		}
		if unwaited := bytes.Contains(request.line, []byte(`"ur_unwaited":true`)); unwaited == confirmed {
			t.Errorf("%s of a run confirmed %t said %t that nobody waits", request.Method, confirmed, unwaited)
		}
	}
	if setupCount != 2 {
		t.Errorf("%d setups reached the daemon", setupCount)
	}
}

// Over a paired daemon the answered revocation's wait ends once the daemon ran the confirmed setup, though the component
// could not take its hand-off yet: a revocation after it is another one, and is told of at once.
func TestForwardingRevokedAlarmEndsWithTheDaemonsSetup(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	enrollment := newTestBoundRemoteDeviceApi(t, daemon)
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	if _, err := remote.enrollWithDeviceApi(enrollment.ctx, enrollment.api); err != nil {
		t.Fatal(err)
	}
	keys := &bridge.ForwardingKeys{KeySetId: connect.NewId().Bytes()}
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodForwardingSetup:
			encoded, _ := proto.Marshal(&bridge.ForwardingHandOff{KeySetId: keys.KeySetId, ForwardClientJwt: "synthetic-forward-jwt",
				StrictExpMs: time.Now().Add(time.Hour).UnixMilli()})
			return &sidecar.DaemonForwardingSetupReply{HandOff: encoded}, nil, true
		case sidecar.DaemonMethodForwardingWitness:
			encoded, _ := proto.Marshal(&bridge.AuthPin{Version: 3})
			return &sidecar.DaemonForwardingWitnessReply{Pin: encoded, Witnessed: true, SetupDue: string(sidecar.ForwardingSetupForeignRevocation)}, nil, true
		}
		return nil, nil, false
	}
	daemon.stateLock.Unlock()
	forwarding := remote.forwardingState()
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	forwarding.now = func() time.Time { return now }
	forwarding.stateLock.Lock()
	forwarding.device = &testingForwardingChannel{keys: keys, unreachable: true}
	forwarding.stateLock.Unlock()

	if err := remote.runForwardingSetup(false); !errors.Is(err, sidecar.ErrForwardingSetupNeedsConfirm) {
		t.Fatalf("a foreign revocation's setup answered %v", err)
	}
	if forwarding.revokedAlarmDue(daemon.networkId) {
		t.Fatal("the revocation was not told of, or is told of again at once")
	}
	if err := remote.confirmForwardingSetup(newId([16]byte(daemon.networkId))); !errors.Is(err, errDeviceForwardingUnreachable) {
		t.Fatalf("a confirmed setup whose component is down answered %v", err)
	}
	if !forwarding.revokedAlarmDue(daemon.networkId) {
		t.Error("a revocation after the person's answer waits out the answered one's alarm")
	}
}
