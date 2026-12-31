//go:build !sidecar_page

package sdk

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

const testingLogPrivateKeyBody = "c3ludGhldGljIGtleSBieXRlcywgbm90IHJlYWwhISE"

// A log's carried section that starts inside a private key: what is left of the key
// goes, and base64 that no key's end follows stays.
func TestLogPrivateKeyCutByItsSectionIsMasked(t *testing.T) {
	body := testingLogPrivateKeyBody + "/+0123456789ABCDEFGHIJK\n"
	mask := connect.LogPrivateKeyMask + "\n"
	redactor := testingLogRedactor(t)
	lines := redactor.linesOf(redactor.redactLine)
	for _, c := range []struct {
		section string
		want    string
	}{
		{body + body + "c2hvcnQ=\n-----END RSA PRIVATE KEY-----\nkept 1\n", mask + mask + mask + "-----END RSA PRIVATE KEY-----\nkept 1\n"},
		{body + "\n=ab12\n-----END PGP PRIVATE KEY BLOCK-----\nkept 2\n", mask + "\n" + mask + "-----END PGP PRIVATE KEY BLOCK-----\nkept 2\n"},
		{strings.TrimSpace(body) + "-----END PRIVATE KEY-----\n" + body, connect.LogPrivateKeyMask + "-----END PRIVATE KEY-----\n" + body},
		{body + "-----END PRIVATE KEY-----", mask + "-----END PRIVATE KEY-----"},
		{"-----END PRIVATE KEY-----\nkept 3\n", "-----END PRIVATE KEY-----\nkept 3\n"},
		// no key's rest
		{body + body, body + body},
		{body + "kept 4\n-----END PRIVATE KEY-----\n", body + "kept 4\n-----END PRIVATE KEY-----\n"},
		{body + "-----END CERTIFICATE-----\nkept 5\n", body + "-----END CERTIFICATE-----\nkept 5\n"},
		{body + "-----END PRIVATE KEY", body + "-----END PRIVATE KEY"},
		{"", ""},
	} {
		before := "-----BEGIN PRIVATE KEY-----\nthe line that the section starts in\n"
		content := before + c.section
		for _, redact := range []bool{false, true} {
			sectionRedactor, want := (*logRedactor)(nil), c.section
			if redact {
				sectionRedactor, want = redactor, c.want
			}
			section, err := logSpecialFileSection(strings.NewReader(content), int64(len(content)), int64(len(c.section)+4), sectionRedactor)
			if err != nil {
				t.Fatal(err)
			}
			carried, err := io.ReadAll(section)
			if err != nil {
				t.Fatal(err)
			}
			if string(carried) != want {
				t.Errorf("redact %t: %q became %q, want %q", redact, c.section, carried, want)
			}
			// the section's lines go through the log's masks after it
			if redact {
				masked := &strings.Builder{}
				for _, line := range strings.SplitAfter(string(carried), "\n") {
					masked.WriteString(lines(line))
				}
				if masked.String() != want {
					t.Errorf("masked, %q became %q, want %q", c.section, masked, want)
				}
			}
		}
	}
}

// The whole of an export and an upload: a config that a platform's log holds.
func TestLogPrivateKeyInAnExport(t *testing.T) {
	config := fmt.Sprintf("client\n<key>\n-----BEGIN PRIVATE KEY-----\n%s\n%s\n-----END PRIVATE KEY-----\n</key>\nkept\n", testingLogPrivateKeyBody, testingLogPrivateKeyBody)
	want := strings.ReplaceAll(config, testingLogPrivateKeyBody, connect.LogPrivateKeyMask)
	for _, redact := range []bool{false, true} {
		options := NewExportOptions()
		options.Redact = redact
		options.IncludePlatformLogs = true
		options.AddPlatformLog("logcat.txt", config)
		options.MissingSourceReason("extension", config)
		content := testingExportedEntry(t, options, "platform/logcat.txt")
		if content != want {
			t.Errorf("redact %t: %q", redact, content)
		}
		// the README quotes why a source is missing
		if readme := testingExportedEntry(t, options, "README.txt"); !strings.Contains(readme, want) {
			t.Errorf("redact %t: %q", redact, readme)
		}
	}
}
