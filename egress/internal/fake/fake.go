// Package fake holds the egress's test fakes (AGENT-24): a fake URnetwork api,
// a fake hosted HTTPS proxy and an origin. Nothing here reaches the network
// beyond the listeners it opens, and no key is a real one.
package fake

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// CA is a throwaway certificate authority with one leaf for the given names.
type CA struct {
	PEM  []byte
	Leaf tls.Certificate
}

func NewCA(names ...string) (*CA, error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "egress test ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDer, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	caCert, err := x509.ParseCertificate(caDer)
	if err != nil {
		return nil, err
	}
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	leafTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "egress test proxy"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, name := range names {
		if ip := net.ParseIP(name); ip != nil {
			leafTemplate.IPAddresses = append(leafTemplate.IPAddresses, ip)
		} else {
			leafTemplate.DNSNames = append(leafTemplate.DNSNames, name)
		}
	}
	leafDer, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, err
	}
	return &CA{
		PEM:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDer}),
		Leaf: tls.Certificate{Certificate: [][]byte{leafDer}, PrivateKey: leafKey},
	}, nil
}

func (self *CA) Pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(self.PEM)
	return pool
}

// Upstream is a fake hosted HTTPS proxy: TLS, then CONNECT or absolute-form
// requests, as the real one takes them.
type Upstream struct {
	Listener net.Listener

	mu                 sync.Mutex
	sni                []string
	proxyAuthorization int
	connects           []string
	requests           []string
}

func NewUpstream(ca *CA, addr string) (*Upstream, error) {
	self := &Upstream{}
	config := &tls.Config{
		Certificates: []tls.Certificate{ca.Leaf},
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			self.mu.Lock()
			self.sni = append(self.sni, hello.ServerName)
			self.mu.Unlock()
			return nil, nil
		},
	}
	l, err := tls.Listen("tcp", addr, config)
	if err != nil {
		return nil, err
	}
	self.Listener = l
	go self.serve()
	return self, nil
}

func (self *Upstream) Addr() string { return self.Listener.Addr().String() }

func (self *Upstream) Port() int { return self.Listener.Addr().(*net.TCPAddr).Port }

func (self *Upstream) Close() { self.Listener.Close() }

// SNI is every server name the proxy was dialed with.
func (self *Upstream) SNI() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]string(nil), self.sni...)
}

// ProxyAuthorizations counts requests that reached it with a
// Proxy-Authorization header: the egress's local password must never.
func (self *Upstream) ProxyAuthorizations() int {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.proxyAuthorization
}

func (self *Upstream) Connects() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]string(nil), self.connects...)
}

func (self *Upstream) Requests() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]string(nil), self.requests...)
}

func (self *Upstream) serve() {
	for {
		conn, err := self.Listener.Accept()
		if err != nil {
			return
		}
		go self.handle(conn)
	}
}

func (self *Upstream) handle(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	for {
		req, err := http.ReadRequest(r)
		if err != nil {
			return
		}
		self.mu.Lock()
		if req.Header.Get("Proxy-Authorization") != "" {
			self.proxyAuthorization += 1
		}
		self.mu.Unlock()
		if req.Method == http.MethodConnect {
			self.mu.Lock()
			self.connects = append(self.connects, req.Host)
			self.mu.Unlock()
			target, err := net.DialTimeout("tcp", req.Host, 10*time.Second)
			if err != nil {
				io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
				return
			}
			io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
			done := make(chan struct{}, 2)
			go func() {
				if n := r.Buffered(); 0 < n {
					b, _ := r.Peek(n)
					target.Write(b)
				}
				io.Copy(target, conn)
				if tcp, ok := target.(*net.TCPConn); ok {
					tcp.CloseWrite()
				}
				done <- struct{}{}
			}()
			go func() {
				io.Copy(conn, target)
				if tc, ok := conn.(*tls.Conn); ok {
					tc.CloseWrite()
				}
				done <- struct{}{}
			}()
			<-done
			<-done
			target.Close()
			return
		}
		self.mu.Lock()
		self.requests = append(self.requests, req.Method+" "+req.URL.String())
		self.mu.Unlock()
		if req.URL.Scheme != "http" {
			io.WriteString(conn, "HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n")
			return
		}
		out := req.Clone(req.Context())
		out.RequestURI = ""
		out.Header.Del("Proxy-Authorization")
		out.Header.Del("Proxy-Connection")
		res, err := (&http.Transport{Proxy: nil}).RoundTrip(out)
		if err != nil {
			io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
			return
		}
		err = res.Write(conn)
		res.Body.Close()
		if err != nil || req.Close {
			return
		}
	}
}

