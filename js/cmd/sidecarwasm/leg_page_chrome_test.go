//go:build sidecar_tls_group_chrome && (darwin || linux) && !ios && !android

// Runs the sidecar_page leg's TestPageFetchesOnlyFromSitesWithAKnownAuthority (leg_page_roots_js_test.go) and
// TestPageWorkerReadsTheGroupInAPage (leg_page_js_test.go) in a page of a headless Chrome
// on loopback, where the browser's own TLS negotiates with three fake apis: one offering every group Go's TLS offers,
// X25519MLKEM768 first, one offering X25519 alone, and one that names its group without listing it in
// Access-Control-Expose-Headers. Each answers its connection's group in Sidecar-Tls-Group, as the lb does, and records
// what it was sent, which this test checks once the page reports. By hand, since it needs a Chrome: js/Makefile's
// test_go_browser runs it with the other tests of a real browser, and by itself it takes the tag and the browser:
//
//	SIDECAR_TLS_GROUP_CHROME=<chrome> go test -tags sidecar_tls_group_chrome -run TestPageWorkerReadsTheGroupInChrome .
//
// Hosts that disable unprivileged user namespaces cannot start Chrome's sandbox; the page is synthetic, served on
// loopback with every other host unresolvable and a throwaway profile, so SIDECAR_TLS_GROUP_CHROME_NO_SANDBOX=1 may
// opt out of it. GO names the go command that builds the page's program.
package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The page: it runs the program with the config the driver serves and posts back its exit and output.
const testChromePage = `<!doctype html>
<meta charset="utf-8">
<link rel="icon" href="data:,">
<title>sidecar_page TLS group</title>
<script src="/wasm_exec.js"></script>
<script>
(async () => {
  const lines = [];
  const log = console.log;
  console.log = (...args) => {
    lines.push(args.join(" "));
    log.apply(console, args);
  };
  let exitCode = -1;
  try {
    const config = await (await fetch("/config")).json();
    const go = new Go();
    go.argv = ["sidecarwasm.test", ...config.args];
    go.env = config.env;
    go.exit = (code) => {
      exitCode = code;
    };
    const {instance} = await WebAssembly.instantiateStreaming(fetch("/sidecarwasm.test.wasm"), go.importObject);
    await go.run(instance);
  } catch (error) {
    lines.push("page error: " + ((error && error.stack) || error));
  }
  await fetch("/result", {
    method: "POST",
    headers: {"Content-Type": "application/json"},
    body: JSON.stringify({exit_code: exitCode, output: lines.join("\n"), user_agent: navigator.userAgent}),
  });
})();
</script>
`

// What the page posts back.
type testChromeReading struct {
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output"`
	UserAgent string `json:"user_agent"`
}

// One request a fake api was sent.
type testChromeSent struct {
	method        string
	path          string
	authorization bool
	// the group the connection's TLS negotiated
	group string
}

// A fake api over TLS on loopback: each answer names its connection's group, exposed to the page or not.
type testChromeApi struct {
	server *httptest.Server
	expose bool

	stateLock sync.Mutex
	sent      []*testChromeSent
}

// A fake api offering groups, nil for Go's own list, which puts X25519MLKEM768 first.
func startTestChromeApi(t *testing.T, groups []tls.CurveID, expose bool) *testChromeApi {
	t.Helper()
	self := &testChromeApi{expose: expose}
	self.server = httptest.NewUnstartedServer(http.HandlerFunc(self.serve))
	self.server.TLS = &tls.Config{CurvePreferences: groups}
	self.server.StartTLS()
	t.Cleanup(self.server.Close)
	return self
}

