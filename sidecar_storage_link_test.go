//go:build !ios_extension && !js

package sdk

// Storage()'s legs (sdk's link check, §18.5's Gate table, owner decision 197): no storage file links into the iOS
// network extension, whose VPN component runs forwarding alone; the controller and its backends build on every app leg
// but js, whose Storage() is the extension's (not built yet); the bound value types build on js too, for the
// extension's hosts' types. Read from the file names and their build lines, as each leg's compile would.

import (
	"go/build"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSidecarStorageFilesKeepToTheirLegs(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	files := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "sidecar_storage") && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			files = append(files, name)
		}
	}
	for _, expected := range []string{
		"sidecar_storage.go", "sidecar_storage_types.go", "sidecar_storage_backend.go", "sidecar_storage_migrations.go",
		"sidecar_storage_pairings.go", "sidecar_storage_folders.go", "sidecar_storage_backup.go",
	} {
		if !slices.Contains(files, expected) {
			t.Errorf("%s is missing", expected)
		}
	}
	for _, leg := range []struct {
		os   string
		arch string
		tags []string
		// the controller's files build; the types always do but on the extension
		controller bool
		types      bool
		// the web app's page, where the screens' controllers read the Worker
		page bool
	}{
		{os: "android", arch: "arm64", tags: []string{"sdk_mobile_bind"}, controller: true, types: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "ios"}, controller: true, types: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "macos"}, controller: true, types: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "ios", "ios_extension"}},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "macos", "ios_extension"}},
		{os: "darwin", arch: "arm64", controller: true, types: true},
		{os: "linux", arch: "amd64", controller: true, types: true},
		{os: "windows", arch: "amd64", controller: true, types: true},
		{os: "js", arch: "wasm", types: true},
		{os: "js", arch: "wasm", tags: []string{"sidecar_page"}, types: true, page: true},
	} {
		buildContext := build.Default
		buildContext.GOOS = leg.os
		buildContext.GOARCH = leg.arch
		buildContext.BuildTags = leg.tags
		for _, name := range files {
			included, err := buildContext.MatchFile(".", name)
			if err != nil {
				t.Fatal(err)
			}
			want := leg.controller
			switch {
			case name == "sidecar_storage_types.go":
				want = leg.types
			case strings.HasSuffix(name, "_js.go"):
				want = leg.page
			case name == "sidecar_storage_rules.go" || strings.HasSuffix(name, "_view_controller.go"):
				want = leg.controller || leg.page
			}
			if included != want {
				t.Errorf("%s included=%t for %s/%s %v, want %t", name, included, leg.os, leg.arch, leg.tags, want)
			}
		}
	}
}
