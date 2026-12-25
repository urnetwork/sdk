//go:build !ios_extension

// The tests of dns_resolver_status_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of dns_resolver_status_test.go
// builds there.
package sdk

import (
	"context"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect"
)

// The device publishes its status on a selection change, a health change and
// a verification, and the probe runs once the resolver has answered (C5, C6).
func TestDeviceLocalDnsResolverStatusFollowsHealthAndVerification(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	device := testingDnsPresetDevice(t, nil)
	probes := make(chan string, 8)
	device.testingDnsResolverProbe = func(ctx context.Context, upgradeMux *connect.UpgradeMux, name string) []connect.DnsResolverProbeResult {
		probes <- name
		return []connect.DnsResolverProbeResult{testingProbeResult(dnsmessage.RCodeRefused, nil)}
	}
	listener := newTestingDnsResolverStatusListener()
	sub := device.AddDnsResolverStatusChangeListener(listener)
	defer sub.Close()
	upgradeMux, _ := testingDnsResolverFakeMux(device)

	connect.AssertEqual(t, device.GetDnsResolverStatus(), &DnsResolverStatus{
		State: DnsResolverStateUnknown, Verification: DnsResolverVerificationNone, PresetId: DnsPresetIdDefault,
	})
	device.SetDnsResolverSettings(testingPresetSettings(t, "gamma-personal", "abc123"))
	connect.AssertEqual(t, device.GetDnsResolverSettings().PresetId, "gamma-personal")
	listener.next(t, "for the new selection", func(status *DnsResolverStatus) bool {
		return status.PresetId == "gamma-personal" && status.State == DnsResolverStateUnknown
	})
	device.dnsResolverHealthChanged(upgradeMux, connect.DnsResolverHealth{State: connect.DnsResolverHealthFailing})
	listener.next(t, "failing", func(status *DnsResolverStatus) bool { return status.State == DnsResolverStateFailing })
	select {
	case name := <-probes:
		connect.AssertEqual(t, name, "example.com")
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("no verification probe")
	}
	rejected := listener.next(t, "rejected", func(status *DnsResolverStatus) bool {
		return status.Verification == DnsResolverVerificationRejected
	})
	connect.AssertEqual(t, rejected.PresetId, "gamma-personal")
	connect.AssertEqual(t, device.GetDnsResolverStatus().Verification, DnsResolverVerificationRejected)
	connect.AssertEqual(t, DescribeDnsResolverStatus(device.GetDnsResolverSettings(), device.GetDnsResolverStatus()).VerificationKey, "dns_verify_rejected_controld")

	// "Use URnetwork DNS": the selection is default and the status follows
	device.SetDnsResolverSettings(DnsResolverSettingsWithPreset(device.GetDnsResolverSettings(), DnsPresetIdDefault, ""))
	listener.next(t, "for default", func(status *DnsResolverStatus) bool {
		return status.PresetId == DnsPresetIdDefault && status.Verification == DnsResolverVerificationNone
	})
}

// The blocked count is the live mux's, read by the device; a change of
// preset zeroes it so it names the selected provider, and a Fast DNS toggle
// keeps it (I3). It rides the status when read, and nothing logs it.
func TestDeviceLocalDnsBlockedCount(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	device := testingDnsPresetDevice(t, nil)
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(0))
	_, counter := testingDnsResolverFakeMux(device)
	device.SetDnsResolverSettings(testingPresetSettings(t, "alpha-ads", ""))
	resets := counter.resets()
	counter.set(42)
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(42))
	connect.AssertEqual(t, device.GetDnsResolverStatus().BlockedCount, int64(42))

	device.SetDnsResolverSettings(DnsResolverSettingsWithFallback(device.GetDnsResolverSettings(), true))
	connect.AssertEqual(t, device.GetDnsResolverSettings().EnableFallback, true)
	connect.AssertEqual(t, counter.resets(), resets)
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(42))

	device.SetDnsResolverSettings(DnsResolverSettingsWithPreset(device.GetDnsResolverSettings(), "beta-security", ""))
	connect.AssertEqual(t, counter.resets(), resets+1)
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(0))

	counter.set(1 << 63)
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(1<<63-1))
}

