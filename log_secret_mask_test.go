//go:build !sidecar_page

package sdk

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Each way a source writes a secret, the lines of released apps among them, and
// what stays of the line: everything but the secret.
func TestLogSecretsAreMaskedWhereverTheyAreWritten(t *testing.T) {
	quotedJson := func(text string, depth int) string {
		for range depth {
			quoted, _ := json.Marshal(text)
			text = string(quoted)
		}
		return text
	}
	for _, c := range []struct {
		line   string
		secret string
		// what stays before and after the secret
		before string
		after  string
	}{
		// written by the android app's sign-in screens until 2026-12-22
		{"12-20 10:11:12.131  4242  4242 I LoginActivity: createWithUri https://ur.io/c?auth_code=" + testingLogAuthCode + "&guest=1", testingLogAuthCode, "ur.io/c?auth_code=", "&guest=1"},
		{"12-20 10:11:12.131  4242  4242 I LoginActivity: forwardWalletConnectToMain ur://bittensor-sign-message?address=5Synthetic&signature=" + testingLogSignature + "&purpose=connect", testingLogSignature, "&signature=", "&purpose=connect"},
		{"12-20 10:11:12.131  4242  4242 I LoginActivity: appleOAuthLogin ur://oauth/apple?state=synthetic&code=" + testingLogOauthCode, testingLogOauthCode, "state=synthetic&code=", ""},
		{"12-20 10:11:12.131  4242  4242 E WalletCreateBundle: org.json.JSONException: Unterminated object at character 32 of {\"blockchain\":\"bittensor\",\"signature\":\"" + testingLogSignature + "\" \"x\"}", testingLogSignature, "\"blockchain\":\"bittensor\",\"signature\":\"", "\" \"x\"}"},
		{"12-20 10:11:12.131  4242  4242 I chromium: [INFO:CONSOLE(12)] \"ready\", source: https://ur.io/app/pay-sheet?cs=" + testingLogStripe + "&pk=pk_live_synthetic&plan=yearly (12)", testingLogStripe, "/app/pay-sheet?cs=", "&pk=pk_live_synthetic&plan=yearly (12)"},
		// links
		{`Get "https://api.example/x?auth_code=` + testingLogAuthCode + `": EOF`, testingLogAuthCode, "?auth_code=", `": EOF`},
		{"open https://ur.io/home?resetCode=0123456789abcdef0123456789abcdef.", "0123456789abcdef0123456789abcdef", "?resetCode=", "."},
		{"open ur://x#auth_code=" + testingLogAuthCode, testingLogAuthCode, "#auth_code=", ""},
		{"next=%2Fapp%3Fauth_code%3D" + testingLogAuthCode + "%26pay%3Dcoins", testingLogAuthCode, "%3Fauth_code%3D", "%26pay%3Dcoins"},
		{"next=%2Fapp%3Fpay%3Dcoins%26auth_code%3D" + testingLogAuthCode, testingLogAuthCode, "%26auth_code%3D", ""},
		{`{"url":"https://ur.io/c?guest=1\u0026auth_code=` + testingLogAuthCode + `"}`, testingLogAuthCode, `\u0026auth_code=`, `"}`},
		{"href=https://ur.io/c?guest=1&amp;auth_code=" + testingLogAuthCode + "&amp;pay=coins", testingLogAuthCode, "&amp;auth_code=", "&amp;pay=coins"},
		// json, and json in a json string
		{`{"auth_code":"` + testingLogAuthCode + `","uses":1}`, testingLogAuthCode, `{"auth_code":"`, `","uses":1}`},
		{`{"auth_code": "` + testingLogAuthCode + `", "uses": 1}`, testingLogAuthCode, `{"auth_code": "`, `", "uses": 1}`},
		{"body " + quotedJson(`{"verify_code":"123456","uses":1}`, 1), "123456", `\"verify_code\":\"`, `\",\"uses\":1}"`},
		{"body " + quotedJson(`{"verify_code":"123456","uses":1}`, 2), "123456", `\\\"verify_code\\\":\\\"`, `\\\",\\\"uses\\\":1}`},
		{`{"password":"a \"quoted\" word, and more","uses":1}`, `a \"quoted\" word, and more`, `{"password":"`, `","uses":1}`},
		{`{"seedphrase":"` + testingLogSeedphrase + `"}`, testingLogSeedphrase, `{"seedphrase":"`, `"}`},
		{`{"verify_code":123456,"uses":1}`, "123456", `{"verify_code":`, `,"uses":1}`},
		{`cut short {"uses":1,"client_secret":"` + testingLogStripe, testingLogStripe, `,"client_secret":"`, ""},
		// printed structs, bundles and data classes
		{"args AuthCodeLoginArgs{AuthCode:" + testingLogAuthCode + ",}", testingLogAuthCode, "{AuthCode:", ",}"},
		{"args &{AuthCode:" + testingLogAuthCode + " Uses:1}", testingLogAuthCode, "{AuthCode:", " Uses:1}"},
		{"extras Bundle[{auth_code=" + testingLogAuthCode + ", guest=1}]", testingLogAuthCode, "{auth_code=", ", guest=1}]"},
		{"proof BittensorProof(address=5Synthetic, signature=" + testingLogSignature + ")", testingLogSignature, ", signature=", ")"},
		{"args SeedphraseArgs{Seedphrase:" + testingLogSeedphrase + ",Name:x,}", testingLogSeedphrase, "{Seedphrase:", ",Name:x,}"},
		{"args &{Seedphrase:" + testingLogSeedphrase + " NetworkName:x}", testingLogSeedphrase, "{Seedphrase:", " NetworkName:x}"},
		{"token=QUJDREVGR0hJSktMTU5PUFFS0w== done", "QUJDREVGR0hJSktMTU5PUFFS0w==", "token=", " done"},
		// lines written by hand, and config files
		{"dial refused, password: hunter2", "hunter2", "password: ", ""},
		{"password = hunter2", "hunter2", "password = ", ""},
		{"password: Hunter:2pass kept", "Hunter:2pass", "password: ", " kept"},
		{"[login]Password : hunter2, retry", "hunter2", "Password : ", ", retry"},
		{"password: \"hunter2 and more\" kept", "hunter2 and more", "password: \"", "\" kept"},
		{"{ user: 'alice', password: 'hunter2' }", "hunter2", "password: '", "' }"},
		{"{'user': 'alice', 'password': 'hunter2'}", "hunter2", "'password': '", "'}"},
		{"db.password=a=b=c kept", "a=b=c", "db.password=", " kept"},
		{"mnemonic: " + testingLogSeedphrase, testingLogSeedphrase, "mnemonic: ", ""},
		{"token = " + testingLogAuthCode, testingLogAuthCode, "token = ", ""},
		{"PASSWORD\t= hunter2", "hunter2", "PASSWORD\t= ", ""},
		{"password\t:\thunter2\tkept", "hunter2", "password\t:\t", "\tkept"},
		{"passphrase: correct horse battery", "correct horse battery", "passphrase: ", ""},
		{"recovery_code: " + testingLogSeedphrase, testingLogSeedphrase, "recovery_code: ", ""},
		{`{"refresh_token":"` + testingLogAuthCode + `","expires_in":3600}`, testingLogAuthCode, `"refresh_token":"`, `","expires_in":3600}`},
		{"VaultTotp{TotpSecret:" + testingLogAuthCode + " Digits:6}", testingLogAuthCode, "TotpSecret:", " Digits:6}"},
		{"otpauth://totp/ur?secret=" + testingLogAuthCode + "&digits=6", testingLogAuthCode, "?secret=", "&digits=6"},
		{`{"secret_base32":"MFRGG"}`, "MFRGG", `"secret_base32":"`, `"}`},
		{`{"tls_crypt_v2_key":"-----BEGIN OpenVPN key-----\nc3lu\n"}`, `-----BEGIN OpenVPN key-----\nc3lu\n`, `"tls_crypt_v2_key":"`, `"}`},
		{`{"client_key":"-----BEGIN PRIVATE KEY-----\nc3lu\n"}`, `-----BEGIN PRIVATE KEY-----\nc3lu\n`, `"client_key":"`, `"}`},
		{`{"password_history":["a]b","hunter2"],"kept":[1]}`, `"a]b","hunter2"`, `"password_history":[`, `],"kept":[1]}`},
		{"{PasswordHistory:[hunter1 hunter2] Kept:[1]}", "hunter1 hunter2", "PasswordHistory:[", "] Kept:[1]}"},
		{"signature: " + testingLogSignature + ", again", testingLogSignature, "signature: ", ", again"},
		{"PrivateKey = " + testingLogWgKey, testingLogWgKey, "PrivateKey = ", ""},
		{"PresharedKey = " + testingLogWgKey + "\n", testingLogWgKey, "PresharedKey = ", "\n"},
		{"private_key=" + testingLogWgKey, testingLogWgKey, "private_key=", ""},
		{`{"config":"[Interface]\nPrivateKey = ` + testingLogWgKey + `\nAddress = 10.0.0.2"}`, testingLogWgKey, `\nPrivateKey = `, `\nAddress = 10.0.0.2"}`},
		{`{"msg":"password: \"hunter2\", again"}`, "hunter2", `password: \"`, `\", again"}`},
		// a link's login, and a hosted proxy's signed id, which is its login or its host
		{"proxy socks5://alice:hunter2pass@10.0.0.1:1080 up", "hunter2pass", "socks5://alice:", "@10.0.0.1:1080 up"},
		{"proxy socks5h://alice%40example.com:p@ss@10.0.0.1:1080", "p@ss", "socks5h://alice%40example.com:", "@10.0.0.1:1080"},
		{"proxy socks5://alice@example.com:hunter2pass@10.0.0.1:1080", "hunter2pass", "socks5://alice@example.com:", "@10.0.0.1:1080"},
		{"proxy http://alice@long-company-name.example:hunter2pass@10.0.0.1:80", "hunter2pass", "http://alice@long-company-name.example:", "@10.0.0.1:80"},
		{"redis://:hunter2pass@localhost/0", "hunter2pass", "redis://:", "@localhost/0"},
		{`{"socks_proxy_url":"socks5h:\/\/alice:hunter2pass@10.0.0.1:1080"}`, "hunter2pass", `socks5h:\/\/alice:`, `@10.0.0.1:1080"}`},
		{"next=socks5%3A%2F%2Falice%3Ahunter2pass%4010.0.0.1%3A1080", "hunter2pass", "%2F%2Falice%3A", "%4010.0.0.1%3A1080"},
		{"proxy socks5h://" + testingLogProxyId + ":x@proxy.example:1080", testingLogProxyId, "socks5h://", ":"},
		{"proxy http://" + testingLogProxyId + "@proxy.example:80", testingLogProxyId, "http://", "@proxy.example:80"},
		{"proxy https://" + strings.ToLower(testingLogProxyId) + ".proxy.example:443", strings.ToLower(testingLogProxyId), "https://", ".proxy.example:443"},
		{"open wss://proxy.example/device-rpc?proxy=" + testingLogProxyId, testingLogProxyId, "?proxy=", ""},
		// headers
		{"Authorization: Bearer opaque-Token.1", "opaque-Token.1", "Authorization: Bearer ", ""},
		{"map[Accept:[*/*] Authorization:[Bearer " + testingLogAuthCode + "]]", testingLogAuthCode, "Authorization:[Bearer ", "]]"},
		{`{"authorization":["Bearer ` + testingLogAuthCode + `"]}`, testingLogAuthCode, `["Bearer `, `"]}`},
		{"curl -H 'Authorization: Basic YWxpY2U6aHVudGVy' x", "YWxpY2U6aHVudGVy", "Basic ", "' x"},
		{"Proxy-Authorization: Basic YTpi", "YTpi", "Basic ", ""},
		{"authorization: " + testingLogAuthCode, testingLogAuthCode, "authorization: ", ""},
		{"sent Bearer " + testingLogAuthCode + " to it", testingLogAuthCode, "sent Bearer ", " to it"},
		{"sent Basic dXNlcjpwYXNz to it", "dXNlcjpwYXNz", "sent Basic ", " to it"},
		{"Cookie: theme=; session=s3cr3t", "s3cr3t", "Cookie: theme=; session=", ""},
		{"curl -H 'Cookie: session=s3cr3t' x", "s3cr3t", "Cookie: session=", "' x"},
		{"map[Accept:[*/*] Set-Cookie:[session=s3cr3t; Path=/; Max-Age=3600; HttpOnly]]", "s3cr3t", "session=", "; Path=/; Max-Age=3600; HttpOnly]]"},
		{`{"set-cookie":"session=s3cr3t; Domain=ur.example; Secure","kept":1}`, "s3cr3t", `"session=`, `; Domain=ur.example; Secure","kept":1}`},
		{`Cookie: session="s3cr3t"; theme=`, "s3cr3t", `session="`, `"; theme=`},
		{"cookie: " + testingLogAuthCode, testingLogAuthCode, "cookie: ", ""},
		{"https://store.example/drop?X-Amz-Signature=" + testingLogAuthCode + "&n=1", testingLogAuthCode, "X-Amz-Signature=", "&n=1"},
		{"X-Api-Key: " + testingLogAuthCode, testingLogAuthCode, "X-Api-Key: ", ""},
		// the ones that carry their own name
		{"stripe refused " + testingLogStripe + " today", testingLogStripe, "stripe refused ", " today"},
		{"join https://ur.io/c#" + testingLogInvite, testingLogInvite, "ur.io/c#", ""},
		{"key ur-authkey-" + testingLogInvite[len("ur-invite-"):] + "#QUJDREVGR0g= used", "ur-authkey-" + testingLogInvite[len("ur-invite-"):] + "#QUJDREVGR0g=", "key ", " used"},
		{"header " + testingLogApiKey + "\n", testingLogApiKey, "header ", "\n"},
	} {
		redactor := testingLogRedactor(t)
		if !strings.Contains(c.line, c.secret) {
			t.Fatalf("no secret in %q", c.line)
		}
		masked := string(redactor.maskSecrets([]byte(c.line)))
		if expected := string(redactor.tokenBytes("<secret:", []byte(c.secret))); !strings.Contains(masked, c.before+expected+c.after) {
			t.Errorf("%q\n  became %q", c.line, masked)
		}
		if again := string(redactor.maskSecrets([]byte(masked))); again != masked {
			t.Errorf("%q\n  masked again %q", masked, again)
		}
		// what leaves the device
		for name, mask := range map[string]func(string) string{"export": redactor.redactLine, "upload": redactor.maskLogLine} {
			if out := mask(c.line); strings.Contains(out, c.secret) {
				t.Errorf("%s: %q keeps the secret: %q", name, c.line, out)
			}
		}
	}
}

