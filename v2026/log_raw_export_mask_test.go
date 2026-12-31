//go:build !sidecar_page

package sdk

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

const testingLogJwt = "eyJhbGciOiJub25lIn0.eyJuZXR3b3JrIjoic3ludGhldGljIn0.c3ludGhldGlj"

var testingLogSecretToken = regexp.MustCompile(`<(?:secret|token):[0-9a-f]{12}>`)

// The digits of a token, which are others in each export.
var testingLogMaskDigits = regexp.MustCompile(`:[0-9a-f]{12}>`)

// Every entry of a raw export loses each kind of secret and nothing else.
func TestLogSecretsOfARawExport(t *testing.T) {
	restoreTestingLogDir(t)

	// what stays: addresses, ports, ids however they are written, and the rest
	kept := "I1223 12:00:00.000000 1 c.go:1] dial tcp 203.0.113.7:443 [2001:db8::1]:8443 [192 0 2 9] client 01234567-89AB-cdef-0123-456789abcdef " +
		"alice@example.com +1 555 010 9999 0x52908400098527886E0F7030069857D2E4169EE7 pi_3SyntheticIntentAA example.com 100%\r\n\r\n\tat a.b.c(D.java:12) \x00\xff\n"
	log, want := kept, kept
	for _, line := range []struct{ format, secret string }{
		{"createWithUri https://ur.io/c?auth_code=%s&guest=1", testingLogAuthCode},
		{"ur://oauth/apple?state=synthetic&code=%s", testingLogOauthCode},
		{"BittensorProof(address=5Synthetic, signature=%s)", testingLogSignature},
		{`{"seedphrase":"%s"}`, testingLogSeedphrase},
		{"password: %s", "hunter2"},
		{"PrivateKey = %s", testingLogWgKey},
		{"stripe refused %s today", testingLogStripe},
		{"join https://ur.io/c#%s", testingLogInvite},
		{"header %s", testingLogApiKey},
		{"proxy socks5://alice:%s@10.0.0.1:1080 up", "hunter2pass"},
		{"proxy https://%s.proxy.example:443", strings.ToLower(testingLogProxyId)},
		{"Authorization: Bearer %s", "opaque-Token.1"},
		{"Cookie: session=%s; Path=/", "s3cr3t"},
		{"Authorization: Bearer %s", testingLogJwt},
		{`{"by_jwt":"%s","client_id":"01234567-89AB-cdef-0123-456789abcdef"}`, testingLogJwt},
		{"mail to %s@example.com from 203.0.113.7:443", testingLogJwt},
	} {
		log += fmt.Sprintf(line.format, line.secret) + "\r\n"
		want += fmt.Sprintf(line.format, "*") + "\r\n"
	}
	key := "-----BEGIN PRIVATE KEY-----\n%[1]s\n%[1]s\n-----END PRIVATE KEY-----\n"
	log += fmt.Sprintf(key, testingLogPrivateKeyBody) + "the last line has no end"
	want += fmt.Sprintf(key, connect.LogPrivateKeyMask) + "the last line has no end"

	dir := t.TempDir()
	logName := "urnetwork.host.user.log.INFO.20261223-120000.4242"
	for _, name := range []string{logName, exitDiagnosticsFileName} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(log), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := SetLogDir(dir); err != nil {
		t.Fatal(err)
	}

	for _, selected := range []bool{false, true} {
		options := NewExportOptions()
		options.IncludeManifest = true
		options.SetManifestJson(fmt.Sprintf(`{"client_id":"01234567-89AB-cdef-0123-456789abcdef","note":"by_jwt=%s"}`, testingLogJwt))
		options.IncludePlatformLogs = true
		options.AddPlatformLog("logcat.txt", log)
		options.MissingSourceReason("extension", log)
		if selected {
			options.SelectedNames.Add(logName)
			options.SelectedNames.Add(exitDiagnosticsFileName)
		}
		path := filepath.Join(t.TempDir(), "raw.zip")
		if _, err := ExportDiagnosticBundle(path, options); err != nil {
			t.Fatal(err)
		}
		reader, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		names := map[string]bool{}
		for _, file := range reader.File {
			names[filepath.Base(file.Name)] = true
			content := testingLogSecretToken.ReplaceAllString(readZipEntry(t, path, file.Name), "*")
			for _, secret := range []string{testingLogAuthCode, testingLogOauthCode, testingLogSignature, testingLogSeedphrase, "hunter2", testingLogWgKey, testingLogStripe, testingLogInvite, testingLogApiKey, strings.ToLower(testingLogProxyId), "opaque-Token.1", "s3cr3t", "eyJ", testingLogPrivateKeyBody} {
				if strings.Contains(content, secret) {
					t.Errorf("%s has %s", file.Name, secret)
				}
			}
			switch filepath.Base(file.Name) {
			case "manifest.json":
				if !strings.Contains(content, `"client_id":"01234567-89AB-cdef-0123-456789abcdef"`) || !strings.Contains(content, `"note":"by_jwt=*"`) {
					t.Errorf("the manifest: %q", content)
				}
			case "README.txt":
				if !strings.Contains(content, "Mode: RAW. Sign-in tokens and codes, passwords, private keys, wallet\n") || !strings.Contains(content, "addresses, ports and ids included") || !strings.Contains(content, want) {
					t.Errorf("the README: %q", content)
				}
			case logName, exitDiagnosticsFileName, "logcat.txt":
				if content != want {
					t.Errorf("%s is\n%q, want\n%q", file.Name, content, want)
				}
			}
		}
		for _, name := range []string{logName, exitDiagnosticsFileName, "logcat.txt", "manifest.json", "README.txt"} {
			if !names[name] {
				t.Errorf("no %s in the export", name)
			}
		}
	}
}

