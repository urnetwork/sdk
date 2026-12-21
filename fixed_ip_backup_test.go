package sdk

// Fixed IP's backup as a setting and on the profile (advanced_provider_settings.go):
// what LocalState keeps, refuses, reloads, resets and removes at a sign-out,
// and when the profile the apps build and the device installs carries it.

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/urnetwork/connect"
)

// The record the setting is kept in, as stored.
func testingAdvancedRecordBytes(t *testing.T, localState *LocalState) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(localState.localStorageDir, advancedProviderSettingsFileName))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return data
}

// The backup a Fixed IP profile on Web carries to the connection, as connect's
// spec, nil for none.
func testingInstalledFixedIpBackup(localState *LocalState) *connect.ProviderSpec {
	profile := localState.BuildPerformanceProfile(WindowTypeQuality, true, false, true)
	return toConnectPerformanceProfile(profile).FixedIpBackup
}

// Whether two connect specs name the same target.
func providerSpecsMatch(a *connect.ProviderSpec, b *connect.ProviderSpec) bool {
	if a == nil || b == nil {
		return a == b
	}
	idsMatch := func(a *connect.Id, b *connect.Id) bool {
		if a == nil || b == nil {
			return a == b
		}
		return *a == *b
	}
	return idsMatch(a.ClientId, b.ClientId) &&
		idsMatch(a.LocationId, b.LocationId) &&
		idsMatch(a.LocationGroupId, b.LocationGroupId) &&
		a.BestAvailable == b.BestAvailable
}

// A pointer to a copy of value. Untagged, as its users are: the fixed ip tests
// and the advanced settings tests (device_local_advanced_test.go).
func ptr[T any](value T) *T {
	return &value
}
