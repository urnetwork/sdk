//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// AN-4's second half (sdk-ui-goldens-bot): the app goldens of Agents, Listeners, Team, Models, Harness, Calendar and
// Compute under testdata/app/<surface>/<case>.json, each written by the SDK call its README row names, so a field that
// moves, is renamed, is dropped or changes type fails here before an app's decoder meets it. Each golden is the call's
// whole answer, compared byte for byte with checkAppGolden (sidecar_app_goldens_test.go), on synthetic values only: no
// golden holds a secret, a token or a real address. A refusal the call answers as JSON has its own golden; one it
// answers as an error is asserted as an error with an empty answer. The cases are listed once, in appBotGoldens, which
// the README and the files must match. Storage, Programs and Enclaves have no call yet, and the README names them
// missing.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol"
)

func TestAppListenersListGolden(t *testing.T) {
	const request = `{"include_own_view":false}`
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 2))
	deviceId, err := sidecar.ParseId("019a7c2e-5b1d-7f3a-9c4e-0d2b8a6f1e30")
	if err != nil {
		t.Fatal(err)
	}
	// Pin the viewer and the configured device before the first read.
	world.sidecarId = deviceId
	world.viewNetwork.config.Devices[0].SidecarId = deviceId
	local := world.wrapper()
	localJSON, err := local.List(request)
	if err != nil {
		t.Fatalf("list local Listeners: %v", err)
	}
	var list sidecar.ListenersAppList
	if err := json.Unmarshal([]byte(localJSON), &list); err != nil {
		t.Fatal(err)
	}
	if list.V != sidecar.ListenersAppListVersion || list.Disclosure != sidecar.ListenersAppDisclosureAcknowledged ||
		len(list.Devices) != 1 || list.Devices[0] == nil || list.Devices[0].Sidecar != deviceId.String() ||
		list.Devices[0].Whose != string(sidecar.ListenersGroupThisDevice) {
		t.Fatalf("want the acknowledged list for the configured device, got %s", localJSON)
	}

	methods := sidecar.NewDaemonListeners(&sidecar.DaemonListenersArgs{
		Component: func(*sidecar.DaemonCall) (*sidecar.ListenersComponent, error) {
			return world.component, nil
		},
	}).Methods()
	view := slices.IndexFunc(methods, func(method *sidecar.DaemonMethod) bool {
		return method.Name == sidecar.DaemonMethodListenersView
	})
	if view < 0 {
		t.Fatal("the daemon did not register its Listeners view")
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		if name != sidecar.DaemonMethodListenersView || confirmed {
			return nil, fmt.Errorf("unexpected daemon call %s with confirmation %t", name, confirmed)
		}
		return methods[view].Handler(ctx, &sidecar.DaemonCall{
			Hello:  &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params,
		})
	}
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: daemon})
	remoteJSON, err := remote.List(request)
	if err != nil {
		t.Fatalf("list Listeners through the daemon: %v", err)
	}
	if remoteJSON != localJSON {
		t.Fatalf("the daemon list differs from the local list\ngot\n%s\nwant\n%s", remoteJSON, localJSON)
	}
	if answer, err := remote.List(`{"include_own_view":"yes"}`); answer != "" || !errors.Is(err, errSidecarListenersRequest) {
		t.Fatalf("invalid List options answered %q and %v", answer, err)
	}
	if calls := daemon.taken(); len(calls) != 1 {
		t.Fatalf("want one daemon view call, got %d", len(calls))
	}
	checkAppGolden(t, "Listeners list", "testdata/app/listeners/list-this-device.json", localJSON)
}

// The time the Listeners goldens' viewer reads its lists at.
func appGoldenListenersNow() time.Time {
	return time.Date(2026, time.December, 15, 9, 30, 0, 0, time.UTC)
}

// A listeners repo holding fixed files, each read whole at every List, whose lease tells of no change.
type appGoldenListenersFiles struct {
	repoId sidecar.Id
	reads  []*sidecar.ListenersFileRead
}

// See sidecar.ListenersViewFiles.
func (self *appGoldenListenersFiles) Read(ctx context.Context, known []sidecar.Id) (sidecar.Id, []*sidecar.ListenersFileRead, error) {
	reads := []*sidecar.ListenersFileRead{}
	for _, read := range self.reads {
		copied := *read
		reads = append(reads, &copied)
	}
	return self.repoId, reads, nil
}

// See sidecar.ListenersViewFiles.
func (self *appGoldenListenersFiles) Lease(changed func()) (func(), error) {
	return func() {}, nil
}

// The file sidecarId wrote at updated, as the core writes it, its push signed by sidecarId itself.
func appGoldenListenersFile(t *testing.T, sidecarId sidecar.Id, updated time.Time, withheld protocol.ListenersWithheld, entries ...*protocol.ListenersEntry) *sidecar.ListenersFileRead {
	t.Helper()
	data, err := sidecar.MarshalListenersFile(&protocol.ListenersFile{V: sidecar.ListenersFileVersion, Sidecar: sidecarId.Bytes(),
		Updated: updated.UnixMilli(), Withheld: withheld, Entries: entries}, sidecar.DefaultListenersSettings())
	if err != nil {
		t.Fatal(err)
	}
	return &sidecar.ListenersFileRead{SidecarId: sidecarId, Data: data, Signer: sidecarId, Version: 1}
}

// The Listeners goldens' network as this phone's viewer reads it at appGoldenListenersNow: the phone; the person's
// laptop, whose list holds a socket, a forward and a tls entry; a member's desktop, which withholds its list until its
// person acknowledges listeners:publish; a tagged build box that has written no list; and the person's suspended
// tablet. The phone's VPN is not up and the viewer holds no reach function, so the laptop's socket and forward read
// not from here and its tls entry blocked.
type appGoldenListenersWorld struct {
	*testingListenersWorld
	laptopId sidecar.Id
}

