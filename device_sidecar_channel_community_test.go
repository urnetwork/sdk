//go:build !ios_extension && !js

// The device channel's Community call (device_sidecar_channel_community.go; STORAGE-814 T62; D-SDK-35): an older
// extension answers it unknown, which is unreachable, the RPC staying up; over the RPC a page and the standing carry
// every byte; in the component a role's page reaches the Forwarder of a network api marked local_store, which follows
// it to its tip, while a component api has not marked takes none; and the role hands its pages before each witness,
// to a device that answers the call alone, and none at a fork.

package sdk

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// A newer extension's side of the call, recording each page and answering standing, or refusing.
type testingForwardingCommunityRpc struct {
	stateLock sync.Mutex
	pages     []*DeviceRemoteForwardingCommunity
	standing  *DeviceRemoteForwardingCommunityStanding
	refusal   error
}

// The mux adds one stream tag per nonempty write after the request codec's
// buffer. Count each frame without keeping another copy of the request.
type testingCommunityRpcWrites struct {
	gobBytes, framedBytes, largestFrame int64
}

// Accounts for the same tag as deviceRpcMuxConn.write.
func (self *testingCommunityRpcWrites) Write(p []byte) (int, error) {
	if len(p) != 0 {
		n := int64(len(p))
		self.gobBytes += n
		self.framedBytes += n + 1
		self.largestFrame = max(self.largestFrame, n+1)
	}
	return len(p), nil
}

// The page's logical payload excludes the network, gob lengths, type
// descriptions, request header and mux tags. Exercise the actual request
// writer both before and after this channel has sent its type descriptions.
func TestDeviceForwardingCommunityCountsWireBytesAtTheLogicalLimit(t *testing.T) {
	feed := sidecar.DefaultForwarderCommunitySettings()
	transport := defaultDeviceRpcSettings()
	limit := feed.ForwardingCommunityPageByteCount
	payload := make([]byte, limit)
	parts := func(count int) [][]byte {
		out := make([][]byte, count)
		for i := range out {
			out[i] = payload[len(payload)*i/count : len(payload)*(i+1)/count]
		}
		return out
	}
	// These fixtures exercise channel shapes only. None are fed to a verifier.
	for name, page := range map[string]*sidecar.ForwarderCommunityPage{
		"singleton": {SignedGenesis: payload},
		"entries":   {Entries: parts(feed.PendingEntryMaxCount)},
		"rotations": {Gkm: parts(feed.GkmMaxCount)},
		"frames":    {Heads: parts(feed.HeadExchangeMaxCount)},
	} {
		t.Run(name, func(t *testing.T) {
			if page.ByteCount() != limit {
				t.Fatalf("control payload %d, want %d", page.ByteCount(), limit)
			}
			request := deviceRemoteForwardingCommunityOf(connect.NewId(), page)
			writes := &testingCommunityRpcWrites{}
			buffer := bufio.NewWriter(writes)
			client := &deviceRpcClient{encoder: gob.NewEncoder(buffer), encoderBuffer: buffer}
			for _, seq := range []uint64{0, 1, ^uint64(0)} {
				*writes = testingCommunityRpcWrites{}
				client.request = deviceRpcRequest{ServiceMethod: "DeviceLocalRpc.ForwardingCommunity", Seq: seq}
				if err := client.writeRequest(request); err != nil {
					t.Fatal(err)
				}
				if writes.gobBytes <= limit || writes.framedBytes <= writes.gobBytes ||
					writes.largestFrame > transport.maxFrameBytes() || writes.framedBytes > transport.maxQueuedBytes() {
					t.Fatalf("sequence %d, logical %d, wire %+v", seq, limit, writes)
				}
				t.Logf("sequence %d, logical %d, gob %d, with mux tags %d, largest frame %d", seq, limit,
					writes.gobBytes, writes.framedBytes, writes.largestFrame)
			}
		})
	}
}