// Answers as the lb and api do for what the page Worker sends: CORS for any origin, a preflight's headers whatever
// they name, the group, a bind's generation, and 404 for the rest.
func (self *testChromeApi) serve(w http.ResponseWriter, r *http.Request) {
	group := r.TLS.CurveID.String()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.sent = append(self.sent, &testChromeSent{
			method:        r.Method,
			path:          r.URL.Path,
			authorization: r.Header.Get("Authorization") != "",
			group:         group,
		})
	}()
	header := w.Header()
	header.Set("Access-Control-Allow-Origin", "*")
	if self.expose {
		header.Set("Access-Control-Expose-Headers", sidecarworker.TlsGroupHeader)
	}
	header.Set(sidecarworker.TlsGroupHeader, group)
	if r.Method == http.MethodOptions {
		header.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		header.Set("Access-Control-Allow-Headers", r.Header.Get("Access-Control-Request-Headers"))
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.URL.Path == "/hello" {
		header.Set("Cache-Control", "public, max-age=3600")
	}
	header.Set("Content-Type", "application/json")
	if r.Method == http.MethodPost && r.URL.Path == "/sidecar/bind" {
		w.Write([]byte(`{"generation":1}`))
		return
	}
	w.WriteHeader(http.StatusNotFound)
	w.Write([]byte(`{}`))
}

// What the api was sent, in order.
func (self *testChromeApi) sentRequests() []*testChromeSent {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]*testChromeSent{}, self.sent...)
}

