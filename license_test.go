// Check each app's license catalog against the dependencies it actually ships.
package sdk

import (
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Compare every field and text, including entry order, against the catalog
// previously embedded as YAML. The conversion must not omit or alter notices.
func TestLicenseRuntimeCatalogMatchesYml(t *testing.T) {
	data, err := os.ReadFile("license.yml")
	if err != nil {
		t.Fatal(err)
	}
	var expected licenseFile
	if err := yaml.Unmarshal(data, &expected); err != nil {
		t.Fatal(err)
	}
	actual, err := loadLicenseFile()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*actual, expected) {
		t.Fatal("runtime catalog differs from license.yml; regenerate and commit both catalogs")
	}
}

var licenseApps = []string{
	LicenseAppAndroid,
	LicenseAppApple,
	LicenseAppWindows,
	LicenseAppLinux,
	LicenseAppWeb,
	LicenseAppExtension,
}

func TestLicenseCatalogParses(t *testing.T) {
	f, err := loadLicenseFile()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Entries) == 0 {
		t.Fatal("runtime license catalog has no entries")
	}
	for _, entry := range f.Entries {
		if entry.Name == "" {
			t.Errorf("entry without a name: %+v", entry)
		}
		if strings.TrimSpace(f.Texts[entry.Text]) == "" {
			t.Errorf("%s %s: no license text (%q)", entry.Name, entry.Version, entry.Text)
		}
		// an app shows this: a binary file taken for a license is not a license text
		if !utf8.ValidString(f.Texts[entry.Text]) {
			t.Errorf("%s %s: the license text %q is not utf-8", entry.Name, entry.Version, entry.Text)
		}
		if len(entry.Apps) == 0 {
			t.Errorf("%s %s: no apps", entry.Name, entry.Version)
		}
		for _, app := range entry.Apps {
			if !slices.Contains(licenseApps, app) {
				t.Errorf("%s %s: unknown app %q", entry.Name, entry.Version, app)
			}
		}
	}
}

// every app shows location data, so every app carries the GeoLite2 notice
// the MaxMind license requires, first in its list
func TestGetLicensesGeoLite2NoticeFirst(t *testing.T) {
	for _, app := range licenseApps {
		licenses := GetLicenses(app)
		if licenses.Len() == 0 {
			t.Fatalf("%s: no licenses", app)
		}
		first := licenses.Get(0)
		if first.Name != "GeoLite2 by MaxMind" {
			t.Errorf("%s: first entry is %q, want the GeoLite2 attribution", app, first.Name)
		}
		if !strings.Contains(first.Notice, "This product includes GeoLite2 data created by MaxMind") {
			t.Errorf("%s: GeoLite2 notice is %q", app, first.Notice)
		}
		if first.Text == "" {
			t.Errorf("%s: GeoLite2 has no text", app)
		}
	}
}

func TestGetLicensesFiltersByApp(t *testing.T) {
	all := GetLicenses("")
	for _, app := range licenseApps {
		licenses := GetLicenses(app)
		if licenses.Len() >= all.Len() {
			t.Errorf("%s: %d entries, not a subset of all %d", app, licenses.Len(), all.Len())
		}
	}
	// the wasm build does not link gomobile's bind packages
	for _, license := range GetLicenses(LicenseAppWeb).getAll() {
		if strings.HasPrefix(license.Name, "golang.org/x/mobile") {
			t.Errorf("web lists %s", license.Name)
		}
	}
	found := false
	for _, license := range GetLicenses(LicenseAppAndroid).getAll() {
		if license.Name == "golang.org/x/mobile" {
			found = true
		}
	}
	if !found {
		t.Error("android does not list golang.org/x/mobile")
	}
}

// license.yml must match the SDK's own Go modules and licenses/extra.yml
// (-check sdk). The apps' entries are not checked here: each app's build runs
// -check for its own target (go -C ../sdk run ./licenses -check <app>), and
// so does the nightly's license list gate. The sdk suite reads no app checkout
// beside the sdk, so an app's dependency change alone does not change its
// verdict (owner 2026-12-21).
func TestLicenseYmlUpToDate(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go list for every SDK build target")
	}
	out, err := exec.Command("go", "run", "./licenses", "-check", "sdk").CombinedOutput()
	if err != nil {
		t.Errorf("-check sdk: %v\n%s", err, out)
	}
}

// Keep the desktop process and native readers' notices in exactly the
// apps that ship them. The extension app id is the browser extension.
func TestGetLicensesNativeReaderNotices(t *testing.T) {
	for _, app := range licenseApps {
		ptyCount, yamlCount := 0, 0
		for _, entry := range GetLicenses(app).getAll() {
			switch entry.Name {
			case "github.com/creack/pty":
				ptyCount++
				if entry.Origin != "go" || entry.Spdx != "MIT" || !strings.Contains(entry.Text, "Keith Rarick") {
					t.Errorf("%s: incomplete PTY notice", app)
				}
			case licenseYamlPath:
				yamlCount++
				if entry.Origin != "go" || entry.Spdx != "Apache-2.0 AND MIT" ||
					!strings.Contains(entry.Text, "MIT License") || !strings.Contains(entry.Text, "Copyright 2011-2016 Canonical Ltd.") {
					t.Errorf("%s: incomplete YAML license or notice", app)
				}
			}
		}
		if ptyCount > 1 || (ptyCount == 1) != (app == LicenseAppLinux) {
			t.Errorf("%s: %d PTY entries", app, ptyCount)
		}
		if yamlCount > 1 || (yamlCount == 1) != (app != LicenseAppExtension) {
			t.Errorf("%s: %d YAML entries", app, yamlCount)
		}
	}
}
