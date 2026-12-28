package sdk

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The memory report names what each of the process's pools holds free, as
// MemoryUsed counts it, and the crossings of the backstop's line that emptied
// them.
func TestMemoryReportNamesThePools(t *testing.T) {
	if scratchDeviceInFreshProcess(t) {
		return
	}
	var reading atomic.Int64
	// no provider, whose dials move the pools between the test's reads
	device := poolRetainedTestStillDevice(t, func(settings *DeviceLocalSettings) {
		// no brake samples it: the test's own look crosses the line
		settings.memoryBrake = nil
		settings.testingMemoryBackstopMeasure = func() ByteCount { return ByteCount(reading.Load()) }
		settings.memoryBackstop.MeasureInterval = 0
	})
	ledger := func() map[string]int64 {
		encoded, err := json.Marshal(device.memoryReportView().Ledger)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(encoded, &fields); err != nil {
			t.Fatal(err)
		}
		values := map[string]int64{}
		for _, name := range []string{
			"message_pool_free_bytes", "send_item_pool_free_bytes", "decoded_pack_pool_free_bytes", "quic_free_list_bytes", "pool_trims",
			"soft_limit_pool_trims", "headroom_floor_pool_trims", "headroom_return_count", "headroom_returned_bytes",
		} {
			value, ok := fields[name].(float64)
			if !ok {
				t.Fatalf("the report's ledger has no %s: %s", name, encoded)
			}
			values[name] = int64(value)
		}
		return values
	}
	poolRetainedTestSizePools()
	poolRetainedTestFill(12288, 60)
	pools := connect.GetPoolRetainedStats()
	usage := device.MemoryUsed()
	full := ledger()
	for _, c := range []struct {
		name  string
		usage int64
		want  ByteCount
	}{
		{name: "message_pool_free_bytes", usage: usage.MessagePoolRetainedByteCount, want: pools.MessagePoolByteCount},
		{name: "send_item_pool_free_bytes", usage: usage.SendItemPoolRetainedByteCount, want: pools.SendItemPoolByteCount},
		{name: "decoded_pack_pool_free_bytes", usage: usage.DecodedPackPoolRetainedByteCount, want: pools.DecodedPackPoolByteCount},
		{name: "quic_free_list_bytes", usage: usage.QuicFreeListRetainedByteCount, want: pools.QuicFreeListByteCount},
	} {
		if full[c.name] != int64(c.want) || c.usage != int64(c.want) {
			t.Errorf("%s: the report says %d and MemoryUsed %d, want the pool's %d", c.name, full[c.name], c.usage, c.want)
		}
	}
	if full["message_pool_free_bytes"] < 60*12288 || full["quic_free_list_bytes"] <= 0 || full["pool_trims"] != 0 {
		t.Errorf("the report's pools are %v", full)
	}
	// the brakes' edges are the process's
	if full["soft_limit_pool_trims"] != memoryBrakeSoftLimitPoolTrim.trimCount.Load() ||
		full["headroom_floor_pool_trims"] != memoryBrakeHeadroomFloorPoolTrim.trimCount.Load() {
		t.Errorf("the report's brake trims are %v, the edges' %d and %d",
			full, memoryBrakeSoftLimitPoolTrim.trimCount.Load(), memoryBrakeHeadroomFloorPoolTrim.trimCount.Load())
	}
	// and so are their returns of idle memory
	returns := processMemoryBrakeHeadroomReturn
	if full["headroom_return_count"] != returns.returnCount.Load() || full["headroom_returned_bytes"] != returns.returnByteCount.Load() {
		t.Errorf("the report's returns are %v, the process's %d of %d bytes", full, returns.returnCount.Load(), returns.returnByteCount.Load())
	}
	backstop := device.transferMemory.memoryBackstop()
	reading.Store(int64(backstop.LineByteCount() + 1))
	backstop.Over()
	if trimmed := ledger(); trimmed["pool_trims"] != 1 || full["message_pool_free_bytes"]-60*12288 < trimmed["message_pool_free_bytes"] {
		t.Errorf("after one crossing the report's pools are %v, before it %v", trimmed, full)
	}
}
