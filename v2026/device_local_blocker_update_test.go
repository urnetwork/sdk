package sdk

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The blocker's network updates on an app device: the updater is inert until
// the production key exists, never runs on a hosted device, and otherwise
// fetches through the device's api transport with no credential when the user
// turns the blocker on. Keys come from fixed test seeds, never production.

// A signed update file blocking names, packed as the generator packs (connect
// blocker/main.go): the leading six bytes of SHA256(pepper || name), bucketed
// by the first byte.
func blockerUpdateTestFile(t *testing.T, privateKey ed25519.PrivateKey, version int64, names []string) []byte {
	t.Helper()
	pepper := strings.Repeat("q", 32)
	keys := []uint64{}
	for _, name := range names {
		sum := sha256.Sum256([]byte(pepper + name))
		var key uint64
		for i := 0; i < 6; i += 1 {
			key = key<<8 | uint64(sum[i])
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	buckets := make([]byte, 257*4)
	hostData := []byte{}
	for bucket := 0; bucket <= 256; bucket += 1 {
		offset := 0
		for _, key := range keys {
			if key>>40 < uint64(bucket) {
				offset += 1
			}
		}
		binary.BigEndian.PutUint32(buckets[bucket*4:], uint32(offset))
	}
	for _, key := range keys {
		for i := 4; 0 <= i; i -= 1 {
			hostData = append(hostData, byte(key>>(8*i)))
		}
	}
	payload, err := connect.EncodeBlockerUpdatePayload(&connect.BlockerUpdateTables{
		Version:     version,
		Pepper:      pepper,
		HostBuckets: string(buckets),
		HostData:    string(hostData),
	})
	if err != nil {
		t.Fatal(err)
	}
	signed, err := connect.SignBlockerUpdate(payload, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func blockerUpdateTestTrusted(privateKey ed25519.PrivateKey) *connect.BlockerUpdateSettings {
	settings := connect.DefaultBlockerUpdateSettings()
	settings.PublicKeys = []ed25519.PublicKey{privateKey.Public().(ed25519.PublicKey)}
	// check as soon as the blocker is enabled
	settings.StartJitter = 0
	return settings
}

// the preference fixture's device, with the blocker update seam
func blockerUpdateTestDevice(t *testing.T, fixture *testingAuthClientShape, blockerUpdateSettings *connect.BlockerUpdateSettings) *DeviceLocal {
	t.Helper()
	auth, err := fixture.networkSpace.GetAuthStateSnapshot()
	if err != nil || auth.GetByClientJwt() == "" || auth.GetInstanceId() == nil {
		t.Fatal("accepted stored provider identity is unavailable")
	}
	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = false
	settings.EnableRpc = false
	settings.DisableLogging = true
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator {
		return &testingDnsOwnerGenerator{}
	}
	settings.blockerUpdateSettings = blockerUpdateSettings
	device, err := newDeviceLocalWithOverrides(fixture.networkSpace, auth.GetByClientJwt(),
		"blocker-update-test", "test", "0", auth.GetInstanceId(), settings, connect.NewId())
	if err != nil {
		t.Fatal("actual accepted device construction failed")
	}
	device.SetUpgradeMuxSettings(nil)
	t.Cleanup(func() { testingJoinPreferenceDevice(t, device) })
	return device
}

// Waits for the live device's updater to apply an update. The device's join
// gives an applied update back (releaseTrafficState), so what the update does
// is judged before it.
func blockerUpdateTestAwaitApplied(t *testing.T, device *DeviceLocal) {
	t.Helper()
	timeout := time.After(30 * time.Second)
	for device.MemoryUsed().BlockerByteCount == 0 {
		select {
		case <-time.After(5 * time.Millisecond):
		case <-timeout:
			t.Fatal("the fetched update was not applied")
		}
	}
}

type blockerUpdateTestGet struct {
	requestUrl string
	byJwt      string
}

// Until connect has the production signing key, an app device builds no
// updater: turning the blocker on fetches and reads nothing, as before.
func TestDeviceLocalBlockerUpdatesInertWithoutProductionKey(t *testing.T) {
	if 0 < len(connect.BlockerUpdatePublicKeys()) {
		t.Skip("the production key is committed; the wiring test covers the live path")
	}
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	gets := make(chan blockerUpdateTestGet, 8)
	fixture.api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		gets <- blockerUpdateTestGet{requestUrl: requestUrl, byJwt: byJwt}
		return nil, errors.New("no network in this test")
	})
	device := blockerUpdateTestDevice(t, fixture, nil)
	if device.blockerUpdater != nil {
		t.Fatal("an updater without the production key")
	}
	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	device.SetBlockerEnabled(true)
	connect.AssertEqual(t, true, device.GetBlockerEnabled())
	testingJoinPreferenceDevice(t, device)
	close(gets)
	for get := range gets {
		if strings.Contains(get.requestUrl, "/blocker/") {
			t.Fatalf("fetched %s without the production key", get.requestUrl)
		}
	}
	entries, err := os.ReadDir(fixture.localState.localStorageDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "blocker_update") {
			t.Fatalf("wrote %s without the production key", entry.Name())
		}
	}
}

// With a trusted key, turning the blocker on through the device's setter
// fetches the signed list through the api transport, with no credential and
// the held version named, then caches it in the space's storage directory and
// swaps it into the blocker the mux and multi client share.
func TestDeviceLocalBlockerUpdateWiring(t *testing.T) {
	privateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	// newer than any embedded data set, which was generated in the past, and
	// within the clock skew limit
	version := time.Now().Add(time.Hour).Unix()
	file := blockerUpdateTestFile(t, privateKey, version, []string{"network-only.example"})

	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	gets := make(chan blockerUpdateTestGet, 8)
	fixture.api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if !strings.Contains(requestUrl, "/blocker/") {
			return nil, errors.New("no network in this test")
		}
		gets <- blockerUpdateTestGet{requestUrl: requestUrl, byJwt: byJwt}
		return file, nil
	})
	device := blockerUpdateTestDevice(t, fixture, blockerUpdateTestTrusted(privateKey))
	if device.blockerUpdater == nil {
		t.Fatal("no updater on an app device with local state and a trusted key")
	}
	connect.AssertEqual(t, false, device.GetBlockerEnabled())
	select {
	case get := <-gets:
		t.Fatalf("fetched %s while the blocker was off", get.requestUrl)
	default:
	}

	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	device.SetBlockerEnabled(true)
	var get blockerUpdateTestGet
	select {
	case get = <-gets:
	case <-time.After(30 * time.Second):
		t.Fatal("no fetch after the blocker was turned on")
	}
	apiUrl := fixture.api.apiUrl
	if !strings.HasPrefix(get.requestUrl, apiUrl+"/blocker/update?version=") {
		t.Fatalf("fetched %s, want %s/blocker/update?version=...", get.requestUrl, apiUrl)
	}
	connect.AssertEqual(t, "", get.byJwt)

	blockerUpdateTestAwaitApplied(t, device)
	connect.AssertEqual(t, true, device.blocker.Enabled())
	connect.AssertEqual(t, true, device.blocker.BlockHost("network-only.example"))
	connect.AssertEqual(t, true, device.blocker.BlockHost("sub.network-only.example"))
	// the device's join ends the updater after the check it is in, so the
	// cache and the next check time are in place once it returns
	testingJoinPreferenceDevice(t, device)
	cached, err := os.ReadFile(filepath.Join(fixture.localState.localStorageDir, "blocker_update.bin"))
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, true, bytes.Equal(file, cached))
	if _, err := os.Stat(filepath.Join(fixture.localState.localStorageDir, "blocker_update_check")); err != nil {
		t.Fatalf("no next check time kept: %v", err)
	}
}

