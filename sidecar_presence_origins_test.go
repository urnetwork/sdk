//go:build !ios_extension && !js && !ios && !android && !sidecar_http

package sdk

// The certificates that the Android app takes for its own release are the ones the verifiers take.

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar/protocol/bridge"
)

func testAndroidOrigin(t *testing.T, fingerprint string) string {
	t.Helper()
	digest, err := hex.DecodeString(strings.ReplaceAll(fingerprint, ":", ""))
	if err != nil || len(digest) != sha256.Size {
		t.Fatalf("%s is no SHA-256: %v", fingerprint, err)
	}
	return "android:apk-key-hash:" + base64.RawURLEncoding.EncodeToString(digest)
}

// What the app reads is each released certificate, derived here from its fingerprint, and nothing else; and the core
// takes exactly that from an Android build.
func TestPresenceAndroidOrigins(t *testing.T) {
	want := []string{}
	for _, fingerprint := range []string{
		// Play, the key Google signs with, and the RSA and ML-DSA ones it moves to
		"4B:B1:1E:A6:5A:B6:A6:84:D4:F0:F7:6B:A2:85:26:69:65:D6:36:2B:62:33:F8:58:A4:63:F9:03:EB:4E:B1:7C",
		"14:40:32:06:53:BE:D2:EE:65:A4:8D:84:A5:58:FA:78:DE:65:C1:12:DA:F0:BC:E8:4D:3D:75:00:1A:32:27:F9",
		"12:8F:C9:CF:48:CF:C3:38:25:5D:B7:0A:5F:8E:0D:75:99:44:DC:14:F1:77:51:24:8E:86:94:28:4A:5E:56:8B",
		// GitHub and F-Droid
		"77:78:38:77:01:94:47:C1:F1:6C:EA:6F:AF:D8:27:46:DF:57:F4:F4:82:30:4E:08:0F:9C:C6:08:CF:B2:E0:97",
		// the Solana dApp Store
		"BD:F9:03:A2:71:80:2A:E8:50:14:03:C5:AA:E2:0E:D4:A9:77:39:F7:AF:B9:A4:AD:76:56:53:25:DC:A5:14:2A",
	} {
		want = append(want, testAndroidOrigin(t, fingerprint))
	}
	read := PresenceAndroidOrigins().getAll()
	slices.Sort(want)
	got := slices.Sorted(slices.Values(read))
	if !slices.Equal(got, want) {
		t.Fatalf("the app reads %q; want %q", got, want)
	}
	for _, origin := range read {
		if !bridge.WebAuthnOriginAllowed(origin) || !PresenceRegistrationOriginAllowed(origin) {
			t.Errorf("a verifier refuses %q", origin)
		}
	}
	// a certificate that signs no released build, such as a debug one
	debug := testAndroidOrigin(t, strings.TrimSuffix(strings.Repeat("9D:", sha256.Size), ":"))
	if slices.Contains(read, debug) || PresenceRegistrationOriginAllowed(debug) {
		t.Error("a debug certificate is taken")
	}
}
