package sdk

// The fetch of the approval page's descriptor (approval_page.go), against real
// TLS servers on loopback, under the page's own name.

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
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The approval page's descriptor url, a name of the platform's own.
const testApprovalDescriptorUrl = "https://beta.app.ur.network/approval-contract.json"

// A TLS server on loopback for serverName, of TLS minVersion to maxVersion,
// with a certificate for that name, and the fetch settings that reach it under
// that name whatever the url's address resolves to.
type testApprovalPage struct {
	server   *httptest.Server
	settings *approvalPageFetchSettings
	requests atomic.Int64
}

func newTestApprovalPage(t *testing.T, serverName string, minVersion uint16, maxVersion uint16, handler http.HandlerFunc) *testApprovalPage {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: serverName},
		DNSNames:              []string{serverName},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certificate, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(certificate)

	page := &testApprovalPage{}
	page.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page.requests.Add(1)
		handler(w, r)
	}))
	page.server.TLS = &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   minVersion,
		MaxVersion:   maxVersion,
	}
	page.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	page.server.StartTLS()
	t.Cleanup(page.server.Close)
	listenerAddress := page.server.Listener.Addr().String()
	page.settings = &approvalPageFetchSettings{
		descriptorUrl: "https://" + serverName + "/approval-contract.json",
		userAgent:     "URnetwork-Windows/2026.12.7-test",
		maxBodyBytes:  4096,
		rootCas:       roots,
		dialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", listenerAddress)
		},
	}
	return page
}

// The fetch within a test's bound.
func (self *testApprovalPage) fetch(t *testing.T) *ApprovalPageFetch {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	return fetchApprovalPageDescriptor(ctx, self.settings)
}

// The page's name speaks TLS 1.3 only: the fetch reads its descriptor over
// TLS 1.3, with the app's user agent, Accept application/json and no cookie,
// and hands back the content type and the body as sent. This is the request
// WinHTTP couldn't make on Windows 10, whose Schannel has no TLS 1.3.
func TestFetchApprovalPageDescriptorReadsItOverTls13(t *testing.T) {
	descriptor := `{"contracts":[1,2]}`
	var tlsVersion atomic.Uint32
	var header atomic.Pointer[http.Header]
	page := newTestApprovalPage(t, "beta.app.ur.network", tls.VersionTLS13, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		tlsVersion.Store(uint32(r.TLS.Version))
		requestHeader := r.Header.Clone()
		header.Store(&requestHeader)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = io.WriteString(w, descriptor)
	})
	page.settings.descriptorUrl = testApprovalDescriptorUrl

	fetch := page.fetch(t)
	if fetch.Outcome != ApprovalPageFetchFetched {
		t.Fatalf("outcome = %s, want fetched", fetch.Outcome)
	}
	if fetch.Body != descriptor || fetch.ContentType != "application/json; charset=utf-8" {
		t.Errorf("body %q, content type %q", fetch.Body, fetch.ContentType)
	}
	if tlsVersion.Load() != tls.VersionTLS13 {
		t.Errorf("the request came over %#x, want TLS 1.3", tlsVersion.Load())
	}
	requestHeader := *header.Load()
	if requestHeader.Get("User-Agent") != "URnetwork-Windows/2026.12.7-test" || requestHeader.Get("Accept") != "application/json" || requestHeader.Get("Cookie") != "" || requestHeader.Get("Authorization") != "" {
		t.Errorf("the request's header is %v", requestHeader)
	}
}

