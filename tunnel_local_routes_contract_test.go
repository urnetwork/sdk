package sdk

// tunnel_local_routes_contract_test.go — the cross-platform contract for the
// one list of local destinations (tunnel_local_routes.go). Apple reads the
// list from the sdk at run time and keeps copies only as test fixtures.
// Android reads it at run time too, and compiles a copy for its Always-on
// guard, which runs before first unlock, where the sdk cannot load. Windows
// and Linux compile a copy into the app. Each platform's
// own tests hold its copy to this package's source; these tests hold the
// source to the exported getters, and every copy in the app checkouts beside
// this repository to the exported getters, in order, so no platform can drift
// from the others.
//
// The checkouts are read from URNETWORK_SOURCE_ROOT, or the directory that
// holds this repository. A platform whose checkout is absent is skipped and
// logged; with none present the test is skipped.

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// One family's list in a platform's copy, and the exported getter it must
// equal.
type tunnelLocalRoutesCopy struct {
	path    string
	name    string
	extract func(source string) ([]string, error)
	want    func() *StringList
}

// The quoted strings inside the block that `start` opens, up to the first
// `end` after it: a Kotlin listOf, a Go or Swift string slice, a C++ string
// table. The expressions are built when a copy is read: the table below holds
// these for the whole process, and what they take would count as the sdk's own
// in the tests of its memory at start.
func tunnelLocalRoutesQuotedBlock(start string, end string) func(string) ([]string, error) {
	return func(source string) ([]string, error) {
		pattern := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(start) + `(.*?)` + regexp.QuoteMeta(end))
		quoted := regexp.MustCompile(`"([^"\\]*)"`)
		block := pattern.FindStringSubmatch(source)
		if block == nil {
			return nil, errors.New("no `" + start + "` block")
		}
		values := []string{}
		for _, match := range quoted.FindAllStringSubmatch(block[1], -1) {
			values = append(values, match[1])
		}
		return values, nil
	}
}

// The rows of a C++ table of host-order IPv4 prefixes, `{0x0A000000u, 8}`, as
// prefix text.
func tunnelLocalRoutesV4Table(start string) func(string) ([]string, error) {
	return func(source string) ([]string, error) {
		pattern := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(start) + `(.*?)\n\};`)
		row := regexp.MustCompile(`\{0x([0-9A-Fa-f]{8})u,\s*(\d+)\}`)
		block := pattern.FindStringSubmatch(source)
		if block == nil {
			return nil, errors.New("no `" + start + "` table")
		}
		values := []string{}
		for _, match := range row.FindAllStringSubmatch(block[1], -1) {
			network, err := strconv.ParseUint(match[1], 16, 32)
			if err != nil {
				return nil, err
			}
			bits, err := strconv.Atoi(match[2])
			if err != nil {
				return nil, err
			}
			addr := netip.AddrFrom4([4]byte{byte(network >> 24), byte(network >> 16), byte(network >> 8), byte(network)})
			values = append(values, netip.PrefixFrom(addr, bits).String())
		}
		return values, nil
	}
}

// The rows of a C++ table of IPv6 prefixes as two host-order 64-bit halves,
// `{0xFE80'0000'0000'0000ull, 0, 10}`, as prefix text.
func tunnelLocalRoutesV6Table(start string) func(string) ([]string, error) {
	half := func(text string) ([]byte, error) {
		digits := strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(text, "'", ""), "0x"), "ull")
		if 16 < len(digits) {
			return nil, errors.New("more than 64 bits in " + text)
		}
		return hex.DecodeString(strings.Repeat("0", 16-len(digits)) + digits)
	}
	return func(source string) ([]string, error) {
		pattern := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(start) + `(.*?)\n\};`)
		row := regexp.MustCompile(`\{(0x[0-9A-Fa-f']+ull|0),\s*(0x[0-9A-Fa-f']+ull|0),\s*(\d+)\}`)
		block := pattern.FindStringSubmatch(source)
		if block == nil {
			return nil, errors.New("no `" + start + "` table")
		}
		values := []string{}
		for _, match := range row.FindAllStringSubmatch(block[1], -1) {
			high, err := half(match[1])
			if err != nil {
				return nil, err
			}
			low, err := half(match[2])
			if err != nil {
				return nil, err
			}
			bits, err := strconv.Atoi(match[3])
			if err != nil {
				return nil, err
			}
			values = append(values, netip.PrefixFrom(netip.AddrFrom16([16]byte(append(high, low...))), bits).String())
		}
		return values, nil
	}
}

