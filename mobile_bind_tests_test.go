//go:build !ios && !android && !js

package sdk

import (
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The test files of the phones' and the macOS app's binding (sdk_mobile_bind) that no build without its tag has are run
// from here: go test takes none of them. They run on this computer in a test program of their own, the binding's files and
// theirs. No list of them is kept: go names them, so a new one runs from the day it is written.
func TestTheMobileBindingsOwnTestsPass(t *testing.T) {
	filesOf := func(format string, tags string) []string {
		command := exec.CommandContext(t.Context(), "go", "list", "-find", "-tags="+tags, "-f", `{{join `+format+` "\n"}}`, ".")
		command.Stderr = os.Stderr
		output, err := command.Output()
		if err != nil {
			t.Fatalf("list the files of the build with tags %q: %v", tags, err)
		}
		return strings.Fields(string(output))
	}
	paths := filesOf(".TestGoFiles", "sdk_mobile_bind")
	everywhere := filesOf(".TestGoFiles", "")
	paths = slices.DeleteFunc(paths, func(path string) bool { return slices.Contains(everywhere, path) })
	testPattern := regexp.MustCompile(`(?m)^func (Test\w*)\(\w+ \*testing\.T\)`)
	names := []string{}
	for _, path := range paths {
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range testPattern.FindAllStringSubmatch(string(source), -1) {
			names = append(names, match[1])
		}
	}
	if len(names) == 0 {
		t.Fatal("the binding has no test of its own")
	}
	arguments := []string{"test", "-count=1", "-v", "-tags=sdk_mobile_bind", "-run=^(" + strings.Join(names, "|") + ")$"}
	arguments = slices.Concat(arguments, filesOf(".GoFiles", "sdk_mobile_bind"), filesOf(".CgoFiles", "sdk_mobile_bind"), paths)
	output, err := exec.CommandContext(t.Context(), "go", arguments...).CombinedOutput()
	if err != nil {
		t.Fatalf("the binding's tests: %v\n%s", err, output)
	}
	for _, name := range names {
		if !strings.Contains(string(output), "--- PASS: "+name+" ") {
			t.Errorf("%s did not pass:\n%s", name, output)
		}
	}
}
