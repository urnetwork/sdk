//go:build !js

package sdk

// The network change drill, the log upload and the log flush are not available
// on a hosted device. The devices are served as the proxy host serves them,
// connected through a stub window.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/glog/v2026"
)

// A connected hosted device, and the rpc client of a remote synced with it.
func testing_newHostedToolsDevice(t *testing.T, ctx context.Context) (*testingHostedRpcDevice, *DeviceRemote, *rpcClient) {
	t.Helper()
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	connect.AssertEqual(t, err, nil)
	hosted := testing_newHostedRpcDeviceWithSettings(t, ctx, networkSpace, byJwt, func(settings *DeviceLocalSettings) {
		settings.HostedIncompatible = true
		settings.DisableLogging = true
		settings.AllowProvider = false
		settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
			return &rpcLeakTestGenerator{}
		}
	})
	hosted.deviceLocal.SetUpgradeMuxSettings(nil)
	hosted.deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("hosted"))
	if _, ok := hosted.deviceLocal.multiClient(); !ok {
		t.Fatal("the hosted device has no window")
	}
	hosted.serveGeneration("generation-1")
	deviceRemote := hosted.newRemoteWithSettings(t, func(settings *deviceRpcSettings) {
		settings.BrowserStateOnly = false
	})
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	service := deviceRemote.getService()
	if service == nil {
		t.Fatal("the remote has no rpc service after its sync")
	}
	return hosted, deviceRemote, service
}

// Each way to the tool returns with what it did done: the device's method and
// the rpc run on the caller's goroutine, or answer after they ran.
func TestHostedDevicesHaveNoNetworkChangeTool(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	first, _, firstService := testing_newHostedToolsDevice(t, ctx)
	second, _, secondService := testing_newHostedToolsDevice(t, ctx)

	var networkChangeCount atomic.Int64
	unregister := connect.AddNetworkChangeListener(func() {
		networkChangeCount.Add(1)
	})
	defer unregister()

	for _, hosted := range []struct {
		name    string
		device  *DeviceLocal
		service *rpcClient
	}{
		{name: "first", device: first.deviceLocal, service: firstService},
		{name: "second", device: second.deviceLocal, service: secondService},
	} {
		hosted.device.SimulateNetworkChange()
		if count := networkChangeCount.Swap(0); count != 0 {
			t.Errorf("%s: the device made %d network changes, want none", hosted.name, count)
		}
		err := rpcCallNoArgVoid(hosted.service, "DeviceLocalRpc.SimulateNetworkChange", func() {})
		if err != nil {
			t.Fatalf("%s: the rpc answered %v", hosted.name, err)
		}
		if count := networkChangeCount.Swap(0); count != 0 {
			t.Errorf("%s: the rpc made %d network changes, want none", hosted.name, count)
		}
	}
}

// The tool stays for a device that is not hosted.
func TestDeviceNetworkChangeToolMakesOneNetworkChange(t *testing.T) {
	device := &DeviceLocal{
		settings:            &DeviceLocalSettings{},
		remoteUserNatClient: &connect.RemoteUserNatMultiClient{},
	}
	networkChangeCount := 0
	unregister := connect.AddNetworkChangeListener(func() { networkChangeCount += 1 })
	defer unregister()

	device.SimulateNetworkChange()

	if networkChangeCount != 1 {
		t.Fatalf("the tool made %d network changes, want 1", networkChangeCount)
	}
}

// A hosted device takes no report of a network change, which its host would
// send it.
func TestHostedDeviceTakesNoNetworkReport(t *testing.T) {
	device := &DeviceLocal{
		settings:              &DeviceLocalSettings{HostedIncompatible: true},
		log:                   connect.NewNoopLogger(),
		networkChangeRequests: make(chan struct{}, 1),
	}
	networkQualityChangeCount := 0
	unregister := connect.AddNetworkQualityChangeListener(func() { networkQualityChangeCount += 1 })
	defer unregister()

	for _, report := range []struct {
		name string
		send func()
	}{
		{name: "NetworkChanged", send: device.NetworkChanged},
		{name: "NotifyNetworkChange", send: device.NotifyNetworkChange},
	} {
		report.send()
		// an admitted report is queued by the call itself
		select {
		case <-device.networkChangeRequests:
			t.Fatalf("%s was admitted", report.name)
		default:
		}
	}
	device.NetworkQualityChanged()
	if networkQualityChangeCount != 0 {
		t.Fatalf("NetworkQualityChanged reported %d changes, want none", networkQualityChangeCount)
	}
}

