//go:build !ios_extension

package sdk

// A flow the port rule refuses, on the user's own device with the kill switch
// off, through a real DeviceLocal and the multi client it builds:
// a program's own protocol on its tcp port leaves by the local route, and any
// other one is blocked, refused to the app at once, and shown as a row that
// offers "Route locally", whose rule then routes it (connect
// ip_security_local_route.go). The local route dials in the process.

import (
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

func TestRefusedFlowIsBlockedAndOffersRouteLocally(t *testing.T) {
	// as every app builds its device, with a provider: it starts with the kill
	// switch off
	t.Run("a new app device", func(t *testing.T) {
		app := testing_newHostedNeverLocalDevice(t, false, func(settings *DeviceLocalSettings) {
			settings.AllowProvider = true
		})
		testing_requireRefusedFlowBlockedAndOffered(t, app)
	})
	// a device with no provider starts with it on
	t.Run("the kill switch turned off", func(t *testing.T) {
		app := testing_newHostedNeverLocalDevice(t, false)
		app.device.SetRouteLocal(true)
		testing_requireRefusedFlowBlockedAndOffered(t, app)
	})
}

func testing_requireRefusedFlowBlockedAndOffered(t *testing.T, app *testing_hostedNeverLocalDevice) {
	t.Helper()
	device := app.device
	if !device.GetRouteLocal() {
		t.Fatal("the kill switch is on")
	}
	vc := device.OpenBlockActionViewController()
	defer device.CloseViewController(vc)

	refusedIp := net.ParseIP("203.0.113.81")
	// the dials of the local route, the test's independent witness: a device
	// with a provider may dial for itself too, but never the refused address
	refusedDial := func(dialed string) bool {
		return strings.HasPrefix(dialed, refusedIp.String()+":")
	}
	requireDial := func(address string) {
		t.Helper()
		deadline := time.After(5 * time.Second)
		for {
			select {
			case dialed := <-app.localDials:
				if dialed == address {
					return
				}
				if refusedDial(dialed) {
					t.Fatalf("the local route dialed %s, want %s", dialed, address)
				}
			case <-deadline:
				t.Fatalf("the local route did not dial %s", address)
			}
		}
	}
	requireNoRefusedDial := func() {
		t.Helper()
		quiet := time.After(250 * time.Millisecond)
		for {
			select {
			case dialed := <-app.localDials:
				if refusedDial(dialed) {
					t.Fatalf("the local route dialed %s, want no dial", dialed)
				}
			case <-quiet:
				return
			}
		}
	}

	if app.sendSyn(refusedIp, 81) {
		t.Fatal("the refused flow was taken")
	}
	if stats := device.GetPacketStats(); stats.BlockEgressPacketCount != 1 || stats.LocalEgressPacketCount != 0 || stats.RemoteEgressPacketCount != 0 {
		t.Fatalf("block %d local %d remote %d, want the refused flow blocked", stats.BlockEgressPacketCount, stats.LocalEgressPacketCount, stats.RemoteEgressPacketCount)
	}
	select {
	case packet := <-app.received:
		ipPath, err := connect.ParseIpPath(packet)
		if err != nil || ipPath.Protocol != connect.IpProtocolTcp || !ipPath.Rst || !ipPath.SourceIp.Equal(refusedIp) || ipPath.SourcePort != 81 {
			t.Fatalf("delivered %+v (%v), want a reset from the refused destination", ipPath, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the app was not told")
	}
	requireNoRefusedDial()

	// ssh to the same address, as before
	if !app.sendSyn(refusedIp, 22) {
		t.Fatal("ssh was not routed locally")
	}
	requireDial("203.0.113.81:22")

	var refused *BlockAction
	for deadline := time.Now().Add(5 * time.Second); refused == nil && time.Now().Before(deadline); {
		for _, row := range vc.GetBlockActions().getAll() {
			if row.Block && slices.Contains(row.Ips.getAll(), refusedIp.String()) {
				refused = row
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if refused == nil {
		t.Fatal("the refused flow has no row")
	}
	if refused.Reason != BlockActionReasonSecurityPort || !refused.SafetyRule || !refused.OffersRouteLocal {
		t.Fatalf("row reason %q, safety rule %t, offers %t; want a safety rule that offers Route locally", refused.Reason, refused.SafetyRule, refused.OffersRouteLocal)
	}

	// the row's rule
	overrides := NewBlockActionOverrideList()
	overrides.Add(NewRouteLocallyOverride(NewId(), refused.Ips))
	device.SetBlockActionOverrides(overrides)
	if !app.sendSyn(refusedIp, 81) {
		t.Fatal("the rule did not route the refused flow locally")
	}
	requireDial("203.0.113.81:81")

	// the kill switch on: ssh is blocked with the rest, but not by the rule
	device.SetBlockActionOverrides(NewBlockActionOverrideList())
	device.SetRouteLocal(false)
	before := device.GetPacketStats()
	if app.sendSyn(refusedIp, 22) || app.sendSyn(refusedIp, 81) {
		t.Fatal("a refused flow was taken with the kill switch on")
	}
	if after := device.GetPacketStats(); after.BlockEgressPacketCount != before.BlockEgressPacketCount+2 || after.LocalEgressPacketCount != before.LocalEgressPacketCount {
		t.Fatalf("kill switch on: block %d -> %d, local %d -> %d, want both blocked", before.BlockEgressPacketCount, after.BlockEgressPacketCount, before.LocalEgressPacketCount, after.LocalEgressPacketCount)
	}
	// smtp's port 25 is routed locally with the kill switch on too, so its dial
	// comes after any the two refused flows made
	if !app.sendSyn(testing_hostedNeverLocalSmtpIp, 25) {
		t.Fatal("smtp was not routed locally")
	}
	requireDial(net.JoinHostPort(testing_hostedNeverLocalSmtpIp.String(), "25"))
	requireNoRefusedDial()
}
