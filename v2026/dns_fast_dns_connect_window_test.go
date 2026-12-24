//go:build !ios_extension

package sdk

// Fast DNS on connect answers DNS over the local network only while the
// tunnel's DNS starts, which is what its setting says on every app ("Answers
// DNS over the local network while the tunnel's DNS starts ... When off, DNS
// only resolves through the tunnel"). The root cause of a DNS leak while
// connected (support inbox 10136, monitor alert 223): with URnetwork's
// default resolver, a regional pick or custom lists selected, the device left
// the mux racing the host fallback for every query of the session
// (FallbackUntilTunnelReady false), so a connected lookup the tunnel answered
// in more than a second (250 ms while cold) also went to the local network
// from the user's own address. Only a catalog preset had the connect window
// limit. Every selection has it now: once the window has an exit, only the
// tunnel answers (connect UpgradeMux, DnsUpgradeSettings.FallbackUntilTunnelReady).

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// Through the device, as the apps apply it: Fast DNS on and each selection a
// user can make, and the mux settings the device's next connect builds its
// mux with. No connect is made, so no fallback warms the host network here.
func TestFastDnsOnConnectRacesOnlyDuringTheConnectWindow(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	selections := map[string]*DnsResolverSettings{
		"default":     GetDefaultDnsResolverSettings(),
		"regional-cn": GetRecommendedDnsResolverSettings("cn"),
		"custom":      DnsResolverSettingsAsCustom(GetDefaultDnsResolverSettings()),
		"preset":      testingPresetSettings(t, "alpha-family", ""),
	}
	for name, selection := range selections {
		device := testingDnsPresetDevice(t, nil)
		device.SetDnsResolverSettings(DnsResolverSettingsWithFallback(selection, true))
		device.stateLock.Lock()
		dns := device.upgradeMuxSettings.Dns
		device.stateLock.Unlock()
		if dns.Fallback == nil {
			t.Errorf("%s: Fast DNS on installed no fallback", name)
		}
		if !dns.FallbackUntilTunnelReady {
			t.Errorf("%s: Fast DNS on connect races the local network for every query of the session, not only while the tunnel's DNS starts", name)
		}
	}
}

// Fast DNS off installs no fallback for any selection, so nothing ever races
// the local network.
func TestFastDnsOffNeverRacesTheLocalNetwork(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	for name, selection := range map[string]*DnsResolverSettings{
		"default":     GetDefaultDnsResolverSettings(),
		"regional-cn": GetRecommendedDnsResolverSettings("cn"),
		"custom":      DnsResolverSettingsAsCustom(GetDefaultDnsResolverSettings()),
	} {
		dns := upgradeMuxSettingsWithDnsResolverSettings(
			connect.DefaultUpgradeMuxSettings(),
			DnsResolverSettingsWithFallback(selection, false),
		).Dns
		if dns.Fallback != nil {
			t.Errorf("%s: Fast DNS off installed a fallback", name)
		}
	}
}
