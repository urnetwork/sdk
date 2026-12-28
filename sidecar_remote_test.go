//go:build !ios_extension && !js && !ios && !android

package sdk

// The remote backend against a fake daemon over a real Unix socket (SDK-M8-02): the fake speaks §5.8's hello and
// control mode's JSON-RPC lines, answers status, pair and the forwarding methods as ur daemon does, and records every
// request line it took, so a test can say what crossed and what did not. Status reads are the test's own (no poll),
// and events are read in order off a listener's channel, so nothing waits on a clock.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

const testRemoteDaemonVersion = "synthetic-version"

// One request line the fake daemon took.
type testRemoteDaemonRequest struct {
	Method      string          `json:"method"`
	Id          json.RawMessage `json:"id"`
	Params      json.RawMessage `json:"params"`
	UrConfirmed bool            `json:"ur_confirmed"`
	UrQuiet     bool            `json:"ur_quiet"`
	UrWaits     *[]sidecar.Id   `json:"ur_waits"`
	// the line as it arrived
	line []byte
}

// A fake ur daemon: one network's sidecar, whose state a test sets.
type testRemoteDaemon struct {
	t          *testing.T
	socketPath string
	listener   net.Listener
	serving    sync.WaitGroup

	stateLock  sync.Mutex
	networkId  sidecar.Id
	sidecarId  sidecar.Id
	state      string
	reason     string
	generation int64
	requests   []testRemoteDaemonRequest
	conns      []net.Conn
	pairedJwts []string
	// answers a request in place of the daemon's own, when it returns true
	answer func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool)
	// runs before a request's answer, with its session and without the lock: it may send notifications, and wait
	beforeAnswer func(request testRemoteDaemonRequest, conn net.Conn)
	// extra fields every status reply carries
	statusExtra map[string]any
	// the old devices of the network that a start over kept
	keptDevices []sidecar.DaemonKeptDevice
	// and why none of them can come back
	takeBackState string
	// whose sidecar its enrollment says it is, "" as an older daemon says
	memberId string
	// enrolled with no generation yet, as one that starts over
	startsOver bool
	onConnect  func()
}

// A short directory of its own, since a test's own directory can pass sun_path's 104 bytes on macOS.
func testRemoteSocketPath(t *testing.T) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "ur")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(directory) })
	return filepath.Join(directory, "default.sock")
}

// A fake daemon, not yet listening: unenrolled at generation 0 with a sidecar_id.
func newTestRemoteDaemon(t *testing.T, socketPath string) *testRemoteDaemon {
	t.Helper()
	return &testRemoteDaemon{
		t:          t,
		socketPath: socketPath,
		networkId:  sidecar.NewId(),
		sidecarId:  sidecar.NewId(),
		memberId:   credentialTestUserId,
		state:      "unenrolled",
	}
}

// Listens and serves until stop or the test's end.
func (self *testRemoteDaemon) start() {
	self.t.Helper()
	listener, err := net.Listen("unix", self.socketPath)
	if err != nil {
		self.t.Fatal(err)
	}
	self.listener = listener
	self.serving.Add(1)
	go func() {
		defer self.serving.Done()
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if self.onConnect != nil {
				self.onConnect()
			}
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				self.conns = append(self.conns, conn)
			}()
			self.serving.Add(1)
			go func() {
				defer self.serving.Done()
				defer conn.Close()
				self.serve(conn)
			}()
		}
	}()
	self.t.Cleanup(self.stop)
}

// Ends every session and the listener, and removes the socket.
func (self *testRemoteDaemon) stop() {
	if self.listener == nil {
		return
	}
	self.listener.Close()
	conns := func() []net.Conn {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		conns := self.conns
		self.conns = nil
		return conns
	}()
	for _, conn := range conns {
		conn.Close()
	}
	self.serving.Wait()
	self.listener = nil
	os.Remove(self.socketPath)
}

func (self *testRemoteDaemon) serve(conn net.Conn) {
	reader := bufio.NewReader(conn)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		return
	}
	hello := &sidecar.DaemonHello{}
	if err := json.Unmarshal(line, hello); err != nil {
		return
	}
	answer := map[string]any{"ur_local": 1, "version": testRemoteDaemonVersion}
	if hello.Version != testRemoteDaemonVersion {
		answer["error"] = sidecar.DaemonHelloErrorVersionSkew
	} else if hello.Mode != sidecar.DaemonModeControl {
		answer["error"] = sidecar.DaemonHelloErrorMode
	}
	encoded, _ := json.Marshal(answer)
	if _, err := conn.Write(append(encoded, '\n')); err != nil || answer["error"] != nil {
		return
	}
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return
		}
		request := testRemoteDaemonRequest{line: bytes.Clone(line)}
		if err := json.Unmarshal(line, &request); err != nil {
			return
		}
		if self.beforeAnswer != nil {
			self.beforeAnswer(request, conn)
		}
		result, refusal := self.handle(request)
		response := map[string]any{"jsonrpc": "2.0", "id": request.Id}
		if refusal != nil {
			response["error"] = refusal
		} else {
			response["result"] = result
		}
		encoded, _ := json.Marshal(response)
		if _, err := conn.Write(append(encoded, '\n')); err != nil {
			return
		}
	}
}

func (self *testRemoteDaemon) handle(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.requests = append(self.requests, request)
	if self.answer != nil {
		if result, refusal, ok := self.answer(request); ok {
			return result, refusal
		}
	}
	switch request.Method {
	case "status":
		reply := map[string]any{
			"instance":   "default",
			"state":      self.state,
			"reason":     self.reason,
			"generation": self.generation,
			"key_store":  "keychain",
			"networks": []map[string]any{{
				"network_id": self.networkId,
				"sidecar_id": self.sidecarId,
				"state":      self.state,
				"reason":     self.reason,
				"generation": self.generation,
				// absent from an older daemon's, null here for none
				"kept_devices":    self.keptDevices,
				"take_back_state": self.takeBackState,
			}},
		}
		for name, value := range self.statusExtra {
			reply[name] = value
		}
		return reply, nil
	case sidecar.DaemonMethodPair:
		if !request.UrConfirmed {
			// a Confirm method: a caller that sends no yes of the person's pairs nothing (owner decision 1171)
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "this call needs a person's confirmation"}
		}
		params := &sidecar.DaemonPairParams{}
		if json.Unmarshal(request.Params, params) != nil || params.ChildJwt == "" {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "pair takes the child's token"}
		}
		self.pairedJwts = append(self.pairedJwts, params.ChildJwt)
		self.generation += 1
		self.state, self.reason = "online", ""
		return &sidecar.DaemonPairReply{NetworkId: self.networkId, Generation: self.generation}, nil
	case sidecar.DaemonMethodSidecarEnrollment:
		params := &sidecarControlNetworkParams{}
		if json.Unmarshal(request.Params, params) != nil || params.Network != "" && params.Network != self.networkId.String() {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "the enrollment network is unknown"}
		}
		enrollment := &sidecar.SidecarEnrollment{Version: sidecar.SidecarEnrollmentVersion,
			Enrolled: 0 < self.generation || self.startsOver, Generation: self.generation}
		if enrollment.Enrolled {
			enrollment.MemberId = self.memberId
		}
		return enrollment, nil
	}
	return nil, &sidecar.DaemonRpcError{Code: -32601, Message: "method not found"}
}

// Sets the sidecar's state as the daemon's core would.
func (self *testRemoteDaemon) set(state string, reason string, generation int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.state, self.reason, self.generation = state, reason, generation
}

func (self *testRemoteDaemon) seen() []testRemoteDaemonRequest {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]testRemoteDaemonRequest{}, self.requests...)
}

func (self *testRemoteDaemon) seenMethods() []string {
	methods := []string{}
	for _, request := range self.seen() {
		methods = append(methods, request.Method)
	}
	return methods
}

func (self *testRemoteDaemon) paired() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.pairedJwts...)
}

// Events in order, off a listener.
type testRemoteEvents struct {
	events chan *SidecarEvent
}

func (self *testRemoteEvents) SidecarEventReceived(event *SidecarEvent) {
	self.events <- event
}

func (self *testRemoteEvents) next(t *testing.T) *SidecarEvent {
	t.Helper()
	select {
	case event := <-self.events:
		return event
	case <-time.After(testSidecarTimeout):
		t.Fatal("no event")
		return nil
	}
}

