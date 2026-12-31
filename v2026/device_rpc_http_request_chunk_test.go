package sdk

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The name a remote asks a device process that predates bodies in pieces to
// take one under: it has no such method.
const testingPredatedHttpPostRawChunkedMethodName = "DeviceLocalRpc.HttpPostRawChunkedPredated"

// A device process that predates bodies in pieces answers the request alone
// that it has no such method. The remote sends the body whole then, on the same
// session, and the device process counts it as any body that comes whole. The
// remote holds nothing of the body once the POST returns.
func TestDeviceRemoteRelayPostBodyGoesWholeToADeviceThatPredatesPieces(t *testing.T) {
	fixture := newTestingRelayPostBodyFixture(t, defaultDeviceRpcSettings(), nil)
	fixture.remote.testingHttpPostRawChunkedMethodName = testingPredatedHttpPostRawChunkedMethodName
	bodyBytes := testingRelayPostBody()

	resultChannel := fixture.start(t.Context(), bodyBytes)
	fixture.check(t, resultChannel, bodyBytes)
	testingRelayPostBodyCheckRemoteHoldsNoBody(t, fixture.remote)
}

// A body in pieces that the device process takes in full is let go by the
// remote once the device process took its last piece, and the POST goes out
// with every piece in its place.
func TestDeviceRemoteRelayPostBodyInPiecesIsTakenInFull(t *testing.T) {
	takenChannel := make(chan bool, 1)
	fixture := newTestingRelayPostBodyFixture(t, defaultDeviceRpcSettings(), func(settings *deviceRpcSettings) {
		settings.testingAfterHttpRequestBodyTaken = func(requestId connect.Id, taken bool) {
			takenChannel <- taken
		}
	})
	bodyBytes := testingRelayPostBody()

	resultChannel := fixture.start(t.Context(), bodyBytes)
	select {
	case taken := <-takenChannel:
		if !taken {
			t.Fatal("the device process did not take the body")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the device process never took the body")
	}
	// the remote let go of it with its last piece, before the POST answered
	testingRelayPostBodyCheckRemoteHoldsNoBody(t, fixture.remote)
	fixture.check(t, resultChannel, bodyBytes)
}

// A request that ended in the app while the device process waited for its
// body's room is let go by the remote. Once the device process has the room,
// it finds no body to take: it posts nothing, and holds nothing of the body in
// its ledger.
func TestDeviceRemoteRelayPostBodyOfAnEndedRequestIsNotPosted(t *testing.T) {
	takenChannel := make(chan bool, 1)
	fixture := newTestingRelayPostBodyFixture(t, defaultDeviceRpcSettings(), func(settings *deviceRpcSettings) {
		settings.testingAfterHttpRequestBodyTaken = func(requestId connect.Id, taken bool) {
			takenChannel <- taken
		}
	})
	ledger := fixture.ledger
	bodyBytes := testingRelayPostBody()

	testingAwaitUploadLogsLedgerFree(t, ledger, 0, true)
	held := true
	defer func() {
		if held {
			ledger.Release(ledger.TotalByteCount())
		}
	}()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	resultChannel := fixture.start(ctx, bodyBytes)
	deadline := time.Now().Add(30 * time.Second)
	for len(testingRelayGoroutines("connect.reserveLargeWorkInTurn(")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the device process never waited for the body's room")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case result := <-resultChannel:
		if result.err == nil {
			t.Fatal("the ended request answered without an error")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the ended request never returned")
	}
	testingRelayPostBodyCheckRemoteHoldsNoBody(t, fixture.remote)

	ledger.Release(ledger.TotalByteCount())
	held = false
	select {
	case taken := <-takenChannel:
		if taken {
			t.Fatal("the device process took the body of a request that ended")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the device process never got to the body of the ended request")
	}
	// the device process posts only a body it took
	select {
	case post := <-fixture.postChannel:
		t.Fatalf("the device process posted %d bytes of a request that ended", len(post.bodyBytes))
	default:
	}
	if counted := ledger.CountedByteCount(); ByteCount(len(bodyBytes)) <= counted {
		t.Fatalf("the device process's ledger still counts %d for a body it did not take", counted)
	}
}

// Checks that the remote holds no body for the device process.
func testingRelayPostBodyCheckRemoteHoldsNoBody(t *testing.T, remote *DeviceRemote) {
	t.Helper()
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	if count := len(remote.httpRequestBodies); count != 0 {
		t.Fatalf("the remote still holds %d bodies for the device process", count)
	}
}

// The remote hands out the piece of a body it holds that the device process
// asks for, from the body itself, and nothing for a piece outside the body or
// a request whose body it does not hold. It lets go of the body once its last
// piece is handed out.
func TestDeviceRemoteHttpRequestChunkHandsOutPiecesOfTheBody(t *testing.T) {
	requestId := connect.NewId()
	bodyBytes := []byte("0123456789")
	remote := &DeviceRemote{
		httpRequestBodies: map[connect.Id][]byte{requestId: bodyBytes},
	}
	chunk := func(requestId connect.Id, offset int, byteCount int) []byte {
		return remote.httpRequestChunk(&DeviceRemoteHttpRequestChunk{
			RequestId: requestId,
			Offset:    offset,
			ByteCount: byteCount,
		})
	}

	for _, outside := range [][2]int{{-1, 2}, {0, 0}, {4, -1}, {8, 3}, {11, 1}, {10, 1}} {
		if piece := chunk(requestId, outside[0], outside[1]); piece != nil {
			t.Fatalf("the piece at %d of %d bytes outside the body is %q", outside[0], outside[1], piece)
		}
	}
	if piece := chunk(connect.NewId(), 0, 2); piece != nil {
		t.Fatalf("a request whose body the remote does not hold has a piece %q", piece)
	}

	piece := chunk(requestId, 2, 4)
	if string(piece) != "2345" || &piece[0] != &bodyBytes[2] {
		t.Fatalf("the piece at 2 of 4 bytes is %q, not the body's own", piece)
	}
	if piece := remote.httpRequestChunk(nil); piece != nil {
		t.Fatalf("no piece is %q", piece)
	}
	// the last piece
	if piece := chunk(requestId, 6, 4); !bytes.Equal(piece, []byte("6789")) {
		t.Fatalf("the last piece is %q", piece)
	}
	if piece := chunk(requestId, 0, 2); piece != nil {
		t.Fatalf("after its last piece, the body still has a piece %q", piece)
	}
}

// The device process refuses a request in pieces that carries a body, or whose
// body is empty or over the limit, before it takes a fetch slot.
func TestDeviceLocalRpcRefusesABodyInPiecesOfTheWrongSize(t *testing.T) {
	settings := defaultDeviceRpcSettings()
	local := &DeviceLocalRpc{settings: settings}
	for _, request := range []*DeviceRemoteHttpRequest{
		{RequestId: connect.NewId(), RequestBodyBytes: []byte("whole"), ChunkedByteCount: 5},
		{RequestId: connect.NewId(), ChunkedByteCount: 0},
		{RequestId: connect.NewId(), ChunkedByteCount: -1},
		{RequestId: connect.NewId(), ChunkedByteCount: settings.httpMaxBodyBytes() + 1},
	} {
		if err := local.HttpPostRawChunked(request, nil); err == nil {
			t.Fatalf("the device process took a request in pieces of %d bytes with %d here",
				request.ChunkedByteCount, len(request.RequestBodyBytes))
		}
	}
}
