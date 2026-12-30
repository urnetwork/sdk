//go:build !ios_extension && !js

package sdk

// Listeners() for the apps (LSTN-M13-14; DESIGN-COMPUTE §15.3, §26.4-§26.10): the remote backend's calls and which of
// them are sent as the person's confirmed acts, the local backend over a core's component, an app device's list from
// its VPN component's status, the hook's sink over the device role, and listeners:publish's request at the first start
// and the section's first open.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
	sidecardevice "github.com/urnetwork/sidecar/device"
	"github.com/urnetwork/sidecar/protocol"
)

// A bounded wait for an asynchronous callback; never a sleep.
var testListenersWait = testingScaled(30 * time.Second)

// The remote backend calls the daemon's methods with the paired network; Label, an unhide, a device's unhide and Confirm
// go as the person's confirmed acts, a hide, a device's hide, List, Refresh and the request's read unconfirmed; ports go
// as `ur listeners` writes them; a request the methods cannot take is refused before any call.
func TestSidecarListenersRemoteCallsAndTheirConfirmations(t *testing.T) {
	answer := map[string]any{"v": 1, "disclosure": "acknowledged", "lists": "all", "devices": []any{}}
	empty := map[string]any{}
	daemon := newTestingListenersDaemon(map[string]any{
		sidecarControlMethodListenersView: answer, sidecarControlMethodListenersRefresh: empty,
		sidecarControlMethodListenersLabel: empty, sidecarControlMethodListenersHide: empty, sidecarControlMethodListenersUnhide: empty,
		sidecarControlMethodListenersHideDevice: empty, sidecarControlMethodListenersConfirm: empty, sidecarControlMethodListenersPrompt: empty,
		sidecarControlMethodListenersMap: map[string]any{"exit_code": 0},
	})
	listeners := newSidecarListeners(&sidecarComputeArgs{remote: daemon})

	listJson, err := listeners.List(`{"include_own_view": true}`)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]any{}
	if err := json.Unmarshal([]byte(listJson), &read); err != nil || read["disclosure"] != "acknowledged" || read["lists"] != "all" {
		t.Fatalf("List: %s, %v", listJson, err)
	}
	if views := testAgentsParams[sidecarControlListenersViewParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersView); len(views) != 1 ||
		!views[0].IncludeOwnView || views[0].Network != "the paired network" {
		t.Fatalf("List's params: %+v", views)
	}
	if err := listeners.Label(51820, "udp", "wireguard", "none"); err != nil {
		t.Fatal(err)
	}
	if err := listeners.Label(3000, "", "", ""); err != nil {
		t.Fatal(err)
	}
	labels := testAgentsParams[sidecarControlListenersLabelParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersLabel)
	if len(labels) != 2 || labels[0].Port != "51820/udp" || labels[0].Text != "wireguard" || labels[0].Type != "none" || labels[0].Clear ||
		labels[1].Port != "3000" || !labels[1].Clear {
		t.Fatalf("Label's params: %+v", labels)
	}
	if err := listeners.Hide(3000, "tcp", true); err != nil {
		t.Fatal(err)
	}
	if err := listeners.Hide(3000, "tcp", false); err != nil {
		t.Fatal(err)
	}
	if err := listeners.HideDevice(true); err != nil {
		t.Fatal(err)
	}
	if err := listeners.HideDevice(false); err != nil {
		t.Fatal(err)
	}
	if err := listeners.Confirm(); err != nil {
		t.Fatal(err)
	}
	if err := listeners.Refresh("ab"); err != nil {
		t.Fatal(err)
	}
	enclaveId := sidecar.NewId()
	if err := listeners.Map(enclaveId.String(), 53, "udp"); err != nil {
		t.Fatal(err)
	}
	if maps := testAgentsParams[sidecarControlListenersMapParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersMap); len(maps) != 1 ||
		maps[0].Device != enclaveId.String() || maps[0].Port != "53/udp" || maps[0].Network != "the paired network" {
		t.Fatalf("Map's params: %+v", maps)
	}
	devices := testAgentsParams[sidecarControlListenersHideDeviceParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersHideDevice)
	if len(devices) != 2 || !devices[0].Hidden || devices[1].Hidden {
		t.Fatalf("HideDevice's params: %+v", devices)
	}
	confirmed := map[string][]bool{}
	for _, call := range daemon.taken() {
		confirmed[call.method] = append(confirmed[call.method], call.confirmed)
	}
	for method, want := range map[string][]bool{
		sidecarControlMethodListenersView:       {false},
		sidecarControlMethodListenersLabel:      {true, true},
		sidecarControlMethodListenersHide:       {false},
		sidecarControlMethodListenersUnhide:     {true},
		sidecarControlMethodListenersHideDevice: {false, true},
		sidecarControlMethodListenersConfirm:    {true},
		sidecarControlMethodListenersRefresh:    {false},
		sidecarControlMethodListenersMap:        {true},
	} {
		if !slices.Equal(confirmed[method], want) {
			t.Errorf("%s went confirmed %v, want %v", method, confirmed[method], want)
		}
	}
	if refreshes := testAgentsParams[sidecarControlListenersRefreshParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersRefresh); len(refreshes) != 1 || refreshes[0].Device != "ab" {
		t.Fatalf("Refresh's params: %+v", refreshes)
	}

	// what the methods cannot take goes nowhere
	before := len(daemon.taken())
	if _, err := listeners.List(`{"own": true}`); !errors.Is(err, errSidecarListenersRequest) {
		t.Errorf("an unknown option: %v", err)
	}
	for _, refused := range []error{listeners.Label(0, "tcp", "x", ""), listeners.Label(70000, "tcp", "x", ""), listeners.Hide(80, "sctp", true),
		listeners.Map("not an id", 8000, "tcp"), listeners.Map(sidecar.NewId().String(), 0, "tcp")} {
		if !errors.Is(refused, errSidecarListenersRequest) {
			t.Errorf("a port no one can have meant: %v", refused)
		}
	}
	if len(daemon.taken()) != before {
		t.Fatal("a refused request reached the daemon")
	}
	// a Sidecar with no core answers an error from every call
	none := newSidecarListeners(&sidecarComputeArgs{})
	if _, err := none.List(""); !errors.Is(err, errSidecarListenersNoCore) {
		t.Errorf("no core: %v", err)
	}
}