// A bounded file whose carried section starts inside a private key: in a raw export
// the key's rest goes as in the others.
func TestLogPrivateKeyCutInARawExport(t *testing.T) {
	restoreTestingLogDir(t)

	specialFile, _ := logSpecialFileOf(windowsServiceGoCrashFileName)
	rest := testingLogPrivateKeyBody + "\n" + testingLogPrivateKeyBody + "\n-----END PRIVATE KEY-----\n"
	filler := "fatal error: synthetic\n"
	after := strings.Repeat(filler, (int(specialFile.MaxByteCount)-len(rest))/len(filler))
	// the section starts in the key's second line, and so on its third
	log := "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat(testingLogPrivateKeyBody+"\n", 2) + rest + after
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, windowsServiceGoCrashFileName), []byte(log), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SetLogDir(dir); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "raw.zip")
	if _, err := ExportDiagnosticBundle(path, NewExportOptions()); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	for _, file := range reader.File {
		if filepath.Base(file.Name) != windowsServiceGoCrashFileName {
			continue
		}
		content := readZipEntry(t, path, file.Name)
		if want := strings.Repeat(connect.LogPrivateKeyMask+"\n", 2) + "-----END PRIVATE KEY-----\n" + after; content != want {
			t.Errorf("it starts %q, %d bytes, want %q, %d bytes", content[:min(len(content), 160)], len(content), want[:160], len(want))
		}
		return
	}
	t.Error("the export left the file out")
}

// Counts what is read of a log.
type testingCountedLog struct {
	log       io.Reader
	byteCount int64
}

func (self *testingCountedLog) Read(p []byte) (int, error) {
	n, err := self.log.Read(p)
	self.byteCount += int64(n)
	return n, err
}

