//go:build !ios_extension && !js

// The app fixtures share the same JSON comparison wherever their tests build,
// including the Programs fixtures on mobile.
package sdk

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

var updateAppGoldens = flag.Bool("update-app-goldens", false, "rewrite app golden JSON from SDK answers")

// Compare the SDK answer byte for byte, writing it only on an explicit update.
func checkAppGolden(t *testing.T, name string, file string, answer string) {
	t.Helper()
	if *updateAppGoldens {
		formatted, err := appGoldenIndent([]byte(answer))
		if err != nil {
			t.Fatalf("decode the %s answer: %v", name, err)
		}
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, formatted, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := appGoldenCompare(want, answer); err != nil {
		t.Errorf("%s differs from %s: %v", name, file, err)
	}
}

// answer's JSON indented two spaces with one newline after: the bytes a golden holds.
func appGoldenIndent(answer []byte) ([]byte, error) {
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, answer, "", "  "); err != nil {
		return nil, err
	}
	formatted.WriteByte('\n')
	return formatted.Bytes(), nil
}

// Whether answer, indented, is want's golden byte for byte: nil where it is, else what differs.
func appGoldenCompare(want []byte, answer string) error {
	got, err := appGoldenIndent([]byte(answer))
	if err != nil {
		return fmt.Errorf("the answer is not JSON: %w", err)
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("got\n%s\nwant\n%s", got, want)
	}
	return nil
}
