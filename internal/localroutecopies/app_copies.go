package localroutecopies

// app_copies.go -- where each app keeps its copies of the sdk's lists, how
// each is read, and the comparison with the sdk's lists. A copy equals the
// sdk's list when it holds the same prefixes in the same order, each read as
// netip reads it (so "FE80::/10" is "fe80::/10").

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// One list in an app's copy: the file, from the app checkout's root, the
// list's name there, how the file is read, and the sdk's list it must equal.
type appCopy struct {
	path    string
	name    string
	extract func(source string) ([]string, error)
	sdkList func(lists *SdkLists) []string
}

func excludedIpv4(lists *SdkLists) []string { return lists.ExcludedIpv4 }
func excludedIpv6(lists *SdkLists) []string { return lists.ExcludedIpv6 }
func captureIpv4(lists *SdkLists) []string  { return lists.CaptureIpv4 }
func captureIpv6(lists *SdkLists) []string  { return lists.CaptureIpv6 }

// An app and the copies it keeps.
type appCopyList struct {
	app    string
	copies []appCopy
}

// Every app's copies, in the order the apps are named. Android's are the copy
// its Always-on guard installs before first unlock (its fixtures read that
// copy); Apple's the fixtures its route tests feed the real route builder;
// Windows' the route table and firewall permits it compiles in, and its
// selftest's capture set; Linux's the tables it compiles in.
var appCopies = []appCopyList{
	{
		app: "android",
		copies: []appCopy{
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "excludedRoutesIpv4", extract: quotedBlock("val excludedRoutesIpv4 = listOf(", ")"), sdkList: excludedIpv4},
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "excludedRoutesIpv6", extract: quotedBlock("val excludedRoutesIpv6 = listOf(", ")"), sdkList: excludedIpv6},
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "captureRoutesIpv4", extract: quotedBlock("val captureRoutesIpv4 = listOf(", ")"), sdkList: captureIpv4},
			{path: "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt", name: "captureRoutesIpv6", extract: quotedBlock("val captureRoutesIpv6 = listOf(", ")"), sdkList: captureIpv6},
		},
	},
	{
		app: "apple",
		copies: []appCopy{
			{path: "test-tunnel-local-routes_test.go", name: "tunnelLocalRoutesExcludedIpv4", extract: quotedBlock("var tunnelLocalRoutesExcludedIpv4 = []string{", "}"), sdkList: excludedIpv4},
			{path: "test-tunnel-local-routes_test.go", name: "tunnelLocalRoutesExcludedIpv6", extract: quotedBlock("var tunnelLocalRoutesExcludedIpv6 = []string{", "}"), sdkList: excludedIpv6},
			{path: "app/networkTests/TunnelIpv6RoutesTests.swift", name: "sdkExcludedRoutesIpv4", extract: quotedBlock("static let sdkExcludedRoutesIpv4 = [", "]"), sdkList: excludedIpv4},
			{path: "app/networkTests/TunnelIpv6RoutesTests.swift", name: "sdkExcludedRoutesIpv6", extract: quotedBlock("static let sdkExcludedRoutesIpv6 = [", "]"), sdkList: excludedIpv6},
		},
	},
	{
		app: "windows",
		copies: []appCopy{
			{path: "app/src/Service/NetPolicy.h", name: "kLocalBypassV4", extract: ipv4Table("inline constexpr V4Prefix kLocalBypassV4[] = {"), sdkList: excludedIpv4},
			{path: "app/src/Service/NetPolicy.h", name: "kLocalBypassV6", extract: ipv6Table("inline constexpr V6Prefix kLocalBypassV6[] = {"), sdkList: excludedIpv6},
			{path: "app/src/Service/SelfTest.cpp", name: "kValidatedCaptureSet", extract: ipv4Table("constexpr net::V4Prefix kValidatedCaptureSet[] = {"), sdkList: captureIpv4},
		},
	},
	{
		app: "linux",
		copies: []appCopy{
			{path: "app/src/TunnelPolicy.hpp", name: "kExcludedV4PrefixTexts", extract: quotedBlock("inline constexpr std::string_view kExcludedV4PrefixTexts[] = {", "};"), sdkList: excludedIpv4},
			{path: "app/src/TunnelPolicy.hpp", name: "kExcludedV6PrefixTexts", extract: quotedBlock("inline constexpr std::string_view kExcludedV6PrefixTexts[] = {", "};"), sdkList: excludedIpv6},
			{path: "app/src/TunnelPolicy.hpp", name: "kCaptureV4PrefixTexts", extract: quotedBlock("inline constexpr std::string_view kCaptureV4PrefixTexts[] = {", "};"), sdkList: captureIpv4},
			{path: "app/src/TunnelPolicy.hpp", name: "kCaptureV6PrefixTexts", extract: quotedBlock("inline constexpr std::string_view kCaptureV6PrefixTexts[] = {", "};"), sdkList: captureIpv6},
		},
	},
}

// The apps that keep a copy.
func Apps() []string {
	apps := []string{}
	for _, entry := range appCopies {
		apps = append(apps, entry.app)
	}
	return apps
}

// A copy that is not the sdk's list.
type Difference struct {
	// the file, from the app checkout's root
	Path string
	// the list's name in the file
	Name string
	// what the copy holds, each value as netip reads it, or as written when
	// it is no prefix
	Copy []string
	// the sdk's list
	Sdk []string
}

