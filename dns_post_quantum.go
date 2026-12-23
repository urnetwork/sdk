//go:build !ios_extension && !sidecar_page

// What the dns screens show of a resolver's key exchange (owner 2026-12-09,
// "Keep it + mark presets"). With post quantum on, a DoH lookup to a resolver
// connect ships, URnetwork's default and the regional bootstrap presets, goes
// out only on a connection that settled on a hybrid key exchange, while a
// resolver the user chose, a preset or personal profile they picked, a server
// of their Custom list or a bootstrap DoH server they named, is used whatever
// its key exchange, and carries its lookups plain when it has no hybrid
// (owner 2026-12-15: "the postquantum dns should be the defaults. however if
// a user adds a custom dns, we must use it, even if it's not post quantum and
// pq is on"; connect net_http_doh_key_exchange.go). The picker labels such a
// preset "Not post-quantum" (DnsPick.PostQuantumKey), and the screens that
// list the DoH servers a user names, the Custom editor's and the bootstrap
// DoH servers', label each such server (GetDnsResolverPostQuantumKey). The
// apps only draw the key.
//
// What a resolver settles on is measured, not learned at run time: a label
// that changed with each lookup would say little, and a resolver that adds
// the hybrid is used by the lookups as soon as it does, whatever its label
// says. TestEveryShippedDohServerHasAMeasuredKeyExchange fails for a server
// this release ships without a measurement.
package sdk

import (
	"slices"

	"github.com/urnetwork/connect"
)

// The key of the label of a resolver whose key exchange is not post-quantum.
const dnsKeyNotPostQuantum = "dns_not_post_quantum"

// By the name its operator serves DoH under (connect.DohTlsServerName for an
// address, the url's host otherwise), whether the resolver settles on a key
// exchange with a post-quantum part (true) or on a plain one (false). Measured
// on 2026-12-09 at 21:26Z, from both ip families where the operator has them,
// with the hello the DoH clients send, Go's, which offers X25519MLKEM768
// first: each true settled on X25519MLKEM768 at every address; each false
// settled on P-384, or on P-256 over tls 1.2, at every address, and refused a
// hello that offered the hybrid alone, so it has none. A name not here is not
// known.
var dnsResolverPostQuantumNames = map[string]bool{
	// the defaults
	"cloudflare-dns.com": true,
	"dns10.quad9.net":    false,
	"doh.dns.sb":         false,
	// the regional bootstrap presets
	"dns.alidns.com":            true,
	"doh.pub":                   false,
	"common.dot.dns.yandex.net": false,
	// the catalog's presets
	"security.cloudflare-dns.com": true,
	"family.cloudflare-dns.com":   true,
	"dns.adguard-dns.com":         true,
	"family.adguard-dns.com":      true,
	"unfiltered.adguard-dns.com":  true,
	"d.adguard-dns.com":           true,
	"dns.nextdns.io":              true,
	"dns.quad9.net":               false,
	"noads.joindns4.eu":           false,
	"protective.joindns4.eu":      false,
	"child.joindns4.eu":           false,
	"child-noads.joindns4.eu":     false,
	"unfiltered.joindns4.eu":      false,
	"freedns.controld.com":        false,
	"dns.controld.com":            false,
	// the operators a user may name
	"dns.google":      true,
	"doh.opendns.com": false,
}

// Whether a DoH url's resolver settles on a post-quantum key exchange, and
// whether that is known (dnsResolverPostQuantumNames). An address no operator
// of connect's serves, a name not measured and a url that does not parse are
// not known.
func dnsResolverPostQuantum(dohUrl string) (postQuantum bool, known bool) {
	host := dnsPresetUrlHost(dohUrl)
	if host == "" {
		return false, false
	}
	name, ok := connect.DohTlsServerName(host)
	if !ok {
		// an address no known operator serves
		return false, false
	}
	postQuantum, known = dnsResolverPostQuantumNames[name]
	return postQuantum, known
}

// The label key of a list of DoH urls: dns_not_post_quantum when every one of
// them is known to settle on a plain key exchange; empty when one settles on
// a hybrid, when one is not known, and for no url.
func dnsResolversPostQuantumKey(dohUrls []string) string {
	if len(dohUrls) == 0 {
		return ""
	}
	if slices.ContainsFunc(dohUrls, func(dohUrl string) bool {
		postQuantum, known := dnsResolverPostQuantum(dohUrl)
		return postQuantum || !known
	}) {
		return ""
	}
	return dnsKeyNotPostQuantum
}

// GetDnsResolverPostQuantumKey is the key of the label a DoH url a user names
// shows in the dns screens: dns_not_post_quantum when its resolver is known to
// settle on a plain key exchange, so with post quantum on the lookups it
// answers are carried plain; empty for a resolver that settles on a hybrid,
// and for one this release does not know.
func GetDnsResolverPostQuantumKey(dohUrl string) string {
	return dnsResolversPostQuantumKey([]string{dohUrl})
}
