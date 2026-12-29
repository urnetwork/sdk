// A report that arrived before the app's write was sent, and is handled after
// the write ended, does not undo the write (device_remote_held_reports.go). The
// reports of a connection are handled one at a time and wait for the writer's
// lock, so one from before a write can find no write pending any more: the app
// showed the value from before its own write until the device's next report.
//
// The fixtures are the setting and connect tests' (device_remote_setting_state_test.go,
// device_remote_connect_state_test.go): a fake device takes the writes, and the
// tests drive the production reverse rpc handlers. The handling of the reports
// is held by a callback ahead of them, so every ordering is a barrier, never a
// timing. Timers only bound a broken run.
package sdk

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A connection's report handlers whose handling is held until `release`, which
// is idempotent.
func testingHeldReportHandlers(t *testing.T, deviceRemote *DeviceRemote) (reports *DeviceRemoteRpc, release func()) {
	t.Helper()
	reports = newDeviceRemoteRpc(context.Background(), deviceRemote)
	t.Cleanup(reports.Close)
	entered := make(chan struct{})
	held := make(chan struct{})
	release = sync.OnceFunc(func() { close(held) })
	// before the handlers close, so the held callback ends
	t.Cleanup(release)
	reports.dispatch(func() {
		close(entered)
		<-held
	})
	select {
	case <-entered:
	case <-time.After(15 * time.Second):
		t.Fatal("the report handlers do not run")
	}
	return reports, release
}

// Every setting with a write of its own. The provide mode is not one: it also
// follows other writes, and keeps every report.
func TestDeviceRemoteSettingReportFromBeforeADeliveredWriteIsDropped(t *testing.T) {
	for _, setting := range testingRemoteSettings() {
		if setting.name == "ProvideMode" {
			continue
		}
		func() {
			deviceRemote, recorder := testingSettingRemote(t, setting)
			testingReportSetting(t, deviceRemote, setting, setting.initial)
			device := testingNewSettingFakeDevice()
			device.set(setting.name, setting.initial)
			testingInstallSettingFakeDevice(t, deviceRemote, device)

			reports, release := testingHeldReportHandlers(t, deviceRemote)
			// the device's report from before the write arrives and waits
			if err := setting.report(reports, setting.initial); err != nil {
				t.Fatal(err)
			}
			setting.write(deviceRemote, setting.tapped)
			testingDeviceRemoteWritesDelivered(t, deviceRemote)
			if !testingSettingHeard(t, setting, recorder, setting.initial, setting.tapped) {
				return
			}

			// it is handled once the write ended
			release()
			if !reports.drain() {
				t.Fatalf("%s: the report was not handled", setting.name)
			}
			if !testingSettingHeard(t, setting, recorder, setting.initial, setting.tapped) ||
				!testingSettingGets(t, setting, deviceRemote, setting.tapped, "after the report from before the write") {
				return
			}

			// a change of the device's own, which arrives after the write was
			// sent, is told
			device.set(setting.name, setting.initial)
			if err := setting.report(reports, setting.initial); err != nil {
				t.Fatal(err)
			}
			if !reports.drain() {
				t.Fatalf("%s: the device's change was not handled", setting.name)
			}
			testingSettingHeard(t, setting, recorder, setting.initial, setting.tapped, setting.initial)
		}()
	}
}

// The connect location and whether connect is enabled, which one write sets.
func TestDeviceRemoteConnectReportFromBeforeADeliveredWriteIsDropped(t *testing.T) {
	deviceRemote, recorder := testingConnectStateRemote(t)
	testingReportConnectState(t, deviceRemote, testingConnectStateLocation("connected"), true)
	server := &testingConnectTapDeviceRpc{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	testingInstallConnectTapService(t, deviceRemote, server)
	server.releaseWrites()

	reports, release := testingHeldReportHandlers(t, deviceRemote)
	reportDisconnected := func() {
		if err := reports.ConnectLocationChanged(&DeviceRemoteConnectLocationChangeEvent{}, nil); err != nil {
			t.Fatal(err)
		}
		if err := reports.ConnectChanged(false, nil); err != nil {
			t.Fatal(err)
		}
	}
	// the app disconnects, and the device's report of it arrives and waits
	deviceRemote.RemoveDestination()
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	reportDisconnected()
	// the app connects to another location
	deviceRemote.SetConnectLocation(testingConnectStateLocation("tapped"))
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	told := []string{
		"location:connected", "connect:true",
		"location:nil", "connect:false",
		"location:tapped", "connect:true",
	}
	connect.AssertEqual(t, recorder.get(), told)

	// the report of the disconnect is handled once the connect ended
	release()
	if !reports.drain() {
		t.Fatal("the reports were not handled")
	}
	connect.AssertEqual(t, recorder.get(), told)

	// a disconnect of the device's own, which arrives after the write was sent,
	// is told
	reportDisconnected()
	if !reports.drain() {
		t.Fatal("the device's disconnect was not handled")
	}
	connect.AssertEqual(t, recorder.get(), append(told, "location:nil", "connect:false"))
}
