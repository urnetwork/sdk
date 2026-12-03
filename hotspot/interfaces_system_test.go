package hotspot

import (
	"net"
	"net/netip"
	"slices"
	"testing"
)

func testDarwinSystemInterfaces() []systemInterface {
	return []systemInterface{
		{name: "en0", addresses: []string{"10.20.30.40/24", "fe80::1/64"}},
		{name: "utun4", addresses: []string{"10.120.0.2/32"}},
		{name: "bridge0", addresses: []string{"192.168.7.1/24"}},
		{name: "bridge100", addresses: []string{"192.168.2.1/24", "fe80::2/64"}},
		{name: "bridge101", addresses: []string{"192.168.64.1/24"}},
		{name: "bridge1000x", addresses: []string{"192.168.9.1/24"}},
		{name: "pdp_ip0", addresses: []string{"10.50.60.70/32"}},
	}
}

func hotspotInterfaceNames(interfaces []hotspotProxyInterface) []string {
	names := []string{}
	for _, hotspotInterface := range interfaces {
		names = append(names, hotspotInterface.name)
	}
	return names
}

// Apple: only the sharing bridges, bridge100 and up, are downstreams, and the
// device's own networks and a bridge the owner made are never bound.
func TestDarwinHotspotInterfacesAreTheSharingBridges(t *testing.T) {
	interfaces := darwinHotspotInterfaces(testDarwinSystemInterfaces())
	if names := hotspotInterfaceNames(interfaces); !slices.Equal(names, []string{"bridge100", "bridge101"}) {
		t.Fatalf("darwin downstreams = %v", names)
	}
	for _, hotspotInterface := range interfaces {
		if !hotspotInterface.tethered || hotspotInterface.upstream {
			t.Fatalf("darwin downstream %+v", hotspotInterface)
		}
	}
	bindAddresses := bindAddressStrings(hotspotProxyBindAddresses(interfaces))
	if !slices.Equal(bindAddresses, []string{"bridge100 192.168.2.1/24", "bridge101 192.168.64.1/24"}) {
		t.Fatalf("darwin bind addresses = %v", bindAddresses)
	}
}

// An ios Personal Hotspot is bridge100 on its own small subnet.
func TestDarwinHotspotInterfacesPersonalHotspot(t *testing.T) {
	interfaces := darwinHotspotInterfaces([]systemInterface{
		{name: "pdp_ip0", addresses: []string{"10.50.60.70/32"}},
		{name: "bridge100", addresses: []string{"172.20.10.1/28"}},
	})
	bindAddresses := bindAddressStrings(hotspotProxyBindAddresses(interfaces))
	if !slices.Equal(bindAddresses, []string{"bridge100 172.20.10.1/28"}) {
		t.Fatalf("personal hotspot bind addresses = %v", bindAddresses)
	}
}

// Linux: an interface NetworkManager shares is a downstream, unless it holds
// a default route; nothing else is.
func TestLinuxHotspotInterfacesAreNetworkManagerShared(t *testing.T) {
	systemInterfaces := []systemInterface{
		{name: "wlp2s0", addresses: []string{"10.42.0.1/24"}},
		{name: "enp3s0", addresses: []string{"10.20.30.40/24"}},
		{name: "enx001122", addresses: []string{"10.43.0.1/24"}},
		{name: "wg0", addresses: []string{"10.120.0.2/32"}},
	}
	sharedNames := networkManagerSharedNames([]string{
		"/run/nm-dnsmasq-wlp2s0.pid",
		"/run/nm-dnsmasq-enx001122.pid",
		"/run/nm-dnsmasq-.pid",
		"/run/nm-dispatcher.pid",
		"/run/NetworkManager/NetworkManager.pid",
	})
	if !sharedNames["wlp2s0"] || !sharedNames["enx001122"] || len(sharedNames) != 2 {
		t.Fatalf("shared names = %v", sharedNames)
	}
	defaultRouteNames := map[string]bool{"enp3s0": true, "enx001122": true}
	interfaces := linuxHotspotInterfaces(systemInterfaces, sharedNames, defaultRouteNames)
	bindAddresses := bindAddressStrings(hotspotProxyBindAddresses(interfaces))
	// the shared interface that holds a default route carries the device's
	// own network, so it is refused
	if !slices.Equal(bindAddresses, []string{"wlp2s0 10.42.0.1/24"}) {
		t.Fatalf("linux bind addresses = %v", bindAddresses)
	}
}

func TestProcNetRouteDefaultNames(t *testing.T) {
	routes := "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n" +
		"enp3s0\t00000000\t0102A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n" +
		"enp3s0\t0002A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n" +
		"wlp2s0\t00002A0A\t00000000\t0001\t0\t0\t600\t00FFFFFF\t0\t0\t0\n" +
		"wg0\t00000000\t00000000\t0001\t0\t0\t0\t00000080\t0\t0\t0\n"
	names := procNetRouteDefaultNames(routes)
	if !names["enp3s0"] || names["wlp2s0"] || names["wg0"] || len(names) != 1 {
		t.Fatalf("ipv4 default route names = %v", names)
	}
	// the header alone, and a damaged table, name nothing
	if names := procNetRouteDefaultNames("Iface\tDestination\tGateway\n"); len(names) != 0 {
		t.Fatalf("header only = %v", names)
	}
}

func TestProcNetIpv6RouteDefaultNames(t *testing.T) {
	routes := "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000400 00000001 00000000 00450003 enp3s0\n" +
		"20010db8000000000000000000000000 40 00000000000000000000000000000000 00 00000000000000000000000000000000 00000100 00000001 00000000 00000001 wlp2s0\n" +
		"00000000000000000000000000000000 00 00000000000000000000000000000000 00 00000000000000000000000000000000 ffffffff 00000001 00000000 00200200 lo\n"
	names := procNetIpv6RouteDefaultNames(routes)
	if !names["enp3s0"] || names["wlp2s0"] || names["lo"] || len(names) != 1 {
		t.Fatalf("ipv6 default route names = %v", names)
	}
}