// What a browser's page has of its own, in Chrome. The authorities of the web: the program's own test says it all. The
// leg's gate (the file's comment): enroll goes on with the api offering X25519MLKEM768, its first
// request the probe, carrying no token, and the bind after it; it answers update_browser with the api offering X25519
// alone and unavailable with the api hiding its group, each of which is sent the probe and nothing else.
func TestPageWorkerReadsTheGroupInChrome(t *testing.T) {
	chrome := os.Getenv("SIDECAR_TLS_GROUP_CHROME")
	if chrome == "" {
		t.Skip("set SIDECAR_TLS_GROUP_CHROME to a Chrome to run the page leg's gate in a page")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	goCommand := cmp.Or(os.Getenv("GO"), "go")
	wasmPath := filepath.Join(t.TempDir(), "sidecarwasm.test.wasm")
	build := exec.CommandContext(ctx, goCommand, "test", "-c", "-tags", "sidecar_page", "-o", wasmPath, ".")
	build.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building the sidecar_page leg's tests: %v\n%s", err, output)
	}
	goRoot, err := exec.CommandContext(ctx, goCommand, "env", "GOROOT").Output()
	if err != nil {
		t.Fatal(err)
	}
	wasmExecPath := filepath.Join(strings.TrimSpace(string(goRoot)), "lib", "wasm", "wasm_exec.js")

	current := startTestChromeApi(t, nil, true)
	older := startTestChromeApi(t, []tls.CurveID{tls.X25519}, true)
	hidden := startTestChromeApi(t, nil, false)
	config, err := json.Marshal(map[string]any{
		"args": []string{"-test.run=^(TestPageFetchesOnlyFromSitesWithAKnownAuthority|TestPageWorkerReadsTheGroupInAPage)$", "-test.v", "-test.count=1", "-test.timeout=5m"},
		"env": map[string]string{
			// the page Worker's loader's (test/sidecarwasm_harness.mjs)
			"GODEBUG":                      "gcstoptheworld=1",
			testPageTlsGroupPageCurrentEnv: current.server.URL,
			testPageTlsGroupPageOlderEnv:   older.server.URL,
			testPageTlsGroupPageHiddenEnv:  hidden.server.URL,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	received := make(chan *testChromeReading, 1)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The offline sandbox can deny sendfile after the first 512 bytes. Expose only Write for file transfers.
		fileResponse := struct{ http.ResponseWriter }{ResponseWriter: w}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write([]byte(testChromePage))
		case r.Method == http.MethodGet && r.URL.Path == "/wasm_exec.js":
			w.Header().Set("Content-Type", "text/javascript")
			http.ServeFile(fileResponse, r, wasmExecPath)
		case r.Method == http.MethodGet && r.URL.Path == "/sidecarwasm.test.wasm":
			w.Header().Set("Content-Type", "application/wasm")
			http.ServeFile(fileResponse, r, wasmPath)
		case r.Method == http.MethodGet && r.URL.Path == "/config":
			w.Header().Set("Content-Type", "application/json")
			w.Write(config)
		case r.Method == http.MethodPost && r.URL.Path == "/result":
			reading := &testChromeReading{}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(reading); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			select {
			case received <- reading:
				w.WriteHeader(http.StatusNoContent)
			default:
				http.Error(w, "a result was received already", http.StatusConflict)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer page.Close()

	// the three apis share httptest's certificate, which this profile alone takes
	spki := sha256.Sum256(current.server.Certificate().RawSubjectPublicKeyInfo)
	chromeArgs := []string{
		"--headless", "--enable-logging=stderr", "--user-data-dir=" + t.TempDir(), "--no-first-run", "--no-default-browser-check",
		"--disable-background-networking", "--disable-component-update", "--disable-crash-reporter", "--disable-sync",
		"--no-proxy-server", "--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE 127.0.0.1",
		"--ignore-certificate-errors-spki-list=" + base64.StdEncoding.EncodeToString(spki[:]),
	}
	if os.Getenv("SIDECAR_TLS_GROUP_CHROME_NO_SANDBOX") == "1" {
		chromeArgs = append(chromeArgs, "--no-sandbox")
		t.Log("Chrome's sandbox disabled by SIDECAR_TLS_GROUP_CHROME_NO_SANDBOX")
	}
	chromeArgs = append(chromeArgs, page.URL+"/")
	var browserOutput bytes.Buffer
	command := exec.CommandContext(ctx, chrome, chromeArgs...)
	command.Stdout = &browserOutput
	command.Stderr = &browserOutput
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGTERM) }
	command.WaitDelay = 10 * time.Second
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	var reading *testChromeReading
	select {
	case reading = <-received:
		cancel()
		<-done
	case err := <-done:
		t.Fatalf("Chrome exited before the page reported: %v\n%s", err, &browserOutput)
	case <-ctx.Done():
		<-done
		t.Fatalf("the page did not report: %v\n%s", ctx.Err(), &browserOutput)
	}
	t.Logf("the page's program:\n%s", reading.Output)
	for _, name := range []string{"TestPageFetchesOnlyFromSitesWithAKnownAuthority", "TestPageWorkerReadsTheGroupInAPage"} {
		if reading.ExitCode != 0 || !strings.Contains(reading.Output, "--- PASS: "+name) {
			t.Fatalf("the page's program exited %d, or %s didn't pass", reading.ExitCode, name)
		}
	}
	if !strings.Contains(reading.UserAgent, "Chrome/") {
		t.Fatalf("the page ran in %q", reading.UserAgent)
	}

	for name, api := range map[string]*testChromeApi{"offering X25519MLKEM768": current, "offering X25519 alone": older, "hiding its group": hidden} {
		summary := []string{}
		for _, request := range api.sentRequests() {
			summary = append(summary, request.method+" "+request.path+" over "+request.group)
		}
		t.Logf("the api %s was sent %s", name, strings.Join(summary, ", "))
	}
	sent := current.sentRequests()
	if len(sent) == 0 || sent[0].method != http.MethodGet || sent[0].path != "/hello" || sent[0].authorization {
		t.Fatalf("the api offering X25519MLKEM768 was sent first %+v", sent)
	}
	bound := false
	for _, request := range sent {
		if request.group != sidecarworker.TlsGroupRequired {
			t.Errorf("Chrome negotiated %s with the api offering X25519MLKEM768", request.group)
		}
		if request.method == http.MethodPost && request.path == "/sidecar/bind" && request.authorization {
			bound = true
		}
	}
	if !bound {
		t.Error("the api offering X25519MLKEM768 was sent no bind")
	}
	for name, c := range map[string]struct {
		api    *testChromeApi
		group  string
		probes int
	}{
		"offering X25519 alone": {api: older, group: "X25519", probes: 1},
		"hiding its group":      {api: hidden, group: sidecarworker.TlsGroupRequired, probes: 2},
	} {
		sent := c.api.sentRequests()
		if len(sent) != c.probes {
			t.Errorf("the api %s was sent %d requests, want %d probes", name, len(sent), c.probes)
		}
		for _, request := range sent {
			if request.method != http.MethodGet || request.path != "/hello" || request.authorization || request.group != c.group {
				t.Errorf("the api %s was sent %+v", name, request)
			}
		}
	}
}
