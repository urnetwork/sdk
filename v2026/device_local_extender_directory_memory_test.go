package sdk

// What the extender directory of a device's network space holds is in the
// device's memory (owner 2026-12-19, "count all, limit the big"; connect
// net_extender_directory_memory.go). The directory is the space's, which is
// there before any device and can be shared by several.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Applies count signed records to the space's directory, as its dns bootstrap
// and its feed do, and returns the bytes the directory came to count.
func extenderDirectoryTestApply(t *testing.T, networkSpace *NetworkSpace, signer *testProofDropSigner, count int) int64 {
	t.Helper()
	directory := networkSpace.extenderDirectory
	byteCount := directory.HeldByteCount()
	for index := range count {
		record, _ := signer.record(t, index, false)
		if changed, err := directory.ApplyRecord(record, connect.ExtenderSourceDns); err != nil || !changed {
			t.Fatalf("record %d: applied %t, %v", index, changed, err)
		}
	}
	return directory.HeldByteCount() - byteCount
}

// The device counts what its space's extender directory holds: records applied
// to the directory move the device's memory total, its memory report's, the
// startup trace's ledger total and the charged bytes its memory brake's
// headroom takes as tracked, each by the bytes the directory counts, and a
// directory that lets them go moves them back. Root cause: none of them counted
// the directory, which holds 0.12 MiB at the packet tunnel's active record cap,
// and the brake took it for the runtime's untracked memory.
func TestDeviceLocalCountsWhatTheExtenderDirectoryHolds(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	networkSpace := scratchDeviceNewSpace(t)
	signer := newTestProofDropSigner(t)
	networkSpace.extenderDirectory.SetRootKeys(signer.rootKeySet)
	device := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), func(settings *DeviceLocalSettings) {
		// a provider's dials move the device's ledgers between two reads
		settings.AllowProvider = false
	})
	if device.memoryBrake == nil || device.memoryBrake.chargedByteCount == nil {
		t.Fatal("the device has no memory brake reading its ledgers")
	}
	// what the space's api requests and dials hold in the device's ledgers and
	// the pools, which come and go on their own
	moving := func() int64 {
		usage := device.MemoryUsed()
		return usage.DnsByteCount + usage.poolRetainedByteCount() +
			usage.TransferRootUsedByteCount + usage.TransferRootCountedByteCount +
			usage.DialLedgerUsedByteCount + usage.DialLedgerCountedByteCount +
			usage.PlatformTransportUsedByteCount
	}
	readOnce := func() map[string]int64 {
		var report struct {
			Ledger struct {
				TotalByteCount int64 `json:"total_bytes"`
			} `json:"ledger"`
		}
		encoded, err := json.Marshal(memoryReport{Ledger: device.memoryReportView().Ledger})
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(encoded, &report); err != nil {
			t.Fatal(err)
		}
		var sample startupTraceDeviceSample
		device.startupTraceDeviceSample(&sample)
		return map[string]int64{
			"memory total":                  device.MemoryUsed().TotalByteCount,
			"memory report's total":         report.Ledger.TotalByteCount,
			"startup trace's ledger total":  sample.ledgerByteCount,
			"memory brake's charged memory": int64(device.memoryBrake.chargedByteCount()),
		}
	}
	// each less what moves on its own, which held still while they were read
	read := func() map[string]int64 {
		for {
			movingByteCount := moving()
			values := readOnce()
			if moving() == movingByteCount {
				for name := range values {
					values[name] -= movingByteCount
				}
				return values
			}
			time.Sleep(time.Millisecond)
		}
	}

	const recordCount = 64
	empty := read()
	heldByteCount := extenderDirectoryTestApply(t, networkSpace, signer, recordCount)
	full := read()
	networkSpace.extenderDirectory.Reset(signer.rootKeySet)
	cleared := read()
	t.Logf("%d records are %d bytes of the directory", recordCount, heldByteCount)
	if heldByteCount < recordCount*1024 {
		t.Fatalf("the directory counts %d bytes for %d records", heldByteCount, recordCount)
	}
	for name := range full {
		// the sampler's samples are within an eighth
		if moved := full[name] - empty[name]; moved < heldByteCount*7/8 || heldByteCount*9/8 < moved {
			t.Errorf("DEVICE_MEMORY_MISSES_THE_EXTENDER_DIRECTORY: the device's %s moved by %d when the directory came to hold %d", name, moved, heldByteCount)
		}
		if moved := full[name] - cleared[name]; moved < heldByteCount*7/8 || heldByteCount*9/8 < moved {
			t.Errorf("DEVICE_MEMORY_MISSES_THE_EXTENDER_DIRECTORY: the device's %s moved by %d when the directory let go of %d", name, moved, heldByteCount)
		}
	}
}