// Lines that name a code, a token or a key and have no secret, which stay as they are.
func TestLogLinesWithoutASecretStayAsTheyAre(t *testing.T) {
	redactor := testingLogRedactor(t)
	for _, line := range []string{
		"[net]http GET https://ur.io/x?page=2 = 404 status code 404",
		"rpc error: code = Unavailable desc = transport is closing",
		"rpc error: code=13 desc=internal",
		"wallet connect: error: code=4001",
		"open https://ur.io/x?code=404&error=not_found",
		"open https://ur.io/x?error_code=insufficient_balance_2&code=not_a_member",
		`{"country_code":"US","status_code":200,"error_code":"rate_limited_24h","code":"network_not_found_404"}`,
		`{"code":"sidecar_team_seat_limit_2026","message":"No seat is free"}`,
		"location CountryCode:US Code:DE country_code=CH region_code=ZH01234567890123456",
		`{"token_type":"bearer","tokens":123456789012345678,"token_id":"synthetic-0123456789","has_password":true}`,
		"invalid token: expected 3 parts, got 1234567890123456",
		"token: refresh in 300s", "token=refresh", "tokens=128000", "signature=ed25519", "signature:invalid", "secret=missing",
		"password: required", "password = expired", "Password: Missing.", "Authorization: missing", "Authorization: Bearer missing",
		"password: must have 12 characters", "password: too short", "password: can't be empty", "Authorization: Bearer token is expired",
		"{UserAuth:a Password: NetworkName:synthetic}", "password= name=synthetic", "PrivateKey = ", "mnemonic: none",
		"cookie: none set", "Cookie: missing", "Set-Cookie: session=; Path=/account/2026/12/23; Expires=Wed, 23 Dec 2026", "cookies=3 cookie_count=12",
		"password: (none)", "password: ", "passphrase: required", "recovery_code: missing", "refresh_token: expired", `{"password_history":[]}`, `{"totp":{"digits":6}}`,
		"password hunter2", "token " + testingLogAuthCode, "pin=1234", "user_code=ABCD-EFGH", "http2=on ipv6=off sha256=0 v2_key=0", "https://ur.io/x?key=network_name&auth=none",
		"authorization: denied by policy_2026_12_23", "the Basic plan, Basic authentication and a Bearer token", "signature: ed25519",
		"a hosted proxy at https://api.proxy.example:8443/x and [2001:db8::1]:1080, see https://ur.io:443/a@b",
		"postgres://alice:xxxxx@10.0.0.1/x", "https://alice@example.com/x", "mailto:alice@example.com", "git@example.com:a/b.git",
		"open https://ur.io/x?proxy=on", "at a.b.c(D.java:12) 12:00:00.123 1.2.3.4:443 = x :  = y",
		"password=true", "Password:,", "AuthCode:<nil>", `{"password":"","verify_code":null,"seedphrase":false}`,
		"no auth code for the crypto checkout: Too many requests",
		"key=0123456789abcdef0123456789abcdef idempotency_key=0123456789abcdef0123456789abcdef",
		"burn_policy_version_20261223_0123456789 return_0123456789abcdef",
		"client_secret_name keeps _secret_ apart: my_secret_word",
		"ur-invite- and ur-connect/2026.12.22 and ur-engine-0123456789abcdef",
		"transfer.go:1234] [t]send window 128 rtt 23ms backlog=0 drops=0",
		"= : ? & % %3 %3D _ u ur ur- \" \\\" \\u0026",
	} {
		if masked := string(redactor.maskSecrets([]byte(line))); masked != line {
			t.Errorf("%q\n  became %q", line, masked)
		}
	}
}