// The applied update is counted in the device's memory: MemoryUsed, as the
// apps read it (json, through the c abi's urnet_device_local_memory_used),
// reports the bytes its file holds as BlockerByteCount, at least the file and
// inside TotalByteCount, while the blocker is on. Before, the copy the blocker
// kept was charged to nothing and the reports left it out.
func TestDeviceLocalMemoryUsedCountsTheAppliedBlockerUpdate(t *testing.T) {
	privateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	version := time.Now().Add(time.Hour).Unix()
	file := blockerUpdateTestFile(t, privateKey, version, []string{"network-only.example"})

	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	fetched := make(chan struct{}, 8)
	fixture.api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if !strings.Contains(requestUrl, "/blocker/") {
			return nil, errors.New("no network in this test")
		}
		fetched <- struct{}{}
		// a fresh body per fetch, as the api transport reads it
		return bytes.Clone(file), nil
	})
	device := blockerUpdateTestDevice(t, fixture, blockerUpdateTestTrusted(privateKey))
	// the usage as the apps read it
	readUsage := func() (blockerByteCount int64, totalByteCount int64) {
		encoded, err := json.Marshal(device.MemoryUsed())
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		blocker, _ := fields["BlockerByteCount"].(float64)
		total, _ := fields["TotalByteCount"].(float64)
		return int64(blocker), int64(total)
	}
	if blockerByteCount, _ := readUsage(); blockerByteCount != 0 {
		t.Fatalf("the built-in list is counted as %d bytes", blockerByteCount)
	}

	if err := device.SetAutoSave(true); err != nil {
		t.Fatal(err)
	}
	device.SetBlockerEnabled(true)
	select {
	case <-fetched:
	case <-time.After(30 * time.Second):
		t.Fatal("no fetch after the blocker was turned on")
	}
	blockerUpdateTestAwaitApplied(t, device)
	connect.AssertEqual(t, true, device.blocker.BlockHost("network-only.example"))

	blockerByteCount, totalByteCount := readUsage()
	if blockerByteCount < int64(len(file)) {
		t.Fatalf("the applied %d-byte update is counted as %d bytes", len(file), blockerByteCount)
	}
	if totalByteCount < blockerByteCount {
		t.Fatalf("the total %d leaves out the update's %d bytes", totalByteCount, blockerByteCount)
	}
}

