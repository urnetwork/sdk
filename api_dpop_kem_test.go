package sdk

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"net"
	"net/http"
	"testing"
	"time"
)

// A self-signed server certificate for 127.0.0.1 on curve's key.
func apiKemTestCertificate(t *testing.T, curve elliptic.Curve) (tls.Certificate, *x509.CertPool) {
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "synthetic"},
		NotBefore:             time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2090, 1, 1, 0, 0, 0, 0, time.UTC),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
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
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, roots
}

// One GET through the DPoP transport's TLS rule to a server on curve's key offering groups.
func apiKemTestGet(t *testing.T, curve elliptic.Curve, groups []tls.CurveID) error {
	certificate, roots := apiKemTestCertificate(t, curve)
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{certificate}, CurvePreferences: groups})
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})}
	go server.Serve(listener)
	defer server.Close()
	transport := &apiServiceTlsTransport{transport: &http.Transport{TLSClientConfig: apiServiceTlsConfig(&tls.Config{RootCAs: roots})}}
	defer transport.CloseIdleConnections()
	request, err := http.NewRequest(http.MethodGet, "https://"+listener.Addr().String()+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := transport.RoundTrip(request)
	if err == nil {
		response.Body.Close()
	}
	return err
}

// api's TLS (§6.9): X25519MLKEM768 and a P-384 key connect; X25519 alone or a P-256 key is UNAVAILABLE.
func TestApiDpopTransportTlsRule(t *testing.T) {
	if err := apiKemTestGet(t, elliptic.P384(), nil); err != nil {
		t.Fatalf("p384, mlkem: %v", err)
	}
	if err := apiKemTestGet(t, elliptic.P384(), []tls.CurveID{tls.X25519}); !errors.Is(err, ErrApiServiceTlsUnavailable) {
		t.Fatalf("x25519 alone: %v", err)
	}
	if err := apiKemTestGet(t, elliptic.P256(), nil); !errors.Is(err, ErrApiServiceTlsUnavailable) {
		t.Fatalf("p256: %v", err)
	}
}
