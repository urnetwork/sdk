package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebLicenseCheckSelectsMMMCheckout(t *testing.T) {
	oldSDK, oldRepo, oldRoot, oldMMM, oldExtra, oldOffline := sdkDir, sdkRepoDir, rootDir, mmmDir, extra, offline
	t.Cleanup(func() {
		sdkDir, sdkRepoDir, rootDir, mmmDir, extra, offline = oldSDK, oldRepo, oldRoot, oldMMM, oldExtra, oldOffline
	})
	for _, moduleSuffix := range []string{"", "v2026"} {
		t.Run("module="+moduleSuffix, func(t *testing.T) {
			for _, test := range []struct {
				name                       string
				explicit, relative, absent bool
				version, wantError         string
			}{
				{name: "default sibling", version: "1.0.0"},
				{name: "external checkout", explicit: true, version: "1.0.0"},
				{name: "relative external checkout", explicit: true, relative: true, version: "1.0.0"},
				{name: "external drift remains fatal", explicit: true, version: "2.0.0", wantError: "missing npm-web fixture-web 2.0.0"},
				{name: "missing explicit checkout cannot use sibling", explicit: true, absent: true},
			} {
				t.Run(test.name, func(t *testing.T) {
					root := t.TempDir()
					sdk := filepath.Join(root, "build", "sdk", moduleSuffix)
					write := func(path, contents string) {
						t.Helper()
						if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
							t.Fatal(err)
						}
						if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
							t.Fatal(err)
						}
					}
					module := "module github.com/urnetwork/sdk"
					if moduleSuffix != "" {
						module += "/" + moduleSuffix
					}
					write(filepath.Join(sdk, "go.mod"), module+"\n\ngo 1.26.7\n")
					write(filepath.Join(sdk, "licenses", "extra.yml"), "{}\n")
					write(filepath.Join(sdk, "license.yml"), `entries:
  - name: fixture-web
    version: 1.0.0
    kind: software
    origin: npm-web
    apps: [web]
    spdx: MIT
    text: mit
  - name: fixture-extension
    version: 1.0.0
    kind: software
    origin: npm-extension
    apps: [extension]
    spdx: MIT
    text: mit
texts:
  mit: "MIT License\nPermission is hereby granted"
`)
					catalog, err := readLicenseFile(filepath.Join(sdk, "license.yml"))
					if err != nil {
						t.Fatal(err)
					}
					if err := catalog.writeRuntimeFile(filepath.Join(sdk, "license_data.json")); err != nil {
						t.Fatal(err)
					}
					lock := func(name, version string) string {
						return fmt.Sprintf(`{"packages":{"":{"dependencies":{%q:%q}},"node_modules/%s":{"version":%q,"license":"MIT"}}}`, name, version, name, version)
					}
					writeSite := func(checkout, version string) {
						write(filepath.Join(checkout, "ur.io", "react", "package-lock.json"), lock("fixture-web", version))
						write(filepath.Join(checkout, "ur.io", "astro", "package-lock.json"), `{"packages":{"":{}}}`)
					}
					// A matching sibling is a decoy for explicit overrides: it must never
					// hide missing inputs or dependency drift in the selected checkout.
					writeSite(filepath.Join(root, "build", "mmm"), "1.0.0")
					write(filepath.Join(root, "build", "extension", "package-lock.json"), lock("fixture-extension", "1.0.0"))
					checkout := ""
					if test.explicit {
						checkout = filepath.Join(root, "mmm")
						if !test.absent {
							writeSite(checkout, test.version)
						}
						if test.relative {
							var err error
							checkout, err = filepath.Rel(sdk, checkout)
							if err != nil {
								t.Fatal(err)
							}
						}
					}
					t.Chdir(sdk)
					err = run("web", "", checkout)
					if test.absent {
						if !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("missing explicit checkout error = %v, want os.ErrNotExist", err)
						}
					} else if test.wantError == "" {
						if err != nil {
							t.Fatal(err)
						}
					} else if err == nil || !strings.Contains(err.Error(), test.wantError) {
						t.Fatalf("web check error = %v, want %q", err, test.wantError)
					}
					// The site override must not redirect the other app repositories.
					if err := run("extension", "", checkout); err != nil {
						t.Fatalf("site override changed the extension checkout: %v", err)
					}
					write(filepath.Join(sdk, "license_data.json"), "{}\n")
					if err := run("extension", "", checkout); err == nil || !strings.Contains(err.Error(), "license_data.json is out of date") {
						t.Fatalf("runtime catalog drift must fail the app license gate: %v", err)
					}
					if err := catalog.writeRuntimeFile(filepath.Join(sdk, "license_data.json")); err != nil {
						t.Fatal(err)
					}
					write(filepath.Join(root, "build", "extension", "package-lock.json"), lock("fixture-extension", "2.0.0"))
					if err := run("extension", "", checkout); err == nil || !strings.Contains(err.Error(), "missing npm-extension fixture-extension 2.0.0") {
						t.Fatalf("extension dependency drift must still fail: %v", err)
					}
				})
			}
		})
	}
}

