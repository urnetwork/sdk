package sdk

// Root cause, 2026-12-02 (connect net_http_doh_tls_name.go): connect dialed
// every DoH server addressed by ip with no tls server name and verified the
// certificate against the address, so a network that resets or garbles a
// handshake without a name failed every lookup through it. The sdk applies the
// default resolver and the catalog presets, some of which address their
// servers by ip, through toConnect. Every DoH server of every selection the
// sdk can apply must be dialed under a host name and answer under a
// certificate for that name: a preset added with an address no connect
// operator serves fails here. A local tls server records each ClientHello and
// mints its certificate per handshake; the servers are walked from the
// catalog, never named, and only documentation addresses and .example names
// appear here.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

// A local DoH server whose certificate a test authority mints at each
// handshake, for the server name the ClientHello carries; a ClientHello
// without a name gets a certificate that names nothing. It records every
// ClientHello's name, "" for none, and answers each A and AAAA query with a
// documentation address. Safe for concurrent use.
type testDnsSelectionNameServer struct {
	listener net.Listener
	rootCas  *x509.CertPool
	caCert   *x509.Certificate
	caKey    *ecdsa.PrivateKey

	stateLock  sync.Mutex
	helloNames []string
}

func newTestDnsSelectionNameServer(t *testing.T) *testDnsSelectionNameServer {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "dns selection name test authority"},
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
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &testDnsSelectionNameServer{
		listener: listener,
		rootCas:  rootCas,
		caCert:   caCert,
		caKey:    caKey,
	}
	tlsListener := tls.NewListener(listener, &tls.Config{
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			certificate, err := server.mint(hello.ServerName)
			if err != nil {
				return nil, err
			}
			return &tls.Config{
				Certificates: []tls.Certificate{certificate},
				NextProtos:   []string{"h2", "http/1.1"},
			}, nil
		},
	})
	httpServer := &http.Server{
		Handler:  http.HandlerFunc(testDnsSelectionAnswer),
		ErrorLog: log.New(io.Discard, "", 0),
	}
	go httpServer.Serve(tlsListener)
	t.Cleanup(func() {
		httpServer.Close()
	})
	return server
}

// Answers an RFC 8484 GET with a documentation address of the question's
// family; anything else gets a 400.
func testDnsSelectionAnswer(w http.ResponseWriter, r *http.Request) {
	raw, err := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	var parser dnsmessage.Parser
	header, err := parser.Start(raw)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	question, err := parser.Question()
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: header.ID, Response: true, RecursionAvailable: true})
	builder.StartQuestions()
	builder.Question(question)
	builder.StartAnswers()
	resourceHeader := dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 60}
	switch question.Type {
	case dnsmessage.TypeA:
		builder.AResource(resourceHeader, dnsmessage.AResource{A: netip.MustParseAddr("192.0.2.7").As4()})
	case dnsmessage.TypeAAAA:
		builder.AAAAResource(resourceHeader, dnsmessage.AAAAResource{AAAA: netip.MustParseAddr("2001:db8::7").As16()})
	}
	response, err := builder.Finish()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/dns-message")
	w.Write(response)
}

// Records the ClientHello's name and mints the certificate it is answered
// with (see testDnsSelectionNameServer).
func (self *testDnsSelectionNameServer) mint(helloName string) (tls.Certificate, error) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.helloNames = append(self.helloNames, helloName)
	}()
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

// The names the ClientHellos so far carried, "" for none.
func (self *testDnsSelectionNameServer) recordedHelloNames() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.helloNames)
}

// Whether name is a host name a ClientHello can carry: not empty, not an
// address, and dot-separated labels of letters, digits and hyphens.
func testIsDnsSelectionHostName(name string) bool {
	if name == "" {
		return false
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for _, r := range label {
			if !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

// Every selection the sdk can apply: the default resolver, and every catalog
// preset, a personal one with its own format example as the id.
func testEveryDnsSelection() []*DnsResolverSettings {
	selections := []*DnsResolverSettings{{PresetId: DnsPresetIdDefault}}
	for _, preset := range currentDnsPresetCatalog().presets {
		selection := &DnsResolverSettings{PresetId: preset.presetId}
		if preset.personalId != nil {
			selection.PresetPersonalId = preset.personalId.example
		}
		selections = append(selections, selection)
	}
	return selections
}

// Root cause: a DoH server of a selection the sdk applies, addressed by ip,
// was dialed with no tls server name. Every DoH server of every selection must
// be sent a host name and answer under a certificate for that name.
func TestEveryDnsSelectionDialsItsDohServersUnderAName(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	dialedUrls := 0
	for _, selection := range testEveryDnsSelection() {
		resolver := selection.toConnect()
		for _, family := range []struct {
			dohUrls    []string
			ipv6       bool
			recordType string
		}{
			{dohUrls: resolver.RemoteDohUrlsIpv4, ipv6: false, recordType: "A"},
			{dohUrls: resolver.RemoteDohUrlsIpv6, ipv6: true, recordType: "AAAA"},
		} {
			for _, dohUrl := range family.dohUrls {
				if u, err := url.Parse(dohUrl); err != nil || u.Scheme != "https" {
					t.Errorf("%q: DoH url %q is not https", selection.PresetId, dohUrl)
					continue
				}
				server := newTestDnsSelectionNameServer(t)
				private := *resolver
				private.RemoteDohUrlsIpv4, private.RemoteDohUrlsIpv6 = nil, nil
				if family.ipv6 {
					private.RemoteDohUrlsIpv6 = []string{dohUrl}
				} else {
					private.RemoteDohUrlsIpv4 = []string{dohUrl}
				}
				private.EnableRemoteDns, private.EnableLocalDns, private.EnableLocalDoh = false, false, false
				private.TlsConfig = &tls.Config{RootCAs: server.rootCas}
				settings := connect.DefaultDohSettings()
				settings.RequestTimeout = 10 * time.Second
				settings.DnsResolverSettings = &private
				settings.DialContextSettings = &connect.DialContextSettings{
					DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
						return (&net.Dialer{}).DialContext(ctx, "tcp", server.listener.Addr().String())
					},
				}
				ipVersion := 4
				if family.ipv6 {
					ipVersion = 6
				}
				addrs := connect.DohQuery(ctx, ipVersion, family.recordType, settings, "probe.example")
				dialedUrls++
				helloNames := server.recordedHelloNames()
				if len(helloNames) == 0 {
					t.Errorf("%q %s: no tls handshake reached the server", selection.PresetId, connect.DohUrlForLog(dohUrl))
					continue
				}
				for _, helloName := range helloNames {
					if !testIsDnsSelectionHostName(helloName) {
						t.Errorf("%q %s: handshake server name %q, want the operator's host name", selection.PresetId, connect.DohUrlForLog(dohUrl), helloName)
					}
				}
				if len(addrs) == 0 {
					t.Errorf("%q %s: no answer under a certificate for the name the handshake carried (%q)", selection.PresetId, connect.DohUrlForLog(dohUrl), helloNames)
				}
			}
		}
	}
	if dialedUrls == 0 {
		t.Fatal("no selection applies a DoH server")
	}
}
