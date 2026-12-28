//go:build !ios_extension

// The tests of api_network_credential_session_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of api_network_credential_session_test.go
// builds there.
package sdk

import (
	"go/build"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// Every route an Api method requests has a case in apiCredentialCases, so that
// table is the SDK's complete call map. A new API call fails here until its
// route and credential are pinned there.
func TestApiCredentialCasesCoverEverySdkRoute(t *testing.T) {
	covered := map[string]bool{}
	for _, c := range apiCredentialCases() {
		_, routePath, _ := strings.Cut(c.route, " ")
		covered[routePath] = true
	}
	routeLiteral := regexp.MustCompile(`"(?:%s)?(/[A-Za-z0-9_%./-]*[A-Za-z][A-Za-z0-9_%./-]*)(?:\?[^"]*)?"`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	routeCount := 0
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(source), "func (self *Api) ") {
			continue
		}
		// The browser's build has no call of a file it leaves out, so its
		// table has no case for one (api_no_js_cases_js_test.go).
		if runtime.GOOS == "js" {
			included, err := build.Default.MatchFile(".", file)
			if err != nil {
				t.Fatal(err)
			}
			if !included {
				continue
			}
		} else if strings.HasSuffix(file, "_js.go") {
			// A call only the browser's build has is in its table alone.
			continue
		}
		for i, line := range strings.Split(string(source), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") || !strings.Contains(line, "self.apiUrl") {
				continue
			}
			for _, match := range routeLiteral.FindAllStringSubmatch(line, -1) {
				routeCount += 1
				if !covered[match[1]] {
					t.Errorf("%s:%d: the route %s has no case in apiCredentialCases", file, i+1, match[1])
				}
			}
		}
	}
	if routeCount < 80 {
		t.Fatalf("found only %d API routes in the sdk source; the scan is broken", routeCount)
	}
}
