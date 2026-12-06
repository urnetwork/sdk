package sdk

// key_exchange.go — the space's key exchange policy (connect
// net_key_exchange.go): the app's connections to the platform's own servers use
// a key exchange with a post-quantum part, or are closed before anything is sent
// on them.

import (
	"slices"

	"github.com/urnetwork/connect/v2026"
)

// The space hosts whose servers are the platform's own, all of which have the
// post-quantum exchange. Another operator's servers may not have it, so a space
// of theirs is not held to it.
var keyExchangeSpaceHosts = []string{
	"bringyour.com",
	"ur.network",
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

// Logs what the space's key exchange policy saw, for the logs a user sends with
// feedback: how the platform's servers answered, and how many hellos got no
// answer, whole and in pieces, which tells a network that drops large ones.
func logKeyExchangeStats(clientStrategy *connect.ClientStrategy, log connect.Logger) {
	if clientStrategy == nil || clientStrategy.KeyExchangePolicy() == nil {
		return
	}
	stats := clientStrategy.KeyExchangePolicy().Stats()
	log.Infof(
		"[net]key exchange: hybrid=%d plain refused=%d allowed=%d refused by the platform=%d; hellos whole answered=%d unanswered=%d, in pieces answered=%d unanswered=%d",
		stats.HybridCount,
		stats.PlainRefusedCount,
		stats.PlainAllowedCount,
		stats.PlatformRefusedCount,
		stats.DirectAnsweredCount,
		stats.DirectUnansweredCount,
		stats.FragmentedAnsweredCount,
		stats.FragmentedUnansweredCount,
	)
}