// The upload answers its caller that it is not available, over the rpc too,
// and posts nothing.
func TestHostedDeviceHasNoLogUpload(t *testing.T) {
	restoreTestingLogDir(t)
	if err := SetLogDir(t.TempDir()); err != nil {
		t.Fatalf("SetLogDir: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted, deviceRemote, service := testing_newHostedToolsDevice(t, ctx)
	var postCount atomic.Int64
	hosted.deviceLocal.GetApi().setHttpPostStreamRaw(func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
		postCount.Add(1)
		_, _ = io.Copy(io.Discard, body)
		return []byte("{}"), nil
	})

	if err := hosted.deviceLocal.UploadLogs(NewId().String(), nil); !errors.Is(err, errUploadLogsHosted) {
		t.Errorf("UploadLogs = %v, want %v", err, errUploadLogsHosted)
	}
	if err := hosted.deviceLocal.UploadLogsWithFiles(NewId().String(), nil, nil); !errors.Is(err, errUploadLogsHosted) {
		t.Errorf("UploadLogsWithFiles = %v, want %v", err, errUploadLogsHosted)
	}
	record := newTestingUploadLogsCallbackRecord()
	if err := deviceRemote.UploadLogs(NewId().String(), record.callback()); err != nil {
		t.Fatalf("the remote's UploadLogs = %v", err)
	}
	record.waitCall(t, "the remote's upload")
	results, errs := record.calls()
	if results[0] != nil || errs[0] == nil || errs[0].Error() != errUploadLogsHosted.Error() {
		t.Errorf("the remote's callback got %+v, %v, want %v", results[0], errs[0], errUploadLogsHosted)
	}
	if count := postCount.Load(); count != 0 {
		t.Errorf("%d uploads were posted, want none", count)
	}
	if deviceRemote.getService() != service {
		t.Error("a refused upload ended the rpc session")
	}
}

// Whether flush puts the lines logged before it into the files under dir. glog
// flushes on its own too, now and then, so flush did it only when each of a
// few lines is there right after its call.
func testingFlushesLog(t *testing.T, dir string, flush func()) bool {
	t.Helper()
	for i := range 3 {
		line := fmt.Sprintf("flush line %d of %s", i, NewId())
		glog.Info(line)
		flush()
		logged := false
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read the log directory: %v", err)
		}
		for _, entry := range entries {
			logBytes, err := os.ReadFile(filepath.Join(dir, entry.Name()))
			if err != nil {
				t.Fatalf("read a log file: %v", err)
			}
			logged = logged || strings.Contains(string(logBytes), line)
		}
		if !logged {
			return false
		}
	}
	return true
}

func TestHostedDeviceHasNoLogFlush(t *testing.T) {
	restoreTestingLogDir(t)
	dir := t.TempDir()
	if err := SetLogDir(dir); err != nil {
		t.Fatalf("SetLogDir: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted, _, service := testing_newHostedToolsDevice(t, ctx)

	if testingFlushesLog(t, dir, hosted.deviceLocal.FlushGlog) {
		t.Error("the device flushed the log")
	}
	flushOverRpc := func() {
		if err := rpcCallNoArgVoid(service, "DeviceLocalRpc.FlushGlog", func() {}); err != nil {
			t.Errorf("the rpc answered %v", err)
		}
	}
	if testingFlushesLog(t, dir, flushOverRpc) {
		t.Error("the rpc flushed the log")
	}
	// the tool stays for a device that is not hosted
	device := &DeviceLocal{settings: &DeviceLocalSettings{}}
	if !testingFlushesLog(t, dir, device.FlushGlog) {
		t.Error("a device that is not hosted did not flush the log")
	}
}
