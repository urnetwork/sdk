//go:build !sidecar_page

// An api answer over the device rpc in pieces. The app's api calls go out from
// the device process (on ios the packet tunnel extension), which hands each
// answer to the app in a reverse rpc (DeviceLocalRpc.HttpGetRaw, HttpPostRaw).
// An answer can be 2 MiB (deviceRpcSettings.HttpMaxBodyBytes). As one rpc it
// was one gob message and one mux frame: the device process held the answer,
// gob's encoding of it and the frame's copy at once, and the session's gob
// encoder kept its buffer, grown to the largest answer, until the session
// ended.
//
// A remote that says it takes pieces (DeviceRemoteSyncRequest
// .HttpResponseChunks) is sent an answer larger than HttpChunkByteCount as
// DeviceRemoteRpc.HttpResponseChunk calls, at most HttpChunkMaxInFlight of them
// and the answer itself (DeviceRemoteRpc.HttpResponse, without its body)
// unanswered at once, so beside the answer the device process holds a few
// pieces. The remote serves reverse calls concurrently, so the pieces and the
// answer can land in any order: each piece names its place, and the request
// completes once the answer and all of its body are in. A remote whose request
// has ended says so, and the device process sends no more of it.
//
// Compatible both ways: a remote that predates pieces never asks, and is sent
// the answer whole, as before; a device process that predates them ignores the
// ask and sends it whole.
package sdk

import (
	"fmt"

	"github.com/urnetwork/connect"
)

// A piece of the body of the answer to a request.
//
//gomobile:noexport
type DeviceRemoteHttpResponseChunk struct {
	RequestId connect.Id
	// where the piece starts in the body, and the body's whole size
	Offset    int
	ByteCount int
	BodyBytes []byte
}

// Hands an answer to the app, in pieces when the remote takes them and the
// body is larger than one. Blocks until the app took it, as reverseCall does.
func (self *DeviceLocalRpc) deliverHttpResponse(httpResponse *DeviceRemoteHttpResponse) {
	self.stateLock.Lock()
	service := self.service
	chunked := self.httpResponseChunks
	self.stateLock.Unlock()
	if service == nil {
		return
	}

	const responseMethod = "DeviceRemoteRpc.HttpResponse"
	const chunkMethod = "DeviceRemoteRpc.HttpResponseChunk"
	bodyBytes := httpResponse.BodyBytes
	chunkByteCount := self.settings.HttpChunkByteCount
	if !chunked || chunkByteCount <= 0 || len(bodyBytes) <= chunkByteCount {
		var void RpcVoid
		self.reverseCallOn(service, responseMethod, httpResponse, &void)
		return
	}
	httpResponse.BodyBytes = nil
	httpResponse.ChunkedByteCount = len(bodyBytes)

	maxInFlight := max(1, self.settings.HttpChunkMaxInFlight)
	done := make(chan *deviceRpcCall, maxInFlight)
	inFlight := 0
	// false once the request has ended in the app, or the connection did
	wanted := true
	await := func() {
		call := <-done
		inFlight -= 1
		if call.Error != nil {
			wanted = false
			self.reverseFailed(service, call.ServiceMethod, call.Error)
		} else if applied, ok := call.Reply.(*bool); ok && !*applied {
			wanted = false
		}
	}
	send := func(name string, arg any, reply any) {
		for inFlight == maxInFlight {
			await()
		}
		if wanted {
			service.client.Go(name, arg, reply, done)
			inFlight += 1
		}
	}

	if service.log.V(1).Enabled() {
		service.log.Infof("[rpc]%s %d bytes in pieces", responseMethod, len(bodyBytes))
	}
	for offset := 0; offset < len(bodyBytes) && wanted; offset += chunkByteCount {
		send(chunkMethod, &DeviceRemoteHttpResponseChunk{
			RequestId: httpResponse.RequestId,
			Offset:    offset,
			ByteCount: len(bodyBytes),
			BodyBytes: bodyBytes[offset:min(offset+chunkByteCount, len(bodyBytes))],
		}, new(bool))
	}
	var void RpcVoid
	send(responseMethod, httpResponse, &void)
	for 0 < inFlight {
		await()
	}
}

