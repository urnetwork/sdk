//go:build !ios_extension && !js

package sdk

// sidecar_page_leg_test.go -- which files of this package ur.io's page Worker links (sidecar §18.10, OD-1096). The
// Worker's program has a size gate, and the device, its RPC, the Api and the other screens cost it 11.6 MB, so on the
// leg js with the tag sidecar_page this package is the sidecar's own files and the few that they are written with.
//
// A new file with no build line joins every leg, this one too. The test names it, and
//
//	go test sidecar_page_leg_test.go -args -update-page-leg
//
// writes !sidecar_page into its build line, in this directory, without building the package: run it after a merge that
// brings such files. No other leg has the tag, so no other build changes. This file therefore uses the standard library
// alone.
//
// Test files are not in the Worker's program and keep their build lines, so the leg builds and is not tested here: its
// tests are js/cmd/sidecarwasm's.

import (
	"flag"
	"go/build"
	"go/build/constraint"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var updatePageLeg = flag.Bool("update-page-leg", false, "write !sidecar_page into the build line of each file that ur.io's page Worker does not need")

// The files beside the sidecar's that the leg has.
var sidecarPageLegBase = []string{
	"api_recent_sign_in.go", // the Team's pages and mail's say when a new sign-in lifts a refusal
	"diagnostics_redact.go", // the masks of a log line, with the three log files below
	"exported_list.go",
	"exported_time.go",
	// a file that is more than plain text, on the editor's screen
	"file_document_actions.go",
	"file_document_elsewhere.go",
	"file_document_held.go",
	"file_document_shown.go",
	"file_document_view.go",
	// the editor of a file, which the page shows (sidecar_file_editor_page_js.go)
	"file_editor_buffer.go",
	"file_editor_look.go",
	"file_editor_view.go",
	"file_editor_view_controller.go",
	"file_editor_view_state.go",
	"id.go",
	"id_list.go",
	"lazy_regexp.go",
	"local_state_model_task_page.go", // the picker's last task, for as long as the page is open
	// what the page keeps of its log is masked as every log is that leaves a device (sidecar_support_device_logs_page_js.go)
	"log_line_mask.go",
	"log_private_key_mask.go",
	"log_secret_mask.go",
	"sub.go",
	"trace.go",
	"view_controller_interface.go",
}

// The sidecar's files that need what the leg does not have.
var sidecarPageLegLeaves = []string{
	"sidecar_clock_check.go",             // DeviceLocal's
	"sidecar_human_input_unavailable.go", // the device's view controllers'
	"sidecar_privacy_unavailable.go",
}

func sidecarPageLegHas(name string) bool {
	if slices.Contains(sidecarPageLegLeaves, name) {
		return false
	}
	return strings.HasPrefix(name, "sidecar_") || slices.Contains(sidecarPageLegBase, name)
}

// The package's files that the leg builds and should not.
func sidecarPageLegExtra(t *testing.T) []string {
	t.Helper()
	leg := build.Default
	leg.GOOS, leg.GOARCH, leg.CgoEnabled = "js", "wasm", false
	leg.BuildTags = []string{"sidecar_page"}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	extra := []string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || sidecarPageLegHas(name) {
			continue
		}
		built, err := leg.MatchFile(".", name)
		if err != nil {
			t.Fatal(err)
		}
		if built {
			extra = append(extra, name)
		}
	}
	return extra
}

func TestSidecarPageLeg(t *testing.T) {
	extra := sidecarPageLegExtra(t)
	if *updatePageLeg {
		for _, name := range extra {
			content, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			changed, err := sidecarOffPageLeg(string(content))
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if err := os.WriteFile(name, []byte(changed), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("%d files left the leg", len(extra))
		extra = sidecarPageLegExtra(t)
	}
	if 0 < len(extra) {
		t.Fatalf("ur.io's page Worker would link these files. Run go test sidecar_page_leg_test.go -args -update-page-leg, or add one that it needs to sidecarPageLegBase: %s", strings.Join(extra, " "))
	}
}

// The page's program holds the member's keys: what only its tests may do is in none of its files.
func TestSidecarPageLegHasNoTestHooks(t *testing.T) {
	names, err := filepath.Glob("*_testhooks.go")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(names, "sidecar_harness_page_testhooks.go") {
		t.Fatalf("the page's hook is not among %q", names)
	}
	for _, test := range []struct {
		tags []string
		hook bool
	}{
		{[]string{"sidecar_page"}, false},
		{[]string{"sidecar_page", "sidecar_testhooks"}, true},
	} {
		leg := build.Default
		leg.GOOS, leg.GOARCH, leg.CgoEnabled = "js", "wasm", false
		leg.BuildTags = test.tags
		built := []string{}
		for _, name := range names {
			matches, err := leg.MatchFile(".", name)
			if err != nil {
				t.Fatal(err)
			}
			if matches {
				built = append(built, name)
			}
		}
		if hook := slices.Contains(built, "sidecar_harness_page_testhooks.go"); hook != test.hook || !test.hook && 0 < len(built) {
			t.Fatalf("with %q the page's program has the hooks %q", test.tags, built)
		}
	}
}

// A file's content with !sidecar_page in its build line, or with that line when
// it had none.
func sidecarOffPageLeg(content string) (string, error) {
	lines := strings.SplitAfter(content, "\n")
	for i, line := range lines {
		text := strings.TrimSpace(line)
		if strings.HasPrefix(text, "package ") {
			break
		}
		if !constraint.IsGoBuild(text) {
			continue
		}
		had, err := constraint.Parse(text)
		if err != nil {
			return "", err
		}
		expression := strings.TrimSpace(strings.TrimPrefix(text, "//go:build"))
		if _, either := had.(*constraint.OrExpr); either {
			expression = "(" + expression + ")"
		}
		lines[i] = "//go:build " + expression + " && !sidecar_page\n"
		return strings.Join(lines, ""), nil
	}
	return "//go:build !sidecar_page\n\n" + content, nil
}

func TestSidecarOffPageLeg(t *testing.T) {
	for _, test := range []struct {
		name    string
		content string
		want    string
	}{
		{"no line", "package sdk\n", "//go:build !sidecar_page\n\npackage sdk\n"},
		{"a comment first", "// about\npackage sdk\n", "//go:build !sidecar_page\n\n// about\npackage sdk\n"},
		{"a line", "//go:build !ios_extension\n\npackage sdk\n", "//go:build !ios_extension && !sidecar_page\n\npackage sdk\n"},
		{"either", "//go:build ios || js\n\npackage sdk\n", "//go:build (ios || js) && !sidecar_page\n\npackage sdk\n"},
		{"a line after a comment", "// about\n\n//go:build js\n\npackage sdk\n", "// about\n\n//go:build js && !sidecar_page\n\npackage sdk\n"},
		{"the words in the code", "package sdk\n\nconst line = `\n//go:build js\n`\n", "//go:build !sidecar_page\n\npackage sdk\n\nconst line = `\n//go:build js\n`\n"},
	} {
		got, err := sidecarOffPageLeg(test.content)
		if err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if got != test.want {
			t.Fatalf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}
