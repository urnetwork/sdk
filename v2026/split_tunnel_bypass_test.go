//go:build !ios_extension

package sdk

// Phase 1b of the split tunnel unification (SPLIT-TUNNEL.md "Phase 1b"),
// through the device:
//   - decision 1: a name a host bypass decides resolves natively, never with
//     the tunnel's resolver, and a tunnelled name never resolves natively;
//   - decision 2 while held: with the kill switch on and no window, a bypassed
//     host still goes out the device's local nat and its name still resolves,
//     and every other packet stays held, its DNS included;
//   - the firewall floors' input (SplitTunnelPlan.BypassHostRoutes);
//   - the follow-ups: Android's precedence for two rules of one app, one rule
//     per app on every write, no rows for uninstalled apps' defaults, and the
//     two screens over the stored rules with no device.
//
// The native resolver is a fake (DeviceLocalSettings.testingNativeLookup).
// Names are .example; addresses RFC 5737 and loopback for the local origin.

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/urnetwork/connect/v2026"
)

// A native resolver that answers from a table and records every name asked.
type testingSplitNativeResolver struct {
	stateLock sync.Mutex
	asked     []string
	addrs     map[string]netip.Addr
}

func (self *testingSplitNativeResolver) lookup(ctx context.Context, network string, host string) ([]netip.Addr, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asked = append(self.asked, host)
	addr, ok := self.addrs[host]
	if !ok || network != "ip4" {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return []netip.Addr{addr}, nil
}

func (self *testingSplitNativeResolver) askedNames() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.asked)
}

// The device's tun: every packet the device hands the platform.
type testingSplitTun struct {
	stateLock sync.Mutex
	packets   [][]byte
}

func (self *testingSplitTun) ReceivePacket(ipVersion int, ipProtocol int, packet []byte) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.packets = append(self.packets, append([]byte(nil), packet...))
}

// The A records of the first DNS reply from :53 with the id.
func (self *testingSplitTun) answer(id uint16) ([]netip.Addr, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for _, packet := range self.packets {
		ipPath, payload, err := connect.ParseIpPathWithPayload(packet)
		if err != nil || ipPath.Protocol != connect.IpProtocolUdp || ipPath.SourcePort != 53 {
			continue
		}
		var parser dnsmessage.Parser
		header, err := parser.Start(payload)
		if err != nil || header.ID != id {
			continue
		}
		if err := parser.SkipAllQuestions(); err != nil {
			continue
		}
		answers, err := parser.AllAnswers()
		if err != nil {
			continue
		}
		var addrs []netip.Addr
		for _, answer := range answers {
			if a, ok := answer.Body.(*dnsmessage.AResource); ok {
				addrs = append(addrs, netip.AddrFrom4(a.A))
			}
		}
		return addrs, true
	}
	return nil, false
}

func testingSplitDnsQuery(t *testing.T, name string, id uint16) []byte {
	t.Helper()
	builder := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: id, RecursionDesired: true})
	if err := builder.StartQuestions(); err != nil {
		t.Fatal(err)
	}
	if err := builder.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}); err != nil {
		t.Fatal(err)
	}
	query, err := builder.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return craftIpv4Packet(connect.IpProtocolUdp, net.IPv4(10, 0, 0, 20), 45000+int(id%1000), net.ParseIP(connect.DefaultDnsUpgradeMaskAddress), 53, false, query)
}

func testingSplitHosts(hosts ...string) *StringList {
	list := NewStringList()
	list.addAll(hosts...)
	return list
}

