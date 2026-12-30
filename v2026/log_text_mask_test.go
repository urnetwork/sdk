//go:build !ios_extension && !sidecar_page

package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/logsecretlines"
)

// A text that an app saves is masked as a file of an export, over its lines too, and
// keeps the ends of its lines and every other byte.
func TestMaskLogTextMasksAnAppsOwnLog(t *testing.T) {
	text, want := "\ufeffthe first line\r\n\r\n", "\ufeffthe first line\r\n\r\n"
	for _, line := range []struct{ format, secret, mask string }{
		{"open https://ur.io/c?auth_code=%s&guest=1\r\n", testingLogAuthCode, "<secret:*>"},
		{"password: %s\n", "hunter2", "<secret:*>"},
		{"signed in as %s\r\n", "synthetic.owner@example.com", "<email>"},
		{"dial %s\n", "203.0.113.5:443", "<addr:*>"},
		{"client %s\n", "01a25961-bacb-45d7-89cc-9817ca582cac", "<id:*>"},
		{"-----BEGIN PRIVATE KEY-----\r\n%s\r\n-----END PRIVATE KEY-----\r\n", testingLogPrivateKeyBody, connect.LogPrivateKeyMask},
	} {
		text += strings.Replace(line.format, "%s", line.secret, 1)
		want += strings.Replace(line.format, "%s", line.mask, 1)
	}
	text, want = text+"the last line has no end", want+"the last line has no end"
	masked, err := MaskLogText(text)
	if err != nil {
		t.Fatal(err)
	}
	if plain := testingLogMaskDigits.ReplaceAllString(masked, ":*>"); plain != want {
		t.Errorf("%q\nwant %q", plain, want)
	}
	if again, err := MaskLogText(masked); err != nil || again != masked {
		t.Errorf("masked again %q, %v", again, err)
	}
	if empty, err := MaskLogText(""); err != nil || empty != "" {
		t.Errorf("an empty log became %q, %v", empty, err)
	}
}

// Each line that has a secret loses it.
func TestMaskLogTextMasksEachSecret(t *testing.T) {
	for _, c := range logsecretlines.WithSecret() {
		masked, err := MaskLogText(c.Line + "\n")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(masked, c.Secret) {
			t.Errorf("%q keeps the secret: %q", c.Line, masked)
		}
	}
}
