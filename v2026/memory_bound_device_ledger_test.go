package sdk

// The device's admission ledgers as a whole, filled: the dns share, the
// transfer root (through every child that charges it), the dial ledger beside
// the root and the carrier budget, beside the runtime reserve of the iOS
// policy. Each ledger is driven with once and four times its own capacity in
// requests, and the bound is what the settings derive: each ledger's own total, and
// their sum inside the policy's admission target (the soft limit less the
// runtime reserve on the iOS policy, the device target otherwise).
//
// The iOS policy is built the way SetIosMemoryPolicyForTesting gives it to an
// Android device (defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy
// with goos android and the switch on): on this host the public switch is
// ignored, as TestIosMemoryPolicyForTestingIsOffByDefaultAndOnlyForAndroid
// pins, so the test selects the Android platform seam explicitly.
//
// The capacities and splits alone are pinned by
// TestIosLedgerAndRuntimeReserveFitTheSoftLimitAt28And32,
// TestIosLedgerLeavesTheRuntimeReserveInsideTheSoftLimit,
// TestIosMemoryPolicyForTestingGivesAnAndroidDeviceTheLedgerReserveAndBrake
// and TestMobileProfilesSpendTargetInSharedOwners (the low profile at 32 and
// 64 MiB, dns and client filled once). These tests add every ledger filled at
// once, through every leaf, with a growing number of requests.
//
// The carrier budget is admitted inside connect by the carriers themselves
// (PlatformTransportBudget has no exported claim), so its total stands in for
// its use: connect's own platform transport budget tests hold its claims to
// that total.

