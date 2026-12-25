//go:build !ios_extension && !js && !ios && !android

// A remote-mode app's Community pages through a fake ur daemon (sidecar_remote_forward_community.go): phones run no
// daemon and their builds link none of its types, so these run on desktops alone.

package sdk

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A daemon that hands pages, then ends with end, and keeps what it was told.
type testForwardingCommunityDaemon struct {
	stateLock sync.Mutex
	pages     []*sidecar.DaemonForwardingCommunityPage
	end       *sidecar.DaemonForwardingCommunityReply
	steps     []*sidecar.DaemonForwardingCommunityParams
	// how many of steps said that nobody waits for them
	unwaitedCount int
	// before the method: the daemon answers that it knows none
	old bool
	// past its pages the hand is gone, as after another began, and tells no end
	breaks bool
}

func (self *testForwardingCommunityDaemon) answer(pin []byte) func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
	return func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		switch request.Method {
		case sidecar.DaemonMethodForwardingWitness:
			return map[string]any{"pin": pin, "witnessed": true}, nil, true
		case sidecar.DaemonMethodForwardingCommunity:
			if self.old {
				return nil, &sidecar.DaemonRpcError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}, true
			}
			params := &sidecar.DaemonForwardingCommunityParams{}
			if err := json.Unmarshal(request.Params, params); err != nil {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "params"}, true
			}
			step := len(self.steps)
			self.steps = append(self.steps, params)
			if bytes.Contains(request.line, []byte(`"ur_unwaited":true`)) {
				self.unwaitedCount += 1
			}
			if step < len(self.pages) {
				return &sidecar.DaemonForwardingCommunityReply{Run: "run-1", Page: self.pages[step]}, nil, true
			}
			if self.breaks {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: sidecar.ErrDaemonForwardingCommunityRun.Error()}, true
			}
			return self.end, nil, true
		}
		return nil, nil, false
	}
}

// An app paired with daemon whose component is channel.
func openTestForwardingCommunityApp(t *testing.T, daemon *testForwardingCommunityDaemon, channel deviceForwardingChannel) (*Sidecar, sidecar.Id) {
	t.Helper()
	socketPath := testRemoteSocketPath(t)
	fake := newTestRemoteDaemon(t, socketPath)
	pin, err := proto.Marshal(&bridge.AuthPin{Version: 4})
	if err != nil {
		t.Fatal(err)
	}
	fake.answer = daemon.answer(pin)
	fake.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	backend.stateLock.Lock()
	backend.networkId = newId([16]byte(fake.networkId))
	backend.stateLock.Unlock()
	forwarding := remote.forwardingState()
	forwarding.stateLock.Lock()
	forwarding.device = channel
	forwarding.stateLock.Unlock()
	return remote, fake.networkId
}

// The daemon's pages reach the component before the witness, each verbatim, and the daemon hears the standing the
// component answered each with; the network the pages name is the paired one.
func TestRemoteForwardingCommunityCarriesTheDaemonsPages(t *testing.T) {
	base := sidecar.ForwarderCommunityBase{Version: 3, Chain: sha256.Sum256([]byte("base"))}
	tip, err := proto.Marshal(&bridge.AuthPin{Version: 4, Chain: bytes.Repeat([]byte{4}, sha256.Size)})
	if err != nil {
		t.Fatal(err)
	}
	daemon := &testForwardingCommunityDaemon{
		pages: []*sidecar.DaemonForwardingCommunityPage{
			{GenesisSha256: []byte("chain")},
			{GenesisSha256: []byte("chain"), SignedGenesis: []byte("genesis"), Entries: [][]byte{[]byte("entry")}, Rows: [][]byte{[]byte("rows")}},
			{GenesisSha256: []byte("chain"), Paired: [][]byte{{}}},
		},
		end: &sidecar.DaemonForwardingCommunityReply{Run: "run-1"},
	}
	channel := &testingCommunityChannel{
		testingForwardingChannel: &testingForwardingChannel{},
		standing: &DeviceRemoteForwardingCommunityStanding{
			Community: true, Tip: tip, Heads: [][]byte{base.Bytes()}, NewestGeneration: 2, PageByteCount: 1 << 20,
		},
	}
	app, networkId := openTestForwardingCommunityApp(t, daemon, channel)
	if !app.sendForwardingWitness(t.Context()) {
		t.Fatal("no witness went")
	}
	if !slices.Equal(channel.calls, []string{"community", "community", "community", "witness"}) {
		t.Fatalf("the component's calls: %v", channel.calls)
	}
	for _, page := range channel.pages {
		if page.NetworkId != connect.Id(networkId) {
			t.Fatalf("a page named the network %s", page.NetworkId)
		}
		if string(page.GenesisSha256) != "chain" {
			t.Fatalf("a page named the log %q", page.GenesisSha256)
		}
	}
	log, paired := channel.pages[1], channel.pages[2]
	if string(log.SignedGenesis) != "genesis" || len(log.Entries) != 1 || string(log.Entries[0]) != "entry" || len(log.Rows) != 1 || string(log.Rows[0]) != "rows" ||
		log.Paired != nil || len(paired.Paired) != 1 || len(paired.Paired[0]) != 0 || len(paired.Entries) != 0 {
		t.Fatalf("the pages came over as %+v and %+v", log, paired)
	}
	if len(daemon.steps) != 4 || daemon.steps[0].Run != "" || daemon.steps[0].Standing != nil {
		t.Fatalf("the steps: %+v", daemon.steps)
	}
	// a hand by the witness's clock has no absent holder redialed soon (DESIGN 9.9's away row)
	if daemon.unwaitedCount != len(daemon.steps) {
		t.Errorf("%d of %d steps said that nobody waits for them", daemon.unwaitedCount, len(daemon.steps))
	}
	for _, step := range daemon.steps {
		if step.Network != networkId.String() || step.Refusal != "" {
			t.Fatalf("a step for %q refused %q", step.Network, step.Refusal)
		}
	}
	for _, step := range daemon.steps[1:] {
		if standing := step.Standing; step.Run != "run-1" || standing == nil || !standing.Community || !bytes.Equal(standing.Tip, tip) ||
			len(standing.Heads) != 1 || !bytes.Equal(standing.Heads[0], base.Bytes()) || standing.NewestGeneration != 2 || standing.PageByteCount != 1<<20 {
			t.Fatalf("the daemon heard %+v", step)
		}
	}
	if app.forwardingState().undone() {
		t.Error("a hand that went whole is taken for unfinished")
	}
}

