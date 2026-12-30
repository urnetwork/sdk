// The packet tunnel cannot afford a YAML dependency. The full Apple app
// needs three sidecar readers, independently of the static SDK notices.
package sdk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The active files and direct edges of one package in go list -deps.
type licenseRuntimePackage struct {
	Dir        string
	Name       string
	ImportPath string
	GoFiles    []string
	CgoFiles   []string
	Imports    []string
	DepOnly    bool
}

const licenseYamlPath = "gopkg.in/yaml.v3"

// Check every direct importer, including dependencies reached through an
// intermediate package. Require a complete graph for the requested leg.
func licenseRuntimeGraph(packages []licenseRuntimePackage, extension bool) (*licenseRuntimePackage, error) {
	var root *licenseRuntimePackage
	var sdk, yaml bool
	for i := range packages {
		pkg := &packages[i]
		if !pkg.DepOnly && pkg.Name == "sdk" && slices.Contains(pkg.GoFiles, "license.go") && slices.Contains(pkg.GoFiles, "exported_list.go") {
			sdk = true
		}
		if pkg.Name == "yaml" || strings.Contains(strings.ToLower(pkg.ImportPath), "yaml") {
			if extension || pkg.ImportPath != licenseYamlPath {
				return nil, fmt.Errorf("unexpected YAML dependency %s", pkg.ImportPath)
			}
			yaml = true
		}
		if slices.Contains(pkg.Imports, licenseYamlPath) {
			if extension || root != nil || pkg.ImportPath != sidecarImportModulePath {
				return nil, fmt.Errorf("unexpected YAML importer %s", pkg.ImportPath)
			}
			root = pkg
		}
	}
	if !sdk || (!extension && (!yaml || root == nil)) {
		return nil, fmt.Errorf("missing SDK reader or full app sidecar YAML boundary")
	}
	return root, nil
}

// A package-wide exception would let any new root file or helper use YAML.
// Permit only the unaliased reader inside the named top-level function.
func licenseYamlOwner(name string, data []byte, owner string) (bool, error) {
	files := token.NewFileSet()
	header, err := parser.ParseFile(files, name, data, parser.ImportsOnly)
	if err != nil {
		return false, err
	}
	importsYaml := false
	for _, spec := range header.Imports {
		path, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return false, err
		}
		if path != licenseYamlPath {
			continue
		}
		if importsYaml || owner == "" || spec.Name != nil {
			return false, fmt.Errorf("%s has an unapproved YAML import", name)
		}
		importsYaml = true
	}
	if !importsYaml {
		return false, nil
	}
	file, err := parser.ParseFile(files, name, data, parser.SkipObjectResolution)
	if err != nil {
		return false, err
	}
	used := false
	for _, decl := range file.Decls {
		function, ok := decl.(*ast.FuncDecl)
		for node := range ast.Preorder(decl) {
			id, ident := node.(*ast.Ident)
			if !ident || id.Name != "yaml" {
				continue
			}
			if !ok || function.Recv != nil || function.Name.Name != owner {
				return false, fmt.Errorf("%s uses YAML outside %s", name, owner)
			}
			used = true
		}
	}
	return used, nil
}

// Check every selected source file of the sole allowed native importer (QD-2230).
func licenseSidecarReaders(pkg *licenseRuntimePackage) error {
	owners := map[string]string{
		"harness_outcome_parse.go":  "harnessParseFile",
		"program_eval_draft_ask.go": "skillFrontMatter",
		"program_import_detect.go":  "importDeclaredSkill",
		// writes a task that the eval suite drafted as the repository's file, which templateOwnTasks reads (DESIGN-COMPUTE
		// section 60.5). The full app has the parser for the five others, and the packet tunnel compiles none of these files
		"program_template_practice.go": "templateOwnTaskText",
		"program_template_preview.go":  "templateMergeConfig",
		"program_template_teach.go":    "templateOwnTasks",
	}
	for _, name := range slices.Concat(pkg.GoFiles, pkg.CgoFiles) {
		data, err := os.ReadFile(filepath.Join(pkg.Dir, name))
		if err != nil {
			return err
		}
		used, err := licenseYamlOwner(name, data, owners[name])
		if err != nil {
			return err
		}
		if used {
			delete(owners, name)
		}
	}
	if len(owners) != 0 {
		return fmt.Errorf("unused YAML permissions %v", owners)
	}
	return nil
}

