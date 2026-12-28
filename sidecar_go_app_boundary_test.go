//go:build !js && !ios_extension

// What the phones' builds and the VPN's leave out of Go apps (sidecar DESIGN-COMPUTE.md section 58, CO-194 and CO-198,
// WASM-12): no phone or page build links wazero, which only interprets there, and the iOS extension's build compiles
// nothing of Go apps at all, the engine's page included.
package sdk

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The wasm runtime of desktops and enclaves.
const testingWazeroRoot = "github.com/tetratelabs/wazero"

// The files of Go apps, by name, whatever package they are in.
var testingGoAppFile = regexp.MustCompile(`(^|_)go_?app|(^|/)goapp/`)

// Whether a leg is a phone's or a page's, where wazero has no compiled mode. The macOS app's are neither: its Go apps
// run in ur daemon.
func testingInterpretsWasm(leg messagingBoundaryLeg) bool {
	return strings.HasPrefix(leg.name, "gomobile android") || strings.HasPrefix(leg.name, "gomobile ios") ||
		strings.Contains(leg.tags, "ios_extension") || slices.Contains(leg.environment, "GOOS=js")
}

func TestNoPhoneOrPageBuildLinksAWasmRuntime(t *testing.T) {
	legCount := 0
	for _, leg := range messagingBoundaryLegs {
		if !testingInterpretsWasm(leg) {
			continue
		}
		legCount += 1
		packages, _ := messagingBoundaryLegPackages(t, ".", leg)
		if !slices.Contains(packages, leg.mustContain) {
			t.Errorf("CONTROL FAILED: %s resolved %d packages and not %s", leg.name, len(packages), leg.mustContain)
		}
		for _, linkedPackage := range packages {
			if linkedPackage == testingWazeroRoot || strings.HasPrefix(linkedPackage, testingWazeroRoot+"/") {
				t.Errorf("%s links %s, which only interprets there: a Go app runs in the web engine", leg.name, linkedPackage)
			}
		}
	}
	if legCount < 10 {
		t.Fatalf("CONTROL FAILED: %d legs are phones' or pages'", legCount)
	}
}

// The rules of the network's log and access for a Go app's key, which each reader of the log judges alike.
var testingGoAppRuleFiles = []string{"sidecar/acl_go_app.go", "sidecar/config_go_app.go"}

// The files and embedded files that a leg compiles of this module and the sidecar module, one a line.
func testingGoAppFilesOf(t *testing.T, leg messagingBoundaryLeg) []string {
	t.Helper()
	arguments := []string{"list", "-deps", "-tags", leg.tags,
		"-f", `{{if .Module}}{{$p := .ImportPath}}{{range .GoFiles}}{{$p}}/{{.}}{{"\n"}}{{end}}{{range .EmbedFiles}}{{$p}}/{{.}}{{"\n"}}{{end}}{{end}}`}
	command := exec.Command("go", append(arguments, leg.patterns...)...)
	command.Dir = filepath.FromSlash(leg.moduleDirectory)
	command.Env = append(append(os.Environ(), "GOFLAGS=", "GOWORK=off"), leg.environment...)
	output, err := command.Output()
	if err != nil {
		t.Fatalf("%s: %v", leg.name, err)
	}
	files := []string{}
	for _, line := range strings.Fields(string(output)) {
		file, ours := strings.CutPrefix(line, "github.com/urnetwork/")
		if ours && testingGoAppFile.MatchString(file) {
			files = append(files, file)
		}
	}
	return files
}

// Nor does ur.io's page Worker carry the engine's page, which the site serves to a frame of its own.
func TestTheIosExtensionCompilesNothingOfGoApps(t *testing.T) {
	appSeen := false
	extensionLegCount := 0
	for _, leg := range messagingBoundaryLegs {
		switch {
		case strings.Contains(leg.tags, "ios_extension"):
			extensionLegCount += 1
			for _, file := range testingGoAppFilesOf(t, leg) {
				if !slices.Contains(testingGoAppRuleFiles, file) {
					t.Errorf("%s compiles %s", leg.name, file)
				}
			}
		case slices.Contains(leg.environment, "GOOS=js"):
			for _, file := range testingGoAppFilesOf(t, leg) {
				if strings.Contains(file, "/goapp/") {
					t.Errorf("%s embeds %s", leg.name, file)
				}
			}
		case leg.name == "gomobile ios/arm64":
			appSeen = slices.Contains(testingGoAppFilesOf(t, leg), "sdk/goapp/engine.html")
		}
	}
	if !appSeen || extensionLegCount == 0 {
		t.Fatalf("CONTROL FAILED: the iOS app's leg embeds the engine's page: %v; extension legs: %d", appSeen, extensionLegCount)
	}
}