// Every copy of the list, by platform checkout. A marker file says the
// checkout is there.
var tunnelLocalRoutesPlatformCopies = []struct {
	platform string
	marker   string
	copies   []tunnelLocalRoutesCopy
}{
	{
		platform: "android",
		marker:   "app/app/src/main/java/com/bringyour/network/MainService.kt",
		copies: []tunnelLocalRoutesCopy{
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "excludedRoutesIpv4", extract: tunnelLocalRoutesQuotedBlock("val excludedRoutesIpv4 = listOf(", ")"), want: GetTunnelExcludedRoutesIpv4},
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "excludedRoutesIpv6", extract: tunnelLocalRoutesQuotedBlock("val excludedRoutesIpv6 = listOf(", ")"), want: GetTunnelExcludedRoutesIpv6},
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "captureRoutesIpv4", extract: tunnelLocalRoutesQuotedBlock("val captureRoutesIpv4 = listOf(", ")"), want: GetTunnelCaptureRoutesIpv4},
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "captureRoutesIpv6", extract: tunnelLocalRoutesQuotedBlock("val captureRoutesIpv6 = listOf(", ")"), want: GetTunnelCaptureRoutesIpv6},
		},
	},
	{
		platform: "apple",
		marker:   "app/extension/PacketTunnelProvider.swift",
		copies: []tunnelLocalRoutesCopy{
			{path: "test-tunnel-local-routes_test.go", name: "tunnelLocalRoutesExcludedIpv4", extract: tunnelLocalRoutesQuotedBlock("var tunnelLocalRoutesExcludedIpv4 = []string{", "}"), want: GetTunnelExcludedRoutesIpv4},
			{path: "test-tunnel-local-routes_test.go", name: "tunnelLocalRoutesExcludedIpv6", extract: tunnelLocalRoutesQuotedBlock("var tunnelLocalRoutesExcludedIpv6 = []string{", "}"), want: GetTunnelExcludedRoutesIpv6},
			{path: "app/networkTests/TunnelIpv6RoutesTests.swift", name: "sdkExcludedRoutesIpv4", extract: tunnelLocalRoutesQuotedBlock("static let sdkExcludedRoutesIpv4 = [", "]"), want: GetTunnelExcludedRoutesIpv4},
			{path: "app/networkTests/TunnelIpv6RoutesTests.swift", name: "sdkExcludedRoutesIpv6", extract: tunnelLocalRoutesQuotedBlock("static let sdkExcludedRoutesIpv6 = [", "]"), want: GetTunnelExcludedRoutesIpv6},
		},
	},
	{
		platform: "windows",
		marker:   "app/src/Service/NetPolicy.h",
		copies: []tunnelLocalRoutesCopy{
			{path: "app/src/Service/NetPolicy.h", name: "kLocalBypassV4", extract: tunnelLocalRoutesV4Table("inline constexpr V4Prefix kLocalBypassV4[] = {"), want: GetTunnelExcludedRoutesIpv4},
			{path: "app/src/Service/NetPolicy.h", name: "kLocalBypassV6", extract: tunnelLocalRoutesV6Table("inline constexpr V6Prefix kLocalBypassV6[] = {"), want: GetTunnelExcludedRoutesIpv6},
			{path: "app/src/Service/SelfTest.cpp", name: "kValidatedCaptureSet", extract: tunnelLocalRoutesV4Table("constexpr net::V4Prefix kValidatedCaptureSet[] = {"), want: GetTunnelCaptureRoutesIpv4},
		},
	},
	{
		platform: "linux",
		marker:   "app/src/TunnelPolicy.hpp",
		copies: []tunnelLocalRoutesCopy{
			{path: "app/src/TunnelPolicy.hpp", name: "kExcludedV4PrefixTexts", extract: tunnelLocalRoutesQuotedBlock("inline constexpr std::string_view kExcludedV4PrefixTexts[] = {", "};"), want: GetTunnelExcludedRoutesIpv4},
			{path: "app/src/TunnelPolicy.hpp", name: "kExcludedV6PrefixTexts", extract: tunnelLocalRoutesQuotedBlock("inline constexpr std::string_view kExcludedV6PrefixTexts[] = {", "};"), want: GetTunnelExcludedRoutesIpv6},
			{path: "app/src/TunnelPolicy.hpp", name: "kCaptureV4PrefixTexts", extract: tunnelLocalRoutesQuotedBlock("inline constexpr std::string_view kCaptureV4PrefixTexts[] = {", "};"), want: GetTunnelCaptureRoutesIpv4},
			{path: "app/src/TunnelPolicy.hpp", name: "kCaptureV6PrefixTexts", extract: tunnelLocalRoutesQuotedBlock("inline constexpr std::string_view kCaptureV6PrefixTexts[] = {", "};"), want: GetTunnelCaptureRoutesIpv6},
		},
	},
}

