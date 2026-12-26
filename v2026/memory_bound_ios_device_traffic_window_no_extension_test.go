//go:build !ios_extension

// The tests of memory_bound_ios_device_traffic_window_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of memory_bound_ios_device_traffic_window_test.go
// builds there.
package sdk

import (
	"fmt"
	"net/netip"
	"slices"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

// What the iOS policy's per-entry bounds leave the screens. A block action
// lists the addresses and names an override matched first, then the others, at
// most 16 of each, and counts the rest, and the lists and counts cross the
// device rpc to the app and reach the split rules row; a dns lookup lists the
// first 8 addresses of its answer and still counts every record. A device on
// the default settings keeps every one.
func TestMemoryBoundIosDeviceTrafficWindowsListTheFirstValuesAndCountTheRest(t *testing.T) {
	clusterIps := []netip.Addr{}
	clusterHosts := []string{}
	for i := range 40 {
		clusterIps = append(clusterIps, memoryBoundIosDeviceWindowsAddr(i))
		clusterHosts = append(clusterHosts, fmt.Sprintf("n%02d.cluster.example", i))
	}
	matchedIps := []netip.Addr{}
	matchedHosts := []string{}
	for i := range 3 {
		matchedIps = append(matchedIps, memoryBoundIosDeviceWindowsAddr(256+i))
	}
	for i := range 20 {
		matchedHosts = append(matchedHosts, fmt.Sprintf("m%02d.cluster.example", i))
	}
	answerAddrs := []netip.Addr{}
	for i := range 20 {
		answerAddrs = append(answerAddrs, memoryBoundIosDeviceWindowsAddr(512+i))
	}
	strs := func(list *StringList) []string {
		if list == nil {
			return nil
		}
		return list.getAll()
	}
	addrStrs := func(addrs []netip.Addr) []string {
		values := []string{}
		for _, addr := range addrs {
			values = append(values, addr.String())
		}
		return values
	}
	equal := func(what string, got []string, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", what, got, want)
		}
	}

	for _, c := range []struct {
		name     string
		settings *DeviceLocalSettings
		bounded  bool
	}{
		{name: "ios", settings: memoryBoundIosDeviceSettings(), bounded: true},
		{name: "default", settings: defaultDeviceLocalSettingsForPlatform("linux"), bounded: false},
	} {
		device := newMemoryBoundIosDeviceWindowsDevice()
		device.settings = c.settings
		device.updateBlockActions([]*connect.BlockAction{{
			Time:         time.Now(),
			Ips:          clusterIps,
			Hosts:        clusterHosts,
			MatchedIps:   matchedIps,
			MatchedHosts: matchedHosts,
			Block:        true,
			PacketCount:  1,
			ByteCount:    1500,
			Reason:       BlockActionReasonSecurityPort,
		}})
		device.updateDnsLookups([]*connect.DnsLookup{{
			Time:        time.Now(),
			Name:        "many.window.example",
			Type:        dnsmessage.TypeA,
			Answered:    true,
			Rcode:       dnsmessage.RCodeSuccess,
			Addrs:       answerAddrs,
			AnswerCount: len(answerAddrs),
			Source:      connect.DnsLookupSourceResolver,
		}})
		window := device.GetBlockActions()
		if window.BlockActions.Len() != 1 {
			t.Fatalf("%s: %d block actions, want 1", c.name, window.BlockActions.Len())
		}
		action := window.BlockActions.Get(0)
		row := blockActionRow(newBlockActionRpc(action).toBlockAction())
		lookups := device.GetDnsLookups().DnsLookups
		if lookups.Len() != 1 {
			t.Fatalf("%s: %d dns lookups, want 1", c.name, lookups.Len())
		}
		appLookup := newDnsLookupWindowRpc(device.GetDnsLookups()).toDnsLookupWindow().DnsLookups.Get(0)
		for _, got := range []*BlockAction{action, row} {
			if c.bounded {
				// the 3 matched addresses, then 13 of the others; the first 16
				// matched names, then none of the others
				equal(c.name+" matched ips", strs(got.MatchedIps), addrStrs(matchedIps))
				equal(c.name+" ips", strs(got.Ips), addrStrs(clusterIps[:13]))
				equal(c.name+" matched hosts", strs(got.MatchedHosts), matchedHosts[:16])
				equal(c.name+" hosts", strs(got.Hosts), []string{})
				if got.OmittedIpCount != 27 || got.OmittedHostCount != 44 {
					t.Errorf("%s: omitted %d ips and %d hosts, want 27 and 44", c.name, got.OmittedIpCount, got.OmittedHostCount)
				}
			} else {
				equal(c.name+" matched ips", strs(got.MatchedIps), addrStrs(matchedIps))
				equal(c.name+" ips", strs(got.Ips), addrStrs(clusterIps))
				equal(c.name+" matched hosts", strs(got.MatchedHosts), matchedHosts)
				equal(c.name+" hosts", strs(got.Hosts), clusterHosts)
				if got.OmittedIpCount != 0 || got.OmittedHostCount != 0 {
					t.Errorf("%s: omitted %d ips and %d hosts, want none", c.name, got.OmittedIpCount, got.OmittedHostCount)
				}
			}
		}
		if !row.SafetyRule || row.Reason != BlockActionReasonSecurityPort || row.PacketCount != 1 || row.ByteCount != 1500 {
			t.Errorf("%s: the row lost the action's reading: %+v", c.name, row)
		}
		for _, got := range []*DnsLookup{lookups.Get(0), appLookup} {
			want := addrStrs(answerAddrs)
			if c.bounded {
				want = want[:8]
			}
			equal(c.name+" lookup addrs", strs(got.Addrs), want)
			if got.AnswerCount != len(answerAddrs) || got.Result != DnsLookupResultAnswered {
				t.Errorf("%s: lookup answer count %d and result %s, want %d and %s",
					c.name, got.AnswerCount, got.Result, len(answerAddrs), DnsLookupResultAnswered)
			}
		}
	}
}
