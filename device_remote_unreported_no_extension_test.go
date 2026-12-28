//go:build !ios_extension

// The tests of device_remote_unreported_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_remote_unreported_test.go
// builds there.
package sdk

import (
	"bytes"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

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
	var publicKey stormTestShared[[]byte]
	publicKey.set(testing_identityKey(9))
	backend := &stormTestDeviceRpc{
		providerIdentities: func(int) []*ProviderIdentityRpc { return nil },
		publicIdentityKey:  publicKey.get,
	}
	runStormTest(t, backend, func(t *testing.T, remote *DeviceRemote) {
		vc := newPostQuantumIdentityViewController(remote.ctx, remote)
		defer vc.Close()
		var tells atomic.Int32
		var own stormTestShared[*PostQuantumIdentityRow]
		sub := vc.AddPostQuantumIdentityListener(stormTestListener(func() {
			tells.Add(1)
			own.update(func(*PostQuantumIdentityRow) *PostQuantumIdentityRow {
				return vc.GetOwnIdentity()
			})
			vc.GetProviderIdentityRows()
		}))
		defer sub.Close()
		vc.Start()
		time.Sleep(time.Minute)
		synctest.Wait()
		if own := own.get(); own == nil || !bytes.Equal(own.PublicKey, publicKey.get()) {
			t.Fatal("the screen was not told the device's own key")
		}
		// as it opened, and the key
		if tells := tells.Load(); tells != 2 {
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

		publicKey.set(testing_identityKey(8))
		remote.GetPublicIdentityKey()
		time.Sleep(time.Minute)
		synctest.Wait()
		if tells := tells.Load(); tells != 3 || !bytes.Equal(own.get().PublicKey, publicKey.get()) {
			t.Errorf("the screen was told %d times in all, want 3 with the device's new key last", tells)
		}
	})
}