// The platforms' agreement tests read the lists out of tunnel_local_routes.go
// as `var tunnelExcludedRoutesIpv4 = []netip.Prefix{ ... }` blocks of
// netip.MustParsePrefix calls. What they read is what the getters export, in
// order, so a platform copy that agrees with the source agrees with the sdk.
func TestTunnelLocalRoutesSourceListsAreTheExportedLists(t *testing.T) {
	data, err := os.ReadFile("tunnel_local_routes.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	for _, list := range []struct {
		name string
		want func() *StringList
	}{
		{name: "tunnelExcludedRoutesIpv4", want: GetTunnelExcludedRoutesIpv4},
		{name: "tunnelExcludedRoutesIpv6", want: GetTunnelExcludedRoutesIpv6},
	} {
		block := regexp.MustCompile(`(?s)\nvar ` + list.name + ` = \[\]netip\.Prefix\{(.*?)\n\}`).FindStringSubmatch(source)
		if block == nil {
			t.Errorf("tunnel_local_routes.go has no %s block, which every platform's agreement test reads", list.name)
			continue
		}
		routes := []string{}
		for _, match := range regexp.MustCompile(`netip\.MustParsePrefix\("([^"]+)"\)`).FindAllStringSubmatch(block[1], -1) {
			routes = append(routes, match[1])
		}
		if want := list.want().getAll(); !slices.Equal(routes, want) {
			t.Errorf("the %s block reads %v, the getter exports %v", list.name, routes, want)
		}
	}
}

// Every platform's copy of the list, and of its complement where the platform
// keeps one, equals the exported list in the sdk's order: the route tables
// and firewall permits Windows and Linux compile in, Windows' selftest
// capture set, the copy Android's Always-on guard installs before first
// unlock (its fixtures read that copy), and the fixtures Apple's route tests
// feed the real route builder.
func TestTunnelLocalRoutesPlatformCopiesAreTheExportedLists(t *testing.T) {
	root := os.Getenv("URNETWORK_SOURCE_ROOT")
	if root == "" {
		root = ".."
	}
	checked := 0
	for _, platform := range tunnelLocalRoutesPlatformCopies {
		checkout := filepath.Join(root, platform.platform)
		if _, err := os.Stat(filepath.Join(checkout, platform.marker)); errors.Is(err, fs.ErrNotExist) {
			t.Logf("no %s checkout at %s: its copies are not checked", platform.platform, checkout)
			continue
		} else if err != nil {
			t.Fatal(err)
		}
		checked += 1
		for _, routeCopy := range platform.copies {
			data, err := os.ReadFile(filepath.Join(checkout, routeCopy.path))
			if err != nil {
				t.Errorf("%s: %v; update this contract", platform.platform, err)
				continue
			}
			routes, err := routeCopy.extract(string(data))
			if err != nil {
				t.Errorf("%s %s %s: %v; update this contract", platform.platform, routeCopy.path, routeCopy.name, err)
				continue
			}
			canonicalRoutes := []string{}
			for _, route := range routes {
				prefix, err := netip.ParsePrefix(route)
				if err != nil {
					t.Errorf("%s %s %s holds %q: %v", platform.platform, routeCopy.path, routeCopy.name, route, err)
					continue
				}
				canonicalRoutes = append(canonicalRoutes, prefix.String())
			}
			if want := routeCopy.want().getAll(); !slices.Equal(canonicalRoutes, want) {
				t.Errorf("%s %s %s is %v, the sdk exports %v", platform.platform, routeCopy.path, routeCopy.name, canonicalRoutes, want)
			}
		}
	}
	if checked == 0 {
		t.Skipf("no platform checkout beside the sdk under %s (set URNETWORK_SOURCE_ROOT)", root)
	}
}
