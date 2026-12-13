package sdk

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The spaces of the platform's own hosts hold their api, platform and gossip
// names to a post-quantum key exchange. A url moved to another domain is not
// theirs to hold, and another operator's space holds none.
func TestSpaceKeyExchangePolicyHoldsThePlatformsOwnNames(t *testing.T) {
	newPolicy := func(key *NetworkSpaceKey, values *NetworkSpaceValues) *connect.KeyExchangePolicy {
		return newSpaceKeyExchangePolicy(key, values, ServiceUrl(key, values, "https", "api"), ServiceUrl(key, values, "wss", "connect"))
	}
	for _, hostName := range []string{"bringyour.com", "ur.network", "BringYour.com."} {
		key := NewNetworkSpaceKey(hostName, "main")
		policy := newPolicy(key, &NetworkSpaceValues{})
		host := strings.ToLower(strings.TrimSuffix(hostName, "."))
		for _, service := range []string{"api", "api-v4", "api-v6", "connect", "connect-v4", "connect-v6", "gossip"} {
			name := service + "." + host
			if err := policy.Check(name, tls.X25519); !errors.Is(err, connect.ErrKeyExchangeNotPostQuantum) {
				t.Errorf("%s: a plain key exchange: %v, want a refusal", name, err)
			}
			if err := policy.Check(name, tls.X25519MLKEM768); err != nil {
				t.Errorf("%s: a hybrid is refused: %v", name, err)
			}
		}
		for _, name := range []string{host, "example.com", "api." + host + ".example.com", ""} {
			if policy.Applies(name) {
				t.Errorf("%s is held", name)
			}
		}
	}

	// the names of a space's own environment
	beta := newPolicy(NewNetworkSpaceKey("bringyour.com", "beta"), &NetworkSpaceValues{})
	if !beta.Applies("beta-connect.bringyour.com") || beta.Applies("connect.bringyour.com") {
		t.Error("an environment does not hold exactly its own names")
	}
	// a space moved to one of the hosts
	moved := newPolicy(NewNetworkSpaceKey("old.example", "main"), &NetworkSpaceValues{MigrationHostName: "ur.network"})
	if !moved.Applies("connect.ur.network") {
		t.Error("a space moved to a held host is not held")
	}
	// an overridden url
	key := NewNetworkSpaceKey("ur.network", "main")
	overridden := newSpaceKeyExchangePolicy(key, &NetworkSpaceValues{}, "https://api.other.example", ServiceUrl(key, &NetworkSpaceValues{}, "wss", "connect"))
	if overridden.Applies("api.other.example") || !overridden.Applies("connect.ur.network") {
		t.Error("an overridden url is held, or a kept one is not")
	}
	for _, hostName := range []string{"space.example", "bringyour.com.example", "notur.network", "test", ""} {
		if policy := newPolicy(NewNetworkSpaceKey(hostName, "main"), &NetworkSpaceValues{}); policy != nil {
			t.Errorf("a space of %q is held", hostName)
		}
	}
}

// A space's strategy has the policy, and so has every strategy derived from it,
// so a device of a space with one is held too and they share what they saw.
func TestNetworkSpaceStrategiesHaveTheKeyExchangePolicy(t *testing.T) {
	previousHosts := keyExchangeSpaceHosts
	// a host that is nobody's, so nothing is dialed
	keyExchangeSpaceHosts = []string{"held.invalid"}
	t.Cleanup(func() {
		keyExchangeSpaceHosts = previousHosts
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	held := newNetworkSpace(ctx, *NewNetworkSpaceKey("held.invalid", "main"), NetworkSpaceValues{}, t.TempDir())
	policy := held.clientStrategy.KeyExchangePolicy()
	if policy == nil || !policy.Applies("api.held.invalid") || !policy.Applies("connect.held.invalid") {
		t.Fatal("the space's strategy has no policy")
	}
	hosted := held.newHostedClientStrategy(nil)
	defer hosted.Close()
	if hosted.KeyExchangePolicy() != policy || held.derivedClientStrategySettings().KeyExchangePolicy != policy {
		t.Error("a derived strategy has another policy")
	}
	other := newNetworkSpace(ctx, *NewNetworkSpaceKey("space.invalid", "main"), NetworkSpaceValues{}, t.TempDir())
	if other.clientStrategy.KeyExchangePolicy() != nil {
		t.Error("another operator's space has a policy")
	}
}

// The line in the logs a user sends with feedback has every count and no name.
func TestLogKeyExchangeStats(t *testing.T) {
	lines := []string{}
	log := testKeyExchangeLogger{Logger: connect.DefaultLogger(), lines: &lines}
	settings := connect.DefaultClientStrategySettings()
	policy := connect.NewKeyExchangePolicy([]string{"api.space.example"}, connect.DefaultKeyExchangeSettings())
	settings.KeyExchangePolicy = policy
	strategy := connect.NewClientStrategy(t.Context(), settings)
	defer strategy.Close()
	_ = policy.Check("api.space.example", tls.X25519MLKEM768)
	_ = policy.Check("api.space.example", tls.X25519MLKEM768)
	_ = policy.Check("api.space.example", tls.X25519)
	logKeyExchangeStats(strategy, log)
	// the second line says what post quantum held
	if len(lines) != 2 ||
		!strings.Contains(lines[0], "hybrid=2 plain refused=1 allowed=0") ||
		!strings.Contains(lines[1], "post quantum on=false: plain refused past the fallback=0; doh refused host=") ||
		strings.Contains(strings.Join(lines, " "), "space.example") {
		t.Errorf("lines %q", lines)
	}

	// without a policy nothing is logged
	plain := connect.NewClientStrategy(t.Context(), connect.DefaultClientStrategySettings())
	defer plain.Close()
	logKeyExchangeStats(plain, log)
	logKeyExchangeStats(nil, log)
	if len(lines) != 2 {
		t.Errorf("lines %q", lines)
	}
}

// Records the info lines.
type testKeyExchangeLogger struct {
	connect.Logger
	lines *[]string
}

func (self testKeyExchangeLogger) Infof(format string, args ...any) {
	*self.lines = append(*self.lines, fmt.Sprintf(format, args...))
}