// A large log goes through a line at a time: never more than the scanner's buffer of
// it is held, and its bytes stay the same.
func TestLogSecretsOfARawExportAreStreamed(t *testing.T) {
	const line = "I1223 12:00:00.000000 1 transfer.go:1234] send window 128 to 203.0.113.7:443\n"
	const lineCount = 400000
	log := &testingCountedLog{log: io.LimitReader(&testingRepeatedLine{line: line}, int64(len(line)*lineCount))}
	masked := testingLogRedactor(t).withoutSecrets(log)
	p := make([]byte, 1000)
	readByteCount, heldByteCount := int64(0), int64(0)
	for {
		n, err := masked.Read(p)
		if want := line[readByteCount%int64(len(line)):]; !strings.HasPrefix(want, string(p[:n])) {
			t.Fatalf("at %d it has %q, want %q", readByteCount, p[:n], want)
		}
		readByteCount += int64(n)
		heldByteCount = max(heldByteCount, log.byteCount-readByteCount)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if readByteCount != int64(len(line)*lineCount) {
		t.Errorf("%d bytes of %d", readByteCount, len(line)*lineCount)
	}
	if 64*1024 < heldByteCount {
		t.Errorf("%d bytes of the log were held", heldByteCount)
	}
}

type testingRepeatedLine struct {
	line   string
	offset int
}

func (self *testingRepeatedLine) Read(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		copied := copy(p[n:], self.line[self.offset:])
		n += copied
		self.offset = (self.offset + copied) % len(self.line)
	}
	return n, nil
}

// Of a line's JWTs none leaves a part, also where one begins another, and a line of
// nothing but them takes a moment.
func TestLogSecretsOfARawExportFindEveryJwt(t *testing.T) {
	redactor := testingLogRedactor(t)
	header := "eyJhbGciOiJub25lIn0.eyJuZXR3b3JrIjoic3ludGhldGljIn0"
	line := header + " " + testingLogJwt + ", " + header + "@example.com/" + testingLogJwt + " x" + testingLogJwt
	if masked := testingLogSecretToken.ReplaceAllString(redactor.maskLineSecrets(line), "*"); masked != "* *, *@example.com/* x*" {
		t.Errorf("%q", masked)
	}
	// the same token as in the redacted export
	if raw, redacted := redactor.maskLineSecrets("a "+testingLogJwt), redactor.redactLine("a "+testingLogJwt); raw != redacted {
		t.Errorf("%q, redacted %q", raw, redacted)
	}
	many := &strings.Builder{}
	for i := range 100000 {
		fmt.Fprintf(many, "eyJ%016d.sig ", i)
	}
	start := time.Now()
	if masked := redactor.maskLineSecrets(many.String()); strings.Contains(masked, "eyJ") {
		t.Error("a JWT stays in a long line")
	}
	if took := time.Since(start); 20*time.Second < took {
		t.Errorf("a line of %d bytes took %s", many.Len(), took)
	}
}

// The secret in a self-run server's address is masked in every way out, and the
// rest of a raw export's address stays.
func TestNetworkSpaceSecretsAreMaskedInEveryExport(t *testing.T) {
	registerLogSecretLiteralsOfUrls("SyntheticEnvSecret1", "https://api.synthetic.example/SyntheticEnvSecret1", "wss://synthetic-user:SyntheticUrlSecret2@connect.synthetic.example/x")
	redactor := testingLogRedactor(t)
	line := `Get "https://api.synthetic.example/SyntheticEnvSecret1/hello": EOF, then SyntheticUrlSecret2`
	for name, mask := range map[string]func(string) string{"export": redactor.redactLine, "raw export": redactor.maskLineSecrets, "upload": redactor.maskLogLine} {
		if masked := mask(line); strings.Contains(masked, "SyntheticEnvSecret1") || strings.Contains(masked, "SyntheticUrlSecret2") || strings.Count(masked, "<env-secret>") != 2 {
			t.Errorf("%s: %q", name, masked)
		}
	}
	if masked, want := redactor.maskLineSecrets(line), `Get "https://api.synthetic.example/<env-secret>/hello": EOF, then <env-secret>`; masked != want {
		t.Errorf("%q, want %q", masked, want)
	}
}