// The copy and what it holds, then what differs: the values only one list
// holds, or that the two hold the same values in another order.
func (self Difference) String() string {
	only := func(values []string, others []string) []string {
		otherValues := map[string]bool{}
		for _, value := range others {
			otherValues[value] = true
		}
		onlyValues := []string{}
		for _, value := range values {
			if !otherValues[value] {
				onlyValues = append(onlyValues, value)
			}
		}
		return onlyValues
	}
	copyOnly := only(self.Copy, self.Sdk)
	sdkOnly := only(self.Sdk, self.Copy)
	details := []string{}
	if 0 < len(copyOnly) {
		details = append(details, fmt.Sprintf("only in the copy %v", copyOnly))
	}
	if 0 < len(sdkOnly) {
		details = append(details, fmt.Sprintf("only in the sdk's %v", sdkOnly))
	}
	if len(details) == 0 && len(self.Copy) == len(self.Sdk) {
		details = append(details, "the same values in another order")
	} else if len(details) == 0 {
		details = append(details, "a value repeated")
	}
	return fmt.Sprintf("%s %s is %v, the sdk exports %v (%s)", self.Path, self.Name, self.Copy, self.Sdk, strings.Join(details, ", "))
}

// The app's copies in the checkout, compared with the sdk's lists: the number
// of copies, and each that differs. An error when the app keeps no copies,
// the checkout is no directory, or a copy's file or list cannot be read,
// naming every one, since a check of a copy it cannot find proves nothing.
func Check(app string, checkoutRoot string, lists *SdkLists) (int, []Difference, error) {
	index := slices.IndexFunc(appCopies, func(entry appCopyList) bool {
		return entry.app == app
	})
	if index < 0 {
		return 0, nil, fmt.Errorf("%q keeps no copy of the sdk's lists; the apps that do are %s", app, strings.Join(Apps(), ", "))
	}
	copies := appCopies[index].copies
	info, err := os.Stat(checkoutRoot)
	if err != nil {
		return 0, nil, fmt.Errorf("the %s checkout: %w", app, err)
	}
	if !info.IsDir() {
		return 0, nil, fmt.Errorf("the %s checkout %s is not a directory", app, checkoutRoot)
	}

	// each file is read once, and one that cannot be read is named once
	pathSources := map[string]string{}
	unreadPaths := map[string]bool{}
	readErrs := []error{}
	copyValues := make([][]string, len(copies))
	for i, routeCopy := range copies {
		if unreadPaths[routeCopy.path] {
			continue
		}
		source, ok := pathSources[routeCopy.path]
		if !ok {
			data, err := os.ReadFile(filepath.Join(checkoutRoot, routeCopy.path))
			if err != nil {
				unreadPaths[routeCopy.path] = true
				readErrs = append(readErrs, fmt.Errorf("%s: %w", app, err))
				continue
			}
			source = string(data)
			pathSources[routeCopy.path] = source
		}
		values, err := routeCopy.extract(source)
		if err != nil {
			readErrs = append(readErrs, fmt.Errorf("%s %s %s: %w", app, routeCopy.path, routeCopy.name, err))
			continue
		}
		copyValues[i] = values
	}
	if err := errors.Join(readErrs...); err != nil {
		return 0, nil, err
	}

	differences := []Difference{}
	for i, routeCopy := range copies {
		canonicalValues := []string{}
		for _, value := range copyValues[i] {
			if prefix, err := netip.ParsePrefix(value); err == nil {
				value = prefix.String()
			}
			canonicalValues = append(canonicalValues, value)
		}
		if want := routeCopy.sdkList(lists); !slices.Equal(canonicalValues, want) {
			differences = append(differences, Difference{
				Path: routeCopy.path,
				Name: routeCopy.name,
				Copy: canonicalValues,
				Sdk:  want,
			})
		}
	}
	return len(copies), differences, nil
}

// The quoted strings inside the block that `start` opens, up to the first
// `end` after it: a Kotlin listOf, a Go or Swift string slice, a C++ string
// table.
func quotedBlock(start string, end string) func(string) ([]string, error) {
	pattern := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(start) + `(.*?)` + regexp.QuoteMeta(end))
	quoted := regexp.MustCompile(`"([^"\\]*)"`)
	return func(source string) ([]string, error) {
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
func ipv4Table(start string) func(string) ([]string, error) {
	pattern := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(start) + `(.*?)\n\};`)
	row := regexp.MustCompile(`\{0x([0-9A-Fa-f]{8})u,\s*(\d+)\}`)
	return func(source string) ([]string, error) {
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
func ipv6Table(start string) func(string) ([]string, error) {
	pattern := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(start) + `(.*?)\n\};`)
	row := regexp.MustCompile(`\{(0x[0-9A-Fa-f']+ull|0),\s*(0x[0-9A-Fa-f']+ull|0),\s*(\d+)\}`)
	half := func(text string) ([]byte, error) {
		digits := strings.TrimSuffix(strings.TrimPrefix(strings.ReplaceAll(text, "'", ""), "0x"), "ull")
		if 16 < len(digits) {
			return nil, errors.New("more than 64 bits in " + text)
		}
		return hex.DecodeString(strings.Repeat("0", 16-len(digits)) + digits)
	}
	return func(source string) ([]string, error) {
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
