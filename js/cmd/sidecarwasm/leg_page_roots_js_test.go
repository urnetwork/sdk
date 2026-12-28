//go:build js && wasm && sidecar_page

package main

// The certificate authorities that the page's program checks a site against. A browser gives a page none, so the program
// brings the web's own (leg_page_js.go). Every https address that the Sidecar fetches by itself needs them, the Bot's web
// fetch first. leg_page_chrome_test.go runs this in a page too.

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

const testRootsHost = "article.example"

// ISRG Root X1, the public authority of Let's Encrypt, until 2035.
const testKnownRoot = `-----BEGIN CERTIFICATE-----
MIIFazCCA1OgAwIBAgIRAIIQz7DSQONZRGPgu2OCiwAwDQYJKoZIhvcNAQELBQAw
TzELMAkGA1UEBhMCVVMxKTAnBgNVBAoTIEludGVybmV0IFNlY3VyaXR5IFJlc2Vh
cmNoIEdyb3VwMRUwEwYDVQQDEwxJU1JHIFJvb3QgWDEwHhcNMTUwNjA0MTEwNDM4
WhcNMzUwNjA0MTEwNDM4WjBPMQswCQYDVQQGEwJVUzEpMCcGA1UEChMgSW50ZXJu
ZXQgU2VjdXJpdHkgUmVzZWFyY2ggR3JvdXAxFTATBgNVBAMTDElTUkcgUm9vdCBY
MTCCAiIwDQYJKoZIhvcNAQEBBQADggIPADCCAgoCggIBAK3oJHP0FDfzm54rVygc
h77ct984kIxuPOZXoHj3dcKi/vVqbvYATyjb3miGbESTtrFj/RQSa78f0uoxmyF+
0TM8ukj13Xnfs7j/EvEhmkvBioZxaUpmZmyPfjxwv60pIgbz5MDmgK7iS4+3mX6U
A5/TR5d8mUgjU+g4rk8Kb4Mu0UlXjIB0ttov0DiNewNwIRt18jA8+o+u3dpjq+sW
T8KOEUt+zwvo/7V3LvSye0rgTBIlDHCNAymg4VMk7BPZ7hm/ELNKjD+Jo2FR3qyH
B5T0Y3HsLuJvW5iB4YlcNHlsdu87kGJ55tukmi8mxdAQ4Q7e2RCOFvu396j3x+UC
B5iPNgiV5+I3lg02dZ77DnKxHZu8A/lJBdiB3QW0KtZB6awBdpUKD9jf1b0SHzUv
KBds0pjBqAlkd25HN7rOrFleaJ1/ctaJxQZBKT5ZPt0m9STJEadao0xAH0ahmbWn
OlFuhjuefXKnEgV4We0+UXgVCwOPjdAvBbI+e0ocS3MFEvzG6uBQE3xDk3SzynTn
jh8BCNAw1FtxNrQHusEwMFxIt4I7mKZ9YIqioymCzLq9gwQbooMDQaHWBfEbwrbw
qHyGO0aoSCqI3Haadr8faqU9GY/rOPNk3sgrDQoo//fb4hVC1CLQJ13hef4Y53CI
rU7m2Ys6xt0nUW7/vGT1M0NPAgMBAAGjQjBAMA4GA1UdDwEB/wQEAwIBBjAPBgNV
HRMBAf8EBTADAQH/MB0GA1UdDgQWBBR5tFnme7bl5AFzgAiIyBpY9umbbjANBgkq
hkiG9w0BAQsFAAOCAgEAVR9YqbyyqFDQDLHYGmkgJykIrGF1XIpu+ILlaS/V9lZL
ubhzEFnTIZd+50xx+7LSYK05qAvqFyFWhfFQDlnrzuBZ6brJFe+GnY+EgPbk6ZGQ
3BebYhtF8GaV0nxvwuo77x/Py9auJ/GpsMiu/X1+mvoiBOv/2X/qkSsisRcOj/KK
NFtY2PwByVS5uCbMiogziUwthDyC3+6WVwW6LLv3xLfHTjuCvjHIInNzktHCgKQ5
ORAzI4JMPJ+GslWYHb4phowim57iaztXOoJwTdwJx4nLCgdNbOhdjsnvzqvHu7Ur
TkXWStAmzOVyyghqpZXjFaH3pO3JLF+l+/+sKAIuvtd7u+Nxe5AW0wdeRlN8NwdC
jNPElpzVmbUq4JUagEiuTDkHzsxHpFKVK7q4+63SM1N95R1NbdWhscdCb+ZAJzVc
oyi3B43njTOQ5yOf+1CceWxG1bQVs5ZufpsMljq4Ui0/1lvh+wjChP4kqKOJ2qxq
4RgqsahDYVvTH9w7jXbyLeiNdd8XM2w9U/t7y0Ff/9yi0GE44Za4rF2LN9d11TPA
mRGunUHBcnWEvgJBQl9nJEiU0Zsnvgc/ubhPgXRR4Xq37Z0j4r7g1SgEEzwxA57d
emyPxgcYxn/eR44/KJ4EBs+lVDR3veyJm+kXQ99b21/+jh5Xos1AnX5iItreGCc=
-----END CERTIFICATE-----
`

