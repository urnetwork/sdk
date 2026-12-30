//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The remote backend's listeners wire against ur daemon's own (the root's listeners_daemon.go, which builds on desktop
// legs alone, as this file does): the method names are the daemon's, its Confirm methods are the ones the sdk sends
// confirmed, every params decodes whole into the daemon's, and over one component the local and remote backends answer
// List alike, the daemon refusing the person's acts sent unconfirmed.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's; label, unhide and confirm are its Confirm methods and the rest are not; each params
// decodes into the daemon's with no field left over.
func TestListenersControlWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodListenersView:       sidecar.DaemonMethodListenersView,
		sidecarControlMethodListenersPrompt:     sidecar.DaemonMethodListenersPrompt,
		sidecarControlMethodListenersRefresh:    sidecar.DaemonMethodListenersRefresh,
		sidecarControlMethodListenersLabel:      sidecar.DaemonMethodListenersLabel,
		sidecarControlMethodListenersHide:       sidecar.DaemonMethodListenersHide,
		sidecarControlMethodListenersUnhide:     sidecar.DaemonMethodListenersUnhide,
		sidecarControlMethodListenersHideDevice: sidecar.DaemonMethodListenersHideDevice,
		sidecarControlMethodListenersConfirm:    sidecar.DaemonMethodListenersConfirm,
		sidecarControlMethodListenersMap:        sidecar.DaemonMethodListenersMap,
		sidecarControlMethodListenersWatch:      sidecar.DaemonMethodListenersWatch,
		sidecarControlMethodListenersPlanRule:   sidecar.DaemonMethodListenersPlanRule,
		sidecarControlMethodListenersAddRule:    sidecar.DaemonMethodListenersAddRule,

		sidecarControlMethodListenersPlanAccess:   sidecar.DaemonMethodListenersPlanAccess,
		sidecarControlMethodListenersAskAccess:    sidecar.DaemonMethodListenersAskAccess,
		sidecarControlMethodListenersCancelAccess: sidecar.DaemonMethodListenersCancelAccess,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	confirms := map[string]bool{}
	for _, method := range sidecar.NewDaemonListeners(nil).Methods() {
		confirms[method.Name] = method.Confirm
	}
	for name, confirm := range map[string]bool{
		sidecarControlMethodListenersView: false, sidecarControlMethodListenersPrompt: false, sidecarControlMethodListenersRefresh: false,
		sidecarControlMethodListenersHide: false, sidecarControlMethodListenersHideDevice: false, sidecarControlMethodListenersLabel: true,
		sidecarControlMethodListenersUnhide: true, sidecarControlMethodListenersConfirm: true, sidecarControlMethodListenersMap: true,
		sidecarControlMethodListenersWatch: false, sidecarControlMethodListenersPlanRule: false, sidecarControlMethodListenersAddRule: true,
		sidecarControlMethodListenersPlanAccess: false, sidecarControlMethodListenersAskAccess: true, sidecarControlMethodListenersCancelAccess: true,
	} {
		if held, ok := confirms[name]; !ok || held != confirm {
			t.Errorf("%s: served %t, confirm %t", name, ok, held)
		}
	}
	strict := func(value any, into any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(into); err != nil {
			t.Errorf("%s: %v", data, err)
		}
	}
	strict(&sidecarControlListenersViewParams{Network: "acme", IncludeOwnView: true}, &sidecar.DaemonListenersViewParams{})
	strict(&sidecarControlListenersPromptParams{Network: "acme", Moment: "open"}, &sidecar.DaemonListenersPromptParams{})
	strict(&sidecarControlListenersRefreshParams{Network: "acme", Device: "laptop"}, &sidecar.DaemonListenersRefreshParams{})
	strict(&sidecarControlListenersPortParams{Network: "acme", Port: "53/udp"}, &sidecar.DaemonListenersPortParams{})
	strict(&sidecarControlListenersLabelParams{Network: "acme", Port: "3000", Text: "shop", Type: "_http._tcp", Clear: true}, &sidecar.DaemonListenersLabelParams{})
	strict(&sidecarControlListenersHideDeviceParams{Network: "acme", Hidden: true}, &sidecar.DaemonListenersHideDeviceParams{})
	strict(&sidecarControlListenersConfirmParams{Network: "acme"}, &sidecar.DaemonListenersConfirmParams{})
	strict(&sidecarControlListenersMapParams{Network: "acme", Device: "agents", Port: "8000"}, &sidecar.DaemonListenersMapParams{})
	strict(&sidecarControlListenersWatchParams{Network: "acme", IncludeOwnView: true, Cursor: "c"}, &sidecar.DaemonListenersWatchParams{})
	strict(&sidecar.DaemonListenersWatchReply{Cursor: "c", Changed: true}, &sidecarControlListenersWatchReply{})
	strict(&sidecarControlListenersPlanRuleParams{Network: "acme", Sidecar: "s", Kind: "socket", Proto: "udp", Port: 53}, &sidecar.DaemonListenersPlanRuleParams{})
	strict(&sidecarControlListenersAddRuleParams{Network: "acme", PlanId: "p"}, &sidecar.DaemonListenersAddRuleParams{})
	entry := sidecar.ListenersRuleEntry{Sidecar: "s", Kind: "socket", Proto: "udp", Port: 53}
	strict(&sidecarControlListenersPlanAccessParams{Network: "acme", ListenersRuleEntry: entry, ForMs: 1}, &sidecar.DaemonListenersPlanAccessParams{})
	strict(&sidecarControlListenersAskAccessParams{Network: "acme", ListenersAccessAsk: sidecar.ListenersAccessAsk{
		ListenersRuleEntry: entry, ForMs: 1, Reason: "r", Key: "k"}}, &sidecar.DaemonListenersAskAccessParams{})
	strict(&sidecarControlListenersCancelAccessParams{Network: "acme", ListenersRuleEntry: entry}, &sidecar.DaemonListenersCancelAccessParams{})
	reply := &sidecarControlListenersPromptReply{}
	strict(&sidecar.DaemonListenersPromptReply{UiRequest: &sidecar.HarnessUiRequest{Id: "a", Method: sidecar.HarnessUiDisclosure,
		DisclosureId: sidecar.ListenersDisclosureId, DisclosureVersion: 2}}, reply)
	if len(reply.UiRequest) == 0 {
		t.Error("the prompt's request did not read")
	}
}