// With the kill switch on and no connection the device holds every packet.
// A bypassed host goes out anyway (owner decision 2): its name is answered
// with the device's own resolver and its connection leaves through the local
// nat, and it reaches the origin. A tunnelled name and a destination no
// bypass decides stay held: no answer, no native lookup, no local egress.
// Before the fix the device dropped all of it.
func TestSplitTunnelKillSwitchHeldLetsOnlyBypassedHostsOut(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatalf("network space: %v", err)
	}
	resolver := &testingSplitNativeResolver{addrs: map[string]netip.Addr{
		"origin.bypass.example": netip.MustParseAddr("127.0.0.1"),
		"tunnel.example":        netip.MustParseAddr("192.0.2.13"),
	}}
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.Verbose = false
	settings.testingNativeLookup = resolver.lookup
	device, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	defer device.Close()
	tun := &testingSplitTun{}
	sub := device.AddReceivePacket(tun)
	defer sub.Close()

	// the kill switch on, no destination: held
	device.SetRouteLocal(false)
	if !device.TunnelCapturesTraffic(false) || !device.GetTunnelDnsClaimed() {
		t.Fatal("the kill switch does not hold traffic")
	}
	device.AddBlockActionOverride(NewSplitHostRule(testingSplitHosts("**.bypass.example"), SplitModeBypass))

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted <- conn
		}
	}()
	originPort := listener.Addr().(*net.TCPAddr).Port
	syn := craftIpv4Packet(connect.IpProtocolTcp, net.IPv4(10, 0, 0, 20), 43200, net.IPv4(127, 0, 0, 1), originPort, true, nil)

	// held: a tunnelled name, and the origin before any bypass names it
	localBefore := device.localFallbackEgressPacketCount.Load()
	tunnelQuery := testingSplitDnsQuery(t, "tunnel.example.", 0x6100)
	if device.SendPacket(tunnelQuery, int32(len(tunnelQuery))) {
		t.Fatal("a tunnelled name's query left while held")
	}
	if device.SendPacket(syn, int32(len(syn))) {
		t.Fatal("a destination no bypass decides left while held")
	}
	if local := device.localFallbackEgressPacketCount.Load(); local != localBefore {
		t.Fatalf("local egress %d -> %d while held", localBefore, local)
	}

	// the bypassed name resolves natively
	bypassQuery := testingSplitDnsQuery(t, "origin.bypass.example.", 0x6101)
	device.SendPacket(bypassQuery, int32(len(bypassQuery)))
	var addrs []netip.Addr
	if !waitForSplitCondition(10*time.Second, func() bool {
		var ok bool
		addrs, ok = tun.answer(0x6101)
		return ok
	}) {
		t.Fatal("no native answer while held")
	}
	if !slices.Equal(addrs, []netip.Addr{netip.MustParseAddr("127.0.0.1")}) {
		t.Fatalf("held answer %v", addrs)
	}
	if _, ok := tun.answer(0x6100); ok {
		t.Fatal("a tunnelled name was answered while held")
	}
	if asked := resolver.askedNames(); !slices.Equal(asked, []string{"origin.bypass.example"}) {
		t.Fatalf("the native resolver was asked %v", asked)
	}

	// and its connection goes out the local nat to the origin
	if !device.SendPacket(syn, int32(len(syn))) {
		t.Fatal("the bypassed host's connection was held")
	}
	select {
	case conn := <-accepted:
		conn.Close()
	case <-time.After(30 * time.Second):
		t.Fatal("the origin did not see the bypassed host's connection")
	}
}

// While connected, the device's mux answers a bypassed name natively, and a
// tunnelled name never reaches the native resolver (the device wires the
// bypass into every mux it builds). Before the fix the tunnel resolved both.
func TestSplitTunnelBypassedNameResolvesNativelyWhileConnected(t *testing.T) {
	fixture := testingPairedAuthSpace(t)
	fixture.seedDistinctLogin(t)
	resolver := &testingSplitNativeResolver{addrs: map[string]netip.Addr{
		"app.bypass.example": netip.MustParseAddr("192.0.2.40"),
		"tunnel.example":     netip.MustParseAddr("192.0.2.41"),
	}}
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.AllowProvider = false
	settings.GeneratorFunc = func([]*connect.ProviderSpec) connect.MultiClientGenerator { return &testingDnsOwnerGenerator{} }
	settings.testingNativeLookup = resolver.lookup
	device, err := newDeviceLocalWithOverrides(fixture.networkSpace, fixture.initialJwt, "split-bypass", "test", "0",
		fixture.instanceId, settings, connect.NewId())
	if err != nil {
		t.Fatal("could not build the device")
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := device.CloseAndWait(ctx); err != nil {
			t.Error("the device did not join")
		}
	})
	tun := &testingSplitTun{}
	sub := device.AddReceivePacket(tun)
	defer sub.Close()

	device.AddBlockActionOverride(NewSplitHostRule(testingSplitHosts("**.bypass.example"), SplitModeBypass))
	device.SetUpgradeMuxSettings(testingDnsOwnerSettings())
	device.SetConnectLocation(testingStoredLocation("live-destination"))
	if !device.GetTunnelDnsInterceptorActive() {
		t.Fatal("connected: the interceptor is not active")
	}

	tunnelQuery := testingSplitDnsQuery(t, "tunnel.example.", 0x6200)
	device.SendPacket(tunnelQuery, int32(len(tunnelQuery)))
	bypassQuery := testingSplitDnsQuery(t, "app.bypass.example.", 0x6201)
	device.SendPacket(bypassQuery, int32(len(bypassQuery)))
	var addrs []netip.Addr
	if !waitForSplitCondition(10*time.Second, func() bool {
		var ok bool
		addrs, ok = tun.answer(0x6201)
		return ok
	}) {
		t.Fatal("no native answer while connected")
	}
	if !slices.Equal(addrs, []netip.Addr{netip.MustParseAddr("192.0.2.40")}) {
		t.Fatalf("answer %v", addrs)
	}
	if asked := resolver.askedNames(); !slices.Equal(asked, []string{"app.bypass.example"}) {
		t.Fatalf("the native resolver was asked %v", asked)
	}
}