func newAppGoldenListenersWorld(t *testing.T) *appGoldenListenersWorld {
	t.Helper()
	phoneId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3001")
	laptopId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3002")
	desktopId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3003")
	buildId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3004")
	tabletId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3005")
	personId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3101")
	memberId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3102")
	tagId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3103")
	now := appGoldenListenersNow()
	network := &testingListenersViewNetwork{config: &sidecar.ListenersViewConfig{
		ViewerMemberId: personId,
		Zone:           "acme.example",
		Devices: []*sidecar.ListenersViewDevice{
			{SidecarId: phoneId, ClientName: "phone", PrivateName: "phone.acme.example", MemberId: personId,
				Address: netip.MustParseAddr("100.64.0.2")},
			{SidecarId: laptopId, ClientName: "laptop", PrivateName: "laptop.acme.example", MemberId: personId,
				Address: netip.MustParseAddr("100.64.0.3")},
			{SidecarId: desktopId, ClientName: "priya-desktop", PrivateName: "priya-desktop.acme.example", MemberId: memberId,
				Address: netip.MustParseAddr("100.64.0.4")},
			{SidecarId: buildId, ClientName: "build-box", PrivateName: "build-box.acme.example", TagIds: []sidecar.Id{tagId},
				Address: netip.MustParseAddr("100.64.0.5")},
			{SidecarId: tabletId, ClientName: "tablet", PrivateName: "tablet.acme.example", MemberId: personId, Suspended: true,
				Address: netip.MustParseAddr("100.64.0.6")},
		},
	}}
	files := &appGoldenListenersFiles{
		repoId: teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3201"),
		reads: []*sidecar.ListenersFileRead{
			appGoldenListenersFile(t, laptopId, now.Add(-5*time.Minute), protocol.ListenersWithheld_LISTENERS_WITHHELD_UNSPECIFIED,
				&protocol.ListenersEntry{Kind: protocol.ListenersEntryKind_LISTENERS_ENTRY_KIND_SOCKET,
					Proto: protocol.ListenersProtocol_LISTENERS_PROTOCOL_TCP, Port: 3000, Bind: "0.0.0.0", Desc: "Vite dev server",
					DescBy: protocol.ListenersDescriptionSource_LISTENERS_DESCRIPTION_SOURCE_PROGRAM},
				&protocol.ListenersEntry{Kind: protocol.ListenersEntryKind_LISTENERS_ENTRY_KIND_FORWARD,
					Proto: protocol.ListenersProtocol_LISTENERS_PROTOCOL_TCP, Port: 8443, To: "nas:443",
					Until: now.Add(6 * time.Hour).UnixMilli()},
				&protocol.ListenersEntry{Kind: protocol.ListenersEntryKind_LISTENERS_ENTRY_KIND_TLS,
					Proto: protocol.ListenersProtocol_LISTENERS_PROTOCOL_TCP, Port: 443, Name: "docs",
					Audience: protocol.AclAudience_ACL_AUDIENCE_MEMBERS, Desc: "Team docs",
					DescBy: protocol.ListenersDescriptionSource_LISTENERS_DESCRIPTION_SOURCE_LABEL}),
			appGoldenListenersFile(t, desktopId, now.Add(-10*time.Minute), protocol.ListenersWithheld_LISTENERS_WITHHELD_DISCLOSURE),
		},
	}
	acks := &testingListenersAcks{verdict: testingListenersVerdict(2, 2)}
	store := newTestingListenersStore()
	component, err := sidecar.NewListenersComponent(&sidecar.ListenersComponentArgs{
		SidecarId:       func() (sidecar.Id, bool) { return phoneId, true },
		Clock:           testingFixedClock{now: now},
		Store:           func() (sidecar.SidecarStore, error) { return store, nil },
		Acknowledgments: acks,
		ViewNetwork:     network,
		ViewFiles:       files,
		Rules:           &testingListenersRules{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(component.Close)
	return &appGoldenListenersWorld{
		testingListenersWorld: &testingListenersWorld{sidecarId: phoneId, acks: acks, component: component, viewNetwork: network},
		laptopId:              laptopId,
	}
}

// A daemon answering each call with ur daemon's own registered Listeners method over component.
func appGoldenListenersDaemon(component *sidecar.ListenersComponent) *testingListenersDaemon {
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.NewDaemonListeners(&sidecar.DaemonListenersArgs{
		Component:       func(*sidecar.DaemonCall) (*sidecar.ListenersComponent, error) { return component, nil },
		HarnessAncestor: func(context.Context, *sidecar.DaemonCall) bool { return false },
	}).Methods() {
		methods[method.Name] = method
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		method := methods[name]
		if method == nil {
			return nil, fmt.Errorf("no daemon method %s", name)
		}
		return method.Handler(ctx, &sidecar.DaemonCall{Hello: &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params, Confirmed: confirmed})
	}
	return daemon
}

// Listeners' list of other devices from the real component, which ur daemon's own listeners.view answers alike over
// the same component: another device's entries, each with its badge, address and private name, a forward's end and a
// tls entry's audience; a withheld list; a device waiting for its first list; and a suspended device. AddRule of a plan
// never made answers stale on both backends, an answer and not an error.
func TestAppListenersOtherDevicesGoldens(t *testing.T) {
	const request = `{"include_own_view":false}`
	world := newAppGoldenListenersWorld(t)
	local := world.wrapper()
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: appGoldenListenersDaemon(world.component)})
	localJson, err := local.List(request)
	if err != nil {
		t.Fatal(err)
	}
	remoteJson, err := remote.List(request)
	if err != nil {
		t.Fatal(err)
	}
	if remoteJson != localJson {
		t.Fatalf("the daemon list differs from the local list\ngot\n%s\nwant\n%s", remoteJson, localJson)
	}
	list := &sidecar.ListenersAppList{}
	if err := json.Unmarshal([]byte(localJson), list); err != nil {
		t.Fatal(err)
	}
	whose := []string{}
	for _, device := range list.Devices {
		whose = append(whose, device.Whose)
	}
	if !slices.Equal(whose, []string{"this_device", "own", "own", "member", "tagged"}) || list.Devices[1].Sidecar != world.laptopId.String() ||
		len(list.Devices[1].Entries) != 3 || list.Devices[3].Withheld == nil || !list.Devices[2].Suspended {
		t.Fatalf("want this device, the laptop's three entries, the suspended tablet, the withheld desktop and the build box, got %s", localJson)
	}
	checkAppGolden(t, "Listeners list of other devices", appBotGoldenFile(t, "list-other-devices.json"), localJson)

	localAdd, err := local.AddRule("019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3301")
	if err != nil {
		t.Fatal(err)
	}
	remoteAdd, err := remote.AddRule("019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3301")
	if err != nil {
		t.Fatal(err)
	}
	result := &sidecar.ListenersRuleResult{}
	if remoteAdd != localAdd || json.Unmarshal([]byte(localAdd), result) != nil || result.Result != sidecar.ListenersRuleStale {
		t.Fatalf("an add of a plan never made answered %s locally and %s through the daemon", localAdd, remoteAdd)
	}
	checkAppGolden(t, "Listeners rule add, stale", appBotGoldenFile(t, "add-rule-stale.json"), localAdd)

	// an entry no list holds is an error on both backends, with no answer
	missing := `{"sidecar":"019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3009","kind":"socket","proto":"tcp","port":3000}`
	if answer, err := local.PlanRule(missing); answer != "" || err == nil {
		t.Fatalf("a plan of no listed entry answered %q and %v", answer, err)
	}
	if answer, err := remote.PlanRule(missing); answer != "" || err == nil {
		t.Fatalf("a plan of no listed entry through the daemon answered %q and %v", answer, err)
	}
}

// Listeners' answers the sdk's tests cannot reach on a real component, from the core's own types over a scripted
// daemon: the subnet column, which needs a Sidecar's config follower and its compiled hosts (the root's
// listeners_opens.go), on the laptop of the other devices' list and left out whole as incomplete; and PlanRule's plan,
// with who else the rule opens the entry to, and its answer naming why no rule is planned, which needs a verified
// config state.
func TestAppListenersRuleAndSubnetGoldens(t *testing.T) {
	world := newAppGoldenListenersWorld(t)
	listJson, err := world.wrapper().List(`{"include_own_view":false}`)
	if err != nil {
		t.Fatal(err)
	}
	withSubnets := &sidecar.ListenersAppList{}
	if err := json.Unmarshal([]byte(listJson), withSubnets); err != nil {
		t.Fatal(err)
	}
	withSubnets.Devices[1].Subnets = []string{"198.51.100.0/24", "2001:db8:5::/64"}
	incomplete := &sidecar.ListenersAppList{}
	if err := json.Unmarshal([]byte(listJson), incomplete); err != nil {
		t.Fatal(err)
	}
	incomplete.SubnetsIncomplete = true
	entry := `{"sidecar":"` + world.laptopId.String() + `","kind":"socket","proto":"tcp","port":3000}`
	plan := &sidecar.ListenersRulePlan{
		V:         sidecar.ListenersRulePlanVersion,
		Fix:       "listeners rule",
		PlanId:    "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3301",
		Rule:      `{"src": ["autogroup:member", "autogroup:untagged", "autogroup:tagged"], "dst": ["listener:*"], "allow": ["dial"]}`,
		OpensAlso: []*sidecar.ListenersOpensAlso{{Whose: "own", Count: 1}, {Whose: "member", Count: 2}},
		MayEdit:   true,
		Until:     "2026-12-15T09:40Z",
	}
	unplanned := &sidecar.ListenersRulePlan{
		V:         sidecar.ListenersRulePlanVersion,
		Fix:       "listeners rule",
		Unplanned: sidecar.ListenersRuleUnplannedNoDocument,
		OpensAlso: []*sidecar.ListenersOpensAlso{},
	}
	for _, check := range []struct {
		name  string
		file  string
		reply any
		call  func(*SidecarListeners) (string, error)
	}{
		{name: "Listeners list with subnets", file: "list-subnets.json", reply: withSubnets,
			call: func(listeners *SidecarListeners) (string, error) { return listeners.List(`{"include_own_view":false}`) }},
		{name: "Listeners list, subnets incomplete", file: "list-subnets-incomplete.json", reply: incomplete,
			call: func(listeners *SidecarListeners) (string, error) { return listeners.List(`{"include_own_view":false}`) }},
		{name: "Listeners rule plan", file: "plan-rule.json", reply: plan,
			call: func(listeners *SidecarListeners) (string, error) { return listeners.PlanRule(entry) }},
		{name: "Listeners rule plan, unplanned", file: "plan-rule-unplanned.json", reply: unplanned,
			call: func(listeners *SidecarListeners) (string, error) { return listeners.PlanRule(entry) }},
	} {
		method := sidecarControlMethodListenersView
		if strings.HasPrefix(check.file, "plan-rule") {
			method = sidecarControlMethodListenersPlanRule
		}
		daemon := newTestingListenersDaemon(map[string]any{method: check.reply})
		answer, err := check.call(newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: daemon}))
		if err != nil {
			t.Fatalf("%s: %v", check.name, err)
		}
		checkAppGolden(t, check.name, appBotGoldenFile(t, check.file), answer)
	}
}

