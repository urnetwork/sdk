//go:build !sidecar_page

// An api request's body over the device rpc in pieces (owner 2026-12-19: count
// all, limit the big). The app's api POSTs go out from the device process (on
// ios the packet tunnel extension), and a POST's body can be 2 MiB
// (deviceRpcSettings.HttpMaxBodyBytes). Sent whole, as one rpc
// (DeviceLocalRpc.HttpPostRaw), it was read on the session's one serve loop
// before any handler ran, and the device process held it three times: the mux
// frame, gob's buffer of the message, which the session's decoder keeps until
// its next message, and the decoded body, which the POST held. None of it was
// in a ledger, and none of it waited for room: for a 2-MiB body at the iOS
// 32-MiB target, 6.5 MB allocated and 4.1 MB live while the POST ran, beside a
// 1-MiB connect ledger that counted only the request's fixed 64 KiB.
//
// So a remote sends a body larger than a piece (deviceRpcSettings
// .HttpChunkByteCount, 64 KiB) as the request alone, with its size
// (DeviceLocalRpc.HttpPostRawChunked, ChunkedByteCount), and holds the body for
// the device process. The request's worker in the device process, off the
// serve loop:
//   - waits for the body's room in the device's connect ledger as large work
//     (connect.ReserveLargeWorkMemory), holding nothing: the ledger where every
//     api operation counts and its large ones wait, as the log upload's zip
//     does. The wait ends with the session, not with the app's request: the
//     app sends no cancel (owner 2026-12-21), so a request the app gave up on
//     while it waited makes its body once the room comes, counted, finds no
//     piece, and lets go of it;
//   - makes the body, one buffer of its size, and turns the room into a count
//     of the same size, counted before the room goes, until the POST returns.
//     It holds no room while the app hands the body over or while the POST
//     runs, so a suspended app or a slow route never holds back the carrier
//     dials or the api answers, the POST's own among them, which wait for room
//     in the same ledger (as the log upload's post counts its connection once
//     it is up);
//   - takes the pieces from the app one at a time, in reverse calls
//     (DeviceRemoteRpc.HttpRequestChunk), each read by gob into its place in
//     the body, so beside the body it holds one piece's frame and gob buffer;
//   - posts it, as a body that came whole (postHttpRaw).
//
// One piece at a time keeps a request's pieces to one of the reverse stream's
// calls in flight, beside the answers' (HttpChunkMaxInFlight), and to one
// piece in the session's receive queue.
//
// A body that comes whole, a small one or one from a remote that predates
// pieces, is read already when its handler runs: it is counted from then until
// its POST returns, waits for nothing, and is never refused for its size
// within the body limit (owner 2026-12-21).
//
// The app lets go of a body once the device process takes its last piece, or
// when its request ends. A request that ended in the app before its body was
// taken is answered with no piece: the device process never posts it (owner
// 2026-12-21; before, every request the device process had was posted, its
// answer dropped), lets go of the body and its count, and answers the request
// with an error, which the app drops. A body the device process could not take for another reason is
// answered the same way, so the app's request ends with the error.
//
// Compatible both ways: a device process that predates pieces answers the
// request alone with "can't find method", and the remote sends the body whole,
// as before; a remote that predates them sends every body whole.
//
// The same on every platform: a device with no ledger (no memory target) takes
// a body at once, counted nowhere.
package sdk

import (
	"fmt"
	"sync"

	"github.com/urnetwork/connect"
)

// The piece of a request's body the device process asks the app for.
//
//gomobile:noexport
type DeviceRemoteHttpRequestChunk struct {
	RequestId connect.Id
	// where the piece starts in the body, and its size
	Offset    int
	ByteCount int
}

// A POST whose body the app holds and hands over in pieces (see the file
// header). Refuses a body that is here, or that is empty or over the body
// limit, and a request past the fetch slots, as HttpPostRaw does.
func (self *DeviceLocalRpc) HttpPostRawChunked(httpRequest *DeviceRemoteHttpRequest, _ RpcVoid) error {
	byteCount := httpRequest.ChunkedByteCount
	if len(httpRequest.RequestBodyBytes) != 0 || byteCount <= 0 || self.settings.httpMaxBodyBytes() < byteCount {
		httpRequest.RequestBodyBytes = nil
		return fmt.Errorf(
			"device rpc http request of %d bytes in pieces is empty or exceeds %d-byte limit",
			byteCount,
			self.settings.httpMaxBodyBytes(),
		)
	}
	requestCtx, err := self.httpRequestContext(httpRequest.RequestUrl)
	if err != nil {
		return err
	}

	release, ok := self.tryAcquireHttp()
	if !ok {
		return fmt.Errorf("device rpc http concurrency limit reached")
	}
	releaseFetch := sync.OnceFunc(release)

	self.workers.Add(1)
	go connect.HandleError(func() {
		defer self.workers.Done()
		// given back on every way out, a panic too
		defer releaseFetch()
		requestBodyBytes, uncountBody, err := self.takeHttpRequestBody(httpRequest.RequestId, byteCount)
		if err != nil {
			// ends the app's wait, if it still waits
			self.answerHttpRaw(httpRequest.RequestId, nil, err, releaseFetch)
			return
		}
		defer uncountBody()
		self.postHttpRaw(requestCtx, httpRequest, requestBodyBytes, uncountBody, releaseFetch)
	})
	return nil
}

