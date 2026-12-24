package sdk

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The path the relay tests' POSTs go to; the api answers the device process's
// own requests with not found.
const testingRelayPostBodyPath = "/synthetic/relay-body"

// The body of a relayed POST of the most the device rpc carries
// (deviceRpcSettings.HttpMaxBodyBytes), of bytes that differ from piece to
// piece.
func testingRelayPostBody() []byte {
	body := make([]byte, defaultDeviceRpcSettings().HttpMaxBodyBytes)
	for i := range body {
		body[i] = byte(i % 251)
	}
	return body
}

// A POST the api received: its body and the ledger's count then.
type testingRelayPost struct {
	bodyBytes        []byte
	countedByteCount ByteCount
}

// A device process at the iOS 32-MiB target with its 1-MiB connect ledger, as
// the upload logs tests make it, serving the production device rpc over pipes
// to an app's remote whose api requests go only through the relay.
type testingRelayPostBodyFixture struct {
	remote *DeviceRemote
	ledger *connect.TransferMemoryBudget
	// each POST to url the api received, with the ledger's count when it
	// arrived
	postChannel chan *testingRelayPost
	// closed to let the api answer the POSTs
	release chan struct{}
	url     string
}

// Builds the fixture with the remote's settings, and the device rpc's settings
// of the device process changed by serveSettings, if not nil.
func newTestingRelayPostBodyFixture(
	t *testing.T,
	remoteSettings *deviceRpcSettings,
	serveSettings func(*deviceRpcSettings),
) *testingRelayPostBodyFixture {
	t.Helper()
	var ledger *connect.TransferMemoryBudget
	postChannel := make(chan *testingRelayPost, 4)
	release := make(chan struct{})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != testingRelayPostBodyPath {
			// the device process's own api requests are not these tests'
			http.NotFound(w, r)
			return
		}
		bodyBytes, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		postChannel <- &testingRelayPost{
			bodyBytes:        bodyBytes,
			countedByteCount: ledger.CountedByteCount(),
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
	}))
	t.Cleanup(ts.Close)

	extension := testingAuthClientShapeSpaceWithApiUrl(t, ts.URL)
	extension.seedDistinctLogin(t)
	device := newSettingsOwnershipDevice(t, extension, dialLedgerTestSettings(dialLedgerTestMib, false), true)
	ledger = device.transferMemory.dialBudget()
	if ledger == nil || ledger.TotalByteCount() != dialLedgerTestMib {
		t.Fatalf("the device has no connect ledger of %d", dialLedgerTestMib)
	}
	serve := testingServeDeviceLocalRpc(t, device)
	if serveSettings != nil {
		serve = func(serverConn net.Conn, serverReverseConn net.Conn) func() {
			settings := defaultDeviceRpcSettings()
			settings.DisableLogging = true
			serveSettings(settings)
			server := newDeviceLocalRpc(context.Background(), serverConn, serverReverseConn, device, settings)
			return func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if err := server.CloseAndWait(ctx); err != nil {
					t.Error("the device rpc did not join")
				}
			}
		}
	}
	dialer := newTestingPipeDeviceRpcDialer(t, serve)

	app := testingAuthClientShapeSpaceWithApiUrl(t, ts.URL)
	testingSignInAppSpace(t, app, extension)
	auth, err := app.localState.GetAuthStateSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	remoteSettings.DisableLogging = true
	remoteSettings.RequireRemoteApi = true
	remote, err := newDeviceRemoteWithOverrides(
		app.networkSpace,
		auth.GetByClientJwt(),
		auth.GetInstanceId(),
		remoteSettings,
		connect.NewId(),
		dialer,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(remote.Close)
	if !remote.waitForSync(15 * time.Second) {
		t.Fatal("the remote did not reach the device process")
	}
	return &testingRelayPostBodyFixture{
		remote:      remote,
		ledger:      ledger,
		postChannel: postChannel,
		release:     release,
		url:         ts.URL + testingRelayPostBodyPath,
	}
}

// The result of a relayed POST.
type testingRelayPostResult struct {
	bodyBytes []byte
	err       error
}

// Sends a relayed POST of bodyBytes from the app, with ctx, and returns its
// result's channel.
func (self *testingRelayPostBodyFixture) start(ctx context.Context, bodyBytes []byte) chan testingRelayPostResult {
	resultChannel := make(chan testingRelayPostResult, 1)
	go func() {
		resultBodyBytes, err := self.remote.httpPostRaw(ctx, self.url, bodyBytes, "")
		resultChannel <- testingRelayPostResult{bodyBytes: resultBodyBytes, err: err}
	}()
	return resultChannel
}