// Bridge's lan_devices (QD-1863) on both backends: the phone's local backend binds no DNS-SD view, so no row carries
// the column; a desktop's remote backend reads ur daemon's own listeners.view over a component whose host binds
// discovery's view, here a fixed source (the root's listeners_lan_devices_test.go holds the watch itself), and the
// laptop's row gains the LAN devices it shares while neither this device's row nor the suspended tablet's takes any.
// The golden is the other devices' list with the laptop's LAN devices, from the core's own types, as the subnet
// column's is.
func TestAppListenersLanDevicesGolden(t *testing.T) {
	const request = `{"include_own_view":false}`
	world := newAppGoldenListenersWorld(t)
	localJson, err := world.wrapper().List(request)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(localJson, "lan_devices") {
		t.Fatalf("the phone's local list carries lan_devices: %s", localJson)
	}
	tabletId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b3005")
	shared := []*sidecar.ListenersAppLanDevice{{Name: "iphone", Address: "192.0.2.7"}, {Name: "printer", Address: "198.51.100.20"}}
	unbind, err := world.component.Bind(&sidecar.ListenersHost{
		LanDevices: func() map[sidecar.Id][]*sidecar.ListenersAppLanDevice {
			return map[sidecar.Id][]*sidecar.ListenersAppLanDevice{
				world.laptopId:  shared,
				world.sidecarId: {{Name: "own-camera", Address: "198.51.100.30"}},
				tabletId:        {{Name: "tablet-camera", Address: "198.51.100.40"}},
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unbind)
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: appGoldenListenersDaemon(world.component)})
	remoteJson, err := remote.List(request)
	if err != nil {
		t.Fatal(err)
	}
	desktop := &sidecar.ListenersAppList{}
	if err := json.Unmarshal([]byte(remoteJson), desktop); err != nil {
		t.Fatal(err)
	}
	laptopSeen := false
	for _, device := range desktop.Devices {
		if device.Sidecar != world.laptopId.String() {
			if len(device.LanDevices) != 0 {
				t.Fatalf("the %s row took lan_devices: %s", device.Whose, remoteJson)
			}
			continue
		}
		laptopSeen = true
		if !slices.EqualFunc(device.LanDevices, shared, func(a *sidecar.ListenersAppLanDevice, b *sidecar.ListenersAppLanDevice) bool {
			return *a == *b
		}) {
			t.Fatalf("the laptop's lan_devices through the daemon: %s", remoteJson)
		}
	}
	if !laptopSeen {
		t.Fatalf("no laptop row: %s", remoteJson)
	}

	withLan := &sidecar.ListenersAppList{}
	if err := json.Unmarshal([]byte(localJson), withLan); err != nil {
		t.Fatal(err)
	}
	withLan.Devices[1].LanDevices = shared
	daemon := newTestingListenersDaemon(map[string]any{sidecarControlMethodListenersView: withLan})
	answer, err := newSidecarListeners(&sidecarComputeArgs{ctx: t.Context(), remote: daemon}).List(request)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Listeners list with LAN devices", appBotGoldenFile(t, "list-lan-devices.json"), answer)
}

// Agents' answers on the remote backend from the core's own types, as ur daemon's agents methods write them: the
// member's agents in the person's view with the person's me among them, the person's threads, the agent graph with one
// agent's view, and the person's own message; and State, the bot's active-agent count, which only the local backend
// answers, as it writes the core's count over an agents client whose repo holds no card. The remote State, a request
// the calls cannot take and a Sidecar with no core answer an error and no JSON. That the local core's List, Inbox and
// Graph are these types is TestSidecarAgentsRemoteJsonRoundTrips'.
func TestAppAgentsGoldens(t *testing.T) {
	const (
		agentRepo   = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2001"
		plannerRepo = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2002"
		run         = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2003"
		thread      = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2004"
		allThread   = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2005"
		enclave     = "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2006"
	)
	fix := &sidecar.AgentListEntry{Name: "fix", Host: "laptop", Harness: "pi", Model: "chutes-qwen3.8-27b-tee-high",
		Parent: "planner", AgentRepo: agentRepo, Started: "2026-12-15T08:40:00Z", State: "working", StatusAge: 42,
		Activity: "editing", Task: "Fix the flaky upload test", Run: run, Updated: "2026-12-15T09:29:18Z",
		Summary: "Found the race in the upload retry loop.", SummaryAge: 300, SummarySource: "agent", Trusted: true}
	planner := &sidecar.AgentListEntry{Name: "planner", Host: "laptop", Harness: "pi", Model: "local-gemma-4-e2b-off",
		AgentRepo: plannerRepo, Started: "2026-12-15T08:30:00Z", Retired: "2026-12-15T09:00:00Z", State: "offline",
		StatusAge: 1800, Updated: "2026-12-15T09:00:00Z", Trusted: true}
	list := &sidecar.AgentList{
		Agents: []*sidecar.AgentListEntry{{Name: "dana", Person: true, Trusted: true}, fix, planner},
		Island: &sidecar.AgentsIsland{Name: "laptop"},
	}
	inbox := &sidecar.AgentPersonInbox{Threads: []*sidecar.AgentPersonThread{
		{Thread: thread, Repo: agentRepo, Latest: "2026-12-15T09:12:00Z", Messages: []*sidecar.AgentInboxMessage{
			{Thread: thread, Repo: agentRepo, Id: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2101", Seq: 1, Kind: "message", From: "person",
				Trust: "person", FromVerified: true, To: "fix", Subject: "status?", Body: "How close is the upload fix?",
				Created: "2026-12-15T09:10:00Z"},
			{Thread: thread, Repo: agentRepo, Id: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2102", Seq: 2, Kind: "reply", From: "fix",
				Trust: "member_run", FromVerified: true, To: "dana", Body: "The retry loop races its own timer; a fix is up.",
				Refs:    []*sidecar.AgentToolRef{{Repo: agentRepo, Path: "notes/upload-race.md", Version: 3}},
				Created: "2026-12-15T09:12:00Z"},
		}},
		{Thread: allThread, Repo: plannerRepo, Closed: true, ToAll: true, Latest: "2026-12-15T08:31:00Z",
			Messages: []*sidecar.AgentInboxMessage{{Thread: allThread, Repo: plannerRepo, Id: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2103",
				Seq: 1, Kind: "message", From: "person", Trust: "person", FromVerified: true, To: "*", Subject: "Today",
				Body: "Upload first, then the docs.", Created: "2026-12-15T08:31:00Z"}}},
	}}
	graph := &sidecar.AgentsGraph{
		Nodes: []*sidecar.AgentsGraphNode{{AgentListEntry: fix, Enclave: enclave}, {AgentListEntry: planner}},
		Edges: []*sidecar.AgentsGraphEdge{
			{Kind: sidecar.AgentsGraphEdgeLaunch, From: "planner", To: "fix", Trusted: true},
			{Kind: sidecar.AgentsGraphEdgeConversation, From: "planner", To: "fix", Thread: thread, Repo: agentRepo, Messages: 2,
				Latest: "2026-12-15T09:12:00Z", Trusted: true},
		},
		Unverified: 1,
		Enclaves:   []*sidecar.AgentsGraphEnclave{{Key: enclave, Name: "build-box", Agents: []string{"fix"}}},
		Agent: &sidecar.AgentsGraphAgent{Name: "fix",
			Summaries: []*sidecar.AgentsGraphSummary{{Version: 2, Time: "2026-12-15T09:25:00Z", Source: "agent",
				Text: "Found the race in the upload retry loop.", Trusted: true}},
			Threads: []*sidecar.AgentsGraphThread{{Thread: thread, Repo: agentRepo, Messages: 2}}},
	}
	sent := &sidecarAgentsSendReply{AgentSendToolResult: &sidecar.AgentSendToolResult{Id: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2104",
		Thread: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b2105", Repo: agentRepo, Seq: 1, Kind: "message", To: "fix",
		RecipientState: "working"}, Person: true}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodAgentsList: list, sidecarControlMethodAgentsInbox: inbox,
		sidecarControlMethodAgentsGraph: graph, sidecarControlMethodAgentsSend: sent,
	})
	agents := (&Sidecar{remote: daemon}).Agents()
	listJson, err := agents.List()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Agents list", appBotGoldenFile(t, "list-person-view.json"), listJson)
	inboxJson, err := agents.Inbox(`{}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Agents inbox", appBotGoldenFile(t, "inbox.json"), inboxJson)
	graphJson, err := agents.Graph(`{"agent":"fix"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Agents graph with an agent", appBotGoldenFile(t, "graph-agent.json"), graphJson)
	sendJson, err := agents.Send(`{"to":"fix","subject":"status?","body":"How close is the upload fix?"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Agents send", appBotGoldenFile(t, "send.json"), sendJson)
	for _, call := range daemon.taken() {
		if call.confirmed != (call.method == sidecarControlMethodAgentsSend) {
			t.Fatalf("%s went with confirmation %t", call.method, call.confirmed)
		}
	}
	if answer, err := agents.State(); answer != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
		t.Fatalf("the remote State answered %q and %v", answer, err)
	}
	if answer, err := agents.Graph(`{"agent":"fix","extra":1}`); answer != "" || !errors.Is(err, errSidecarAgentsRequest) {
		t.Fatalf("a request Graph cannot take answered %q and %v", answer, err)
	}

	client := newTestAgentsListenerClient(t, newTestAgentsListenerLiveRepo())
	stateJson, err := sidecarAgentsJson(client.State(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	state := &sidecar.AgentsState{}
	if err := json.Unmarshal([]byte(stateJson), state); err != nil || state.Version != 1 || state.ActiveCount != 0 {
		t.Fatalf("want version 1 and no agent active, got %s: %v", stateJson, err)
	}
	checkAppGolden(t, "Agents state", appBotGoldenFile(t, "state.json"), stateJson)

	if answer, err := newSidecarAgents(&sidecarComputeArgs{}).List(); answer != "" || !errors.Is(err, errSidecarAgentsNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// One golden of the bot half: its file under the sdk root and the call that writes it, as the README's row names it.
type appBotGolden struct {
	file string
	call string
}

// The surfaces of the bot half, each a directory under testdata/app holding only the goldens appBotGoldens lists.
func appBotGoldenSurfaces() []string {
	return []string{"agents", "listeners", "team", "models", "harness", "calendar", "compute"}
}

// Every golden of the bot half, in the README's order.
func appBotGoldens() []*appBotGolden {
	return []*appBotGolden{
		{file: "testdata/app/listeners/list-this-device.json", call: `Sidecar.Listeners().List({"include_own_view":false})`},
		{file: "testdata/app/agents/list-person-view.json", call: `Sidecar.Agents().List()`},
		{file: "testdata/app/agents/inbox.json", call: `Sidecar.Agents().Inbox({})`},
		{file: "testdata/app/agents/graph-agent.json", call: `Sidecar.Agents().Graph({"agent":"fix"})`},
		{file: "testdata/app/agents/send.json", call: `Sidecar.Agents().Send({"to":"fix","subject":"status?","body":"How close is the upload fix?"})`},
		{file: "testdata/app/agents/state.json", call: `Sidecar.Agents().State()`},
		{file: "testdata/app/listeners/list-other-devices.json", call: `Sidecar.Listeners().List({"include_own_view":false})`},
		{file: "testdata/app/listeners/list-subnets.json", call: `Sidecar.Listeners().List({"include_own_view":false})`},
		{file: "testdata/app/listeners/list-subnets-incomplete.json", call: `Sidecar.Listeners().List({"include_own_view":false})`},
		{file: "testdata/app/listeners/list-lan-devices.json", call: `Sidecar.Listeners().List({"include_own_view":false})`},
		{file: "testdata/app/listeners/plan-rule.json", call: `Sidecar.Listeners().PlanRule({"sidecar":"<laptop>","kind":"socket","proto":"tcp","port":3000})`},
		{file: "testdata/app/listeners/plan-rule-unplanned.json", call: `Sidecar.Listeners().PlanRule({"sidecar":"<laptop>","kind":"socket","proto":"tcp","port":3000})`},
		{file: "testdata/app/listeners/add-rule-stale.json", call: `Sidecar.Listeners().AddRule("<plan>")`},
		{file: "testdata/app/team/state-team-admin.json", call: `Sidecar.Team().State()`},
		{file: "testdata/app/team/state-no-credential.json", call: `Sidecar.Team().State()`},
		{file: "testdata/app/team/invite-refused-credential.json", call: `Sidecar.Team().Invite({"email":"priya@team-test.example"})`},
		{file: "testdata/app/models/catalog-device.json", call: `Sidecar.Models().Catalog()`},
		{file: "testdata/app/models/catalog.json", call: `Sidecar.Models().Catalog()`},
		{file: "testdata/app/models/picker.json", call: `Sidecar.Models().Picker("files", true)`},
		{file: "testdata/app/models/recommended.json", call: `Sidecar.Models().Recommended()`},
		{file: "testdata/app/models/recommended-none-fits.json", call: `Sidecar.Models().Recommended()`},
		{file: "testdata/app/models/settings.json", call: `Sidecar.Models().Settings()`},
		{file: "testdata/app/harness/agents.json", call: `Sidecar.Harness().Agents()`},
		{file: "testdata/app/harness/runs-with-tree.json", call: `Sidecar.Harness().Runs({"run":"<run>","tree":true})`},
		{file: "testdata/app/calendar/links.json", call: `Sidecar.Calendar().Links()`},
		{file: "testdata/app/calendar/links-for-member-refused.json", call: `Sidecar.Calendar().LinksForMember("<member>")`},
		{file: "testdata/app/calendar/list.json", call: `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22","calendar":"personal"})`},
		{file: "testdata/app/calendar/list-refused-no-link.json", call: `Sidecar.Calendar().List({"start":"2026-12-15","end":"2026-12-22"})`},
		{file: "testdata/app/compute/balance.json", call: `Sidecar.Compute().Balance()`},
		{file: "testdata/app/compute/balance-refused.json", call: `Sidecar.Compute().Balance()`},
		{file: "testdata/app/compute/tiers-member.json", call: `Sidecar.Compute().Tiers()`},
		{file: "testdata/app/compute/tiers-owner.json", call: `Sidecar.Compute().Tiers()`},
		{file: "testdata/app/compute/upgrade-cap.json", call: `Sidecar.Compute().Upsell({"action":"enclave","reason":"balance","can_link":true})`},
		{file: "testdata/app/compute/storage-estimate.json", call: `Sidecar.Compute().StorageEstimate(40000000000)`},
		{file: "testdata/app/compute/suggestions-first.json", call: `Sidecar.Compute().Suggestions("")`},
		{file: "testdata/app/compute/suggestions-compute.json", call: `Sidecar.Compute().Suggestions({"burner_used":true})`},
		{file: "testdata/app/compute/ask-admin.json", call: `Sidecar.Compute().Upsell("model")`},
		{file: "testdata/app/compute/terms.json", call: `Sidecar.Compute().Terms()`},
		{file: "testdata/app/compute/spend-by-member.json", call: `Sidecar.Compute().Spend({"by":"member"})`},
		{file: "testdata/app/compute/charges.json", call: `Sidecar.Compute().Charges({"cursor":"page-2"})`},
	}
}

// The case's golden file of name: its file, failing the test where appBotGoldens has no such case, or more than one
// case of that name, so a test never writes or compares another surface's golden.
func appBotGoldenFile(t *testing.T, name string) string {
	t.Helper()
	files := []string{}
	for _, golden := range appBotGoldens() {
		if filepath.Base(golden.file) == name {
			files = append(files, golden.file)
		}
	}
	if len(files) != 1 {
		t.Fatalf("want one bot golden case %s, got %v", name, files)
	}
	return files[0]
}

// Team's state for a team network whose person is an Admin, every part read with the person's sign-in from the team
// test server, the roles from the verified config: the members, the removal the config still owes, the devices
// without their connections' hosts, the keys and clients, the domain and the zone. No token reaches the answer.
func TestAppTeamStateGolden(t *testing.T) {
	server := newTeamTestServer()
	teamTestServeTeam(server)
	core := &testTeamCore{
		network: teamTestConnectId(t, credentialTestNetworkId), networkKnown: true, signedKnown: true,
		roles: map[sidecar.Id]string{
			teamTestSidecarId(t, teamTestMemberId):      "admin",
			teamTestSidecarId(t, teamTestOtherMemberId): "auditor",
			teamTestSidecarId(t, teamTestOwedMemberId):  "member",
		},
	}
	networkJwt := teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId)
	team, _, clientJwt := newTestTeamWithApi(t, server, core, networkJwt)
	team.refresh()
	stateJson, err := team.State()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stateJson, networkJwt) || strings.Contains(stateJson, clientJwt) {
		t.Fatal("the Team state holds a token")
	}
	state := teamTestRead(t, team)
	if !state.Team || state.Role != "admin" || len(state.Unavailable) != 0 || len(state.Members) != 2 {
		t.Fatalf("want the Admin's whole team state, got %s", stateJson)
	}
	checkAppGolden(t, "Team state", appBotGoldenFile(t, "state-team-admin.json"), stateJson)
}

