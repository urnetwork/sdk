package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sdk/v2026/egress/internal/fake"
)

const testKey = "urn_testkeytestkeytestkeytestkeytestkeytestkeytestkeyAB"

type stack struct {
	ca       *fake.CA
	upstream *fake.Upstream
	api      *fake.API
	origin   *fake.Origin
}

func newStack(t *testing.T) *stack {
	t.Helper()
	ca, err := fake.NewCA("tok123.proxy.test", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	upstream, err := fake.NewUpstream(ca, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(upstream.Close)
	// the api answers with the token in the proxy's host name, as the real one does
	api, err := fake.NewAPI("127.0.0.1:0", testKey, "proxy.test", upstream.Port())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(api.Close)
	origin, err := fake.NewOrigin("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(origin.Close)
	return &stack{ca: ca, upstream: upstream, api: api, origin: origin}
}

// start runs the egress in-process, *.proxy.test dialed at the fake upstream.
func (self *stack) start(t *testing.T, cfg Config) (Ready, func() error) {
	t.Helper()
	if cfg.SignIn == nil {
		cfg.SignIn = &APIKeySignIn{ApiUrl: self.api.URL(), Key: testKey}
	}
	cfg.upstreamDial = func(ctx context.Context, network string, addr string) (net.Conn, error) {
		host, _, _ := net.SplitHostPort(addr)
		if !strings.HasSuffix(host, ".proxy.test") {
			return nil, errors.New("unexpected upstream " + addr)
		}
		return (&net.Dialer{}).DialContext(ctx, network, self.upstream.Addr())
	}
	ctx, cancel := context.WithCancel(context.Background())
	readyc := make(chan Ready, 1)
	errc := make(chan error, 1)
	go func() {
		errc <- Run(ctx, cfg, self.ca.Pool(), t.Logf, func(r Ready) { readyc <- r })
	}()
	select {
	case r := <-readyc:
		var once sync.Once
		var stopErr error
		stop := func() error {
			once.Do(func() {
				cancel()
				select {
				case stopErr = <-errc:
				case <-time.After(20 * time.Second):
					stopErr = errors.New("the egress did not stop")
				}
			})
			return stopErr
		}
		t.Cleanup(func() { stop() })
		return r, stop
	case err := <-errc:
		cancel()
		t.Fatalf("the egress did not start: %v", err)
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("the egress did not start")
	}
	return Ready{}, nil
}

func localConfig() Config {
	return Config{HttpAddr: "127.0.0.1:0", SocksAddr: "127.0.0.1:0"}
}

// AGENT-24 step 1: each proxy starts on localhost, signed in with the key, and
// a request through each reaches the site through the hosted proxy.
func TestRequestsLeaveThroughTheHostedProxy(t *testing.T) {
	s := newStack(t)
	r, stop := s.start(t, localConfig())

	status, body, err := fake.HTTPGet(r.HttpAddr, "", s.origin.Addr(), "/plain")
	if err != nil || status != 200 || body != "origin ok /plain" {
		t.Fatalf("http get: %d %q %v", status, body, err)
	}
	status, body, err = fake.HTTPConnect(r.HttpAddr, "", s.origin.Addr(), "/tunnel")
	if err != nil || status != 200 || body != "origin ok /tunnel" {
		t.Fatalf("http connect: %d %q %v", status, body, err)
	}
	_, port, _ := net.SplitHostPort(s.origin.Addr())
	body, err = fake.SOCKS5Get(r.SocksAddr, "", "localhost:"+port, "/socks")
	if err != nil || body != "origin ok /socks" {
		t.Fatalf("socks5 by name: %q %v", body, err)
	}
	body, err = fake.SOCKS5Get(r.SocksAddr, "", s.origin.Addr(), "/socks-ip")
	if err != nil || body != "origin ok /socks-ip" {
		t.Fatalf("socks5 by ip: %q %v", body, err)
	}

	// the proxy was created with the key, at best available, and dialed by
	// the token in its host name
	creates := s.api.Creates()
	if len(creates) != 1 {
		t.Fatalf("creates: %v", creates)
	}
	state := creates[0]["proxy_config"].(map[string]any)["initial_device_state"].(map[string]any)
	if state["location"].(map[string]any)["connect_location_id"].(map[string]any)["best_available"] != true {
		t.Fatalf("location: %v", state)
	}
	for _, sni := range s.upstream.SNI() {
		if sni != "tok123.proxy.test" {
			t.Fatalf("sni %q", sni)
		}
	}
	// a socks5 host name is looked up at the exit, not here
	if connects := s.upstream.Connects(); !contains(connects, "localhost:"+port) {
		t.Fatalf("connects: %v", connects)
	}

	// stopping removes the hosted proxy
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if removes := s.api.Removes(); len(removes) != 1 || removes[0] != "0193f3b0-0000-7000-8000-000000000001" {
		t.Fatalf("removes: %v", removes)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestCountryAndLocationId(t *testing.T) {
	s := newStack(t)
	cfg := localConfig()
	cfg.Location = Location{CountryCode: "DE"}
	s.start(t, cfg)
	cfg = localConfig()
	cfg.Location = Location{LocationId: "0193f3b0-0000-7000-8000-00000000000a"}
	s.start(t, cfg)
	creates := s.api.Creates()
	if len(creates) != 2 {
		t.Fatalf("creates: %v", creates)
	}
	first := creates[0]["proxy_config"].(map[string]any)["initial_device_state"].(map[string]any)
	if first["country_code"] != "de" {
		t.Fatalf("country: %v", first)
	}
	second := creates[1]["proxy_config"].(map[string]any)["initial_device_state"].(map[string]any)
	if second["location"].(map[string]any)["connect_location_id"].(map[string]any)["location_id"] != "0193f3b0-0000-7000-8000-00000000000a" {
		t.Fatalf("location id: %v", second)
	}
}

// AGENT-24 step 2: neither proxy listens beyond localhost without the flag
// and a password, and nothing is created when it refuses.
func TestNoListenBeyondLocalhostWithoutFlagAndPassword(t *testing.T) {
	s := newStack(t)
	cases := []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{"http any, no flag", Config{HttpAddr: "0.0.0.0:0", SocksAddr: "127.0.0.1:0"}, false},
		{"socks any, no flag", Config{HttpAddr: "127.0.0.1:0", SocksAddr: "0.0.0.0:0"}, false},
		{"ipv6 any, no flag", Config{HttpAddr: "[::]:0"}, false},
		{"a name, no flag", Config{HttpAddr: "example.com:0"}, false},
		{"flag, no password", Config{HttpAddr: "0.0.0.0:0", ListenAny: true}, false},
		{"password, no flag", Config{HttpAddr: "0.0.0.0:0", Password: "pw"}, false},
		{"localhost name", Config{HttpAddr: "localhost:0"}, true},
		{"ipv6 loopback", Config{SocksAddr: "[::1]:0"}, true},
	}
	for _, c := range cases {
		err := checkListen(&c.cfg)
		if c.ok != (err == nil) {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !c.ok {
			c.cfg.SignIn = &APIKeySignIn{ApiUrl: s.api.URL(), Key: testKey}
			if err := Run(context.Background(), c.cfg, nil, t.Logf, nil); err == nil {
				t.Fatalf("%s: Run started", c.name)
			}
		}
	}
	if creates := s.api.Creates(); len(creates) != 0 {
		t.Fatalf("a refused start created a proxy: %v", creates)
	}
}

func TestPasswordBeyondLocalhost(t *testing.T) {
	s := newStack(t)
	cfg := Config{HttpAddr: "0.0.0.0:0", SocksAddr: "0.0.0.0:0", ListenAny: true, Password: "local-secret"}
	r, _ := s.start(t, cfg)
	_, httpPort, _ := net.SplitHostPort(r.HttpAddr)
	_, socksPort, _ := net.SplitHostPort(r.SocksAddr)
	httpAddr := "127.0.0.1:" + httpPort
	socksAddr := "127.0.0.1:" + socksPort

	if status, _, err := fake.HTTPGet(httpAddr, "", s.origin.Addr(), "/"); err != nil || status != 407 {
		t.Fatalf("no password: %d %v", status, err)
	}
	if status, _, err := fake.HTTPGet(httpAddr, "wrong", s.origin.Addr(), "/"); err != nil || status != 407 {
		t.Fatalf("wrong password: %d %v", status, err)
	}
	if status, body, err := fake.HTTPGet(httpAddr, "local-secret", s.origin.Addr(), "/a"); err != nil || status != 200 || body != "origin ok /a" {
		t.Fatalf("password: %d %q %v", status, body, err)
	}
	if status, body, err := fake.HTTPConnect(httpAddr, "local-secret", s.origin.Addr(), "/b"); err != nil || status != 200 || body != "origin ok /b" {
		t.Fatalf("connect with password: %d %q %v", status, body, err)
	}
	if refused, err := fake.SOCKS5NoAuthRefused(socksAddr); err != nil || !refused {
		t.Fatalf("socks5 without password: %v %v", refused, err)
	}
	if _, err := fake.SOCKS5Get(socksAddr, "wrong", s.origin.Addr(), "/"); err == nil {
		t.Fatal("socks5 took a wrong password")
	}
	if body, err := fake.SOCKS5Get(socksAddr, "local-secret", s.origin.Addr(), "/c"); err != nil || body != "origin ok /c" {
		t.Fatalf("socks5 with password: %q %v", body, err)
	}
	// the local password never leaves the machine
	if n := s.upstream.ProxyAuthorizations(); n != 0 {
		t.Fatalf("the hosted proxy saw Proxy-Authorization %d times", n)
	}
}

func TestRefusals(t *testing.T) {
	s := newStack(t)
	s.api.RefuseWith = "upgrade_required"
	cfg := localConfig()
	cfg.SignIn = &APIKeySignIn{ApiUrl: s.api.URL(), Key: testKey}
	err := Run(context.Background(), cfg, nil, t.Logf, nil)
	var refusal *RefusalError
	if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "upgrade_required") {
		t.Fatalf("upgrade_required: %v", err)
	}

	// a revoked or wrong key
	s.api.RefuseWith = ""
	cfg.SignIn = &APIKeySignIn{ApiUrl: s.api.URL(), Key: "urn_revoked"}
	err = Run(context.Background(), cfg, nil, t.Logf, nil)
	if !errors.As(err, &refusal) || !strings.Contains(err.Error(), "refused the key") {
		t.Fatalf("revoked key: %v", err)
	}
}

// §51.5: the key is never read from argv.
func TestKeyNeverFromArgs(t *testing.T) {
	for _, args := range [][]string{
		{"--key", "x"},
		{"--key=x"},
		{"-key=x"},
		{testKey},
		{"--country", "de", testKey},
	} {
		if code := cli(args, nil, &strings.Builder{}); code != 2 {
			t.Fatalf("%v: exit %d", args, code)
		}
	}
	if err := refuseKeyInArgs([]string{"--key-file", "/home/a/urn_key.txt"}); err != nil {
		t.Fatalf("a key file path was refused: %v", err)
	}
}

func TestReadKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	os.WriteFile(path, []byte(testKey+"\n"), 0o600)
	t.Setenv("UR_AGENT_KEY", "")
	if key, err := readKey(path, nil, nil); err != nil || key != testKey {
		t.Fatalf("file: %q %v", key, err)
	}
	t.Setenv("UR_AGENT_KEY", testKey)
	if key, err := readKey("", nil, nil); err != nil || key != testKey {
		t.Fatalf("env: %q %v", key, err)
	}
	t.Setenv("UR_AGENT_KEY", "")
	if _, err := readKey("", nil, nil); err == nil {
		t.Fatal("no key was accepted")
	}
}
