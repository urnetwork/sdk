// Checks the import graph of each shipped mobile and desktop library.
package main

import (
	"bytes"
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The connection region picker uses a generated table. Runtime collation
// added about 1.45 MiB to every library (sdk ca8cdbc1). Only tools/regionorder
// may collate. The forwarding extension also excludes the language tables.
//
// Elsewhere sidecar needs the pinned case folding and charset decoders
// (design §11.14), and fetch parses the host's language tag. An import
// refuses two file names that a volume ignoring case would make one
// (program_import_tree.go, design §43.5), which takes the full folding:
// sidecar's other folds drop marks or join full-width letters too. The rg
// of `ur bash` names an encoding by the web's labels, as sidecar's own rg
// does (DESIGN-COMPUTE §61). Check each incoming edge so a new caller
// cannot hide behind an existing dependency.
func TestLibrariesLinkNoCollation(t *testing.T) {
	const (
		sidecar   = "github.com/urnetwork/sidecar"
		bash      = "github.com/urnetwork/sidecar/bash"
		collate   = "golang.org/x/text/collate"
		language  = "golang.org/x/text/language"
		cases     = "golang.org/x/text/cases"
		internal  = "golang.org/x/text/internal"
		htmlIndex = "golang.org/x/text/encoding/htmlindex"
		charset   = "golang.org/x/net/html/charset"
	)
	importers := map[string][]string{
		language:  {sidecar, cases, internal, htmlIndex},
		internal:  {cases},
		cases:     {sidecar},
		htmlIndex: {sidecar, bash, charset},
		charset:   {sidecar},
	}
	sidecarFiles := map[string][]string{
		language:  {"fetch_get.go"},
		cases:     {"attest_policy_production_deny.go", "evs_index_normalize.go", "git_path.go", "git_worktree.go", "harness_git_path.go", "program_import_tree.go", "program_list.go"},
		htmlIndex: {"evs_index_extract_mail.go", "rg_encoding.go"},
		charset:   {"fetch_extract.go", "fetch_extract_feed.go", "fetch_extract_html.go"},
	}
	checked := map[string]bool{}
	for _, view := range []struct {
		name     string
		dir      string
		goos     string
		goarch   string
		tags     string
		packages []string
	}{
		{name: "android", dir: "..", goos: "android", goarch: "arm64", tags: "sdk_mobile_bind", packages: []string{".", "./hotspot"}},
		{name: "ios_app", dir: "..", goos: "ios", goarch: "arm64", tags: "sdk_mobile_bind", packages: []string{"."}},
		{name: "ios_extension", dir: "..", goos: "ios", goarch: "arm64", tags: "sdk_mobile_bind,ios_extension", packages: []string{".", "./hotspot"}},
		{name: "macos_app_binding", dir: "..", goos: "darwin", goarch: "arm64", tags: "sdk_mobile_bind,ios", packages: []string{"."}},
		{name: "windows_c", dir: "../cgo", goos: "windows", goarch: "amd64", packages: []string{"."}},
		{name: "linux_c", dir: "../cgo", goos: "linux", goarch: "amd64", packages: []string{"."}},
		{name: "darwin_c", dir: "../cgo", goos: "darwin", goarch: "arm64", packages: []string{"."}},
	} {
		args := append([]string{"list", "-deps", "-tags=" + view.tags, "-json=ImportPath,Imports,Dir,GoFiles,CgoFiles"}, view.packages...)
		command := exec.CommandContext(t.Context(), "go", args...)
		command.Dir = view.dir
		command.Env = append(os.Environ(),
			"GOOS="+view.goos, "GOARCH="+view.goarch, "CGO_ENABLED=1",
			"GOEXPERIMENT=greenteagc", "GOWORK=off",
		)
		output, err := command.CombinedOutput()
		if err != nil {
			t.Errorf("%s: list the library's dependencies: %v\n%s", view.name, err, output)
			continue
		}

		hasSdk := false
		decoder := json.NewDecoder(bytes.NewReader(output))
		for decoder.More() {
			var pkg struct {
				ImportPath string
				Imports    []string
				Dir        string
				GoFiles    []string
				CgoFiles   []string
			}
			if err := decoder.Decode(&pkg); err != nil {
				t.Fatalf("%s: read the dependency graph: %v", view.name, err)
			}
			if pkg.ImportPath == "github.com/urnetwork/sdk" {
				hasSdk = true
			}
			if pkg.ImportPath == collate || strings.HasPrefix(pkg.ImportPath, collate+"/") ||
				(view.name == "ios_extension" && pkg.ImportPath == language) {
				t.Errorf("%s: the library links %s", view.name, pkg.ImportPath)
			}
			for _, path := range pkg.Imports {
				if allowed, ok := importers[path]; ok && !slices.Contains(allowed, pkg.ImportPath) {
					t.Errorf("%s: %s imports %s", view.name, pkg.ImportPath, path)
				}
			}

			// The sidecar package has many callers. Check the files selected
			// by each target, reading a shared file only once across targets.
			if pkg.ImportPath != sidecar {
				continue
			}
			for _, name := range append(pkg.GoFiles, pkg.CgoFiles...) {
				filename := filepath.Join(pkg.Dir, name)
				if checked[filename] {
					continue
				}
				checked[filename] = true
				file, err := parser.ParseFile(token.NewFileSet(), filename, nil, parser.ImportsOnly)
				if err != nil {
					t.Fatal(err)
				}
				for _, spec := range file.Imports {
					path, err := strconv.Unquote(spec.Path.Value)
					if err != nil {
						t.Fatalf("%s: %v", filename, err)
					}
					if allowed, ok := sidecarFiles[path]; ok && !slices.Contains(allowed, name) {
						t.Errorf("%s: %s imports %s", view.name, filename, path)
					}
				}
			}
		}
		if !hasSdk {
			t.Errorf("%s: the list does not contain the sdk", view.name)
		} else {
			t.Logf("checked %s", view.name)
		}
	}
}