func (self *testingForwardingCommunityRpc) ForwardingCommunity(args *DeviceRemoteForwardingCommunity, reply **DeviceRemoteForwardingCommunityStanding) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.refusal != nil {
		return self.refusal
	}
	self.pages = append(self.pages, args)
	*reply = self.standing
	return nil
}

func (*testingForwardingCommunityRpc) Ping(_ bool, reply *bool) error {
	*reply = true
	return nil
}

// An extension built before the call answers it unknown: the role's pages go nowhere, as unreachable, and the RPC
// stays up for every other call.
func TestDeviceForwardingCommunityOlderPeerAnswersUnknown(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	service := testExtenderProvideDeviceProcess(t, deviceRemote, &testingOptionalMethodRpc{})
	if _, err := deviceRemote.forwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: connect.NewId(), Entries: [][]byte{[]byte("entry")}}); !errors.Is(err, errDeviceForwardingUnreachable) {
		t.Fatalf("an older extension's answer: %v", err)
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("the unknown method tore the RPC session down")
	}
	var pong bool
	if err := service.Call("DeviceLocalRpc.Ping", true, &pong); err != nil || !pong {
		t.Fatalf("the RPC after the unknown method: %t, %v", pong, err)
	}
	if _, listed := deviceLocalRpcMethods()["ForwardingCommunity"]; !listed {
		t.Fatal("the call is not in the device RPC's method table")
	}
}

// A newer extension takes the page whole and answers where it stands, every byte carried; its refusal comes back as
// its own error, the session up.
func TestDeviceForwardingCommunityCarriesThePageAndTheStanding(t *testing.T) {
	deviceRemote := newTestDeviceRemoteWithNoService(t)
	tip, err := proto.Marshal(&bridge.AuthPin{Version: 9, Chain: bytes.Repeat([]byte{9}, sha256.Size)})
	if err != nil {
		t.Fatal(err)
	}
	head := (sidecar.ForwarderCommunityBase{Version: 4, Chain: [sha256.Size]byte{4}}).Bytes()
	wanted := (sidecar.ForwarderCommunityBase{Version: 8, Chain: [sha256.Size]byte{8}}).Bytes()
	extension := &testingForwardingCommunityRpc{standing: &DeviceRemoteForwardingCommunityStanding{
		Community: true, Tip: tip, Heads: [][]byte{head}, Wanted: wanted, NewestGeneration: 3, PageByteCount: 1024 * 1024,
	}}
	testExtenderProvideDeviceProcess(t, deviceRemote, extension)
	page := &DeviceRemoteForwardingCommunity{
		NetworkId:     connect.NewId(),
		GenesisSha256: bytes.Repeat([]byte{7}, sha256.Size),
		SignedGenesis: []byte("genesis"),
		Entries:       [][]byte{[]byte("entry 1"), []byte("entry 2")},
		Rows:          [][]byte{[]byte("rows")},
		Heads:         [][]byte{[]byte("frame")},
		Gkm:           [][]byte{[]byte("rotate"), []byte("wrap")},
		GkmGroup:      connect.NewId().Bytes(),
		Paired:        [][]byte{[]byte("answer")},
	}
	standing, err := deviceRemote.forwardingCommunity(page)
	if err != nil {
		t.Fatal(err)
	}
	extension.stateLock.Lock()
	carried := extension.pages
	extension.stateLock.Unlock()
	if len(carried) != 1 || carried[0].NetworkId != page.NetworkId || !bytes.Equal(carried[0].GenesisSha256, page.GenesisSha256) ||
		!bytes.Equal(carried[0].SignedGenesis, page.SignedGenesis) ||
		!slices.EqualFunc(carried[0].Entries, page.Entries, bytes.Equal) || !slices.EqualFunc(carried[0].Rows, page.Rows, bytes.Equal) ||
		!slices.EqualFunc(carried[0].Heads, page.Heads, bytes.Equal) || !slices.EqualFunc(carried[0].Gkm, page.Gkm, bytes.Equal) ||
		!bytes.Equal(carried[0].GkmGroup, page.GkmGroup) || !slices.EqualFunc(carried[0].Paired, page.Paired, bytes.Equal) {
		t.Fatalf("the page carried: %+v", carried)
	}
	read, err := deviceForwardCommunityStandingOf(standing)
	if err != nil {
		t.Fatal(err)
	}
	if !read.Community || read.Hosted || read.Tip.GetVersion() != 9 || len(read.Heads) != 1 || read.Heads[0].Version != 4 || read.Wanted == nil ||
		read.Wanted.Version != 8 || read.NewestGeneration != 3 || read.PageByteCount != 1<<20 {
		t.Fatalf("the standing carried: %+v", read)
	}
	if _, err := deviceForwardCommunityStandingOf(&DeviceRemoteForwardingCommunityStanding{Wanted: []byte("short")}); err == nil {
		t.Fatal("a standing that does not decode was read")
	}

	extension.stateLock.Lock()
	extension.refusal = errors.New("a page refused")
	extension.stateLock.Unlock()
	if _, err := deviceRemote.forwardingCommunity(page); err == nil || errors.Is(err, errDeviceForwardingUnreachable) || !strings.Contains(err.Error(), "a page refused") {
		t.Fatalf("the extension's refusal: %v", err)
	}
	if !deviceRemote.GetRemoteConnected() {
		t.Fatal("a refusal tore the RPC session down")
	}
}

