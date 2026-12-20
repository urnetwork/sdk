// Verify the two private gobind omissions with and without the SDK
// checkout. The enclosing RPC can still carry its role as a string.
package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These are the complete field diagnostics emitted by the pinned Java generator.
const (
	routeNetworkDiagnostic = "// skipped field DeviceHarnessRouteArgs.NetworkId with unsupported type: github.com/urnetwork/connect.Id"
	routeTargetDiagnostic  = "// skipped field DeviceHarnessRouteArgs.TargetSidecarId with unsupported type: github.com/urnetwork/connect.Id"
)

// Exercise the public checker command with a new synthetic class each time.
func checkRouteJava(t *testing.T, sdkRoot string, classPath string, lines ...string) bool {
	t.Helper()
	root := t.TempDir()
	file := filepath.Join(root, classPath)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{root}
	if sdkRoot != "" {
		args = []string{mobileCheckNoexportFlag, sdkRoot, root}
	}
	return runMobileExports(args, io.Discard, io.Discard) == 0
}

// Gobind repeats each omitted identifier inside the class. Only complete
// lines can pass, even beside valid ones in that class.
func TestMobileHarnessRouteOmissions(t *testing.T) {
	class := filepath.Join("sdk", "DeviceHarnessRouteArgs.java")
	if !checkRouteJava(t, "", class, "\t"+routeNetworkDiagnostic, routeTargetDiagnostic, "\t\t"+routeNetworkDiagnostic,
		routeTargetDiagnostic, "public final native String getRole();", "public final native void setRole(String v);") {
		t.Fatal("the two Go-only RPC fields failed validation")
	}
	for _, misplaced := range []string{filepath.Join("sdk", "Other.java"), filepath.Join("other", "DeviceHarnessRouteArgs.java")} {
		if checkRouteJava(t, "", misplaced, routeNetworkDiagnostic, routeTargetDiagnostic) {
			t.Errorf("accepted route omissions in %s", misplaced)
		}
	}
	for _, line := range []string{
		strings.Replace(routeNetworkDiagnostic, "field", "method", 1),
		strings.Replace(routeTargetDiagnostic, "connect.Id", "connect.Other", 1),
		strings.Replace(routeNetworkDiagnostic, "NetworkId", "NetworkIdMore", 1),
		strings.Replace(routeTargetDiagnostic, "TargetSidecarId", "Role", 1),
		strings.Replace(routeTargetDiagnostic, "TargetSidecarId", "Extra", 1),
		strings.Replace(routeNetworkDiagnostic, "NetworkId", "NewApi", 1),
		strings.Replace(routeNetworkDiagnostic, "RouteArgs.", "RouteArgsExtra.", 1),
		"prefix " + routeNetworkDiagnostic, routeTargetDiagnostic + " trailing",
		"// skipped method DeviceLocal.OpenSocket with unsupported parameter or return types",
	} {
		if checkRouteJava(t, "", class, routeNetworkDiagnostic, routeTargetDiagnostic, line) {
			t.Errorf("accepted unrelated omission %q", line)
		}
	}
}

// Neither a newly bound getter nor a setter may leak through a generated-only scan.
func TestMobileHarnessRouteRefusesIdentifierAccessors(t *testing.T) {
	class := filepath.Join("sdk", "DeviceHarnessRouteArgs.java")
	for _, field := range []string{"NetworkId", "TargetSidecarId"} {
		for _, line := range []string{"public final native String get" + field + "();", "public native void set" + field + "(String v);"} {
			if checkRouteJava(t, "", class, routeNetworkDiagnostic, routeTargetDiagnostic, line) {
				t.Errorf("accepted %s", line)
			}
		}
	}
}

// A Java comment alone cannot justify an omission when source is supplied.
// Verify the real Android view as well as absent and changed declarations.
func TestMobileHarnessRouteRequiresSource(t *testing.T) {
	class := filepath.Join("sdk", "DeviceHarnessRouteArgs.java")
	if !checkRouteJava(t, filepath.Join("..", "..", ".."), class, routeNetworkDiagnostic, routeTargetDiagnostic) {
		t.Fatal("the current SDK does not declare both Go-only identifiers")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "hotspot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "hotspot", "hotspot.go"), []byte("package hotspot\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const source = `package sdk
import "github.com/urnetwork/connect"

//gomobile:noexport
type DeviceHarnessRouteArgs struct {
    NetworkId connect.Id
    TargetSidecarId connect.Id
    Role string
}
`
	check := func(text string) bool {
		if err := os.WriteFile(filepath.Join(root, "route_android.go"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return checkRouteJava(t, root, class, routeNetworkDiagnostic, routeTargetDiagnostic)
	}
	if !check(source) {
		t.Fatal("the marked RPC declaration failed validation")
	}
	for _, changed := range []string{
		"package sdk\n",
		strings.Replace(source, "//gomobile:noexport", "// ordinary type", 1),
		strings.Replace(source, "urnetwork/connect", "unrelated/connect", 1),
		strings.Replace(source, "NetworkId connect.Id", "NetworkId string", 1),
		strings.Replace(source, "TargetSidecarId", "OtherId", 1),
		strings.Replace(source, "Role string", "Role string\n    Extra connect.Id", 1),
		strings.Replace(source, "type DeviceHarnessRouteArgs struct", "type DeviceHarnessRouteArgs = struct", 1),
	} {
		if check(changed) {
			t.Errorf("accepted wrong source %q", changed)
		}
	}
}
