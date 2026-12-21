package main

// main_test.go -- the check's verdicts and exit statuses over a fixture sdk
// and a fixture checkout of each app, each copy in the file format the app
// keeps it in. The sdk's tunnel_local_routes_copies_test.go holds what the
// check reads of the sdk's own source to the exported getters.

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A fixture sdk's lists, which are not the sdk's own, so a check that passes
// read them from the fixture. The excluded lists are in an order of their
// own, not address order.
const fixtureSdkSource = `package sdk

import (
	"net/netip"
)

// The IPv4 destinations the tunnel never captures.
var tunnelExcludedRoutesIpv4 = []netip.Prefix{
	// a lan
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("10.0.0.0/8"),
}

// The IPv6 destinations the tunnel never captures.
var tunnelExcludedRoutesIpv6 = []netip.Prefix{
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

var tunnelCaptureRoutesIpv4 = tunnelCaptureRoutes(netip.MustParsePrefix("0.0.0.0/0"), tunnelExcludedRoutesIpv4)
`

var fixtureExcludedIpv4 = []string{"192.168.0.0/16", "10.0.0.0/8"}

var fixtureExcludedIpv6 = []string{"fe80::/10", "ff00::/8"}

// The complements of the fixture's excluded lists, worked by hand: the fewest
// aligned prefixes, in address order.
var fixtureCaptureIpv4 = []string{
	"0.0.0.0/5", "8.0.0.0/7", "11.0.0.0/8", "12.0.0.0/6", "16.0.0.0/4", "32.0.0.0/3",
	"64.0.0.0/2", "128.0.0.0/2", "192.0.0.0/9", "192.128.0.0/11", "192.160.0.0/13",
	"192.169.0.0/16", "192.170.0.0/15", "192.172.0.0/14", "192.176.0.0/12", "192.192.0.0/10",
	"193.0.0.0/8", "194.0.0.0/7", "196.0.0.0/6", "200.0.0.0/5", "208.0.0.0/4", "224.0.0.0/3",
}

var fixtureCaptureIpv6 = []string{
	"::/1", "8000::/2", "c000::/3", "e000::/4", "f000::/5", "f800::/6", "fc00::/7", "fe00::/9", "fec0::/10",
}

// One list in a fixture app's copy: its file, its name there, and what it
// holds.
type fixtureCopy struct {
	path string
	name string
	list []string
}

func (self fixtureCopy) key() string {
	return self.path + " " + self.name
}

// Each app's copies, each the fixture sdk's list it must equal.
func fixtureCopies(app string) []fixtureCopy {
	switch app {
	case "android":
		path := "app/app/src/main/java/com/bringyour/network/VpnLocalRoutes.kt"
		return []fixtureCopy{
			{path: path, name: "excludedRoutesIpv4", list: fixtureExcludedIpv4},
			{path: path, name: "excludedRoutesIpv6", list: fixtureExcludedIpv6},
			{path: path, name: "captureRoutesIpv4", list: fixtureCaptureIpv4},
			{path: path, name: "captureRoutesIpv6", list: fixtureCaptureIpv6},
		}
	case "apple":
		return []fixtureCopy{
			{path: "test-tunnel-local-routes_test.go", name: "tunnelLocalRoutesExcludedIpv4", list: fixtureExcludedIpv4},
			{path: "test-tunnel-local-routes_test.go", name: "tunnelLocalRoutesExcludedIpv6", list: fixtureExcludedIpv6},
			{path: "app/networkTests/TunnelIpv6RoutesTests.swift", name: "sdkExcludedRoutesIpv4", list: fixtureExcludedIpv4},
			{path: "app/networkTests/TunnelIpv6RoutesTests.swift", name: "sdkExcludedRoutesIpv6", list: fixtureExcludedIpv6},
		}
	case "windows":
		return []fixtureCopy{
			{path: "app/src/Service/NetPolicy.h", name: "kLocalBypassV4", list: fixtureExcludedIpv4},
			{path: "app/src/Service/NetPolicy.h", name: "kLocalBypassV6", list: fixtureExcludedIpv6},
			{path: "app/src/Service/SelfTest.cpp", name: "kValidatedCaptureSet", list: fixtureCaptureIpv4},
		}
	case "linux":
		path := "app/src/TunnelPolicy.hpp"
		return []fixtureCopy{
			{path: path, name: "kExcludedV4PrefixTexts", list: fixtureExcludedIpv4},
			{path: path, name: "kExcludedV6PrefixTexts", list: fixtureExcludedIpv6},
			{path: path, name: "kCaptureV4PrefixTexts", list: fixtureCaptureIpv4},
			{path: path, name: "kCaptureV6PrefixTexts", list: fixtureCaptureIpv6},
		}
	}
	panic("no fixture for " + app)
}

