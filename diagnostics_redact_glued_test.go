package sdk

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
)

// An address glued onto the text around it is masked in the redacted export
// and in a masked file: after a colon or a dot, after or before letters, in
// the forms %+v prints, beside another address, and as the byte list fmt
// prints. The patterns begin at a word boundary, so a letter or an underscore
// touching a dotted quad kept it whole, and an ipv6 address glued onto a word
// was masked from its second group, leaving the first (2026-12-09 review).
func TestRedactorMasksGluedAddresses(t *testing.T) {
	redactor, err := newLogRedactor()
	if err != nil {
		t.Fatalf("newLogRedactor: %v", err)
	}
	addr := func(text string) string {
		return redactor.token("<addr:", netip.MustParseAddr(text).Unmap().String())
	}
	type endpoint struct {
		Ip   netip.Addr
		Port int
	}
	udp4 := net.UDPAddr{IP: net.ParseIP("192.0.2.7"), Port: 443}
	for _, test := range []struct {
		in   string
		want string
	}{
		// after a colon or a dot
		{in: "host:192.0.2.1", want: "host:" + addr("192.0.2.1")},
		{in: "addr.192.0.2.1", want: "addr." + addr("192.0.2.1")},
		{in: "edge-1:192.0.2.1", want: "edge-1:" + addr("192.0.2.1")},
		{in: "a:b:192.0.2.5", want: "a:b:" + addr("192.0.2.5")},
		{in: "x=0xdeadbeef:192.0.2.6", want: "x=0xdeadbeef:" + addr("192.0.2.6")},
		{in: "addr:2001:db8::1", want: "addr:" + addr("2001:db8::1")},
		{in: "IP:::ffff:192.0.2.9", want: "IP:" + addr("192.0.2.9")},
		{in: "host:[2001:db8::1]:443", want: "host:" + addr("2001:db8::1")},
		// touching letters or an underscore
		{in: "abc192.0.2.1", want: "abc" + addr("192.0.2.1")},
		{in: "peer_192.0.2.1_up", want: "peer_" + addr("192.0.2.1") + "_up"},
		{in: "via192.0.2.1ms", want: "via" + addr("192.0.2.1") + "ms"},
		{in: "en0.192.0.2.4", want: "en0." + addr("192.0.2.4")},
		{in: "deadbeef2001:db8::3", want: "deadbeef" + addr("2001:db8::3")},
		{in: "via2001:db8::1 up", want: "via" + addr("2001:db8::1") + " up"},
		{in: "id2001::7", want: "id" + addr("2001::7")},
		{in: "xfdab:cdef::1", want: "x" + addr("fdab:cdef::1")},
		// a word before a colon is a label unless it ends in the first group
		// of an address on the wire
		{in: "Remote:2001:db8::1", want: "Remote:" + addr("2001:db8::1")},
		{in: "Interface:fe80::1 eth0:fe80::2", want: "Interface:" + addr("fe80::1") + " eth0:" + addr("fe80::2")},
		{in: "0xdeadbeef:2001:db8::1", want: "0xdeadbeef:" + addr("2001:db8::1")},
		{in: "deadbeefcafe:db8::4 up", want: "deadbeefcafe:" + addr("db8::4") + " up"},
		// what %+v prints
		{in: fmt.Sprintf("%+v", endpoint{Ip: netip.MustParseAddr("192.0.2.2"), Port: 443}), want: "{Ip:" + addr("192.0.2.2") + " Port:443}"},
		{in: fmt.Sprintf("%+v", endpoint{Ip: netip.MustParseAddr("2001:db8::2"), Port: 443}), want: "{Ip:" + addr("2001:db8::2") + " Port:443}"},
		{in: fmt.Sprintf("%+v", struct{ A net.UDPAddr }{A: udp4}), want: "{A:{IP:" + addr("192.0.2.7") + " Port:443 Zone:}}"},
		// beside another address
		// 1.198.51.100 overlaps both, as the server's and the lb's scans read it
		{in: "peers 192.0.2.1.198.51.100.7", want: "peers " + addr("192.0.2.1") + addr("1.198.51.100") + addr("198.51.100.7")},
		{in: "peers 192.0.2.1:198.51.100.7", want: "peers " + addr("192.0.2.1") + ":" + addr("198.51.100.7")},
		{in: "peers 192.0.2.1:443:198.51.100.7", want: "peers " + addr("192.0.2.1") + ":" + addr("198.51.100.7")},
		// the byte list fmt prints
		{in: "{tcp [0 0 0 0] 0 [192 0 2 34] 443 }", want: "{tcp [0 0 0 0] 0 " + addr("192.0.2.34") + " 443 }"},
	} {
		for _, redact := range []func(string) string{redactor.redactLine, redactor.maskLogLine} {
			if got := redact(test.in); got != test.want {
				t.Errorf("redacting %q\n got %q\nwant %q", test.in, got, test.want)
			}
		}
	}
}

