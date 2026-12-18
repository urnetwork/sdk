//go:build !ios_extension && !js

// The app and forwarding producers are driven through their adapters, then inspected at rest and in a bundle.
package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Frozen time keeps every call in one flush interval.
type testAppSupportClock struct{ sidecar.RealClock }

// The same instant for each event in a window.
func (self testAppSupportClock) Now() time.Time { return time.Unix(1_800_000_000, 0) }

// Explicit flushes drive this fixture.
func (self testAppSupportClock) After(time.Duration) <-chan time.Time { return nil }

// Mirror the root support log's hostile corpus without exporting test fixtures through the app binding.
var testAppSupportCanaries = []string{
	"CANARY-message: the build fails when I run make in my project",
	"CANARY-secret-sk-ant-api03-Zx9Qw8Er7Ty6Ui5Op4As3Df2Gh1Jk0Lz",
	"/Users/canary-person/Documents/CANARY-taxes-2026.pdf",
	"https://canary-internal.example/CANARY/path?token=CANARYQUERY",
	"canary-person+CANARY@example.com",
	"203.0.113.77:CANARY",
	"2001:db8::cafe:CANARY",
	"CANARY-repo-name-billing-audit",
	"CANARY-agent-name-release-bot",
	"Подробности CANARY-ошибки на русском",
	"失败的原因 CANARY 是什么",
	"CANARY\x00with\nnewlines\tand\x1bcontrols",
	"hunter2-CANARY-password",
	"1.0-CANARYSUFFIX",
	strings.Repeat("CANARY-long-", 40),
}

// Ids that stand for objects: 16 random-looking bytes each, fixed so the test repeats.
var testAppSupportIds = [][]byte{
	{0x43, 0x41, 0x4e, 0x41, 0x52, 0x59, 0x01, 0x9a, 0x7c, 0x3e, 0x55, 0xd1, 0x08, 0xb2, 0x6f, 0xe4},
	{0x9f, 0x2b, 0x77, 0x10, 0xc4, 0x3d, 0xa8, 0x51, 0xe6, 0x0b, 0x92, 0x4f, 0x13, 0x88, 0xdc, 0x25},
	{0x01, 0x93, 0x5a, 0x2e, 0x7b, 0x44, 0x7c, 0x10, 0x8a, 0x5d, 0x39, 0xee, 0x61, 0x02, 0xf7, 0xab},
}

// Look for the raw bytes and the forms an adapter might write.
func testAppSupportPrivacy(t *testing.T, data []byte) {
	t.Helper()
	if bytes.Contains(bytes.ToLower(data), []byte("canary")) {
		t.Fatal("content entered support diagnostics")
	}
	for _, id := range testAppSupportIds {
		encoded := hex.EncodeToString(id)
		for _, form := range []string{string(id), encoded, strings.ToUpper(encoded), encoded[:16], encoded[16:], base64.StdEncoding.EncodeToString(id), base64.RawURLEncoding.EncodeToString(id)} {
			if bytes.Contains(data, []byte(form)) {
				t.Fatal("an object id entered support diagnostics")
			}
		}
	}
}

// Open a deferred ring and inspect both forms after exercising a producer.
func testAppSupportRing(t *testing.T, drive func(log *sidecarSupportLog)) map[string][]*sidecar.SupportLogBundleEvent {
	t.Helper()
	stateDir := t.TempDir()
	settings := sidecar.DefaultSidecarSettings()
	settings.Clock = testAppSupportClock{}
	log := openSidecarSupportLog(stateDir, settings)
	if log == nil {
		t.Fatal("no ring")
	}
	defer log.close()
	log.instanceState(sidecar.SidecarInstanceOpen)
	drive(log)
	log.flushCounts()
	// An empty drain must not repeat the previous interval.
	log.flushCounts()
	bundle, err := log.log.Bundle(nil)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(bundle.Document)
	if err != nil {
		t.Fatal(err)
	}
	testAppSupportPrivacy(t, encoded)
	dir := sidecar.SupportLogDirectory(stateDir)
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(dir, file.Name()))
		if err != nil {
			t.Fatal(err)
		}
		testAppSupportPrivacy(t, data)
	}
	events := map[string][]*sidecar.SupportLogBundleEvent{}
	for _, event := range bundle.Document.Events {
		key := event.Component + "." + event.Code
		events[key] = append(events[key], event)
	}
	return events
}

