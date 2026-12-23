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
		// a key whose end is missing, and the next one in its line
		{[]string{"-----BEGIN PRIVATE KEY----- " + body + " -----BEGIN EC PRIVATE KEY-----" + body + "-----END EC PRIVATE KEY----- kept 4", "kept 5"},
			[]string{"-----BEGIN PRIVATE KEY-----" + mask + "-----BEGIN EC PRIVATE KEY-----" + mask + "-----END EC PRIVATE KEY----- kept 4", "kept 5"}},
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

// A key that begins while another one's end is missing is masked whole, wherever in
// the other one's lines it stands, and so is a block of 300 lines.
func TestLogPrivateKeyAfterAnUnfinishedOneIsMaskedWhole(t *testing.T) {
	const keyLineCount = 300
	for _, at := range []int{1, 50, 99, 100, logPrivateKeyMaxLineCount - 1, logPrivateKeyMaxLineCount, logPrivateKeyMaxLineCount + 1} {
		lines := []string{"expected -----BEGIN PRIVATE KEY-----"}
		for i := 1; i < at; i += 1 {
			lines = append(lines, "a line of the log")
		}
		lines = append(lines, "-----BEGIN PGP PRIVATE KEY BLOCK-----")
		for range keyLineCount {
			lines = append(lines, testingLogPrivateKeyBody)
		}
		lines = append(lines, "-----END PGP PRIVATE KEY BLOCK-----", "kept 1")
		masked := testingMaskedLogLines(t, lines...)
		text := strings.Join(masked, "\n")
		if strings.Contains(text, testingLogPrivateKeyBody) {
			t.Errorf("the second key at line %d: %d of its lines stay", at, strings.Count(text, testingLogPrivateKeyBody))
		}
		if !strings.HasSuffix(text, "-----BEGIN PGP PRIVATE KEY BLOCK-----\n"+strings.Repeat(logPrivateKeyMask+"\n", keyLineCount)+"-----END PGP PRIVATE KEY BLOCK-----\nkept 1") {
			t.Errorf("the second key at line %d ends %q", at, masked[len(masked)-2:])
		}
	}
}

// A key that was cut off takes its lines and no more, and none of the next log's.
func TestLogPrivateKeyWithoutItsEndStopsAfterItsLines(t *testing.T) {
	lines := []string{"-----BEGIN PRIVATE KEY-----"}
	for range logPrivateKeyMaxLineCount {
		lines = append(lines, testingLogPrivateKeyBody)
	}
	lines = append(lines, "kept 1", "kept 2")
	masked := testingMaskedLogLines(t, lines...)
	if text := strings.Join(masked, "\n"); strings.Count(text, logPrivateKeyMask) != logPrivateKeyMaxLineCount || !strings.HasSuffix(text, logPrivateKeyMask+"\nkept 1\nkept 2") {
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
		"-----BEGIN ", "-----END ", "-----BEGIN PRIVATE KEY-----", "-----BEGIN PRIVATE KEY----------END PRIVATE KEY-----", "-----BEGIN -----END ", "-----BEGIN a-----", "-----", "-", "-----BEGIN PRIVATE KEY----",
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