// A remote Sidecar on the daemon at socketPath, its status reads the test's own, and its events.
func openTestRemoteSidecar(t *testing.T, socketPath string) (*Sidecar, *sidecarRemoteBackend, *testRemoteEvents) {
	t.Helper()
	remoteSettings := defaultSidecarRemoteSettings()
	remoteSettings.CallTimeout = testSidecarTimeout
	remoteSettings.PairTimeout = testSidecarTimeout
	remote, err := newSidecarRemote(context.Background(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial:           sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion),
		remoteSettings: remoteSettings,
		noStatusPoll:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { testingCloseAndJoin(t, "remote", remote) })
	events := &testRemoteEvents{events: make(chan *SidecarEvent, 64)}
	remote.AddEventListener(events)
	return remote, remote.remote.(*sidecarRemoteBackend), events
}

// The device's api: each mint answers a new child with both marks unless marks says otherwise, and a removal is
// answered. The tokens it minted, in order.
type testRemoteDeviceApi struct {
	server      *testSessionServer
	ctx         context.Context
	api         *Api
	deviceToken string

	stateLock  sync.Mutex
	children   []string
	getBinding func(sidecar.Id) *sidecar.SidecarIdentityBinding
}

func newTestRemoteDeviceApi(t *testing.T, marks map[string]bool) *testRemoteDeviceApi {
	t.Helper()
	self := &testRemoteDeviceApi{}
	identitySeed := make([]byte, bridge.SigningKeySeedSize)
	clientSeed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(identitySeed); err != nil {
		t.Fatal(err)
	}
	if _, err := rand.Read(clientSeed); err != nil {
		t.Fatal(err)
	}
	identityKey, err := bridge.NewSigningKey(identitySeed)
	if err != nil {
		t.Fatal(err)
	}
	identityPublicKey := identityKey.PublicKey()
	self.server = newTestSessionServer(func(request testSessionRequest) (int, any) {
		switch request.path {
		case "/network/auth-client":
			if !testSidecarMintHasDeviceParent(request) {
				return http.StatusOK, map[string]any{"error": map[string]string{"message": "a client bearer must name its parent"}}
			}
			childClientId := sidecar.NewId()
			child := testSidecarChildToken(t, credentialTestNetworkId, childClientId.String(), 0)
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.children = append(self.children, child)
			reply := map[string]any{"by_client_jwt": child, "client_id": childClientId.String()}
			for name, value := range marks {
				reply[name] = value
			}
			return http.StatusOK, reply
		case "/sidecar/identity":
			if request.method != http.MethodGet || request.authorization != "Bearer "+self.deviceToken || self.getBinding == nil {
				return http.StatusNotFound, map[string]string{"error": "no fixture binding"}
			}
			rawClientId, ok := strings.CutPrefix(request.query, "client_id=")
			clientId, err := sidecar.ParseId(rawClientId)
			if !ok || err != nil {
				return http.StatusBadRequest, map[string]string{"error": "expected the minted client ID"}
			}
			binding := self.getBinding(clientId)
			if binding == nil {
				return http.StatusNotFound, map[string]string{"error": "no fixture binding for this client"}
			}
			signed, err := sidecar.NewSidecarIdentityBinding(binding, identitySeed, clientSeed)
			if err != nil {
				t.Error(err)
				return http.StatusInternalServerError, map[string]string{"error": "could not sign fixture binding"}
			}
			return http.StatusOK, &sidecarPairedIdentityTestReply{
				SidecarId: binding.SidecarId, Status: "active", Binding: signed,
				IdentityPublicKey: identityPublicKey,
			}
		case "/network/remove-client":
			return http.StatusOK, map[string]any{}
		}
		return http.StatusNotFound, map[string]string{"error": "not found"}
	})
	self.ctx, self.api = newTestApi(t, self.server)
	self.deviceToken = dpopTestClientToken(t)
	self.api.SetByJwt(self.deviceToken)
	return self
}

type sidecarPairedIdentityTestReply struct {
	SidecarId         sidecar.Id `json:"sidecar_id"`
	IdentityPublicKey []byte     `json:"identity_public_key"`
	Status            string     `json:"status"`
	Binding           []byte     `json:"binding"`
}

func newTestBoundRemoteDeviceApi(t *testing.T, daemon *testRemoteDaemon) *testRemoteDeviceApi {
	t.Helper()
	device := newTestRemoteDeviceApi(t, testRemoteBothMarks)
	device.getBinding = daemon.bindingOfChild
	return device
}

// The fixture signs only the binding of a child the daemon actually accepted.
func (self *testRemoteDaemon) bindingOfChild(clientId sidecar.Id) *sidecar.SidecarIdentityBinding {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if len(self.pairedJwts) == 0 {
		return nil
	}
	last := self.pairedJwts[len(self.pairedJwts)-1]
	pairedChild, err := parseByJwtClientId(last)
	if err != nil || sidecar.Id(pairedChild) != clientId {
		return nil
	}
	return &sidecar.SidecarIdentityBinding{
		NetworkId: self.networkId, SidecarId: self.sidecarId, ClientId: clientId,
		Generation: self.generation, IssuedAt: time.Now(),
	}
}

func (self *testRemoteDeviceApi) minted() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.children...)
}

func (self *testRemoteDeviceApi) seenPaths() []string {
	paths := []string{}
	for _, request := range self.server.seen() {
		paths = append(paths, request.path)
	}
	return paths
}

var testRemoteBothMarks = map[string]bool{"admin_refused": true, "strict_exp": true}

func TestRemoteUnlockRefused(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("locked", "", 0)
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if err := backend.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if state := remote.GetState(); state != "locked" {
		t.Fatalf("the daemon's state: %s", state)
	}

	const pass = "a pass no daemon may see"
	for _, passphrase := range []string{pass, ""} {
		callback, results := testSidecarResultCallback()
		remote.Unlock(passphrase, callback)
		if result := <-results; result.Ok || result.Message != errSidecarRemoteUnlock.Error() {
			t.Fatalf("a remote unlock of %q: %+v", passphrase, result)
		}
	}
	// the refusal is the sdk's own: nothing crossed, the pass least of all
	for _, request := range daemon.seen() {
		if request.Method != "status" || bytes.Contains(request.line, []byte(pass)) {
			t.Fatalf("an unlock reached the daemon: %s", request.Method)
		}
	}
	if state := remote.GetState(); state != "locked" {
		t.Fatalf("the state after a refused unlock: %s", state)
	}

	// and the daemon takes no app wake token
	callback, results := testSidecarResultCallback()
	remote.SetPushToken(SidecarPushPlatformApns, "0123456789abcdef", callback)
	if result := <-results; result.Ok {
		t.Fatalf("a remote push token: %+v", result)
	}
	if methods := daemon.seenMethods(); len(methods) != 1 {
		t.Fatalf("the daemon saw %v", methods)
	}
}