// Addresses that overlap are each masked, as the server's and the lb's scans
// grow a match over every address that starts inside it and ends past it
// (warp nginx_test.go TestScrubAddrsScrubsOverlappingAddresses, written as
// this redactor's tokens): `1.25.3.192.0.2.1` holds `1.25.3.192` and
// `192.0.2.1`, and the pattern took the first, leaving `.0.2.1`
// (2026-12-09 second review).
func TestRedactorMasksOverlappingAddresses(t *testing.T) {
	redactor, err := newLogRedactor()
	if err != nil {
		t.Fatalf("newLogRedactor: %v", err)
	}
	addr := func(text string) string {
		return redactor.token("<addr:", netip.MustParseAddr(text).Unmap().String())
	}
	for _, test := range []struct {
		in   string
		want string
	}{
		{in: "nginx/1.25.3.192.0.2.1", want: "nginx/" + addr("1.25.3.192") + addr("192.0.2.1")},
		{in: "version 1.2.3.4.5", want: "version " + addr("1.2.3.4") + addr("2.3.4.5")},
		{in: "peers 1.2.3.4.5.6.7", want: "peers " + addr("1.2.3.4") + addr("4.5.6.7")},
		{in: "peers 10.0.0.4:80.10.0.0.5", want: "peers " + addr("10.0.0.4") + ":" + addr("80.10.0.0") + addr("10.0.0.5")},
		{in: "peers 1:2:3:4:5:6:7:8:9", want: "peers " + addr("1:2:3:4:5:6:7:8") + addr("2:3:4:5:6:7:8:9")},
		{in: "peers 1:2:3:4:5:6:7:8.1.2.3", want: "peers " + addr("1:2:3:4:5:6:7:8") + addr("2:3:4:5:6:7:8.1.2.3")},
	} {
		for _, redact := range []func(string) string{redactor.redactLine, redactor.maskLogLine} {
			if got := redact(test.in); got != test.want {
				t.Errorf("redacting %q\n got %q\nwant %q", test.in, got, test.want)
			}
		}
	}
}

// Text glued like a dotted quad that holds none is left as written: a quad
// inside a longer number, versions, and a byte past its range.
func TestRedactorKeepsGluedQuadLookalikes(t *testing.T) {
	redactor, err := newLogRedactor()
	if err != nil {
		t.Fatalf("newLogRedactor: %v", err)
	}
	for _, line := range []string{
		"go1.27.5 v1.27 build 1192.0.2.1 and 192.0.2.1234",
		"abc999.0.2.1 x256.0.2.1y",
	} {
		if got := redactor.redactLine(line); got != line {
			t.Errorf("rewrote a lookalike\n got %q\nwant %q", got, line)
		}
	}
}

// An id glued to an address, which connect does not take for an id while the
// address follows it, is masked once the address is (2026-12-09 second review,
// as the server's and the lb's scrubs do): both the redacted export and the
// upload write its token, and no part of it.
func TestRedactorMasksAnIdGluedToAnAddress(t *testing.T) {
	redactor, err := newLogRedactor()
	if err != nil {
		t.Fatalf("newLogRedactor: %v", err)
	}
	for _, line := range []string{
		"I1208 12:00:00.000000 1 api.go:10] [api]GET /x/01234567-89ab-cdef-0123-456789abcdef192.0.2.1 404",
		"I1208 12:00:00.000000 1 api.go:10] [api]peer=01234567-89ab-cdef-0123-456789abcdef2001:db8::1 up",
	} {
		for _, c := range []struct {
			name   string
			redact func(string) string
		}{
			{name: "redactLine", redact: redactor.redactLine},
			{name: "maskLogLine", redact: redactor.maskLogLine},
		} {
			got := c.redact(line)
			for _, part := range []string{"01234567", "89ab-cdef", "456789abcdef", "192.0.2", "2001:db8"} {
				if strings.Contains(got, part) {
					t.Errorf("%s(%q) = %q keeps %q", c.name, line, got, part)
				}
			}
			if !strings.Contains(got, "<id:") {
				t.Errorf("%s(%q) = %q has no id token", c.name, line, got)
			}
		}
	}
}
