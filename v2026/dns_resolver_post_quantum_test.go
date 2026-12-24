//go:build !ios_extension

package sdk

// The resolvers of a dns selection with post quantum on (owner, 2026-12-15:
// "the postquantum dns should be the defaults. however if a user adds a
// custom dns, we must use it, even if it's not post quantum and pq is on").
// The rule is connect's (net_http_doh_key_exchange.go): a DoH server connect
// ships is held to a post-quantum key exchange, and any other is the user's
// and is used whatever its key exchange. These walk the selections the device
// applies through toConnect, as the tunnel's resolver, the failover and the
// socket resolver get them: URnetwork's default stays held, while a personal
// profile and a custom list's own server are used, neither refused nor left
// out. Before the rule a personal profile that answers plain was refused
// before each lookup, and a custom server that answers plain was left out
// whenever a hybrid default was beside it. Local tls servers stand in for
// every resolver, each minting its certificate for the name the handshake
// carries; the default servers are walked from connect's lists, never named,
// and only .example names and documentation addresses appear here.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The answer of every test DoH server to an A query (testDnsSelectionAnswer).
var testDnsPostQuantumAnswer = netip.MustParseAddr("192.0.2.7")

// A test authority, which the DoH servers of a test mint their certificates
// from, and the pool that trusts it.
type testDnsPostQuantumAuthority struct {
	rootCas *x509.CertPool
	caCert  *x509.Certificate
	caKey   *ecdsa.PrivateKey
}

func newTestDnsPostQuantumAuthority(t *testing.T) *testDnsPostQuantumAuthority {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "dns post quantum test authority"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDer, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDer)
	if err != nil {
		t.Fatal(err)
	}
	rootCas := x509.NewCertPool()
	rootCas.AddCert(caCert)
	return &testDnsPostQuantumAuthority{
		rootCas: rootCas,
		caCert:  caCert,
		caKey:   caKey,
	}
}

// A certificate for the name a handshake carries.
func (self *testDnsPostQuantumAuthority) mint(helloName string) (tls.Certificate, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if helloName != "" {
		template.DNSNames = []string{helloName}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, self.caCert, &key.PublicKey, self.caKey)
	if err != nil {
		return tls.Certificate{}, err
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, nil
}

// A local DoH server whose tls settles on group, under a certificate of the
// authority for the name each handshake carries. It answers every A query
// with testDnsPostQuantumAnswer, and counts the hellos it got and the
// requests it answered. Safe for concurrent use.
type testDnsPostQuantumServer struct {
	listener net.Listener

	stateLock    sync.Mutex
	helloCount   int
	requestCount int
}

func newTestDnsPostQuantumServer(t *testing.T, authority *testDnsPostQuantumAuthority, group tls.CurveID) *testDnsPostQuantumServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &testDnsPostQuantumServer{
		listener: listener,
	}
	tlsListener := tls.NewListener(listener, &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			func() {
				server.stateLock.Lock()
				defer server.stateLock.Unlock()
				server.helloCount += 1
			}()
			certificate, err := authority.mint(hello.ServerName)
			if err != nil {
				return nil, err
			}
			return &tls.Config{
				Certificates:     []tls.Certificate{certificate},
				NextProtos:       []string{"h2", "http/1.1"},
				CurvePreferences: []tls.CurveID{group},
			}, nil
		},
	})
	httpServer := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			func() {
				server.stateLock.Lock()
				defer server.stateLock.Unlock()
				server.requestCount += 1
			}()
			testDnsSelectionAnswer(w, r)
		}),
		// the refused connections end their handshakes
		ErrorLog: log.New(io.Discard, "", 0),
	}
	go httpServer.Serve(tlsListener)
	t.Cleanup(func() {
		httpServer.Close()
	})
	return server
}

// The hellos so far, and the requests so far.
func (self *testDnsPostQuantumServer) seen() (int, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.helloCount, self.requestCount
}

// DoH settings over the resolver of a selection, with post quantum on, whose
// dials route reaches: the server it returns for the dial's address, or, for
// nil, a black hole that holds the dial until the request ends.
func testDnsPostQuantumDohSettings(
	resolver *connect.DnsResolverSettings,
	authority *testDnsPostQuantumAuthority,
	requestTimeout time.Duration,
	route func(address string) *testDnsPostQuantumServer,
) *connect.DohSettings {
	resolver.TlsConfig = &tls.Config{RootCAs: authority.rootCas}
	settings := connect.DefaultDohSettings()
	settings.Log = connect.NewNoopLogger()
	settings.RequestTimeout = requestTimeout
	settings.DnsResolverSettings = resolver
	settings.DialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			server := route(address)
			if server == nil {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", server.listener.Addr().String())
		},
	}
	settings.PostQuantumRequired = func() bool { return true }
	return settings
}

// A personal profile (the synthetic catalog's NextDNS-shaped preset, with the
// format example as its id) whose resolver settles on a plain key exchange:
// with post quantum on, its lookup is answered at the first handshake, and
// nothing is refused or carried plain by the escape for a list without a
// hybrid. Before the rule the handshake was refused and counted, a second one
// carried the lookup plain, and that was counted too.
func TestDnsPersonalPresetAnswersWithPostQuantumOnUnrefused(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	authority := newTestDnsPostQuantumAuthority(t)
	plain := newTestDnsPostQuantumServer(t, authority, tls.CurveP384)
	resolver := testingPresetSettings(t, "gamma-personal", "abc123").toConnect()
	if len(resolver.DohServerHostAddrs) == 0 {
		t.Fatal("the personal preset has no pins")
	}
	settings := testDnsPostQuantumDohSettings(resolver, authority, 10*time.Second, func(string) *testDnsPostQuantumServer {
		return plain
	})
	before := connect.GetDohKeyExchangeStats()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	addrTtls := connect.DohQuery(ctx, 4, "A", settings, "personal.example")
	if len(addrTtls) != 1 || addrTtls[testDnsPostQuantumAnswer] == 0 {
		t.Errorf("the personal profile answered %v, want %s", addrTtls, testDnsPostQuantumAnswer)
	}
	if hellos, requests := plain.seen(); hellos != 1 || requests != 1 {
		t.Errorf("the personal profile got %d hellos and %d requests, want one of each", hellos, requests)
	}
	if after := connect.GetDohKeyExchangeStats(); after != before {
		t.Errorf("stats moved from %+v to %+v, want no refusal and no plain lookup", before, after)
	}
}