var fixtureApps = []string{"android", "apple", "windows", "linux"}

// The copy's list in the app's own format, for the file.
func formatCopy(t *testing.T, app string, routeCopy fixtureCopy) string {
	quoted := func(values []string, separator string) string {
		lines := []string{}
		for _, value := range values {
			lines = append(lines, separator+`"`+value+`",`)
		}
		return strings.Join(lines, "\n")
	}
	prefix := func(value string) netip.Prefix {
		parsed, err := netip.ParsePrefix(value)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	// a C++ host-order hex half, 0 when it is zero, as NetPolicy.h writes it
	half := func(value uint64) string {
		if value == 0 {
			return "0"
		}
		digits := fmt.Sprintf("%016X", value)
		return "0x" + digits[0:4] + "'" + digits[4:8] + "'" + digits[8:12] + "'" + digits[12:16] + "ull"
	}
	switch {
	case app == "android":
		return "    val " + routeCopy.name + " = listOf(\n" + quoted(routeCopy.list, "        ") + "\n    )\n"
	case app == "apple" && strings.HasSuffix(routeCopy.path, ".go"):
		return "// The sdk's list, in the sdk's order.\nvar " + routeCopy.name + " = []string{\n" + quoted(routeCopy.list, "\t") + "\n}\n"
	case app == "apple":
		// written in capitals, which netip reads as the same prefixes
		upper := []string{}
		for _, value := range routeCopy.list {
			upper = append(upper, strings.ToUpper(value))
		}
		return "    static let " + routeCopy.name + " = [\n" + quoted(upper, "        ") + "\n    ]\n"
	case app == "windows" && routeCopy.name == "kLocalBypassV6":
		rows := []string{}
		for _, value := range routeCopy.list {
			parsed := prefix(value)
			addrBytes := parsed.Addr().As16()
			rows = append(rows, fmt.Sprintf("    {%s, %s, %d},  // %s", half(binary.BigEndian.Uint64(addrBytes[0:8])), half(binary.BigEndian.Uint64(addrBytes[8:16])), parsed.Bits(), value))
		}
		return "inline constexpr V6Prefix kLocalBypassV6[] = {\n" + strings.Join(rows, "\n") + "\n};\n"
	case app == "windows":
		rows := []string{}
		for _, value := range routeCopy.list {
			parsed := prefix(value)
			addrBytes := parsed.Addr().As4()
			rows = append(rows, fmt.Sprintf("    {0x%08Xu, %d},", binary.BigEndian.Uint32(addrBytes[:]), parsed.Bits()))
		}
		declaration := "inline constexpr V4Prefix kLocalBypassV4[] = {"
		if routeCopy.name == "kValidatedCaptureSet" {
			declaration = "constexpr net::V4Prefix kValidatedCaptureSet[] = {"
		}
		return declaration + "\n" + strings.Join(rows, "\n") + "\n};\n"
	case app == "linux":
		return "inline constexpr std::string_view " + routeCopy.name + "[] = {\n" + quoted(routeCopy.list, "    ") + "\n};\n"
	}
	t.Fatalf("no format for %s %s", app, routeCopy.key())
	return ""
}

// A fixture sdk and checkout of the app, in a directory of the test's own.
type copyFixture struct {
	app          string
	sdkDirectory string
	checkoutRoot string
}

// A fixture whose copies hold the lists given, by key; the fixture sdk's
// lists for any other.
func newCopyFixture(t *testing.T, app string, keyLists map[string][]string) *copyFixture {
	directory := t.TempDir()
	fixture := &copyFixture{
		app:          app,
		sdkDirectory: filepath.Join(directory, "sdk"),
		checkoutRoot: filepath.Join(directory, app),
	}
	write := func(path string, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(fixture.sdkDirectory, "tunnel_local_routes.go"), fixtureSdkSource)

	paths := []string{}
	pathContents := map[string]string{}
	for _, routeCopy := range fixtureCopies(app) {
		if list, ok := keyLists[routeCopy.key()]; ok {
			routeCopy.list = list
		}
		if _, ok := pathContents[routeCopy.path]; !ok {
			paths = append(paths, routeCopy.path)
		}
		pathContents[routeCopy.path] += "\n" + formatCopy(t, app, routeCopy)
	}
	for _, path := range paths {
		// what each file has around its copies, which the check reads past
		var content string
		switch {
		case strings.HasSuffix(path, ".kt"):
			content = "package com.bringyour.network\n\ninternal object VpnLocalRoutes {" + pathContents[path] +
				"\n    val routeLists = VpnTunnelRouteLists(\n        excludedRoutesIpv4 = excludedRoutesIpv4,\n    )\n}\n"
		case strings.HasSuffix(path, ".go"):
			content = "package main\n" + pathContents[path] + "\nvar tunnelLocalRoutesDnsStandIns = []string{\"192.0.2.53\"}\n"
		case strings.HasSuffix(path, ".swift"):
			content = "enum TunnelRouteFixtures {" + pathContents[path] + "\n    static let other = [\"198.51.100.0/24\"]\n}\n"
		default:
			content = "#pragma once\n" + pathContents[path] + "\ninline constexpr int kAfter[] = {1};\n"
		}
		write(filepath.Join(fixture.checkoutRoot, path), content)
	}
	return fixture
}

// The arguments of a check of the fixture.
func (self *copyFixture) args() []string {
	return []string{"-sdk", self.sdkDirectory, self.app, self.checkoutRoot}
}

// The exit status of a check with the arguments, with what it wrote.
func runCheck(t *testing.T, args []string) (int, string, string) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	status := run(args, &stdout, &stderr)
	t.Logf("%v: status %d\nstdout:\n%s\nstderr:\n%s", args, status, stdout.String(), stderr.String())
	return status, stdout.String(), stderr.String()
}

