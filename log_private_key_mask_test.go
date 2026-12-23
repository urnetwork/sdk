//go:build !sidecar_page

package sdk

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

const testingLogPrivateKeyBody = "c3ludGhldGljIGtleSBieXRlcywgbm90IHJlYWwhISE"

// lines as they leave one log.
func testingMaskedLogLines(t testing.TB, lines ...string) []string {
	redactor := testingLogRedactor(t)
	mask := redactor.linesOf(redactor.redactLine)
	masked := make([]string, len(lines))
	for i, line := range lines {
		masked[i] = mask(line)
	}
	return masked
}

// Between a private key's markers nothing stays, however a log holds the key.
func TestLogPrivateKeysAreMaskedOverTheirLines(t *testing.T) {
	body, mask := testingLogPrivateKeyBody, logPrivateKeyMask
	for _, c := range []struct {
		lines []string
		want  []string
	}{
		{[]string{"-----BEGIN PRIVATE KEY-----", body, body + "=", "-----END PRIVATE KEY-----", "kept 1"},
			[]string{"-----BEGIN PRIVATE KEY-----", mask, mask, "-----END PRIVATE KEY-----", "kept 1"}},
		{[]string{"PrivateKey = -----BEGIN RSA PRIVATE KEY-----\r\n", "Proc-Type: 4,ENCRYPTED\r\n", "\r\n", body + "\r\n", "-----END RSA PRIVATE KEY-----\r\n"},
			[]string{"PrivateKey = -----BEGIN RSA PRIVATE KEY-----\r\n", mask + "\r\n", "\r\n", mask + "\r\n", "-----END RSA PRIVATE KEY-----\r\n"}},
		{[]string{"-----BEGIN PGP PRIVATE KEY BLOCK-----", body, "-----END PGP PRIVATE KEY BLOCK-----"},
			[]string{"-----BEGIN PGP PRIVATE KEY BLOCK-----", mask, "-----END PGP PRIVATE KEY BLOCK-----"}},
		// logcat's lines, whose own beginnings go with the key's
		{[]string{"12-23 12:00:00.000 D Tag: -----BEGIN EC PRIVATE KEY-----", "12-23 12:00:00.000 D Tag: " + body, "12-23 12:00:00.000 D Tag: -----END EC PRIVATE KEY-----"},
			[]string{"12-23 12:00:00.000 D Tag: -----BEGIN EC PRIVATE KEY-----", mask, mask + "-----END EC PRIVATE KEY-----"}},
		// an OpenVPN config: its certificate stays, its own keys go
		{[]string{"<cert>", "-----BEGIN CERTIFICATE-----", body, "-----END CERTIFICATE-----", "</cert>", "<tls-auth>", "-----BEGIN OpenVPN Static key V1-----", "0123456789abcdef0123456789abcdef", "-----END OpenVPN Static key V1-----", "</tls-auth>"},
			[]string{"<cert>", "-----BEGIN CERTIFICATE-----", body, "-----END CERTIFICATE-----", "</cert>", "<tls-auth>", "-----BEGIN OpenVPN Static key V1-----", mask, "-----END OpenVPN Static key V1-----", "</tls-auth>"}},
		// one line, with its line ends escaped or gone
		{[]string{`config -----BEGIN PRIVATE KEY-----\n` + body + `\n-----END PRIVATE KEY-----\n kept`, "kept 2"},
			[]string{"config -----BEGIN PRIVATE KEY-----" + mask + `-----END PRIVATE KEY-----\n kept`, "kept 2"}},
		{[]string{"-----BEGIN PRIVATE KEY-----" + body, body + "-----END PRIVATE KEY----- -----BEGIN PRIVATE KEY-----", body, "-----END PRIVATE KEY-----", "kept 3"},
			[]string{"-----BEGIN PRIVATE KEY-----" + mask, mask + "-----END PRIVATE KEY----- -----BEGIN PRIVATE KEY-----", mask, "-----END PRIVATE KEY-----", "kept 3"}},
		// no private key
		{[]string{"-----BEGIN ", "-----BEGIN PUBLIC KEY-----", body, "-----END PUBLIC KEY-----", "-----END PRIVATE KEY-----", "a PRIVATE KEY", "-----BEGIN PRIVATE KEY"},
			[]string{"-----BEGIN ", "-----BEGIN PUBLIC KEY-----", body, "-----END PUBLIC KEY-----", "-----END PRIVATE KEY-----", "a PRIVATE KEY", "-----BEGIN PRIVATE KEY"}},
	} {
		masked := testingMaskedLogLines(t, c.lines...)
		for i := range masked {
			if masked[i] != c.want[i] {
				t.Errorf("%q line %d\nbecame %q\nwant   %q", c.lines[0], i, masked[i], c.want[i])
			}
		}
		again := testingMaskedLogLines(t, masked...)
		for i := range again {
			if again[i] != masked[i] {
				t.Errorf("%q masked again %q", masked[i], again[i])
			}
		}
	}
}