// PlanRule and AddRule on the remote backend (AN-21's BR4): the plan reads unconfirmed with the entry as List named it,
// the add goes as the person's confirmed act, each answer is the daemon's JSON as it is, and an entry or plan id no
// one can have meant goes nowhere.
func TestSidecarListenersRuleCallsAndTheirConfirmations(t *testing.T) {
	plan := map[string]any{"v": 1, "plan_id": "p", "rule": "{}", "opens_also": []any{map[string]any{"whose": "member", "count": 2}}, "may_edit": true}
	daemon := newTestingListenersDaemon(map[string]any{
		sidecarControlMethodListenersPlanRule: plan,
		sidecarControlMethodListenersAddRule:  map[string]any{"v": 1, "result": "added"},
	})
	listeners := newSidecarListeners(&sidecarComputeArgs{remote: daemon})
	hostId := sidecar.NewId()
	planJson, err := listeners.PlanRule(`{"sidecar": "` + hostId.String() + `", "kind": "socket", "proto": "tcp", "port": 5432}`)
	if err != nil {
		t.Fatal(err)
	}
	read := &sidecar.ListenersRulePlan{}
	if err := json.Unmarshal([]byte(planJson), read); err != nil || read.PlanId != "p" || len(read.OpensAlso) != 1 || read.OpensAlso[0].Count != 2 {
		t.Fatalf("PlanRule: %s, %v", planJson, err)
	}
	plans := testAgentsParams[sidecarControlListenersPlanRuleParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersPlanRule)
	if len(plans) != 1 || plans[0].Sidecar != hostId.String() || plans[0].Kind != "socket" || plans[0].Port != 5432 ||
		plans[0].Network != "the paired network" {
		t.Fatalf("PlanRule's params: %+v", plans)
	}
	resultJson, err := listeners.AddRule("p")
	if err != nil || !strings.Contains(resultJson, `"added"`) {
		t.Fatalf("AddRule: %s, %v", resultJson, err)
	}
	if adds := testAgentsParams[sidecarControlListenersAddRuleParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersAddRule); len(adds) != 1 ||
		adds[0].PlanId != "p" {
		t.Fatalf("AddRule's params: %+v", adds)
	}
	confirmed := map[string][]bool{}
	for _, call := range daemon.taken() {
		confirmed[call.method] = append(confirmed[call.method], call.confirmed)
	}
	if !slices.Equal(confirmed[sidecarControlMethodListenersPlanRule], []bool{false}) ||
		!slices.Equal(confirmed[sidecarControlMethodListenersAddRule], []bool{true}) {
		t.Errorf("confirmations %v", confirmed)
	}
	before := len(daemon.taken())
	for _, entryJson := range []string{"", `{"sidecar": "not an id", "kind": "socket", "port": 80}`,
		`{"sidecar": "` + hostId.String() + `", "kind": "socket", "port": 0}`, `{"sidecar": "` + hostId.String() + `", "port": 80, "extra": 1}`} {
		if _, err := listeners.PlanRule(entryJson); !errors.Is(err, errSidecarListenersRequest) {
			t.Errorf("%q: %v", entryJson, err)
		}
	}
	if _, err := listeners.AddRule(""); !errors.Is(err, errSidecarListenersRequest) {
		t.Errorf("no plan id: %v", err)
	}
	if len(daemon.taken()) != before {
		t.Fatal("a refused request reached the daemon")
	}
}