import (
	"fmt"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

const memoryBoundLedgerMib = 1024 * 1024

// The size of one request into a ledger: 8 KiB, so many requests fill a
// ledger and the last one refused is small.
const memoryBoundLedgerChunkByteCount = ByteCount(8 * 1024)

// A transfer budget the test fills, with what it reserved there so it can
// give it back before the device closes.
type memoryBoundLedgerLeaf struct {
	name   string
	budget *connect.TransferMemoryBudget
	held   ByteCount
}

// What a filled device's ledgers hold and allow.
type memoryBoundLedgerFill struct {
	dnsUsed     ByteCount
	dnsCapacity ByteCount
	rootUsed    ByteCount
	rootTotal   ByteCount
	dialUsed    ByteCount
	dialTotal   ByteCount
	flowsUsed   ByteCount
	flowsTotal  ByteCount
	carrier     ByteCount
}

func (self memoryBoundLedgerFill) usedSum() ByteCount {
	return self.dnsUsed + self.rootUsed + self.dialUsed + self.flowsUsed + self.carrier
}

func (self memoryBoundLedgerFill) limitSum() ByteCount {
	return self.dnsCapacity + self.rootTotal + self.dialTotal + self.flowsTotal + self.carrier
}

// Fills every ledger of device with requestFactor times its capacity in
// chunk-sized requests, round robin over the root's leaves, checks each
// ledger against its own total, and gives everything back. Returns what the
// ledgers held at their fullest.
func memoryBoundFillDeviceLedgers(t *testing.T, device *DeviceLocal, requestFactor int) memoryBoundLedgerFill {
	t.Helper()
	fill := memoryBoundLedgerFill{
		dnsCapacity: device.dnsMemoryTarget.Capacity(),
		rootTotal:   device.transferMemory.root.TotalByteCount(),
		carrier:     device.platformTransportBudget.Stats().TotalByteCount,
	}

	// dns
	dnsHeld := ByteCount(0)
	for range int(fill.dnsCapacity/memoryBoundLedgerChunkByteCount) * requestFactor {
		if device.dnsMemoryTarget.TryReserve(memoryBoundLedgerChunkByteCount) {
			dnsHeld += memoryBoundLedgerChunkByteCount
		}
	}
	fill.dnsUsed = device.dnsMemoryTarget.Used()
	if fill.dnsCapacity < fill.dnsUsed || fill.dnsUsed+memoryBoundLedgerChunkByteCount <= fill.dnsCapacity {
		t.Errorf("the dns share holds %d of its capacity %d, want it filled to within a request", fill.dnsUsed, fill.dnsCapacity)
	}

	// the transfer root, through every budget that charges it: the root's
	// children and the client settings' budgets under them
	memory := device.transferMemory
	leaves := []*memoryBoundLedgerLeaf{
		{name: "client", budget: memory.client},
		{name: "provider", budget: memory.provider},
		{name: "nat", budget: memory.nat},
		{name: "peer key pins", budget: memory.peerKeyPins},
		{name: "head recovery", budget: memory.headRecovery},
		{name: "provider head recovery", budget: memory.providerHeadRecovery},
	}
	clientSettings := device.settings.ClientSettings
	for _, leaf := range []*memoryBoundLedgerLeaf{
		{name: "resend queue", budget: clientSettings.SendBufferSettings.ResendQueueBudget},
		{name: "receive queue", budget: clientSettings.ReceiveBufferSettings.ReceiveQueueBudget},
		{name: "pack queue", budget: clientSettings.ReceiveBufferSettings.PackQueueBudget},
		{name: "webrtc", budget: clientSettings.WebRtcSettings.MemoryBudget},
		{name: "network peer webrtc", budget: clientSettings.WebRtcSettings.NetworkPeerMemoryBudget},
	} {
		if leaf.budget != nil {
			leaves = append(leaves, leaf)
		}
	}
	// each charges the root: none is a budget of its own beside the ledgers
	for _, leaf := range leaves {
		ancestor := leaf.budget
		for ancestor.Parent() != nil {
			ancestor = ancestor.Parent()
		}
		if ancestor != memory.root {
			t.Errorf("the %s budget (%d) is outside the transfer root", leaf.name, leaf.budget.TotalByteCount())
		}
	}
	rounds := int(fill.rootTotal/memoryBoundLedgerChunkByteCount) * requestFactor
	for range rounds {
		for _, leaf := range leaves {
			if leaf.budget.TryReserve(memoryBoundLedgerChunkByteCount) {
				leaf.held += memoryBoundLedgerChunkByteCount
			}
		}
	}
	fill.rootUsed = device.transferMemory.root.UsedByteCount()
	if fill.rootTotal < fill.rootUsed || fill.rootUsed+memoryBoundLedgerChunkByteCount <= fill.rootTotal {
		t.Errorf("the transfer root holds %d of its total %d, want it filled to within a request", fill.rootUsed, fill.rootTotal)
	}
	for _, leaf := range leaves {
		if total := leaf.budget.TotalByteCount(); total < leaf.budget.UsedByteCount() {
			t.Errorf("the %s budget holds %d past its total %d", leaf.name, leaf.budget.UsedByteCount(), total)
		}
	}

	// the dial ledger beside the root
	dialHeld := ByteCount(0)
	if dial := device.transferMemory.dialBudget(); dial != nil {
		fill.dialTotal = dial.TotalByteCount()
		for range int(fill.dialTotal/memoryBoundLedgerChunkByteCount) * requestFactor {
			if dial.TryReserve(memoryBoundLedgerChunkByteCount) {
				dialHeld += memoryBoundLedgerChunkByteCount
			}
		}
		fill.dialUsed = dial.UsedByteCount()
		if fill.dialTotal < fill.dialUsed || fill.dialUsed+memoryBoundLedgerChunkByteCount <= fill.dialTotal {
			t.Errorf("the dial ledger holds %d of its total %d, want it filled to within a request", fill.dialUsed, fill.dialTotal)
		}
	}

	// the flows' ledger beside the root
	flowsHeld := ByteCount(0)
	if flows := device.transferMemory.flowBudget(); flows != nil {
		fill.flowsTotal = flows.TotalByteCount()
		for range int(fill.flowsTotal/memoryBoundLedgerChunkByteCount) * requestFactor {
			if flows.TryReserve(memoryBoundLedgerChunkByteCount) {
				flowsHeld += memoryBoundLedgerChunkByteCount
			}
		}
		fill.flowsUsed = flows.UsedByteCount()
		if fill.flowsTotal < fill.flowsUsed || fill.flowsUsed+memoryBoundLedgerChunkByteCount <= fill.flowsTotal {
			t.Errorf("the flows' ledger holds %d of its total %d, want it filled to within a request", fill.flowsUsed, fill.flowsTotal)
		}
	}

	device.dnsMemoryTarget.Release(dnsHeld)
	for _, leaf := range leaves {
		leaf.budget.Release(leaf.held)
	}
	if dial := device.transferMemory.dialBudget(); dial != nil {
		dial.Release(dialHeld)
	}
	if flows := device.transferMemory.flowBudget(); flows != nil {
		flows.Release(flowsHeld)
	}
	return fill
}

// The iOS policy at the packet tunnel's 32-MiB target and at 28 MiB, the floor
// of the receive-backed tier (deviceLocalReceiveBackingEnabled) and a target
// below the 32-MiB soft limit, as the Android surrogate takes it: with every
// ledger filled by four times its capacity in requests, the ledgers hold at
// most the soft limit less the 14-MiB runtime reserve (18 MiB), whatever the
// number of requests, and the documented split holds: carriers a quarter of
// the target, the dial ledger a thirty-second of it (1 MiB at 32) out of the
// root.
func TestMemoryBoundDeviceLedgerIosPolicyFilledLedgersFitTheAdmissionTarget(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	for _, target := range []ByteCount{28 * memoryBoundLedgerMib, iosPacketTunnelMemoryTargetByteCount} {
		targetMib := target / memoryBoundLedgerMib
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(target, "android", true)
		settings.DisableLogging = true
		device := newSettingsOwnershipDevice(t, fixture, settings, true)
		if device.transferMemory == nil || device.transferMemory.dialBudget() == nil {
			t.Fatalf("at %d MiB the iOS policy built no transfer root or dial ledger", targetMib)
		}

		softLimit := ByteCount(device.settings.RuntimeSoftLimitByteCount)
		runtimeReserve := ByteCount(device.settings.RuntimeReserveByteCount)
		admissionTarget := softLimit - runtimeReserve
		if softLimit <= 0 || runtimeReserve <= 0 {
			t.Fatalf("at %d MiB the iOS policy has soft limit %d and runtime reserve %d", targetMib, softLimit, runtimeReserve)
		}

		var fill memoryBoundLedgerFill
		for _, requestFactor := range []int{1, 4} {
			fill = memoryBoundFillDeviceLedgers(t, device, requestFactor)
			if admissionTarget < fill.limitSum() {
				t.Errorf("at %d MiB the ledgers allow %d, past the admission target %d (soft limit %d less reserve %d)",
					targetMib, fill.limitSum(), admissionTarget, softLimit, runtimeReserve)
			}
			if admissionTarget < fill.usedSum() || softLimit < fill.usedSum()+runtimeReserve {
				t.Errorf("at %d MiB with %dx requests the filled ledgers hold %d beside the %d reserve, past the %d soft limit",
					targetMib, requestFactor, fill.usedSum(), runtimeReserve, softLimit)
			}
		}
		// the connect ledger is every platform's, a thirty-second of the target
		if fill.carrier != target/4 || fill.dialTotal != target/32 {
			t.Errorf("at %d MiB the split is carriers %d (want %d) and dial %d (want %d)",
				targetMib, fill.carrier, target/4, fill.dialTotal, target/32)
		}
		t.Logf("%d/32 iOS policy filled: dns %d/%d, root %d/%d, dial %d/%d, carriers %d; sum %.2f MiB of the %.2f-MiB admission target",
			targetMib, fill.dnsUsed, fill.dnsCapacity, fill.rootUsed, fill.rootTotal, fill.dialUsed, fill.dialTotal, fill.carrier,
			float64(fill.usedSum())/memoryBoundLedgerMib, float64(admissionTarget)/memoryBoundLedgerMib)
	}
}

// The default policies, without the switch: Android's own default target, the
// Android app's explicit 64 MiB, and the hosted proxies' low profile. No
// reserve, and every platform's connect ledger; with every ledger filled by
// four times its capacity in requests, the ledgers hold at most the device
// target, in the documented split: dns 2, transfer root 13 (client 9 and
// provider 4) less the connect ledger's thirty-second of the target beside
// it, carriers 5, of 20 parts.
func TestMemoryBoundDeviceLedgerDefaultPoliciesFilledLedgersFitTheTarget(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	for _, c := range []struct {
		name     string
		settings *DeviceLocalSettings
	}{
		{name: "android default", settings: defaultDeviceLocalSettingsForPlatformPolicy("android", false)},
		{name: "android 64 MiB", settings: defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(64*memoryBoundLedgerMib, "android", false)},
		{name: "low profile", settings: DefaultLowMemoryDeviceLocalSettings()},
	} {
		c.settings.DisableLogging = true
		device := newSettingsOwnershipDevice(t, fixture, c.settings, true)
		target := device.settings.MemoryTargetByteCount
		if device.transferMemory == nil {
			t.Fatalf("%s: no transfer root", c.name)
		}
		if dial := device.transferMemory.dialBudget(); dial == nil || dial.TotalByteCount() != target/32 || deviceRuntimeReserveByteCount(device.settings) != 0 {
			t.Fatalf("%s: a default policy built a runtime reserve, or not the connect ledger of a thirty-second of its target", c.name)
		}

		var fill memoryBoundLedgerFill
		for _, requestFactor := range []int{1, 4} {
			fill = memoryBoundFillDeviceLedgers(t, device, requestFactor)
			if target < fill.limitSum() || target < fill.usedSum() {
				t.Errorf("%s with %dx requests: the ledgers allow %d and hold %d, past the %d target",
					c.name, requestFactor, fill.limitSum(), fill.usedSum(), target)
			}
		}
		parts := func(numerator ByteCount) ByteCount {
			return byteCountFraction(target, numerator, deviceMemoryRatioParts)
		}
		// a byte or two of rounding in each share
		near := func(got ByteCount, want ByteCount) bool {
			return want-4 <= got && got <= want+4
		}
		if !near(fill.dnsCapacity, parts(deviceMemoryRatioDns)) ||
			!near(fill.rootTotal+fill.dialTotal+fill.flowsTotal, parts(deviceMemoryRatioClient)+parts(deviceMemoryRatioProvider)) ||
			!near(fill.carrier, parts(deviceMemoryRatioPlatformTransport)) {
			t.Errorf("%s at %d: the split is dns %d, root %d, carriers %d; want 2, 13 and 5 of 20 parts",
				c.name, target, fill.dnsCapacity, fill.rootTotal, fill.carrier)
		}
		t.Logf("%s (%s) filled: dns %d/%d, root %d/%d, carriers %d; sum %d of the %d target",
			c.name, fmt.Sprintf("%.0f MiB", float64(target)/memoryBoundLedgerMib),
			fill.dnsUsed, fill.dnsCapacity, fill.rootUsed, fill.rootTotal, fill.carrier, fill.usedSum(), target)
	}
}
