//go:build !sidecar_page

package sdk

// The network's own routes for the tun owner (sidecar §17.4, §18.6; D-BRIDGE-12). The tunnel leaves every private and
// shared address outside (tunnel_local_routes.go), and a network's devices have addresses of those ranges, so a
// VPN component adds these routes to the ones it installs: each is more specific than the exclusion it lies in, so the
// system takes it. There are none in a network without Sidecar, whose tunnel is what it was.

import (
	"context"
	"net/netip"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

// App-implemented: called on a Go thread, one call at a time.
type BridgeRoutesChangeListener interface {
	// The routes to have in the tunnel from now on, in place of those told before; an empty list for none.
	BridgeRoutesChanged(routes *BridgeRouteList)
}

// The least time between two calls: some systems set the whole tunnel up again for a route.
const bridgeRoutesChangeInterval = 2 * time.Second

// Calls listener with the routes as they are, unless there are none, and after each change of them, until the answer
// closes. Routes that change and change back are no change.
func (self *DeviceLocal) AddBridgeRoutesChangeListener(listener BridgeRoutesChangeListener) Sub {
	if listener == nil {
		return newSub(func() {})
	}
	return followBridgeRoutes(self.ctx, self.bridgeRoutesSnapshot, func(changed func()) Sub {
		return self.AddBridgeStatusChangeListener(bridgeRoutesStatusListener(changed))
	}, listener.BridgeRoutesChanged)
}

type bridgeRoutesStatusListener func()

func (self bridgeRoutesStatusListener) BridgeStatusChanged(status *BridgeStatus) {
	self()
}

func followBridgeRoutes(ctx context.Context, read func() []netip.Prefix, watch func(changed func()) Sub, tell func(routes *BridgeRouteList)) Sub {
	ctx, cancel := context.WithCancel(ctx)
	news := make(chan struct{}, 1)
	sub := watch(func() {
		select {
		case news <- struct{}{}:
		default:
		}
	})
	go connect.HandleError(func() {
		told := []netip.Prefix{}
		for {
			if routes := read(); !slices.Equal(routes, told) {
				told = slices.Clone(routes)
				trace(func() {
					tell(bridgeRouteListOf(told))
				})
				select {
				case <-ctx.Done():
					return
				case <-time.After(bridgeRoutesChangeInterval):
				}
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-news:
			}
		}
	})
	return newSub(func() {
		cancel()
		sub.Close()
	})
}

func bridgeRouteListOf(prefixes []netip.Prefix) *BridgeRouteList {
	routes := NewBridgeRouteList()
	for _, prefix := range prefixes {
		routes.Add(&BridgeRoute{Prefix: prefix.String()})
	}
	return routes
}
