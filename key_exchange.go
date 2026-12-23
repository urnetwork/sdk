//go:build !sidecar_page

package sdk

// key_exchange.go — the space's key exchange policy (connect
// net_key_exchange.go): the app's connections to the platform's own servers use
// a key exchange with a post-quantum part, or are closed before anything is sent
// on them.
//
// The policy follows the post quantum setting of the devices of the space
// (PerformanceProfile.PostQuantumEncryption, owner 2026-12-09 D2 and D3): while
// any device of the space has it on, a plain key exchange is never allowed,
// however long the platform answers plain, and the space's DoH lookups take only
// resolvers that settle on the hybrid. With every device's setting off, the
// policy falls back after a minute of plain answers as before. A space with no
// device holds to the default profile's setting, on, apart from the space a
// cloud host shares among its hosted devices, which run without it. The devices'
// own DoH, the tunnel's and the sockets', read their device's setting directly.
// A resolver list with no hybrid resolver, a preset a user chose, is carried
// plain and counted rather than failing (connect net_http_doh_key_exchange.go).

import (
	"crypto/tls"
	"slices"
	"strings"

	"github.com/urnetwork/connect"
)

// The space hosts whose servers are the platform's own, all of which have the
// post-quantum exchange. Another operator's servers may not have it, so a space
// of theirs is not held to it.
var keyExchangeSpaceHosts = []string{
	"bringyour.com",
	"ur.network",
}

// Whether host is one of the platform's own names: a space host of
// keyExchangeSpaceHosts or a name under one. Every server of the platform
// speaks TLS 1.3; another operator's or company's may not.
func platformOwnHost(host string) bool {
	host = connect.NormalizeExtenderNetworkHost(host)
	for _, spaceHost := range keyExchangeSpaceHosts {
		if host == spaceHost || strings.HasSuffix(host, "."+spaceHost) {
			return true
		}
	}
	return false
}

// A tls config for a dial to host that holds a name of the platform's own
// (platformOwnHost) to TLS 1.3, and keeps Go's floor, TLS 1.2, for any other.
// A new config on every call.
func platformHostTlsConfig(host string) *tls.Config {
	if platformOwnHost(host) {
		return &tls.Config{MinVersion: tls.VersionTLS13}
	}
	return &tls.Config{MinVersion: tls.VersionTLS12}
}

// The space's policy, nil for a space of another operator. It holds the api and
// platform hosts, their family names and the gossip host, under the space's own
// host: a url a space overrides to another domain may lead to another operator's
// server.
func newSpaceKeyExchangePolicy(
	key *NetworkSpaceKey,
	values *NetworkSpaceValues,
	apiUrl string,
	platformUrl string,
) *connect.KeyExchangePolicy {
	spaceHost := connect.NormalizeExtenderNetworkHost(spaceHostName(key, values))
	if !slices.Contains(keyExchangeSpaceHosts, spaceHost) {
		return nil
	}
	return connect.NewKeyExchangePolicy(
		spaceEchEdgeHosts(key, values, apiUrl, platformUrl),
		connect.DefaultKeyExchangeSettings(),
	)
}

// The post quantum setting of a space with no device: the default profile's
// (DefaultPostQuantumEncryption), and off for the space a cloud host shares
// among its hosted devices, which run without it
// (DeviceLocal.hostedSafePerformanceProfile).
func spaceDefaultPostQuantumEncryption(hostedIncompatible bool) bool {
	return !hostedIncompatible && DefaultPostQuantumEncryption
}

// Records the post quantum setting of a device of the space, a DeviceLocal or
// the DeviceRemote of an app process, and sets the space's key exchange policy
// from the settings of all of them: post-quantum is required while any device
// of the space has the setting on, since the space's dials and lookups carry
// each device's traffic, and with no device as the default has it
// (spaceDefaultPostQuantumEncryption). The policy reads it at its next check,
// so the next dial and the next lookup hold to it. A nil space ignores it.
func (self *NetworkSpace) setDevicePostQuantumEncryption(device any, postQuantumEncryption bool) {
	if self == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.devicePostQuantumEncryptions == nil {
		self.devicePostQuantumEncryptions = map[any]bool{}
	}
	self.devicePostQuantumEncryptions[device] = postQuantumEncryption
	self.updatePostQuantumRequiredWithLock()
}

// Forgets the setting of a device that closed (setDevicePostQuantumEncryption).
func (self *NetworkSpace) removeDevicePostQuantumEncryption(device any) {
	if self == nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.devicePostQuantumEncryptions, device)
	self.updatePostQuantumRequiredWithLock()
}

// Sets the policy from the devices' settings. Must be called with stateLock:
// the store is an atomic one, which takes no lock and calls nothing, so the
// order of two changes is the order of their stores.
func (self *NetworkSpace) updatePostQuantumRequiredWithLock() {
	required := spaceDefaultPostQuantumEncryption(self.hostedIncompatible)
	if 0 < len(self.devicePostQuantumEncryptions) {
		required = false
		for _, postQuantumEncryption := range self.devicePostQuantumEncryptions {
			required = required || postQuantumEncryption
		}
	}
	self.clientStrategy.KeyExchangePolicy().SetPostQuantumRequired(required)
	// and the post-quantum check of the platform's servers (platform_auth.go)
	self.clientStrategy.PlatformAuthPolicy().SetPostQuantum(required)
}

// Logs what the space's key exchange policy saw, for the logs a user sends with
// feedback: how the platform's servers answered, and how many hellos got no
// answer, whole and in pieces, which tells a network that drops large ones.
// With them, what post quantum held: the plain answers refused only because it
// is on, and the DoH connections it refused and the lookups carried plain
// because none of their resolvers offers the hybrid, by the path of the dial
// (connect net_http_doh_key_exchange.go).
func logKeyExchangeStats(clientStrategy *connect.ClientStrategy, log connect.Logger) {
	if clientStrategy == nil || clientStrategy.KeyExchangePolicy() == nil {
		return
	}
	stats := clientStrategy.KeyExchangePolicy().Stats()
	log.Infof(
		"[net]key exchange: hybrid=%d plain refused=%d allowed=%d older tls refused=%d refused by the platform=%d; hellos whole answered=%d unanswered=%d, in pieces answered=%d unanswered=%d",
		stats.HybridCount,
		stats.PlainRefusedCount,
		stats.PlainAllowedCount,
		stats.OldVersionRefusedCount,
		stats.PlatformRefusedCount,
		stats.DirectAnsweredCount,
		stats.DirectUnansweredCount,
		stats.FragmentedAnsweredCount,
		stats.FragmentedUnansweredCount,
	)
	dohStats := connect.GetDohKeyExchangeStats()
	log.Infof(
		"[net]post quantum on=%t: plain refused past the fallback=%d; doh refused host=%d tun=%d caller=%d unknown=%d, lookups carried plain for no hybrid resolver host=%d tun=%d caller=%d unknown=%d",
		clientStrategy.KeyExchangePolicy().PostQuantumRequired(),
		stats.PlainRequiredRefusedCount,
		dohStats.HostRefusedCount,
		dohStats.TunRefusedCount,
		dohStats.CallerRefusedCount,
		dohStats.UnknownRefusedCount,
		dohStats.HostPlainLookupCount,
		dohStats.TunPlainLookupCount,
		dohStats.CallerPlainLookupCount,
		dohStats.UnknownPlainLookupCount,
	)
}