// Team's refusals: the state without a network credential names the credential, and an action without one answers
// its refusal JSON, ok false with the credential code, with no error.
func TestAppTeamRefusalGoldens(t *testing.T) {
	team := newTestTeam(t, &testTeamCore{})
	team.refresh()
	stateJson, err := team.State()
	if err != nil {
		t.Fatal(err)
	}
	state := teamTestRead(t, team)
	if network := teamTestUnavailable(state, sidecarTeamPartNetwork); state.SignedIn || network == nil || network.Code != sidecarTeamCodeCredential {
		t.Fatalf("want the state naming the credential, got %s", stateJson)
	}
	checkAppGolden(t, "Team state without a credential", appBotGoldenFile(t, "state-no-credential.json"), stateJson)

	inviteJson, err := team.Invite(`{"email":"priya@team-test.example"}`)
	if err != nil {
		t.Fatal(err)
	}
	answer := teamTestAnswerOf(t)(inviteJson, nil)
	if answer["ok"] != false || answer["code"] != sidecarTeamCodeCredential {
		t.Fatalf("want the credential refusal, got %s", inviteJson)
	}
	checkAppGolden(t, "Team invite refused", appBotGoldenFile(t, "invite-refused-credential.json"), inviteJson)
}

// Models' answers on the remote backend from the daemon's own types: the catalog with a local, a TEE and two search
// rows, the recommendation and none fitting, and the person's models key. A Sidecar with no core answers an error
// and no JSON. That the local core's catalog is the same JSON as the daemon's is TestModelsCatalogJson's.
func TestAppModelsGoldens(t *testing.T) {
	listing := testModelsListing()
	// Show both the unmeasured default and a catalog decision from a dated measurement.
	listing.Entries[0].HarnessStrength = sidecar.HarnessStrengthStrong
	listing.Entries[1].HarnessStrength = sidecar.HarnessStrengthWeak
	listing.Entries[1].Measured = true
	listing.Entries[1].MeasuredOn = "2026-12-14"
	listing.Entries[1].Tier = sidecar.ModelTierLight
	listing.Search = []sidecar.InferModelsSearchEntry{
		{Name: "search/parallel/fast", Provider: "parallel", Label: sidecar.ComputeLabelNone, Tier: sidecar.ModelTierNotPrivate, UsdPerSearch: "0.012",
			Disclosure: "A synthetic summary of the parallel search disclosure."},
	}
	none := testModelsListing()
	none.Recommended = ""
	settings := &sidecar.InferModelsSettings{
		Default: "chutes-qwen3.8-27b-tee-high", Allow: []string{"chutes-*", "local-*"}, SignInMail: "withhold", SearchEngine: "auto",
		Tiers:   []sidecar.ModelTier{sidecar.ModelTierEnterprise, sidecar.ModelTierLight},
		TeeOnly: true,
		Harness: map[string]map[string]string{"pi": {"fast": "local-gemma-4-e2b-off", "smart": "chutes-qwen3.8-27b-tee-high"}},
		Agents:  map[string]string{"planner": "chutes-qwen3.8-27b-tee-high"},
	}
	forFiles := testModelsListing()
	for i, member := range forFiles.Entries {
		member.HarnessStrength = listing.Entries[i].HarnessStrength
		member.Measured = listing.Entries[i].Measured
		member.MeasuredOn = listing.Entries[i].MeasuredOn
		member.Tier = listing.Entries[i].Tier
	}
	forFiles.Entries[1].Unavailable = "Unavailable under the current team policy"
	var err error
	forFiles.Picker, err = sidecar.BuildInferPicker(forFiles, nil, "files", true, forFiles.Recommended)
	if err != nil {
		t.Fatal(err)
	}
	daemon := newTestModelsDaemon(map[string][]any{
		sidecarControlMethodModelsList:     {listing, listing, none, forFiles},
		sidecarControlMethodModelsSettings: {settings},
	})
	models := testModelsRemote(t, daemon)

	catalogJson, err := models.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Models catalog", appBotGoldenFile(t, "catalog.json"), catalogJson)
	device, err := sidecarDeviceModelCatalog(listing, func() ([]*sidecar.InferCacheShare, error) {
		return []*sidecar.InferCacheShare{{Model: "chutes-qwen3.8-27b-tee", Calls: 12, InputTokens: 10000, CachedTokens: 7800, CacheWriteTokens: 600}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Device cache shares", appBotGoldenFile(t, "catalog-device.json"), string(device))
	recommendedJson, err := models.Recommended()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Models recommendation", appBotGoldenFile(t, "recommended.json"), recommendedJson)
	noneJson, err := models.Recommended()
	if err != nil {
		t.Fatal(err)
	}
	recommendation := &sidecarModelsRecommendation{}
	if err := json.Unmarshal([]byte(noneJson), recommendation); err != nil || recommendation.Name != "" || recommendation.Reason != sidecarModelsNoneFits {
		t.Fatalf("want none fitting, got %s: %v", noneJson, err)
	}
	checkAppGolden(t, "Models recommendation, none fitting", appBotGoldenFile(t, "recommended-none-fits.json"), noneJson)
	settingsJson, err := models.Settings()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Models settings", appBotGoldenFile(t, "settings.json"), settingsJson)
	picked, err := models.Picker("files", true)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Models picker", appBotGoldenFile(t, "picker.json"), picked)

	if answer, err := newSidecarModels(&sidecarComputeArgs{}).Catalog(); answer != "" || !errors.Is(err, errSidecarModelsNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// Harness's answers: the agents on the remote backend after NewAgent, as the daemon's harness.agents lists them, and the
// run view with a run's tree on the local view over a run history with fixed ids. A filter the view does not read
// answers an error and no JSON.
func TestAppHarnessGoldens(t *testing.T) {
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodHarnessAgent: &sidecarControlHarnessAgentReply{
		Agent: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d", Name: "planner", Run: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c3e",
		Model: "chutes-qwen3.8-27b-tee-high", Strength: sidecar.HarnessStrengthStrong, Created: true,
	}, sidecar.HarnessDaemonMethodAgents: &sidecar.HarnessAgentsReply{Agents: []*sidecar.HarnessAgentState{{
		Agent: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d", Name: "planner", Run: "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c3e",
		Model: "chutes-qwen3.8-27b-tee-high", Strength: sidecar.HarnessStrengthStrong,
	}}}})
	remote, err := newSidecarHarness(&sidecarComputeArgs{ctx: t.Context(), remote: daemon}, "{}")
	if err != nil {
		t.Fatal(err)
	}
	if agentId, err := remote.NewAgent(`{"name":"planner","model":"chutes-qwen3.8-27b-tee-high"}`); err != nil || agentId != "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d" {
		t.Fatalf("NewAgent answered %q and %v", agentId, err)
	}
	agentsJson, err := remote.Agents()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Harness agents", appBotGoldenFile(t, "agents.json"), agentsJson)

	world := newSidecarHarnessTestWorld(t, nil, true)
	runId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c3e")
	continued := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c4f")
	nodeId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c50")
	agentId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c2d")
	logId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c61")
	deviceId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1c72")
	firstMillis := time.Date(2026, time.December, 14, 9, 0, 0, 0, time.UTC).UnixMilli()
	world.view.history = &sidecarHarnessTestHistory{sizes: &sidecar.SessionSizes{
		LogId: logId,
		Runs: []*sidecar.SessionRunSize{{RunId: runId, AgentId: &agentId, AgentLabel: "planner", Model: "chutes-qwen3.8-27b-tee-high",
			WriterSidecarId: deviceId, ContinuesRunId: &continued, FirstMillis: firstMillis, LastMillis: firstMillis + 90_000,
			NodeCount: 12, NodeByteCount: 9000, BlobCount: 2, BlobByteCount: 16 << 20}},
		ByAgent:        []*sidecar.SessionSizeGroup{{Id: agentId, RunCount: 1, NodeByteCount: 9000, BlobByteCount: 16 << 20}},
		ByDevice:       []*sidecar.SessionSizeGroup{{Id: deviceId, RunCount: 1, NodeByteCount: 9000, BlobByteCount: 16 << 20}},
		NodeByteCount:  9000,
		BlobByteCount:  16 << 20,
		VaultByteCount: 4096,
		Caps: &sidecar.SessionCapState{StorageLimit: 20 << 20, NetworkCap: 64 << 20, NetworkUsed: 16<<20 + 9000, MemberShare: 0.25,
			MemberCap: 16 << 20, MemberUsed: 16<<20 + 9000, AtMemberCap: true, Warning: sidecar.SessionCapMember, ExpiryNeed: 4 << 20,
			CheckedMillis: firstMillis + 120_000},
		Tree: []*sidecar.SessionTreeNode{{NodeId: &nodeId, Type: sidecar.SessionNodeMessage, State: sidecar.RecordEntryLive,
			ByteCount: 750, PartCount: 2, PrunedPartCount: 1}},
	}}
	runsJson, err := world.view.Runs(`{"run":"` + runId.String() + `","tree":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Harness runs", appBotGoldenFile(t, "runs-with-tree.json"), runsJson)
	if answer, err := world.view.Runs(`{"unknown":true}`); answer != "" || !errors.Is(err, errSidecarHarnessRequest) {
		t.Fatalf("a filter the view does not read answered %q and %v", answer, err)
	}
}

// Calendar's answers on the remote backend from the daemon's own types: the links, by host alone, and a week's
// events; the list's refusal with no link, which is an answer and not an error; and the native member-bound read's
// refusal without an admission. A Sidecar with no core answers an error and no JSON.
func TestAppCalendarGoldens(t *testing.T) {
	views := testSidecarCalendarViews()
	views[0].RepoId = teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1d01")
	views[1].RepoId = teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1d02")
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodCalendarLinkLs: views,
		sidecarControlMethodCalendarList: &sidecar.CalendarListResult{
			Kind:      sidecar.CalendarToolList,
			Calendars: []*sidecar.CalendarListedCalendar{{Label: "personal", Host: "caldav.calendar.example", Writable: true, Default: true}},
			Events: []*sidecar.CalendarListedEvent{{Calendar: "personal", Uid: "standup@calendar.example", Title: "Standup",
				Start: "2026-12-15T09:00:00Z", End: "2026-12-15T09:15:00Z", Attendees: 3}},
		},
	})
	calendar := newSidecarCalendar(&sidecarComputeArgs{remote: daemon}, nil)
	linksJson, err := calendar.Links()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(linksJson, testSidecarCalendarSecret) {
		t.Fatal("the links hold a secret")
	}
	checkAppGolden(t, "Calendar links", appBotGoldenFile(t, "links.json"), linksJson)
	listJson, err := calendar.List(`{"start":"2026-12-15","end":"2026-12-22","calendar":"personal"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Calendar list", appBotGoldenFile(t, "list.json"), listJson)

	refused := newTestComputeDaemon(map[string]any{sidecarControlMethodCalendarList: &sidecar.DaemonCalendarRefusalReply{
		Refusal: &sidecar.DaemonCalendarRefusal{Code: string(sidecar.CalendarCodeNoLink)}}})
	refusedJson, err := newSidecarCalendar(&sidecarComputeArgs{remote: refused}, nil).List(`{"start":"2026-12-15","end":"2026-12-22"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Calendar list refused", appBotGoldenFile(t, "list-refused-no-link.json"), refusedJson)

	native := newSidecarCalendar(&sidecarComputeArgs{local: &sidecar.Sidecar{}}, nil)
	memberJson, err := native.LinksForMember("019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1d03")
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Calendar member links refused", appBotGoldenFile(t, "links-for-member-refused.json"), memberJson)

	if answer, err := newSidecarCalendar(&sidecarComputeArgs{}, nil).Links(); answer != "" || !errors.Is(err, errSidecarCalendarNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// Compute's answers on the remote backend from the daemon's own types: the balance, the balance refused with its
// code, which is an answer and not an error, the plans of a member who can ask but cannot buy, and
// the terms. A Sidecar with no core answers an error and no JSON. That the core's answers are the same JSON as the
// daemon's is TestSidecarComputeJsonShapes'.
func TestAppComputeGoldens(t *testing.T) {
	terms := testComputeTerms()
	terms.Accepted[0].MemberId = teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1e01")
	balance := testComputeBalance(false, true)
	expiry := time.Date(2027, 12, 16, 0, 0, 0, 0, time.UTC)
	balance.CreditExpireTime = &expiry
	balance.StorageReserve = &sidecar.ComputeStorageReserve{AmountNanoUsd: 4_931_506_850, TargetNanoUsd: 4_931_506_850, HeldBytes: 100_000_000_000, Funded: true}
	balance.Reserves = []*sidecar.ComputeReserve{{
		ReserveId:     teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1e02"),
		EnclaveId:     teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b1e03"),
		PeriodStartMs: time.Date(2026, 11, 25, 0, 0, 0, 0, time.UTC).UnixMilli(), PeriodEndMs: time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC).UnixMilli(),
		AmountNanoUsd: 4_320_000_000, LeftNanoUsd: 4_320_000_000, Source: "person", Renew: true, Open: true,
	}}
	indexerDaysLeft := int64(12)
	balance.IndexerDaysLeft = &indexerDaysLeft
	tiers := &sidecar.ComputeTiers{SalesOpen: true, CreditOpen: true, NetworkPlan: "team", Paygo: &sidecar.ComputePaygo{State: "off"},
		Plans: []*sidecar.ComputePlan{
			{Plan: "community", Name: "Community"}, {Plan: "network_pro", Name: "Pro", MonthNanoUsd: 5_000_000_000, YearNanoUsd: 40_000_000_000},
			{Plan: "mini", Name: "Compute Mini", Tier: "mini", MonthNanoUsd: 14_990_000_000, ComputeCredits: 5},
			{Plan: "pro", Name: "Compute Pro", Tier: "pro", MonthNanoUsd: 29_990_000_000, ComputeCredits: 15},
			{Plan: "ultra", Name: "Compute Ultra", Tier: "ultra", MonthNanoUsd: 99_990_000_000, ComputeCredits: 70},
			{Plan: "team", Name: "Team", MonthNanoUsd: 10_000_000_000, YearNanoUsd: 80_000_000_000},
		},
		PriceList: json.RawMessage(`{"catalog_version":7,"credits":{"step_nano_usd":5000000000,"card_min_nano_usd":5000000000,"card_max_nano_usd":500000000000,"crypto_min_nano_usd":5000000000,"crypto_max_nano_usd":100000000000}}`),
	}
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeBalance: balance,
		sidecarControlMethodComputeTiers:   tiers,
		sidecarControlMethodComputeTerms:   terms,
	})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	balanceJson, err := compute.Balance()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Compute balance", appBotGoldenFile(t, "balance.json"), balanceJson)
	plansJson, err := compute.Tiers()
	if err != nil {
		t.Fatal(err)
	}
	plans := &sidecar.ComputeTiers{}
	if err := json.Unmarshal([]byte(plansJson), plans); err != nil || plans.MayBuy || len(plans.Plans) != 6 || plans.Upsell(sidecar.ComputeAction{Action: "model", Reason: "balance"}).Sheet != "request" {
		t.Fatalf("member plan rights: %s, %v", plansJson, err)
	}
	checkAppGolden(t, "Compute plans for a member", appBotGoldenFile(t, "tiers-member.json"), plansJson)
	ask, err := compute.Upsell("model")
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Ask for the covering plan", appBotGoldenFile(t, "ask-admin.json"), ask)
	termsJson, err := compute.Terms()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Compute terms", appBotGoldenFile(t, "terms.json"), termsJson)

	refused := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeBalance: &sidecarComputeRefusalReply{
		Refusal: &sidecarComputeRefusal{Code: "may_not_buy", RetryAfterMs: 1500}}})
	refusedJson, err := newSidecarCompute(&sidecarComputeArgs{remote: refused}).Balance()
	if err != nil {
		t.Fatal(err)
	}
	if refusal := sidecarComputeRemoteRefusal(refusedJson); refusal == nil || refusal.Code != "may_not_buy" {
		t.Fatalf("want the refusal answered, got %s", refusedJson)
	}
	checkAppGolden(t, "Compute balance refused", appBotGoldenFile(t, "balance-refused.json"), refusedJson)

	if answer, err := newSidecarCompute(&sidecarComputeArgs{}).Balance(); answer != "" || !errors.Is(err, errSidecarComputeNoCore) {
		t.Fatalf("a Sidecar with no core answered %q and %v", answer, err)
	}
}

// T63 to T67 use the SDK's catalog and decisions. The app must not infer
// an upgrade from the amount of the person's balance or a local price.
func TestAppComputePlanGoldens(t *testing.T) {
	plans := []*sidecar.ComputePlan{
		{Plan: "community", Name: "Community"},
		{Plan: "network_pro", Name: "Pro", MonthNanoUsd: 5_000_000_000, YearNanoUsd: 40_000_000_000},
	}
	for _, product := range sidecar.ComputeStoreProducts(nil) {
		plans = append(plans, &sidecar.ComputePlan{
			Plan: product.Tier.String(), Name: product.Tier.Name(), Tier: product.Tier.String(),
			MonthNanoUsd: product.PriceNanoUsd, ComputeCredits: product.ComputeCredits,
			GrantNanoUsd:      4_380_000_000 + product.ComputeCredits*1_000_000_000,
			AppStoreProductId: product.ProductId, PlayProductId: product.ProductId,
		})
	}
	plans = append(plans, &sidecar.ComputePlan{Plan: "team", Name: "Team", MonthNanoUsd: 10_000_000_000, YearNanoUsd: 80_000_000_000})
	tiers := &sidecar.ComputeTiers{
		Plans: plans, SalesOpen: true, CreditOpen: true, NetworkPlan: "network_pro", MayBuy: true,
		Period: &sidecar.ComputePeriod{
			Tier: "mini", State: "active", Market: "google_play",
			StartMs: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC).UnixMilli(),
			EndMs:   time.Date(2027, 1, 14, 12, 0, 0, 0, time.UTC).UnixMilli(),
		},
		Paygo: &sidecar.ComputePaygo{
			State: "on", BlockNanoUsd: 5_000_000_000, ThresholdNanoUsd: 5_000_000_000,
			BillAtNanoUsd: 50_000_000_000, CapNanoUsd: 15_000_000_000, PeriodBlocksNanoUsd: 15_000_000_000,
		},
		PriceList: json.RawMessage(`{
			"credits":{"step_nano_usd":5000000000,"card_min_nano_usd":5000000000,"card_max_nano_usd":500000000000,"crypto_min_nano_usd":5000000000,"crypto_max_nano_usd":100000000000},
			"enclaves":[{"provider":"cathedral","shape_id":"cpu-1","hour_nano_usd":6000000,"month_nano_usd":4380000000}],
			"enclave_offers":[
				{"provider":"cathedral","shape_id":"cpu-1","hour_nano_usd":6000000,"reserve_nano_usd":4320000000},
				{"provider":"hippius","shape_id":"cpu-1","hour_nano_usd":8000000,"reserve_nano_usd":5760000000}
			]
		}`),
	}
	daemon := newTestComputeDaemon(map[string]any{sidecarControlMethodComputeTiers: tiers})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	catalog, err := compute.Tiers()
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Compute Mini on Play", appBotGoldenFile(t, "tiers-owner.json"), catalog)
	prompt, err := compute.Upsell(`{"action":"enclave","reason":"balance","can_link":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Upgrade and cap", appBotGoldenFile(t, "upgrade-cap.json"), prompt)
	store, err := compute.StorageEstimate(40_000_000_000)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Hosted file estimate", appBotGoldenFile(t, "storage-estimate.json"), store)
	first, err := compute.Suggestions("")
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "First suggestions", appBotGoldenFile(t, "suggestions-first.json"), first)
	third, err := compute.Suggestions(`{"burner_used":true}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Suggestions after Burner", appBotGoldenFile(t, "suggestions-compute.json"), third)
}

// Compute's spend view and a page of charges on the remote backend, each the view the core's labeler names from the
// server's answer (ComputeLabeler.SpendView and ChargesView, which ur daemon's compute.spend and compute.charges and
// the local core answer alike): the spend by member over a three-day window, its rows named, with the holds and the
// services without charge; and a page of an agent's inference charge and a search charge, each id named. The local
// backend asks the app's 30 days (TestSidecarComputeNativeSpendRequestsThirtyDays): the days' count is the window's,
// the shape the same. A breakdown the view does not take answers an error and no JSON.
func TestAppComputeSpendGoldens(t *testing.T) {
	memberId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b4001")
	sidecarId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b4002")
	agentId := teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b4003")
	labeler := sidecar.NewComputeLabeler(t.Context(), &sidecar.ComputeLabelSources{
		Members: func(context.Context) (map[sidecar.Id]string, error) {
			return map[sidecar.Id]string{memberId: "Priya"}, nil
		},
		Sidecars: func(context.Context) (map[sidecar.Id]string, error) {
			return map[sidecar.Id]string{sidecarId: "laptop"}, nil
		},
		Catalog: func(context.Context) (map[string]bool, error) {
			return map[string]bool{"chutes-qwen3.8-27b-tee-high": true, "search/parallel/fast": true}, nil
		},
	}, nil, nil, nil)
	figures := func(amount int64, count int64, units sidecar.ComputeUnits) *sidecar.ComputeSpendFigures {
		return &sidecar.ComputeSpendFigures{AmountNanoUsd: amount, Count: count, Units: units}
	}
	inference := sidecar.ComputeUnits{InputTokens: 12_000, OutputTokens: 3_000, CachedTokens: 2_000, CacheWriteTokens: 400, CacheWriteLongTokens: 100}
	search := sidecar.ComputeUnits{Searches: 4}
	// four searches, one of them refunded: the refund nets out of the amount and counts apart
	searched := &sidecar.ComputeSpendFigures{AmountNanoUsd: 36_000_000, RefundedNanoUsd: 12_000_000, Count: 4, Units: search}
	spend := labeler.SpendView(&sidecar.ComputeSpend{
		By:             sidecar.ComputeSpendByMember,
		Days:           []string{"2026-12-13", "2026-12-14", "2026-12-15"},
		FirstChargeDay: "2026-10-02",
		HeldNanoUsd:    250_000_000,
		UpdateTime:     time.Date(2026, time.December, 15, 9, 0, 0, 0, time.UTC),
		Lines: []*sidecar.ComputeSpendLine{
			{Kind: sidecar.ComputeChargeKindInference, Total: figures(84_000_000, 40, inference),
				Days: []*sidecar.ComputeSpendFigures{figures(0, 0, sidecar.ComputeUnits{}), figures(4_200_000, 2, inference), figures(2_100_000, 1, inference)},
				Rows: []*sidecar.ComputeSpendRow{{MemberId: &memberId, Total: figures(84_000_000, 40, inference),
					Days: []*sidecar.ComputeSpendFigures{figures(0, 0, sidecar.ComputeUnits{}), figures(4_200_000, 2, inference), figures(2_100_000, 1, inference)}}}},
			{Kind: sidecar.ComputeChargeKindWebSearch, Total: searched,
				Days: []*sidecar.ComputeSpendFigures{figures(0, 0, sidecar.ComputeUnits{}), figures(0, 0, sidecar.ComputeUnits{}), searched},
				Rows: []*sidecar.ComputeSpendRow{{Total: searched,
					Days: []*sidecar.ComputeSpendFigures{figures(0, 0, sidecar.ComputeUnits{}), figures(0, 0, sidecar.ComputeUnits{}), searched}}}},
		},
	})
	start := time.Date(2026, time.December, 15, 8, 59, 0, 0, time.UTC)
	charges := labeler.ChargesView(&sidecar.ComputeCharges{
		Charges: []*sidecar.ComputeChargeRow{
			{ChargeId: teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b4101"), Kind: sidecar.ComputeChargeKindInference,
				SubjectRef: teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b4102"), SidecarId: sidecarId, AgentId: &agentId,
				MemberId: &memberId, CatalogId: "chutes-qwen3.8-27b-tee-high", Provider: 1, Units: inference,
				AmountNanoUsd: 2_100_000, StartTime: start, EndTime: start.Add(20 * time.Second), SettleTime: start.Add(time.Minute)},
			{ChargeId: teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b4103"), Kind: sidecar.ComputeChargeKindWebSearch,
				SubjectRef: teamTestSidecarId(t, "019b1c2d-3e4f-7a5b-8c6d-7e8f9a0b4104"), SidecarId: sidecarId, MemberId: &memberId,
				CatalogId: "search/parallel/fast", Provider: 8, Units: sidecar.ComputeUnits{Searches: 1}, AmountNanoUsd: 12_000_000,
				StartTime: start, EndTime: start.Add(2 * time.Second), SettleTime: start.Add(time.Minute)},
		},
		NextCursor: "page-3",
	})
	daemon := newTestComputeDaemon(map[string]any{
		sidecarControlMethodComputeSpend:   spend,
		sidecarControlMethodComputeCharges: charges,
	})
	compute := newSidecarCompute(&sidecarComputeArgs{remote: daemon})
	spendJson, err := compute.Spend(`{"by":"member"}`)
	if err != nil {
		t.Fatal(err)
	}
	read := &sidecar.ComputeSpendView{}
	if err := json.Unmarshal([]byte(spendJson), read); err != nil || len(read.Lines) != 2 || len(read.Lines[0].Rows) != 1 ||
		read.Lines[0].Rows[0].Name == nil || read.Lines[0].Rows[0].Name.Text != "Priya" || len(read.WithoutCharge) == 0 {
		t.Fatalf("want the spend by member with its rows named, got %s: %v", spendJson, err)
	}
	checkAppGolden(t, "Compute spend by member", appBotGoldenFile(t, "spend-by-member.json"), spendJson)
	chargesJson, err := compute.Charges(`{"cursor":"page-2"}`)
	if err != nil {
		t.Fatal(err)
	}
	checkAppGolden(t, "Compute charges", appBotGoldenFile(t, "charges.json"), chargesJson)
	for _, call := range daemon.taken() {
		if call.confirmed {
			t.Fatalf("%s went confirmed", call.method)
		}
	}
	if answer, err := compute.Spend(`{"by":"device"}`); answer != "" || !errors.Is(err, errSidecarComputeRequest) {
		t.Fatalf("a breakdown the view does not take answered %q and %v", answer, err)
	}
}

// The README's table rows: each golden file it names, with the call beside it.
func appGoldenReadmeRows(t *testing.T) map[string]string {
	t.Helper()
	readme, err := os.ReadFile("testdata/app/README.md")
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	row := regexp.MustCompile("^\\| `([^`]+)` \\| `([^`]+)` \\|")
	for _, line := range strings.Split(string(readme), "\n") {
		if match := row.FindStringSubmatch(line); match != nil {
			rows["testdata/app/"+match[1]] = match[2]
		}
	}
	return rows
}

// Every case of the bot half is present: its golden file exists and the README names it with its call; each bot
// surface's directory holds no golden the list does not name; and every golden file the README names, of either half,
// exists.
func TestAppBotGoldensListed(t *testing.T) {
	rows := appGoldenReadmeRows(t)
	listed := map[string]bool{}
	for _, golden := range appBotGoldens() {
		listed[golden.file] = true
		if _, err := os.Stat(golden.file); err != nil {
			t.Errorf("the case %s has no golden: %v", golden.file, err)
		}
		if call, ok := rows[golden.file]; !ok || call != golden.call {
			t.Errorf("the README names %s with the call %q, want %q", golden.file, call, golden.call)
		}
	}
	for _, surface := range appBotGoldenSurfaces() {
		files, err := filepath.Glob(filepath.Join("testdata/app", surface, "*"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Errorf("the surface %s has no golden", surface)
		}
		for _, file := range files {
			if !listed[filepath.ToSlash(file)] {
				t.Errorf("%s is no listed case", file)
			}
		}
	}
	for file := range rows {
		if _, err := os.Stat(file); err != nil {
			t.Errorf("the README names %s, which does not exist: %v", file, err)
		}
	}
}

// A JSON value with its object members in their written order, so a test can plant one change in a golden and write
// every other byte back as it was.
type appGoldenValue struct {
	// a scalar's JSON text; empty for an object or an array
	scalar string
	object bool
	// an object's member names and their values, in order
	names   []string
	members []*appGoldenValue
	array   bool
	items   []*appGoldenValue
}

// The value data holds, which must be one JSON value.
func appGoldenParse(data []byte) (*appGoldenValue, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := appGoldenParseValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, fmt.Errorf("more than one value: %v", err)
	}
	return value, nil
}

// The next value decoder reads.
func appGoldenParseValue(decoder *json.Decoder) (*appGoldenValue, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch token := token.(type) {
	case json.Delim:
		value := &appGoldenValue{}
		switch token {
		case '{':
			value.object = true
			for decoder.More() {
				nameToken, err := decoder.Token()
				if err != nil {
					return nil, err
				}
				name, ok := nameToken.(string)
				if !ok {
					return nil, fmt.Errorf("a member named %v", nameToken)
				}
				member, err := appGoldenParseValue(decoder)
				if err != nil {
					return nil, err
				}
				value.names = append(value.names, name)
				value.members = append(value.members, member)
			}
		case '[':
			value.array = true
			for decoder.More() {
				item, err := appGoldenParseValue(decoder)
				if err != nil {
					return nil, err
				}
				value.items = append(value.items, item)
			}
		default:
			return nil, fmt.Errorf("an unexpected %v", token)
		}
		// the closing delimiter
		if _, err := decoder.Token(); err != nil {
			return nil, err
		}
		return value, nil
	case string:
		encoded, err := json.Marshal(token)
		if err != nil {
			return nil, err
		}
		return &appGoldenValue{scalar: string(encoded)}, nil
	case json.Number:
		return &appGoldenValue{scalar: token.String()}, nil
	case bool:
		return &appGoldenValue{scalar: strconv.FormatBool(token)}, nil
	case nil:
		return &appGoldenValue{scalar: "null"}, nil
	}
	return nil, fmt.Errorf("an unexpected token %v", token)
}

// The value as compact JSON, its members in order.
func (self *appGoldenValue) encode(out *bytes.Buffer) error {
	switch {
	case self.object:
		out.WriteByte('{')
		for i, name := range self.names {
			if 0 < i {
				out.WriteByte(',')
			}
			encoded, err := json.Marshal(name)
			if err != nil {
				return err
			}
			out.Write(encoded)
			out.WriteByte(':')
			if err := self.members[i].encode(out); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case self.array:
		out.WriteByte('[')
		for i, item := range self.items {
			if 0 < i {
				out.WriteByte(',')
			}
			if err := item.encode(out); err != nil {
				return err
			}
		}
		out.WriteByte(']')
	default:
		out.WriteString(self.scalar)
	}
	return nil
}

// The first value, depth first, for which visit answers true.
func (self *appGoldenValue) find(visit func(*appGoldenValue) bool) *appGoldenValue {
	if visit(self) {
		return self
	}
	for _, child := range slices.Concat(self.members, self.items) {
		if found := child.find(visit); found != nil {
			return found
		}
	}
	return nil
}

// The bytes checkAppGolden compares an answer by: its JSON indented two spaces, one newline after.
func appGoldenFormat(answer []byte) ([]byte, error) {
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, answer, "", "  "); err != nil {
		return nil, err
	}
	formatted.WriteByte('\n')
	return formatted.Bytes(), nil
}

// A change a golden must catch, planted in a fresh parse: change answers false where the golden has nothing to plant
// it in, which only a change not required of every golden may.
type appGoldenPlant struct {
	name     string
	required bool
	change   func(*appGoldenValue) bool
}

// The changes the goldens must catch. Every golden has a member to retype, rename and drop; one whose objects each
// hold a single member (a refusal's {"refusal": {"code"}}) has no order to move.
func appGoldenPlants() []*appGoldenPlant {
	firstMember := func(value *appGoldenValue) bool { return value.object && 0 < len(value.names) }
	return []*appGoldenPlant{
		{name: "a field changes type", required: true, change: func(root *appGoldenValue) bool {
			leaf := root.find(func(value *appGoldenValue) bool { return value.scalar != "" })
			if leaf == nil {
				return false
			}
			if strings.HasPrefix(leaf.scalar, `"`) {
				leaf.scalar = "1"
			} else {
				leaf.scalar = strconv.Quote(leaf.scalar)
			}
			return true
		}},
		{name: "a field is renamed", required: true, change: func(root *appGoldenValue) bool {
			object := root.find(firstMember)
			if object == nil {
				return false
			}
			object.names[0] += "_renamed"
			return true
		}},
		{name: "a field moves", change: func(root *appGoldenValue) bool {
			object := root.find(func(value *appGoldenValue) bool { return value.object && 1 < len(value.names) })
			if object == nil {
				return false
			}
			object.names[0], object.names[1] = object.names[1], object.names[0]
			object.members[0], object.members[1] = object.members[1], object.members[0]
			return true
		}},
		{name: "a field is dropped", required: true, change: func(root *appGoldenValue) bool {
			object := root.find(firstMember)
			if object == nil {
				return false
			}
			object.names, object.members = object.names[1:], object.members[1:]
			return true
		}},
	}
}

// Every bot golden fails a planted change: written back unchanged it is the same bytes, so the comparison is exact,
// and with one field retyped, renamed or dropped, or two moved where an object holds two, it is not. Each change is
// planted in some golden.
func TestAppBotGoldensFailPlantedChanges(t *testing.T) {
	planted := map[string]int{}
	for _, golden := range appBotGoldens() {
		want, err := os.ReadFile(golden.file)
		if err != nil {
			t.Fatal(err)
		}
		for _, plant := range appGoldenPlants() {
			root, err := appGoldenParse(want)
			if err != nil {
				t.Fatalf("%s does not parse: %v", golden.file, err)
			}
			var unchanged bytes.Buffer
			if err := root.encode(&unchanged); err != nil {
				t.Fatal(err)
			}
			if again, err := appGoldenFormat(unchanged.Bytes()); err != nil || !bytes.Equal(again, want) {
				t.Fatalf("%s written back differs: %v\n%s", golden.file, err, again)
			}
			if !plant.change(root) {
				if plant.required {
					t.Errorf("%s has nowhere to plant %s", golden.file, plant.name)
				}
				continue
			}
			var changed bytes.Buffer
			if err := root.encode(&changed); err != nil {
				t.Fatal(err)
			}
			got, err := appGoldenFormat(changed.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Equal(got, want) {
				t.Errorf("%s did not catch %s", golden.file, plant.name)
			}
			planted[plant.name] += 1
		}
	}
	for _, plant := range appGoldenPlants() {
		if planted[plant.name] == 0 {
			t.Errorf("no golden had room for %s", plant.name)
		}
	}
}

// The address ranges a golden may name: the overlay's shared range and the documentation ranges.
func appGoldenSyntheticPrefixes() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("2001:db8::/32"),
	}
}

// No bot golden holds a token, a secret or a real address: no JWT or bearer, no key block, none of the tests'
// canaries, every IP address in the overlay's or a documentation range, and every mail address at an example domain.
func TestAppBotGoldensHoldNoSecret(t *testing.T) {
	never := []string{"eyJ", "Bearer ", "BEGIN ", testSidecarCalendarSecret, "app-password"}
	ipv4 := regexp.MustCompile(`\b[0-9]{1,3}(\.[0-9]{1,3}){3}\b`)
	mail := regexp.MustCompile(`[A-Za-z0-9._%+-]+@([A-Za-z0-9.-]+)`)
	for _, golden := range appBotGoldens() {
		data, err := os.ReadFile(golden.file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		for _, needle := range never {
			if strings.Contains(text, needle) {
				t.Errorf("%s holds %q", golden.file, needle)
			}
		}
		for _, found := range ipv4.FindAllString(text, -1) {
			address, err := netip.ParseAddr(found)
			if err != nil {
				continue
			}
			if !slices.ContainsFunc(appGoldenSyntheticPrefixes(), func(prefix netip.Prefix) bool { return prefix.Contains(address) }) {
				t.Errorf("%s names the address %s, outside the synthetic ranges", golden.file, found)
			}
		}
		for _, match := range mail.FindAllStringSubmatch(text, -1) {
			if !strings.HasSuffix(match[1], ".example") {
				t.Errorf("%s names the mail address %s, not at an example domain", golden.file, match[0])
			}
		}
	}
}
