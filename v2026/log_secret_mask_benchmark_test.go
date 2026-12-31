//go:build !sidecar_page

package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/logsecretlines"
)

// Made-up secrets, in the forms that the sources and the services give them.
const (
	testingLogAuthCode   = logsecretlines.AuthCode
	testingLogSignature  = logsecretlines.Signature
	testingLogStripe     = logsecretlines.StripeClientSecret
	testingLogWgKey      = logsecretlines.WgKey
	testingLogProxyId    = logsecretlines.SignedProxyId
	testingLogOauthCode  = logsecretlines.OauthCode
	testingLogInvite     = logsecretlines.Invite
	testingLogApiKey     = logsecretlines.ApiKey
	testingLogSeedphrase = logsecretlines.Seedphrase
)

func testingLogRedactor(t testing.TB) *logRedactor {
	redactor, err := newLogRedactor()
	if err != nil {
		t.Fatal(err)
	}
	return redactor
}

// A device's log of 50 MB: glog lines as they are written, one in a thousand with a
// secret. The rules alone, and each mask that leaves the device with it and without it.
func BenchmarkLogSecretsLargeLog(b *testing.B) {
	secrets := []string{
		"I LoginActivity: createWithUri https://ur.io/c?auth_code=" + testingLogAuthCode + "\n",
		`body {"auth_code":"` + testingLogAuthCode + `"}` + "\n",
	}
	lines := []string{}
	for byteCount := 0; byteCount < 50*1024*1024; {
		line := testingMaskBenchmarkLines[len(lines)%len(testingMaskBenchmarkLines)]
		if len(lines)%1000 == 999 {
			line = secrets[len(lines)/1000%len(secrets)]
		}
		lines = append(lines, line)
		byteCount += len(line)
	}
	with, without := testingLogRedactor(b), testingLogRedactor(b)
	settings := defaultLogRedactorSettings()
	settings.MaskSecrets = false
	without.settings = settings
	privateKey := &connect.LogPrivateKeyScrubber{}
	exportLines, uploadLines := with.linesOf(with.redactLine), with.linesOf(with.maskLogLine)
	rawLines := with.linesOf(with.maskLineSecrets)
	for _, c := range []struct {
		name string
		mask func(line string) int
	}{
		{"secrets", func(line string) int { return len(with.maskSecrets([]byte(line))) }},
		{"private-keys", func(line string) int { return len(privateKey.ScrubLine(line)) }},
		{"export-without", func(line string) int { return len(without.redactLine(line)) }},
		{"export-with", func(line string) int { return len(exportLines(line)) }},
		{"raw-export", func(line string) int { return len(rawLines(line)) }},
		{"upload-without", func(line string) int { return len(without.maskLogLine(line)) }},
		{"upload-with", func(line string) int { return len(uploadLines(line)) }},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(50 * 1024 * 1024)
			b.ReportAllocs()
			for range b.N {
				for _, line := range lines {
					c.mask(line)
				}
			}
		})
	}
}
