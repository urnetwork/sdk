package sdk

// The bounds a device's rpc server takes from the device's memory target
// (applyDeviceRpcMemoryTarget): how many sessions it serves, which session a
// new one past them replaces, and what the queues of all its sessions hold
// together.

import (
	"context"
	"net"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A device whose rpc manager serves with settings over an in-memory transport
// (newSyntheticDeviceRpcTransport), and the dial of a session to it. The app's
// side has no keepalive, so a session is heard only when its remote calls.
func newTestingRpcSessionBoundManager(t *testing.T, settings *deviceRpcSettings) func() (net.Conn, net.Conn, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceSettings := testDeviceLocalSettingsRpc()
	deviceSettings.EnableRpc = false
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), deviceSettings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(device.Close)
	settings.DisableLogging = true
	settings.KeepAliveTimeout = 0
	transport := newSyntheticDeviceRpcTransport(ctx, settings)
	manager := newDeviceLocalRpcManager(ctx, device, settings, transport)
	t.Cleanup(func() {
		manager.Close()
		transport.Close()
	})
	return func() (net.Conn, net.Conn, error) {
		return transport.Dial(ctx)
	}
}

// At the bound, a new session replaces the one whose remote was heard least
// recently once that one has been silent SessionSilentTimeout, as when the
// app reconnects while its old session waits for the keepalive to reap it.
func TestDeviceRpcSessionPastTheBoundReplacesTheSessionSilentLongest(t *testing.T) {
	settings := defaultDeviceRpcSettings()
	settings.MaxSessionCount = 2
	// every session is silent past this by the time the next one comes
	settings.SessionSilentTimeout = time.Nanosecond
	dial := newTestingRpcSessionBoundManager(t, settings)
	first, err := testingRpcSessionBoundOpen(t, dial)
	if err != nil {
		t.Fatal(err)
	}
	second, err := testingRpcSessionBoundOpen(t, dial)
	if err != nil {
		t.Fatal(err)
	}
	// the first is now heard more recently than the second
	if err := first.call(); err != nil {
		t.Fatal(err)
	}
	third, err := testingRpcSessionBoundOpen(t, dial)
	if err != nil {
		t.Fatalf("a session past the bound with a silent one was refused: %v", err)
	}
	if err := second.call(); err == nil {
		t.Errorf("the session silent longest was still served after a new one replaced it")
	}
	if err := first.call(); err != nil {
		t.Errorf("the session heard more recently was replaced: %v", err)
	}
	if err := third.call(); err != nil {
		t.Errorf("the new session failed: %v", err)
	}
}

// At the bound with no session silent SessionSilentTimeout, a new session is
// refused and the others keep being served; it gets in once one ends.
func TestDeviceRpcSessionPastTheBoundIsRefusedWhileNoneIsSilent(t *testing.T) {
	settings := defaultDeviceRpcSettings()
	settings.MaxSessionCount = 2
	settings.SessionSilentTimeout = time.Hour
	dial := newTestingRpcSessionBoundManager(t, settings)
	first, err := testingRpcSessionBoundOpen(t, dial)
	if err != nil {
		t.Fatal(err)
	}
	second, err := testingRpcSessionBoundOpen(t, dial)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testingRpcSessionBoundOpen(t, dial); err == nil {
		t.Errorf("a session past the bound was served while no session was silent")
	}
	if err := first.call(); err != nil {
		t.Errorf("a live session failed after a refusal: %v", err)
	}
	if err := second.call(); err != nil {
		t.Errorf("a live session failed after a refusal: %v", err)
	}
	first.close()
	if !testing_waitFor(30*time.Second, func() bool {
		_, err := testingRpcSessionBoundOpen(t, dial)
		return err == nil
	}) {
		t.Fatal("no new session got in after a live one ended")
	}
}

