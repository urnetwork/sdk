package sdk

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// API work that outlived its device is counted while no device of its space is
// open: in the memory report of every device of the process, their totals, the
// startup trace's and the charged bytes of the memory brake, each by the
// work's own bytes. The space's next device takes it into its connect ledger,
// from which it is given back as it ends.
func TestDeviceLocalCountsApiWorkNoDeviceHolds(t *testing.T) {
	const byteCount = int64(3 * 1024 * 1024)
	policies := closeApiClaimsPolicies()
	fixture := testingAuthClientShapeSpace(t)
	device := newSettingsOwnershipDevice(t, fixture, policies["ios"](), true)
	uncount := device.clientStrategy.CountApiMemory(connect.ByteCount(byteCount))
	defer uncount()
	if counted := device.MemoryUsed().DialLedgerCountedByteCount; counted < byteCount {
		t.Fatalf("the open device's connect ledger counts %d, want at least the work's %d", counted, byteCount)
	}

	// a device of another space, open all along
	other := newSettingsOwnershipDevice(t, testingAuthClientShapeSpace(t), policies["ios"](), true)
	if other.memoryBrake == nil || other.memoryBrake.chargedByteCount == nil {
		t.Fatal("the device has no memory brake reading its ledgers")
	}
	read := func() map[string]int64 {
		usage := other.MemoryUsed()
		var report struct {
			Ledger struct {
				TotalByteCount      int64 `json:"total_bytes"`
				UnownedApiByteCount int64 `json:"unowned_api_bytes"`
			} `json:"ledger"`
		}
		encoded, err := json.Marshal(memoryReport{Ledger: other.memoryReportView().Ledger})
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(encoded, &report); err != nil {
			t.Fatal(err)
		}
		var sample startupTraceDeviceSample
		other.startupTraceDeviceSample(&sample)
		return map[string]int64{
			"unowned api bytes":             usage.UnownedApiByteCount,
			"memory total":                  usage.TotalByteCount,
			"memory report's unowned bytes": report.Ledger.UnownedApiByteCount,
			"memory report's total":         report.Ledger.TotalByteCount,
			"startup trace's ledger total":  sample.ledgerByteCount,
			"memory brake's charged memory": int64(other.memoryBrake.chargedByteCount()),
		}
	}
	// what else moves meanwhile, a pool or a dial of the open device's
	const slackByteCount = byteCount / 3
	check := func(what string, before map[string]int64, after map[string]int64, want int64) {
		t.Helper()
		for name := range after {
			if moved := after[name] - before[name]; moved < want-slackByteCount || want+slackByteCount < moved {
				t.Errorf("%s: the open device's %s moved by %d, want about %d", what, name, moved, want)
			}
		}
	}
	owned := read()
	closeApiClaimsClose(t, "ios", device)
	closeApiClaimsCheckGivenBack(t, "ios", device)
	unowned := read()
	check("the device closed", owned, unowned, byteCount)

	next := newSettingsOwnershipDevice(t, fixture, policies["ios"](), true)
	check("the next device opened", unowned, read(), -byteCount)
	if counted := next.MemoryUsed().DialLedgerCountedByteCount; counted < byteCount {
		t.Errorf("the next device's connect ledger counts %d, want at least the work's %d", counted, byteCount)
	}
	uncount()
	if err := next.CloseAndWait(context.Background()); err != nil {
		t.Fatal(err)
	}
	closeApiClaimsCheckGivenBack(t, "ios: the next device", next)
}
