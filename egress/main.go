// Command egress is URnetwork's one-line local egress for agents
// (DESIGN-COMPUTE §51.13, D-AG-20): signed in with an agent key, it starts an
// HTTP proxy and a SOCKS5 proxy on localhost whose connections leave through
// URnetwork at the key's location and under its caps.
//
//	UR_AGENT_KEY=… egress                       # HTTP on 127.0.0.1:8080, SOCKS5 on 127.0.0.1:1080
//	egress --key-file ~/.config/ur/agent-key --country de
//
// The key is read from UR_AGENT_KEY, a file or the terminal, never from the
// command line, where other users and process lists can read it (§51.5). The
// listeners stay on localhost unless --listen-any is given and a password is
// set (UR_EGRESS_PASSWORD or --password-file).
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// Version is set at release (-ldflags "-X main.Version=…").
var Version = "0.0.0-dev"

type Config struct {
	HttpAddr  string
	SocksAddr string
	ListenAny bool
	Password  string
	Location  Location
	ApiUrl    string
	CaFile    string
	SignIn    SignIn
	// tests replace the dial to the hosted proxy
	upstreamDial func(ctx context.Context, network string, addr string) (net.Conn, error)
}

// Ready reports the bound addresses once both listeners serve.
type Ready struct {
	HttpAddr  string
	SocksAddr string
}

const usageText = `egress: an HTTP and a SOCKS5 proxy on localhost, leaving through URnetwork.

The agent key is read from UR_AGENT_KEY, from --key-file (or UR_AGENT_KEY_FILE),
or from the terminal; never from the command line.

`

func main() {
	os.Exit(cli(os.Args[1:], os.Stdin, os.Stderr))
}

func cli(args []string, stdin *os.File, stderr io.Writer) int {
	if err := refuseKeyInArgs(args); err != nil {
		fmt.Fprintln(stderr, "egress:", err)
		return 2
	}
	fs := flag.NewFlagSet("egress", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, usageText)
		fs.PrintDefaults()
	}
	var cfg Config
	var keyFile, passwordFile string
	var version bool
	fs.StringVar(&cfg.HttpAddr, "http", envOr("UR_EGRESS_HTTP", "127.0.0.1:8080"), "the HTTP proxy's address (empty: no HTTP proxy)")
	fs.StringVar(&cfg.SocksAddr, "socks", envOr("UR_EGRESS_SOCKS", "127.0.0.1:1080"), "the SOCKS5 proxy's address (empty: no SOCKS5 proxy)")
	fs.BoolVar(&cfg.ListenAny, "listen-any", false, "allow addresses beyond localhost; needs a password")
	fs.StringVar(&passwordFile, "password-file", os.Getenv("UR_EGRESS_PASSWORD_FILE"), "a file holding the local password (or UR_EGRESS_PASSWORD)")
	fs.StringVar(&keyFile, "key-file", os.Getenv("UR_AGENT_KEY_FILE"), "a file holding the agent key")
	fs.StringVar(&cfg.Location.CountryCode, "country", os.Getenv("UR_EGRESS_COUNTRY"), "exit in this country, by its two-letter code")
	fs.StringVar(&cfg.Location.LocationId, "location-id", os.Getenv("UR_EGRESS_LOCATION_ID"), "exit at this location id (POST /network/find-provider-locations)")
	fs.StringVar(&cfg.ApiUrl, "api-url", envOr("UR_API_URL", "https://api.bringyour.com"), "the URnetwork api")
	fs.StringVar(&cfg.CaFile, "ca-file", os.Getenv("UR_EGRESS_CA_FILE"), "extra CA certificates (PEM) to trust for the api and the hosted proxy")
	fs.BoolVar(&version, "version", false, "print the version")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if version {
		fmt.Fprintln(stderr, "urnetwork-egress", Version)
		return 0
	}
	if 0 < fs.NArg() {
		fmt.Fprintf(stderr, "egress: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	password := os.Getenv("UR_EGRESS_PASSWORD")
	if passwordFile != "" {
		b, err := os.ReadFile(passwordFile)
		if err != nil {
			fmt.Fprintln(stderr, "egress: the password file:", err)
			return 2
		}
		password = strings.TrimSpace(string(b))
	}
	cfg.Password = password

	// check the addresses before the key is used, so a refused start creates nothing
	if err := checkListen(&cfg); err != nil {
		fmt.Fprintln(stderr, "egress:", err)
		return 2
	}

	key, err := readKey(keyFile, stdin, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "egress:", err)
		return 2
	}

	roots, err := rootPool(cfg.CaFile)
	if err != nil {
		fmt.Fprintln(stderr, "egress:", err)
		return 2
	}
	cfg.SignIn = &APIKeySignIn{ApiUrl: cfg.ApiUrl, Key: key, Client: apiClient(roots)}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logf := func(format string, a ...any) { fmt.Fprintf(stderr, "egress: "+format+"\n", a...) }
	err = Run(ctx, cfg, roots, logf, func(r Ready) {
		if r.HttpAddr != "" {
			logf("HTTP proxy on http://%s", r.HttpAddr)
		}
		if r.SocksAddr != "" {
			logf("SOCKS5 proxy on socks5h://%s", r.SocksAddr)
		}
		logf("leaving through URnetwork, %s; Ctrl-C stops and removes the hosted proxy", cfg.Location)
	})
	if err != nil {
		fmt.Fprintln(stderr, "egress:", err)
		var refusal *RefusalError
		if errors.As(err, &refusal) {
			return 3
		}
		return 1
	}
	return 0
}