// The copies the lines that start with "differs: " name, as "<path> <name>".
func differingKeys(stderr string) []string {
	keys := []string{}
	for _, line := range strings.Split(stderr, "\n") {
		rest, ok := strings.CutPrefix(line, "differs: ")
		if !ok {
			continue
		}
		path, rest, _ := strings.Cut(rest, " ")
		name, _, _ := strings.Cut(rest, " ")
		keys = append(keys, path+" "+name)
	}
	slices.Sort(keys)
	return keys
}

func TestEveryAppsCopiesInStepPass(t *testing.T) {
	for _, app := range fixtureApps {
		fixture := newCopyFixture(t, app, nil)
		status, stdout, stderr := runCheck(t, fixture.args())
		if status != 0 {
			t.Errorf("%s: status %d, want 0", app, status)
			continue
		}
		if stderr != "" {
			t.Errorf("%s: stderr %q, want none", app, stderr)
		}
		want := fmt.Sprintf("localroutescopy: %s: %d copies, each the sdk's list in the sdk's order\n", app, len(fixtureCopies(app)))
		if stdout != want {
			t.Errorf("%s: stdout %q, want %q", app, stdout, want)
		}
	}
}

// Each copy of every app, in another order, with a prefix more, with one
// fewer, or with one twice, differs, and the check names it alone, with what
// differs.
func TestACopyThatIsNotTheSdksListIsNamed(t *testing.T) {
	for _, app := range fixtureApps {
		for _, routeCopy := range fixtureCopies(app) {
			swapped := slices.Clone(routeCopy.list)
			swapped[0], swapped[1] = swapped[1], swapped[0]
			extra := "203.0.113.0/24"
			if strings.Contains(routeCopy.list[0], ":") {
				extra = "2001:db8::/32"
			}
			for _, c := range []struct {
				change string
				list   []string
				// what the check says differs
				detail string
			}{
				{change: "in another order", list: swapped, detail: "(the same values in another order)"},
				{change: "with a prefix more", list: append(slices.Clone(routeCopy.list), extra), detail: "(only in the copy [" + extra + "])"},
				{change: "with one fewer", list: routeCopy.list[:len(routeCopy.list)-1], detail: "(only in the sdk's [" + routeCopy.list[len(routeCopy.list)-1] + "])"},
				{change: "with a prefix twice", list: append(slices.Clone(routeCopy.list), routeCopy.list[0]), detail: "(a value repeated)"},
			} {
				fixture := newCopyFixture(t, app, map[string][]string{routeCopy.key(): c.list})
				status, stdout, stderr := runCheck(t, fixture.args())
				if status != 1 {
					t.Errorf("%s %s %s: status %d, want 1", app, routeCopy.key(), c.change, status)
					continue
				}
				if stdout != "" {
					t.Errorf("%s %s %s: stdout %q, want none", app, routeCopy.key(), c.change, stdout)
				}
				if got := differingKeys(stderr); !slices.Equal(got, []string{routeCopy.key()}) {
					t.Errorf("%s %s %s: differs %q, want only it", app, routeCopy.key(), c.change, got)
				}
				if !strings.Contains(stderr, c.detail+"\n") {
					t.Errorf("%s %s %s: stderr %q, want it to say %q", app, routeCopy.key(), c.change, stderr, c.detail)
				}
				summary := fmt.Sprintf("localroutescopy: %s: 1 of %d copies differ", app, len(fixtureCopies(app)))
				if !strings.Contains(stderr, summary) {
					t.Errorf("%s %s %s: stderr %q, want it to say %q", app, routeCopy.key(), c.change, stderr, summary)
				}
			}
		}
	}
}

