package sdk

// platform_auth.go — the space's post-quantum check of the platform's servers
// (connect platform_auth.go, PLATFORM-AUTH.md): a PQ-on app checks that its
// connections to the platform's api and connect names end at a server key the
// pinned roots certified. Log mode: it counts what it finds and refuses
// nothing, until a release sets connect.PlatformAuthRefuseFromRelease.

import (
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/urnetwork/connect"
)

// The space's policy, nil for a space of another operator (the space hosts of
// keyExchangeSpaceHosts are the platform's own). The api names are the api
// url's host and its family names, the connect names the platform url's, each
// only under the space's own host: a url a space overrides to another domain
// may lead to another operator's server. The policy starts PQ-off; the device
// sets it from its profile (DeviceLocal.applyPlatformAuthProfile).
func newSpacePlatformAuthPolicy(
	key *NetworkSpaceKey,
	values *NetworkSpaceValues,
	apiUrl string,
	platformUrl string,
	log connect.Logger,
) *connect.PlatformAuthPolicy {
	spaceHost := connect.NormalizeExtenderNetworkHost(spaceHostName(key, values))
	if !slices.Contains(keyExchangeSpaceHosts, spaceHost) {
		return nil
	}
	roots, err := connect.DefaultPlatformAuthRoots()
	if err != nil {
		if log != nil {
			log.Infof("[net]platform auth: the pinned roots did not parse: %s\n", err)
		}
		return nil
	}
	hosts := func(serviceUrl string) []string {
		names := []string{}
		for _, familyUrl := range []string{serviceUrl, familyServiceUrl(serviceUrl, 4), familyServiceUrl(serviceUrl, 6)} {
			parsedUrl, err := url.Parse(familyUrl)
			if err != nil {
				continue
			}
			hostName := connect.NormalizeExtenderNetworkHost(parsedUrl.Hostname())
			if spaceHost == "" || !strings.HasSuffix(hostName, "."+spaceHost) || slices.Contains(names, hostName) {
				continue
			}
			names = append(names, hostName)
		}
		return names
	}
	return connect.NewPlatformAuthPolicy(
		roots,
		hosts(apiUrl),
		hosts(platformUrl),
		// the release this sdk was built as, which the refusal is gated by
		Version,
		connect.DefaultPlatformAuthSettings(),
	)
}

// Logs what the space's check found, for the logs a user sends with feedback:
// connections by outcome.
func logPlatformAuthStats(clientStrategy *connect.ClientStrategy, log connect.Logger) {
	if clientStrategy == nil || clientStrategy.PlatformAuthPolicy() == nil {
		return
	}
	policy := clientStrategy.PlatformAuthPolicy()
	stats := policy.Stats()
	parts := []string{}
	for _, outcome := range connect.PlatformAuthOutcomes {
		if count := stats.Outcomes[outcome]; 0 < count {
			parts = append(parts, outcome+"="+strconv.FormatUint(count, 10))
		}
	}
	log.Infof("[net]platform auth: post quantum=%t %s", policy.PostQuantum(), strings.Join(parts, " "))
}

// Sets the space's check from the device's profile: a PQ-on profile checks,
// a PQ-off one, or none, does not. A hosted device's profile has post-quantum
// encryption forced off (hostedSafePerformanceProfile), so it never checks.
func (self *DeviceLocal) applyPlatformAuthProfile(performanceProfile *PerformanceProfile) {
	if self.clientStrategy == nil {
		return
	}
	postQuantum := performanceProfile != nil && performanceProfile.PostQuantumEncryption && !self.settings.HostedIncompatible
	self.clientStrategy.PlatformAuthPolicy().SetPostQuantum(postQuantum)
}
