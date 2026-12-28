package sdk

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// The Java bindings carry the comments, and javac reads a backslash and a u as
// an escape there too: without four hexadecimal digits after it, no Android app
// can be built from the sdk.
func TestCommentsHoldNoBrokenJavaEscape(t *testing.T) {
	escape := regexp.MustCompile(`\\u+(.{0,4})`)
	digits := regexp.MustCompile(`^[0-9a-fA-F]{4}$`)
	names, err := filepath.Glob("*.go")
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, 0 < len(names), true)
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		connect.AssertEqual(t, err, nil)
		for i, line := range strings.Split(string(source), "\n") {
			_, comment, ok := strings.Cut(line, "//")
			if !ok {
				continue
			}
			for _, match := range escape.FindAllStringSubmatch(comment, -1) {
				if !digits.MatchString(match[1]) {
					t.Errorf("%s:%d: %q in a comment stops javac", name, i+1, match[0])
				}
			}
		}
	}
}