// PlanAccess, AskAccess and CancelAccess on the remote backend: the plan reads unconfirmed, the two acts go as the
// person's confirmed ones with the entry as List named it, a refusal keeps its meaning, and an entry no one can have
// meant goes nowhere.
func TestSidecarListenersAccessCallsAndTheirConfirmations(t *testing.T) {
	answer := map[string]any{"v": 1, "state": "waiting", "deciders": []any{}, "roles": []any{"admin"}}
	daemon := newTestingListenersDaemon(map[string]any{
		sidecarControlMethodListenersPlanAccess:   answer,
		sidecarControlMethodListenersAskAccess:    answer,
		sidecarControlMethodListenersCancelAccess: answer,
	})
	listeners := newSidecarListeners(&sidecarComputeArgs{remote: daemon})
	entry := `"sidecar": "` + sidecar.NewId().String() + `", "kind": "socket", "proto": "tcp", "port": 5432`
	calls := []func(entry string) (string, error){
		func(entry string) (string, error) { return listeners.PlanAccess(`{`+entry+`}`, 86_400_000) },
		func(entry string) (string, error) {
			return listeners.AskAccess(`{` + entry + `, "for_ms": 86400000, "reason": "the shop", "key": "k1"}`)
		},
		func(entry string) (string, error) { return listeners.CancelAccess(`{` + entry + `}`) },
	}
	for i, call := range calls {
		if accessJson, err := call(entry); err != nil || !strings.Contains(accessJson, `"waiting"`) {
			t.Fatalf("call %d: %s, %v", i, accessJson, err)
		}
	}
	plans := testAgentsParams[sidecarControlListenersPlanAccessParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersPlanAccess)
	asks := testAgentsParams[sidecarControlListenersAskAccessParams](t, daemon.testComputeDaemon, sidecarControlMethodListenersAskAccess)
	if len(plans) != 1 || plans[0].Port != 5432 || plans[0].ForMs != 86_400_000 || plans[0].Network != "the paired network" ||
		len(asks) != 1 || asks[0].Port != 5432 || asks[0].ForMs != 86_400_000 || asks[0].Reason != "the shop" || asks[0].Key != "k1" {
		t.Fatalf("the params: %+v, %+v", plans, asks)
	}
	confirmed := []bool{}
	for _, call := range daemon.taken() {
		confirmed = append(confirmed, call.confirmed)
	}
	if !slices.Equal(confirmed, []bool{false, true, true}) {
		t.Errorf("confirmations %v", confirmed)
	}
	for i, call := range calls {
		if _, err := call(`"sidecar": "not an id", "kind": "socket", "proto": "tcp", "port": 5432`); !errors.Is(err, errSidecarListenersRequest) {
			t.Errorf("call %d with no device: %v", i, err)
		}
	}
	if len(daemon.taken()) != 3 {
		t.Fatal("a refused request reached the daemon")
	}
	for _, refusal := range []error{sidecar.ErrListenersAccessStale, sidecar.ErrListenersAccessNoRule, sidecar.ErrListenersAccessTooMany,
		sidecar.ErrListenersAccessNotWaiting, sidecar.ErrListenersAccessUnavailable} {
		daemon.handle = func(ctx context.Context, method string, params json.RawMessage, confirmed bool) (any, error) {
			return nil, refusal
		}
		if _, err := calls[1](entry); !errors.Is(err, refusal) {
			t.Errorf("%v came as %v", refusal, err)
		}
	}
}

// A VPN component reports a forward and a map; the sidecar role lists both from its status, the forward with where it
// leads and the map with its target, an every-port map left out, and reads the component's VPN as able to send only
// past legacy with its tunnel up (R-LSTN-9, §26.5's own state).
func TestSidecarListenersAppDeviceListsItsVpnComponentsForwards(t *testing.T) {
	device := newTestingListenersDevice()
	device.setStatus(testingListenersStatus("enforcing_doc"))
	host := newSidecarListenersAppHost(device, func() {}, func() {}, nil)
	t.Cleanup(host.close)
	inputs := sidecar.ListenersAppInputsOf(host.listenersStatus())
	inputs.SidecarId, inputs.Now = sidecar.NewId(), time.UnixMilli(1_800_000_000_000)
	list := sidecar.BuildListenersList(inputs, sidecar.DefaultListenersSettings())
	kinds := []protocol.ListenersEntryKind{}
	for _, entry := range list.File.GetEntries() {
		kinds = append(kinds, entry.GetKind())
	}
	if !slices.Equal(kinds, []protocol.ListenersEntryKind{protocol.ListenersEntryKind_LISTENERS_ENTRY_KIND_MAP, protocol.ListenersEntryKind_LISTENERS_ENTRY_KIND_FORWARD}) {
		t.Fatalf("the list: %v", list.File)
	}
	if forward := list.File.GetEntries()[1]; forward.GetPort() != 15432 || forward.GetTo() != "db1:5432" || forward.GetBind() != "0.0.0.0" ||
		forward.GetUntil() != 1_800_003_600_000 {
		t.Fatalf("the forward: %v", forward)
	}
	if mapEntry := list.File.GetEntries()[0]; mapEntry.GetPort() != 8000 || mapEntry.GetTarget() != "192.0.2.20:8000" {
		t.Fatalf("the map: %v", mapEntry)
	}
	// the VPN carries the network only with its tunnel up and the role past legacy
	if host.overlay() {
		t.Fatal("a tunnel that is down carries the network")
	}
	host.TunnelChanged(true)
	if !host.overlay() {
		t.Fatal("an enforcing role's tunnel does not carry the network")
	}
	host.BridgeStatusChanged(testingListenersStatus("legacy"))
	if host.overlay() {
		t.Fatal("a legacy role carries the network")
	}
	// the hook's sink reaches the device role by IP protocol number
	set := sidecar.ListenersListedSetOf(list.File, nil)
	if err := host.SetListed(set, 7); err != nil {
		t.Fatal(err)
	}
	if err := host.Remove([]sidecar.ListenersListedPort{{Protocol: protocol.ListenersProtocol_LISTENERS_PROTOCOL_UDP, Port: 53}}); err != nil {
		t.Fatal(err)
	}
	calls := device.listedCalls()
	if len(calls) != 2 || calls[0].generation != 7 || !slices.Equal(calls[0].ports, []sidecardevice.BridgeListedPort{{Protocol: 6, Port: 8000}}) ||
		!calls[1].remove || !slices.Equal(calls[1].ports, []sidecardevice.BridgeListedPort{{Protocol: 17, Port: 53}}) {
		t.Fatalf("the device role's listed set calls: %+v", calls)
	}
}

