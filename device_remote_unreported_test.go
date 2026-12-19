// A value the device reports no change of reaches the screen that shows it,
// whether the screen opens before the connection or after it
// (device_remote_unreported.go). Until 2026-12-18 repeated reports of other
// values, and the read storms (device_remote_read_storm_test.go), made the
// screens read again and hid that nothing told them.
package sdk

import (
	"bytes"
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// Dials once the test lets it.
type waitingDeviceRpcDialer struct {
	deviceRpcDialer
	release chan struct{}
}

func (self *waitingDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	select {
	case <-self.release:
		return self.deviceRpcDialer.Dial(ctx)
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
}

// A device process and a remote to it, whose connection waits for `open`,
// which returns once they have synced.
func newHeldDeviceRemote(t *testing.T) (deviceLocal *DeviceLocal, deviceRemote *DeviceRemote, open func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	rpcSettings := defaultDeviceRpcSettings()
	deviceLocal, err = newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, testDeviceLocalSettingsRpc(), clientId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceLocal.Close)
	dialer := &waitingDeviceRpcDialer{
		deviceRpcDialer: testing_deviceRpcDialer(rpcSettings),
		release:         make(chan struct{}),
	}
	deviceRemote, err = newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, rpcSettings, clientId, dialer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(deviceRemote.Close)
	release := sync.OnceFunc(func() { close(dialer.release) })
	open = func() {
		t.Helper()
		release()
		deviceRemote.Sync()
		if !deviceRemote.waitForSync(10 * time.Second) {
			t.Fatal("the remote did not sync with the device process")
		}
	}
	return deviceLocal, deviceRemote, open
}

// The identity screen over `device`, which reads the device's own key as it is
// told, and nothing else does.
func openIdentityScreen(t *testing.T, device Device) (ownKey func() []byte) {
	t.Helper()
	vc := newPostQuantumIdentityViewController(t.Context(), device)
	t.Cleanup(vc.Close)
	var own atomic.Pointer[PostQuantumIdentityRow]
	sub := vc.AddPostQuantumIdentityListener(stormTestListener(func() {
		own.Store(vc.GetOwnIdentity())
	}))
	t.Cleanup(sub.Close)
	vc.Start()
	return func() []byte {
		if row := own.Load(); row != nil {
			return row.PublicKey
		}
		return nil
	}
}

func testIdentityScreenGetsTheOwnKey(t *testing.T, deviceLocal *DeviceLocal, ownKey func() []byte) {
	t.Helper()
	publicKey := deviceLocal.GetPublicIdentityKey()
	if len(publicKey) == 0 {
		t.Fatal("the device has no key: the test shows nothing")
	}
	if !testing_waitFor(deviceRemoteGetterTestBound, func() bool { return bytes.Equal(ownKey(), publicKey) }) {
		t.Fatalf("the identity screen shows %d bytes of a key, want the device's own", len(ownKey()))
	}
}

// The screen opens before the connection, where a getter reads nothing, and
// the device has no provider whose report would make it read again.
func TestDeviceRemoteIdentityScreenOpenedBeforeTheConnectionGetsTheOwnKey(t *testing.T) {
	deviceLocal, deviceRemote, open := newHeldDeviceRemote(t)
	ownKey := openIdentityScreen(t, deviceRemote)
	if 0 < len(ownKey()) {
		t.Fatal("the screen has a key before the connection")
	}
	open()
	testIdentityScreenGetsTheOwnKey(t, deviceLocal, ownKey)
}

// The screen opens once connected, before the first read of the key lands.
func TestDeviceRemoteIdentityScreenOpenedAfterTheConnectionGetsTheOwnKey(t *testing.T) {
	deviceLocal, deviceRemote, open := newHeldDeviceRemote(t)
	open()
	testIdentityScreenGetsTheOwnKey(t, deviceLocal, openIdentityScreen(t, deviceRemote))
}

// The tell of the key ends with it: the screen reads it once more, and no
// more until the key changes, which it is told too.
func TestDeviceRemoteTellsItsOwnIdentityKeyOnlyWhenItChanges(t *testing.T) {
	publicKey := testing_identityKey(9)
	backend := &stormTestDeviceRpc{
		providerIdentities: func(int) []*ProviderIdentityRpc { return nil },
		publicIdentityKey:  func() []byte { return publicKey },
	}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		vc := newPostQuantumIdentityViewController(remote.ctx, remote)
		defer vc.Close()
		tells := 0
		var own *PostQuantumIdentityRow
		sub := vc.AddPostQuantumIdentityListener(stormTestListener(func() {
			tells += 1
			own = vc.GetOwnIdentity()
			vc.GetProviderIdentityRows()
		}))
		defer sub.Close()
		vc.Start()
		time.Sleep(time.Minute)
		synctest.Wait()
		if own == nil || !bytes.Equal(own.PublicKey, publicKey) {
			t.Fatal("the screen was not told the device's own key")
		}
		// as it opened, and the key
		if tells != 2 {
			t.Errorf("the screen was told %d times in a minute of one key, want 2", tells)
		}
		// the first read, and the one after the tell
		if calls := backend.callCount("GetPublicIdentityKey"); calls != 2 {
			t.Errorf("the key was read %d times in a minute while nothing changed, want 2", calls)
		}
		// the first read, and after the tell the screen's and the controller's
		if calls := backend.callCount("GetProviderIdentities"); 3 < calls {
			t.Errorf("the providers were read %d times in a minute while nothing changed, want at most 3", calls)
		}

		publicKey = testing_identityKey(8)
		remote.GetPublicIdentityKey()
		time.Sleep(time.Minute)
		synctest.Wait()
		if tells != 3 || !bytes.Equal(own.PublicKey, publicKey) {
			t.Errorf("the screen was told %d times in all, want 3 with the device's new key last", tells)
		}
	})
}
