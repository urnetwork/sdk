//go:build !ios_extension

// The tests of device_remote_setting_state_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_remote_setting_state_test.go
// builds there.
package sdk

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The view controller's connect under the auto control mode, with the rpc
// down (owner report 2026-10-16). Connect sets the provide mode to public
// before it reconnects; with no connect write pending yet the getters derive
// network for auto. The connect write then moves auto to public, and the
// listeners must hear it, not sit at network while GetProvideMode answers
// public until the sync's replay.
func TestDeviceRemoteAutoConnectTapTellsPublicProvideMode(t *testing.T) {
	deviceRemote := testingConnectStateRemoteWithoutListeners(t)
	provideRecorder := &testingSettingRecorder{}
	provideSub := deviceRemote.AddProvideModeChangeListener(provideRecorder)
	defer provideSub.Close()
	connectRecorder := &testingConnectStateRecorder{}
	connectSub := deviceRemote.AddConnectChangeListener(connectRecorder)
	defer connectSub.Close()

	// the device's state before the tap: auto, idle, providing to network
	// peers
	deviceRemoteRpc := newDeviceRemoteRpc(context.Background(), deviceRemote)
	defer testingCloseAndJoin(t, "deviceRemoteRpc", deviceRemoteRpc)
	reports := []func() error{
		func() error { return deviceRemoteRpc.ProvideControlModeChanged(ProvideControlModeAuto, nil) },
		func() error { return deviceRemoteRpc.ProvideModeChanged(ProvideModeNetwork, nil) },
		func() error { return deviceRemoteRpc.ConnectChanged(false, nil) },
	}
	for _, report := range reports {
		if err := report(); err != nil {
			t.Fatal(err)
		}
	}
	handled := make(chan struct{})
	deviceRemoteRpc.dispatch(func() { close(handled) })
	select {
	case <-handled:
	case <-time.After(testingScaled(15 * time.Second)):
		t.Fatal("the reverse reports were not handled")
	}
	connect.AssertEqual(t, provideRecorder.get(), []string{"provideMode:network"})
	connect.AssertEqual(t, deviceRemote.GetProvideControlMode(), ProvideControlModeAuto)

	controller := deviceRemote.OpenConnectViewController()
	defer deviceRemote.CloseViewController(controller)
	controller.Connect(testingConnectStateLocation("tapped"))

	connect.AssertEqual(t, connectRecorder.get(), []string{"connect:false", "connect:true"})
	connect.AssertEqual(t, deviceRemote.GetProvideMode(), ProvideModePublic)
	if last := provideRecorder.last(); last != "provideMode:public" {
		t.Fatalf(
			"the provide mode listeners last heard %q of %v while GetProvideMode answers %s",
			last, provideRecorder.get(), testingProvideModeName(deviceRemote.GetProvideMode()),
		)
	}

	// a stale replay of the idle provide mode does not flip it back
	testingReportSetting(t, deviceRemote, testingRemoteSettingNamed(t, "ProvideMode"), "network")
	connect.AssertEqual(t, provideRecorder.last(), "provideMode:public")

	// while the sync that takes the tap is in flight the getter still
	// answers public, and the device's replay of public is not told again
	testingTakeSettingSync(t, deviceRemote)
	connect.AssertEqual(t, deviceRemote.GetProvideMode(), ProvideModePublic)
	before := provideRecorder.get()
	testingReportSetting(t, deviceRemote, testingRemoteSettingNamed(t, "ProvideMode"), "public")
	connect.AssertEqual(t, provideRecorder.get(), before)

	// the control mode is the device's throughout
	connect.AssertEqual(t, deviceRemote.GetProvideControlMode(), ProvideControlModeAuto)
}