// A hook that lost its set (LSTN-M13-14): a status whose listed generation is below the newest set handed to the device
// role asks the core for the set again, once a set; one that holds it, a legacy role's, which runs no bridge, and any
// before a first set ask nothing.
func TestSidecarListenersAppHostAsksAgainForALostSet(t *testing.T) {
	device := newTestingListenersDevice()
	device.setStatus(testingListenersStatus("enforcing_doc"))
	var resends atomic.Int32
	host := newSidecarListenersAppHost(device, func() {}, func() { resends.Add(1) }, nil)
	t.Cleanup(host.close)
	statusAt := func(state string, generation uint64) *BridgeStatus {
		status := testingListenersStatus(state)
		status.listedGeneration = generation
		return status
	}
	host.BridgeStatusChanged(statusAt("enforcing_doc", 0))
	if resends.Load() != 0 {
		t.Fatal("asked again before any set was handed")
	}
	set := &sidecar.ListenersListedSet{Entries: []*sidecar.ListenersListedEntry{
		{ListenersListedPort: sidecar.ListenersListedPort{Protocol: protocol.ListenersProtocol_LISTENERS_PROTOCOL_TCP, Port: 8000}},
	}}
	if err := host.SetListed(set, 7); err != nil {
		t.Fatal(err)
	}
	host.BridgeStatusChanged(statusAt("enforcing_doc", 7))
	if resends.Load() != 0 {
		t.Fatal("asked again of a hook that holds the set")
	}
	// a rebuilt bridge, or a restarted component, holds none
	host.BridgeStatusChanged(statusAt("enforcing_doc", 0))
	host.BridgeStatusChanged(statusAt("enforcing_nodoc", 0))
	if resends.Load() != 1 {
		t.Fatalf("asked %d times for one lost set", resends.Load())
	}
	if err := host.SetListed(set, 9); err != nil {
		t.Fatal(err)
	}
	host.BridgeStatusChanged(statusAt("legacy", 0))
	if resends.Load() != 1 {
		t.Fatal("asked again of a role that runs no bridge")
	}
	host.BridgeStatusChanged(statusAt("pending", 0))
	if resends.Load() != 2 {
		t.Fatalf("a second lost set asked %d times in all", resends.Load())
	}
}