func envOr(name string, fallback string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return fallback
}

// An API key is "urn_" and 52 more characters (server session/client_session.go).
var keyPattern = regexp.MustCompile(`urn_[A-Za-z0-9_-]{40,}`)

// refuseKeyInArgs refuses a key on the command line (§51.5: never argv).
func refuseKeyInArgs(args []string) error {
	for _, a := range args {
		name := strings.TrimLeft(a, "-")
		if keyPattern.MatchString(a) || name == "key" || strings.HasPrefix(name, "key=") {
			return errors.New("the agent key is never read from the command line: set UR_AGENT_KEY, use --key-file, or run in a terminal to be asked for it")
		}
	}
	return nil
}

func isLoopback(addr string) (bool, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, fmt.Errorf("%q is not host:port", addr)
	}
	if host == "localhost" {
		return true, nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		// a name other than localhost could resolve anywhere
		return false, nil
	}
	return ip.IsLoopback(), nil
}

// checkListen keeps both listeners on localhost unless --listen-any and a
// password say otherwise (AGENT-24 step 2).
func checkListen(cfg *Config) error {
	if cfg.HttpAddr == "" && cfg.SocksAddr == "" {
		return errors.New("both proxies are off: set --http or --socks")
	}
	for _, addr := range []string{cfg.HttpAddr, cfg.SocksAddr} {
		if addr == "" {
			continue
		}
		loopback, err := isLoopback(addr)
		if err != nil {
			return err
		}
		if loopback {
			continue
		}
		if !cfg.ListenAny {
			return fmt.Errorf("%s is beyond localhost: add --listen-any and set a password (UR_EGRESS_PASSWORD or --password-file)", addr)
		}
		if cfg.Password == "" {
			return fmt.Errorf("%s is beyond localhost: --listen-any needs a password (UR_EGRESS_PASSWORD or --password-file)", addr)
		}
	}
	return nil
}

// readKey reads the agent key from a file, the environment or the terminal.
func readKey(keyFile string, stdin *os.File, stderr io.Writer) (string, error) {
	if keyFile != "" {
		b, err := os.ReadFile(keyFile)
		if err != nil {
			return "", fmt.Errorf("the key file: %w", err)
		}
		key := strings.TrimSpace(string(b))
		if key == "" {
			return "", errors.New("the key file is empty")
		}
		return key, nil
	}
	if key := strings.TrimSpace(os.Getenv("UR_AGENT_KEY")); key != "" {
		return key, nil
	}
	if stdin != nil {
		if fi, err := stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
			return promptKey(stderr)
		}
	}
	return "", errors.New("no agent key: set UR_AGENT_KEY, use --key-file, or run in a terminal to be asked for it")
}

