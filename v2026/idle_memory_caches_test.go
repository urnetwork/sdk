package sdk

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

var quietReclaimAnswer = netip.MustParseAddr("192.0.2.31")

// A resolver as the tunnel's DNS keeps it, asking a DoH server on the
// loopback, with its caches registered to go when memory is short.
type quietReclaimResolver struct {
	cache           *connect.DohCache
	requestCount    atomic.Int32
	connectionCount atomic.Int32
}

func newQuietReclaimResolver(t *testing.T) *quietReclaimResolver {
	t.Helper()
	resolver := &quietReclaimResolver{}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resolver.requestCount.Add(1)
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
		builder.AResource(
			dnsmessage.ResourceHeader{Name: question.Name, Class: dnsmessage.ClassINET, TTL: 300},
			dnsmessage.AResource{A: quietReclaimAnswer.As4()},
		)
		response, err := builder.Finish()
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(response)
	}))
	server.EnableHTTP2 = true
	server.Config.ConnState = func(conn net.Conn, state http.ConnState) {
		if state == http.StateNew {
			resolver.connectionCount.Add(1)
		}
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())

	settings := connect.DefaultDohSettings()
	settings.RequestTimeout = 10 * time.Second
	settings.DnsResolverSettings = &connect.DnsResolverSettings{
		EnableLocalDoh:   true,
		LocalDohUrlsIpv4: []string{server.URL},
		TlsConfig:        &tls.Config{RootCAs: roots},
	}
	resolver.cache = connect.NewDohCache(settings)
	t.Cleanup(resolver.cache.Close)
	t.Cleanup(connect.AddMemoryShedder(resolver.cache.ShedMemory))
	return resolver
}

func (self *quietReclaimResolver) assertResolves(t *testing.T, name string, requestCount int32, connectionCount int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	addrs, _ := self.cache.QueryResult(ctx, "A", name)
	if !slices.Contains(addrs, quietReclaimAnswer) {
		t.Fatalf("%s resolved to %v, want %s", name, addrs, quietReclaimAnswer)
	}
	if requests, connections := self.requestCount.Load(), self.connectionCount.Load(); requests != requestCount || connections != connectionCount {
		t.Fatalf("after %s the server had %d requests on %d connections, want %d on %d", name, requests, connections, requestCount, connectionCount)
	}
}

// One quiet attempt of the process's own reclaimer, at the given footprint.
func quietReclaimAt(t *testing.T, runtimeByteCount int64, physicalByteCount int64) {
	t.Helper()
	reclaimer := newMobileMemoryReclaimer()
	reclaimer.sample = func() mobileMemoryReclaimSnapshot {
		return mobileMemoryReclaimSnapshot{
			runtimeByteCount:  runtimeByteCount,
			physicalByteCount: physicalByteCount,
		}
	}
	if result := reclaimer.attempt(); result.outcome != mobileMemoryReclaimed {
		t.Fatalf("the quiet attempt = %+v, want a reclaim", result)
	}
}

// A person reads a page for longer than the quiet delay while the Go runtime
// is over its line, and opens the next page. The quiet reclaim between the two
// used to drop the resolver's answers and close its connections, so the next
// page waited for a new connection and a new answer for every name before it
// could start.
func TestQuietReclaimKeepsWhatTheNextPageNeeds(t *testing.T) {
	resolver := newQuietReclaimResolver(t)
	resolver.assertResolves(t, "page.example.test", 1, 1)

	quietReclaimAt(t, currentMobileRuntimeReclaimTarget()+1, mobilePhysicalPressureByteCount.Load())

	// the name is still known
	resolver.assertResolves(t, "page.example.test", 1, 1)
	// and a new one takes the connection that is already there
	resolver.assertResolves(t, "next.example.test", 2, 1)
}

// The process itself is over its physical line: the caches go too.
func TestQuietReclaimDropsTheCachesOverThePhysicalLine(t *testing.T) {
	resolver := newQuietReclaimResolver(t)
	resolver.assertResolves(t, "page.example.test", 1, 1)

	quietReclaimAt(t, 0, mobilePhysicalPressureByteCount.Load()+1)

	resolver.assertResolves(t, "page.example.test", 2, 2)
}

// The address association table is in no budget, and at its limits it is the
// largest of what a pause could keep. The quiet reclaim drops it (connect's
// TestIpAssocQuietShedDropsTheMatrixAlone has each memory tier's limits); the
// page after the pause builds it anew.
func TestQuietReclaimDropsTheAddressTable(t *testing.T) {
	settings := connect.DefaultIpAssocSettings()
	settings.ActivityGranule = time.Millisecond
	settings.PacketAssociationTime = 10 * time.Second
	settings.ClusterEpoch = 5 * time.Millisecond
	ipAssoc := connect.NewIpAssoc(t.Context(), settings)
	defer ipAssoc.Close()
	site := netip.MustParseAddr("192.0.2.41")
	associate := func() {
		t.Helper()
		for _, addr := range []netip.Addr{site, netip.MustParseAddr("192.0.2.42")} {
			ipAssoc.AddEgressPacket(&connect.IpPath{Version: 4, Protocol: connect.IpProtocolUdp, DestinationIp: addr.AsSlice()})
		}
		for deadline := time.Now().Add(30 * time.Second); len(ipAssoc.GetClusterAddrs(site)) == 0; time.Sleep(time.Millisecond) {
			if deadline.Before(time.Now()) {
				t.Fatal("the two addresses were not associated")
			}
		}
	}
	associate()

	quietReclaimAt(t, currentMobileRuntimeReclaimTarget()+1, mobilePhysicalPressureByteCount.Load())

	if addrs := ipAssoc.GetClusterAddrs(site); 0 < len(addrs) {
		t.Fatalf("the quiet reclaim kept the address table: %v", addrs)
	}
	associate()
}