// A hosted device never sends its own traffic from the host (CODESTYLE
// "Hosted devices"): it has no bypass, so with the kill switch holding
// traffic a bypass rule neither routes locally nor resolves natively. The
// held bypass is a new way to the local route, so it joins that sweep.
func TestSplitTunnelHostedDeviceHasNoHeldBypass(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	strategy := connect.DefaultClientStrategySettings()
	strategy.EnableResilient = false
	space := NewNetworkSpaceWithUrls(ctx, "http://127.0.0.1:1", "ws://127.0.0.1:1", strategy)
	defer space.close()
	resolver := &testingSplitNativeResolver{addrs: map[string]netip.Addr{"host.bypass.example": netip.MustParseAddr("192.0.2.60")}}
	settings := DefaultDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.HostedIncompatible = true
	settings.testingNativeLookup = resolver.lookup
	device, err := newDeviceLocalWithOverrides(space, "synthetic-device-token", "test", "test", "test", NewId(), settings, connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	defer device.CloseAndWait(context.Background())
	device.AddBlockActionOverride(NewSplitHostRule(testingSplitHosts("**.bypass.example", "192.0.2.60"), SplitModeBypass))
	device.SetRouteLocal(false)
	if device.splitBypass != nil || device.sendRoute.Load().heldBypass != nil {
		t.Fatal("a hosted device has a bypass")
	}
	syn := craftIpv4Packet(connect.IpProtocolTcp, net.IPv4(10, 0, 0, 20), 43300, net.IPv4(192, 0, 2, 60), 443, true, nil)
	query := testingSplitDnsQuery(t, "host.bypass.example.", 0x6300)
	if device.SendPacket(syn, int32(len(syn))) || device.SendPacket(query, int32(len(query))) {
		t.Fatal("a hosted device sent a held packet")
	}
	if local := device.localFallbackEgressPacketCount.Load(); local != 0 {
		t.Fatalf("a hosted device routed %d packets locally", local)
	}
	if asked := resolver.askedNames(); len(asked) != 0 {
		t.Fatalf("a hosted device resolved natively: %v", asked)
	}
}

// The firewall floors (Windows' WFP, Linux's nft) lift the bypassed addresses
// while the kill switch holds traffic with no window: the plan lists them,
// canonical, without names, and without what a block overlaps.
func TestSplitTunnelPlanListsBypassHostRoutesForFirewallFloors(t *testing.T) {
	overrides := NewBlockActionOverrideList()
	overrides.Add(NewSplitHostRule(testingSplitHosts("teams.bypass.example", "192.0.2.10", "198.51.100.0/24", "2001:DB8::1"), SplitModeBypass))
	overrides.Add(NewSplitHostRule(testingSplitHosts("203.0.113.0/25"), SplitModeBypass))
	overrides.Add(NewSplitHostRule(testingSplitHosts("203.0.113.5"), SplitModeBlock))
	overrides.Add(NewSplitHostRule(testingSplitHosts("192.0.2.20"), SplitModeTunnel))
	// a legacy plain local route reads as a bypass
	overrides.Add(&BlockActionOverride{OverrideId: NewId(), Hosts: testingSplitHosts("192.0.2.30"), RouteOverride: &RouteOverride{Local: true}})
	for _, platform := range []string{SplitPlatformWindows, SplitPlatformLinux, SplitPlatformAndroid, SplitPlatformIos} {
		plan := NewSplitTunnelPlan(overrides, NewSplitTunnelCapabilities(platform, 34))
		want := []string{"192.0.2.10", "192.0.2.30", "198.51.100.0/24", "2001:db8::1"}
		if routes := plan.BypassHostRoutes.getAll(); !slices.Equal(routes, want) {
			t.Fatalf("%s: routes %v, want %v", platform, routes, want)
		}
	}
	// a change of them is a new plan
	before := NewSplitTunnelPlan(overrides, NewSplitTunnelCapabilities(SplitPlatformWindows, 0))
	overrides.Add(NewSplitHostRule(testingSplitHosts("192.0.2.50"), SplitModeBypass))
	after := NewSplitTunnelPlan(overrides, NewSplitTunnelCapabilities(SplitPlatformWindows, 0))
	if splitPlanKey(before) == splitPlanKey(after) {
		t.Fatal("a new bypass address left the plan the same")
	}
}

// Two rules for one app, a pin first (SPLIT-ANDROID's report): Android's
// derivation took membership from the first rule that is not a pin and kept
// the pin as a flag, so [pin X, include X] made the allowlist with X in it,
// pinned. The shared derivation let the pin take the app's slot: no allowlist,
// and every other app stayed in the tunnel.
func TestSplitTunnelAppPinFirstKeepsAndroidMembership(t *testing.T) {
	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 34)
	pin := func(appId string) *BlockActionOverride {
		return &BlockActionOverride{OverrideId: NewId(), AppIds: testingSplitHosts(appId), RouteOverride: &RouteOverride{Pin: true}}
	}
	include := func(appId string) *BlockActionOverride {
		return &BlockActionOverride{OverrideId: NewId(), AppIds: testingSplitHosts(appId), RouteOverride: &RouteOverride{Local: false}}
	}
	bypass := func(appId string) *BlockActionOverride {
		return &BlockActionOverride{OverrideId: NewId(), AppIds: testingSplitHosts(appId), RouteOverride: &RouteOverride{Local: true}}
	}
	cases := []struct {
		rules      []*BlockActionOverride
		appMode    string
		tunnelApps []string
		bypassApps []string
		pinnedApps []string
	}{
		// the pin first, then the include: allowlist, X included and pinned
		{rules: []*BlockActionOverride{pin("com.example.x"), include("com.example.x")}, appMode: SplitAppModeAllowlist, tunnelApps: []string{"com.example.x"}, pinnedApps: []string{"com.example.x"}},
		// either order
		{rules: []*BlockActionOverride{include("com.example.x"), pin("com.example.x")}, appMode: SplitAppModeAllowlist, tunnelApps: []string{"com.example.x"}, pinnedApps: []string{"com.example.x"}},
		// the pin first, then the bypass: bypassed, not pinned
		{rules: []*BlockActionOverride{pin("com.example.x"), bypass("com.example.x")}, appMode: SplitAppModeDenylist, bypassApps: []string{"com.example.x"}},
		// a pin alone is placement, not membership: no allowlist
		{rules: []*BlockActionOverride{pin("com.example.x")}, appMode: SplitAppModeNone, pinnedApps: []string{"com.example.x"}},
		// the first membership rule still decides it
		{rules: []*BlockActionOverride{include("com.example.x"), bypass("com.example.x")}, appMode: SplitAppModeAllowlist, tunnelApps: []string{"com.example.x"}},
	}
	for i, c := range cases {
		overrides := NewBlockActionOverrideList()
		overrides.addAll(c.rules...)
		plan := NewSplitTunnelPlan(overrides, capabilities)
		if plan.AppMode != c.appMode ||
			!slices.Equal(plan.TunnelAppIds.getAll(), c.tunnelApps) ||
			!slices.Equal(plan.BypassAppIds.getAll(), c.bypassApps) ||
			!slices.Equal(plan.PinnedAppIds.getAll(), c.pinnedApps) {
			t.Errorf("case %d: mode %s tunnel %v bypass %v pinned %v; want %s %v %v %v", i, plan.AppMode,
				plan.TunnelAppIds.getAll(), plan.BypassAppIds.getAll(), plan.PinnedAppIds.getAll(),
				c.appMode, c.tunnelApps, c.bypassApps, c.pinnedApps)
		}
		// the old derivation the Android app had, for the same rules
		legacy := localOverrideAppIds(c.rules)
		if (0 < legacy.Excluded.Len()) != (c.appMode == SplitAppModeAllowlist) {
			t.Errorf("case %d: the legacy allowlist %v disagrees with %s", i, legacy.Excluded.getAll(), c.appMode)
		}
	}
}