// Over one component, the local backend and the remote one through the daemon's own methods answer List alike, with and
// without the own view; the daemon refuses Label, an unhide and Confirm sent unconfirmed, and the remote backend sends
// them confirmed, so they are taken.
func TestSidecarListenersBackendsAnswerAlike(t *testing.T) {
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 0))
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.NewDaemonListeners(&sidecar.DaemonListenersArgs{
		Component:       func(call *sidecar.DaemonCall) (*sidecar.ListenersComponent, error) { return world.component, nil },
		HarnessAncestor: func(ctx context.Context, call *sidecar.DaemonCall) bool { return false },
	}).Methods() {
		methods[method.Name] = method
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		method := methods[name]
		if method == nil {
			return nil, errors.New("method not found")
		}
		return method.Handler(ctx, &sidecar.DaemonCall{Hello: &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params, Confirmed: confirmed})
	}
	local := world.wrapper()
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	for _, options := range []string{`{"include_own_view": false}`, `{"include_own_view": true}`, ""} {
		localJson, err := local.List(options)
		if err != nil {
			t.Fatal(err)
		}
		remoteJson, err := remote.List(options)
		if err != nil {
			t.Fatal(err)
		}
		if localJson != remoteJson {
			t.Fatalf("%s: the local backend answered %s, the remote one %s", options, localJson, remoteJson)
		}
	}

	// sent unconfirmed, the daemon refuses the person's acts
	for _, act := range []struct {
		method string
		params any
	}{
		{method: sidecarControlMethodListenersLabel, params: &sidecarControlListenersLabelParams{Port: "3000", Text: "shop"}},
		{method: sidecarControlMethodListenersUnhide, params: &sidecarControlListenersPortParams{Port: "3000"}},
		{method: sidecarControlMethodListenersConfirm, params: &sidecarControlListenersConfirmParams{}},
	} {
		if err := daemon.call(context.Background(), act.method, act.params, false, nil); err == nil {
			t.Errorf("%s was taken unconfirmed", act.method)
		}
	}
	if world.component.Confirmed() {
		t.Fatal("an unconfirmed call confirmed")
	}
	// the remote backend sends them as the person's
	if err := remote.Label(3000, "tcp", "shop", ""); err != nil {
		t.Errorf("Label: %v", err)
	}
	if err := remote.Hide(3000, "tcp", false); err != nil {
		t.Errorf("an unhide: %v", err)
	}
	if err := remote.Confirm(); err != nil {
		t.Errorf("Confirm: %v", err)
	}
	if !world.component.Confirmed() {
		t.Fatal("the remote backend's Confirm was not taken")
	}
}

