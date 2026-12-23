// SPDX-License-Identifier: MPL-2.0
package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// The egress told the user and the api "0.0.0-dev" in every version of the
// package, because only the project file took the package's version.
func TestPythonPackageGivesTheEgressItsVersion(t *testing.T) {
	for version, want := range map[string]string{
		"2026.12.22":            `VERSION = "2026.12.22"`,
		"2026.12.22-1131888770": `VERSION = "2026.12.22.dev1131888770"`,
	} {
		t.Setenv("SDK_PACKAGE_VERSION", version)
		stage := stagedProject("python", t.TempDir())
		egress := string(read(filepath.Join(stage, "src/urnetwork_egress/__init__.py")))
		if !strings.Contains(egress, "\n"+want+"\n") || strings.Contains(egress, "0.0.0-dev") {
			t.Errorf("%s: the packaged egress lacks %s", version, want)
		}
	}
}