// Every name takes each of its places, however it is written.
func TestLogSecretNamesAreReadInEveryPlace(t *testing.T) {
	redactor := testingLogRedactor(t)
	for name, kind := range logSecretNameKinds() {
		if logSecretNameMaxLength < len(name) || strings.ContainsAny(name, "_-ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			t.Errorf("%s can't be looked up", name)
		}
		lines := []string{"https://ur.invalid/x?" + name + "=%s", "https://ur.invalid/x?a=1&" + strings.ToUpper(name[:1]) + name[1:] + "=%s"}
		if kind != logSecretKindLinkParameter {
			lines = append(lines, `{"`+name+`":"%s"}`, "{"+strings.ToUpper(name[:1])+name[1:]+":%s}", "("+name+"=%s)", name+": %s", "a "+name+" = %s", name+" : '%s'")
		}
		for _, line := range lines {
			if masked := string(redactor.maskSecrets(fmt.Appendf(nil, line, testingLogAuthCode))); strings.Contains(masked, testingLogAuthCode) {
				t.Errorf("%s: %s", name, masked)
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
	content := testingExportedPlatformLog(t, options, "logcat.txt")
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

// What an export writes of a platform's log.
func testingExportedPlatformLog(t *testing.T, options *ExportOptions, name string) string {
	path := filepath.Join(t.TempDir(), "bundle.zip")
	if _, err := ExportDiagnosticBundle(path, options); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	file, err := reader.Open("platform/" + name)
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

// The redacted export masks a platform's log, a log file and the README alike; the
// raw one keeps every line as it was written.
func TestLogSecretsLeaveTheRawExportAsItIs(t *testing.T) {
	line := "I LoginActivity: createWithUri https://ur.io/c?auth_code=" + testingLogAuthCode
	for _, redact := range []bool{false, true} {
		options := NewExportOptions()
		options.Redact = redact
		options.IncludePlatformLogs = true
		options.AddPlatformLog("logcat.txt", line+"\n")
		content := testingExportedPlatformLog(t, options, "logcat.txt")
		if kept := strings.Contains(content, line); kept == redact {
			t.Errorf("redact %t: %q", redact, content)
		}
	}
}

// A line without a secret costs no allocation, and a line's cost follows its
// length alone, however its names and marks are nested.
func TestLogSecretsCostOnePass(t *testing.T) {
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
	// 1 MB in one line; an export takes 4 MB. Read again from each of its marks, one of
	// these would take minutes; read once, it takes a moment.
	for _, part := range []string{
		"token=", "?code=", "&token=", "%3Fcode%3D", `"secret":"`, `\"secret\":\"`, `\\\"secret\\\":\\\"`, "_secret_", "pi_abcdefgh1_secret_", "ur-invite-", "urn_",
		"{token:", "Seedphrase:a ", "=", "\\", "\"", "%3D", "a_", "password=x,",
		"_token:", "_token:.", "_token=:", "password: ", "password : A:", "password=eyJ", "token='", `\token: \"`, "Authorization: Bearer ", "authorization:[", "Bearer ", "Basic YTpi",
		"Cookie: ", "Cookie:a=", "cookie=", "cookie:[\"", "Cookie: path=", "=\"", "password_history:", "password_history:[", "password_history:[\"", "a22", "v2_key=",
		"://a:", "://a:b@", "a:", ":\\/\\/a:", "%3A%2F%2Fa%3A", "%3A", "://abcdefghijklmnopqrstuvwxyz234567:", "%3A%2F%2Fabcdefghijklmnopqrstuvwxyz234567%3A", "a.", ".",
	} {
		text := []byte(strings.Repeat(part, 1024*1024/len(part)))
		startTime := time.Now()
		done := make(chan struct{})
		go func() {
			defer close(done)
			redactor.maskSecrets(text)
		}()
		select {
		case <-done:
			if d := time.Since(startTime); time.Second < d {
				t.Logf("a line of %q took %s", part, d)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("a line of %q was not read in 30 s", part)
		}
	}
}
