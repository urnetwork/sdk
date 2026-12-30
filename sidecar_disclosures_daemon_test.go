//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The remote backend's disclosure wire against ur daemon's own (the root's disclosure_daemon.go, which builds on
// desktop legs alone, as this file does): the method names are the daemon's, the acts, the network's acknowledgment and
// its removal among them, are its Confirm methods and the list is not, every params the sdk sends decodes whole into the
// daemon's, which it reads strictly, and the daemon's act reply decodes into the sdk's.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Each method name is the daemon's, each params decodes into the daemon's with no field left over, and each reply the
// daemon writes reads whole here.
func TestDisclosureControlWireMatchesTheDaemon(t *testing.T) {
	for own, daemon := range map[string]string{
		sidecarControlMethodDisclosureList:          sidecar.DaemonMethodComputeDisclosureList,
		sidecarControlMethodDisclosurePolicyVersion: sidecar.DaemonMethodComputeDisclosurePolicyVersion,
		sidecarControlMethodDisclosureAck:           sidecar.DaemonMethodComputeDisclosureAck,
		sidecarControlMethodDisclosureOpen:          sidecar.DaemonMethodComputeDisclosureOpen,
		sidecarControlMethodDisclosureAckNetwork:    sidecar.DaemonMethodComputeDisclosureAckNetwork,
		sidecarControlMethodDisclosureRemoveNetwork: sidecar.DaemonMethodComputeDisclosureRemoveNetwork,
	} {
		if own != daemon {
			t.Errorf("the sdk calls %s where the daemon serves %s", own, daemon)
		}
	}
	confirms := map[string]bool{}
	for _, method := range sidecar.DaemonComputeDisclosureMethods(nil) {
		confirms[method.Name] = method.Confirm
	}
	if confirms[sidecarControlMethodDisclosureList] || !confirms[sidecarControlMethodDisclosureAck] || !confirms[sidecarControlMethodDisclosureOpen] ||
		!confirms[sidecarControlMethodDisclosureAckNetwork] || !confirms[sidecarControlMethodDisclosureRemoveNetwork] {
		t.Errorf("the daemon's Confirm methods are %v", confirms)
	}
	strict := func(data []byte, into any) error {
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		return decoder.Decode(into)
	}
	listParams, _ := json.Marshal(&sidecarControlDisclosureListParams{Network: "acme", Locale: "de-AT", Id: "inference:engy"})
	daemonListParams := &sidecar.DaemonComputeDisclosureListParams{}
	if err := strict(listParams, daemonListParams); err != nil || daemonListParams.Id != "inference:engy" || daemonListParams.Locale != "de-AT" {
		t.Errorf("the list's params: %+v, %v", daemonListParams, err)
	}
	actParams, _ := json.Marshal(&sidecarControlDisclosureActParams{Network: "acme", Id: "inference:engy", Version: 2})
	daemonParams := &sidecar.DaemonComputeDisclosureActParams{}
	if err := strict(actParams, daemonParams); err != nil || daemonParams.Id != "inference:engy" || daemonParams.Version != 2 || daemonParams.Network != "acme" {
		t.Errorf("the act's params: %+v, %v", daemonParams, err)
	}
	networkParams, _ := json.Marshal(&sidecarControlDisclosureNetworkActParams{Network: "acme", Id: "inference:engy", Version: 2, Locale: "de", Revision: 3})
	daemonNetworkParams := &sidecar.DaemonComputeDisclosureNetworkActParams{}
	if err := strict(networkParams, daemonNetworkParams); err != nil || daemonNetworkParams.Locale != "de" || daemonNetworkParams.Revision != 3 ||
		daemonNetworkParams.Version != 2 || daemonNetworkParams.Id != "inference:engy" || daemonNetworkParams.Network != "acme" {
		t.Errorf("the network act's params: %+v, %v", daemonNetworkParams, err)
	}
	removeParams, _ := json.Marshal(&sidecarControlDisclosureRemoveParams{Network: "acme", Id: "inference:engy"})
	daemonRemoveParams := &sidecar.DaemonComputeDisclosureRemoveParams{}
	if err := strict(removeParams, daemonRemoveParams); err != nil || daemonRemoveParams.Id != "inference:engy" || daemonRemoveParams.Network != "acme" {
		t.Errorf("the removal's params: %+v, %v", daemonRemoveParams, err)
	}
	for _, reply := range []*sidecar.DaemonComputeDisclosureActReply{
		{Id: "inference:engy", Version: 2},
		{Id: "inference:engy", Refusal: sidecar.ComputeDisclosureCodeChanged},
	} {
		data, _ := json.Marshal(reply)
		own := &sidecarControlDisclosureActReply{}
		if err := strict(data, own); err != nil || own.Id != reply.Id || own.Version != reply.Version || own.Refusal != reply.Refusal {
			t.Errorf("the reply %s: %+v, %v", data, own, err)
		}
	}
}

