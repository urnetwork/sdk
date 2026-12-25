package sdk

// network_space_strategy.go -- a strategy beside the space's own that dials as
// the space does: a local Sidecar's, whose core makes one for its own clients
// (sidecar.go). Without it the app reached the platform through the person's
// extenders, VLESS server, DoH servers or proxy while its Sidecar went by
// connect's defaults, so on a network where only those work the Bot, Burner
// and Team screens never connected, and a person who asked for extenders
// alone was dialed directly for.
//
// The strategy is built from the settings in force (derivedClientStrategySettings)
// and then follows the space: what changes a running space's strategy, its
// custom extenders, VLESS servers, bootstrap DoH servers and always use
// extenders, is put on each strategy that follows it as well.
//
// The Sidecar's requests to the platform's services (api, evs, gkm) take the
// space's resolver and proxy. They take no extender or VLESS server: they are
// the core's own http client's (sidecar api_transport_connect.go), which holds
// their TLS to post-quantum groups, and an extender forwards only the hosts its
// operator allows.

import (
	"context"
	"maps"
	"net/netip"
	"slices"
	"sync"

	"github.com/urnetwork/connect"
)

// The strategies that follow a space's, under a lock of their own: a change of
// the account's always use extenders comes from writers that may hold locks.
type spaceStrategyFollowers struct {
	lock       sync.Mutex
	strategies map[*connect.ClientStrategy]bool
}

func (self *spaceStrategyFollowers) add(strategy *connect.ClientStrategy) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.strategies == nil {
		self.strategies = map[*connect.ClientStrategy]bool{}
	}
	self.strategies[strategy] = true
}

func (self *spaceStrategyFollowers) remove(strategy *connect.ClientStrategy) {
	self.lock.Lock()
	defer self.lock.Unlock()
	delete(self.strategies, strategy)
}

func (self *spaceStrategyFollowers) list() []*connect.ClientStrategy {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Collect(maps.Keys(self.strategies))
}

// Puts the space's settings in force on `strategy` and, until ctx ends, every
// later change of them. A strategy the caller built from
// derivedClientStrategySettings has the rest already.
func (self *NetworkSpace) followClientStrategy(ctx context.Context, strategy *connect.ClientStrategy) {
	if self == nil || self.clientStrategy == nil || strategy == nil {
		return
	}
	self.strategyFollowers.add(strategy)
	context.AfterFunc(ctx, func() {
		self.strategyFollowers.remove(strategy)
	})
	// after it follows, so a change in between is put on it twice rather than missed
	strategy.SetVlessConfigs(self.clientStrategy.VlessConfigs())
	strategy.SetCustomExtenders(self.clientStrategy.CustomExtenders())
	strategy.SetAlwaysUseExtenders(self.clientStrategy.AlwaysUseExtenders())
}

// Calls `apply` with the space's strategy and each that follows it, with no
// lock held.
func (self *NetworkSpace) eachClientStrategy(apply func(strategy *connect.ClientStrategy)) {
	if self.clientStrategy != nil {
		apply(self.clientStrategy)
	}
	for _, strategy := range self.strategyFollowers.list() {
		apply(strategy)
	}
}

// See connect ClientStrategy.SetInternalDohSettings.
func (self *NetworkSpace) setInternalDohSettings(values *NetworkSpaceValues) {
	self.eachClientStrategy(func(strategy *connect.ClientStrategy) {
		strategy.SetInternalDohSettings(spaceControlDohSettings(values))
	})
}

// See connect ClientStrategy.SetVlessConfigs.
func (self *NetworkSpace) setVlessConfigs(vlessConfigs []*connect.VlessConfig) {
	self.eachClientStrategy(func(strategy *connect.ClientStrategy) {
		strategy.SetVlessConfigs(vlessConfigs)
	})
}

// See connect ClientStrategy.SetCustomExtenders.
func (self *NetworkSpace) setCustomExtenders(extenderIpSecrets map[netip.Addr]string) {
	self.eachClientStrategy(func(strategy *connect.ClientStrategy) {
		strategy.SetCustomExtenders(extenderIpSecrets)
	})
}

// See connect ClientStrategy.SetAlwaysUseExtenders.
func (self *NetworkSpace) setAlwaysUseExtenders(alwaysUseExtenders bool) {
	self.eachClientStrategy(func(strategy *connect.ClientStrategy) {
		strategy.SetAlwaysUseExtenders(alwaysUseExtenders)
	})
}

// Puts the device's always use extenders on the strategy it dials by: the
// space's, and with it each that follows, or a strategy of the device's own.
func (self *DeviceLocal) setStrategyAlwaysUseExtenders(alwaysUseExtenders bool) {
	if self.networkSpace != nil && self.networkSpace.clientStrategy == self.clientStrategy {
		self.networkSpace.setAlwaysUseExtenders(alwaysUseExtenders)
		return
	}
	self.clientStrategy.SetAlwaysUseExtenders(alwaysUseExtenders)
}