// Both SDK builds load only generated JSON for the catalog. The entire
// extension graph must remain free of YAML, including native dependencies.
func TestLicenseRuntimeDoesNotImportYAML(t *testing.T) {
	licenseReaderUnit(t)
	for _, tags := range []string{"sdk_mobile_bind", "sdk_mobile_bind,ios_extension"} {
		if !t.Run(tags, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "go", "list", "-deps", "-tags="+tags,
				"-json=Dir,Name,ImportPath,GoFiles,CgoFiles,Imports,DepOnly", ".")
			cmd.Env = append(os.Environ(), "GOOS=ios", "GOARCH=arm64", "CGO_ENABLED=1", "GOWORK=off")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("list runtime dependencies: %v\n%s", err, stderr.String())
			}
			decoder := json.NewDecoder(bytes.NewReader(out))
			var packages []licenseRuntimePackage
			for {
				var pkg licenseRuntimePackage
				if err := decoder.Decode(&pkg); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				packages = append(packages, pkg)
			}
			root, err := licenseRuntimeGraph(packages, strings.Contains(tags, "ios_extension"))
			if err != nil {
				t.Fatal(err)
			}
			if root != nil {
				if err := licenseSidecarReaders(root); err != nil {
					t.Fatal(err)
				}
			}
		}) {
			t.Logf("runtime boundary failed for %s", tags)
		}
	}
}

// Exercise both graph directions, including a helper hiding behind an
// otherwise legitimate native dependency and an extension-only import.
func TestLicenseRuntimeImporterScope(t *testing.T) {
	sdk := licenseRuntimePackage{Name: "sdk", ImportPath: "github.com/urnetwork/sdk", GoFiles: []string{"license.go", "exported_list.go"}}
	native := licenseRuntimePackage{ImportPath: sidecarImportModulePath, Imports: []string{licenseYamlPath}}
	yaml := licenseRuntimePackage{Name: "yaml", ImportPath: licenseYamlPath}
	valid := []licenseRuntimePackage{sdk, native, yaml}
	if _, err := licenseRuntimeGraph(valid, false); err != nil {
		t.Fatal(err)
	}
	if _, err := licenseRuntimeGraph(valid[:1], true); err != nil {
		t.Fatal(err)
	}
	if _, err := licenseRuntimeGraph(valid, true); err == nil {
		t.Fatal("extension admitted a native YAML importer")
	}
	if _, err := licenseRuntimeGraph([]licenseRuntimePackage{sdk, yaml}, true); err == nil {
		t.Fatal("extension admitted a YAML dependency")
	}
	sdk.Imports = []string{licenseYamlPath}
	if _, err := licenseRuntimeGraph([]licenseRuntimePackage{sdk, native, yaml}, false); err == nil {
		t.Fatal("SDK admitted a direct YAML dependency")
	}
	for _, path := range []string{sdk.ImportPath + "/notices", native.ImportPath + "/reader"} {
		sdk.Imports = []string{path}
		helper := licenseRuntimePackage{ImportPath: path, Imports: []string{licenseYamlPath}}
		if _, err := licenseRuntimeGraph([]licenseRuntimePackage{sdk, native, yaml, helper}, false); err == nil {
			t.Fatalf("admitted an extra importer %s", path)
		}
	}
}

// A file name alone cannot authorize another reader or a disguised alias.
func TestLicenseRuntimeReaderScope(t *testing.T) {
	const source = "package sidecar\nimport \"gopkg.in/yaml.v3\"\nfunc read() { _ = yaml.NewDecoder }\n"
	if used, err := licenseYamlOwner("read.go", []byte(source), "read"); !used || err != nil {
		t.Fatalf("expected the named reader: %v", err)
	}
	for _, changed := range []string{
		strings.Replace(source, "read()", "other()", 1),
		strings.Replace(strings.Replace(source, "import ", "import disguised ", 1), "yaml.NewDecoder", "disguised.NewDecoder", 1),
		strings.Replace(source, "func read", "import alt \"gopkg.in/yaml.v3\"\nvar helper = alt.Unmarshal\nfunc read", 1),
		source + "var helper = yaml.Unmarshal",
		source + "func more() { _ = yaml.Unmarshal }",
	} {
		if _, err := licenseYamlOwner("read.go", []byte(changed), "read"); err == nil {
			t.Fatalf("unscoped parser accepted in %s", changed)
		}
	}
	if _, err := licenseYamlOwner("other.go", []byte(source), ""); err == nil {
		t.Fatal("unlisted parser source accepted")
	}
}