func TestRemoteRepliesHoldNoSecret(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	remote, _, events := openTestRemoteSidecar(t, socketPath)

	// a broken daemon that repeats the token in its refusal: the app sees a fixed message
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodPair {
			return nil, nil, false
		}
		params := &sidecar.DaemonPairParams{}
		json.Unmarshal(request.Params, params)
		return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "cannot bind " + params.ChildJwt}, true
	}
	daemon.stateLock.Unlock()
	_, err := remote.enrollWithDeviceApi(device.ctx, device.api)
	refused := sidecarResultOf("", err)
	if err == nil || !errors.Is(err, errSidecarRemotePairRefused) {
		t.Fatalf("a refusal repeating the token: %v", err)
	}

	// a daemon whose replies carry fields no reply may: none is read
	const leaked = "a-token-no-reply-may-carry"
	daemon.stateLock.Lock()
	daemon.statusExtra = map[string]any{"by_client_jwt": leaked, "pass": leaked}
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodPair {
			return nil, nil, false
		}
		params := &sidecar.DaemonPairParams{}
		if json.Unmarshal(request.Params, params) != nil || params.ChildJwt == "" {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "missing fixture child"}, true
		}
		daemon.pairedJwts = append(daemon.pairedJwts, params.ChildJwt)
		daemon.generation += 1
		daemon.state = "online"
		return map[string]any{"network_id": daemon.networkId, "generation": daemon.generation, "child_jwt": leaked, "recovery_code": leaked}, nil, true
	}
	daemon.stateLock.Unlock()
	value, err := remote.enrollWithDeviceApi(device.ctx, device.api)
	if err != nil {
		t.Fatal(err)
	}
	paired := sidecarResultOf(value, err)
	heard := []*SidecarEvent{}
	for len(heard) == 0 || heard[len(heard)-1].State != "online" {
		heard = append(heard, events.next(t))
	}

	secrets := append(device.minted(), device.deviceToken, leaked)
	if len(secrets) != 4 {
		t.Fatalf("minted %d children", len(device.minted()))
	}
	surfaced := []string{}
	for _, result := range []*SidecarResult{refused, paired} {
		surfaced = append(surfaced, result.Value, result.Code, result.Message)
	}
	surfaced = append(surfaced, remote.GetState(), remote.GetStateReason(), remote.GetSidecarId().String())
	eventJson, err := json.Marshal(heard)
	if err != nil {
		t.Fatal(err)
	}
	surfaced = append(surfaced, string(eventJson))
	for _, text := range surfaced {
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Fatalf("a secret reached the app in %q", text)
			}
		}
	}

	// the device's token never reaches the daemon, and a child's token only in its pair
	for _, request := range daemon.seen() {
		if bytes.Contains(request.line, []byte(device.deviceToken)) {
			t.Fatalf("the device's token reached the daemon in %s", request.Method)
		}
		for _, child := range device.minted() {
			if request.Method != sidecar.DaemonMethodPair && bytes.Contains(request.line, []byte(child)) {
				t.Fatalf("a child's token reached the daemon in %s", request.Method)
			}
		}
	}
	// the refused child was removed with the device's token
	removed := 0
	for _, request := range device.server.seen() {
		if request.path == "/network/remove-client" {
			removed += 1
			if request.authorization != "Bearer "+device.deviceToken {
				t.Fatalf("the removal on %q", request.authorization)
			}
		}
	}
	if removed != 1 {
		t.Fatalf("%d removals for one refused pairing", removed)
	}
}

func TestPairKeepsSidecarId(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	// an enrolled daemon whose parent was lost: its identity stands
	daemon.set("unenrolled", "parent_lost", 1)
	omitted := false
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecarControlMethodStatus && daemon.generation == 2 && !omitted {
			omitted = true
			return &sidecarControlStatus{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	remote, backend, events := openTestRemoteSidecar(t, socketPath)
	backend.settings.StatusPollInterval = time.Millisecond
	if err := backend.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lost := events.next(t); lost.State != "unenrolled" || lost.Reason != "parent_lost" || lost.Generation != 1 {
		t.Fatalf("the first event: %+v", lost)
	}
	sidecarId := remote.GetSidecarId()
	if sidecarId == nil || sidecarId.String() != daemon.sidecarId.String() {
		t.Fatalf("the daemon's sidecar_id: %v", sidecarId)
	}

	for generation := int64(2); generation <= 3; generation += 1 {
		callback, results := testSidecarResultCallback()
		go func() {
			value, err := remote.enrollWithDeviceApi(device.ctx, device.api)
			callback.Result(sidecarResultOf(value, err), nil)
		}()
		result := <-results
		if !result.Ok || result.Value != sidecarId.String() {
			t.Fatalf("the pairing at generation %d: %+v", generation, result)
		}
		if got := remote.GetSidecarId(); got == nil || got.Cmp(sidecarId) != 0 {
			t.Fatalf("the sidecar_id after generation %d: %v", generation, got)
		}
		if state, bound := remote.GetState(), backend.generation(); state != "online" || bound != generation {
			t.Fatalf("after the pairing: %s at generation %d", state, bound)
		}
		if generation == 2 {
			if online := events.next(t); online.State != "online" || online.Generation != 2 {
				t.Fatalf("the pairing's event: %+v", online)
			}
		}
	}

	// each mint on the device's token with both marks, each child given to the daemon and to nothing else
	minted := device.minted()
	if paired := daemon.paired(); len(minted) != 2 || len(paired) != 2 || paired[0] != minted[0] || paired[1] != minted[1] {
		t.Fatalf("minted %d, paired %d", len(minted), len(daemon.paired()))
	}
	checkTestRemoteBoundChild(t, device, 2)
	for _, request := range device.server.seen() {
		if request.path == "/network/auth-client" {
			args := &sidecarChildMintArgs{}
			if err := json.Unmarshal(request.body, args); err != nil || !args.AdminRefused || !args.StrictExp {
				t.Fatal("the device did not request both mint marks")
			}
		}
	}
	for _, request := range daemon.seen() {
		// the person signed in to the app that pairs (owner decision 1171)
		if request.UrConfirmed != (request.Method == sidecarControlMethodPair) {
			t.Fatalf("%s went confirmed: %t", request.Method, request.UrConfirmed)
		}
	}
}

func TestRemoteEnrollmentReadsThePairedNetwork(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	requireTestSidecarEnrollment(t, remote, sidecar.SidecarEnrollment{})
	callback, results := testSidecarResultCallback()
	remote.EnrollWithDevice(&testSidecarEnrollmentDevice{api: device.api}, callback)
	select {
	case result := <-results:
		if !result.Ok {
			t.Fatalf("pair: %+v", result)
		}
	case <-device.ctx.Done():
		t.Fatal("the pairing did not answer")
	}
	checkTestRemoteBoundChild(t, device, 1)
	requireTestSidecarEnrollment(t, remote, sidecar.SidecarEnrollment{Enrolled: true, Generation: 1})
	requests := daemon.seen()
	last := requests[len(requests)-1]
	parameters := &sidecarControlNetworkParams{}
	if last.Method != sidecar.DaemonMethodSidecarEnrollment || last.UrConfirmed ||
		json.Unmarshal(last.Params, parameters) != nil || parameters.Network != daemon.networkId.String() {
		t.Fatal("the remote enrollment read did not scope a read-only request to the paired network")
	}
	for _, request := range requests {
		if bytes.Contains(request.line, []byte(device.deviceToken)) {
			t.Fatal("the device's token reached the daemon")
		}
	}
	completed, closed := testSidecarResultCallback()
	remote.CloseWithCallback(completed)
	if result := awaitTestSidecarCloseValue(t, closed); !result.Ok {
		t.Fatalf("remote close: %+v", result)
	}
	requireTestSidecarEnrollment(t, remote, sidecar.SidecarEnrollment{})
	if len(daemon.seen()) != len(requests) {
		t.Fatal("the closed remote handle sent another daemon request")
	}
}

func TestRemoteEnrollmentPinsFollowedNetworkBeforePairing(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 8)
	// A fresh handle follows the first status row. An empty daemon selector would be ambiguous on this instance.
	daemon.statusExtra = map[string]any{"networks": []map[string]any{
		{"network_id": daemon.networkId, "sidecar_id": daemon.sidecarId, "state": "online", "generation": 8},
		{"network_id": sidecar.NewId(), "sidecar_id": sidecar.NewId(), "state": "offline", "generation": 3},
	}}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	requireTestSidecarEnrollment(t, remote, sidecar.SidecarEnrollment{Enrolled: true, Generation: 8})
	requests := daemon.seen()
	if len(requests) != 2 || requests[0].Method != sidecarControlMethodStatus || requests[1].Method != sidecar.DaemonMethodSidecarEnrollment {
		t.Fatal("a fresh handle did not select its network from daemon status")
	}
	parameters := &sidecarControlNetworkParams{}
	if json.Unmarshal(requests[1].Params, parameters) != nil || parameters.Network != daemon.networkId.String() {
		t.Fatal("the enrollment read did not name the network the handle follows")
	}
}

func TestRemoteEnrollmentPreservesMintRefusal(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	device := newTestSessionServer(func(request testSessionRequest) (int, any) {
		return http.StatusOK, &sidecarChildMintResult{Error: &AuthNetworkClientError{Code: "not_preview", Message: "Preview is closed."}}
	})
	ctx, api := newTestApi(t, device)
	api.SetByJwt(dpopTestClientToken(t))
	callback, results := testSidecarResultCallback()
	remote.EnrollWithDevice(&testSidecarEnrollmentDevice{api: api}, callback)
	select {
	case answer := <-results:
		if answer.Ok || answer.Code != "not_preview" || answer.Message != "Preview is closed." {
			t.Fatalf("the remote enrollment answered %+v", answer)
		}
	case <-ctx.Done():
		t.Fatal("the enrollment did not answer")
	}
	if methods := daemon.seenMethods(); !slices.Equal(methods, []string{sidecarControlMethodStatus}) {
		t.Fatal("a refused mint reached the daemon's pairing method")
	}
}

// A login change after the mint must not send that child's lookup to a different parent.
func TestRemotePairReadsBindingWithMintCredential(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	device := newTestBoundRemoteDeviceApi(t, daemon)
	nextToken := credentialTestClientJwt(t, credentialTestOtherNetworkId, "next-login")
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecar.DaemonMethodPair {
			device.api.SetByJwt(nextToken)
		}
		return nil, nil, false
	}
	daemon.start()
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	value, err := remote.enrollWithDeviceApi(device.ctx, device.api)
	checkTestRemoteBoundChild(t, device, 1)
	if err != nil || value != daemon.sidecarId.String() || device.api.GetByJwt() != nextToken {
		t.Fatal("pairing did not preserve the minted child's binding and the new login")
	}
}