// A hand that breaks off after the component took a first page tells of no part, and the rest of the log did not go: the
// pin waits, which the component would else find withheld from it.
func TestRemoteForwardingWitnessWaitsForAHandThatBrokeOff(t *testing.T) {
	daemon := &testForwardingCommunityDaemon{
		pages:  []*sidecar.DaemonForwardingCommunityPage{{}, {SignedGenesis: []byte("genesis"), Entries: [][]byte{[]byte("entry")}}},
		breaks: true,
	}
	channel := &testingCommunityChannel{
		testingForwardingChannel: &testingForwardingChannel{},
		standing:                 &DeviceRemoteForwardingCommunityStanding{Community: true, PageByteCount: 1 << 20},
	}
	app, _ := openTestForwardingCommunityApp(t, daemon, channel)
	if app.sendForwardingWitness(t.Context()) || !slices.Equal(channel.calls, []string{"community", "community"}) {
		t.Fatalf("a hand that broke off was followed by %v", channel.calls)
	}
	if !app.forwardingState().undone() {
		t.Error("nothing is left to the next run")
	}

	daemon.stateLock.Lock()
	daemon.steps, daemon.breaks, daemon.end = nil, false, &sidecar.DaemonForwardingCommunityReply{Run: "run-1"}
	daemon.stateLock.Unlock()
	if !app.sendForwardingWitness(t.Context()) || len(channel.witnesses) != 1 {
		t.Fatalf("a hand that went whole was followed by %d witnesses", len(channel.witnesses))
	}
}

// What did not go is tried again sooner than the next witness and says why; a page the component refuses is told to the
// daemon in the component's words; and a daemon from before the method, or a device with no component, asks for nothing
// more.
func TestRemoteForwardingCommunityTellsWhatDidNotGo(t *testing.T) {
	standing := &DeviceRemoteForwardingCommunityStanding{Community: true, PageByteCount: 1 << 20}
	daemon := &testForwardingCommunityDaemon{
		pages: []*sidecar.DaemonForwardingCommunityPage{{}},
		end: &sidecar.DaemonForwardingCommunityReply{Run: "run-1", Incomplete: []string{"head"},
			Cause: sidecar.ErrForwardingCommunityIncomplete.Error() + ": [head]: the store is away"},
	}
	app, networkId := openTestForwardingCommunityApp(t, daemon, &testingCommunityChannel{testingForwardingChannel: &testingForwardingChannel{}, standing: standing})
	app.sendForwardingWitness(t.Context())
	forwarding := app.forwardingState()
	if cause := forwarding.communityCause; !forwarding.undone() || strings.Count(cause, sidecar.ErrForwardingCommunityIncomplete.Error()) != 1 ||
		!strings.Contains(cause, "the store is away") {
		t.Fatalf("an unfinished hand reads undone %t for %q", forwarding.undone(), cause)
	}

	backend, err := app.remoteForwarding()
	if err != nil {
		t.Fatal(err)
	}
	relay := &sidecarRemoteForwardingCommunity{backend: backend}
	daemon.stateLock.Lock()
	daemon.steps, daemon.end = nil, &sidecar.DaemonForwardingCommunityReply{Run: "run-1"}
	daemon.stateLock.Unlock()
	refuse := func(err error) sidecar.ForwardingCommunityHand {
		return func(ctx context.Context, page *sidecar.ForwarderCommunityPage) (*sidecar.ForwarderCommunityStanding, error) {
			return nil, err
		}
	}
	if _, err := relay.HandForwardingCommunity(t.Context(), networkId, nil, refuse(errors.New("a page past its bound"))); err != nil {
		t.Fatal(err)
	}
	if last := daemon.steps[len(daemon.steps)-1]; last.Refusal != "a page past its bound" || last.Standing != nil {
		t.Fatalf("the daemon heard %+v of a refused page", last)
	}
	daemon.stateLock.Lock()
	daemon.steps = nil
	daemon.stateLock.Unlock()
	if _, err := relay.HandForwardingCommunity(t.Context(), networkId, nil, refuse(errDeviceBridgeOff)); !errors.Is(err, errDeviceBridgeOff) || len(daemon.steps) != 1 {
		t.Fatalf("a device with no component ended the hand with %v after %d steps", err, len(daemon.steps))
	}
	daemon.stateLock.Lock()
	daemon.old = true
	daemon.stateLock.Unlock()
	if _, err := relay.HandForwardingCommunity(t.Context(), networkId, nil, refuse(errors.New("no page was due"))); err != nil {
		t.Fatalf("a daemon from before the method: %v", err)
	}
	app.sendForwardingWitness(t.Context())
	if forwarding.undone() {
		t.Error("the app keeps asking a daemon that does not know the method")
	}
}
