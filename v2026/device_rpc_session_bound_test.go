package sdk

// The sessions a device's rpc server serves at once. An app reconnects while
// its old session waits for the keepalive to reap it (30 s), and a device that
// served every session it was asked for held each one's rpc state, mux and
// goroutines (about 55 KiB of heap and six goroutines, and up to 4 MiB queued
// each way) for as many sessions as were opened. The bound comes from the
// device's memory target (applyDeviceRpcMemoryTarget): 4 at the iOS packet
// tunnel's 32 MiB. A session past it replaces one whose remote went silent,
// and with every remote live it is refused.
//
// The device is the production one with its rpc listener (SetRpcServer), and
// the app's sessions are production dialers and rpc clients, as the app's
// remote makes them; each keeps its keepalive, so every session is live.

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A session the app opened: its streams and its client.
type testingRpcSessionBoundSession struct {
	forward net.Conn
	reverse net.Conn
	client  *deviceRpcClient
}

func (self *testingRpcSessionBoundSession) call() error {
	var tunnelStarted bool
	return self.client.Call("DeviceLocalRpc.GetTunnelStarted", RpcNoArg(0), &tunnelStarted)
}

func (self *testingRpcSessionBoundSession) close() {
	self.client.Close()
	self.forward.Close()
	self.reverse.Close()
}

// Opens a session with dial and makes its first call, which fails when the
// device refused the session.
func testingRpcSessionBoundOpen(t *testing.T, dial func() (net.Conn, net.Conn, error)) (*testingRpcSessionBoundSession, error) {
	t.Helper()
	var forward net.Conn
	var reverse net.Conn
	var err error
	// the listener starts behind SetRpcServer
	if !testing_waitFor(30*time.Second, func() bool {
		forward, reverse, err = dial()
		return err == nil
	}) {
		t.Fatal(err)
	}
	session := &testingRpcSessionBoundSession{
		forward: forward,
		reverse: reverse,
		client:  newDeviceRpcClient(forward),
	}
	t.Cleanup(session.close)
	return session, session.call()
}

// A device at the iOS packet tunnel's 32-MiB target with its rpc listener,
// and the dial of a session to it.
func newTestingRpcSessionBoundDevice(t *testing.T) func() (net.Conn, net.Conn, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings := testDeviceLocalSettingsRpc()
	settings.EnableRpc = false
	settings.MemoryTargetByteCount = int64(iosPacketTunnelMemoryTargetByteCount)
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	keyMaterial, err := GenerateDeviceRpcKeyMaterial()
	if err != nil {
		t.Fatal(err)
	}
	hostPort := testing_freeHostPort()
	if err := device.SetRpcServer(keyMaterial.GetServerPem(), keyMaterial.GetClientCertPem(), hostPort); err != nil {
		t.Fatal(err)
	}
	rpcSettings := defaultDeviceRpcSettings()
	rpcSettings.DisableLogging = true
	dialer := NewWebsocketDeviceRpcDialer(
		requireRemoteAddress(hostPort), keyMaterial.GetClientPem(), keyMaterial.GetServerCertPem(), rpcSettings,
	)
	return func() (net.Conn, net.Conn, error) {
		return dialer.Dial(ctx)
	}
}

// Six live sessions opened one after another: the device at 32 MiB serves
// the first four and refuses the fifth and the sixth, and the four keep being
// served. Once one of the four ends, a new session gets in. The device served
// all six.
func TestDeviceRpcSessionsPastTheBoundAreRefusedWhileEveryRemoteIsLive(t *testing.T) {
	dial := newTestingRpcSessionBoundDevice(t)
	sessions := []*testingRpcSessionBoundSession{}
	for i := range 6 {
		session, err := testingRpcSessionBoundOpen(t, dial)
		switch {
		case i < 4 && err != nil:
			t.Fatalf("session %d of 6, within the bound of 4, failed: %v", i, err)
		case 4 <= i && err == nil:
			t.Errorf("session %d of 6 was served, past the bound of 4 with every remote live", i)
		}
		sessions = append(sessions, session)
	}
	for i, session := range sessions[:4] {
		if err := session.call(); err != nil {
			t.Errorf("session %d of the four served failed after the refusals: %v", i, err)
		}
	}
	// a remote that ends leaves room for the next, which its remote's
	// reconnect finds
	sessions[0].close()
	if !testing_waitFor(30*time.Second, func() bool {
		_, err := testingRpcSessionBoundOpen(t, dial)
		return err == nil
	}) {
		t.Fatal("no new session got in after one of the four ended")
	}
}
