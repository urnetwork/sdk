//go:build !sidecar_page

package sdk

import (
	"archive/zip"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026/logsecretlines"
)

// Each way a source writes a secret, and what stays of the line: everything but the
// secret, as this export's token.
func TestLogSecretsAreMaskedWhereverTheyAreWritten(t *testing.T) {
	for _, c := range logsecretlines.WithSecret() {
		redactor := testingLogRedactor(t)
		if !strings.Contains(c.Line, c.Secret) {
			t.Fatalf("no secret in %q", c.Line)
		}
		masked := string(redactor.maskSecrets([]byte(c.Line)))
		if expected := string(redactor.tokenBytes("<secret:", []byte(c.Secret))); !strings.Contains(masked, c.Before+expected+c.After) {
			t.Errorf("%q\n  became %q", c.Line, masked)
		}
		if again := string(redactor.maskSecrets([]byte(masked))); again != masked {
			t.Errorf("%q\n  masked again %q", masked, again)
		}
		// what leaves the device
		for name, mask := range map[string]func(string) string{"export": redactor.redactLine, "raw export": redactor.maskLineSecrets, "upload": redactor.maskLogLine} {
			if out := mask(c.Line); strings.Contains(out, c.Secret) {
				t.Errorf("%s: %q keeps the secret: %q", name, c.Line, out)
			}
		}
	}
}

// A JWT keeps the token that its form gives it, under a name too, so that one
// sign-in reads as one token in a whole export.
func TestLogSecretsLeaveAJwtToItsForm(t *testing.T) {
	redactor := testingLogRedactor(t)
	jwt := "eyJhbGciOiJub25lIn0.eyJuZXR3b3JrIjoic3ludGhldGljIn0.c3ludGhldGlj"
	token := string(redactor.tokenBytes("<token:", []byte(jwt)))
	for _, line := range []string{"AuthCodeLoginResult{Jwt:%s,}", `{"by_jwt":"%s"}`, "ur://oauth/apple?id_token=%s&state=x", "a sign-in %s in a sentence"} {
		if masked, expected := redactor.redactLine(fmt.Sprintf(line, jwt)), fmt.Sprintf(line, token); masked != expected {
			t.Errorf("%q, expected %q", masked, expected)
		}
	}
	// in an encoded link its form isn't seen, and its name is
	if masked := redactor.redactLine("next=%2Fapp%3Fid_token%3D" + jwt); strings.Contains(masked, jwt[:20]) {
		t.Errorf("%q", masked)
	}
}

// A JWT behind a header's name goes through both steps of the redacted export: the
// names' leaves it, and its form's masks it. The rest of the headers are the names'.
func TestLogSecretsOfHeadersInARedactedExport(t *testing.T) {
	jwt := "eyJhbGciOiJub25lIn0.eyJuZXR3b3JrIjoic3ludGhldGljIn0.c3ludGhldGlj"
	options := NewExportOptions()
	options.Redact = true
	options.IncludePlatformLogs = true
	options.AddPlatformLog("logcat.txt", "GET /account\nAuthorization: Bearer "+jwt+"\nAuthorization: Bearer opaque-Token.1\nCookie: session="+jwt+"; theme=s3cr3t\nAccept: text/plain\n")
	content := testingExportedEntry(t, options, "platform/logcat.txt")
	for _, secret := range []string{jwt, "eyJ", "c3ludGhldGlj", "opaque-Token.1", "s3cr3t"} {
		if strings.Contains(content, secret) {
			t.Errorf("%s is in %q", secret, content)
		}
	}
	for _, kept := range []string{"GET /account\n", "\nAuthorization: Bearer <token:", "\nAuthorization: Bearer <secret:", "\nCookie: session=<token:", "; theme=<secret:", "\nAccept: text/plain\n"} {
		if !strings.Contains(content, kept) {
			t.Errorf("%q is not in %q", kept, content)
		}
	}
}

// One entry of an export.
func testingExportedEntry(t *testing.T, options *ExportOptions, name string) string {
	path := filepath.Join(t.TempDir(), "bundle.zip")
	if _, err := ExportDiagnosticBundle(path, options); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	file, err := reader.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	content, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// A line without a secret costs no allocation.
func TestLogSecretsCostNothingWhereThereIsNone(t *testing.T) {
	redactor := testingLogRedactor(t)
	for _, line := range testingMaskBenchmarkLines {
		text := []byte(line)
		if allocs := testing.AllocsPerRun(100, func() { redactor.maskSecrets(text) }); allocs != 0 {
			t.Errorf("%v allocations for %q", allocs, line)
		}
		if masked := redactor.maskSecrets(text); &masked[0] != &text[0] {
			t.Errorf("%q was copied", line)
		}
	}
}