// The composed path (LSTN-M13-14): a core's component bound over the app host hands the device role its set once the
// write lands; then a status showing the role's bridge rebuilt, holding no set, brings the same set to it again under a
// newer generation, with nothing else moved.
func TestSidecarListenersAppHostHandsARebuiltHookItsSet(t *testing.T) {
	settings := sidecar.DefaultListenersSettings()
	// short schedules on the real clock: each step below waits on the device's calls, never on time
	settings.PublishDelay, settings.PublishMinInterval, settings.HookRetryInterval = time.Millisecond, time.Millisecond, time.Millisecond
	sidecarId := sidecar.NewId()
	store := newTestingListenersStore()
	component, err := sidecar.NewListenersComponent(&sidecar.ListenersComponentArgs{
		SidecarId:       func() (sidecar.Id, bool) { return sidecarId, true },
		Settings:        settings,
		Store:           func() (sidecar.SidecarStore, error) { return store, nil },
		Acknowledgments: &testingListenersAcks{verdict: testingListenersVerdict(1, 1)},
		Network:         testingListenersPublishes{},
		Files:           testingListenersWrites{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(component.Close)
	device := newTestingListenersDevice()
	device.setStatus(testingListenersStatus("enforcing_doc"))
	host := newSidecarListenersAppHost(device, component.Changed, component.ResendListed, nil)
	t.Cleanup(host.close)
	unbind, err := component.Bind(&sidecar.ListenersHost{
		Inputs: func() *sidecar.ListenersInputs { return sidecar.ListenersAppInputsOf(host.listenersStatus()) },
		Sink:   host,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unbind)
	isSet := func(call *testingListenersListedCall) bool {
		return !call.remove && slices.Equal(call.ports, []sidecardevice.BridgeListedPort{{Protocol: 6, Port: 8000}})
	}
	first := device.awaitCall(t, isSet)
	rebuilt := testingListenersStatus("enforcing_doc")
	rebuilt.listedGeneration = 0
	device.setStatus(rebuilt)
	host.BridgeStatusChanged(rebuilt)
	again := device.awaitCall(t, func(call *testingListenersListedCall) bool {
		return isSet(call) && first.generation < call.generation
	})
	if again.generation <= first.generation {
		t.Fatalf("the set again at %d after %d", again.generation, first.generation)
	}
	for _, call := range device.listedCalls() {
		if call.remove {
			t.Fatalf("a removal while nothing moved: %+v", call)
		}
	}
}

// A network whose listeners block leaves the device publishing.
type testingListenersPublishes struct{}

func (self testingListenersPublishes) Publishes(now time.Time) (bool, error) {
	return true, nil
}

// A listeners repo every write lands in.
type testingListenersWrites struct{}

func (self testingListenersWrites) WriteListenersFile(ctx context.Context, data []byte) error {
	return nil
}

// listeners:publish's request reaches the first listener a run adds (the first start) and every listener at the
// section's first open (Refresh("")), once each a version; never again at a second open, nor at a second listener.
func TestSidecarListenersDisclosureRequestAtFirstOpen(t *testing.T) {
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 0))
	listeners := world.wrapper()
	first := newTestingListenersListener()
	sub, err := listeners.AddListener(first)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	request := first.expectRequest(t)
	if request["method"] != "disclosure" || request["disclosureId"] != sidecar.ListenersDisclosureId || request["disclosureVersion"] != 2.0 {
		t.Fatalf("the first start's request: %v", request)
	}
	// the open raises its own, to every listener
	second := newTestingListenersListener()
	secondSub, err := listeners.AddListener(second)
	if err != nil {
		t.Fatal(err)
	}
	defer secondSub.Close()
	if err := listeners.Refresh(""); err != nil {
		t.Fatal(err)
	}
	first.expectRequest(t)
	second.expectRequest(t)
	// a second open and a second start raise nothing
	if requestJson, err := listeners.promptJson(sidecar.ListenersPromptOpen); err != nil || len(requestJson) != 0 {
		t.Fatalf("a second open: %s, %v", requestJson, err)
	}
	if requestJson, err := listeners.promptJson(sidecar.ListenersPromptStart); err != nil || len(requestJson) != 0 {
		t.Fatalf("a second start: %s, %v", requestJson, err)
	}
	// acknowledged at a new version, nothing is asked
	world.acks.set(testingListenersVerdict(3, 3))
	if requestJson, err := listeners.promptJson(sidecar.ListenersPromptOpen); err != nil || len(requestJson) != 0 {
		t.Fatalf("after the acknowledgment: %s, %v", requestJson, err)
	}
}

// The local backend over a core's component: List answers §26.8's shape, its options read strictly; the person's acts
// are taken as theirs, Confirm recording the desktop's first list; a hide and an unhide of a port.
func TestSidecarListenersLocalBackend(t *testing.T) {
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 2))
	listeners := world.wrapper()
	listJson, err := listeners.List(`{"include_own_view": false}`)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]any{}
	if err := json.Unmarshal([]byte(listJson), &read); err != nil {
		t.Fatal(err)
	}
	devices, _ := read["devices"].([]any)
	if read["v"] != 1.0 || read["disclosure"] != "acknowledged" || read["lists"] != "all" || len(devices) != 1 ||
		devices[0].(map[string]any)["whose"] != "this_device" {
		t.Fatalf("List: %s", listJson)
	}
	if _, err := listeners.List(`{"include_own_view": "yes"}`); !errors.Is(err, errSidecarListenersRequest) {
		t.Errorf("a malformed option: %v", err)
	}
	if err := listeners.Label(3000, "tcp", "shop", "_http._tcp"); err != nil {
		t.Fatal(err)
	}
	if err := listeners.Hide(5432, "tcp", true); err != nil {
		t.Fatal(err)
	}
	if err := listeners.Hide(5432, "tcp", false); err != nil {
		t.Fatal(err)
	}
	if world.component.Confirmed() {
		t.Fatal("confirmed before the person's act")
	}
	if err := listeners.Confirm(); err != nil {
		t.Fatal(err)
	}
	if !world.component.Confirmed() {
		t.Fatal("the person's Confirm was not kept")
	}
	// a live ask goes nowhere from a component that holds no asker
	if err := listeners.Refresh(sidecar.NewId().String()); !errors.Is(err, sidecar.ErrListenersAskUnavailable) {
		t.Errorf("a live ask with no asker: %v", err)
	}
	if err := listeners.Refresh("not an id"); !errors.Is(err, sidecar.ErrListenersDeviceNotFound) {
		t.Errorf("a device no id names: %v", err)
	}
	// "map it" needs the enclave's container socket from its live answer
	if err := listeners.Map(sidecar.NewId().String(), 8000, "tcp"); !errors.Is(err, sidecar.ErrListenersMapNoEntry) {
		t.Errorf("a map of no container socket: %v", err)
	}
}

// The daemon as a remote test sets it: the compute fake's replies and record, a call with no result taken as the real
// channel takes it, and, where handle is set, each call answered by it instead, the daemon's own methods on the legs
// that build them.
type testingListenersDaemon struct {
	*testComputeDaemon
	handle func(ctx context.Context, method string, params json.RawMessage, confirmed bool) (any, error)
}

func newTestingListenersDaemon(replies map[string]any) *testingListenersDaemon {
	return &testingListenersDaemon{testComputeDaemon: newTestComputeDaemon(replies)}
}