// A pair can commit before status publishes the selected network's new client generation and identity.
func TestRemotePairWaitsForPublishedIdentity(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 1)
	pairedNetworkId, err := sidecar.ParseId(credentialTestNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	pairedSidecarId := sidecar.NewId()
	previous := sidecarControlNetworkStatus{
		NetworkId: newId([16]byte(daemon.networkId)), SidecarId: newId([16]byte(daemon.sidecarId)),
		State: "online", Generation: 2,
	}
	paired := sidecarControlNetworkStatus{
		NetworkId: newId([16]byte(pairedNetworkId)), SidecarId: newId([16]byte(pairedSidecarId)),
		State: "online", Generation: 2,
	}
	statusReadCount := 0
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodPair:
			params := &sidecar.DaemonPairParams{}
			if json.Unmarshal(request.Params, params) != nil || params.ChildJwt == "" {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "missing fixture child"}, true
			}
			daemon.pairedJwts = append(daemon.pairedJwts, params.ChildJwt)
			daemon.networkId, daemon.sidecarId, daemon.generation = pairedNetworkId, pairedSidecarId, paired.Generation
			return &sidecar.DaemonPairReply{NetworkId: pairedNetworkId, Generation: paired.Generation}, nil, true
		case sidecarControlMethodStatus:
			if len(daemon.pairedJwts) == 0 {
				return nil, nil, false
			}
			statusReadCount++
			row := paired
			switch statusReadCount {
			case 1:
				row.Generation = 1
			case 2:
				return &sidecarControlStatus{Networks: []sidecarControlNetworkStatus{previous}}, nil, true
			case 3:
				row.SidecarId = nil
			case 4:
				row.SidecarId = previous.SidecarId
			}
			return &sidecarControlStatus{Networks: []sidecarControlNetworkStatus{previous, row}}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	backend.settings.StatusPollInterval = time.Millisecond

	value, err := remote.enrollWithDeviceApi(device.ctx, device.api)
	if err != nil || value != pairedSidecarId.String() {
		t.Fatalf("pairing did not wait for the selected identity: %v", err)
	}
	if got := remote.GetSidecarId(); got == nil || got.Cmp(paired.SidecarId) != 0 || backend.generation() != paired.Generation {
		t.Fatal("the returned pairing is not the adopted status of the selected network")
	}
	daemon.stateLock.Lock()
	reads := statusReadCount
	daemon.stateLock.Unlock()
	if reads != 5 {
		t.Fatalf("read %d post-pair statuses, want the five scripted readiness states", reads)
	}
	if minted, passed := device.minted(), daemon.paired(); len(minted) != 1 || len(passed) != 1 || minted[0] != passed[0] {
		t.Fatal("the SDK minted or paired another child while waiting for status")
	}
	checkTestRemoteBoundChild(t, device, 1)
}

// Checks one exact authenticated binding read for each mint, without retries or removals.
func checkTestRemoteBoundChild(t *testing.T, device *testRemoteDeviceApi, count int) {
	t.Helper()
	minted := device.minted()
	requests := device.server.seen()
	if len(minted) != count || len(requests) != 2*count {
		t.Fatalf("got %d mints and %d API calls, want %d mints followed by their binding reads", len(minted), len(requests), count)
	}
	for i, child := range minted {
		childId, err := parseByJwtClientId(child)
		if err != nil {
			t.Fatal("the fixture minted no client ID")
		}
		mint, lookup := requests[2*i], requests[2*i+1]
		if mint.path != "/network/auth-client" || mint.method != http.MethodPost ||
			lookup.path != "/sidecar/identity" || lookup.method != http.MethodGet ||
			lookup.query != "client_id="+childId.String() ||
			mint.authorization != "Bearer "+device.deviceToken || lookup.authorization != mint.authorization {
			t.Fatal("expected a mint and an exact binding read with the same parent device credential")
		}
	}
}

// A local control call can hold the shared session after Pair. Readiness can still be canceled and recovered.
func TestRemotePairReadinessCancellationKeepsCommittedChild(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	controlHeld := make(chan struct{})
	connected := make(chan struct{}, 2)
	daemon.onConnect = func() { connected <- struct{}{} }
	releaseControl := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseControl) }) }
	defer release()
	const ordinaryControl = "fixture.control"
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == ordinaryControl {
			close(controlHeld)
			<-releaseControl
			return struct{}{}, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	observeCtx, stopObserving := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer stopObserving()
	bindingRequested := make(chan struct{})
	allowBindingReply := make(chan struct{})
	device.getBinding = func(clientId sidecar.Id) *sidecar.SidecarIdentityBinding {
		binding := daemon.bindingOfChild(clientId)
		close(bindingRequested)
		select {
		case <-allowBindingReply:
			return binding
		case <-observeCtx.Done():
			return nil
		}
	}
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	ctx, cancel := context.WithCancel(device.ctx)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := remote.enrollWithDeviceApi(ctx, device.api)
		result <- err
	}()
	select {
	case <-bindingRequested:
	case <-observeCtx.Done():
		t.Fatal("the accepted pairing did not request its signed binding")
	}
	<-connected // the original session made the accepted Pair
	controlResult := make(chan error, 1)
	go func() {
		controlResult <- backend.call(observeCtx, ordinaryControl, nil, false, &struct{}{})
	}()
	select {
	case <-controlHeld:
		close(allowBindingReply)
	case <-observeCtx.Done():
		t.Fatal("the unrelated control call never held the original channel")
	}
	select {
	case <-connected:
		// The fixture accepted the second session but cannot reply to hello while it holds the first.
		cancel()
	case <-observeCtx.Done():
		t.Fatal("readiness waited for the unrelated control call to release the original channel")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected a canceled readiness wait: %v", err)
		}
	case <-observeCtx.Done():
		t.Fatal("readiness did not return after cancellation with the original channel still held")
	}
	release()
	select {
	case err := <-controlResult:
		if err != nil {
			t.Fatalf("the unrelated control call failed: %v", err)
		}
	case <-observeCtx.Done():
		t.Fatal("the unrelated control call did not return after release")
	}
	if err := backend.refresh(observeCtx); err != nil {
		t.Fatalf("read the committed binding on the same remote after cancellation: %v", err)
	}
	if got := remote.GetSidecarId(); got == nil || got.String() != daemon.sidecarId.String() ||
		backend.network() != daemon.networkId.String() || backend.generation() != 1 {
		t.Fatal("read-only recovery did not observe the same committed binding")
	}
	checkTestRemoteBoundChild(t, device, 1)
	if len(daemon.paired()) != 1 {
		t.Fatal("canceling readiness paired another child")
	}
}