// A name of the platform's own is held to TLS 1.3: a server under it that
// speaks nothing newer than TLS 1.2 is no connection, and nothing is asked of
// it. Another operator's name keeps Go's floor and is read over TLS 1.2.
func TestFetchApprovalPageDescriptorHoldsThePlatformsNamesToTls13(t *testing.T) {
	handler := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{}`)
	}
	held := newTestApprovalPage(t, "beta.app.ur.network", tls.VersionTLS12, tls.VersionTLS12, handler)
	if fetch := held.fetch(t); fetch.Outcome != ApprovalPageFetchNoConnection {
		t.Errorf("a platform name of TLS 1.2: outcome = %s, want no-connection", fetch.Outcome)
	}
	if count := held.requests.Load(); count != 0 {
		t.Errorf("%d requests reached the TLS 1.2 server", count)
	}

	other := newTestApprovalPage(t, "approval.operator.example", tls.VersionTLS12, tls.VersionTLS12, handler)
	if fetch := other.fetch(t); fetch.Outcome != ApprovalPageFetchFetched {
		t.Errorf("another operator's name of TLS 1.2: outcome = %s, want fetched", fetch.Outcome)
	}
}

// A redirect is not followed and reads as bad-status, as does any status but
// 200; a body over the limit is cut one byte past it, which tells the app it
// is too large.
func TestFetchApprovalPageDescriptorRefusesRedirectsAndBoundsTheBody(t *testing.T) {
	var redirectTargetCount atomic.Int64
	page := newTestApprovalPage(t, "beta.app.ur.network", tls.VersionTLS13, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/approval-contract.json":
			http.Redirect(w, r, "/moved.json", http.StatusFound)
		case "/moved.json":
			redirectTargetCount.Add(1)
			_, _ = io.WriteString(w, `{}`)
		case "/unavailable.json":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/large.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, strings.Repeat("x", 10000))
		}
	})
	if fetch := page.fetch(t); fetch.Outcome != ApprovalPageFetchBadStatus || redirectTargetCount.Load() != 0 {
		t.Errorf("a redirect: outcome = %s, the target asked %d times", fetch.Outcome, redirectTargetCount.Load())
	}
	page.settings.descriptorUrl = "https://beta.app.ur.network/unavailable.json"
	if fetch := page.fetch(t); fetch.Outcome != ApprovalPageFetchBadStatus {
		t.Errorf("a 503: outcome = %s, want bad-status", fetch.Outcome)
	}
	page.settings.descriptorUrl = "https://beta.app.ur.network/large.json"
	if fetch := page.fetch(t); fetch.Outcome != ApprovalPageFetchFetched || len(fetch.Body) != 4097 {
		t.Errorf("a large body: outcome = %s with %d bytes, want 4097", fetch.Outcome, len(fetch.Body))
	}
}

// The budget covers the whole exchange: a page that doesn't answer within it
// is too slow.
func TestFetchApprovalPageDescriptorIsTooSlowPastItsBudget(t *testing.T) {
	release := make(chan struct{})
	page := newTestApprovalPage(t, "beta.app.ur.network", tls.VersionTLS13, tls.VersionTLS13, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	// let the held handler go before the server closes, which waits for it
	t.Cleanup(func() { close(release) })
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if fetch := fetchApprovalPageDescriptor(ctx, page.settings); fetch.Outcome != ApprovalPageFetchTooSlow {
		t.Errorf("outcome = %s, want too-slow", fetch.Outcome)
	}
}

// A url that is not http or https, or a non-positive budget or limit, is a bad
// url, before anything is dialed.
func TestFetchApprovalPageDescriptorRefusesABadUrl(t *testing.T) {
	for _, descriptorUrl := range []string{"", "ftp://beta.app.ur.network/x", "https:///x", "::"} {
		if fetch := FetchApprovalPageDescriptor(descriptorUrl, "ua", 1000, 4096); fetch.Outcome != ApprovalPageFetchBadUrl {
			t.Errorf("%q: outcome = %s, want bad-url", descriptorUrl, fetch.Outcome)
		}
	}
	if fetch := FetchApprovalPageDescriptor(testApprovalDescriptorUrl, "ua", 0, 4096); fetch.Outcome != ApprovalPageFetchBadUrl {
		t.Errorf("no budget: outcome = %s, want bad-url", fetch.Outcome)
	}
	if fetch := FetchApprovalPageDescriptor(testApprovalDescriptorUrl, "ua", 1000, 0); fetch.Outcome != ApprovalPageFetchBadUrl {
		t.Errorf("no limit: outcome = %s, want bad-url", fetch.Outcome)
	}
}