// A difference names what the copy holds and what the sdk exports, each read
// as netip reads it, and every copy that differs is named.
func TestEveryCopyThatDiffersIsNamedWithBothLists(t *testing.T) {
	apple := fixtureCopies("apple")
	fixture := newCopyFixture(t, "apple", map[string][]string{
		apple[0].key(): {"10.0.0.0/8"},
		apple[3].key(): {"fe80::/10", "fc00::/7", "ff00::/8"},
	})
	status, _, stderr := runCheck(t, fixture.args())
	if status != 1 {
		t.Fatalf("status %d, want 1", status)
	}
	want := []string{apple[0].key(), apple[3].key()}
	slices.Sort(want)
	if got := differingKeys(stderr); !slices.Equal(got, want) {
		t.Fatalf("differs %q, want %q", got, want)
	}
	for _, line := range []string{
		"differs: test-tunnel-local-routes_test.go tunnelLocalRoutesExcludedIpv4 is [10.0.0.0/8], the sdk exports [192.168.0.0/16 10.0.0.0/8] (only in the sdk's [192.168.0.0/16])\n",
		"differs: app/networkTests/TunnelIpv6RoutesTests.swift sdkExcludedRoutesIpv6 is [fe80::/10 fc00::/7 ff00::/8], the sdk exports [fe80::/10 ff00::/8] (only in the copy [fc00::/7])\n",
	} {
		if !strings.Contains(stderr, line) {
			t.Errorf("stderr %q, want the line %q", stderr, line)
		}
	}
}

// A copy that holds a value that is no prefix differs, and the value is named
// as written.
func TestACopyHoldingAValueThatIsNoPrefixIsNamed(t *testing.T) {
	linux := fixtureCopies("linux")
	fixture := newCopyFixture(t, "linux", map[string][]string{
		linux[0].key(): {"192.168.0.0/16", "10.0.0.0/33"},
	})
	status, _, stderr := runCheck(t, fixture.args())
	if status != 1 {
		t.Fatalf("status %d, want 1", status)
	}
	if want := "differs: app/src/TunnelPolicy.hpp kExcludedV4PrefixTexts is [192.168.0.0/16 10.0.0.0/33], the sdk exports [192.168.0.0/16 10.0.0.0/8] (only in the copy [10.0.0.0/33], only in the sdk's [10.0.0.0/8])\n"; !strings.Contains(stderr, want) {
		t.Fatalf("stderr %q, want the line %q", stderr, want)
	}
}