// A superseded pairing must leave the current network's adopted state intact.
func TestRemotePairReadinessPreservesNewerSelection(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	firstNetwork, firstIdentity := daemon.networkId, daemon.sidecarId
	secondNetwork, secondIdentity := sidecar.NewId(), sidecar.NewId()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodPair || len(daemon.pairedJwts) == 0 {
			return nil, nil, false
		}
		daemon.networkId, daemon.sidecarId, daemon.generation = secondNetwork, secondIdentity, 0
		return nil, nil, false
	}
	daemon.start()
	firstDevice := newTestBoundRemoteDeviceApi(t, daemon)
	secondDevice := newTestBoundRemoteDeviceApi(t, daemon)
	firstBindingRead := make(chan struct{})
	replyToFirst := make(chan struct{})
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	firstDevice.getBinding = func(clientId sidecar.Id) *sidecar.SidecarIdentityBinding {
		binding := daemon.bindingOfChild(clientId)
		close(firstBindingRead)
		select {
		case <-replyToFirst:
			return binding
		case <-ctx.Done():
			return nil
		}
	}
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	firstResult := make(chan error, 1)
	go func() {
		_, err := remote.enrollWithDeviceApi(ctx, firstDevice.api)
		firstResult <- err
	}()
	select {
	case <-firstBindingRead:
	case <-ctx.Done():
		t.Fatal("the first pairing did not start its authenticated binding read")
	}
	value, err := remote.enrollWithDeviceApi(ctx, secondDevice.api)
	if err != nil || value != secondIdentity.String() {
		t.Fatalf("the second pairing did not adopt its committed identity: %v", err)
	}
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecarControlMethodStatus {
			return nil, nil, false
		}
		return &sidecarControlStatus{Networks: []sidecarControlNetworkStatus{{
			NetworkId: newId([16]byte(firstNetwork)), SidecarId: newId([16]byte(firstIdentity)),
			State: "online", Generation: 1,
		}}}, nil, true
	}
	daemon.stateLock.Unlock()
	close(replyToFirst)
	select {
	case err := <-firstResult:
		if !errors.Is(err, errSidecarRemotePairSuperseded) {
			t.Fatalf("the superseded pairing should report its changed selection: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the superseded pairing did not return")
	}
	if got := remote.GetSidecarId(); got == nil || got.String() != secondIdentity.String() ||
		backend.network() != secondNetwork.String() || backend.generation() != 1 {
		t.Fatal("the superseded pairing changed the current network's status")
	}
	checkTestRemoteBoundChild(t, firstDevice, 1)
	checkTestRemoteBoundChild(t, secondDevice, 1)
	if len(daemon.paired()) != 2 {
		t.Fatal("readiness retried an already accepted Pair")
	}
}

func TestPairRefusesAChildWithoutMarks(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	device := newTestRemoteDeviceApi(t, map[string]bool{"strict_exp": true})
	remote, _, _ := openTestRemoteSidecar(t, socketPath)

	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); !errors.Is(err, errSidecarRemoteChildMarks) {
		t.Fatalf("a child without admin_refused: %v", err)
	}
	if paired := daemon.paired(); len(paired) != 0 {
		t.Fatal("a child without admin_refused reached the daemon")
	}
	if paths := device.seenPaths(); len(paths) != 2 || paths[1] != "/network/remove-client" {
		t.Fatalf("the unkept child was not removed: %v", paths)
	}

	// The daemon can also know its API reply was lost. Its sealed recovery owns the child.
	pending := newTestRemoteDeviceApi(t, testRemoteBothMarks)
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodPair {
			return nil, nil, false
		}
		return nil, &sidecar.DaemonRpcError{Code: -32000, Message: sidecar.ErrSidecarBindingPending.Error()}, true
	}
	daemon.stateLock.Unlock()
	if _, err := remote.enrollWithDeviceApi(pending.ctx, pending.api); err == nil || len(pending.seenPaths()) != 1 {
		t.Fatal("the SDK discarded the daemon's outstanding pairing")
	}

	// a pairing whose session dies before its answer may have bound the child, so the child is left
	lost := newTestRemoteDeviceApi(t, testRemoteBothMarks)
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodPair {
			return nil, nil, false
		}
		for _, conn := range daemon.conns {
			conn.Close()
		}
		return nil, nil, true
	}
	daemon.stateLock.Unlock()
	if _, err := remote.enrollWithDeviceApi(lost.ctx, lost.api); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a pairing whose session died: %v", err)
	}
	if paths := lost.seenPaths(); len(paths) != 1 || paths[0] != "/network/auth-client" {
		t.Fatalf("a child of unknown outcome was removed: %v", paths)
	}
	if state := remote.GetState(); state != "offline" {
		t.Fatalf("the state after the session died: %s", state)
	}

	// no device token: nothing is minted
	device.api.SetByJwt("")
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); err == nil || len(device.seenPaths()) != 2 {
		t.Fatalf("a pairing without a device token: %v", err)
	}
}

func TestNoDaemonIsOffline(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	device := newTestRemoteDeviceApi(t, testRemoteBothMarks)
	remote, backend, events := openTestRemoteSidecar(t, socketPath)

	if state, reason := remote.GetState(), remote.GetStateReason(); state != "offline" || reason != "" {
		t.Fatalf("with no daemon: %s %s", state, reason)
	}
	if err := backend.refresh(context.Background()); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a status read with no daemon: %v", err)
	}
	if remote.GetSidecarId() != nil || remote.Core() != nil {
		t.Fatal("a remote sidecar with no daemon holds an identity or a core")
	}
	// a pairing mints nothing while no daemon answers, so no client is left behind
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a pairing with no daemon: %v", err)
	}
	if paths := device.seenPaths(); len(paths) != 0 {
		t.Fatalf("the device's api saw %v", paths)
	}
	// nothing was started: no socket, and nothing else in its directory
	entries, err := os.ReadDir(filepath.Dir(socketPath))
	if err != nil || len(entries) != 0 {
		t.Fatalf("the socket's directory holds %d entries (%v)", len(entries), err)
	}

	// a daemon that starts is found at the next read, and one that goes reads offline again
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 4)
	daemon.start()
	if err := backend.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if online := events.next(t); online.Kind != "state" || online.State != "online" || online.Generation != 4 {
		t.Fatalf("the daemon's first event: %+v", online)
	}
	daemon.stop()
	if err := backend.refresh(context.Background()); !errors.Is(err, errSidecarRemoteOffline) {
		t.Fatalf("a status read after the daemon went: %v", err)
	}
	if offline := events.next(t); offline.State != "offline" || offline.Generation != 4 {
		t.Fatalf("the event after the daemon went: %+v", offline)
	}
	if state, sidecarId := remote.GetState(), remote.GetSidecarId(); state != "offline" || sidecarId == nil {
		t.Fatalf("after the daemon went: %s, sidecar_id %v", state, sidecarId)
	}
}

// A daemon of another version refuses the hello, and the Sidecar reads offline.
func TestRemoteVersionSkewIsOffline(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	remote, err := newSidecarRemote(context.Background(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial:         sidecarDaemonSocketDial(socketPath, "another-version"),
		noStatusPoll: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "remote", remote)
	err = remote.remote.refresh(context.Background())
	var refusal *sidecar.DaemonHelloRefusal
	if !errors.Is(err, errSidecarRemoteOffline) || !errors.As(err, &refusal) || refusal.Code != sidecar.DaemonHelloErrorVersionSkew {
		t.Fatalf("another version's hello: %v", err)
	}
	if state := remote.GetState(); state != "offline" || len(daemon.seen()) != 0 {
		t.Fatalf("after a refused hello: %s, %d requests", state, len(daemon.seen()))
	}
}

func TestStaleEventDroppedAcrossRepair(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 1)
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	remote, backend, events := openTestRemoteSidecar(t, socketPath)
	if err := backend.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if first := events.next(t); first.State != "online" || first.Generation != 1 {
		t.Fatalf("the first event: %+v", first)
	}

	// the status read is in flight when the re-pair binds generation 2: the daemon answers it late, with the old
	// generation's end
	stale := &sidecarControlStatus{Networks: []sidecarControlNetworkStatus{{
		NetworkId:  newId([16]byte(daemon.networkId)),
		SidecarId:  newId([16]byte(daemon.sidecarId)),
		State:      "unenrolled",
		Reason:     "parent_lost",
		Generation: 1,
	}}}
	beforePair := backend.revision()
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); err != nil {
		t.Fatal(err)
	}
	if paired := events.next(t); paired.State != "online" || paired.Generation != 2 {
		t.Fatalf("the re-pair's event: %+v", paired)
	}
	backend.applyStatusAt(stale, false, false, beforePair)
	if state, reason := remote.GetState(), remote.GetStateReason(); state != "online" || reason != "" || backend.generation() != 2 {
		t.Fatalf("a stale status ended the new pairing: %s %s at %d", state, reason, backend.generation())
	}

	// the same end at the new generation is taken, and it is the next event: the stale one raised none
	daemon.set("unenrolled", "parent_lost", 2)
	if err := backend.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if lost := events.next(t); lost.State != "unenrolled" || lost.Reason != "parent_lost" || lost.Generation != 2 {
		t.Fatalf("the event after the stale status: %+v", lost)
	}
	// a logout event of the old generation released late is dropped by the dispatch too
	remote.events.offer(sidecar.SidecarEvent{Kind: sidecar.SidecarEventState, Generation: 1, State: sidecar.SidecarStateRevoked})
	daemon.set("locked", "", 2)
	if err := backend.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if locked := events.next(t); locked.State != "locked" || locked.Generation != 2 {
		t.Fatalf("an old generation's event was delivered: %+v", locked)
	}
	if got := remote.GetSidecarId(); got == nil || got.String() != daemon.sidecarId.String() {
		t.Fatalf("the sidecar_id across the re-pair: %v", got)
	}
}