// Over one component, the local backend and the remote one through the daemon's own methods answer AddRule alike, a plan
// never made stale on both, and PlanRule's refusals alike: this device's own entry and an entry no list holds.
func TestSidecarListenersRuleBackendsAnswerAlike(t *testing.T) {
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 0))
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.NewDaemonListeners(&sidecar.DaemonListenersArgs{
		Component:       func(call *sidecar.DaemonCall) (*sidecar.ListenersComponent, error) { return world.component, nil },
		HarnessAncestor: func(ctx context.Context, call *sidecar.DaemonCall) bool { return false },
	}).Methods() {
		methods[method.Name] = method
	}
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		method := methods[name]
		if method == nil {
			return nil, errors.New("method not found")
		}
		return method.Handler(ctx, &sidecar.DaemonCall{Hello: &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl},
			Params: params, Confirmed: confirmed})
	}
	local := world.wrapper()
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	localJson, err := local.AddRule("never planned")
	if err != nil {
		t.Fatal(err)
	}
	remoteJson, err := remote.AddRule("never planned")
	if err != nil {
		t.Fatal(err)
	}
	if localJson != remoteJson || !bytes.Contains([]byte(localJson), []byte(`"result":"stale"`)) {
		t.Fatalf("the local backend answered %s, the remote one %s", localJson, remoteJson)
	}
	for _, hostId := range []sidecar.Id{world.sidecarId, sidecar.NewId()} {
		entryJson := `{"sidecar": "` + hostId.String() + `", "kind": "socket", "proto": "tcp", "port": 5432}`
		_, localErr := local.PlanRule(entryJson)
		_, remoteErr := remote.PlanRule(entryJson)
		if localErr == nil || remoteErr == nil || !bytes.Contains([]byte(remoteErr.Error()), []byte(localErr.Error())) {
			t.Errorf("a plan of %s: local %v, remote %v", hostId, localErr, remoteErr)
		}
	}
	// sent unconfirmed, the daemon refuses an add
	if err := daemon.call(context.Background(), sidecarControlMethodListenersAddRule, &sidecarControlListenersAddRuleParams{PlanId: "p"}, false, nil); err == nil {
		t.Error("an add was taken unconfirmed")
	}
}

// The remote backend's listener over the daemon's own listeners.watch (LSTN-M13-14): AddListener's first call answers
// the cursor and opens the daemon's view of the network's lists, its lease taken as a local listener's is; a device the
// network's config gains, told to that view, reaches the listener at once, with no poll of listeners.view; and the
// listener's end ends its call, so the daemon's wait stops with it.
func TestSidecarListenersRemoteListenerHearsTheDaemonsWatch(t *testing.T) {
	world := newTestingListenersWorld(t, testingListenersVerdict(2, 2))
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.NewDaemonListeners(&sidecar.DaemonListenersArgs{
		Component:       func(call *sidecar.DaemonCall) (*sidecar.ListenersComponent, error) { return world.component, nil },
		HarnessAncestor: func(ctx context.Context, call *sidecar.DaemonCall) bool { return false },
	}).Methods() {
		methods[method.Name] = method
	}
	// each call the daemon is running, and a signal each time none is
	var inFlight atomic.Int32
	idle := make(chan struct{}, 64)
	daemon := newTestingListenersDaemon(nil)
	daemon.handle = func(ctx context.Context, name string, params json.RawMessage, confirmed bool) (any, error) {
		inFlight.Add(1)
		defer func() {
			if inFlight.Add(-1) == 0 {
				select {
				case idle <- struct{}{}:
				default:
				}
			}
		}()
		return methods[name].Handler(ctx, &sidecar.DaemonCall{Hello: &sidecar.DaemonHello{Mode: sidecar.DaemonModeControl}, Params: params})
	}
	remote := newSidecarListeners(&sidecarComputeArgs{ctx: context.Background(), remote: daemon})
	listener := newTestingListenersListener()
	sub, err := remote.AddListener(listener)
	if err != nil {
		t.Fatal(err)
	}
	leased := world.viewFiles.awaitLease(t)
	world.viewNetwork.addDevice(&sidecar.ListenersViewDevice{SidecarId: sidecar.NewId(), ClientName: "desktop", Address: netip.MustParseAddr("100.64.0.4")})
	leased()
	select {
	case <-listener.changes:
	case <-time.After(testListenersWait):
		t.Fatal("the listener did not hear the change")
	}
	for _, call := range daemon.taken() {
		if call.method == sidecarControlMethodListenersView {
			t.Fatal("the listener read listeners.view")
		}
	}
	// the listener's call in flight ends with it, so the daemon's wait stops with the listener
	sub.Close()
	deadline := time.After(testListenersWait)
	for 0 < inFlight.Load() {
		select {
		case <-idle:
		case <-deadline:
			t.Fatal("the daemon's wait outlived the listener")
		}
	}
}
