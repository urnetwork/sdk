package sdk

import (
	"strings"
	"testing"
)

// The lines the masking benchmarks run over: the shapes of a device's glog
// file, from the commonest (transfer and timing lines with no identifier) to a
// line with ids, an email, an address and a looked-up domain. All synthetic.
var testingMaskBenchmarkLines = []string{
	"I1208 12:00:00.123456   42 transfer.go:1234] [t]send window 128 rtt 23ms backlog 0 drops 0 since 2026-12-08T12:00:00Z\n",
	"I1208 12:00:00.123457   42 ip_remote_multi_client.go:880] [multi]window size 4 expand 0 collapse 0 p50 31ms p90 77ms\n",
	"I1208 12:00:00.123458   42 net_http.go:2733] [net]http parallel GET https://api.bringyour.com = 200 OK\n",
	"I1208 12:00:00.123459   42 device_local.go:455] [device]client 01a25961-bacb-45d7-89cc-9817ca582cac network 01a25961-bacb-45d7-89cc-9817ca582cad up\n",
	"I1208 12:00:00.123460   42 net.go:10] [net]dial 203.0.113.5:443 and [2001:db8::5]:443 for synthetic-site.example.com\n",
	"I1208 12:00:00.123461   42 api.go:10] [api]signed in as synthetic.owner@example.com\n",
	"E1208 12:00:00.123462   42 doh.go:1931] [doh]serve stale A (3 addrs)\n",
	"\tgithub.com/urnetwork/connect.(*Transport).run(0x14000123456)\n",
}

// The cost of masking one line of a log that leaves the device
// (logRedactor.maskLogLine), as the upload masks every glog line: per line of
// the corpus above, and for its plain transfer line alone.
func BenchmarkLogRedactorMaskLogLine(b *testing.B) {
	redactor, err := newLogRedactor()
	if err != nil {
		b.Fatal(err)
	}
	corpusByteCount := 0
	for _, line := range testingMaskBenchmarkLines {
		corpusByteCount += len(line)
	}
	b.Run("corpus", func(b *testing.B) {
		b.SetBytes(int64(corpusByteCount / len(testingMaskBenchmarkLines)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			redactor.maskLogLine(testingMaskBenchmarkLines[i%len(testingMaskBenchmarkLines)])
		}
	})
	b.Run("plain", func(b *testing.B) {
		line := testingMaskBenchmarkLines[0]
		b.SetBytes(int64(len(line)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			redactor.maskLogLine(line)
		}
	})
	b.Run("identifiers", func(b *testing.B) {
		line := "I1208 12:00:00.123463   42 auth.go:287] [auth]client 01a25961-bacb-45d7-89cc-9817ca582cac of synthetic.owner@example.com dialed " +
			strings.Join([]string{"203.0.113.5:443", "synthetic-site.example.com"}, " for ") + "\n"
		b.SetBytes(int64(len(line)))
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			redactor.maskLogLine(line)
		}
	})
}