// A closed device gives back the update its blocker applied: joined, it counts
// no byte of the file and its blocker, still on, reads the built-in list. The
// cached file stays for the next device. Root cause: the updater ended with
// the device and left the blocker the update, so a closed device held and
// counted the file, up to 2 MiB, for as long as an app referenced it.
func TestDeviceLocalCloseGivesBackTheAppliedBlockerUpdate(t *testing.T) {
	privateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	version := time.Now().Add(time.Hour).Unix()
	file := blockerUpdateTestFile(t, privateKey, version, []string{"network-only.example"})

	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	fixture.api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		if !strings.Contains(requestUrl, "/blocker/") {
			return nil, errors.New("no network in this test")
		}
		return bytes.Clone(file), nil
	})
	device := blockerUpdateTestDevice(t, fixture, blockerUpdateTestTrusted(privateKey))
	device.SetBlockerEnabled(true)
	blockerUpdateTestAwaitApplied(t, device)
	connect.AssertEqual(t, true, device.blocker.BlockHost("network-only.example"))

	testingJoinPreferenceDevice(t, device)
	if usage := device.MemoryUsed(); usage.BlockerByteCount != 0 {
		t.Errorf("CLOSED_DEVICE_COUNTED: the closed device counts %d bytes of the blocker's update, want none", usage.BlockerByteCount)
	}
	connect.AssertEqual(t, false, device.blocker.BlockHost("network-only.example"))
	connect.AssertEqual(t, true, device.GetBlockerEnabled())
	cached, err := os.ReadFile(filepath.Join(fixture.localState.localStorageDir, "blocker_update.bin"))
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, true, bytes.Equal(file, cached))
}

// A hosted device or a space without local state gets no updater, even with a
// trusted key.
func TestDeviceLocalBlockerUpdaterGate(t *testing.T) {
	privateKey := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	localState := &LocalState{localStorageDir: t.TempDir()}
	for name, c := range map[string]struct {
		settings   *DeviceLocalSettings
		localState *LocalState
		want       bool
	}{
		"hosted":         {settings: &DeviceLocalSettings{HostedIncompatible: true, blockerUpdateSettings: blockerUpdateTestTrusted(privateKey)}, localState: localState, want: false},
		"no local state": {settings: &DeviceLocalSettings{blockerUpdateSettings: blockerUpdateTestTrusted(privateKey)}, localState: nil, want: false},
		"app device":     {settings: &DeviceLocalSettings{blockerUpdateSettings: blockerUpdateTestTrusted(privateKey)}, localState: localState, want: true},
	} {
		ctx, cancel := context.WithCancel(context.Background())
		device := &DeviceLocal{blocker: connect.NewBlockerWithDefaults()}
		device.startBlockerUpdater(ctx, c.settings, c.localState, connect.NewNoopLogger())
		if got := device.blockerUpdater != nil; got != c.want {
			t.Errorf("%s: updater %t, want %t", name, got, c.want)
		}
		cancel()
		done := make(chan struct{})
		go func() {
			device.waitLifecycleWorkers()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the updater did not join", name)
		}
	}
}