// §22.5's §18 row on the remote backend: the daemon's core decides a revocation, and the app reads revoked only with
// the reason a verified SidecarRevoke carries. A forged core revocation, which the core answers unenrolled(refused),
// reads so here, and revoked under any other reason is not taken as revoked.
func TestRemoteForgedRevocationReadsUnenrolled(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 3)
	daemon.start()
	remote, backend, events := openTestRemoteSidecar(t, socketPath)
	read := func() *SidecarEvent {
		t.Helper()
		if err := backend.refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		return events.next(t)
	}
	if online := read(); online.State != "online" {
		t.Fatalf("the first event: %+v", online)
	}

	// the core found no SidecarRevoke behind the hint
	daemon.set("unenrolled", "refused", 3)
	if forged := read(); forged.State != "unenrolled" || forged.Reason != "refused" || remote.GetState() != "unenrolled" || remote.GetStateReason() != "refused" {
		t.Fatalf("a forged revocation: %+v", forged)
	}
	daemon.set("online", "", 3)
	read()
	// revoked with no verified reason is never revoked here
	for _, reason := range []string{"", "refused", "expired"} {
		daemon.set("revoked", reason, 3)
		if err := backend.refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		if state, stateReason := remote.GetState(), remote.GetStateReason(); state != "unenrolled" || stateReason != "refused" {
			t.Fatalf("revoked(%s) read %s %s", reason, state, stateReason)
		}
	}
	if unsigned := events.next(t); unsigned.State != "unenrolled" || unsigned.Reason != "refused" {
		t.Fatalf("the unsigned revocation's event: %+v", unsigned)
	}
	// a SidecarRevoke the core verified
	daemon.set("revoked", "signed", 3)
	if signed := read(); signed.State != "revoked" || signed.Reason != "signed" || remote.GetState() != "revoked" || remote.GetStateReason() != "signed" {
		t.Fatalf("a signed revocation: %+v", signed)
	}
	// the identity stands either way
	if got := remote.GetSidecarId(); got == nil || got.String() != daemon.sidecarId.String() {
		t.Fatalf("the sidecar_id after a revocation: %v", got)
	}
	// a state this sdk does not know reads offline
	daemon.set("a-later-state", "", 3)
	if unknown := read(); unknown.State != "offline" {
		t.Fatalf("an unknown state: %+v", unknown)
	}
}

func TestRemoteForwardingRelay(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.start()
	device := newTestBoundRemoteDeviceApi(t, daemon)
	remote, _, _ := openTestRemoteSidecar(t, socketPath)
	if _, err := remote.enrollWithDeviceApi(device.ctx, device.api); err != nil {
		t.Fatal(err)
	}

	keys := &bridge.ForwardingKeys{
		KeySetId:             bytes.Repeat([]byte{1}, 16),
		ForwardPublicKey:     bytes.Repeat([]byte{2}, bridge.SigningPublicKeySize),
		ReaderXwingPublicKey: bytes.Repeat([]byte{3}, 1216),
		ClientPublicKey:      bytes.Repeat([]byte{4}, 32),
		HostClientId:         bytes.Repeat([]byte{5}, 16),
		HostClientPublicKey:  bytes.Repeat([]byte{6}, 32),
	}
	handOff := &bridge.ForwardingHandOff{KeySetId: keys.KeySetId, ForwardClientId: bytes.Repeat([]byte{7}, 16), ForwardClientJwt: "a-forwarding-token", StrictExpMs: 42}
	pin := &bridge.AuthPin{}
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecar.DaemonMethodForwardingSetup:
			params := &sidecar.DaemonForwardingSetupParams{}
			if err := json.Unmarshal(request.Params, params); err != nil {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "params"}, true
			}
			if params.ConfirmAfterRevocation && !request.UrConfirmed {
				return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "needs the person's confirmation"}, true
			}
			encoded, _ := proto.Marshal(handOff)
			return &sidecar.DaemonForwardingSetupReply{HandOff: encoded}, nil, true
		case sidecar.DaemonMethodForwardingWitness:
			encoded, _ := proto.Marshal(pin)
			return &sidecar.DaemonForwardingWitnessReply{Pin: encoded, Witnessed: true, SetupDue: "foreign_revocation", NameZones: []string{"a7q2m9x4k1.zone.example"}}, nil, true
		}
		return nil, nil, false
	}
	daemon.stateLock.Unlock()

	got, err := remote.relayForwardingSetup(context.Background(), keys, false)
	if err != nil || !proto.Equal(got, handOff) {
		t.Fatalf("the hand-off: %v (%v)", got, err)
	}
	witness, err := remote.relayForwardingWitness(context.Background())
	if err != nil || !witness.Witnessed || witness.Fork || witness.SetupDue != "foreign_revocation" || !proto.Equal(witness.Pin, pin) ||
		!slices.Equal(witness.NameZones, []string{"a7q2m9x4k1.zone.example"}) {
		t.Fatalf("the witness: %+v (%v)", witness, err)
	}
	if _, err := remote.relayForwardingSetup(context.Background(), keys, true); err != nil {
		t.Fatalf("a confirmed setup after a revocation: %v", err)
	}

	setups := []testRemoteDaemonRequest{}
	for _, request := range daemon.seen() {
		switch request.Method {
		case sidecar.DaemonMethodForwardingSetup:
			setups = append(setups, request)
		case sidecar.DaemonMethodForwardingWitness:
			params := &sidecar.DaemonForwardingWitnessParams{}
			if err := json.Unmarshal(request.Params, params); err != nil || params.Network != daemon.networkId.String() || request.UrConfirmed {
				t.Fatalf("the witness call: %s", request.line)
			}
		}
	}
	if len(setups) != 2 || setups[0].UrConfirmed || !setups[1].UrConfirmed {
		t.Fatalf("%d setup calls, confirmed out of place", len(setups))
	}
	for i, request := range setups {
		params := &sidecar.DaemonForwardingSetupParams{}
		if err := json.Unmarshal(request.Params, params); err != nil {
			t.Fatal(err)
		}
		// what crossed is the component's ForwardingKeys and nothing more: public halves, for the paired network
		sent := &bridge.ForwardingKeys{}
		if err := proto.Unmarshal(params.Keys, sent); err != nil || !proto.Equal(sent, keys) {
			t.Fatalf("setup %d carried other keys (%v)", i, err)
		}
		if params.Network != daemon.networkId.String() || params.ConfirmAfterRevocation != (i == 1) {
			t.Fatalf("setup %d: network %s, confirm %t", i, params.Network, params.ConfirmAfterRevocation)
		}
		extra := map[string]json.RawMessage{}
		if err := json.Unmarshal(request.Params, &extra); err != nil {
			t.Fatal(err)
		}
		delete(extra, "network")
		delete(extra, "keys")
		delete(extra, "confirm_after_revocation")
		if len(extra) != 0 {
			t.Fatalf("setup %d carried more than the keys: %v", i, extra)
		}
	}

	// a hand-off that does not read names nothing of its bytes
	daemon.stateLock.Lock()
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method != sidecar.DaemonMethodForwardingSetup {
			return nil, nil, false
		}
		return &sidecar.DaemonForwardingSetupReply{HandOff: []byte("a-forwarding-token\xff")}, nil, true
	}
	daemon.stateLock.Unlock()
	if _, err := remote.relayForwardingSetup(context.Background(), keys, false); err == nil || strings.Contains(err.Error(), "a-forwarding-token") {
		t.Fatalf("a hand-off that does not read: %v", err)
	}

	// the local backend sets forwarding up itself
	local := &Sidecar{}
	if _, err := local.relayForwardingSetup(context.Background(), keys, false); !errors.Is(err, errSidecarNotRemote) {
		t.Fatalf("a relay on no remote backend: %v", err)
	}
}