func TestDisclosureShownControlWireMatchesTheDaemon(t *testing.T) {
	underHarness := false
	methods := map[string]*sidecar.DaemonMethod{}
	for _, method := range sidecar.DaemonComputeDisclosureMethods(&sidecar.DaemonComputeDisclosureBackends{
		UnderHarness: func(context.Context, *sidecar.DaemonCall) bool { return underHarness },
	}) {
		methods[method.Name] = method
	}
	params, err := json.Marshal(&sidecarControlDisclosureNetworkActParams{
		Network: "acme", Id: "inference:engy", Version: 2, Locale: "de", Revision: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	var decoded sidecar.DaemonComputeDisclosureShownParams
	decoder := json.NewDecoder(bytes.NewReader(params))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil || decoded.Network != "acme" || decoded.Id != "inference:engy" ||
		decoded.Version != 2 || decoded.Locale != "de" || decoded.Revision == nil || *decoded.Revision != 0 {
		t.Fatalf("shown act parameters: %+v, %v", decoded, err)
	}
	for own, daemon := range map[string]string{
		sidecarControlMethodDisclosureAckShown:  sidecar.DaemonMethodComputeDisclosureAckShown,
		sidecarControlMethodDisclosureOpenShown: sidecar.DaemonMethodComputeDisclosureOpenShown,
	} {
		method := methods[own]
		if own != daemon || method == nil || !method.Confirm || !method.Network {
			t.Fatalf("shown act %s must be a Confirm method on the network", own)
		}
		call := &sidecar.DaemonCall{Sidecar: &sidecar.Sidecar{}, Params: params}
		if _, err := method.Handler(t.Context(), call); !errors.Is(err, sidecar.ErrDisclosureAckRefused) {
			t.Errorf("%s accepted an unconfirmed call: %v", own, err)
		}
		call.Confirmed = true
		underHarness = true
		if _, err := method.Handler(t.Context(), call); !errors.Is(err, sidecar.ErrDisclosureAckRefused) {
			t.Errorf("%s accepted a harness call: %v", own, err)
		}
		underHarness = false
		if _, err := method.Handler(t.Context(), call); !errors.Is(err, sidecar.ErrComputeComponentUnavailable) {
			t.Errorf("%s did not reach the closed core: %v", own, err)
		}
		for _, missing := range []string{
			`{"id":"inference:unverified-wire-marker","version":2,"locale":"fr-XZ"}`,
			`{"id":"inference:unverified-wire-marker","version":2,"locale":"fr-XZ","revision":null}`,
		} {
			call.Params = json.RawMessage(missing)
			answer, err := method.Handler(t.Context(), call)
			if err != nil {
				t.Errorf("%s accepted a missing revision: %+v, %v", own, answer, err)
				continue
			}
			data, err := json.Marshal(answer)
			var reply sidecarControlDisclosureActReply
			if err != nil || string(data) != `{"refusal":"disclosure_changed"}` {
				t.Fatalf("%s returned unsafe refusal %s, %v", own, data, err)
			}
			if err := json.Unmarshal(data, &reply); err != nil || !errors.Is(sidecarDisclosureRefusal(&reply), sidecar.ErrDisclosureChanged) {
				t.Errorf("%s returned an unreadable refusal: %+v, %v", own, reply, err)
			}
		}
	}
}

// Registration returns while the first control reply is held, and a policy accepted before that reply still wakes it.
func TestRemoteDisclosureRegistrationDoesNotWaitForPolicy(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	source := newTestEventsSource()
	daemon := startTestEventsDaemon(t, socketPath, source, 1, nil)
	firstRead := make(chan struct{})
	releaseRead := make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseRead) })
	defer release()
	var reads atomic.Uint64
	var version atomic.Uint64
	version.Store(3)
	if err := daemon.daemon.RegisterMethod(&sidecar.DaemonMethod{
		Name: sidecar.DaemonMethodComputeDisclosurePolicyVersion,
		Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
			var params sidecarControlNetworkParams
			if err := json.Unmarshal(call.Params, &params); err != nil || params.Network != source.networkId.String() || call.Confirmed {
				return nil, errors.New("policy read did not use the followed network on control")
			}
			if reads.Add(1) == 1 {
				close(firstRead)
				select {
				case <-releaseRead:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
			return &sidecar.ComputeDisclosurePolicySnapshot{
				NetworkId: source.networkId, SidecarId: source.sidecarId, Generation: 1, PolicyVersion: version.Load(),
			}, nil
		},
	}); err != nil {
		t.Fatal(err)
	}
	dial := newTestEventsDial(sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion))
	remote, _, events := openTestEventsSidecar(t, dial.dial, func(settings *sidecarRemoteSettings) {
		settings.CallTimeout = 8 * testSidecarTimeout
		settings.EventWaitTimeout = 8 * testSidecarTimeout
	})
	close(dial.ready)
	if first := events.next(t); first.Kind != "state" || first.State != "online" {
		t.Fatalf("the first event: %+v", first)
	}
	noticed := make(chan struct{}, 2)
	registered := make(chan Sub, 1)
	go func() {
		registered <- remote.AddDisclosuresListener(testDisclosuresPolicyListener(func() { noticed <- struct{}{} }))
	}()
	awaitTestEventsChannel(t, firstRead, "the initial policy read")
	select {
	case sub := <-registered:
		defer sub.Close()
	case <-time.After(testSidecarTimeout):
		t.Fatal("registration waited for the held control reply")
	}

	version.Store(8)
	source.raise(sidecar.SidecarEvent{Kind: sidecar.SidecarEventComputePolicyChanged, Generation: 1})
	if event := events.next(t); event.Kind != string(sidecar.SidecarEventComputePolicyChanged) {
		t.Fatalf("the accepted policy event: %+v", event)
	}
	// The first reply sees version 8. The already received acceptance must not become a silent baseline.
	release()
	awaitTestEventsChannel(t, noticed, "the accepted policy callback")
	if count := reads.Load(); count < 2 {
		t.Fatalf("the accepted policy was not read after the event: %d reads", count)
	}
}

