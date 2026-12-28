package fillkit

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The extension has little memory, so this library brings along nothing of ours but the rules of filling: no Sidecar, no
// connect, no protobuf.
func TestTheExtensionCarriesNothingElseOfOurs(t *testing.T) {
	output, err := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	allowed := []string{
		"github.com/urnetwork/sdk/fillkit", "github.com/urnetwork/sidecar/fill", "golang.org/x/net/idna", "golang.org/x/net/publicsuffix",
	}
	for _, path := range strings.Fields(string(output)) {
		if !slices.Contains(allowed, path) && !strings.HasPrefix(path, "golang.org/x/text/") {
			t.Errorf("%s is linked into the AutoFill extension", path)
		}
	}
}