// The names and shapes this sdk spells for the js leg are the daemon's own.
func TestRemoteWireMatchesTheDaemon(t *testing.T) {
	names := map[string]string{
		sidecarControlMethodPair:                sidecar.DaemonMethodPair,
		sidecarControlPairRefusedOtherMember:    sidecar.SidecarApiCodeOtherMember,
		sidecarControlPairRefusedTeamUnpaid:     sidecar.SidecarApiCodeTeamUnpaid,
		sidecarControlMethodEnrollment:          sidecar.DaemonMethodSidecarEnrollment,
		sidecarControlMethodForwardingSetup:     sidecar.DaemonMethodForwardingSetup,
		sidecarControlMethodForwardingWitness:   sidecar.DaemonMethodForwardingWitness,
		sidecarControlMethodForwardingCommunity: sidecar.DaemonMethodForwardingCommunity,
		sidecarControlMethodForwardingChanges:   sidecar.DaemonMethodForwardingChanges,
		sidecarControlMethodHumanPending:        sidecar.HumanInputsMethodPending,
		sidecarControlMethodHumanSubmit:         sidecar.HumanInputsMethodSubmit,
		sidecarControlMethodHumanDecline:        sidecar.HumanInputsMethodDecline,
		sidecarControlHumanUnverified:           sidecar.HumanInputUnverified,
		sidecarControlMethodEvents:              sidecar.DaemonMethodEvents,
		sidecarControlEventKindState:            string(sidecar.SidecarEventState),
		sidecarControlEventKindNetworkStart:     string(sidecar.SidecarEventNetworkStart),
		sidecarControlEventKindOnlyDevice:       string(sidecar.SidecarEventOnlyDevice),
		sidecarRemoteStateLocked:                string(sidecar.SidecarStateLocked),
		sidecarRemoteStateUnenrolled:            string(sidecar.SidecarStateUnenrolled),
		sidecarRemoteStateOffline:               string(sidecar.SidecarStateOffline),
		sidecarRemoteStateOnline:                string(sidecar.SidecarStateOnline),
		sidecarRemoteStateRevoked:               string(sidecar.SidecarStateRevoked),
		sidecarRemoteReasonSigned:               string(sidecar.SidecarReasonSigned),
		sidecarRemoteReasonRefused:              string(sidecar.SidecarReasonRefused),
	}
	for own, daemons := range names {
		if own != daemons {
			t.Errorf("%q is the daemon's %q", own, daemons)
		}
	}
	// the daemon's codes the sdk reads by number, which phones' builds take from here since the root's carry
	// !ios && !android
	for _, code := range []struct {
		name    string
		own     int
		daemons int
	}{
		{"confirmation", sidecarControlCodeConfirmationRequired, sidecar.DaemonRpcConfirmationRequired},
		{"timeout", sidecarControlCodeTimeout, sidecar.DaemonRpcTimeout},
		{"failed precondition", sidecarControlCodeFailedPrecondition, sidecar.DaemonRpcFailedPrecondition},
	} {
		if code.own != code.daemons {
			t.Errorf("the %s code %d is the daemon's %d", code.name, code.own, code.daemons)
		}
	}
	// each message through the other side's type and back, losing nothing
	crossings := []struct {
		name    string
		own     any
		daemons any
		back    any
	}{
		{"pair params", &sidecarControlPairParams{ChildJwt: "a-child"}, &sidecar.DaemonPairParams{}, &sidecarControlPairParams{}},
		{"pair reply", &sidecarControlPairReply{NetworkId: NewId(), Generation: 7}, &sidecar.DaemonPairReply{}, &sidecarControlPairReply{}},
		{"pair refusal", &sidecarControlPairRefusal{Refused: sidecarControlPairRefusedOtherMember}, &sidecar.DaemonPairRefusal{}, &sidecarControlPairRefusal{}},
		{"setup params", &sidecarControlForwardingSetupParams{Network: "a-network", Keys: []byte{1, 2}, ConfirmAfterRevocation: true}, &sidecar.DaemonForwardingSetupParams{}, &sidecarControlForwardingSetupParams{}},
		{"setup reply", &sidecarControlForwardingSetupReply{HandOff: []byte{3}}, &sidecar.DaemonForwardingSetupReply{}, &sidecarControlForwardingSetupReply{}},
		{"witness params", &sidecarControlNetworkParams{Network: "a-network"}, &sidecar.DaemonForwardingWitnessParams{}, &sidecarControlNetworkParams{}},
		{"community params", &sidecarControlForwardingCommunityParams{Network: "a-network", Run: "a-run", Standing: &sidecarControlForwardingCommunityStanding{Community: true,
			Hosted: true, Tip: []byte{5}, Heads: [][]byte{{6}}, Wanted: []byte{7}, NewestGeneration: 8, PageByteCount: 9}, Refusal: "why"}, &sidecar.DaemonForwardingCommunityParams{}, &sidecarControlForwardingCommunityParams{}},
		{"community reply", &sidecarControlForwardingCommunityReply{Run: "a-run", Page: &sidecarControlForwardingCommunityPage{GenesisSha256: []byte{8}, SignedGenesis: []byte{1}, Entries: [][]byte{{2}},
			Rows: [][]byte{{3}}, Heads: [][]byte{{4}}, Gkm: [][]byte{{5}}, GkmGroup: []byte{6}, Paired: [][]byte{{7}}}, Incomplete: []string{"log"}, Cause: "why"}, &sidecar.DaemonForwardingCommunityReply{}, &sidecarControlForwardingCommunityReply{}},
		{"changes params", &sidecarControlForwardingChangesParams{Network: "a-network", After: 3}, &sidecar.DaemonForwardingChangesParams{}, &sidecarControlForwardingChangesParams{}},
		{"changes reply", &sidecarControlForwardingChangesReply{Change: 4}, &sidecar.DaemonForwardingChangesReply{}, &sidecarControlForwardingChangesReply{}},
		{"events params", &sidecarControlEventsParams{After: "a-cursor", WaitMs: 20000}, &sidecar.DaemonEventsParams{}, &sidecarControlEventsParams{}},
		{"events reply", &sidecarControlEventsReply{Events: []*sidecarControlEvent{testFullControlEvent(t)}, Cursor: "a-cursor", Gap: true}, &sidecar.DaemonEventsReply{}, &sidecarControlEventsReply{}},
		{"witness reply", &sidecarControlForwardingWitnessReply{Pin: []byte{4}, Witnessed: true, Fork: true, Refused: []byte{5}, SetupDue: "due"}, &sidecar.DaemonForwardingWitnessReply{}, &sidecarControlForwardingWitnessReply{}},
	}
	for _, crossing := range crossings {
		first, err := json.Marshal(crossing.own)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(first))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(crossing.daemons); err != nil {
			t.Errorf("%s: the daemon's type does not take it: %v", crossing.name, err)
			continue
		}
		second, err := json.Marshal(crossing.daemons)
		if err != nil {
			t.Fatal(err)
		}
		decoder = json.NewDecoder(bytes.NewReader(second))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(crossing.back); err != nil {
			t.Errorf("%s: this sdk's type does not take the daemon's: %v", crossing.name, err)
			continue
		}
		third, err := json.Marshal(crossing.back)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, third) {
			t.Errorf("%s changed across the daemon's type: %s to %s", crossing.name, first, third)
		}
	}
}

func TestRemoteSettingsAndClose(t *testing.T) {
	// no wrapper is bound over the daemon yet: a named component refuses rather than open without it
	for _, name := range sidecarComponentNames {
		settings := DefaultSidecarSettings()
		settings.Components.Add(name)
		if _, err := newSidecarRemote(context.Background(), nil, settings, &sidecarRemoteOptions{noStatusPoll: true}); err == nil {
			t.Fatalf("a remote sidecar opened with %s", name)
		}
	}
	relative := DefaultSidecarSettings()
	relative.DaemonSocketDir = "a/relative/dir"
	if _, err := newSidecarRemote(context.Background(), nil, relative, &sidecarRemoteOptions{noStatusPoll: true}); err == nil {
		t.Fatal("a relative DaemonSocketDir was taken")
	}
	if _, err := newSidecarRemote(context.Background(), nil, nil, &sidecarRemoteOptions{}); err == nil {
		t.Fatal("a remote sidecar opened with no settings")
	}
	// a sandboxed app's container holds the instance's short-named socket
	grouped := DefaultSidecarSettings()
	grouped.DaemonSocketDir = "/synthetic/Group Containers/group"
	if path, err := sidecarDaemonSocketPath(grouped); err != nil || path != "/synthetic/Group Containers/group/ur" {
		t.Fatalf("the default instance's app-group socket: %s (%v)", path, err)
	}
	grouped.Instance = "work"
	if path, err := sidecarDaemonSocketPath(grouped); err != nil || path != filepath.Join(grouped.DaemonSocketDir, sidecar.DaemonAppGroupSocketName("work")) {
		t.Fatalf("another instance's app-group socket: %s (%v)", path, err)
	}
	own, err := sidecar.DaemonSocketPath("default")
	if err != nil {
		t.Fatal(err)
	}
	if path, err := sidecarDaemonSocketPath(DefaultSidecarSettings()); err != nil || path != own {
		t.Fatalf("the instance's own socket: %s (%v)", path, err)
	}

	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 1)
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	if err := backend.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	// no wrapper reaches the daemon's engines yet, and no core runs here
	if remote.GetEvs() != nil || remote.GetSockets() != nil || remote.Core() != nil {
		t.Fatal("a remote sidecar answered a wrapper or a core")
	}
	ctx, cancel := context.WithTimeout(context.Background(), testSidecarTimeout)
	defer cancel()
	if err := remote.CloseAndWait(ctx); err != nil {
		t.Fatal(err)
	}
	remote.Close()
	if err := backend.refresh(context.Background()); !errors.Is(err, errSidecarRemoteClosed) {
		t.Fatalf("a status read after Close: %v", err)
	}
	if err := backend.call(context.Background(), "status", nil, false, nil); !errors.Is(err, errSidecarRemoteClosed) {
		t.Fatalf("a call after Close: %v", err)
	}
	// the session ended at the daemon's end too
	daemon.stop()
	if methods := daemon.seenMethods(); len(methods) != 1 {
		t.Fatalf("the daemon saw %v", methods)
	}
}