// A site in the program's own memory, over TLS with a certificate for testRootsHost.
type testRootsSession struct {
	certificate tls.Certificate
}

var _ sidecar.FetchSession = (*testRootsSession)(nil)

func (self *testRootsSession) Resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if host != testRootsHost {
		return nil, errors.New("another site was asked for")
	}
	return []netip.Addr{netip.MustParseAddr("192.0.2.80")}, nil
}

// Answers one request: that any robot may read it, and the page.
func (self *testRootsSession) DialPinned(ctx context.Context, host string, port uint16, addrs []netip.Addr) (net.Conn, error) {
	if host != testRootsHost || port != 443 {
		return nil, errors.New("another site was dialed")
	}
	// as over a network, neither side waits for the other to read: a client may refuse the certificate while the site's
	// answer is still on its way, which each side of a net.Pipe would wait for without end
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() {
		defer listener.Close()
		site, err := listener.Accept()
		if err != nil {
			return
		}
		conn := tls.Server(site, &tls.Config{Certificates: []tls.Certificate{self.certificate}})
		defer conn.Close()
		request, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			return
		}
		contentType, body := "text/html", "<html><head><title>Field notes</title></head><body><article><p>Several willow trees are visible from this ridge.</p></article></body></html>"
		if request.URL.Path == "/robots.txt" {
			contentType, body = "text/plain", "User-agent: *\nAllow: /\n"
		}
		fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", contentType, len(body), body)
	}()
	client, err := (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
	if err != nil {
		listener.Close()
	}
	return client, err
}

func (self *testRootsSession) Close() error { return nil }

// An authority of the test's own, and a site's certificate from it.
func newTestRootsSite(t *testing.T) (*x509.Certificate, tls.Certificate) {
	t.Helper()
	create := func(template *x509.Certificate, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if parent == nil {
			parent, parentKey = template, key
		}
		der, err := x509.CreateCertificate(rand.Reader, template, parent, &key.PublicKey, parentKey)
		if err != nil {
			t.Fatal(err)
		}
		certificate, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return certificate, key
	}
	from, until := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	authority, authorityKey := create(&x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "An authority of this test"}, NotBefore: from, NotAfter: until,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}, nil, nil)
	site, siteKey := create(&x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: testRootsHost}, DNSNames: []string{testRootsHost}, NotBefore: from, NotAfter: until,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, authority, authorityKey)
	return authority, tls.Certificate{Certificate: [][]byte{site.Raw}, PrivateKey: siteKey}
}

// The Sidecar's web fetch opens an https page whose authority it knows, and refuses one whose authority it doesn't. With
// no roots named, as the Bot's fetch has none, it knows the web's.
func TestPageFetchesOnlyFromSitesWithAKnownAuthority(t *testing.T) {
	authority, certificate := newTestRootsSite(t)
	session := &testRootsSession{certificate: certificate}
	known := x509.NewCertPool()
	known.AddCert(authority)

	client, err := sidecar.NewFetchClient(&sidecar.FetchClientArgs{RootCAs: known})
	if err != nil {
		t.Fatal(err)
	}
	page, err := client.Get(t.Context(), "https://"+testRootsHost+"/story", session)
	if err != nil {
		t.Fatal(err)
	}
	if page.Title != "Field notes" || !strings.Contains(page.Text, "willow trees") || page.Insecure {
		t.Errorf("read %q and %q, insecure %t", page.Title, page.Text, page.Insecure)
	}

	if client, err = sidecar.NewFetchClient(nil); err != nil {
		t.Fatal(err)
	}
	var unknown x509.UnknownAuthorityError
	if page, err := client.Get(t.Context(), "https://"+testRootsHost+"/story", session); page != nil || !errors.As(err, &unknown) {
		t.Errorf("a site of an unknown authority was answered %+v, %v", page, err)
	}

	block, _ := pem.Decode([]byte(testKnownRoot))
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if chains, err := root.Verify(x509.VerifyOptions{}); err != nil || len(chains) != 1 {
		t.Errorf("the program doesn't know a public authority: %v", err)
	}
}