// Every write keeps one rule per app, whoever writes: the device's add, a
// second concurrent create, and the device-less store. The newest write wins.
func TestSplitTunnelEveryWriteKeepsOneRulePerApp(t *testing.T) {
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	device := testingPreferenceDevice(t, fixture)

	appRules := func(overrides *BlockActionOverrideList, appId string) []*BlockActionOverride {
		var rules []*BlockActionOverride
		for _, override := range overrides.getAll() {
			if override.AppIds != nil && slices.Contains(override.AppIds.getAll(), appId) {
				rules = append(rules, override)
			}
		}
		return rules
	}

	// two creates for one app, as a double tap races: one rule, the second
	device.AddBlockActionOverride(NewSplitAppRule("com.example.x", SplitAppIdKindAndroidPackage, SplitModeInclude))
	second := NewSplitAppRule("com.example.x", SplitAppIdKindAndroidPackage, SplitModePin)
	device.AddBlockActionOverride(second)
	if rules := appRules(device.GetBlockActionOverrides(), "com.example.x"); len(rules) != 1 || rules[0].OverrideId.Cmp(second.OverrideId) != 0 {
		t.Fatalf("rules for the app: %d, want only the newest", len(rules))
	}
	// a rule naming two apps keeps the other
	both := &BlockActionOverride{OverrideId: NewId(), AppIds: testingSplitHosts("com.example.y", "com.example.z"), RouteOverride: &RouteOverride{Local: true}}
	device.AddBlockActionOverride(both)
	device.AddBlockActionOverride(NewSplitAppRule("com.example.y", SplitAppIdKindAndroidPackage, SplitModeInclude))
	if rules := appRules(device.GetBlockActionOverrides(), "com.example.z"); len(rules) != 1 || rules[0].AppIds.Len() != 1 {
		t.Fatal("the other app of a two-app rule lost its rule")
	}
	if rules := appRules(device.GetBlockActionOverrides(), "com.example.y"); len(rules) != 1 || SplitRuleModeOf(rules[0]) != SplitModeInclude {
		t.Fatal("the written app has more than its new rule")
	}
	// host rules are left alone
	host := NewSplitHostRule(testingSplitHosts("host.example"), SplitModeBypass)
	device.AddBlockActionOverride(host)
	device.AddBlockActionOverride(NewSplitAppRule("com.example.x", SplitAppIdKindAndroidPackage, SplitModeBypass))
	found := false
	for _, override := range device.GetBlockActionOverrides().getAll() {
		if override.OverrideId.Cmp(host.OverrideId) == 0 {
			found = true
		}
	}
	if !found {
		t.Fatal("an app write removed a host rule")
	}
}