// A change of the sdk's list is a difference in every copy of it and of its
// complement, so the complement is the sdk's of the list as it is.
func TestAChangeOfTheSdksListIsADifferenceInEveryCopyOfIt(t *testing.T) {
	for _, app := range fixtureApps {
		fixture := newCopyFixture(t, app, nil)
		changedSource := strings.Replace(fixtureSdkSource,
			`	netip.MustParsePrefix("10.0.0.0/8"),
`, `	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
`, 1)
		if err := os.WriteFile(filepath.Join(fixture.sdkDirectory, "tunnel_local_routes.go"), []byte(changedSource), 0o600); err != nil {
			t.Fatal(err)
		}
		want := []string{}
		for _, routeCopy := range fixtureCopies(app) {
			if slices.Equal(routeCopy.list, fixtureExcludedIpv4) || slices.Equal(routeCopy.list, fixtureCaptureIpv4) {
				want = append(want, routeCopy.key())
			}
		}
		slices.Sort(want)
		status, _, stderr := runCheck(t, fixture.args())
		if status != 1 {
			t.Errorf("%s: status %d, want 1", app, status)
			continue
		}
		if got := differingKeys(stderr); !slices.Equal(got, want) {
			t.Errorf("%s: differs %q, want %q", app, got, want)
		}
	}
}

// Every file each app keeps a copy in, missing, is a check that cannot read
// its inputs, and names the file.
func TestACheckoutMissingACopysFileExitsTwo(t *testing.T) {
	for _, app := range fixtureApps {
		paths := []string{}
		for _, routeCopy := range fixtureCopies(app) {
			if !slices.Contains(paths, routeCopy.path) {
				paths = append(paths, routeCopy.path)
			}
		}
		for _, path := range paths {
			fixture := newCopyFixture(t, app, nil)
			if err := os.Remove(filepath.Join(fixture.checkoutRoot, path)); err != nil {
				t.Fatal(err)
			}
			status, stdout, stderr := runCheck(t, fixture.args())
			if status != 2 {
				t.Errorf("%s without %s: status %d, want 2", app, path, status)
				continue
			}
			if stdout != "" {
				t.Errorf("%s without %s: stdout %q, want none", app, path, stdout)
			}
			if want := filepath.Join(fixture.checkoutRoot, path) + ": no such file or directory"; !strings.Contains(stderr, want) {
				t.Errorf("%s without %s: stderr %q, want it to say %q", app, path, stderr, want)
			}
			if 1 != strings.Count(stderr, path) {
				t.Errorf("%s without %s: stderr %q, want the file named once", app, path, stderr)
			}
		}
	}
}

// Every copy each app keeps, renamed in its file, is a check that cannot read
// its inputs, and names the copy.
func TestACheckoutMissingACopyExitsTwo(t *testing.T) {
	for _, app := range fixtureApps {
		for _, routeCopy := range fixtureCopies(app) {
			fixture := newCopyFixture(t, app, nil)
			path := filepath.Join(fixture.checkoutRoot, routeCopy.path)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			renamed := strings.Replace(string(data), routeCopy.name, routeCopy.name+"Renamed", 1)
			if err := os.WriteFile(path, []byte(renamed), 0o600); err != nil {
				t.Fatal(err)
			}
			status, stdout, stderr := runCheck(t, fixture.args())
			if status != 2 {
				t.Errorf("%s without %s: status %d, want 2", app, routeCopy.key(), status)
				continue
			}
			if stdout != "" {
				t.Errorf("%s without %s: stdout %q, want none", app, routeCopy.key(), stdout)
			}
			if want := app + " " + routeCopy.key() + ": no `"; !strings.Contains(stderr, want) {
				t.Errorf("%s without %s: stderr %q, want it to say %q", app, routeCopy.key(), stderr, want)
			}
		}
	}
}