// Two devices on one space each count its directory, and one that has closed
// counts none of it: the directory goes on without it, as the other device's
// count does. A device on a space that reads an extender host's directory
// counts the host's.
func TestDeviceLocalCountsTheExtenderDirectoryOfItsSpaceWhileOpen(t *testing.T) {
	still := func(settings *DeviceLocalSettings) {
		settings.AllowProvider = false
	}
	counted := func(device *DeviceLocal) int64 {
		return device.MemoryUsed().ExtenderDirectoryByteCount
	}

	networkSpace := scratchDeviceNewSpace(t)
	signer := newTestProofDropSigner(t)
	networkSpace.extenderDirectory.SetRootKeys(signer.rootKeySet)
	first := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), still)
	second := scratchDeviceNewIosDevice(t, networkSpace, scratchDeviceKeyMaterial(t), still)
	extenderDirectoryTestApply(t, networkSpace, signer, 16)
	want := networkSpace.extenderDirectory.HeldByteCount()
	if counted(first) != want || counted(second) != want {
		t.Errorf("the devices count %d and %d bytes of the directory, which holds %d", counted(first), counted(second), want)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := first.CloseAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	if byteCount := counted(first); byteCount != 0 {
		t.Errorf("the closed device counts %d bytes of the directory", byteCount)
	}
	// beside it, the sampler keeps its samples for the drain after the join,
	// and an api request of the space that was in flight counts in the connect
	// ledger it started in until it ends
	usage := first.MemoryUsed()
	if byteCount := usage.TotalByteCount - usage.poolRetainedByteCount() - usage.MemorySamplerByteCount -
		usage.DialLedgerUsedByteCount - usage.DialLedgerCountedByteCount; byteCount != 0 {
		t.Errorf("the closed device's total holds %d bytes of no owner it has", byteCount)
	}
	if byteCount := counted(second); byteCount != networkSpace.extenderDirectory.HeldByteCount() || byteCount < want {
		t.Errorf("the open device counts %d bytes of the directory, which holds %d", byteCount, want)
	}

	hostCtx, hostCancel := context.WithCancel(t.Context())
	defer hostCancel()
	host := NewNetworkSpaceWithUrls(hostCtx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings())
	defer host.close()
	hosted := NewNetworkSpaceWithUrlsOnExtenderHost(hostCtx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings(), host)
	t.Cleanup(hosted.close)
	if hosted.extenderDirectory != nil || host.extenderDirectory == nil {
		t.Fatal("the space does not read its host's directory")
	}
	device := scratchDeviceNewIosDevice(t, hosted, scratchDeviceKeyMaterial(t), still)
	for i := range 16 {
		host.extenderDirectory.AddBootstrap(netip.MustParseAddr(fmt.Sprintf("192.0.2.%d", i+1)), connect.ExtenderSourceDns)
	}
	if byteCount, want := counted(device), host.extenderDirectory.HeldByteCount(); byteCount != want || byteCount <= 0 {
		t.Errorf("the device counts %d bytes of the host's directory, which holds %d", byteCount, want)
	}
}