// Windows: the adapter holding the connection sharing address is the
// downstream, and only that address is reported; an adapter with a gateway
// is never bound.
func TestWindowsHotspotInterfacesAreTheSharingAdapter(t *testing.T) {
	systemInterfaces := []systemInterface{
		{name: "Wi-Fi", addresses: []string{"10.20.30.40/24", "fe80::1/64"}},
		{name: "Local Area Connection* 10", addresses: []string{"192.168.137.1/24", "169.254.10.20/16", "fe80::2/64"}},
		{name: "URnetwork", addresses: []string{"10.120.0.2/32"}},
	}
	interfaces := windowsHotspotInterfaces(systemInterfaces, windowsSharingAddress(""), map[string]bool{"Wi-Fi": true})
	if len(interfaces) != 1 || interfaces[0].name != "Local Area Connection* 10" ||
		!slices.Equal(interfaces[0].addresses, []string{"192.168.137.1/24"}) ||
		!interfaces[0].tethered || interfaces[0].upstream {
		t.Fatalf("windows downstreams = %+v", interfaces)
	}
	bindAddresses := bindAddressStrings(hotspotProxyBindAddresses(interfaces))
	if !slices.Equal(bindAddresses, []string{"Local Area Connection* 10 192.168.137.1/24"}) {
		t.Fatalf("windows bind addresses = %v", bindAddresses)
	}

	// a sharing address on an adapter with a gateway is its own network
	interfaces = windowsHotspotInterfaces(systemInterfaces, windowsSharingAddress(""), map[string]bool{"Local Area Connection* 10": true})
	if bindAddresses := hotspotProxyBindAddresses(interfaces); len(bindAddresses) != 0 {
		t.Fatalf("a sharing address with a gateway was bound: %v", bindAddressStrings(bindAddresses))
	}
}

// The ScopeAddress setting moves the sharing address; a setting that is not
// one IPv4 address keeps the default.
func TestWindowsSharingAddress(t *testing.T) {
	for _, c := range []struct {
		scopeAddress string
		expected     string
	}{
		{"", "192.168.137.1"},
		{"192.168.50.1", "192.168.50.1"},
		{" 192.168.50.1 ", "192.168.50.1"},
		{"192.168.50.1/24", "192.168.137.1"},
		{"fd00::1", "192.168.137.1"},
		{"not an address", "192.168.137.1"},
	} {
		if addr := windowsSharingAddress(c.scopeAddress); addr != netip.MustParseAddr(c.expected) {
			t.Errorf("sharing address of %q = %s, want %s", c.scopeAddress, addr, c.expected)
		}
	}
	systemInterfaces := []systemInterface{
		{name: "Local Area Connection* 10", addresses: []string{"192.168.50.1/24"}},
	}
	interfaces := windowsHotspotInterfaces(systemInterfaces, windowsSharingAddress("192.168.50.1"), map[string]bool{})
	if bindAddresses := bindAddressStrings(hotspotProxyBindAddresses(interfaces)); !slices.Equal(bindAddresses, []string{"Local Area Connection* 10 192.168.50.1/24"}) {
		t.Fatalf("moved sharing address bind addresses = %v", bindAddresses)
	}
}

// The ios packet tunnel extension serves fewer connections; every other
// system keeps the default cap.
func TestHotspotProxySettingsForPlatform(t *testing.T) {
	defaultCount := defaultHotspotProxySettings().maxConnectionCount
	if count := defaultHotspotProxySettingsForPlatform("ios").maxConnectionCount; count <= 0 || defaultCount <= count {
		t.Fatalf("ios connection cap %d, default %d", count, defaultCount)
	}
	for _, goos := range []string{"android", "darwin", "windows", "linux"} {
		if count := defaultHotspotProxySettingsForPlatform(goos).maxConnectionCount; count != defaultCount {
			t.Errorf("%s connection cap %d, want %d", goos, count, defaultCount)
		}
	}
}

// The system's address forms all give the interface's own prefix: an IPv4
// address with a 4-byte mask or in the IPv6-mapped form with a 16-byte one.
func TestNetipPrefixKeepsTheIpv4PrefixLength(t *testing.T) {
	for _, c := range []struct {
		ipNet    *net.IPNet
		expected string
	}{
		{&net.IPNet{IP: net.IPv4(192, 168, 2, 1), Mask: net.CIDRMask(24, 32)}, "192.168.2.1/24"},
		{&net.IPNet{IP: net.IPv4(192, 168, 2, 1).To4(), Mask: net.CIDRMask(24, 32)}, "192.168.2.1/24"},
		{&net.IPNet{IP: net.IPv4(172, 20, 10, 1), Mask: net.CIDRMask(96+28, 128)}, "172.20.10.1/28"},
		{&net.IPNet{IP: net.ParseIP("2001:db8::1"), Mask: net.CIDRMask(64, 128)}, "2001:db8::1/64"},
	} {
		prefix, ok := netipPrefix(c.ipNet)
		if !ok || prefix.String() != c.expected {
			t.Errorf("prefix of %v = %v %v, want %s", c.ipNet, prefix, ok, c.expected)
		}
	}
	if _, ok := netipPrefix(&net.IPNet{IP: net.IP{1, 2, 3}, Mask: net.CIDRMask(24, 32)}); ok {
		t.Error("a damaged address gave a prefix")
	}
}
