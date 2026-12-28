//go:build !ios_extension && !js

package sdk

import (
	"go/ast"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Whatever the core may ask the browser's key for is named by the page's Worker: a save that it doesn't name is refused with
// nobody asked, so that the act could never be done on ur.io.
func TestPageWorkerNamesEverySaveOfTheCore(t *testing.T) {
	worker := testSidecarDeclarations(t, filepath.Join("js", "cmd", "sidecarwasm", "page_controller_presence_js.go"))["pagePresenceNames"]
	saveCount := 0
	for name, declared := range testSidecarDeclarations(t, filepath.Join("..", "sidecar", "harness_save.go")) {
		// one that isn't exported takes nobody's presence
		if !strings.HasPrefix(declared, name+" HarnessSave = ") || !strings.HasPrefix(name, "HarnessSave") {
			continue
		}
		saveCount += 1
		if !ast.IsExported(name) {
			// the core's own, which takes no presence, so no page is asked for one
			continue
		}
		if !regexp.MustCompile(`\bsidecar\.` + name + `\b`).MatchString(worker) {
			t.Errorf("the page's Worker doesn't name %s", declared)
		}
	}
	if saveCount < 20 {
		t.Fatalf("%d saves were found in the core", saveCount)
	}
}