func (self *testingListenersDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if result == nil {
		result = &json.RawMessage{}
	}
	if self.handle == nil {
		return self.testComputeDaemon.call(ctx, method, params, confirmed, result)
	}
	paramsJson, err := json.Marshal(params)
	if err != nil {
		return err
	}
	func() {
		self.testComputeDaemon.stateLock.Lock()
		defer self.testComputeDaemon.stateLock.Unlock()
		self.testComputeDaemon.calls = append(self.testComputeDaemon.calls, testComputeDaemonCall{method: method, confirmed: confirmed, params: paramsJson})
	}()
	reply, err := self.handle(ctx, method, paramsJson, confirmed)
	if err != nil {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: err.Error()}
	}
	replyJson, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(replyJson, result)
}

// A rules backend holding no verified state and no right to edit, so a plan of an entry the view lists answers no state
// and an add of a plan never made is stale.
type testingListenersRules struct{}

// See sidecar.ListenersRules.
func (self *testingListenersRules) Source(ctx context.Context) (*sidecar.ListenersRuleSource, error) {
	return nil, sidecar.ErrListenersNoState
}

// See sidecar.ListenersRules.
func (self *testingListenersRules) Plan(ctx context.Context, source *sidecar.ListenersRuleSource, document []byte) (*sidecar.AclSavePlan, error) {
	return nil, sidecar.ErrListenersNoState
}

// See sidecar.ListenersRules.
func (self *testingListenersRules) MayEdit() bool {
	return false
}

// See sidecar.ListenersRules.
func (self *testingListenersRules) Save(ctx context.Context, document []byte, base *sidecar.ListenersRuleBase) error {
	return sidecar.ErrListenersNoState
}

// A listeners world for the sdk's tests: one component over an in-memory store, listeners:publish's verdict as the test
// sets it, and a network holding this device alone, its repo empty.
type testingListenersWorld struct {
	sidecarId   sidecar.Id
	acks        *testingListenersAcks
	component   *sidecar.ListenersComponent
	viewNetwork *testingListenersViewNetwork
	viewFiles   *testingListenersViewFiles
}