// Refusals retain only a class. Repeated wake attempts share one activity bucket.
func TestSidecarSupportLogAppCanaries(t *testing.T) {
	events := testAppSupportRing(t, func(log *sidecarSupportLog) {
		store := newTestSidecarKeyStore()
		store.setMode(testKeyStoreFailed)
		adapter := newSidecarKeyStoreAdapter(store)
		adapter.support = log
		for _, text := range testAppSupportCanaries {
			if adapter.PutSecret(text, []byte(text)) != sidecar.SidecarKeyStoreFailed {
				t.Fatal("unexpected successful write")
			}
			adapter.GetSecret(text)
			adapter.DeleteSecret(text)
		}
		for _, id := range testAppSupportIds {
			if adapter.PutSecret(hex.EncodeToString(id), id) != sidecar.SidecarKeyStoreFailed {
				t.Fatal("unexpected successful id write")
			}
		}
		log.instanceState(sidecar.SidecarInstanceLocked)
		log.instanceState(sidecar.SidecarInstanceFailed)
		host := &Sidecar{supportLog: log}
		for range 2 {
			callback := &testSupportWakeCallback{answered: make(chan *SidecarResult, 1)}
			host.Support().Wake(callback)
			if callback.await(t).Ok {
				t.Fatal("wake with no core succeeded")
			}
			log.countWake(true)
		}
	})
	for _, code := range []string{"app.opened", "app.locked", "app.failed", "app.key_unlocked", "app.key_refused"} {
		if len(events[code]) == 0 {
			t.Errorf("missing %s", code)
		}
	}
	for code, class := range map[string]string{"app.failed": "instance", "app.key_refused": "key_store"} {
		for _, event := range events[code] {
			if event.Fields["app_failure"] != class {
				t.Errorf("unexpected class for %s", code)
			}
		}
	}
	for _, code := range []string{"app.wake_taken", "app.wake_dropped"} {
		if got := events[code]; len(got) != 1 || got[0].Fields["count"] != "2-9" {
			t.Errorf("wrong window for %s", code)
		}
	}
}

// A callback during startup wins before the app learns the tunnel is already running.
func TestSidecarSupportLogVpnInitialReadRace(t *testing.T) {
	events := testAppSupportRing(t, func(log *sidecarSupportLog) {
		device := &testingBridgeReportDuringRead{testingListenersDevice: newTestingListenersDevice()}
		device.tunnel = true
		host := newSidecarListenersAppHost(device, func() {}, nil, log)
		host.close()
	})
	if len(events["vpn.forwarding_on"]) != 1 || len(events["vpn.forwarding_off"]) != 0 {
		t.Fatal("a stale startup read entered the forwarding history")
	}
}

// Forwarding status can contain addresses and paths. Only edges and aggregate changes enter the app ring.
func TestSidecarSupportLogVpnCanaries(t *testing.T) {
	events := testAppSupportRing(t, func(log *sidecarSupportLog) {
		device := newTestingListenersDevice()
		status := &BridgeStatus{State: "enforcing_doc", Networks: NewBridgeNetworkStatusList(), Addresses: NewStringList()}
		role := &BridgeNetworkStatus{Hosting: true}
		status.Networks.Add(role)
		device.setStatus(status)
		host := newSidecarListenersAppHost(device, func() {}, nil, log)
		defer host.close()
		host.TunnelChanged(true)
		for i, text := range testAppSupportCanaries {
			role.NetworkId = RequireIdFromBytes(testAppSupportIds[i%len(testAppSupportIds)])
			status.Block = text
			status.Addresses.Add(text)
			role.HeadAlarm = text
			role.CompileCount++
			role.CompileRefusedCount++
			host.BridgeStatusChanged(status)
			host.BridgeStatusChanged(status)
		}
		// A partial snapshot should not count the old compile history again.
		for range 8 {
			host.BridgeStatusChanged(&BridgeStatus{State: status.State, Networks: NewBridgeNetworkStatusList()})
			host.BridgeStatusChanged(status)
		}
		host.TunnelChanged(false)
	})
	if len(events["vpn.forwarding_on"]) != 1 || len(events["vpn.forwarding_off"]) != 2 {
		t.Fatal("missing or duplicated forwarding transition")
	}
	for _, code := range []string{"vpn.rules_changed", "vpn.rules_refused"} {
		if got := events[code]; len(got) != 1 || got[0].Fields["count"] != "10-99" {
			t.Errorf("wrong window for %s", code)
		}
	}
}

// Retain only the arguments for each status read.
type testAppSupportChannel struct{ calls []any }

// An available daemon answers every status.
func (self *testAppSupportChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.calls = append(self.calls, params)
	return nil
}

// This fixture owns no resources.
func (self *testAppSupportChannel) close() {}

// No extra call or error detail crosses the channel after a failed dial.
func TestSidecarSupportLogRemoteRecovery(t *testing.T) {
	channel := &testAppSupportChannel{}
	offline := true
	backend := newSidecarRemoteBackend(t.Context(), func(ctx context.Context) (sidecarControlChannel, error) {
		if offline {
			return nil, errors.New(testAppSupportCanaries[0])
		}
		return channel, nil
	}, defaultSidecarRemoteSettings(), nil, nil)
	defer backend.close()
	if backend.refresh(t.Context()) == nil {
		t.Fatal("offline dial succeeded")
	}
	offline = false
	for range 2 {
		if err := backend.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(channel.calls) != 2 || channel.calls[1] != nil {
		t.Fatal("repeated the connection report")
	}
	report, ok := channel.calls[0].(*sidecarAppStatusParams)
	if !ok || !report.AppReached || !report.AppWasOffline {
		t.Fatal("missing recovery report")
	}
}
