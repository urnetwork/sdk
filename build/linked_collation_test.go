package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// No library links golang.org/x/text's collation. The connection region
// picker's order (ConnectionRegionOrder) collated the regions' names at run
// time, which linked collate's root table and the language package into every
// mobile and desktop library: about 1.45 MiB each (sdk ca8cdbc1). The order is
// a table now (connection_region_order_table.go), and tools/regionorder, in a
// module of its own, is the only code that collates. golang.org/x/text/unicode/norm
// is not held here: golang.org/x/net/idna and github.com/urnetwork/connect/emoji
// linked it before the picker did. This reads the package lists, without a build.
func TestLibrariesLinkNoCollation(t *testing.T) {
	for _, view := range []struct {
		name     string
		dir      string
		goos     string
		goarch   string
		tags     string
		packages []string
	}{
		{"android", "..", "android", "arm64", "sdk_mobile_bind", []string{".", "./hotspot"}},
		{"ios_app", "..", "ios", "arm64", "sdk_mobile_bind", []string{"."}},
		{"ios_extension", "..", "ios", "arm64", "sdk_mobile_bind,ios_extension", []string{".", "./hotspot"}},
		{"macos_app_binding", "..", "darwin", "arm64", "sdk_mobile_bind,ios", []string{"."}},
		{"windows_c", "../cgo", "windows", "amd64", "", []string{"."}},
		{"linux_c", "../cgo", "linux", "amd64", "", []string{"."}},
		{"darwin_c", "../cgo", "darwin", "arm64", "", []string{"."}},
	} {
		t.Run(view.name, func(t *testing.T) {
			args := append([]string{"list", "-deps", "-tags=" + view.tags, "-f", "{{.ImportPath}}"}, view.packages...)
			command := exec.CommandContext(t.Context(), "go", args...)
			command.Dir = view.dir
			command.Env = append(os.Environ(),
				"GOOS="+view.goos, "GOARCH="+view.goarch, "CGO_ENABLED=1",
				"GOEXPERIMENT=greenteagc", "GOWORK=off",
			)
			output, err := command.CombinedOutput()
			if err != nil {
				t.Fatalf("list the library's dependencies: %v\n%s", err, output)
			}
			packages := strings.Fields(string(output))
			if !slices.Contains(packages, "github.com/urnetwork/sdk/v2026") {
				t.Fatalf("the list is not the library's:\n%s", output)
			}
			for _, forbidden := range []string{"golang.org/x/text/collate", "golang.org/x/text/language"} {
				if slices.Contains(packages, forbidden) {
					t.Errorf("the library links %s", forbidden)
				}
			}
		})
	}
}
