package sdk

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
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

// The measured headroom cap as it runs on the iOS 32/32 device whose process
// limit it owns (sdk.SetMemoryLimit), past its startup window: while the Go
// total is well under the soft limit the clients' resend budget has its
// whole size; when the Go total passes the soft limit and the cap takes the
// root to its floor, the budget follows to the same share of its size; when
// the memory frees and the root grows back whole, so does the budget.
func TestDeviceLocalResendBudgetFollowsTheHeadroomCapAfterTheStartupWindow(t *testing.T) {
	const mib = memoryBrakeTestMib
	previousAppMemoryLimit := appMemoryLimitByteCount.Swap(32 * mib)
	t.Cleanup(func() { appMemoryLimitByteCount.Store(previousAppMemoryLimit) })
	process := &memoryBrakeTestProcess{}
	process.softLimitByteCount.Store(32 * mib)
	process.goTotalByteCount.Store(16 * mib)
	var rootTotal, sampleCount atomic.Int64
	sampled := make(chan struct{}, 1)
	fixture := testingAuthClientShapeSpace(t)
	settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatform(32*mib, "ios")
	settings.HostedIncompatible = true
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.memoryBrake.StartupDuration = 200 * time.Millisecond
	settings.testingProcessMemory = process.read
	settings.testingMemoryBrakeSampled = func(sample memoryBrakeSample, rootTotalByteCount ByteCount) {
		rootTotal.Store(rootTotalByteCount)
		sampleCount.Add(1)
		select {
		case sampled <- struct{}{}:
		default:
		}
	}
	constructed := time.Now()
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	if device.memoryBrake == nil || device.transferMemory == nil {
		t.Fatal("the device built no memory brake over its transfer root")
	}
	brake := device.memoryBrake
	nominal := brake.rootByteCount
	floor := memoryBrakeShareByteCount(nominal, device.settings.memoryBrake.HeadroomRootFloorFraction)
	resend := device.settings.ClientSettings.SendBufferSettings.ResendQueueBudget
	if resend == nil || resend.Parent() == nil {
		t.Fatal("the device's clients have no resend budget in its tree")
	}
	waitFor := func(what string, done func() bool) {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for !done() {
			select {
			case <-sampled:
			case <-deadline:
				t.Fatalf("%s: the root's total is %d (whole %d, floor %d), the resend budget %d",
					what, rootTotal.Load(), nominal, floor, resend.TotalByteCount())
			}
		}
	}

	windowEnd := constructed.Add(device.settings.memoryBrake.StartupDuration)
	waitFor("the window ends", func() bool { return time.Now().After(windowEnd) })
	afterWindow := sampleCount.Load() + 1
	waitFor("well under the soft limit past the window", func() bool {
		return afterWindow < sampleCount.Load() && !brake.report().Startup && rootTotal.Load() == nominal
	})
	whole := resend.TotalByteCount()
	if whole <= 0 {
		t.Fatalf("with the root whole the resend budget is %d", whole)
	}
	process.goTotalByteCount.Store(33 * mib)
	waitFor("past the soft limit past the window", func() bool { return rootTotal.Load() == floor })
	if got, want := resend.TotalByteCount(), whole*floor/nominal; got != want {
		t.Fatalf("with the cap at the root's floor %d of %d the resend budget is %d of %d, want %d", floor, nominal, got, whole, want)
	}
	process.goTotalByteCount.Store(16 * mib)
	waitFor("well under the soft limit again", func() bool { return rootTotal.Load() == nominal })
	if got := resend.TotalByteCount(); got != whole {
		t.Fatalf("with the cap lifted the resend budget is %d, want its whole %d", got, whole)
	}
	t.Logf("resend budget %d whole, %d with the root at its floor %d of %d", whole, whole*floor/nominal, floor, nominal)
}