// Waits for the room of a body of byteCount in the device's connect ledger,
// makes the body and turns the room into its count, then takes its pieces from
// the app (see the file header). Returns the body and the release of its
// count, which may be called more than once; or an error when the session
// ended while it waited, or the request ended in the app, or the pieces could
// not be taken, with nothing held.
func (self *DeviceLocalRpc) takeHttpRequestBody(
	requestId connect.Id,
	byteCount int,
) (requestBodyBytes []byte, uncountBody func(), returnErr error) {
	defer func() {
		if testing := self.settings.testingAfterHttpRequestBodyTaken; testing != nil {
			testing(requestId, returnErr == nil)
		}
	}()

	transferMemory := self.deviceLocal.transferMemory
	releaseRoom, err := connect.ReserveLargeWorkMemory(
		self.ctx,
		transferMemory.dialBudget(),
		transferMemory.memoryBackstop(),
		ByteCount(byteCount),
	)
	if err != nil {
		return nil, nil, err
	}
	requestBodyBytes = make([]byte, byteCount)
	// counted before the room goes, so the ledger never shows less
	uncountBody = self.countHttpRequestBody(byteCount)
	releaseRoom()

	if !self.pullHttpRequestBody(requestId, requestBodyBytes) {
		uncountBody()
		return nil, nil, fmt.Errorf("device rpc http request body of %d bytes was not taken", byteCount)
	}
	return requestBodyBytes, uncountBody, nil
}

// Takes a body's pieces from the app, one at a time, each read into its place
// in requestBodyBytes. False when the request ended in the app (an empty
// piece), a piece did not fit, or the session's reverse rpc is gone or failed.
func (self *DeviceLocalRpc) pullHttpRequestBody(requestId connect.Id, requestBodyBytes []byte) bool {
	self.stateLock.Lock()
	service := self.service
	self.stateLock.Unlock()
	if service == nil {
		return false
	}

	chunkByteCount := self.settings.HttpChunkByteCount
	if chunkByteCount <= 0 {
		chunkByteCount = len(requestBodyBytes)
	}
	for offset := 0; offset < len(requestBodyBytes); offset += chunkByteCount {
		end := min(offset+chunkByteCount, len(requestBodyBytes))
		// gob reads a byte slice into the one it is given when that has the
		// room, so the piece lands in its place in the body
		piece := requestBodyBytes[offset:offset:end]
		chunk := &DeviceRemoteHttpRequestChunk{
			RequestId: requestId,
			Offset:    offset,
			ByteCount: end - offset,
		}
		if !self.reverseCallOn(service, "DeviceRemoteRpc.HttpRequestChunk", chunk, &piece) {
			return false
		}
		if len(piece) != end-offset {
			return false
		}
		if &piece[0] != &requestBodyBytes[offset] {
			// read somewhere else
			copy(requestBodyBytes[offset:end], piece)
		}
	}
	return true
}

// Counts a relayed request's body of byteCount in the device's connect ledger,
// and returns the release of the count, which may be called more than once.
// Nothing without a ledger.
func (self *DeviceLocalRpc) countHttpRequestBody(byteCount int) (uncountBody func()) {
	ledger := self.deviceLocal.transferMemory.dialBudget()
	if ledger == nil || byteCount <= 0 {
		return func() {}
	}
	ledger.Count(ByteCount(byteCount))
	return sync.OnceFunc(func() {
		ledger.Uncount(ByteCount(byteCount))
	})
}

// Hands the device process a piece of the body of a request it takes in
// pieces: empty for a request that has ended, and for a piece outside its
// body.
func (self *DeviceRemoteRpc) HttpRequestChunk(chunk *DeviceRemoteHttpRequestChunk, requestBodyBytes *[]byte) error {
	*requestBodyBytes = self.deviceRemote.httpRequestChunk(chunk)
	return nil
}

// The piece of a request's body, or nil for a request whose body this remote
// no longer holds and for a piece outside it. The body is let go once its last
// piece is taken: the device process takes the pieces in order, each once.
func (self *DeviceRemote) httpRequestChunk(chunk *DeviceRemoteHttpRequestChunk) []byte {
	if chunk == nil {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	requestBodyBytes := self.httpRequestBodies[chunk.RequestId]
	if chunk.Offset < 0 || chunk.ByteCount <= 0 ||
		len(requestBodyBytes) < chunk.Offset || len(requestBodyBytes)-chunk.Offset < chunk.ByteCount {
		return nil
	}
	end := chunk.Offset + chunk.ByteCount
	if end == len(requestBodyBytes) {
		delete(self.httpRequestBodies, chunk.RequestId)
	}
	return requestBodyBytes[chunk.Offset:end]
}