// The body of an answer whose pieces are landing.
type deviceRemoteHttpBody struct {
	bodyBytes []byte
	// the bytes landed so far; the pieces do not overlap
	byteCount int
	// the answer, once it has landed
	httpResponse *DeviceRemoteHttpResponse
}

// Takes one piece of an answer. Whether the request still waits for it: false
// for a request that has ended, and for a piece that does not fit its body.
func (self *DeviceRemoteRpc) HttpResponseChunk(chunk *DeviceRemoteHttpResponseChunk, applied *bool) error {
	*applied = self.deviceRemote.httpResponseChunk(chunk)
	return nil
}

func (self *DeviceRemote) httpResponseChunk(chunk *DeviceRemoteHttpResponseChunk) bool {
	var complete *DeviceRemoteHttpResponse
	applied := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if chunk == nil || self.httpResponseChannels[chunk.RequestId] == nil {
			return false
		}
		if chunk.ByteCount <= 0 || self.settings.httpMaxBodyBytes() < chunk.ByteCount ||
			chunk.Offset < 0 || chunk.ByteCount < len(chunk.BodyBytes) ||
			chunk.ByteCount-len(chunk.BodyBytes) < chunk.Offset {
			return false
		}
		body := self.httpResponseBodies[chunk.RequestId]
		if body == nil {
			body = &deviceRemoteHttpBody{bodyBytes: make([]byte, chunk.ByteCount)}
			if self.httpResponseBodies == nil {
				self.httpResponseBodies = map[connect.Id]*deviceRemoteHttpBody{}
			}
			self.httpResponseBodies[chunk.RequestId] = body
		}
		if len(body.bodyBytes) != chunk.ByteCount {
			return false
		}
		body.byteCount += copy(body.bodyBytes[chunk.Offset:], chunk.BodyBytes)
		if body.httpResponse != nil {
			complete = self.takeHttpResponseBodyWithLock(body.httpResponse)
		}
		return true
	}()
	if complete != nil {
		self.httpResponse(complete)
	}
	return applied
}

// The answer with its body when all of it has landed, else nil, and the answer
// waits for the rest. An answer that came whole is returned as it is. Must be
// called with stateLock.
func (self *DeviceRemote) takeHttpResponseBodyWithLock(httpResponse *DeviceRemoteHttpResponse) *DeviceRemoteHttpResponse {
	if httpResponse.ChunkedByteCount <= 0 {
		return httpResponse
	}
	if self.httpResponseChannels[httpResponse.RequestId] == nil {
		return nil
	}
	body := self.httpResponseBodies[httpResponse.RequestId]
	if body == nil {
		// the answer landed before any piece
		body = &deviceRemoteHttpBody{}
		if httpResponse.ChunkedByteCount <= self.settings.httpMaxBodyBytes() {
			body.bodyBytes = make([]byte, httpResponse.ChunkedByteCount)
		}
		if self.httpResponseBodies == nil {
			self.httpResponseBodies = map[connect.Id]*deviceRemoteHttpBody{}
		}
		self.httpResponseBodies[httpResponse.RequestId] = body
	}
	if len(body.bodyBytes) != httpResponse.ChunkedByteCount {
		// no piece of such a body is taken, so it never completes
		delete(self.httpResponseBodies, httpResponse.RequestId)
		return newDeviceRemoteHttpResponseWithLimit(
			httpResponse.RequestId,
			nil,
			fmt.Errorf("device rpc http response of %d bytes does not fit its pieces", httpResponse.ChunkedByteCount),
			self.settings.httpMaxBodyBytes(),
		)
	}
	if body.byteCount < len(body.bodyBytes) {
		body.httpResponse = httpResponse
		return nil
	}
	delete(self.httpResponseBodies, httpResponse.RequestId)
	return &DeviceRemoteHttpResponse{
		RequestId: httpResponse.RequestId,
		BodyBytes: body.bodyBytes,
		Error:     httpResponse.Error,
	}
}
