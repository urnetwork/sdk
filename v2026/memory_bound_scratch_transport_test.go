package sdk

// The iOS window carrier the transport scratch bounds measure (connect
// memory_bound_scratch_transport_test.go, built by
// memoryBoundScratchTransportIosSettings), read from the sdk's own
// constructors at the packet tunnel's 32/32 profile: the device settings the
// iOS constructor selects, its dial ledger and carrier budget as
// NewDeviceLocalWithMemoryTarget builds them, and a window carrier's settings
// as windowPlatformTransportSettings builds them. The bounds measure each
// carrier operation against these charges, so a change of the profile here
// changes what they hold the operations to: this pins the two together.

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The iOS window carrier's charges, as the sdk builds them, are the ones the
// connect scratch bounds measure against (see the file header).
func TestMemoryBoundScratchTransportIosCarrierProfileIsTheMeasuredOne(t *testing.T) {
	previousTarget := connect.MemoryBudget()
	// the packet tunnel's process (SetMemoryLimit)
	connect.SetMemoryBudget(iosPacketTunnelMemoryTargetByteCount)
	t.Cleanup(func() {
		connect.SetMemoryBudget(previousTarget)
	})
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(iosPacketTunnelMemoryTargetByteCount, "ios", false)
	if settings.MemoryTargetByteCount != iosPacketTunnelMemoryTargetByteCount || !settings.LowMemoryProfile ||
		settings.RuntimeSoftLimitByteCount != 32*1024*1024 {
		t.Fatalf("the iOS device profile: target %d, low memory %t, soft limit %d",
			settings.MemoryTargetByteCount, settings.LowMemoryProfile, settings.RuntimeSoftLimitByteCount)
	}
	if !mobileMemoryPolicyEnabledForPlatform(settings.MemoryTargetByteCount, settings.LowMemoryProfile) {
		t.Fatal("the iOS device does not take the mobile carrier budget")
	}
	memory := newDeviceLocalTransferMemoryForPlatform(settings, settings.LowMemoryProfile)
	budget := connect.NewMobilePlatformTransportBudgetForMemoryTarget(settings.MemoryTargetByteCount)
	carrier := newDeviceLocalPlatformTransportSettingsForProfile(
		settings.MemoryTargetByteCount, budget, nil, "", "", settings.LowMemoryProfile, nil,
	)
	carrier.DialMemoryBudget = memory.dialBudget()

	// the values connect's memoryBoundScratchTransportIosSettings builds and
	// checks
	const kib = 1024
	if total := carrier.DialMemoryBudget.TotalByteCount(); total != 1024*kib {
		t.Errorf("dial ledger %d, the scratch bounds measure 1 MiB", total)
	}
	if stats := carrier.PlatformTransportBudget.Stats(); stats.TotalByteCount != 8*1024*kib {
		t.Errorf("carrier budget %+v, the scratch bounds measure 8 MiB", stats)
	}
	if carrier.H1DialMemoryByteCount != 400*kib || carrier.H1DialRetryMemoryByteCount != 224*kib ||
		carrier.H3DialMemoryByteCount != 448*kib {
		t.Errorf("dial charges h1 %d, h1 retry %d, h3 %d; the scratch bounds measure 400 KiB, 224 KiB and 448 KiB",
			carrier.H1DialMemoryByteCount, carrier.H1DialRetryMemoryByteCount, carrier.H3DialMemoryByteCount)
	}
	if carrier.H1BudgetByteCount != 256*kib || carrier.H3BudgetByteCount != 923532 ||
		carrier.H1MemoryReservationByteCount() != 697592 {
		t.Errorf("claims h1 base %d h1 %d h3 %d, the scratch bounds measure 256 KiB, 697,592 and 923,532",
			carrier.H1BudgetByteCount, carrier.H1MemoryReservationByteCount(), carrier.H3BudgetByteCount)
	}
	if carrier.H1AckPriorityBufferSize != 10 || carrier.TransportBufferSize != 32 {
		t.Errorf("h1 lanes ack %d queue %d, the scratch bounds measure 10 and 32",
			carrier.H1AckPriorityBufferSize, carrier.TransportBufferSize)
	}
	// what the ledgers admit at once: 2 h1 or 2 h3 dials, 12 h1 or 9 h3 claims
	dialLedger := carrier.DialMemoryBudget.TotalByteCount()
	carrierBudget := carrier.PlatformTransportBudget.Stats().TotalByteCount
	if dialLedger/carrier.H1DialMemoryByteCount != 2 || dialLedger/carrier.H3DialMemoryByteCount != 2 ||
		carrierBudget/carrier.H1MemoryReservationByteCount() != 12 || carrierBudget/carrier.H3BudgetByteCount != 9 {
		t.Errorf("the ledgers admit %d h1 dials, %d h3 dials, %d h1 claims, %d h3 claims; the scratch bounds measure 2, 2, 12, 9",
			dialLedger/carrier.H1DialMemoryByteCount, dialLedger/carrier.H3DialMemoryByteCount,
			carrierBudget/carrier.H1MemoryReservationByteCount(), carrierBudget/carrier.H3BudgetByteCount)
	}
}
