package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A program's module, and the module whose root registers three features and one rule.
func initsModules(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	files := map[string]string{
		"app/go.mod":  "module example.org/app\n\ngo 1.27\n\nrequire example.org/core/v7 v7.0.0\n\nreplace example.org/core/v7 => ../core\n",
		"app/main.go": "package main\n\nimport (\n\t\"fmt\"\n\n\t\"example.org/core/v7\"\n)\n\nfunc main() { fmt.Println(core.Names()) }\n",
		"core/go.mod": "module example.org/core/v7\n\ngo 1.27\n",
		"core/core.go": `package core

var features, rules []func() string

func registerFeature(feature func() string) { features = append(features, feature) }

func registerRule(rule func() string) { rules = append(rules, rule) }

func Names() string {
	names := ""
	for _, name := range append(append([]func() string{}, rules...), features...) {
		names += name() + ";"
	}
	return names
}
`,
		"core/rule_one.go": "package core\n\nfunc init() {\n\tregisterRule(ruleOne)\n}\n\nfunc ruleOne() string { return \"rule one\" }\n",
		"core/feature_two.go": `package core

func init() { registerFeature(featureTwo) }

func init() {
	// a second one
	registerFeature(func() string {
		registerRule(ruleOne)
		return "feature three"
	})
}

//go:noinline
func featureTwo() string { return "feature two" }
`,
	}
	for name, content := range files {
		writeInitsFile(t, filepath.Join(directory, filepath.FromSlash(name)), content)
	}
	t.Chdir(filepath.Join(directory, "app"))
	return directory
}

func writeInitsFile(t *testing.T, filePath string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The program runs without what the other files register, which isn't in it at all, and the sources are as they were. So
// also where the module is reached through a link, as a release's in Go's module cache is.
func TestInitsOfOtherFilesAreLeftOut(t *testing.T) {
	directory := initsModules(t)
	kept, err := parseKeptInits("example.org/core=rule_*")
	if err != nil {
		t.Fatal(err)
	}
	modulePath, sourceDirectory, err := kept.source()
	if err != nil || modulePath != "example.org/core/v7" {
		t.Fatalf("the module is %q in %q: %v", modulePath, sourceDirectory, err)
	}
	for _, linked := range []bool{false, true} {
		programPath := filepath.Join(directory, "program")
		buildDirectory, args := t.TempDir(), []string{"-o", programPath, "."}
		if linked {
			var link string
			if link, args, err = linkModule(buildDirectory, modulePath, sourceDirectory, args); err != nil {
				t.Fatal(err)
			}
			copies, err := kept.leaveOut(link, t.TempDir())
			if err != nil || len(copies) != 1 || copies["feature_two.go"] == "" {
				t.Fatalf("copies %v: %v", copies, err)
			}
			writeInitsFile(t, filepath.Join(buildDirectory, "other.json"),
				`{"Replace": {"`+filepath.ToSlash(filepath.Join(link, "feature_two.go"))+`": "`+filepath.ToSlash(copies["feature_two.go"])+`"}}`)
			args = append([]string{"-overlay", filepath.Join(buildDirectory, "other.json")}, args...)
		} else {
			var overlayPath string
			if overlayPath, args, err = kept.overlay(buildDirectory, "", args); err != nil {
				t.Fatal(err)
			}
			args = append([]string{"-overlay", overlayPath}, args...)
		}
		if output, err := exec.Command(goCommand(), append([]string{"build"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("linked %v: %v\n%s", linked, err, output)
		}
		if output, err := exec.Command(programPath).Output(); err != nil || string(output) != "rule one;\n" {
			t.Fatalf("linked %v: the program says %q, %v", linked, output, err)
		}
		symbols, err := exec.Command(goCommand(), "tool", "nm", programPath).Output()
		if err != nil || !strings.Contains(string(symbols), "core/v7.Names") || strings.Contains(string(symbols), "core/v7.featureTwo") {
			t.Fatalf("linked %v: the feature is in the program: %v", linked, err)
		}
	}
	if output, err := exec.Command(goCommand(), "run", ".").Output(); err != nil || string(output) != "rule one;feature two;feature three;\n" {
		t.Fatalf("the sources' own program says %q, %v", output, err)
	}
}

// A file that would be left out registers a rule as a kept one does, so there is no build, and the error names it.
func TestInitsNameARuleThatWouldGo(t *testing.T) {
	directory := initsModules(t)
	writeInitsFile(t, filepath.Join(directory, "core/late.go"), "package core\n\nfunc init() { registerRule(func() string { return \"late\" }) }\n")
	for patterns, wanted := range map[string]string{
		"rule_*":             "late.go registers with registerRule, as rule_one.go does",
		"rule_*,late.go":     "",
		"rule_*,l*,!late.go": "late.go registers with registerRule",
		"none_*":             "the patterns don't fit",
		"*":                  "the patterns don't fit",
		"!*":                 "",
		"!*,none_*":          "the patterns don't fit",
	} {
		kept, err := parseKeptInits("example.org/core=" + patterns)
		if err != nil {
			t.Fatal(err)
		}
		_, err = kept.leaveOut(filepath.Join(directory, "core"), t.TempDir())
		if wanted == "" && err != nil || wanted != "" && (err == nil || !strings.Contains(err.Error(), wanted)) {
			t.Errorf("%s: %v", patterns, err)
		}
	}
	for _, value := range []string{"", "example.org/core", "example.org/core=", "=rule_*", "example.org/core=[a"} {
		if _, err := parseKeptInits(value); err == nil {
			t.Errorf("%q names no module and files", value)
		}
	}
}