// The app rules screen draws no row for a built-in default whose app is not
// installed, once the platform has listed its apps; a user's rule for an app
// since removed keeps its row, so it can be cleared. Before, every platform
// had to filter the twelve Android defaults itself.
func TestSplitTunnelUninstalledDefaultsHaveNoRow(t *testing.T) {
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 34)
	if err := fixture.localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	defaults := SplitTunnelDefaultBypassApps(SplitAppIdKindAndroidPackage).getAll()
	if len(defaults) < 2 {
		t.Fatal("no defaults to test")
	}
	vc := fixture.localState.OpenAppSplitViewController()
	defer vc.Close()
	vc.SetCapabilities(capabilities)
	vc.SetAppMode("com.example.removed", SplitModeBypass)

	rowsOf := func() map[string]*SplitAppRow {
		rows := map[string]*SplitAppRow{}
		for _, row := range vc.GetSnapshot().Rows.getAll() {
			rows[row.AppId] = row
		}
		return rows
	}
	// the installed list not given yet: every rule has its row
	rows := rowsOf()
	for _, appId := range defaults {
		if _, ok := rows[appId]; !ok {
			t.Fatalf("before the installed list, the default %s has no row", appId)
		}
	}

	installed := NewSplitInstalledAppList()
	installed.Add(&SplitInstalledApp{AppId: defaults[0], Name: "Installed Default"})
	installed.Add(&SplitInstalledApp{AppId: "com.example.other", Name: "Other"})
	vc.SetInstalledApps(installed)
	rows = rowsOf()
	if row, ok := rows[defaults[0]]; !ok || row.Origin != SplitRuleOriginDefault || !row.Installed {
		t.Fatalf("the installed default's row: %+v", row)
	}
	for _, appId := range defaults[1:] {
		if _, ok := rows[appId]; ok {
			t.Fatalf("the uninstalled default %s has a row", appId)
		}
	}
	if row, ok := rows["com.example.removed"]; !ok || row.Installed || row.Mode != SplitModeBypass {
		t.Fatalf("the user's rule for a removed app: %+v", row)
	}
	if snapshot := vc.GetSnapshot(); snapshot.BypassCount != 2 {
		t.Fatalf("bypass count %d, want the two rows", snapshot.BypassCount)
	}
	// the rules themselves are kept
	if stored := fixture.localState.GetBlockActionOverrides(); stored.Len() != len(defaults)+1 {
		t.Fatalf("stored rules %d, want %d", stored.Len(), len(defaults)+1)
	}
}