func TestACheckThatCannotReadItsInputsExitsTwo(t *testing.T) {
	type checkCase struct {
		name string
		// changes the fixture, and gives the arguments; nil for the fixture's
		arrange func(fixture *copyFixture) []string
		// in what the check writes to stderr
		message string
	}
	writeSdkSource := func(content string) func(fixture *copyFixture) []string {
		return func(fixture *copyFixture) []string {
			if err := os.WriteFile(filepath.Join(fixture.sdkDirectory, "tunnel_local_routes.go"), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		}
	}
	cases := []checkCase{
		{
			name: "no arguments",
			arrange: func(fixture *copyFixture) []string {
				return []string{}
			},
			message: "usage: localroutescopy [-sdk <sdk>] <android|apple|windows|linux> <app checkout>",
		},
		{
			name: "one argument",
			arrange: func(fixture *copyFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, fixture.app}
			},
			message: "usage: localroutescopy",
		},
		{
			name: "an unknown flag",
			arrange: func(fixture *copyFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, "-other", fixture.app, fixture.checkoutRoot}
			},
			message: "flag provided but not defined",
		},
		{
			name: "an app that keeps no copy",
			arrange: func(fixture *copyFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, "web", fixture.checkoutRoot}
			},
			message: `"web" keeps no copy of the sdk's lists`,
		},
		{
			name: "no checkout",
			arrange: func(fixture *copyFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, fixture.app, filepath.Join(fixture.checkoutRoot, "missing")}
			},
			message: "no such file or directory",
		},
		{
			name: "a checkout that is a file",
			arrange: func(fixture *copyFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, fixture.app, filepath.Join(fixture.sdkDirectory, "tunnel_local_routes.go")}
			},
			message: "is not a directory",
		},
		{
			name: "the checkout of another app",
			arrange: func(fixture *copyFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, "windows", fixture.checkoutRoot}
			},
			message: "NetPolicy.h: no such file or directory",
		},
		{
			name: "no sdk source",
			arrange: func(fixture *copyFixture) []string {
				return []string{"-sdk", filepath.Join(fixture.sdkDirectory, "missing"), fixture.app, fixture.checkoutRoot}
			},
			message: "tunnel_local_routes.go: no such file or directory",
		},
		{
			name:    "an sdk source that does not parse",
			arrange: writeSdkSource("package sdk\n\nvar tunnelExcludedRoutesIpv4 = []netip.Prefix{\n"),
			message: "tunnel_local_routes.go:",
		},
		{
			name:    "an sdk source with no IPv6 list",
			arrange: writeSdkSource(strings.Replace(fixtureSdkSource, "var tunnelExcludedRoutesIpv6 =", "var tunnelExcludedRoutesOther =", 1)),
			message: "has no var tunnelExcludedRoutesIpv6",
		},
		{
			name:    "an sdk list that is not a literal",
			arrange: writeSdkSource("package sdk\n\nvar tunnelExcludedRoutesIpv4 = otherRoutes\n\nvar tunnelExcludedRoutesIpv6 = []netip.Prefix{}\n"),
			message: "tunnelExcludedRoutesIpv4 is not a list literal",
		},
		{
			name:    "an sdk list element that is not a prefix literal",
			arrange: writeSdkSource(strings.Replace(fixtureSdkSource, `netip.MustParsePrefix("10.0.0.0/8"),`, `netip.MustParsePrefix(lanPrefix),`, 1)),
			message: "an element of tunnelExcludedRoutesIpv4 that is not netip.MustParsePrefix of a prefix literal",
		},
		{
			name:    "an sdk list element that is not a call",
			arrange: writeSdkSource(strings.Replace(fixtureSdkSource, `netip.MustParsePrefix("fe80::/10"),`, `linkLocalPrefix,`, 1)),
			message: "an element of tunnelExcludedRoutesIpv6 that is not netip.MustParsePrefix of a prefix literal",
		},
		{
			name:    "an sdk list element that is no prefix",
			arrange: writeSdkSource(strings.Replace(fixtureSdkSource, `"10.0.0.0/8"`, `"10.0.0.0/33"`, 1)),
			message: "tunnelExcludedRoutesIpv4: netip.ParsePrefix",
		},
	}
	for _, c := range cases {
		fixture := newCopyFixture(t, "android", nil)
		args := c.arrange(fixture)
		if args == nil {
			args = fixture.args()
		}
		status, stdout, stderr := runCheck(t, args)
		if status != 2 {
			t.Errorf("%s: status %d, want 2", c.name, status)
			continue
		}
		if !strings.Contains(stderr, c.message) {
			t.Errorf("%s: stderr %q, want it to say %q", c.name, stderr, c.message)
		}
		if stdout != "" {
			t.Errorf("%s: stdout %q, want none", c.name, stdout)
		}
	}
}
