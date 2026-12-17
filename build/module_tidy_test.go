// Check the other consumers of the dependency graph shared with the mobile and native builds.
package main

import (
	"os"
	"os/exec"
	"testing"
)

// A change in a sibling module can select new checksums without changing any requirement here.
func TestSdkAndWasmModulesRemainTidy(t *testing.T) {
	for _, dir := range []string{"..", "../js"} {
		command := exec.CommandContext(t.Context(), "go", "mod", "tidy", "-diff")
		command.Dir = dir
		command.Env = append(os.Environ(), "GOWORK=off")
		if output, err := command.CombinedOutput(); err != nil {
			t.Errorf("%s is not tidy: %v\n%s", dir, err, output)
		}
	}
}
