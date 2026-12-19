package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// On each platform with a device memory tree, the resend budgets the device
// sizes, its clients' (three sevenths of the client share) and its
// provider's (three sevenths of half the provider share), keep their whole
// size while the transfer root is whole: at the iOS 32/32 profile the
// clients' 2,696,337 bytes main's device gives them. Each follows the root's
// live limit: with the root at its floor, half its total, where the memory
// brake's measured headroom cap may take it, each is half its size, and with
// the cut lifted whole again. The root's own total is unchanged by them.
// Before, both kept a fixed 0.22 of their size whatever the root (connect
// SendBufferSettings.ResendQueueBudgetFraction): 593,194 bytes for the iOS
// clients, which held an h1 upload over a 200-ms, 50-Mbit/s link at 58-63%
// of main's rate (owner 2026-12-19: follow the measured cap).
func TestDeviceLocalResendBudgetsFollowTheRootsLiveLimit(t *testing.T) {
	type platform struct {
		name   string
		goos   string
		target ByteCount
		mobile bool
		// the clients' resend budget main's device gives, or 0 to derive it
		mainResend ByteCount
	}
	for _, p := range []platform{
		{name: "ios 32/32", goos: "ios", target: iosPacketTunnelMemoryTargetByteCount, mobile: true, mainResend: 2696337},
		{name: "android 64", goos: "android", target: 64 * 1024 * 1024, mobile: true},
	} {
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(p.target, p.goos, false)
		settings.MemoryTargetByteCount = p.target
		memory := newDeviceLocalTransferMemoryForPlatform(settings, p.mobile)
		if memory == nil {
			t.Fatalf("%s: no transfer memory", p.name)
		}
		root := memory.root.TotalByteCount()
		configureDeviceLocalClientMemoryForPlatform(settings, memory, p.mobile)
		send := settings.ClientSettings.SendBufferSettings
		_, clientShare, _, providerShare := deviceMemoryShares(settings)

		resend := send.ResendQueueBudget
		if resend == nil || resend.Parent() != memory.client {
			t.Fatalf("%s: the clients' resend budget is not a child of the client node", p.name)
		}
		whole := max(byteCountFraction(clientShare, 3, 7), 1024*1024)
		if p.mainResend != 0 && whole != p.mainResend {
			t.Fatalf("%s: three sevenths of the client share is %d, want main's %d", p.name, whole, p.mainResend)
		}
		providerSettings := connect.DefaultClientSettings()
		providerResend, _ := configureDeviceLocalProviderMemory(providerSettings, providerShare, memory.provider)
		providerWhole := max(byteCountFraction(providerShare/2, 3, 7), 256*1024)

		check := func(state string, limit ByteCount) {
			t.Helper()
			wantClient, wantProvider := whole, providerWhole
			if limit < root {
				wantClient, wantProvider = whole*limit/root, providerWhole*limit/root
			}
			if got := resend.TotalByteCount(); got != wantClient {
				t.Errorf("RESEND_BUDGET_NOT_FOLLOWING_THE_ROOT: %s: with the root at %d of %d the clients' resend budget is %d, want %d", p.name, limit, root, got, wantClient)
			}
			if got := providerResend.TotalByteCount(); got != wantProvider {
				t.Errorf("RESEND_BUDGET_NOT_FOLLOWING_THE_ROOT: %s: with the root at %d of %d the provider's resend budget is %d, want %d", p.name, limit, root, got, wantProvider)
			}
			t.Logf("%s: root %d of %d (%s): clients' resend %d of %d, provider's %d of %d",
				p.name, limit, root, state, resend.TotalByteCount(), whole, providerResend.TotalByteCount(), providerWhole)
		}
		check("whole", root)
		floor := root / 2
		memory.root.SetTotalByteCount(floor)
		check("at the floor", floor)
		memory.root.SetTotalByteCount(root)
		check("cut lifted", root)
		if got := memory.root.TotalByteCount(); got != root {
			t.Errorf("%s: the transfer root went from %d to %d", p.name, root, got)
		}
	}

	// a device without a memory tree, as the desktop's default profile:
	// a plain budget of the whole size
	unparented, _ := deviceLocalTransferBudgets(connect.DefaultSendBufferSettings(), 6*1024*1024)
	if got, want := unparented.TotalByteCount(), byteCountFraction(6*1024*1024, 3, 7); got != want || unparented.Parent() != nil {
		t.Errorf("an unparented resend budget is %d, want the whole %d", got, want)
	}
}
