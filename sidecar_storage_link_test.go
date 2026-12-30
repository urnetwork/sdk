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
		// the page's larger program, which moves this browser's storage itself
		whole bool
		// an app with a core of its own, which holds what ur's daemon does otherwise
		app bool
	}{
		{os: "android", arch: "arm64", tags: []string{"sdk_mobile_bind"}, controller: true, types: true, app: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "ios"}, controller: true, types: true, app: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "macos"}, controller: true, types: true, app: true},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "ios", "ios_extension"}},
		{os: "ios", arch: "arm64", tags: []string{"sdk_mobile_bind", "macos", "ios_extension"}},
		{os: "darwin", arch: "arm64", tags: []string{"sdk_mobile_bind"}, controller: true, types: true, app: true},
		{os: "darwin", arch: "arm64", tags: []string{"sdk_mobile_bind", "ios_extension"}},
		{os: "darwin", arch: "arm64", controller: true, types: true},
		{os: "linux", arch: "amd64", controller: true, types: true},
		{os: "windows", arch: "amd64", controller: true, types: true},
		{os: "js", arch: "wasm", types: true},
		{os: "js", arch: "wasm", tags: []string{"sidecar_page"}, types: true, page: true},
		{os: "js", arch: "wasm", tags: []string{"sidecar_page", "sidecar_page_whole"}, types: true, page: true, whole: true},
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
			case slices.Contains([]string{
				"sidecar_storage_types.go", "sidecar_storage_left.go", "sidecar_storage_notice.go",
				"sidecar_storage_move_served.go", "sidecar_storage_move_view_controller.go",
				// the account pages' answer, held to the core's by a test that needs both
				"sidecar_storage_move_account.go",
				// what the move's view controller says, without the core
				"sidecar_storage_home.go", "sidecar_storage_move_words.go", "sidecar_storage_stays.go",
			}, name):
				want = leg.types
			case slices.Contains([]string{
				"sidecar_storage_left_none.go", "sidecar_storage_move_page_js.go", "sidecar_storage_move_account_js.go",
			}, name):
				// the web app's own thread, which asks the Worker, and the account pages, which load no core
				want = leg.types && !leg.controller && !leg.page
			case name == "sidecar_storage_this_name_api.go":
				want = leg.types && !leg.page
			case slices.Contains([]string{
				"sidecar_storage_repositories_source_none.go", "sidecar_storage_enclave_view_source_none.go",
			}, name):
				// a core without git, one that only asks over https (sidecar_http): none of these builds is one
				want = false
			case name == "sidecar_storage_engines_app.go":
				want = leg.app
			case name == "sidecar_storage_move_view_source_part_js.go":
				want = leg.page && !leg.whole
			case name == "sidecar_storage_move_view_source_whole_js.go":
				want = leg.whole
			case slices.Contains([]string{"sidecar_storage_move_runner.go", "sidecar_storage_home_runner.go"}, name):
				want = leg.controller || leg.whole
			case strings.HasSuffix(name, "_js.go"):
				want = leg.page
			case slices.Contains([]string{
				"sidecar_storage_rules.go", "sidecar_storage_left_core.go", "sidecar_storage_repositories.go",
				"sidecar_storage_repositories_source.go", "sidecar_storage_restore_view_source.go", "sidecar_storage_move_core.go",
				// what of the storage waits or was left out, and the pages that a person decides it on
				"sidecar_storage_asked_page.go", "sidecar_storage_brought.go", "sidecar_storage_conflict_choices.go", "sidecar_storage_conflicts.go",
				"sidecar_storage_conflicts_source.go", "sidecar_storage_enclave_view_source.go", "sidecar_storage_kept.go",
				"sidecar_storage_kept_source.go", "sidecar_storage_pages_source.go", "sidecar_storage_this_name.go",
				// the dialog about a device that our servers name, over three of the page's screens, and the storage of a
				// device that was signed out, which the page still exports
				"sidecar_storage_other_holder.go", "sidecar_storage_other_holder_source.go", "sidecar_storage_signed_out.go",
			}, name) || strings.HasSuffix(name, "_view_controller.go"):
				want = leg.controller || leg.page
			}
			if included != want {
				t.Errorf("%s included=%t for %s/%s %v, want %t", name, included, leg.os, leg.arch, leg.tags, want)
			}
		}
	}
}