func TestFindSdkDirs(t *testing.T) {
	for _, test := range []struct {
		name, module, suffix, subdir string
		invalid                      bool
	}{
		{name: "main", module: "module github.com/urnetwork/sdk\n"},
		{name: "main from licenses", module: "module github.com/urnetwork/sdk\n", subdir: "licenses"},
		{name: "release", module: "module github.com/urnetwork/sdk/v2026\n", suffix: "v2026"},
		{name: "future release from licenses", module: "module github.com/urnetwork/sdk/v2027\n", suffix: "v2027", subdir: "licenses"},
		{name: "versioned before fork", module: "module github.com/urnetwork/sdk/v2026\n"},
		{name: "unrelated module", module: "module example.com/sdk\n", invalid: true},
		{name: "nested build module is not root", module: "module github.com/urnetwork/sdk/js\n", invalid: true},
		{name: "version prefix alone is not root", module: "module github.com/urnetwork/sdk/v2026/js\n", invalid: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			repoDir := filepath.Join(t.TempDir(), "sdk")
			moduleDir := filepath.Join(repoDir, test.suffix)
			cwd := filepath.Join(moduleDir, test.subdir)
			if err := os.MkdirAll(cwd, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(moduleDir, "go.mod"), []byte(test.module), 0o644); err != nil {
				t.Fatal(err)
			}
			t.Chdir(cwd)
			gotModule, gotRepo, err := findSdkDirs()
			if test.invalid {
				if err == nil {
					t.Fatal("unrelated module accepted as SDK root")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if gotModule != moduleDir || gotRepo != repoDir {
				t.Fatalf("got module %s, checkout %s; want %s, %s", gotModule, gotRepo, moduleDir, repoDir)
			}
		})
	}
}

func TestGoTargetsKeepBuildModulesAtCheckoutRoot(t *testing.T) {
	oldSDK, oldRepo := sdkDir, sdkRepoDir
	t.Cleanup(func() { sdkDir, sdkRepoDir = oldSDK, oldRepo })
	for _, suffix := range []string{"", "v2026"} {
		sdkRepoDir = filepath.Join(t.TempDir(), "sdk")
		sdkDir = filepath.Join(sdkRepoDir, suffix)
		for _, target := range goTargets {
			want := filepath.Join(sdkRepoDir, target.dir)
			if target.dir == "." {
				want = sdkDir
			}
			if got := target.moduleDir(); got != want {
				t.Errorf("module %q target %q directory = %s, want %s", suffix, target.dir, got, want)
			}
		}
	}
}

// Both browser targets exclude cgo-only modules even when their caller enables cgo.
func TestBrowserLicenseTargetDoesNotInheritNativeCgo(t *testing.T) {
	oldTargets, oldSdk, oldRepo := goTargets, sdkDir, sdkRepoDir
	t.Cleanup(func() { goTargets, sdkDir, sdkRepoDir = oldTargets, oldSdk, oldRepo })
	var browserTargets []goTarget
	for _, target := range goTargets {
		if target.dir == "js" {
			browserTargets = append(browserTargets, target)
		}
	}
	if len(browserTargets) != 2 {
		t.Fatalf("browser license targets = %d, want 2", len(browserTargets))
	}
	goTargets = browserTargets
	sdkRepoDir = t.TempDir()
	sdkDir = sdkRepoDir
	t.Setenv("CGO_ENABLED", "1")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOENV", "off")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
	fixtureFiles := map[string]string{
		"js/go.mod": `module github.com/urnetwork/sdk/js

go 1.26

require (
	fixture.example/pure v0.0.0
	fixture.example/native v0.0.0
	fixture.example/page v0.0.0
)

replace fixture.example/pure => ../pure
replace fixture.example/native => ../native
replace fixture.example/page => ../page
`,
		"js/main.go":                     "package main\n\nimport _ \"fixture.example/pure\"\nfunc main() {}\n",
		"js/main_cgo.go":                 "//go:build cgo\n\npackage main\n\nimport _ \"fixture.example/native\"\n",
		"js/cmd/sidecarwasm/main.go":     "//go:build js && wasm && sidecar_page\n\npackage main\n\nimport _ \"fixture.example/page\"\nfunc main() {}\n",
		"js/cmd/sidecarwasm/main_cgo.go": "//go:build cgo\n\npackage main\n\nimport _ \"fixture.example/native\"\n",
		"pure/go.mod":                    "module fixture.example/pure\n\ngo 1.26\n",
		"pure/pure.go":                   "package pure\n",
		"pure/LICENSE":                   "MIT License\nPermission is hereby granted, free of charge.\n",
		"native/go.mod":                  "module fixture.example/native\n\ngo 1.26\n",
		"native/cgo.go":                  "package native\n",
		"native/LICENSE":                 "MIT License\nPermission is hereby granted, free of charge.\n",
		"page/go.mod":                    "module fixture.example/page\n\ngo 1.26\n",
		"page/page.go":                   "package page\n",
		"page/LICENSE":                   "MIT License\nPermission is hereby granted, free of charge.\n",
	}
	for name, contents := range fixtureFiles {
		path := filepath.Join(sdkRepoDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := collectGo()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		seen[entry.Name] = true
		if entry.Name == "fixture.example/pure" && strings.Join(entry.Apps, ",") != "web,extension" {
			t.Errorf("browser license apps = %v, want extension and web", entry.Apps)
		}
		if entry.Name == "fixture.example/page" && strings.Join(entry.Apps, ",") != "web" {
			t.Errorf("page Worker license apps = %v, want web", entry.Apps)
		}
	}
	if !seen["fixture.example/pure"] || !seen["fixture.example/page"] || !seen["Go standard library"] {
		t.Fatalf("browser license positive controls missing: %v", seen)
	}
	if seen["fixture.example/native"] {
		t.Fatal("browser license closure inherited the caller's cgo-only dependency")
	}
}