// API is a fake URnetwork api: POST /network/auth-client creates a proxy whose
// URL points at the fake upstream; POST /network/remove-client removes it.
type API struct {
	Key        string
	ProxyHost  string
	ProxyPort  int
	ProxyToken string
	RefuseWith string // an auth-client error field to answer with, e.g. "upgrade_required"
	Server     *http.Server
	Listener   net.Listener

	mu      sync.Mutex
	creates []map[string]any
	removes []string
}

func NewAPI(addr string, key string, proxyHost string, proxyPort int) (*API, error) {
	self := &API{Key: key, ProxyHost: proxyHost, ProxyPort: proxyPort, ProxyToken: "tok123"}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	self.Listener = l
	mux := http.NewServeMux()
	mux.HandleFunc("POST /network/auth-client", self.authClient)
	mux.HandleFunc("POST /network/remove-client", self.removeClient)
	self.Server = &http.Server{Handler: mux}
	go self.Server.Serve(l)
	return self, nil
}

func (self *API) URL() string { return "http://" + self.Listener.Addr().String() }

func (self *API) Close() { self.Server.Close() }

func (self *API) Creates() []map[string]any {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]map[string]any(nil), self.creates...)
}

func (self *API) Removes() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]string(nil), self.removes...)
}

func (self *API) authorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer "+self.Key {
		w.WriteHeader(http.StatusUnauthorized)
		return false
	}
	return true
}

// ProxyURL is the https_proxy_url the fake answers with: the token in the
// host name when the host is a name, as the real api gives it.
func (self *API) ProxyURL() string {
	host := self.ProxyHost
	if net.ParseIP(host) == nil && self.ProxyToken != "" && (host == "proxy.test" || strings.HasSuffix(host, ".proxy.test")) {
		host = self.ProxyToken + "." + host
	}
	return fmt.Sprintf("https://%s", net.JoinHostPort(host, fmt.Sprint(self.ProxyPort)))
}

func (self *API) authClient(w http.ResponseWriter, r *http.Request) {
	if !self.authorized(w, r) {
		return
	}
	var args map[string]any
	if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	self.mu.Lock()
	self.creates = append(self.creates, args)
	self.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if self.RefuseWith != "" {
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{self.RefuseWith: true, "message": ""}})
		return
	}
	clientId := "0193f3b0-0000-7000-8000-000000000001"
	json.NewEncoder(w).Encode(map[string]any{
		"client_id": clientId,
		"proxy_config_result": map[string]any{
			"client_id":       clientId,
			"https_proxy_url": self.ProxyURL(),
			"auth_token":      self.ProxyToken,
		},
	})
}

func (self *API) removeClient(w http.ResponseWriter, r *http.Request) {
	if !self.authorized(w, r) {
		return
	}
	var args struct {
		ClientId string `json:"client_id"`
	}
	json.NewDecoder(r.Body).Decode(&args)
	self.mu.Lock()
	self.removes = append(self.removes, args.ClientId)
	self.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, "{}")
}

// Origin is the site a request through the egress reaches.
type Origin struct {
	Listener net.Listener
	Server   *http.Server
}

func NewOrigin(addr string) (*Origin, error) {
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "origin ok %s", r.URL.Path)
	})}
	go s.Serve(l)
	return &Origin{Listener: l, Server: s}, nil
}

func (self *Origin) Addr() string { return self.Listener.Addr().String() }

func (self *Origin) Close() { self.Server.Close() }
