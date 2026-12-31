package sdk

import (
	"fmt"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Exercise the real constructor defaults: a synthetic all-large settings
// object would miss a default that still throttles the larger mobile target.
func TestMobileProfilesSpendTargetInSharedOwners(t *testing.T) {
	previous := connect.MemoryBudget()
	t.Cleanup(func() { connect.SetMemoryBudget(previous) })
	for _, mib := range []ByteCount{32, 64} {
		t.Run(fmt.Sprint(mib), func(t *testing.T) {
			target := mib << 20
			connect.SetMemoryBudget(target)
			device, _ := transferMemoryTestDevice(t, target)
			dns, client, carrier, provider := deviceMemoryShares(device.settings)
			if dns != target/10 || carrier != target/4 || client != target*9/20 || provider != target/5 {
				t.Fatalf("wrong profile split: dns=%d client=%d carrier=%d provider=%d", dns, client, carrier, provider)
			}
			root := device.transferMemory.root
			// the connect and flows ledgers, out of the root, are spent beside it
			dial := device.transferMemory.dialBudget().TotalByteCount()
			flows := device.transferMemory.flowBudget().TotalByteCount()
			if total := dns + root.TotalByteCount() + dial + flows + carrier; total > target || target-total > 3 {
				t.Fatalf("admission leaves unallocated capacity: total=%d target=%d", total, target)
			}
			if !device.dnsMemoryTarget.TryReserve(dns) || !device.transferMemory.client.TryReserve(root.TotalByteCount()) {
				t.Fatal("full DNS/transfer allocation was refused")
			}
			if device.dnsMemoryTarget.TryReserve(1) || device.transferMemory.client.TryReserve(1) || device.transferMemory.nat.TryReserve(1) {
				t.Fatal("shared admission overran its target")
			}
			usage := device.MemoryUsed()
			if usage.TotalByteCount != dns+root.TotalByteCount()+usage.poolRetainedByteCount()+usage.ExtenderDirectoryByteCount || usage.TransferRootUsedByteCount != root.TotalByteCount() {
				t.Fatalf("overlapping owner telemetry counted bytes twice: %+v", usage)
			}
			device.transferMemory.client.Release(root.TotalByteCount())
			device.dnsMemoryTarget.Release(dns)
			// the process's pools hold free buffers whoever returned them, and
			// the space's directory what it has learned
			usage = device.MemoryUsed()
			if got := usage.TotalByteCount - usage.poolRetainedByteCount() - usage.ExtenderDirectoryByteCount; got != 0 {
				t.Fatalf("ownership survived release: %d", got)
			}
			for _, active := range []bool{false, true} {
				device.applyProvideMemorySharesWithLock(active)
				r := device.settings.ReceiveBufferSettings
				share := client + provider
				if active {
					share = client
				}
				want := max(target/16, share/10) // target-scaled floor or available client share
				physical := (7*want + 1) / 2
				if r.ReceiveQueueBudget.TotalByteCount() != physical || r.PackQueueBudget.TotalByteCount() != want || r.ReceiveHeadRecoveryBudget.TotalByteCount() != want ||
					r.AdvertisedReceiveWindowBudgetScaleNumerator != 2 || r.AdvertisedReceiveWindowBudgetScaleDenominator != 7 {
					t.Fatalf("active=%t target=%d physical RX/Head/Pack did not preserve distinct units: %d/%d/%d, want %d/%d/%d", active, target,
						r.ReceiveQueueBudget.TotalByteCount(), r.ReceiveHeadRecoveryBudget.TotalByteCount(), r.PackQueueBudget.TotalByteCount(), physical, want, want)
				}
				if r.ReceiveQueueMaxByteCount < want {
					t.Fatalf("sequence advertisement undercuts the unchanged logical grant: %d < %d", r.ReceiveQueueMaxByteCount, want)
				}
			}
			// the returned pools are sized from the process budget, a
			// sixteenth of it, never from a device's target
			pools := connect.MessagePoolMemoryBudgetShareByteCount(target)
			if pools != target/16 {
				t.Fatalf("returned pools at a %d budget = %d, want a sixteenth", target, pools)
			}
			t.Logf("target=%d DNS=%d transfer=%d carrier=%d returned_pool=%d", target, dns, root.TotalByteCount(), carrier, pools)
		})
	}
}

func TestMobileProfilesKeepComposedCarrierAccountingAtLargerTargets(t *testing.T) {
	previous := connect.MemoryBudget()
	t.Cleanup(func() { connect.SetMemoryBudget(previous) })
	// R20: the mobile claim is the phone sizes' at every target, 256 KiB of
	// receive window plus what the carrier's configured queues and buffers
	// bound, so a larger budget holds more carriers rather than larger ones,
	// but for a few more messages to send at each.
	// The window sits below the target-scaled one, which it never exceeds.
	for _, c := range []struct{ mib, claim ByteCount }{{32, 903052}, {64, 935916}, {128, 935916}} {
		t.Run(fmt.Sprint(c.mib), func(t *testing.T) {
			target := c.mib << 20
			connect.SetMemoryBudget(target)
			settings := connect.DefaultPlatformTransportSettingsWithMemoryTarget(target)
			window := settings.H3MaxConnectionReceiveWindowByteCount
			applyMobileLowMemoryPlatformTransportSettingsForPlatform(settings, target, true)
			if settings.H3MaxConnectionReceiveWindowByteCount != 256<<10 || settings.H3BudgetByteCount != c.claim {
				t.Fatalf("mobile target %d lost composed H3 accounting: claim=%d window=%d", target,
					settings.H3BudgetByteCount, settings.H3MaxConnectionReceiveWindowByteCount)
			}
			if window < settings.H3MaxConnectionReceiveWindowByteCount {
				t.Fatalf("mobile window %d above the target-scaled %d",
					settings.H3MaxConnectionReceiveWindowByteCount, window)
			}
			if settings.H3SocketReadBufferByteCount != 32<<10 || settings.H3SocketWriteBufferByteCount != 16<<10 ||
				settings.H3InitialStreamReceiveWindowByteCount != 128<<10 || settings.H3InitialConnectionReceiveWindowByteCount != 256<<10 {
				t.Fatal("mobile speculative-dial ownership escaped its accounting")
			}
		})
	}
}