func TestRemotePolicyAcceptanceReachesDisclosuresListener(t *testing.T) {
	for _, name := range []string{"full SDK queue", "daemon ring gap"} {
		t.Run(name, func(t *testing.T) {
			socketPath := testRemoteSocketPath(t)
			source := newTestEventsSource()
			daemon := startTestEventsDaemon(t, socketPath, source, 1, func(local *sidecar.SidecarLocalSettings) {
				local.EventRingEventCount = 2
			})
			version := atomic.Uint64{}
			version.Store(3)
			reads := make(chan uint64, 8)
			if err := daemon.daemon.RegisterMethod(&sidecar.DaemonMethod{
				Name: sidecar.DaemonMethodComputeDisclosurePolicyVersion,
				Handler: func(ctx context.Context, call *sidecar.DaemonCall) (any, error) {
					var params sidecarControlNetworkParams
					if err := json.Unmarshal(call.Params, &params); err != nil || params.Network != source.networkId.String() || call.Confirmed {
						return nil, errors.New("policy read did not use the followed network on control")
					}
					current := version.Load()
					reads <- current
					return &sidecar.ComputeDisclosurePolicySnapshot{NetworkId: source.networkId, SidecarId: source.sidecarId,
						Generation: 1, PolicyVersion: current}, nil
				},
			}); err != nil {
				t.Fatal(err)
			}
			dial := newTestEventsDial(sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion))
			var ringHeld chan struct{}
			var releaseRing func()
			if name == "daemon ring gap" {
				held, release := dial.holdNext()
				ringHeld = held
				releaseRing = sync.OnceFunc(func() { close(release) })
				defer releaseRing()
			}
			remote, _, events := openTestEventsSidecar(t, dial.dial, func(settings *sidecarRemoteSettings) {
				// The test depends on the raw event or gap wake, before the periodic recovery read can run.
				settings.EventWaitTimeout = 8 * testSidecarTimeout
			})
			close(dial.ready)
			if first := events.next(t); first.Kind != "state" || first.State != "online" {
				t.Fatalf("the first event: %+v", first)
			}
			noticed := make(chan struct{}, 4)
			sub := remote.AddDisclosuresListener(testDisclosuresPolicyListener(func() { noticed <- struct{}{} }))
			defer sub.Close()
			awaitRead := func(want uint64) {
				t.Helper()
				select {
				case got := <-reads:
					if got != want {
						t.Fatalf("the policy read saw %d, want %d", got, want)
					}
				case <-time.After(testSidecarTimeout):
					t.Fatal("the subscription did not read the policy")
				}
			}
			awaitRead(3)
			if ringHeld != nil {
				awaitTestEventsChannel(t, ringHeld, "the events ring reader")
			} else {
				held := &testHeldListener{entered: make(chan struct{}), release: make(chan struct{})}
				release := sync.OnceFunc(func() { close(held.release) })
				defer release()
				remove := remote.AddEventListener(held)
				defer remove.Close()
				remote.events.offer(sidecar.SidecarEvent{Kind: "test_held", Generation: 1})
				awaitTestEventsChannel(t, held.entered, "the app event listener")
				if event := events.next(t); event.Kind != "test_held" {
					t.Fatalf("before filling the SDK queue: %+v", event)
				}
				for range cap(remote.events.events) {
					remote.events.offer(sidecar.SidecarEvent{Kind: "test_queued", Generation: 1})
				}
			}
			version.Store(8)
			source.raise(sidecar.SidecarEvent{Kind: sidecar.SidecarEventComputePolicyChanged, Generation: 1})
			if ringHeld != nil {
				// Two unrelated events evict the sole policy event before the held poll can read it.
				for range 2 {
					source.raise(sidecar.SidecarEvent{Kind: sidecar.SidecarEventDisclosureChanged, Generation: 1})
				}
				releaseRing()
				if gap := events.next(t); gap.Kind != "state" || gap.State != "online" {
					t.Fatalf("status at the gap: %+v", gap)
				}
			}
			select {
			case <-noticed:
			case <-time.After(testSidecarTimeout):
				t.Fatal("the solely accepted policy did not reach the disclosure listener")
			}
			if ringHeld == nil && len(remote.events.events) != cap(remote.events.events) {
				t.Fatal("the general event queue drained before the disclosure callback")
			}
		})
	}
}
