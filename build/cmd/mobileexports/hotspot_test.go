package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The android binding binds the sdk and the hotspot proxy together, as the
// Makefile's build_android does. The hotspot package's whole api must bind:
// the broad omission policy accepts any identifier that contains "Proxy", so
// this test holds the package to no omission at all, and the same for the
// proxy's status types, which live in the sdk (hotspot_proxy.go) so the device
// api carries them. Its java class names must also differ from the package
// facade's by more than case, since a case-insensitive disk keeps one of two
// such files.
func TestHotspotProxyBindsForAndroidWithoutOmissions(t *testing.T) {
	outputDirectory := t.TempDir()
	command := exec.Command(
		"go", "run", "golang.org/x/mobile/cmd/gobind",
		"-lang=java",
		"-tags=sdk_mobile_bind",
		"-outdir="+outputDirectory,
		"-javapkg=com.bringyour",
		"github.com/urnetwork/sdk/v2026",
		"github.com/urnetwork/sdk/v2026/hotspot",
	)
	command.Dir = "../.."
	command.Env = append(
		os.Environ(),
		"GOEXPERIMENT=greenteagc",
		"GOPROXY=off",
		"GOSUMDB=off",
		"GOWORK=off",
	)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("generate java bindings: %v\n%s", err, output)
	}
	if err := validateMobileExports(outputDirectory); err != nil {
		t.Fatalf("validate generated Java: %v", err)
	}

	hotspotDirectory := filepath.Join(outputDirectory, "java", "com", "bringyour", "hotspot")
	entries, err := os.ReadDir(hotspotDirectory)
	if err != nil {
		t.Fatal(err)
	}
	foldedNames := map[string]string{}
	classNames := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if folded, ok := foldedNames[strings.ToLower(name)]; ok {
			t.Errorf("java files %s and %s differ only in case", folded, name)
		}
		foldedNames[strings.ToLower(name)] = name
		classNames[strings.TrimSuffix(name, ".java")] = true

		contents, err := os.ReadFile(filepath.Join(hotspotDirectory, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(contents), "\n") {
			if strings.Contains(line, "// skipped ") {
				t.Errorf("%s omits part of the hotspot api: %s", name, strings.TrimSpace(line))
			}
		}
	}
	for _, className := range []string{
		"Hotspot",
		"HotspotProxy",
		"HotspotInterface",
		"HotspotInterfaceList",
	} {
		if !classNames[className] {
			t.Errorf("the android binding has no %s class: %v", className, entries)
		}
	}

	sdkDirectory := filepath.Join(outputDirectory, "java", "com", "bringyour", "sdk")
	for _, className := range []string{
		"HotspotProxyStatus",
		"HotspotProxyStatusChangeListener",
		"HotspotProxyEndpoint",
		"HotspotProxyEndpointList",
		// the devices on the proxy (PROXY-DEVICES.md)
		"HotspotProxyDevice",
		"HotspotProxyDeviceList",
		"HotspotProxyBlockedDevice",
		"HotspotProxyBlockedDeviceList",
		"HotspotProxyDevices",
		"HotspotProxyDeviceEvent",
		"HotspotProxyDevicesChangeListener",
		"HotspotProxyDeviceEventListener",
		"HotspotProxyDeviceLabel",
		"HotspotProxyDeviceLabelList",
		"HotspotProxyDevicePreferences",
		"ProxyViewController",
		"ProxyDevicesListener",
		"ProxyDeviceEventListener",
		"HotspotProxyDevicesLinkTarget",
	} {
		contents, err := os.ReadFile(filepath.Join(sdkDirectory, className+".java"))
		if err != nil {
			t.Errorf("the android binding has no sdk %s class: %v", className, err)
			continue
		}
		for _, line := range strings.Split(string(contents), "\n") {
			if strings.Contains(line, "// skipped ") {
				t.Errorf("%s omits part of the hotspot api: %s", className, strings.TrimSpace(line))
			}
		}
	}

	proxySource, err := os.ReadFile(filepath.Join(hotspotDirectory, "HotspotProxy.java"))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{
		"public native void setEnabled(boolean enabled);",
		"public native boolean getEnabled();",
		"public native void setInterfaces(HotspotInterfaceList interfaces);",
		"public native void regenerateCredentials();",
		"public native com.bringyour.sdk.HotspotProxyStatus getStatus();",
		"public native com.bringyour.sdk.Sub addStatusChangeListener(com.bringyour.sdk.HotspotProxyStatusChangeListener listener);",
		"public native com.bringyour.sdk.HotspotProxyDevices getDevices();",
		"public native com.bringyour.sdk.Sub addDevicesChangeListener(com.bringyour.sdk.HotspotProxyDevicesChangeListener listener);",
		"public native com.bringyour.sdk.Sub addDeviceEventListener(com.bringyour.sdk.HotspotProxyDeviceEventListener listener);",
		"public native void disconnectDevice(String deviceId);",
		"public native void allowDevice(String deviceId);",
		"public native void setDeviceLabel(String deviceId, String label);",
		"public native void setNotifyOnJoin(boolean notifyOnJoin);",
		"public native void close();",
	} {
		if !strings.Contains(string(proxySource), method) {
			t.Errorf("HotspotProxy.java has no %q", method)
		}
	}

	// the device api reaches the proxy from every app
	deviceSource, err := os.ReadFile(filepath.Join(sdkDirectory, "Device.java"))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{
		"public HotspotProxyStatus getHotspotProxyStatus();",
		"public void setHotspotProxyEnabled(boolean enabled);",
		"public void regenerateHotspotProxyCredentials();",
		"public Sub addHotspotProxyStatusChangeListener(HotspotProxyStatusChangeListener listener);",
		"public HotspotProxyDevices getHotspotProxyDevices();",
		"public Sub addHotspotProxyDevicesChangeListener(HotspotProxyDevicesChangeListener listener);",
		"public Sub addHotspotProxyDeviceEventListener(HotspotProxyDeviceEventListener listener);",
		"public void disconnectHotspotProxyDevice(String deviceId);",
		"public void allowHotspotProxyDevice(String deviceId);",
		"public void setHotspotProxyDeviceLabel(String deviceId, String label);",
		"public void setHotspotProxyNotifyOnJoin(boolean notifyOnJoin);",
	} {
		if !strings.Contains(string(deviceSource), method) {
			t.Errorf("Device.java has no %q", method)
		}
	}
}