// A stale or malformed component cannot use a standing to request Community data.
func TestDeviceForwardingCommunityRefusesInvalidStanding(t *testing.T) {
	shortPin, err := proto.Marshal(&bridge.AuthPin{Version: 3, Chain: []byte{1}})
	if err != nil {
		t.Fatal(err)
	}
	head := (sidecar.ForwarderCommunityBase{Version: 4}).Bytes()
	for name, standing := range map[string]*DeviceRemoteForwardingCommunityStanding{
		"absent":                       nil,
		"conflicting tier":             {PageByteCount: 4096, Community: true, Hosted: true},
		"unknown with a head":          {PageByteCount: 4096, Wanted: head},
		"hosted with a key generation": {PageByteCount: 4096, Hosted: true, NewestGeneration: 1},
		"pin with a short chain":       {PageByteCount: 4096, Community: true, Tip: shortPin},
		"repeated head":                {PageByteCount: 4096, Community: true, Heads: [][]byte{head, head}},
		"held head requested":          {PageByteCount: 4096, Community: true, Heads: [][]byte{head}, Wanted: head},
	} {
		if _, err := deviceForwardCommunityStandingOf(standing); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

// api's answers to a Community network's VPN component: the 409 local_store marker on F's projection route, counted,
// and 503 to every other request, as testingForwardTransport's.
type testingForwardCommunityTransport struct {
	projectionReads atomic.Int64
}

func (self *testingForwardCommunityTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request.Method == http.MethodGet && strings.HasSuffix(request.URL.Path, "/network/config/projection") {
		if request.Body != nil {
			request.Body.Close()
		}
		self.projectionReads.Add(1)
		return &http.Response{
			StatusCode: http.StatusConflict,
			Status:     "409 Conflict",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"code":"local_store"}`)),
			Request:    request,
		}, nil
	}
	return testingForwardTransport{}.RoundTrip(request)
}

// The vectors' log as the role hands it, in one page: every entry and the rows of its bases.
func testingForwardCommunityVectorsPage(vectors *testingPostureVectors, networkId connect.Id) *DeviceRemoteForwardingCommunity {
	page := &DeviceRemoteForwardingCommunity{NetworkId: networkId, Entries: slices.Clone(vectors.entries)}
	for _, rowsSha256 := range slices.SortedFunc(maps.Keys(vectors.rows), func(a [sha256.Size]byte, b [sha256.Size]byte) int { return bytes.Compare(a[:], b[:]) }) {
		page.Rows = append(page.Rows, vectors.rows[rowsSha256])
	}
	return page
}

// In the component (DeviceLocal, the Android path and the Apple extension's end of the RPC): a network api marks
// local_store takes the role's page, and the role's Forwarder follows the page to its tip; an empty page answers the
// standing, a page off the anchor is refused whole, and a network with no role refuses.
func TestDeviceForwardingCommunityTakesTheRolesPagesInTheComponent(t *testing.T) {
	forward := newTestingForwardDevice(t)
	transport := &testingForwardCommunityTransport{}
	forward.transport = transport
	// no compile comes due: the vectors carry no Signed Genesis, so only the follow is the test's
	forward.clock = newTestingForwardClock(time.Now())
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	if transport.projectionReads.Load() == 0 {
		t.Fatal("the component's Forwarder never read api's projection")
	}

	rpc := &DeviceLocalRpc{deviceLocal: device}
	var standing *DeviceRemoteForwardingCommunityStanding
	page := testingForwardCommunityVectorsPage(forward.role.vectors, networkId)
	// An otherwise usable page cannot carry a reach answer its device did not
	// sign. Refuse the whole page before advancing the log.
	claim := &sidecar.ForwarderCommunityPairedFrame{SidecarId: sidecar.Id(connect.NewId()), SignedReach: []byte("an answer in the clear")}
	page.Paired = [][]byte{claim.Marshal()}
	if err := rpc.ForwardingCommunity(page, &standing); !errors.Is(err, sidecar.ErrForwarderCommunityRefused) || standing != nil {
		t.Fatalf("unsigned paired answer: %+v, %v", standing, err)
	}
	if err := rpc.ForwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: networkId}, &standing); err != nil || len(standing.Tip) != 0 {
		t.Fatalf("a refused page advanced the log: %+v, %v", standing, err)
	}
	page.Paired = [][]byte{nil}
	if err := rpc.ForwardingCommunity(page, &standing); err != nil {
		t.Fatalf("the role's page: %v", err)
	}
	// the vectors' bases name no head the role could read (a 16-byte config_head_sha256), so none is wanted
	if !standing.Community || standing.Hosted || len(standing.Wanted) != 0 || standing.PageByteCount <= 0 {
		t.Fatalf("the standing after the page: %+v", standing)
	}
	// two witnesses on the Forwarder's loop are the barrier: the loop takes the page's hint, and follows, before it
	// answers a witness asked after the first's answer
	testingForwardStarted(t, device, networkId)
	testingForwardStarted(t, device, networkId)
	role, _ := device.forwardingHost().role(networkId, false)
	entryCount := uint64(len(forward.role.vectors.entries))
	if tip := role.currentForwarder().Status().Tip; tip.GetVersion() != entryCount {
		t.Fatalf("the Forwarder's tip after the page: %v", tip)
	}
	if err := rpc.ForwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: networkId}, &standing); err != nil {
		t.Fatal(err)
	}
	read, err := deviceForwardCommunityStandingOf(standing)
	if err != nil || read.Tip.GetVersion() != entryCount {
		t.Fatalf("the standing an empty page answers: %+v, %v", read, err)
	}

	if err := rpc.ForwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: networkId, SignedGenesis: []byte("another genesis")}, &standing); !errors.Is(err, sidecar.ErrForwarderCommunityRefused) {
		t.Fatalf("a page off the anchor: %v", err)
	}
	// a page that names the log it is of: another store's is refused though it carries nothing, the anchored one's answers
	// the standing
	if _, err := device.forwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: networkId, GenesisSha256: bytes.Repeat([]byte{7}, sha256.Size)}); !errors.Is(err, sidecar.ErrForwarderCommunityRefused) {
		t.Fatalf("another store's page: %v", err)
	}
	if standing, err := device.forwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: networkId, GenesisSha256: forward.pending().GetGenesisSha256()}); err != nil || !standing.Community {
		t.Fatalf("the anchored store's page: %+v, %v", standing, err)
	}
	if _, err := device.forwardingCommunity(&DeviceRemoteForwardingCommunity{NetworkId: connect.NewId()}); err == nil {
		t.Fatal("a network with no role took a page")
	}
}

// Pro's twin in the component: while api has not marked the network's log local_store, here unanswered, the feed takes
// no page, and the Forwarder's store holds no record of it.
func TestDeviceForwardingCommunityRefusedWhereApiServesTheLog(t *testing.T) {
	forward := newTestingForwardDevice(t)
	forward.clock = newTestingForwardClock(time.Now())
	device := forward.device(t, nil)
	networkId := forward.role.vectors.networkId()
	if err := forward.setUp(t, device, forward.pending(), nil); err != nil {
		t.Fatal(err)
	}
	testingForwardStarted(t, device, networkId)
	if _, err := device.forwardingCommunity(testingForwardCommunityVectorsPage(forward.role.vectors, networkId)); !errors.Is(err, sidecar.ErrForwarderCommunityRefused) {
		t.Fatalf("a page before api's marker: %v", err)
	}
	role, _ := device.forwardingHost().role(networkId, false)
	role.stateLock.Lock()
	store := role.forwarderStore
	role.stateLock.Unlock()
	if entries, err := store.List("community-"); err != nil || len(entries) != 0 {
		t.Fatalf("the Forwarder's store holds %v, %v", entries, err)
	}
}

// A sidecar role's core on a Community network: its hand-off sends page through hand, as HandForwardingCommunity does,
// and keeps each standing it was answered.
type testingCommunityCore struct {
	*testingSetupCore
	page      *sidecar.ForwarderCommunityPage
	runs      int
	standings []*sidecar.ForwarderCommunityStanding
	// the parts each run says did not go
	incomplete []string
	// signaled after each run whose pages went whole, when set
	handed chan struct{}
}

func (self *testingCommunityCore) HandForwardingCommunity(ctx context.Context, networkId sidecar.Id, settings *sidecar.ForwardingCommunityHandSettings, hand sidecar.ForwardingCommunityHand) (*sidecar.ForwardingCommunityHandResult, error) {
	self.stateLock.Lock()
	self.runs += 1
	page := self.page
	self.stateLock.Unlock()
	standing, err := hand(ctx, page)
	if err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	self.standings = append(self.standings, standing)
	self.stateLock.Unlock()
	result := &sidecar.ForwardingCommunityHandResult{Standing: standing}
	if !standing.Community {
		return result, sidecar.ErrForwardingCommunityIncomplete
	}
	if len(self.incomplete) != 0 {
		result.Incomplete = self.incomplete
		return result, sidecar.ErrForwardingCommunityIncomplete
	}
	if self.handed != nil {
		self.handed <- struct{}{}
	}
	return result, nil
}

// The component's side of both channels, recording the order of the calls that reached it.
type testingCommunityChannel struct {
	*testingForwardingChannel
	standing *DeviceRemoteForwardingCommunityStanding
	// refuses every page, when set
	refusal error
	pages   []*DeviceRemoteForwardingCommunity
	calls   []string
	// signaled at each page, when set
	asked chan struct{}
}

func (self *testingCommunityChannel) forwardingCommunity(page *DeviceRemoteForwardingCommunity) (*DeviceRemoteForwardingCommunityStanding, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.pages = append(self.pages, page)
	self.calls = append(self.calls, "community")
	select {
	case self.asked <- struct{}{}:
	default:
	}
	if self.refusal != nil {
		return nil, self.refusal
	}
	return self.standing, nil
}

func (self *testingCommunityChannel) forwardingWitness(networkId connect.Id, pin *bridge.AuthPin, fork bool, refused *bridge.AuthPin) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, "witness")
	self.stateLock.Unlock()
	return self.testingForwardingChannel.forwardingWitness(networkId, pin, fork, refused)
}

// A local Sidecar whose forwarding runs on core, with device known.
func testingCommunitySidecar(t *testing.T, core sidecarForwardingSetupCore, device deviceForwardingChannel) *Sidecar {
	t.Helper()
	world := newTestSidecarWorld(t)
	local := world.open(t)
	t.Cleanup(func() { world.close(t, local) })
	forwarding := local.forwardingState()
	forwarding.core = core
	forwarding.stateLock.Lock()
	forwarding.device = device
	forwarding.stateLock.Unlock()
	return local
}

// A component takes no page before api told it that the network is a Community one, a moment after it has its keys. The
// role then goes again after a short wait, and at once when the network's log moves, neither waiting for the next witness.
// The pin goes once the pages did: the component would find one past its log withheld from it.
func TestCommunityPagesFollowTheComponentAndTheLog(t *testing.T) {
	core := &testingCommunityCore{
		testingSetupCore: &testingSetupCore{networkId: sidecar.Id(connect.NewId()), witnessPin: &bridge.AuthPin{Version: 5}},
		page:             &sidecar.ForwarderCommunityPage{}, handed: make(chan struct{}, 1),
	}
	channel := &testingCommunityChannel{
		testingForwardingChannel: &testingForwardingChannel{witnessed: make(chan struct{}, 1)},
		standing:                 &DeviceRemoteForwardingCommunityStanding{PageByteCount: 1024 * 1024},
		asked:                    make(chan struct{}, 1),
	}
	local := testingCommunitySidecar(t, core, channel)
	settings := local.forwardingState().settings
	settings.WitnessInterval, settings.RetryInterval = time.Hour, time.Millisecond
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		local.runForwardingWitness(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	await := func(signal chan struct{}, what string) {
		t.Helper()
		select {
		case <-signal:
		case <-time.After(testSidecarTimeout):
			t.Fatalf("%s never came", what)
		}
	}
	await(channel.asked, "the first run")
	await(channel.asked, "the run after it")
	channel.stateLock.Lock()
	early := slices.Contains(channel.calls, "witness")
	channel.standing = &DeviceRemoteForwardingCommunityStanding{Community: true, PageByteCount: 1024 * 1024}
	channel.stateLock.Unlock()
	if early {
		t.Error("a pin went to a component that took none of its log")
	}
	await(core.handed, "the pages after api told the component")
	await(channel.witnessed, "the witness after its pages")
	for _, callback := range core.changeCallbacks.Get() {
		callback()
	}
	await(core.handed, "the pages after the log moved")
}

// The role hands its core's pages before each witness, so the component holds what the pin names, and reads the
// standing back; a fork hands nothing; a device that does not answer the call, an older component's, is handed
// nothing and witnessed as before.
func TestDeviceForwardingCommunityHandedBeforeTheWitness(t *testing.T) {
	networkId := sidecar.Id(connect.NewId())
	core := &testingCommunityCore{
		testingSetupCore: &testingSetupCore{networkId: networkId, witnessPin: &bridge.AuthPin{Version: 5}},
		page:             &sidecar.ForwarderCommunityPage{SignedGenesis: []byte("genesis"), Entries: [][]byte{[]byte("entry")}, Paired: [][]byte{[]byte("answer")}},
	}
	tip, err := proto.Marshal(&bridge.AuthPin{Version: 5, Chain: bytes.Repeat([]byte{5}, sha256.Size)})
	if err != nil {
		t.Fatal(err)
	}
	wanted := sidecar.ForwarderCommunityBase{Version: 3, Chain: [sha256.Size]byte{3}}
	channel := &testingCommunityChannel{
		testingForwardingChannel: &testingForwardingChannel{},
		standing:                 &DeviceRemoteForwardingCommunityStanding{Community: true, Tip: tip, Wanted: wanted.Bytes(), NewestGeneration: 2, PageByteCount: 1024 * 1024},
	}
	local := testingCommunitySidecar(t, core, channel)
	if !local.sendForwardingWitness(context.Background()) {
		t.Fatal("no witness went")
	}
	channel.stateLock.Lock()
	calls, pages := slices.Clone(channel.calls), slices.Clone(channel.pages)
	channel.stateLock.Unlock()
	if !slices.Equal(calls, []string{"community", "witness"}) {
		t.Fatalf("the component's calls: %v", calls)
	}
	if len(pages) != 1 || pages[0].NetworkId != connect.Id(networkId) || !bytes.Equal(pages[0].SignedGenesis, []byte("genesis")) ||
		!slices.EqualFunc(pages[0].Entries, core.page.Entries, bytes.Equal) || !slices.EqualFunc(pages[0].Paired, core.page.Paired, bytes.Equal) {
		t.Fatalf("the page the component took: %+v", pages)
	}
	core.stateLock.Lock()
	standings := slices.Clone(core.standings)
	core.stateLock.Unlock()
	if len(standings) != 1 || !standings[0].Community || standings[0].Tip.GetVersion() != 5 || standings[0].Wanted == nil || *standings[0].Wanted != wanted ||
		standings[0].NewestGeneration != 2 {
		t.Fatalf("the standing the core read: %+v", standings)
	}

	core.stateLock.Lock()
	core.fork = true
	core.stateLock.Unlock()
	local.sendForwardingWitness(context.Background())
	core.stateLock.Lock()
	runs := core.runs
	core.stateLock.Unlock()
	if runs != 1 {
		t.Fatalf("a fork handed pages: %d runs", runs)
	}

	older := &testingForwardingChannel{}
	olderCore := &testingCommunityCore{testingSetupCore: &testingSetupCore{networkId: networkId, witnessPin: &bridge.AuthPin{Version: 5}}, page: core.page}
	if !testingCommunitySidecar(t, olderCore, older).sendForwardingWitness(context.Background()) {
		t.Fatal("no witness went to an older component")
	}
	if olderCore.runs != 0 || len(older.witnesses) != 1 {
		t.Fatalf("an older component: %d runs, %d witnesses", olderCore.runs, len(older.witnesses))
	}
}

// The pin waits where the log it names did not go: at a component that refuses the pages, as one still anchored in the
// log of a store this device left does (owner decision 816), and at one that took a part of the log. It goes with the
// log where another part is left to the next run.
func TestForwardingWitnessWaitsForTheLogItNames(t *testing.T) {
	for _, c := range []struct {
		name       string
		refusal    error
		incomplete []string
		witnessed  bool
	}{
		{name: "another store's component", refusal: sidecar.ErrForwarderCommunityRefused},
		{name: "a part of the log", incomplete: []string{"log", "paired"}},
		{name: "the log without its paired devices", incomplete: []string{"paired"}, witnessed: true},
	} {
		core := &testingCommunityCore{
			testingSetupCore: &testingSetupCore{networkId: sidecar.Id(connect.NewId()), witnessPin: &bridge.AuthPin{Version: 5}},
			page:             &sidecar.ForwarderCommunityPage{}, incomplete: c.incomplete,
		}
		channel := &testingCommunityChannel{
			testingForwardingChannel: &testingForwardingChannel{},
			standing:                 &DeviceRemoteForwardingCommunityStanding{Community: true, PageByteCount: 1024 * 1024}, refusal: c.refusal,
		}
		local := testingCommunitySidecar(t, core, channel)
		if went := local.sendForwardingWitness(t.Context()); went != c.witnessed || slices.Contains(channel.calls, "witness") != c.witnessed {
			t.Errorf("%s: the witness went %t, the component's calls %v", c.name, went, channel.calls)
		}
		if !local.forwardingState().undone() {
			t.Errorf("%s: nothing is left to the next run", c.name)
		}

		// once the pages go whole, the pin follows, unless it went before
		channel.refusal, core.incomplete = nil, nil
		if went := local.sendForwardingWitness(t.Context()); went == c.witnessed || len(channel.witnesses) != 1 {
			t.Errorf("%s, then whole: the witness went %t, %d in all", c.name, went, len(channel.witnesses))
		}
	}
}

// A pairing made or ended hands the component the paired set at once, not at the next interval, though a peer that
// unpaired this device files no entry in its log. A storage event that leaves the number as it was hands nothing.
func TestDeviceForwardingCommunityHandedAtAPairing(t *testing.T) {
	core := &testingCommunityCore{
		testingSetupCore: &testingSetupCore{networkId: sidecar.Id(connect.NewId()), witnessPin: &bridge.AuthPin{Version: 5}},
		page:             &sidecar.ForwarderCommunityPage{Paired: [][]byte{nil}}, handed: make(chan struct{}, 1),
	}
	local := testingCommunitySidecar(t, core, &testingCommunityChannel{
		testingForwardingChannel: &testingForwardingChannel{},
		standing:                 &DeviceRemoteForwardingCommunityStanding{Community: true, PageByteCount: 1024 * 1024},
	})
	local.forwardingState().settings.WitnessInterval = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		local.runForwardingWitness(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	await := func(when string) {
		t.Helper()
		select {
		case <-core.handed:
		case <-time.After(testSidecarTimeout):
			t.Fatalf("no page was handed %s", when)
		}
	}
	await("at the loop's start")
	for _, pairedCount := range []int{1, 0} {
		local.events.offerFresh(sidecar.SidecarEvent{Kind: sidecar.SidecarEventStorage, Storage: &sidecar.SidecarStorageState{Paired: pairedCount}})
		await(fmt.Sprintf("with %d devices paired", pairedCount))
	}

	for _, step := range []struct {
		before  int32
		pending bool
		event   *SidecarEvent
		woken   bool
	}{
		{event: &SidecarEvent{Kind: string(sidecar.SidecarEventStorage)}},
		{event: &SidecarEvent{Kind: string(sidecar.SidecarEventStorage), Storage: &SidecarStorageStatus{PairedCount: 2}}, woken: true},
		{before: 2, event: &SidecarEvent{Kind: string(sidecar.SidecarEventStorage), Storage: &SidecarStorageStatus{PairedCount: 2, QueuedCount: 7}}},
		{before: 2, event: &SidecarEvent{Kind: string(sidecar.SidecarEventStorage), Storage: &SidecarStorageStatus{PairedCount: 1}}, woken: true},
		// a new device in the place of one that left keeps the number, and its pairing waited before it was made
		{before: 2, event: &SidecarEvent{Kind: string(sidecar.SidecarEventStorage), Storage: &SidecarStorageStatus{PairedCount: 2, PairingPending: true}}},
		{before: 2, pending: true, event: &SidecarEvent{Kind: string(sidecar.SidecarEventStorage), Storage: &SidecarStorageStatus{PairedCount: 2, PairingPending: true}}},
		{before: 2, pending: true, event: &SidecarEvent{Kind: string(sidecar.SidecarEventStorage), Storage: &SidecarStorageStatus{PairedCount: 2}}, woken: true},
	} {
		wake := &sidecarForwardingWitnessWake{wake: make(chan struct{}, 1), pairedCount: step.before, pairingPending: step.pending}
		wake.SidecarEventReceived(step.event)
		if woken := len(wake.wake) != 0; woken != step.woken {
			t.Errorf("woken %t by %+v after %d paired, one waiting %t", woken, step.event.Storage, step.before, step.pending)
		}
	}
}
