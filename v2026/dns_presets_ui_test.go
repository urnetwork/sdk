package sdk

// What the dns screens call (connect ADBLOCK3RD A5, C6, C8, F1, F2), on the
// synthetic catalog of dns_presets_test.go.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Custom settings with every field distinct and filled, no selection.
func testingFilledCustomDnsResolverSettings(t *testing.T) *DnsResolverSettings {
	t.Helper()
	seed := 0
	settings := &DnsResolverSettings{}
	fillNonZero(t, reflect.ValueOf(settings), &seed)
	testingFillDnsResolverLists(settings, &seed)
	settings.PresetId = ""
	settings.PresetPersonalId = ""
	return settings
}

// Each of the settings' lists holds a distinct value of its own. fillNonZero
// leaves a StringList empty (its values are unexported), and custom settings
// with no server in any list name no resolver, which apply as URnetwork's
// default (dnsResolverSettingsWithResolver).
func testingFillDnsResolverLists(settings *DnsResolverSettings, seed *int) {
	for _, list := range []**StringList{
		&settings.RemoteDohUrlsIpv4, &settings.RemoteDohUrlsIpv6,
		&settings.LocalDohUrlsIpv4, &settings.LocalDohUrlsIpv6,
		&settings.RemoteDnsIpv4, &settings.RemoteDnsIpv6,
		&settings.LocalDnsIpv4, &settings.LocalDnsIpv6,
	} {
		*seed += 1
		*list = testing_stringList("v" + strconv.Itoa(*seed))
	}
}

// The catalog and the screens' surface handle the personal id where no
// device logger reaches, and log nothing: no logger import, no print to
// stdout or stderr (which mobile builds route to the system log), and no log
// field. A line they need goes through a device's logger, which
// TestDeviceLocalDnsLogsNoPersonalIdOrCount reads (D5, decision 21).
func TestDnsPresetFilesLogNothing(t *testing.T) {
	fileSet := token.NewFileSet()
	for _, path := range []string{"dns_presets.go", "dns_presets_ui.go"} {
		file, err := parser.ParseFile(fileSet, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		for _, spec := range file.Imports {
			importPath, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			switch importPath {
			case "log", "log/slog", "github.com/urnetwork/glog/v2026":
				t.Errorf("%s imports %s", path, importPath)
			}
		}
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.CallExpr:
				if name, ok := node.Fun.(*ast.Ident); ok && (name.Name == "print" || name.Name == "println") {
					t.Errorf("%s: %s", fileSet.Position(node.Pos()), name.Name)
				}
			case *ast.SelectorExpr:
				if pkg, ok := node.X.(*ast.Ident); ok && pkg.Name == "fmt" &&
					(strings.HasPrefix(node.Sel.Name, "Print") || strings.HasPrefix(node.Sel.Name, "Fprint")) {
					t.Errorf("%s: fmt.%s", fileSet.Position(node.Pos()), node.Sel.Name)
				}
				if node.Sel.Name == "log" {
					t.Errorf("%s: a log field", fileSet.Position(node.Pos()))
				}
			}
			return true
		})
	}
}