// Both screens load and edit the stored rules with no device (an app that
// makes its device per session: Windows, the Linux GUI), and a device created
// afterwards applies what they wrote. Before, the screens needed a device and
// showed "Connect once" until the first connect.
func TestSplitTunnelScreensEditStoredRulesWithNoDevice(t *testing.T) {
	_, fixture := testingPreferenceSpaceAt(t, t.TempDir())
	fixture.seedDistinctLogin(t)
	stored := NewBlockActionOverrideList()
	stored.Add(NewSplitHostRule(testingSplitHosts("old.example"), SplitModeBlock))
	if err := fixture.localState.SetBlockActionOverrides(stored); err != nil {
		t.Fatal(err)
	}
	capabilities := NewSplitTunnelCapabilities(SplitPlatformLinux, 0)

	rulesVc := fixture.localState.OpenSplitRulesViewController()
	defer rulesVc.Close()
	rulesVc.SetCapabilities(capabilities)
	appVc := fixture.localState.OpenAppSplitViewController()
	defer appVc.Close()
	appVc.SetCapabilities(capabilities)

	snapshot := rulesVc.GetSnapshot()
	if !snapshot.Loaded || !snapshot.CanCreateRule || snapshot.Rules.Len() != 1 {
		t.Fatalf("the stored rules did not load with no device: loaded %t create %t rules %d", snapshot.Loaded, snapshot.CanCreateRule, snapshot.Rules.Len())
	}
	if rulesVc.CreateHostRule(testingSplitHosts("new.bypass.example"), SplitModeBypass) == "" {
		t.Fatal("could not create a host rule with no device")
	}
	if !appVc.GetSnapshot().CanAddRule || !appVc.SetAppMode("org.example.App", SplitModeInclude) {
		t.Fatal("could not set an app mode with no device")
	}
	if rulesVc.GetSnapshot().Rules.Len() != 2 {
		t.Fatal("the rules screen did not show its own write")
	}
	if rows := appVc.GetSnapshot().Rows.getAll(); len(rows) != 1 || rows[0].Mode != SplitModeInclude {
		t.Fatal("the app screen did not show its own write")
	}

	// a device comes up and applies them
	device := testingPreferenceDevice(t, fixture)
	if _, err := device.Load(); err != nil {
		t.Fatal(err)
	}
	if mode := SplitHostDecision(device.GetBlockActionOverrides(), "new.bypass.example").Mode; mode != SplitModeBypass {
		t.Fatalf("the device reads the host rule as %q", mode)
	}
	if mode := SplitHostDecision(device.GetBlockActionOverrides(), "old.example").Mode; mode != SplitModeBlock {
		t.Fatalf("the device lost the stored rule: %q", mode)
	}
	plan := NewSplitTunnelPlan(device.GetBlockActionOverrides(), capabilities)
	if plan.AppMode != SplitAppModeAllowlist || !slices.Equal(plan.TunnelAppIds.getAll(), []string{"org.example.App"}) {
		t.Fatalf("the device's plan: %s %v", plan.AppMode, plan.TunnelAppIds.getAll())
	}

	// signed out, the screens write nothing: a sign-out's wipe stays wiped
	if err := fixture.localState.Logout(); err != nil {
		t.Fatal(err)
	}
	rulesVc.CreateHostRule(testingSplitHosts("late.example"), SplitModeBypass)
	if after := fixture.localState.GetBlockActionOverrides(); after != nil && 0 < after.Len() {
		t.Fatalf("a write after sign-out stored %d rules", after.Len())
	}
}

func waitForSplitCondition(timeout time.Duration, condition func() bool) bool {
	deadline := time.Now().Add(timeout)
	for {
		if condition() {
			return true
		}
		if deadline.Before(time.Now()) {
			return false
		}
		select {
		case <-time.After(10 * time.Millisecond):
		}
	}
}
