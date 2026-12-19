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

// The sharing limits were changed elsewhere, or are read for the first time:
// the screen that shows them hears of the status alone, and is told it with
// the limits once their read lands. It then reads them once more.
func TestDeviceRemoteTellsTheShareLimitsItsReadBrings(t *testing.T) {
	want := ProvideShareLimits{MaxBytesPerSecond: 1024 * 1024, MonthlyByteCount: 4 * 1024 * 1024 * 1024}
	backend := &stormTestDeviceRpc{provideShareLimits: want}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		var shown ProvideShareLimits
		tells := 0
		// as the apps do: the limits are read again when the status's differ
		// from the ones shown
		sub := remote.AddProvideShareStatusChangeListener(shareStatusTestListener(func(status *ProvideShareStatus) {
			tells += 1
			if status.MaxBytesPerSecond != shown.MaxBytesPerSecond || status.MonthlyByteCount != shown.MonthlyByteCount {
				shown = *remote.GetProvideShareLimits()
			}
		}))
		defer sub.Close()
		shown = *remote.GetProvideShareLimits()
		if shown != (ProvideShareLimits{}) {
			t.Fatal("the screen opened with the limits: the test opens no fresh remote")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if shown != want {
			t.Errorf("the screen shows the limits %+v, want the device's %+v", shown, want)
		}
		if tells != 1 {
			t.Errorf("the screen was told %d times, want 1", tells)
		}
		if calls := backend.callCount("GetProvideShareLimits"); calls != 2 {
			t.Errorf("the limits were read %d times in a minute while nothing changed, want 2", calls)
		}
	})
}

type shareStatusTestListener func(status *ProvideShareStatus)

func (self shareStatusTestListener) ProvideShareStatusChanged(status *ProvideShareStatus) {
	self(status)
}

// Limits changed elsewhere reach the remote in the device's status, and the
// limits it answers are those at once, also as the listener is told, so a
// change of one starts from the other as it is. A write of the app's own that
// is pending stands.
func TestDeviceRemoteShareStatusBringsItsLimits(t *testing.T) {
	first := ProvideShareLimits{MaxBytesPerSecond: 1024, MonthlyByteCount: 2048}
	second := ProvideShareLimits{MaxBytesPerSecond: 4096, MonthlyByteCount: 8192}
	backend := &stormTestDeviceRpc{provideShareLimits: first}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		remote.lastKnownState.ProvideShareLimits.Set(&first)
		told := []ProvideShareLimits{}
		sub := remote.AddProvideShareStatusChangeListener(stormTestListener(func() {
			told = append(told, *remote.GetProvideShareLimits())
		}))
		defer sub.Close()

		backend.stateLock.Lock()
		backend.provideShareLimits = second
		backend.stateLock.Unlock()
		status := &ProvideShareStatus{MaxBytesPerSecond: second.MaxBytesPerSecond, MonthlyByteCount: second.MonthlyByteCount}
		if err := remote.reports.ProvideShareStatusChanged(status, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(told) == 0 || told[0] != second {
			t.Errorf("as it was told a status the listener read the limits %+v, want the status's %+v", told, second)
		}

		pending := ProvideShareLimits{MaxBytesPerSecond: 1, MonthlyByteCount: 2}
		func() {
			remote.stateLock.Lock()
			defer remote.stateLock.Unlock()
			remote.state.ProvideShareLimits.Set(&pending)
		}()
		if err := remote.reports.ProvideShareStatusChanged(status, nil); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if limits := *remote.GetProvideShareLimits(); limits != pending {
			t.Errorf("a status from before a pending write answered the limits %+v, want the write's %+v", limits, pending)
		}
	})
}
