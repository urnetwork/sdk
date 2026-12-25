//go:build !ios_extension && !js && !ios && !android

// The Community hand-off of a remote-mode app (sidecar_forward_community_remote.go), through a fake ur daemon: each page
// goes to the component and its standing back, a page it did not take is told and tried again, an older daemon hands
// nothing, and the wait for the daemon's changes wakes the witness loop once a change, and once for a session that began
// anew.

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A component whose take of each page a test decides.
type testingRemoteCommunityChannel struct {
	*testingForwardingChannel
	take  func(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error)
	pages []*DeviceRemoteForwardingCommunity
}

func (self *testingRemoteCommunityChannel) forwardingCommunity(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
	self.pages = append(self.pages, page)
	return self.take(page)
}

// A desktop app's component follows a Community network through ur daemon, whose store the app never reads.
func TestDesktopCommunityPagesComeFromTheDaemon(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	const run = "a-run"
	// what the daemon was told after each page, under the fake daemon's lock
	var told []*sidecar.DaemonForwardingCommunityParams
	older := false
	page := &sidecar.DaemonForwardingCommunityPage{SignedGenesis: []byte("genesis"), Entries: [][]byte{[]byte("one"), []byte("two")}, Rows: [][]byte{[]byte("rows")},
		Heads: [][]byte{[]byte("head")}, Gkm: [][]byte{[]byte("rotate")}, GkmGroup: []byte("group"), Paired: [][]byte{[]byte("nas")}}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if older || request.Method != sidecar.DaemonMethodForwardingCommunity {
			return nil, nil, false
		}
		params := &sidecar.DaemonForwardingCommunityParams{}
		if err := json.Unmarshal(request.Params, params); err != nil {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "params"}, true
		}
		if params.Run == "" {
			told = nil
			return &sidecar.DaemonForwardingCommunityReply{Run: run, Page: &sidecar.DaemonForwardingCommunityPage{}}, nil, true
		}
		told = append(told, params)
		if len(told) == 1 {
			return &sidecar.DaemonForwardingCommunityReply{Run: run, Page: page}, nil, true
		}
		reply := &sidecar.DaemonForwardingCommunityReply{Run: run, Done: true}
		if params.Standing == nil {
			reply.Incomplete = []string{"log"}
		}
		return reply, nil, true
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	networkId := daemon.networkId
	backend.stateLock.Lock()
	backend.networkId = newId([16]byte(networkId))
	backend.stateLock.Unlock()

	tip, err := proto.Marshal(&bridge.AuthPin{Version: 4, Chain: make([]byte, 32)})
	if err != nil {
		t.Fatal(err)
	}
	wanted := sidecar.ForwarderCommunityBase{Version: 9, Chain: [32]byte{9}}
	stands := &DeviceRemoteForwardingCommunityStanding{Community: true, Tip: tip, Wanted: wanted.Bytes(), NewestGeneration: 2, PageByteCount: 1 << 20}
	channel := &testingRemoteCommunityChannel{testingForwardingChannel: &testingForwardingChannel{},
		take: func(*DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
			return stands, nil
		}}
	forwarding := remote.forwardingState()
	forwarding.stateLock.Lock()
	forwarding.device = channel
	// the wait for changes has a test of its own
	forwarding.communityFollowed = true
	forwarding.stateLock.Unlock()
	undone := func() (bool, string) {
		forwarding.stateLock.Lock()
		defer forwarding.stateLock.Unlock()
		return forwarding.communityUndone, forwarding.communityCause
	}

	result := remote.handForwardingCommunity(t.Context(), nil, channel, networkId)
	if result == nil || result.Standing == nil || !result.Standing.Community || len(result.Incomplete) != 0 {
		t.Fatalf("the run answered %+v", result)
	}
	if left, cause := undone(); left || cause != "" {
		t.Fatalf("a whole run left something undone: %s", cause)
	}
	if len(channel.pages) != 2 || len(channel.pages[0].Entries) != 0 {
		t.Fatalf("%d pages reached the component, want the ask and one page", len(channel.pages))
	}
	got := channel.pages[1]
	if got.NetworkId != connect.Id(networkId) || string(got.SignedGenesis) != "genesis" || len(got.Entries) != 2 || string(got.Rows[0]) != "rows" ||
		string(got.Heads[0]) != "head" || string(got.Gkm[0]) != "rotate" || string(got.GkmGroup) != "group" || string(got.Paired[0]) != "nas" {
		t.Fatalf("the component was handed %+v", got)
	}
	daemon.stateLock.Lock()
	if len(told) != 2 || told[0].Run != run || told[0].Network != networkId.String() || !told[0].Standing.Community || !slices.Equal(told[0].Standing.Tip, tip) ||
		!slices.Equal(told[0].Standing.Wanted, wanted.Bytes()) || told[0].Standing.NewestGeneration != 2 || told[0].Standing.PageByteCount != 1<<20 {
		t.Errorf("the daemon was told %+v", told)
	}
	daemon.stateLock.Unlock()

	// a page the component does not take: the daemon hears it, the run ends as it says, and the loop goes again
	broken := errors.New("the component refused the page")
	channel.take = func(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
		if 0 < len(page.Entries) {
			return nil, broken
		}
		return stands, nil
	}
	result, err = remote.relayForwardingCommunity(t.Context(), channel, networkId)
	if !errors.Is(err, sidecar.ErrForwardingCommunityIncomplete) || !errors.Is(err, broken) || result == nil || !slices.Equal(result.Incomplete, []string{"log"}) {
		t.Fatalf("a run whose page was refused: %+v, %v", result, err)
	}
	remote.handForwardingCommunity(t.Context(), nil, channel, networkId)
	if left, _ := undone(); !left {
		t.Fatal("a page the component did not take is not handed again")
	}
	// a device that hosts no component takes no page however often it is asked
	channel.take = func(*DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
		return nil, errDeviceBridgeOff
	}
	remote.handForwardingCommunity(t.Context(), nil, channel, networkId)
	if left, _ := undone(); left {
		t.Fatal("a device that hosts no component is asked again and again")
	}
	// an older daemon knows no such method: nothing goes, and nothing is tried again for it
	daemon.stateLock.Lock()
	older = true
	daemon.stateLock.Unlock()
	channel.pages = nil
	if result := remote.handForwardingCommunity(t.Context(), nil, channel, networkId); result != nil || len(channel.pages) != 0 {
		t.Fatalf("an older daemon handed %+v", result)
	}
	if left, cause := undone(); left || cause != "" {
		t.Fatalf("an older daemon's network is tried again: %s", cause)
	}
}