// A key that was cut off takes its hundred lines and no more, and none of the next
// log's.
func TestLogPrivateKeyWithoutItsEndStopsAfterItsLines(t *testing.T) {
	lines := []string{"-----BEGIN PRIVATE KEY-----"}
	for range logPrivateKeyMaxLineCount {
		lines = append(lines, testingLogPrivateKeyBody)
	}
	lines = append(lines, "kept 1", "kept 2")
	masked := testingMaskedLogLines(t, lines...)
	if text := strings.Join(masked, "\n"); strings.Contains(text, testingLogPrivateKeyBody) || !strings.HasSuffix(text, logPrivateKeyMask+"\nkept 1\nkept 2") {
		t.Errorf("%q", text)
	}
	redactor := testingLogRedactor(t)
	redactor.linesOf(redactor.redactLine)("-----BEGIN PRIVATE KEY-----")
	if line := redactor.linesOf(redactor.redactLine)("kept"); line != "kept" {
		t.Errorf("the next log's line became %q", line)
	}
}

// Read once, a line of nothing but markers takes a moment.
func TestLogPrivateKeyMarkersCostOnePass(t *testing.T) {
	for _, part := range []string{
		"-----BEGIN ", "-----END ", "-----BEGIN PRIVATE KEY-----", "-----BEGIN PRIVATE KEY----------END PRIVATE KEY-----", "-----BEGIN -----END ", "-----BEGIN a-----", "-----",
	} {
		text := strings.Repeat(part, 1024*1024/len(part))
		startTime := time.Now()
		(&logPrivateKeyLines{}).maskLine(text)
		if d := time.Since(startTime); 10*time.Second < d {
			t.Errorf("a line of %q took %s", part, d)
		}
	}
	if allocCount := testing.AllocsPerRun(100, func() {
		(&logPrivateKeyLines{}).maskLine("I1223 12:00:00.000000 1 a.go:1] a line without a key")
	}); 1 < allocCount {
		t.Errorf("a line without a key costs %v allocations", allocCount)
	}
}

// The whole of an export and an upload: a config that a platform's log holds.
func TestLogPrivateKeyInARedactedExport(t *testing.T) {
	config := fmt.Sprintf("client\n<key>\n-----BEGIN PRIVATE KEY-----\n%s\n%s\n-----END PRIVATE KEY-----\n</key>\nkept\n", testingLogPrivateKeyBody, testingLogPrivateKeyBody)
	for _, redact := range []bool{false, true} {
		options := NewExportOptions()
		options.Redact = redact
		options.IncludePlatformLogs = true
		options.AddPlatformLog("logcat.txt", config)
		content := testingExportedPlatformLog(t, options, "logcat.txt")
		want := config
		if redact {
			want = strings.ReplaceAll(config, testingLogPrivateKeyBody, logPrivateKeyMask)
		}
		if content != want {
			t.Errorf("redact %t: %q", redact, content)
		}
	}
}