func promptKey(stderr io.Writer) (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return "", errors.New("no agent key: set UR_AGENT_KEY or use --key-file")
	}
	defer tty.Close()
	stty := func(arg string) {
		c := exec.Command("stty", arg)
		c.Stdin = tty
		c.Run()
	}
	stty("-echo")
	defer stty("echo")
	fmt.Fprint(stderr, "Agent key: ")
	line, err := bufio.NewReader(tty).ReadString('\n')
	fmt.Fprintln(stderr)
	if err != nil && line == "" {
		return "", errors.New("no agent key was entered")
	}
	key := strings.TrimSpace(line)
	if key == "" {
		return "", errors.New("no agent key was entered")
	}
	return key, nil
}

func apiClient(roots *x509.CertPool) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if roots != nil {
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{Timeout: 60 * time.Second, Transport: transport}
}

func rootPool(caFile string) (*x509.CertPool, error) {
	if caFile == "" {
		return nil, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	b, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("the CA file: %w", err)
	}
	if !pool.AppendCertsFromPEM(b) {
		return nil, errors.New("the CA file holds no PEM certificate")
	}
	return pool, nil
}

// Run signs in, creates the hosted proxy, serves both local proxies until ctx
// ends, then removes the hosted proxy.
func Run(ctx context.Context, cfg Config, roots *x509.CertPool, logf func(string, ...any), ready func(Ready)) error {
	if err := checkListen(&cfg); err != nil {
		return err
	}
	var listeners []net.Listener
	closeAll := func() {
		for _, l := range listeners {
			l.Close()
		}
	}
	listen := func(addr string) (net.Listener, error) {
		if addr == "" {
			return nil, nil
		}
		l, err := net.Listen("tcp", addr)
		if err != nil {
			closeAll()
			return nil, err
		}
		listeners = append(listeners, l)
		return l, nil
	}
	httpL, err := listen(cfg.HttpAddr)
	if err != nil {
		return err
	}
	socksL, err := listen(cfg.SocksAddr)
	if err != nil {
		return err
	}

	createCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	proxy, err := cfg.SignIn.CreateProxy(createCtx, cfg.Location)
	cancel()
	if err != nil {
		closeAll()
		return err
	}
	removeProxy := func() {
		rctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := cfg.SignIn.RemoveProxy(rctx, proxy); err != nil {
			logf("the hosted proxy was not removed (%v); it is removed after about 30 days unused, or remove it at ur.io/app/proxies", err)
		}
	}
	upstream, err := newUpstream(proxy.HttpsProxyUrl, roots)
	if err != nil {
		closeAll()
		removeProxy()
		return err
	}
	if cfg.upstreamDial != nil {
		upstream.dial = cfg.upstreamDial
	}
	var auth *Auth
	if cfg.Password != "" {
		auth = &Auth{Password: cfg.Password}
	}

	serveCtx, stopServing := context.WithCancel(ctx)
	done := make(chan struct{}, 2)
	r := Ready{}
	if httpL != nil {
		r.HttpAddr = httpL.Addr().String()
		go func() { ServeHTTPProxy(serveCtx, httpL, upstream, auth, logf); done <- struct{}{} }()
	} else {
		done <- struct{}{}
	}
	if socksL != nil {
		r.SocksAddr = socksL.Addr().String()
		go func() { ServeSOCKS5(serveCtx, socksL, upstream, auth, logf); done <- struct{}{} }()
	} else {
		done <- struct{}{}
	}
	if ready != nil {
		ready(r)
	}
	<-ctx.Done()
	stopServing()
	<-done
	<-done
	removeProxy()
	return nil
}