// The status follows the actual mux the device builds: a connect subscribes
// to its health, a reconnect moves to the replacement, and a disconnect reads
// unknown with no count.
func TestDeviceLocalDnsResolverStatusFollowsTheLiveMux(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	device := testingDnsPresetDevice(t, nil)
	device.SetDnsResolverSettings(testingPresetSettings(t, "alpha-ads", ""))
	device.SetConnectLocation(testingStoredLocation("live-destination"))
	device.stateLock.Lock()
	first := device.upgradeMux
	followed := device.dnsResolver.upgradeMux
	subscribed := device.dnsResolver.healthSub != nil
	failover := device.upgradeMuxSettings.Dns.Failover
	device.stateLock.Unlock()
	if first == nil || followed != first || !subscribed {
		t.Fatalf("the status does not follow the live mux: live %p followed %p subscribed %t", first, followed, subscribed)
	}
	connect.AssertEqual(t, failover, defaultDnsResolver())
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(0))
	connect.AssertEqual(t, device.GetDnsResolverStatus().State, DnsResolverStateUnknown)

	device.Reconnect(testingStoredLocation("live-destination"))
	device.stateLock.Lock()
	replacement := device.upgradeMux
	followed = device.dnsResolver.upgradeMux
	device.stateLock.Unlock()
	if replacement == nil || replacement == first || followed != replacement {
		t.Fatal("the status did not move to the replacement mux")
	}
	// a late report of the retired mux changes nothing
	device.dnsResolverHealthChanged(first, connect.DnsResolverHealth{State: connect.DnsResolverHealthFailing})
	connect.AssertEqual(t, device.GetDnsResolverStatus().State, DnsResolverStateUnknown)

	device.RemoveDestination()
	device.stateLock.Lock()
	followed = device.dnsResolver.upgradeMux
	device.stateLock.Unlock()
	if followed != nil {
		t.Fatal("the status follows a closed mux")
	}
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(0))
	connect.AssertEqual(t, device.GetDnsResolverStatus().State, DnsResolverStateUnknown)
}

// Applying a personal preset, a refused id, every status and verification
// change and a connect write no personal id, no url path and no blocked count
// to the device log, at any level; the [dns] line names the preset only
// (D5, I2, I3).
func TestDeviceLocalDnsLogsNoPersonalIdOrCount(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	logger := &testingDnsLogLogger{}
	device := testingDnsPresetDevice(t, func(settings *DeviceLocalSettings) {
		settings.DisableLogging = false
		settings.ClientSettings.Log = logger
	})
	personalId := "c0ffee"
	device.testingDnsResolverProbe = func(ctx context.Context, upgradeMux *connect.UpgradeMux, name string) []connect.DnsResolverProbeResult {
		result := testingProbeResult(dnsmessage.RCodeSuccess, []string{"192.0.2.99"})
		result.Url = "https://id.gamma.example/" + personalId
		return []connect.DnsResolverProbeResult{result}
	}
	listener := newTestingDnsResolverStatusListener()
	sub := device.AddDnsResolverStatusChangeListener(listener)
	defer sub.Close()

	device.SetDnsResolverSettings(testingPresetSettings(t, "gamma-personal", personalId))
	// a refused id is refused without naming it
	device.SetDnsResolverSettings(&DnsResolverSettings{PresetId: "gamma-personal", PresetPersonalId: "c0ffee/../x"})
	connect.AssertEqual(t, device.GetDnsResolverSettings().PresetPersonalId, personalId)
	device.SetConnectLocation(testingStoredLocation("live-destination"))
	upgradeMux, counter := testingDnsResolverFakeMux(device)
	counter.set(424242)
	device.dnsResolverHealthChanged(upgradeMux, connect.DnsResolverHealth{State: connect.DnsResolverHealthOk, BlockedAnswerCount: 424242})
	listener.next(t, "unconfirmed", func(status *DnsResolverStatus) bool {
		return status.Verification == DnsResolverVerificationUnconfirmed
	})
	device.dnsResolverHealthChanged(upgradeMux, connect.DnsResolverHealth{State: connect.DnsResolverHealthFailing})
	listener.next(t, "failing", func(status *DnsResolverStatus) bool { return status.State == DnsResolverStateFailing })
	connect.AssertEqual(t, device.GetDnsBlockedCount(), int64(424242))

	dnsLines := 0
	for _, line := range logger.all() {
		for _, secret := range []string{personalId, "424242", "id.gamma.example/"} {
			if strings.Contains(strings.ToLower(line), secret) {
				t.Errorf("the log carries %q: %s", secret, line)
			}
		}
		if strings.HasPrefix(line, "[dns]") {
			dnsLines += 1
			if !strings.HasPrefix(line, "[dns]preset=gamma-personal personal=yes state=") &&
				!strings.HasPrefix(line, "[dns]preset=default personal=no state=") {
				t.Errorf("unexpected dns line: %s", line)
			}
		}
	}
	if dnsLines == 0 {
		t.Fatal("the device logged no [dns] line for support")
	}
}