func newTestingListenersWorld(t *testing.T, verdict *sidecar.ComputeDisclosureVerdict) *testingListenersWorld {
	t.Helper()
	world := &testingListenersWorld{sidecarId: sidecar.NewId(), acks: &testingListenersAcks{verdict: verdict}}
	world.viewNetwork = &testingListenersViewNetwork{config: &sidecar.ListenersViewConfig{
		Devices: []*sidecar.ListenersViewDevice{{SidecarId: world.sidecarId, ClientName: "phone", Address: netip.MustParseAddr("100.64.0.2")}},
	}}
	world.viewFiles = newTestingListenersViewFiles()
	store := newTestingListenersStore()
	component, err := sidecar.NewListenersComponent(&sidecar.ListenersComponentArgs{
		SidecarId:       func() (sidecar.Id, bool) { return world.sidecarId, true },
		Store:           func() (sidecar.SidecarStore, error) { return store, nil },
		Acknowledgments: world.acks,
		ViewNetwork:     world.viewNetwork,
		ViewFiles:       world.viewFiles,
		Rules:           &testingListenersRules{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(component.Close)
	world.component = component
	return world
}

// The wrapper over the world's component, as the local backend reads a core's.
func (self *testingListenersWorld) wrapper() *SidecarListeners {
	listeners := newSidecarListeners(&sidecarComputeArgs{ctx: context.Background()})
	listeners.component = func() (*sidecar.ListenersComponent, error) { return self.component, nil }
	return listeners
}

// The person's listeners:publish at version, acknowledged at acknowledged.
func testingListenersVerdict(version uint32, acknowledged uint32) *sidecar.ComputeDisclosureVerdict {
	return &sidecar.ComputeDisclosureVerdict{Id: sidecar.ListenersDisclosureId, Version: version, Asks: true,
		Scope: sidecar.ComputeDisclosureScopePerson, Acknowledged: acknowledged, Covered: version <= acknowledged}
}

// listeners:publish's verdict as a test sets it.
type testingListenersAcks struct {
	stateLock sync.Mutex
	verdict   *sidecar.ComputeDisclosureVerdict
}

func (self *testingListenersAcks) Publish(ctx context.Context) (*sidecar.ListenersAck, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return &sidecar.ListenersAck{Stands: self.verdict != nil && self.verdict.Covered}, nil
}

func (self *testingListenersAcks) PublishVerdict(ctx context.Context) (*sidecar.ComputeDisclosureVerdict, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.verdict == nil {
		return nil, errors.New("no policy")
	}
	verdict := *self.verdict
	return &verdict, nil
}

func (self *testingListenersAcks) set(verdict *sidecar.ComputeDisclosureVerdict) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.verdict = verdict
}

// The network as a test sets it.
type testingListenersViewNetwork struct {
	stateLock sync.Mutex
	config    *sidecar.ListenersViewConfig
}

func (self *testingListenersViewNetwork) Config(ctx context.Context, viewerId sidecar.Id) (*sidecar.ListenersViewConfig, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	config := *self.config
	config.Devices = slices.Clone(self.config.Devices)
	return &config, nil
}

// The config gains device, telling no view: a test tells the lease's holder itself.
func (self *testingListenersViewNetwork) addDevice(device *sidecar.ListenersViewDevice) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.config.Devices = append(self.config.Devices, device)
}

// A listeners repo with no file in it, whose lease a test sees taken, and whose holder it can tell of a change.
type testingListenersViewFiles struct {
	repoId sidecar.Id
	leases chan func()
}

func newTestingListenersViewFiles() *testingListenersViewFiles {
	return &testingListenersViewFiles{repoId: sidecar.NewId(), leases: make(chan func(), 16)}
}

func (self *testingListenersViewFiles) Read(ctx context.Context, known []sidecar.Id) (sidecar.Id, []*sidecar.ListenersFileRead, error) {
	return self.repoId, nil, nil
}

func (self *testingListenersViewFiles) Lease(changed func()) (func(), error) {
	select {
	case self.leases <- changed:
	default:
	}
	return func() {}, nil
}

// The next lease taken, within a bounded wait: its callback, which tells its holder of a change.
func (self *testingListenersViewFiles) awaitLease(t *testing.T) func() {
	t.Helper()
	select {
	case changed := <-self.leases:
		return changed
	case <-time.After(testListenersWait):
		t.Fatal("no lease was taken")
		return nil
	}
}

// A sealed store in memory: each file whole, committed at once.
type testingListenersStore struct {
	stateLock sync.Mutex
	files     map[string][]byte
}

func newTestingListenersStore() *testingListenersStore {
	return &testingListenersStore{files: map[string][]byte{}}
}

func (self *testingListenersStore) Open(name string) (io.ReadCloser, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	data, ok := self.files[name]
	if !ok {
		return nil, sidecar.ErrSidecarStoreAbsent
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (self *testingListenersStore) Create(name string) (sidecar.SidecarStoreWriter, error) {
	return &testingListenersStoreWriter{store: self, name: name}, nil
}

func (self *testingListenersStore) Remove(name string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	delete(self.files, name)
	return nil
}

func (self *testingListenersStore) List(prefix string) ([]sidecar.SidecarStoreEntry, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	entries := []sidecar.SidecarStoreEntry{}
	for name, data := range self.files {
		if strings.HasPrefix(name, prefix) {
			entries = append(entries, sidecar.SidecarStoreEntry{Name: name, ByteCount: int64(len(data))})
		}
	}
	slices.SortFunc(entries, func(a sidecar.SidecarStoreEntry, b sidecar.SidecarStoreEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	return entries, nil
}

func (self *testingListenersStore) Directory(name string, class string) (sidecar.SidecarStore, error) {
	return self, nil
}

// One file on its way into the store.
type testingListenersStoreWriter struct {
	store *testingListenersStore
	name  string
	data  bytes.Buffer
}

func (self *testingListenersStoreWriter) Write(data []byte) (int, error) {
	return self.data.Write(data)
}

func (self *testingListenersStoreWriter) Commit() error {
	self.store.stateLock.Lock()
	defer self.store.stateLock.Unlock()
	self.store.files[self.name] = bytes.Clone(self.data.Bytes())
	return nil
}

func (self *testingListenersStoreWriter) Close() error {
	return nil
}

// A listener that keeps what it heard.
type testingListenersListener struct {
	changes  chan struct{}
	requests chan string
}

func newTestingListenersListener() *testingListenersListener {
	return &testingListenersListener{changes: make(chan struct{}, 64), requests: make(chan string, 64)}
}

func (self *testingListenersListener) OnListenersChanged() {
	select {
	case self.changes <- struct{}{}:
	default:
	}
}

func (self *testingListenersListener) OnUiRequest(requestJson string) {
	self.requests <- requestJson
}

// The next request heard, as JSON, within a bounded wait.
func (self *testingListenersListener) expectRequest(t *testing.T) map[string]any {
	t.Helper()
	select {
	case requestJson := <-self.requests:
		request := map[string]any{}
		if err := json.Unmarshal([]byte(requestJson), &request); err != nil {
			t.Fatal(err)
		}
		return request
	case <-time.After(testListenersWait):
		t.Fatal("no request")
		return nil
	}
}

// One call into the device role's listed set.
type testingListenersListedCall struct {
	ports      []sidecardevice.BridgeListedPort
	generation uint64
	remove     bool
}

// An app device as the app host reads it: a status and a tunnel the test sets, each call into its listed set kept and
// signalled on called.
type testingListenersDevice struct {
	called chan struct{}

	stateLock sync.Mutex
	status    *BridgeStatus
	tunnel    bool
	calls     []*testingListenersListedCall
}

func newTestingListenersDevice() *testingListenersDevice {
	return &testingListenersDevice{
		called: make(chan struct{}, 64),
		status: bridgeStatusOf(sidecardevice.BridgeStatus{State: sidecardevice.PostureLegacy}, nil),
	}
}

func (self *testingListenersDevice) setStatus(status *BridgeStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.status = status
}

func (self *testingListenersDevice) GetBridgeStatus() *BridgeStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.status
}

func (self *testingListenersDevice) AddBridgeStatusChangeListener(listener BridgeStatusChangeListener) Sub {
	return newSub(func() {})
}

func (self *testingListenersDevice) GetTunnelStarted() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.tunnel
}

func (self *testingListenersDevice) AddTunnelChangeListener(listener TunnelChangeListener) Sub {
	return newSub(func() {})
}

func (self *testingListenersDevice) setBridgeListedPorts(ports []sidecardevice.BridgeListedPort, generation uint64) error {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, &testingListenersListedCall{ports: slices.Clone(ports), generation: generation})
	}()
	self.signal()
	return nil
}

func (self *testingListenersDevice) removeBridgeListedPorts(ports []sidecardevice.BridgeListedPort) error {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.calls = append(self.calls, &testingListenersListedCall{ports: slices.Clone(ports), remove: true})
	}()
	self.signal()
	return nil
}

