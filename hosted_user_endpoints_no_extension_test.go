//go:build !ios_extension

// The tests of hosted_user_endpoints_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of hosted_user_endpoints_test.go
// builds there.
package sdk

import (
	"context"
	"net/netip"
	"reflect"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

// The space a cloud host shares among its hosted devices refuses every
// setting that names an endpoint, with the hosted-incompatible no-op: the
// bootstrap DoH servers, the extender settings (dns name, gossip url, manual
// hosts) and an import of a share, which would add its addresses and settings.
// Nothing is saved or applied, and the getters report the built-in values.
// Its own strategy refuses a custom extender and a bootstrap DoH server set on
// it directly. An ordinary space takes the same import
// (TestExtenderViewControllerImportsOwnShare).
func TestPlatformNetworkSpaceRefusesUserEndpointSettings(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	connectSettings := connect.DefaultConnectSettings()
	connectSettings.Log = connect.NewNoopLogger()
	platformSpace := NewPlatformNetworkSpace(ctx, "main", "space.example", connectSettings)
	defer platformSpace.close()
	if platformSpace.extenderDirectory == nil {
		t.Fatal("the platform space has no extender directory")
	}

	dohUrls := NewStringList()
	dohUrls.Add("https://192.0.2.53/dns-query")
	if errorId := platformSpace.SetControlDohUrls(dohUrls); errorId != "" {
		t.Fatalf("error id = %q, expected the hosted-incompatible no-op", errorId)
	}
	if savedDohUrls := platformSpace.GetControlDohUrls(); savedDohUrls.Len() != 0 {
		t.Fatalf("the platform space saved %d bootstrap DoH servers", savedDohUrls.Len())
	}
	platformSpace.clientStrategy.SetInternalDohSettings(connect.ControlDohSettings(
		[]string{"https://192.0.2.53/dns-query"},
		nil,
	))
	if remoteDohUrls := platformSpace.clientStrategy.DohSettings().DnsResolverSettings.RemoteDohUrlsIpv4; slices.Contains(remoteDohUrls, "https://192.0.2.53/dns-query") {
		t.Fatal("the platform space's strategy took a bootstrap DoH server set on it")
	}
	platformSpace.clientStrategy.SetCustomExtenders(map[netip.Addr]string{
		netip.MustParseAddr("198.51.100.7"): "synthetic-secret",
	})
	if customExtenders := platformSpace.clientStrategy.CustomExtenders(); len(customExtenders) != 0 {
		t.Fatalf("the platform space's strategy took %d custom extenders set on it", len(customExtenders))
	}

	deviceSettings := DefaultDeviceLocalSettings()
	deviceSettings.AllowProvider = false
	deviceSettings.DisableLogging = true
	deviceSettings.HostedIncompatible = true
	device, err := newDeviceLocalWithOverrides(platformSpace, "", "", "", "", NewId(), deviceSettings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "device", device) })
	vc := newExtenderViewController(device.ctx, device)
	t.Cleanup(vc.Close)

	hosts := NewStringList()
	hosts.Add("192.0.2.1")
	saved := vc.SetSettings("x.example", "wss://g.example/", hosts)
	if !saved.DnsNameDefault || !saved.GossipUrlDefault || saved.Hosts.Len() != 0 {
		t.Fatalf("the platform space saved extender settings: %+v", saved)
	}
	if extenderHosts := platformSpace.GetExtenderHosts(); extenderHosts.Len() != 0 {
		t.Fatalf("the platform space saved %d manual extender hosts", extenderHosts.Len())
	}
	connect.AssertEqual(t, platformSpace.GetExtenderDnsName(), "extender.space.example")
	connect.AssertEqual(t, platformSpace.GetGossipUrl(), "wss://gossip.space.example")

	// a share an ordinary space of the same network builds, settings and all
	otherVc, otherSpace, _ := testExtenderViewController(t)
	otherSpace.extenderDirectory.AddBootstrap(netip.MustParseAddr("192.0.2.1"), connect.ExtenderSourceDns)
	otherDohUrls := NewStringList()
	otherDohUrls.Add("https://192.0.2.53/dns-query")
	if errorId := otherSpace.SetControlDohUrls(otherDohUrls); errorId != "" {
		t.Fatal(errorId)
	}
	share := otherVc.BuildShare(true)
	if share.Count != 1 || !share.IncludesSettings {
		t.Fatalf("the ordinary space built no share to import: %+v", share)
	}
	result := vc.ImportShare(share.Text, true)
	if !result.Ok || result.Error != "" || result.ImportedCount != 0 {
		t.Fatalf("import = %+v, expected the hosted-incompatible no-op", result)
	}
	if entries := platformSpace.extenderDirectory.Snapshot().Entries; len(entries) != 0 {
		t.Fatalf("the platform space imported %d addresses", len(entries))
	}
	if savedDohUrls := platformSpace.GetControlDohUrls(); savedDohUrls.Len() != 0 {
		t.Fatalf("the platform space imported %d bootstrap DoH servers", savedDohUrls.Len())
	}
	connect.AssertEqual(t, platformSpace.GetExtenderDnsName(), "extender.space.example")
}

// The types of TestHostedDeviceRpcCarriesNoUserEndpoints that the iOS network
// extension's binding (ios_extension) leaves out: the extender screen's
// settings.
func hostedNoExtensionUserEndpointTypes() map[reflect.Type]bool {
	return map[reflect.Type]bool{
		reflect.TypeOf(ExtenderSettings{}): true,
	}
}