// The bounds a device's memory target gives its rpc server: a session for
// each 8 MiB, at least 4, and a sixty-fourth of the target for the queues of
// all the sessions together in each direction, at least 256 KiB
// (deviceRpcQueueByteCount). It was an eighth, and at least the 3 MiB of one
// maximum frame, while an api answer crossed as one.
func TestDeviceRpcBoundsFollowTheMemoryTarget(t *testing.T) {
	const mib = 1024 * 1024
	const kib = 1024
	cases := []struct {
		memoryTargetByteCount ByteCount
		maxSessionCount       int
		maxQueuedByteCount    int64
	}{
		{memoryTargetByteCount: 16 * mib, maxSessionCount: 4, maxQueuedByteCount: 256 * kib},
		{memoryTargetByteCount: 20 * mib, maxSessionCount: 4, maxQueuedByteCount: 320 * kib},
		{memoryTargetByteCount: 32 * mib, maxSessionCount: 4, maxQueuedByteCount: 512 * kib},
		{memoryTargetByteCount: 64 * mib, maxSessionCount: 8, maxQueuedByteCount: 1 * mib},
		{memoryTargetByteCount: 128 * mib, maxSessionCount: 16, maxQueuedByteCount: 2 * mib},
	}
	for _, c := range cases {
		settings := defaultDeviceRpcSettings()
		applyDeviceRpcMemoryTarget(settings, c.memoryTargetByteCount)
		if settings.MaxSessionCount != c.maxSessionCount {
			t.Errorf("at %d MiB: %d sessions, want %d", c.memoryTargetByteCount/mib, settings.MaxSessionCount, c.maxSessionCount)
		}
		if settings.MuxDeviceMaxQueuedBytes != c.maxQueuedByteCount {
			t.Errorf("at %d MiB: the sessions queue %d bytes each way, want %d",
				c.memoryTargetByteCount/mib, settings.MuxDeviceMaxQueuedBytes, c.maxQueuedByteCount)
		}
		if settings.muxDeviceSendBytes == nil || settings.muxDeviceReceiveBytes == nil ||
			settings.muxDeviceSendBytes == settings.muxDeviceReceiveBytes {
			t.Errorf("at %d MiB: the server has no queue budget of its own for each direction", c.memoryTargetByteCount/mib)
		}
	}
	settings := defaultDeviceRpcSettings()
	applyDeviceRpcMemoryTarget(settings, 0)
	if settings.MaxSessionCount != 0 || settings.muxDeviceSendBytes != nil {
		t.Errorf("no memory target bounded the server")
	}
}

// Two sessions of one device at 32 MiB share its 512-KiB queue budget each way:
// a frame that fills it queued in one leaves no room for another in the other,
// so the frame received there closes that session, as a frame past its own
// queue does, and a write there waits until the first frame leaves. Another
// device's sessions have their own budget.
func TestDeviceRpcSessionsOfADeviceShareItsQueueBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		settings := defaultDeviceRpcSettings()
		settings.DisableLogging = true
		settings.KeepAliveTimeout = 0
		applyDeviceRpcMemoryTarget(settings, iosPacketTunnelMemoryTargetByteCount)
		otherSettings := defaultDeviceRpcSettings()
		otherSettings.DisableLogging = true
		otherSettings.KeepAliveTimeout = 0
		applyDeviceRpcMemoryTarget(otherSettings, iosPacketTunnelMemoryTargetByteCount)
		first := newDeviceRpcMux(ctx, newBoundedDeviceRpcTestWs(nil), settings)
		second := newDeviceRpcMux(ctx, newBoundedDeviceRpcTestWs(nil), settings)
		other := newDeviceRpcMux(ctx, newBoundedDeviceRpcTestWs(nil), otherSettings)
		frameByteCount := int(settings.MuxDeviceMaxQueuedBytes)

		if !first.receiveBytes.tryAcquire(frameByteCount) {
			t.Fatal("a session could not queue a frame that fills the budget")
		}
		if second.receiveBytes.tryAcquire(frameByteCount) {
			t.Fatal("a second session queued a frame past the device's budget")
		}
		if !other.receiveBytes.tryAcquire(frameByteCount) {
			t.Fatal("another device's session was refused for this device's queue")
		}
		other.receiveBytes.release(frameByteCount)
		first.receiveBytes.release(frameByteCount)
		if !second.receiveBytes.tryAcquire(frameByteCount) {
			t.Fatal("the second session could not queue once the first's frame left")
		}
		second.receiveBytes.release(frameByteCount)

		if !first.sendBytes.acquire(ctx, frameByteCount) {
			t.Fatal("a session could not queue a frame that fills the budget to send")
		}
		acquired := make(chan bool, 1)
		go func() {
			acquired <- second.sendBytes.acquire(ctx, frameByteCount)
		}()
		synctest.Wait()
		select {
		case <-acquired:
			t.Fatal("a second session queued a frame to send past the device's budget")
		default:
		}
		first.sendBytes.release(frameByteCount)
		if !<-acquired {
			t.Fatal("the second session's write did not resume once the first's frame left")
		}
		second.sendBytes.release(frameByteCount)

		first.close()
		second.close()
		other.close()
	})
}