// Checks the POST the api received: the body the app sent, counted in the
// device's connect ledger while the POST runs. Then lets the api answer, and
// checks the answer, after which the ledger no longer counts the body.
func (self *testingRelayPostBodyFixture) check(
	t *testing.T,
	resultChannel chan testingRelayPostResult,
	bodyBytes []byte,
) {
	t.Helper()
	var post *testingRelayPost
	select {
	case post = <-self.postChannel:
	case <-time.After(30 * time.Second):
		t.Fatal("the device process never posted the body")
	}
	if !bytes.Equal(post.bodyBytes, bodyBytes) {
		t.Fatalf("the device process posted %d bytes that are not the app's %d", len(post.bodyBytes), len(bodyBytes))
	}
	if post.countedByteCount < ByteCount(len(bodyBytes)) {
		t.Fatalf("while the device process posted the body of %d bytes, its connect ledger counted %d",
			len(bodyBytes), post.countedByteCount)
	}

	close(self.release)
	select {
	case result := <-resultChannel:
		if result.err != nil || string(result.bodyBytes) != `{}` {
			t.Fatalf("the relayed POST answered %q, %v", result.bodyBytes, result.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the relayed POST never returned")
	}
	// the body's count goes back before the answer is delivered
	if counted := self.ledger.CountedByteCount(); ByteCount(len(bodyBytes)) <= counted {
		t.Fatalf("once the POST answered, the connect ledger still counted %d", counted)
	}
}

// An app's api POST goes out from the device process (on iOS the packet
// tunnel extension), with a body of up to 2 MiB. The device process waits for
// the body's room in its connect ledger, as large work, before it takes the
// body, and counts the body while the POST runs. Here the ledger has no room
// until the test gives it back: the device process waits for it, holding no
// body, and posts the whole body after, counted. Before, the device process
// read the body with the request, before any room, and began its POST at once,
// holding the body while the POST itself waited for room in the same ledger,
// and its ledger counted only the request's fixed 64 KiB: three copies of the
// body, 6.5 MB, were made and 4.1 MB stayed live outside every ledger while
// the POST ran.
func TestDeviceRemoteRelayPostBodyWaitsForRoomInTheDeviceLedger(t *testing.T) {
	fixture := newTestingRelayPostBodyFixture(t, defaultDeviceRpcSettings(), nil)
	ledger := fixture.ledger
	bodyBytes := testingRelayPostBody()

	// the ledger has no room: the test holds all of it
	testingAwaitUploadLogsLedgerFree(t, ledger, 0, true)
	held := true
	defer func() {
		if held {
			ledger.Release(ledger.TotalByteCount())
		}
	}()

	resultChannel := fixture.start(t.Context(), bodyBytes)
	// the request waits for the body's room, the only large work here. The
	// app's own api requests go through the relay too, so a relayed POST under
	// way is not this one's
	deadline := time.Now().Add(30 * time.Second)
	for len(testingRelayGoroutines("connect.reserveLargeWorkInTurn(")) == 0 {
		select {
		case post := <-fixture.postChannel:
			t.Fatalf("the device process posted a body of %d bytes while its connect ledger had no room for it, counting %d",
				len(post.bodyBytes), post.countedByteCount)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("the device process never waited for the room of the body of %d bytes in its connect ledger, counting %d",
				len(bodyBytes), ledger.CountedByteCount())
		}
		time.Sleep(5 * time.Millisecond)
	}

	ledger.Release(ledger.TotalByteCount())
	held = false
	fixture.check(t, resultChannel, bodyBytes)
}

// The stacks of the device process's relay goroutines that hold frame: those
// of its device rpc (DeviceLocalRpc) only, not the device's own api requests.
func testingRelayGoroutines(frame string) []string {
	var buffer []byte
	for size := 1 << 20; ; size *= 2 {
		buffer = make([]byte, size)
		if n := runtime.Stack(buffer, true); n < size {
			buffer = buffer[:n]
			break
		}
	}
	stacks := []string{}
	for _, stack := range strings.Split(string(buffer), "\n\n") {
		if strings.Contains(stack, "sdk.(*DeviceLocalRpc)") && strings.Contains(stack, frame) {
			stacks = append(stacks, stack)
		}
	}
	return stacks
}

// An app that predates bodies in pieces sends a body whole, with its request.
// The device process has read it by then, so it does not wait, but it counts
// the body in its connect ledger while the POST runs. Before, the ledger
// counted only the request's fixed 64 KiB.
func TestDeviceRemoteRelayWholePostBodyIsCountedInTheDeviceLedger(t *testing.T) {
	remoteSettings := defaultDeviceRpcSettings()
	// an app that predates pieces
	remoteSettings.HttpChunkByteCount = 0
	fixture := newTestingRelayPostBodyFixture(t, remoteSettings, nil)
	bodyBytes := testingRelayPostBody()

	resultChannel := fixture.start(t.Context(), bodyBytes)
	fixture.check(t, resultChannel, bodyBytes)
}
