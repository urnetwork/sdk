package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// On each platform with a device memory tree, the resend budgets the device
// sizes, its clients' (three sevenths of the client share) and its
// provider's (three sevenths of half the provider share), are charged what
// each retained Pack holds, since they have a parent, so each keeps connect's
// ResendQueueBudgetFraction of its size: at the iOS 32/32 profile 0.57 MiB of
// the 2.57 MiB, retaining what the 2.57 MiB did when each Pack was charged its
// admission (connect SendBufferSettings.ResendQueueBudgetFraction). The bytes
// it no longer bounds stay in the transfer root, whose total is unchanged.
func TestDeviceLocalResendBudgetsKeepTheRetainedFractionOfTheirShare(t *testing.T) {
	type platform struct {
		name   string
		goos   string
		target ByteCount
		mobile bool
	}
	for _, p := range []platform{
		{name: "ios 32/32", goos: "ios", target: iosPacketTunnelMemoryTargetByteCount, mobile: true},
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
		fraction := send.ResendQueueBudgetFraction
		if fraction <= 0 || 1 <= fraction {
			t.Fatalf("%s: the resend fraction is %v, want one in (0, 1)", p.name, fraction)
		}
		_, clientShare, _, providerShare := deviceMemoryShares(settings)

		resend := send.ResendQueueBudget
		if resend == nil || resend.Parent() != memory.client {
			t.Fatalf("%s: the clients' resend budget is not a child of the client node", p.name)
		}
		whole := max(byteCountFraction(clientShare, 3, 7), 1024*1024)
		if got, want := resend.TotalByteCount(), ByteCount(float64(whole)*fraction); got != want {
			t.Errorf("%s: the clients' resend budget is %d, want %v of %d, %d", p.name, got, fraction, whole, want)
		}

		providerSettings := connect.DefaultClientSettings()
		providerResend, _ := configureDeviceLocalProviderMemory(providerSettings, providerShare, memory.provider)
		providerWhole := max(byteCountFraction(providerShare/2, 3, 7), 256*1024)
		if got, want := providerResend.TotalByteCount(), ByteCount(float64(providerWhole)*fraction); got != want {
			t.Errorf("%s: the provider's resend budget is %d, want %v of %d, %d", p.name, got, fraction, providerWhole, want)
		}

		if got := memory.root.TotalByteCount(); got != root {
			t.Errorf("%s: the transfer root went from %d to %d", p.name, root, got)
		}
		t.Logf("%s: client share %d, resend %d (of %d), provider resend %d (of %d), root %d",
			p.name, clientShare, resend.TotalByteCount(), whole, providerResend.TotalByteCount(), providerWhole, root)
	}

	// without a parent or retained accounting (a device without a memory
	// tree, as the desktop's default profile) the sequences charge the bytes
	// their queues hold, and the budget keeps its whole size
	unparented, _ := deviceLocalTransferBudgets(connect.DefaultSendBufferSettings(), 6*1024*1024)
	if got, want := unparented.TotalByteCount(), byteCountFraction(6*1024*1024, 3, 7); got != want {
		t.Errorf("an unparented resend budget is %d, want the whole %d", got, want)
	}
}