// A custom list that names the user's own resolver, which settles on a plain
// key exchange, beside a hybrid default the network black-holes: with post
// quantum on, the user's resolver answers. Before the rule it was refused, as
// the list had a hybrid server, and the lookup failed at its deadline.
func TestDnsCustomListUsesTheUsersPlainResolverWithPostQuantumOn(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	authority := newTestDnsPostQuantumAuthority(t)
	plain := newTestDnsPostQuantumServer(t, authority, tls.CurveP384)
	// the user's own server under a name the catalog pins (dnsResolverPins),
	// so its dial needs no lookup, and a hybrid default
	userDohUrl := "https://id.gamma.example/abc123"
	var hybridDefaultDohUrl string
	for _, dohUrl := range connect.DefaultDnsResolverSettings().RemoteDohUrlsIpv4 {
		if postQuantum, known := dnsResolverPostQuantum(dohUrl); known && postQuantum {
			hybridDefaultDohUrl = dohUrl
			break
		}
	}
	if hybridDefaultDohUrl == "" {
		t.Fatal("no default resolver settles on a hybrid key exchange")
	}
	custom := &DnsResolverSettings{
		EnableRemoteDoh:   true,
		RemoteDohUrlsIpv4: testStringList(userDohUrl, hybridDefaultDohUrl),
	}
	resolver := custom.toConnect()
	userPins := resolver.DohServerHostAddrs["id.gamma.example"]
	if len(userPins) == 0 {
		t.Fatal("the user's server has no pins")
	}
	settings := testDnsPostQuantumDohSettings(resolver, authority, 4*time.Second, func(address string) *testDnsPostQuantumServer {
		host, _, _ := net.SplitHostPort(address)
		for _, pin := range userPins {
			if host == pin {
				return plain
			}
		}
		// the default is black-holed
		return nil
	})
	before := connect.GetDohKeyExchangeStats()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	addrTtls := connect.DohQuery(ctx, 4, "A", settings, "custom.example")
	if len(addrTtls) != 1 || addrTtls[testDnsPostQuantumAnswer] == 0 {
		t.Errorf("the custom list answered %v, want the user's resolver's %s", addrTtls, testDnsPostQuantumAnswer)
	}
	if hellos, requests := plain.seen(); hellos != 1 || requests != 1 {
		t.Errorf("the user's resolver got %d hellos and %d requests, want one of each", hellos, requests)
	}
	if after := connect.GetDohKeyExchangeStats(); after != before {
		t.Errorf("stats moved from %+v to %+v, want no refusal and no plain lookup", before, after)
	}
}

// URnetwork's default with post quantum on: each default resolver is served
// by a local server that settles on the group its operator was measured with
// (dns_post_quantum.go), and the lookup is answered by a hybrid one while no
// request reaches a plain one: the defaults stay post-quantum only.
func TestDnsDefaultSelectionHoldsItsResolversWithPostQuantumOn(t *testing.T) {
	authority := newTestDnsPostQuantumAuthority(t)
	hybrid := newTestDnsPostQuantumServer(t, authority, tls.X25519MLKEM768)
	plain := newTestDnsPostQuantumServer(t, authority, tls.CurveP384)
	resolver := (&DnsResolverSettings{PresetId: DnsPresetIdDefault}).toConnect()
	hostServers := map[string]*testDnsPostQuantumServer{}
	plainCount := 0
	for _, dohUrl := range resolver.RemoteDohUrlsIpv4 {
		postQuantum, known := dnsResolverPostQuantum(dohUrl)
		if !known {
			t.Fatalf("default %s has no measured key exchange", connect.DohUrlForLog(dohUrl))
		}
		u, err := url.Parse(dohUrl)
		if err != nil {
			t.Fatal(err)
		}
		if postQuantum {
			hostServers[u.Hostname()] = hybrid
		} else {
			hostServers[u.Hostname()] = plain
			plainCount += 1
		}
	}
	if plainCount == 0 || plainCount == len(resolver.RemoteDohUrlsIpv4) {
		t.Fatalf("the defaults hold %d plain resolvers of %d; the test needs both kinds", plainCount, len(resolver.RemoteDohUrlsIpv4))
	}
	settings := testDnsPostQuantumDohSettings(resolver, authority, 10*time.Second, func(address string) *testDnsPostQuantumServer {
		host, _, _ := net.SplitHostPort(address)
		return hostServers[host]
	})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, name := range []string{"first.default.example", "second.default.example", "third.default.example"} {
		addrTtls := connect.DohQuery(ctx, 4, "A", settings, name)
		if len(addrTtls) != 1 || addrTtls[testDnsPostQuantumAnswer] == 0 {
			t.Errorf("%s: the default answered %v, want %s", name, addrTtls, testDnsPostQuantumAnswer)
		}
	}
	if _, requests := plain.seen(); requests != 0 {
		t.Errorf("the plain defaults answered %d requests, want none", requests)
	}
	if _, requests := hybrid.seen(); requests == 0 {
		t.Error("the hybrid defaults answered no request")
	}
}