// Signals a call, joining one already waiting.
func (self *testingListenersDevice) signal() {
	select {
	case self.called <- struct{}{}:
	default:
	}
}

// Waits for a call into the listed set that satisfies done, within a bounded wait, and answers it.
func (self *testingListenersDevice) awaitCall(t *testing.T, done func(call *testingListenersListedCall) bool) *testingListenersListedCall {
	t.Helper()
	timeout := time.After(testListenersWait)
	for {
		for _, call := range self.listedCalls() {
			if done(call) {
				return call
			}
		}
		select {
		case <-self.called:
		case <-timeout:
			t.Fatalf("no such call into the listed set: %+v", self.listedCalls())
			return nil
		}
	}
}

func (self *testingListenersDevice) listedCalls() []*testingListenersListedCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.calls)
}

// A VPN component's status in state: its address, a TCP map at 8000, an every-port map, and a forward at 15432.
func testingListenersStatus(state string) *BridgeStatus {
	status := &BridgeStatus{State: state, Addresses: stringListFromStrings([]string{"100.64.0.9"}), Maps: NewBridgeMapStatusList(),
		Forwards: NewBridgeForwardStatusList()}
	status.Maps.Add(&BridgeMapStatus{Protocol: "tcp", FirstPort: 8000, LastPort: 8000, Target: "192.0.2.20", TargetPort: 8000})
	status.Maps.Add(&BridgeMapStatus{Protocol: "tcp", Target: "192.0.2.21"})
	status.Forwards.Add(&BridgeForwardStatus{Protocol: "tcp", Port: 15432, Binds: stringListFromStrings([]string{"0.0.0.0"}), To: "db1:5432",
		ExpiresMillis: 1_800_003_600_000})
	return status
}

// The island source lists only online top-level clients and refuses another network before issuing a request.
// The server currently leaves network_id zero on some rows, so the core also checks each signed binding.
func TestSidecarListenersCommunityOnlineTopLevelClients(t *testing.T) {
	network, foreign := sidecar.NewId(), sidecar.NewId()
	online, second, offline, child, wrong, inconsistent := sidecar.NewId(), sidecar.NewId(), sidecar.NewId(),
		sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
	connection := func(id sidecar.Id) map[string]any { return map[string]any{"client_id": id} }
	closed := connection(offline)
	closed["disconnect_time"] = "2026-01-01T00:00:00Z"
	rows := []map[string]any{
		{"network_id": network, "client_id": online, "connections": []any{connection(online), connection(online)}},
		{"network_id": sidecar.Id{}, "client_id": second, "connections": []any{connection(second)}},
		{"client_id": offline, "connections": []any{closed}},
		{"client_id": child, "source_client_id": online, "connections": []any{connection(child)}},
		{"network_id": foreign, "client_id": wrong, "connections": []any{connection(wrong)}},
		{"client_id": inconsistent, "connections": []any{connection(online)}},
	}
	third := sidecar.NewId()
	login := credentialTestNetworkJwt(t, network.String())
	var calls atomic.Int32
	ctx, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if query := request.URL.Query(); query.Get("order") != "recent" || query.Get("show") != "connected" {
			t.Errorf("the listeners read more than the connected devices: %s", request.URL)
		}
		if request.URL.Path != "/network/clients" || request.Method != http.MethodGet || request.Header.Get("Authorization") != "Bearer "+login {
			t.Error("unexpected online clients request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		answer := map[string]any{"clients": rows, "next_cursor": "after-the-first"}
		if request.URL.Query().Get("cursor") == "after-the-first" {
			// one that signed in between the two pages is read again
			answer = map[string]any{"clients": []map[string]any{
				{"client_id": online, "connections": []any{connection(online)}},
				{"client_id": third, "connections": []any{connection(third)}},
			}}
		}
		if err := json.NewEncoder(w).Encode(answer); err != nil {
			t.Error(err)
		}
	}))
	api.SetByJwt(login)
	ids, err := sidecarListenersOnlineClients(ctx, api, network)
	if err != nil || !slices.Equal(ids, []sidecar.Id{online, second, third}) {
		t.Fatalf("online clients: %v, %v", ids, err)
	}
	if _, err := sidecarListenersOnlineClients(ctx, api, foreign); !errors.Is(err, ErrNetworkCredentialRequired) {
		t.Errorf("another network: %v", err)
	}
	api.SetByJwt(credentialTestClientJwt(t, network.String(), "listeners"))
	if _, err := sidecarListenersOnlineClients(ctx, api, network); !errors.Is(err, ErrNetworkCredentialRequired) {
		t.Errorf("client token alone: %v", err)
	}
	if calls.Load() != 2 {
		t.Errorf("got %d requests, want one of each page", calls.Load())
	}
}
