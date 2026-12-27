//go:build !sidecar_page

package sdk

import (
	"context"
	"net/netip"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// The tun owner hears the routes there are, a burst as its last state, nothing for what changed back, and nothing after
// its close.
func TestBridgeRoutesAreToldOncePerChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stateLock := sync.Mutex{}
		routes := []netip.Prefix{}
		told := []string{}
		changed := func() {}
		read := func() []netip.Prefix {
			stateLock.Lock()
			defer stateLock.Unlock()
			return routes
		}
		set := func(prefixes ...string) {
			stateLock.Lock()
			routes = []netip.Prefix{}
			for _, prefix := range prefixes {
				routes = append(routes, netip.MustParsePrefix(prefix))
			}
			stateLock.Unlock()
			changed()
		}
		take := func() []string {
			stateLock.Lock()
			defer stateLock.Unlock()
			taken := told
			told = []string{}
			return taken
		}
		sub := followBridgeRoutes(context.Background(), read, func(news func()) Sub {
			changed = news
			return newSub(func() {})
		}, func(list *BridgeRouteList) {
			text := ""
			for i := range list.Len() {
				text += list.Get(i).Prefix + " "
			}
			stateLock.Lock()
			defer stateLock.Unlock()
			told = append(told, text)
		})
		settle := func() []string {
			time.Sleep(10 * time.Second)
			synctest.Wait()
			return take()
		}
		connect.AssertEqual(t, []string{}, settle())

		set("100.64.1.2/32")
		connect.AssertEqual(t, []string{"100.64.1.2/32 "}, settle())

		set("100.64.1.2/32", "100.64.1.3/32")
		synctest.Wait()
		set("100.64.1.0/24", "10.1.0.0/16")
		set("100.64.1.0/24")
		connect.AssertEqual(t, []string{"100.64.1.2/32 100.64.1.3/32 ", "100.64.1.0/24 "}, settle())

		set("100.64.2.0/24")
		synctest.Wait()
		set()
		set("100.64.2.0/24")
		connect.AssertEqual(t, []string{"100.64.2.0/24 "}, settle())

		set()
		connect.AssertEqual(t, []string{""}, settle())
		sub.Close()
		set("100.64.1.0/24")
		connect.AssertEqual(t, 0, len(settle()))
	})
}

// No address, or none that can be read, is not known, where a device exports no whole block: nil to the bridge, for which
// an empty list says that there are none to leave out.
func TestNoLocalAddressIsNotKnown(t *testing.T) {
	list := func(addresses ...string) *StringList {
		list := NewStringList()
		list.addAll(addresses...)
		return list
	}
	for _, unknown := range []*StringList{nil, list(), list("", "eth0", "192.168.1.300")} {
		if addresses := bridgeLocalAddressesOf(unknown); addresses != nil {
			t.Errorf("%v reads as known: %v", unknown, addresses)
		}
	}
	addresses := bridgeLocalAddressesOf(list("192.168.1.1", "nothing", "::ffff:192.168.1.7"))
	if len(addresses) != 2 || addresses[0] != netip.MustParseAddr("192.168.1.1") || addresses[1] != netip.MustParseAddr("192.168.1.7") {
		t.Errorf("read as %v", addresses)
	}
}
