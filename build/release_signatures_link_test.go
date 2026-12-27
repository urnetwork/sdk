package main

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The network extensions' binding links no release signature check. Only the
// apps update: the macOS app's direct updater calls CheckReleaseSignatures
// through the app binding (URnetworkSdk), and the Linux app through the C
// library, while the extensions link URnetworkExtensionSdk and never check a
// release. connect/releasesig parsed its built-in ML-DSA-87 keys and compiled
// its patterns at init in the extension, about 64 KiB allocated and 28 KiB
// kept, for a check it never ran. This reads the package lists, without a
// build.
func TestExtensionBindingsLinkNoReleaseSignatureCheck(t *testing.T) {
	const releasesigPackage = "github.com/urnetwork/connect/v2026/releasesig"
	for _, view := range []struct {
		name     string
		dir      string
		goos     string
		goarch   string
		tags     string
		packages []string
		links    bool
	}{
		{"ios_extension", "..", "ios", "arm64", "sdk_mobile_bind,ios_extension", []string{".", "./hotspot"}, false},
		{"macos_extension_binding", "..", "darwin", "arm64", "sdk_mobile_bind,ios,ios_extension", []string{".", "./hotspot"}, false},
		{"macos_app_binding", "..", "darwin", "arm64", "sdk_mobile_bind,ios", []string{"."}, true},
		{"linux_c", "../cgo", "linux", "amd64", "", []string{"."}, true},
	} {
		args := append([]string{"list", "-deps", "-tags=" + view.tags, "-f", "{{.ImportPath}}"}, view.packages...)
		command := exec.CommandContext(t.Context(), "go", args...)
		command.Dir = view.dir
		command.Env = append(os.Environ(),
			"GOOS="+view.goos, "GOARCH="+view.goarch, "CGO_ENABLED=1",
			"GOEXPERIMENT=greenteagc", "GOWORK=off",
		)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: list the library's dependencies: %v\n%s", view.name, err, output)
		}
		packages := strings.Fields(string(output))
		if !slices.Contains(packages, "github.com/urnetwork/sdk/v2026") {
			t.Fatalf("%s: the list is not the library's:\n%s", view.name, output)
		}
		if links := slices.Contains(packages, releasesigPackage); links != view.links {
			t.Errorf("%s links %s: %t, want %t", view.name, releasesigPackage, links, view.links)
		}
	}
}
