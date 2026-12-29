// Command conformance runs one egress artifact (the Go binary, the Docker
// image, the npm package or the pip package) against the fakes and checks
// AGENT-24's steps 1 and 2, so the three artifacts can't drift apart.
//
//	go run ./conformance [flags] -- <command> [args...]
//
// The command and its arguments may use {http}, {socks}, {ca} and {cadir},
// replaced by the ports it should serve, the test CA's file and its
// directory. The child gets UR_AGENT_KEY (a test key), UR_API_URL (the fake
// api), UR_EGRESS_CA_FILE ({ca}) and, with --password, UR_EGRESS_PASSWORD.
//
// Modes:
//
//	(default)              both proxies carry requests to the origin through the
//	                       fake hosted proxy; with --password, requests without it
//	                       are refused and the password never reaches the hosted
//	                       proxy; SIGTERM stops it and removes the hosted proxy
//	--expect-refusal       the command must exit non-zero, saying the address is
//	                       beyond localhost, having created nothing
//	--expect-unreachable   the command starts, and nothing answers on {http} or
//	                       {socks} from here (a container that kept its listeners
//	                       on its own localhost)
package main

import (
	"bytes"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/urnetwork/sdk/v2026/egress/internal/fake"
)

const testKey = "urn_conformancekeyconformancekeyconformancekeyconforAB"

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (self *lockedBuffer) Write(p []byte) (int, error) {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.b.Write(p)
}