// One wait in the daemon as the fake answers it.
type testingForwardingChange struct {
	change uint64
	err    error
}

// The sessions of a fake daemon's waits: each call reports the change it names and takes the next answer.
type testingForwardingChangesChannel struct {
	afters  chan uint64
	answers chan testingForwardingChange
	closed  chan struct{}
}

func (self *testingForwardingChangesChannel) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if method != sidecarControlMethodForwardingChanges {
		return &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}
	}
	self.afters <- params.(*sidecarControlForwardingChangesParams).After
	select {
	case answer := <-self.answers:
		result.(*sidecarControlForwardingChangesReply).Change = answer.change
		return answer.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (self *testingForwardingChangesChannel) close() {
	self.closed <- struct{}{}
}

func TestDesktopFollowsTheDaemonsForwardingChanges(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	settings := defaultSidecarRemoteSettings()
	settings.EventReconnectMinTimeout = time.Millisecond
	channel := &testingForwardingChangesChannel{afters: make(chan uint64), answers: make(chan testingForwardingChange), closed: make(chan struct{}, 8)}
	dials := 0
	backend := &sidecarRemoteBackend{ctx: ctx, cancel: cancel, settings: settings, dial: func(context.Context) (sidecarControlChannel, error) {
		dials += 1
		return channel, nil
	}}
	changes := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		backend.followForwardingChanges(ctx, func() { changes <- struct{}{} })
	}()
	after := func() uint64 {
		t.Helper()
		select {
		case named := <-channel.afters:
			return named
		case <-ctx.Done():
			t.Fatal("no wait went to the daemon")
		}
		return 0
	}
	for _, step := range []struct {
		name   string
		after  uint64
		answer testingForwardingChange
		// the changes told once the next wait is asked
		changes int
	}{
		{name: "the first answer of a session", after: 0, answer: testingForwardingChange{change: 3}, changes: 1},
		{name: "a wait at its bound", after: 3, answer: testingForwardingChange{change: 3}},
		{name: "a change", after: 3, answer: testingForwardingChange{change: 5}, changes: 1},
		{name: "a daemon that went away", after: 5, answer: testingForwardingChange{err: io.EOF}},
		{name: "a daemon that counts anew", after: 0, answer: testingForwardingChange{change: 1}, changes: 1},
	} {
		if named := after(); named != step.after {
			t.Fatalf("%s: the wait named change %d, want %d", step.name, named, step.after)
		}
		if len(changes) != 0 {
			t.Fatalf("%s: a change was told before its answer", step.name)
		}
		channel.answers <- step.answer
		for range step.changes {
			select {
			case <-changes:
			case <-ctx.Done():
				t.Fatalf("%s: no change was told", step.name)
			}
		}
	}
	// a daemon that no longer knows the method, as an older one installed again, ends the wait
	if named := after(); named != 1 || len(changes) != 0 {
		t.Fatalf("the last wait named change %d", named)
	}
	channel.answers <- testingForwardingChange{err: &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "method not found"}}
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the wait did not end")
	}
	if dials != 2 || len(channel.closed) != 2 {
		t.Fatalf("%d sessions, %d closed, want 2 of each", dials, len(channel.closed))
	}
}