// The poll reads the daemon's status on its own, once started.
func TestRemoteStatusPoll(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.set("online", "", 1)
	daemon.start()
	remoteSettings := defaultSidecarRemoteSettings()
	remoteSettings.StatusPollInterval = time.Millisecond
	remote, err := newSidecarRemote(context.Background(), nil, DefaultSidecarSettings(), &sidecarRemoteOptions{
		dial:           sidecarDaemonSocketDial(socketPath, testRemoteDaemonVersion),
		remoteSettings: remoteSettings,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer testingCloseAndJoin(t, "remote", remote)
	events := &testRemoteEvents{events: make(chan *SidecarEvent, 64)}
	remote.AddEventListener(events)
	// a listener added after the first read hears the next change instead
	daemon.set("locked", "", 1)
	for {
		if event := events.next(t); event.State == "locked" {
			break
		}
	}
	if state := remote.GetState(); state != "locked" {
		t.Fatalf("the polled state: %s", state)
	}
}

// The js leg repeats the bound types the other legs declare beside code that links the sidecar root
// (sidecar_types_js.go): each must be the other legs' own, so an app sees one Sidecar surface on every leg.
func TestJsBoundTypesMatch(t *testing.T) {
	js := testSidecarDeclarations(t, "sidecar_types_js.go")
	native := testSidecarDeclarations(t, "sidecar_types.go", "sidecar_keystore.go", "sidecar_events.go")
	for _, name := range []string{
		"SidecarSettings", "DefaultSidecarSettings", "SidecarResult", "SidecarResultCallback", "SidecarKeyStore", "SidecarSecret",
		"SidecarPresenceSigner", "SidecarEvent", "SidecarErasure", "SidecarEventListener", "sidecarComponentNames",
		"SidecarComponentEvs", "SidecarKeyStoreOk", "SidecarSecretPresent",
	} {
		if _, ok := js[name]; !ok {
			t.Errorf("the js leg declares no %s", name)
		}
	}
	for name, declaration := range js {
		if other, ok := native[name]; !ok || other != declaration {
			t.Errorf("the js leg's %s is not the other legs':\n%s\n%s", name, declaration, other)
		}
	}
}

// Reopening the SDK handle of an enrolled daemon learns its network from
// status. Its explicit pairing field stays empty.
func TestSidecarTeamMemberBoundFollowsReopenedDaemonNetwork(t *testing.T) {
	socketPath := testRemoteSocketPath(t)
	daemon := newTestRemoteDaemon(t, socketPath)
	daemon.networkId = teamTestSidecarId(t, credentialTestNetworkId)
	daemon.set("online", "", 1)
	daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		switch request.Method {
		case sidecarControlMethodMembersInviter:
			inviter := teamTestInviter()
			return &sidecarControlMembersInviterReply{GenesisSha256: inviter.GenesisSha256, PinVersion: inviter.Pin.GetVersion(),
				PinChain: inviter.Pin.GetChain(), SidecarId: inviter.SidecarId, IdentityPublicKey: inviter.IdentityPublicKey}, nil, true
		case sidecarControlMethodMembersInviteKeep:
			return nil, nil, true
		}
		return nil, nil, false
	}
	daemon.start()
	remote, backend, _ := openTestRemoteSidecar(t, socketPath)
	core := func() sidecarTeamCore {
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		return sidecarTeamCoreOfWithLock(remote)
	}()
	team := newTestTeam(t, core)
	api := newApi(t.Context(), nil, teamMemberTestApiUrl)
	t.Cleanup(api.Close)
	api.SetByJwt(teamTestNetworkJwt(t, credentialTestNetworkId, teamTestMemberId))
	team.SetApi(api)
	requestCount := 0
	actions := teamMemberTestActions(t)
	setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
		t.Error("the reopened team reached transport before learning its network")
		return []byte("{}"), nil
	})
	for _, action := range actions {
		if answer := action.call(t, team, teamTestMemberId); answer.Ok || answer.Code != sidecarTeamCodeWrongNetwork {
			t.Fatal("the reopened team used an unknown network")
		}
	}
	if err := backend.refresh(t.Context()); err != nil || backend.network() != "" {
		t.Fatal("reopening did not learn the network independently of pairing")
	}
	for _, action := range actions {
		setTeamMemberTestTransport(api, func(string, string, []byte, string) ([]byte, error) {
			requestCount++
			return []byte(action.response), nil
		})
		if answer := action.call(t, team, teamTestMemberId); !answer.Ok {
			t.Errorf("%s %s refused the network the reopened daemon follows", action.method, action.path)
		}
	}
	if requestCount != len(actions) {
		t.Fatal("the reopened team did not send both routes")
	}
}

// Each call on a control session of its own, which the app's own Close ends in its middle or before it, says that the
// sidecar is closed and not that no daemon answers, as the calls on the shared session do.
func TestSidecarOwnSessionCallsAcrossClose(t *testing.T) {
	for name, call := range map[string]func(ctx context.Context, remote *sidecarRemoteBackend) error{
		"a look at a run's questions": func(ctx context.Context, remote *sidecarRemoteBackend) error {
			view := &SidecarHarness{args: &sidecarComputeArgs{ctx: ctx, remote: remote}}
			_, err := view.PendingQuestions(sidecar.NewId().String(), sidecar.NewId().String())
			return err
		},
		"an enclave's act": func(ctx context.Context, remote *sidecarRemoteBackend) error {
			return newSidecarEnclaves(&sidecarComputeArgs{ctx: ctx, remote: remote}).act(ctx, "enclave.change", nil, nil)
		},
		"a Community hand-off": func(ctx context.Context, remote *sidecarRemoteBackend) error {
			_, err := (&sidecarRemoteForwardingCommunity{backend: remote}).HandForwardingCommunity(ctx, sidecar.NewId(), nil, nil)
			return err
		},
		"a search": func(ctx context.Context, remote *sidecarRemoteBackend) error {
			source := &sidecarSearchRemoteSource{
				backend: &sidecarSearchRemoteBackend{remote: remote, settings: defaultSidecarSearchSettings()},
				params:  &sidecarControlSearchParams{}, pageSize: 1,
			}
			_, _, _, err := source.next(ctx)
			return err
		},
	} {
		callCount := 0
		var remote *sidecarRemoteBackend
		remote = newSidecarRemoteBackend(t.Context(), func(context.Context) (sidecarControlChannel, error) {
			return &tool1ControlProbe{invoke: func(context.Context, string, any, bool, any) error {
				callCount += 1
				remote.close()
				return errors.New("synthetic: the session ended")
			}}, nil
		}, defaultSidecarRemoteSettings(), nil, nil)
		for _, when := range []string{"in its middle", "before it"} {
			if err := call(t.Context(), remote); !errors.Is(err, errSidecarRemoteClosed) || errors.Is(err, errSidecarRemoteOffline) {
				t.Errorf("%s, closed %s: %v", name, when, err)
			}
		}
		if callCount != 1 {
			t.Errorf("%s: the daemon was called %d times", name, callCount)
		}
	}
}