func (self *lockedBuffer) String() string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.b.String()
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func main() {
	upstreamHost := flag.String("upstream-host", "127.0.0.1", "the host name the child reaches the fakes by (host.docker.internal from a container)")
	password := flag.String("password", "", "run with this local password")
	expectRefusal := flag.Bool("expect-refusal", false, "the command must refuse to start")
	expectUnreachable := flag.Bool("expect-unreachable", false, "the command's listeners must not be reachable from here")
	name := flag.String("name", "egress", "the artifact's name in the output")
	flag.Parse()
	if flag.NArg() == 0 {
		fmt.Fprintln(os.Stderr, "usage: conformance [flags] -- <command> [args...]")
		os.Exit(2)
	}
	fail := func(format string, a ...any) {
		fmt.Fprintf(os.Stderr, "FAIL %s: "+format+"\n", append([]any{*name}, a...)...)
		os.Exit(1)
	}

	ca, err := fake.NewCA("127.0.0.1", "localhost", "host.docker.internal")
	if err != nil {
		fail("ca: %v", err)
	}
	dir, err := os.MkdirTemp("", "egress-conformance-")
	if err != nil {
		fail("%v", err)
	}
	defer os.RemoveAll(dir)
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, ca.PEM, 0o644); err != nil {
		fail("%v", err)
	}
	os.Chmod(dir, 0o755)
	upstream, err := fake.NewUpstream(ca, "127.0.0.1:0")
	if err != nil {
		fail("upstream: %v", err)
	}
	defer upstream.Close()
	api, err := fake.NewAPI("127.0.0.1:0", testKey, *upstreamHost, upstream.Port())
	if err != nil {
		fail("api: %v", err)
	}
	defer api.Close()
	origin, err := fake.NewOrigin("127.0.0.1:0")
	if err != nil {
		fail("origin: %v", err)
	}
	defer origin.Close()

	httpPort, socksPort := freePort(), freePort()
	replacer := strings.NewReplacer(
		"{http}", fmt.Sprint(httpPort),
		"{socks}", fmt.Sprint(socksPort),
		"{ca}", caFile,
		"{cadir}", dir,
	)
	args := flag.Args()
	for i := range args {
		args[i] = replacer.Replace(args[i])
	}
	_, apiPort, _ := net.SplitHostPort(api.Listener.Addr().String())
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(),
		"UR_AGENT_KEY="+testKey,
		"UR_API_URL=http://"+net.JoinHostPort(*upstreamHost, apiPort),
		"UR_EGRESS_CA_FILE="+caFile,
	)
	if *password != "" {
		cmd.Env = append(cmd.Env, "UR_EGRESS_PASSWORD="+*password)
	}
	out := &lockedBuffer{}
	cmd.Stdout = out
	cmd.Stderr = out
	if err := cmd.Start(); err != nil {
		fail("start: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	failWithOutput := func(format string, a ...any) {
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(20 * time.Second):
			cmd.Process.Kill()
		}
		fmt.Fprintf(os.Stderr, "--- %s output\n%s---\n", *name, out.String())
		fail(format, a...)
	}

	if *expectRefusal {
		select {
		case err := <-exited:
			if err == nil {
				failWithOutput("it started where it must refuse")
			}
		case <-time.After(60 * time.Second):
			failWithOutput("it did not refuse within 60 s")
		}
		if !strings.Contains(out.String(), "beyond localhost") {
			failWithOutput("the refusal does not say why")
		}
		if n := len(api.Creates()); n != 0 {
			failWithOutput("a refused start created %d hosted proxies", n)
		}
		fmt.Printf("PASS %s: refuses to listen beyond localhost without --listen-any and a password, and creates nothing\n", *name)
		return
	}

	httpAddr := fmt.Sprintf("127.0.0.1:%d", httpPort)
	socksAddr := fmt.Sprintf("127.0.0.1:%d", socksPort)

	// wait for the sign-in, then for the listeners
	deadline := time.Now().Add(120 * time.Second)
	for len(api.Creates()) == 0 {
		select {
		case err := <-exited:
			fmt.Fprintf(os.Stderr, "--- %s output\n%s---\n", *name, out.String())
			fail("it exited before signing in: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			failWithOutput("it did not sign in within 120 s")
		}
		time.Sleep(200 * time.Millisecond)
	}

	if *expectUnreachable {
		until := time.Now().Add(10 * time.Second)
		for time.Now().Before(until) {
			if status, _, err := fake.HTTPGet(httpAddr, *password, origin.Addr(), "/"); err == nil && status != 0 {
				failWithOutput("the HTTP proxy answered from here (%d)", status)
			}
			if _, err := fake.SOCKS5Get(socksAddr, *password, origin.Addr(), "/"); err == nil {
				failWithOutput("the SOCKS5 proxy answered from here")
			}
			time.Sleep(500 * time.Millisecond)
		}
		cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-exited:
		case <-time.After(30 * time.Second):
			cmd.Process.Kill()
		}
		fmt.Printf("PASS %s: started, and its listeners are not reachable from outside its own localhost\n", *name)
		return
	}

	var status int
	var body string
	for {
		status, body, err = fake.HTTPGet(httpAddr, *password, origin.Addr(), "/plain")
		if err == nil && status == 200 {
			break
		}
		if time.Now().After(deadline) {
			failWithOutput("HTTP proxy GET: %d %q %v", status, body, err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	if body != "origin ok /plain" {
		failWithOutput("HTTP proxy GET body %q", body)
	}
	if status, body, err := fake.HTTPConnect(httpAddr, *password, origin.Addr(), "/tunnel"); err != nil || status != 200 || body != "origin ok /tunnel" {
		failWithOutput("HTTP proxy CONNECT: %d %q %v", status, body, err)
	}
	_, originPort, _ := net.SplitHostPort(origin.Addr())
	if body, err := fake.SOCKS5Get(socksAddr, *password, "localhost:"+originPort, "/socks-name"); err != nil || body != "origin ok /socks-name" {
		failWithOutput("SOCKS5 by name: %q %v", body, err)
	}
	if body, err := fake.SOCKS5Get(socksAddr, *password, origin.Addr(), "/socks-ip"); err != nil || body != "origin ok /socks-ip" {
		failWithOutput("SOCKS5 by address: %q %v", body, err)
	}
	connects := upstream.Connects()
	sawName := false
	for _, c := range connects {
		if c == "localhost:"+originPort {
			sawName = true
		}
	}
	if !sawName {
		failWithOutput("a SOCKS5 host name was not passed to the hosted proxy to look up: %v", connects)
	}
	if *password != "" {
		if status, _, err := fake.HTTPGet(httpAddr, "", origin.Addr(), "/"); err != nil || status != 407 {
			failWithOutput("HTTP without the password: %d %v", status, err)
		}
		if refused, err := fake.SOCKS5NoAuthRefused(socksAddr); err != nil || !refused {
			failWithOutput("SOCKS5 without the password: %v %v", refused, err)
		}
		if n := upstream.ProxyAuthorizations(); n != 0 {
			failWithOutput("the hosted proxy saw the local password %d times", n)
		}
	}
	creates := api.Creates()
	if len(creates) != 1 {
		failWithOutput("%d hosted proxies created, want 1", len(creates))
	}

	cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-exited:
		if err != nil {
			fmt.Fprintf(os.Stderr, "--- %s output\n%s---\n", *name, out.String())
			fail("exit after SIGTERM: %v", err)
		}
	case <-time.After(30 * time.Second):
		cmd.Process.Kill()
		fmt.Fprintf(os.Stderr, "--- %s output\n%s---\n", *name, out.String())
		fail("it did not stop within 30 s of SIGTERM")
	}
	if removes := api.Removes(); len(removes) != 1 {
		fmt.Fprintf(os.Stderr, "--- %s output\n%s---\n", *name, out.String())
		fail("the hosted proxy was removed %d times, want 1", len(removes))
	}
	if strings.Contains(out.String(), testKey) || strings.Contains(out.String(), "tok123") {
		fail("the output carries the key or the hosted proxy's token")
	}
	mode := "on localhost"
	if *password != "" {
		mode = "beyond localhost, with the password"
	}
	fmt.Printf("PASS %s: HTTP (GET, CONNECT) and SOCKS5 (name, address) carry requests through the hosted proxy %s; SIGTERM removes the hosted proxy\n", *name, mode)
}
