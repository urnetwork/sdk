//go:build !sidecar_page

package sdk

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/urnetwork/connect"
)

// A single net.Conn is initiated by the DeviceRemote and carries two
// multiplexed bi-directional streams, framed as tagged messages and exposed
// as two separate net.Conns:
//
//	forward: DeviceRemote is the net/rpc client of DeviceLocalRpc
//	reverse: DeviceLocalRpc is the net/rpc client of DeviceRemoteRpc
//
// The framing mirrors connect/transport.go's pooled websocket usage
// (MessagePoolReadAll + WriteMessage + MessagePoolReturn): every websocket
// binary message is `[streamTag][payload...]`, where the leading byte selects
// the stream. The payload is the raw byte stream from net/rpc's gob codec.

const (
	deviceRpcStreamForward uint8 = 0
	deviceRpcStreamReverse uint8 = 1
	deviceRpcStreamCount         = 2
)

// websocket message types the mux uses. These match the gorilla constants
// (BinaryMessage=2, PingMessage=9) so `*websocket.Conn` satisfies `DeviceRpcWs`
// directly, while the js browser shim can implement the interface without
// importing gorilla.
const (
	DeviceRpcWsBinary = 2
	DeviceRpcWsPing   = 9
)

// The transport interfaces follow the gomobile companion convention (see
// `Device`/`device` in device.go): gobind generates a Go proxy for every
// exported interface but omits methods with unbindable signatures
// (context.Context, net.Conn, net.Addr, io.Reader, time.Time, func values),
// and the incomplete proxy fails to compile wherever the interface is a
// parameter of a bound function (e.g. DeviceLocal.StartHostedRpc,
// HostedDeviceRpcListener.ServeWs). So each exported interface carries only
// gomobile-bindable methods, and the remaining methods live on a lowercase
// companion interface that every implementation is assumed to also satisfy;
// code casts to the companion to use them.

// DeviceRpcDialer establishes the single underlying connection initiated by the
// DeviceRemote and returns the two multiplexed bi-directional streams (see
// deviceRpcDialer).
type DeviceRpcDialer interface {
}

// unexported to gomobile
type deviceRpcDialer interface {
	DeviceRpcDialer
	Dial(ctx context.Context) (forward net.Conn, reverse net.Conn, err error)
}

// DeviceRpcListener accepts the single underlying connection and returns the two
// multiplexed bi-directional streams with the same orientation as the dialer
// (see deviceRpcListener).
type DeviceRpcListener interface {
	Close() error
}

// unexported to gomobile
type deviceRpcListener interface {
	DeviceRpcListener
	Accept(ctx context.Context) (forward net.Conn, reverse net.Conn, err error)
}

// DeviceRpcWs is the historical name of the gomobile-bindable binary carrier
// interface (with deviceRpcWs). Implemented by the gorilla connection and by
// connect.FramedMessageConn for explicitly negotiated FramerXl, and by the
// browser websocket shim under js (see device_rpc_platform_js.go), where the
// write-control ping is a zero-length binary message since browsers cannot
// send protocol pings. The mux uses only binary messages and serialized empty
// heartbeats on every carrier; it never asks FramerXl to emulate WS controls.
type DeviceRpcWs interface {
	WriteMessage(messageType int, data []byte) error
	Close() error
}

// unexported to gomobile
type deviceRpcWs interface {
	DeviceRpcWs
	WriteControl(messageType int, data []byte, deadline time.Time) error
	NextReader() (messageType int, r io.Reader, err error)
	SetReadLimit(limit int64)
	SetReadDeadline(t time.Time) error
	SetWriteDeadline(t time.Time) error
	SetPongHandler(h func(appData string) error)
	LocalAddr() net.Addr
	RemoteAddr() net.Addr
}

// deviceRpcMux multiplexes deviceRpcStreamCount logical net.Conns over a single
// websocket connection.
type deviceRpcMux struct {
	ctx    context.Context
	cancel context.CancelFunc
	log    connect.Logger

	ws deviceRpcWs

	pingTimeout   time.Duration
	readTimeout   time.Duration
	writeTimeout  time.Duration
	maxFrameBytes int64
	sendBytes     *deviceRpcByteBudget
	receiveBytes  *deviceRpcByteBudget

	// when the peer was last heard: the mux's start, then each message read,
	// its keepalives included (unix nanoseconds)
	heardUnixNano atomic.Int64

	// pooled, tag-prefixed frames pending write. drained and returned to the
	// pool on teardown.
	send chan []byte

	// Exclusive to writeLoop, like the underlying carrier's writer. Reusing
	// these descriptors avoids a heap-allocated 32-entry slice array on every
	// ready flush. Clear every borrowed payload reference before returning its
	// ownership; neither a completed nor failed flush may retain a message.
	writeMessages [32][]byte

	// Admission closes before the writer joins producers and drains send.
	// Only external Write calls register; the write loop never joins itself.
	stateLock  sync.Mutex
	sendClosed bool
	senders    sync.WaitGroup
	// why this end closed the mux (closeWithError), nil for no reason of its
	// own; guarded by stateLock
	endReason *deviceRpcEndError

	conns [deviceRpcStreamCount]*deviceRpcMuxConn

	closeOnce sync.Once
}

// What the calls in flight get when this end closes the session because the
// peer's frames, waiting to be read, pass its receive queues: more bytes than
// deviceRpcSettings.MuxMaxQueuedBytes or MuxDeviceMaxQueuedBytes, or more
// frames in one stream than MuxReceiveBufferSize.
var errDeviceRpcReceiveLimit = errors.New("device rpc session closed: the messages waiting to be read exceed the receive limit")

// The error of the reads and writes of a mux that this end closed for a reason.
// It reads as the reason: its text, and errors.Is finds it. It unwraps to
// io.ErrUnexpectedEOF, the error of the calls in flight on a session that ends
// for no reason of this end, since either way the calls got no answer and the
// next session may carry them: what judges whether to try again
// (transientClientControlRequestError, signInCallGotNoAnswer) judges both alike.
type deviceRpcEndError struct {
	reason error
}

func (self *deviceRpcEndError) Error() string {
	return self.reason.Error()
}

func (self *deviceRpcEndError) Unwrap() error {
	return io.ErrUnexpectedEOF
}

func (self *deviceRpcEndError) Is(target error) bool {
	return target == self.reason
}

// deviceRpcByteBudget applies byte-level backpressure to one mux direction.
// Send and receive use separate budgets: sharing one can deadlock when a server
// must write a response before it consumes already-buffered inbound requests.
// A mux's budget may draw on a parent, the same direction's budget of every
// session of one device's rpc server (deviceRpcSettings.MuxDeviceMaxQueuedBytes):
// its bytes then take both. The parent is acquired after the mux's own and
// released with it, and a frame held in either is released when its mux ends,
// so a wait for the parent ends with any session's write or teardown.
//
// Frames that fit the budget never hold more than it together. A frame larger
// than all of it (a whole api answer, for or from a peer that predates answers
// in pieces) is taken while less than the budget is held, so it crosses, and
// the budget then holds at most itself and that frame.
type deviceRpcByteBudget struct {
	mu   sync.Mutex
	used int64
	// the most held at once since the budget was made
	peak     int64
	max      int64
	waiters  int
	released chan struct{}
	// nil for none
	parent *deviceRpcByteBudget
}

func newDeviceRpcByteBudget(maxBytes int64) *deviceRpcByteBudget {
	return &deviceRpcByteBudget{
		max:      max(int64(1), maxBytes),
		released: make(chan struct{}),
	}
}

// A budget of maxBytes whose bytes also take parent's; a nil parent is none.
func newDeviceRpcByteBudgetWithin(maxBytes int64, parent *deviceRpcByteBudget) *deviceRpcByteBudget {
	budget := newDeviceRpcByteBudget(maxBytes)
	budget.parent = parent
	return budget
}

func (self *deviceRpcByteBudget) acquire(ctx context.Context, byteCount int) bool {
	if !self.acquireOwn(ctx, byteCount) {
		return false
	}
	if self.parent != nil && !self.parent.acquireOwn(ctx, byteCount) {
		self.releaseOwn(byteCount)
		return false
	}
	return true
}

func (self *deviceRpcByteBudget) acquireOwn(ctx context.Context, byteCount int) bool {
	requested := int64(byteCount)
	for {
		if ctx.Err() != nil {
			return false
		}
		self.mu.Lock()
		if self.takeWithLock(requested) {
			self.mu.Unlock()
			return true
		}
		released := self.released
		self.waiters += 1
		self.mu.Unlock()
		acquired := false
		select {
		case <-ctx.Done():
		case <-released:
			acquired = true
		}
		self.mu.Lock()
		self.waiters -= 1
		self.mu.Unlock()
		if !acquired {
			return false
		}
	}
}

// Admits receive-owned bytes without parking the shared websocket reader. A
// rejected reliable RPC frame cannot be skipped without corrupting its byte
// stream, so the caller closes the complete mux generation instead.
func (self *deviceRpcByteBudget) tryAcquire(byteCount int) bool {
	if !self.tryAcquireOwn(byteCount) {
		return false
	}
	if self.parent != nil && !self.parent.tryAcquireOwn(byteCount) {
		self.releaseOwn(byteCount)
		return false
	}
	return true
}

func (self *deviceRpcByteBudget) tryAcquireOwn(byteCount int) bool {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.takeWithLock(int64(byteCount))
}

// Holds requested more bytes if they fit, or if they never would and the
// budget has room left. Must be called with mu.
func (self *deviceRpcByteBudget) takeWithLock(requested int64) bool {
	fits := requested <= self.max-self.used
	oversize := self.max < requested && self.used < self.max
	if !fits && !oversize {
		return false
	}
	self.used += requested
	self.peak = max(self.peak, self.used)
	return true
}

// The bytes held now, the most held at once so far, and the bound.
func (self *deviceRpcByteBudget) stats() (used int64, peak int64, maxBytes int64) {
	self.mu.Lock()
	defer self.mu.Unlock()
	return self.used, self.peak, self.max
}

func (self *deviceRpcByteBudget) release(byteCount int) {
	self.releaseOwn(byteCount)
	if self.parent != nil {
		self.parent.releaseOwn(byteCount)
	}
}

func (self *deviceRpcByteBudget) releaseOwn(byteCount int) {
	self.mu.Lock()
	self.used -= int64(byteCount)
	if self.used < 0 {
		self.mu.Unlock()
		panic("device rpc queued byte budget released more than acquired")
	}
	if 0 < self.waiters {
		close(self.released)
		self.released = make(chan struct{})
	}
	self.mu.Unlock()
}

func newDeviceRpcMux(ctx context.Context, ws deviceRpcWs, settings *deviceRpcSettings) *deviceRpcMux {
	cancelCtx, cancel := context.WithCancel(ctx)

	pingTimeout := settings.KeepAliveTimeout
	readTimeout := settings.KeepAliveTimeout * time.Duration(settings.KeepAliveRetryCount+1)

	mux := &deviceRpcMux{
		ctx:           cancelCtx,
		cancel:        cancel,
		log:           settings.logger(),
		ws:            ws,
		pingTimeout:   pingTimeout,
		readTimeout:   readTimeout,
		writeTimeout:  settings.MuxWriteTimeout,
		maxFrameBytes: settings.maxFrameBytes(),
		sendBytes: newDeviceRpcByteBudgetWithin(max(
			settings.maxQueuedBytes(),
			settings.maxFrameBytes(),
		), settings.muxDeviceSendBytes),
		receiveBytes: newDeviceRpcByteBudgetWithin(max(
			settings.maxQueuedBytes(),
			settings.maxFrameBytes(),
		), settings.muxDeviceReceiveBytes),
		send: make(chan []byte, settings.MuxSendBufferSize),
	}
	mux.heardUnixNano.Store(time.Now().UnixNano())
	ws.SetReadLimit(mux.maxFrameBytes)
	for i := range mux.conns {
		mux.conns[i] = newDeviceRpcMuxConn(mux, uint8(i), settings)
	}

	if 0 < readTimeout {
		ws.SetReadDeadline(time.Now().Add(readTimeout))
		ws.SetPongHandler(func(string) error {
			ws.SetReadDeadline(time.Now().Add(readTimeout))
			return nil
		})
	}

	go connect.HandleError(mux.writeLoop, cancel)
	go connect.HandleError(mux.readLoop, cancel)
	return mux
}

// When the mux last heard its peer: its start, or the last message it read.
func (self *deviceRpcMux) heardTime() time.Time {
	return time.Unix(0, self.heardUnixNano.Load())
}

func (self *deviceRpcMux) close() {
	self.closeOnce.Do(func() {
		self.log.Infof("[mux]close")
		self.cancel()
		self.ws.Close()
	})
}

// Closes the mux for a reason of this end, which the reads and writes of both
// streams then return (deviceRpcEndError), so the calls in flight say why they
// failed. The first reason stays, and a mux that already ended takes none. The
// peer sees the end of the connection.
func (self *deviceRpcMux) closeWithError(reason error) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.endReason == nil && self.ctx.Err() == nil {
			self.endReason = &deviceRpcEndError{reason: reason}
		}
	}()
	self.close()
}

// The error of a read or write of a mux that ended: the reason this end closed
// it, or otherwise when it had none.
func (self *deviceRpcMux) endError(otherwise error) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.endReason != nil {
		return self.endReason
	}
	return otherwise
}

// Cancels blocked producers, closes admission, and joins every admitted Write
// before the final drain. A canceled select may still enqueue into a ready
// buffer, so cancellation alone is not a producer-completion barrier.
func (self *deviceRpcMux) finishSend() {
	self.close()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.sendClosed = true
	}()
	self.senders.Wait()
	for {
		select {
		case b := <-self.send:
			connect.MessagePoolReturn(b)
			self.sendBytes.release(len(b))
		default:
			return
		}
	}
}

func (self *deviceRpcMux) writeLoop() {
	defer self.finishSend()

	var ping <-chan time.Time
	if 0 < self.pingTimeout {
		ticker := time.NewTicker(self.pingTimeout)
		defer ticker.Stop()
		ping = ticker.C
	}

	for {
		select {
		case <-self.ctx.Done():
			return
		case b := <-self.send:
			if writer, ok := self.ws.(interface{ WriteMessages([][]byte) error }); ok {
				if err := self.writeReadyMessages(writer, b); err != nil {
					self.log.Infof("[mux]write done = %s", err)
					return
				}
				continue
			}
			if 0 < self.writeTimeout {
				self.ws.SetWriteDeadline(time.Now().Add(self.writeTimeout))
			}
			err := self.ws.WriteMessage(DeviceRpcWsBinary, b)
			connect.MessagePoolReturn(b)
			self.sendBytes.release(len(b))
			if err != nil {
				self.log.Infof("[mux]write done = %s", err)
				return
			}
		case <-ping:
			// keepalive as a zero-length binary message rather than a websocket
			// ping. The peer's read loop resets its read deadline on receipt and
			// discards it (len < 1). Unlike a websocket ping — a per-leg control
			// frame — a data message relays through intermediate hops (the device
			// rpc bridge relays opaque binary frames), so it keeps the whole
			// relay alive, not just the adjacent leg. It is also what the browser
			// shim must use (browsers cannot send websocket pings).
			if 0 < self.writeTimeout {
				self.ws.SetWriteDeadline(time.Now().Add(self.writeTimeout))
			}
			if err := self.ws.WriteMessage(DeviceRpcWsBinary, nil); err != nil {
				self.log.Infof("[mux]keepalive done = %s", err)
				return
			}
		}
	}
}

func (self *deviceRpcMux) readLoop() {
	// readLoop is the sole producer for each conn's receive channel, so once
	// this defer runs no further frames can be pushed. drain whatever is still
	// buffered back to the pool (mirrors writeLoop draining self.send), so
	// pooled frames are not leaked when the mux is torn down.
	defer func() {
		self.close()
		for _, conn := range self.conns {
			conn.drainReceive()
			conn.releaseCurrentReceive()
		}
	}()

	for {
		messageType, message, err := self.readMessage()
		if err != nil {
			self.log.Infof("[mux]read done = %s", err)
			return
		}
		if messageType != DeviceRpcWsBinary {
			connect.MessagePoolReturn(message)
			continue
		}
		heardTime := time.Now()
		self.heardUnixNano.Store(heardTime.UnixNano())
		if 0 < self.readTimeout {
			self.ws.SetReadDeadline(heardTime.Add(self.readTimeout))
		}
		if len(message) < 1 {
			connect.MessagePoolReturn(message)
			continue
		}
		tag := message[0]
		if int(tag) >= deviceRpcStreamCount {
			connect.MessagePoolReturn(message)
			continue
		}
		if !self.receiveBytes.tryAcquire(len(message)) {
			self.log.Infof("[mux]receive byte budget full; closing rpc generation")
			connect.MessagePoolReturn(message)
			self.closeWithError(errDeviceRpcReceiveLimit)
			return
		}
		// ownership of message passes to the conn, which returns it to the pool
		// once fully consumed by Read
		if !self.conns[tag].pushReceive(message) {
			self.log.Infof("[mux]receive stream queue full; closing rpc generation")
			connect.MessagePoolReturn(message)
			self.receiveBytes.release(len(message))
			self.closeWithError(errDeviceRpcReceiveLimit)
			return
		}
	}
}

func (self *deviceRpcMux) readMessage() (int, []byte, error) {
	if reader, ok := self.ws.(interface{ ReadPooledMessage() (int, []byte, error) }); ok {
		return reader.ReadPooledMessage()
	}
	kind, reader, err := self.ws.NextReader()
	if err != nil || kind != DeviceRpcWsBinary {
		return kind, nil, err
	}
	message, err := connect.MessagePoolReadAllLimit(reader, self.maxFrameBytes)
	return kind, message, err
}

func (self *deviceRpcMux) writeReadyMessages(writer interface{ WriteMessages([][]byte) error }, first []byte) error {
	messages := &self.writeMessages
	messages[0] = first
	count, total := 1, len(first)
	defer func() {
		for i, message := range messages[:count] {
			messages[i] = nil
			connect.MessagePoolReturn(message)
			self.sendBytes.release(len(message))
		}
	}()
drain:
	for count < len(messages) && total < 12*1024 {
		select {
		case <-self.ctx.Done():
			return io.ErrClosedPipe
		case message := <-self.send:
			messages[count] = message
			count++
			total += len(message)
		default:
			break drain
		}
	}
	if self.ctx.Err() != nil {
		return io.ErrClosedPipe
	}
	if self.writeTimeout > 0 {
		if err := self.ws.SetWriteDeadline(time.Now().Add(self.writeTimeout)); err != nil {
			return err
		}
	}
	return writer.WriteMessages(messages[:count])
}

// compile check that deviceRpcMuxConn conforms to net.Conn
var _ net.Conn = (*deviceRpcMuxConn)(nil)

type deviceRpcMuxConn struct {
	mux *deviceRpcMux
	tag uint8

	receive chan []byte

	readMu  sync.Mutex
	readMsg []byte // current pooled frame, nil when none
	readOff int    // next unread index into readMsg (starts at 1, past the tag)
}

// A connection that knows when its peer was last heard: a mux's stream.
type deviceRpcHeardConn interface {
	heardTime() time.Time
}

// When the peer was last heard, on any stream of the connection.
func (self *deviceRpcMuxConn) heardTime() time.Time {
	return self.mux.heardTime()
}

func newDeviceRpcMuxConn(mux *deviceRpcMux, tag uint8, settings *deviceRpcSettings) *deviceRpcMuxConn {
	return &deviceRpcMuxConn{
		mux:     mux,
		tag:     tag,
		receive: make(chan []byte, settings.MuxReceiveBufferSize),
	}
}

// Hands one complete reliable-stream fragment to its net/rpc reader without
// blocking the shared websocket receive loop. Refusal is terminal for the mux:
// dropping a fragment and continuing would silently corrupt the RPC stream.
func (self *deviceRpcMuxConn) pushReceive(message []byte) bool {
	select {
	case <-self.mux.ctx.Done():
		return false
	case self.receive <- message:
		return true
	default:
		return false
	}
}

// The most calls a client keeps in flight on this stream
// (deviceRpcClient.inFlight): a quarter of the frames the peer's receive queue
// holds, its MuxReceiveBufferSize, the same on both ends. A call's request is
// one frame up to the client's 4-KiB write buffer and at most three past it
// (what the buffer held, the rest written through, and gob's type
// descriptors before them), so the requests of the calls in flight always fit
// the queue while the peer serves none. At least one.
func (self *deviceRpcMuxConn) maxCallsInFlight() int {
	return max(1, cap(self.receive)/4)
}

// drainReceive returns any buffered pooled frames to the pool. Only safe to
// call once readLoop (the sole producer) has stopped pushing.
func (self *deviceRpcMuxConn) drainReceive() {
	for {
		select {
		case message := <-self.receive:
			connect.MessagePoolReturn(message)
			self.mux.receiveBytes.release(len(message))
		default:
			return
		}
	}
}

func (self *deviceRpcMuxConn) releaseCurrentReceive() {
	self.readMu.Lock()
	defer self.readMu.Unlock()
	if self.readMsg == nil {
		return
	}
	self.mux.receiveBytes.release(len(self.readMsg))
	connect.MessagePoolReturn(self.readMsg)
	self.readMsg = nil
	self.readOff = 0
}

func (self *deviceRpcMuxConn) Read(p []byte) (int, error) {
	self.readMu.Lock()
	defer self.readMu.Unlock()

	for self.readMsg == nil || self.readOff >= len(self.readMsg) {
		if self.readMsg != nil {
			self.mux.receiveBytes.release(len(self.readMsg))
			connect.MessagePoolReturn(self.readMsg)
			self.readMsg = nil
		}
		select {
		case <-self.mux.ctx.Done():
			return 0, self.mux.endError(io.EOF)
		case message := <-self.receive:
			self.readMsg = message
			self.readOff = 1 // skip the tag byte
		}
	}

	n := copy(p, self.readMsg[self.readOff:])
	self.readOff += n
	if self.readOff >= len(self.readMsg) {
		self.mux.receiveBytes.release(len(self.readMsg))
		connect.MessagePoolReturn(self.readMsg)
		self.readMsg = nil
	}
	return n, nil
}

func (self *deviceRpcMuxConn) Write(p []byte) (int, error) {
	return self.write(p, nil)
}

// beforeSend is an optional private test barrier borrowing the admitted frame;
// it runs outside locks at the actual producer-to-queue ownership transition.
func (self *deviceRpcMuxConn) write(p []byte, beforeSend func([]byte)) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	frameByteCount := 1 + len(p)
	if self.mux.maxFrameBytes < int64(frameByteCount) {
		err := fmt.Errorf("device rpc frame exceeds %d-byte limit", self.mux.maxFrameBytes)
		self.mux.closeWithError(err)
		return 0, err
	}
	admitted := func() bool {
		self.mux.stateLock.Lock()
		defer self.mux.stateLock.Unlock()
		if self.mux.sendClosed {
			return false
		}
		self.mux.senders.Add(1)
		return true
	}()
	if !admitted {
		return 0, self.mux.endError(io.ErrClosedPipe)
	}
	defer self.mux.senders.Done()
	if !self.mux.sendBytes.acquire(self.mux.ctx, frameByteCount) {
		return 0, self.mux.endError(io.ErrClosedPipe)
	}
	b := connect.MessagePoolGet(frameByteCount)
	b[0] = self.tag
	copy(b[1:], p)
	if beforeSend != nil {
		beforeSend(b)
	}
	select {
	case <-self.mux.ctx.Done():
		connect.MessagePoolReturn(b)
		self.mux.sendBytes.release(len(b))
		return 0, self.mux.endError(io.ErrClosedPipe)
	case self.mux.send <- b:
		return len(p), nil
	}
}

// Close tears down the whole mux. The two streams share one connection, so the
// rpc session ending on either stream ends both, matching the prior behavior
// where closing the rpc client closed the connection.
func (self *deviceRpcMuxConn) Close() error {
	self.mux.close()
	return nil
}

func (self *deviceRpcMuxConn) LocalAddr() net.Addr  { return self.mux.ws.LocalAddr() }
func (self *deviceRpcMuxConn) RemoteAddr() net.Addr { return self.mux.ws.RemoteAddr() }

// net/rpc does not use deadlines; liveness is handled at the websocket layer.
func (self *deviceRpcMuxConn) SetDeadline(t time.Time) error      { return nil }
func (self *deviceRpcMuxConn) SetReadDeadline(t time.Time) error  { return nil }
func (self *deviceRpcMuxConn) SetWriteDeadline(t time.Time) error { return nil }

// DeviceRpcKeyMaterial is the self-signed material for a single rpc session.
// The PEM values are Go-generated strings handed to the app verbatim. The app
// (and the network extension) must treat them as opaque and pass them back
// unchanged — all encoding/decoding lives here in the SDK.
type DeviceRpcKeyMaterial struct {
	serverPem     string // server certificate + private key
	serverCertPem string // server certificate (public)
	clientPem     string // client certificate + private key
	clientCertPem string // client certificate (public)
}

// GetServerPem returns the server certificate plus private key the listener
// presents; pass to DeviceLocal.SetRpcServer (or NewWebsocketDeviceRpcListener).
func (self *DeviceRpcKeyMaterial) GetServerPem() string {
	return self.serverPem
}

// GetServerCertPem returns the server certificate (public) the dialer pins;
// pass to DeviceRemote.SetRpcServer (or NewWebsocketDeviceRpcDialer).
func (self *DeviceRpcKeyMaterial) GetServerCertPem() string {
	return self.serverCertPem
}

// GetClientPem returns the client certificate plus private key the dialer
// presents (mTLS); pass to DeviceRemote.SetRpcServer (or
// NewWebsocketDeviceRpcDialer). The client private key must stay on the client
// and never be transferred to the server side.
func (self *DeviceRpcKeyMaterial) GetClientPem() string {
	return self.clientPem
}

// GetClientCertPem returns the client certificate (public) the listener pins;
// pass to DeviceLocal.SetRpcServer (or NewWebsocketDeviceRpcListener). This is
// the only client value safe to transfer to the server side.
func (self *DeviceRpcKeyMaterial) GetClientCertPem() string {
	return self.clientCertPem
}

// GenerateDeviceRpcKeyMaterial creates fresh self-signed server and client
// keypairs for a single rpc session (mTLS). Apps generate this per vpn session
// so each session uses unique key material. The return is a struct (rather than
// multiple values) so it can be bound to gomobile.
func GenerateDeviceRpcKeyMaterial() (*DeviceRpcKeyMaterial, error) {
	serverCertPem, serverKeyPem, err := generateSelfSignedCert()
	if err != nil {
		return nil, err
	}
	clientCertPem, clientKeyPem, err := generateSelfSignedCert()
	if err != nil {
		return nil, err
	}
	return &DeviceRpcKeyMaterial{
		serverPem:     string(serverCertPem) + string(serverKeyPem),
		serverCertPem: string(serverCertPem),
		clientPem:     string(clientCertPem) + string(clientKeyPem),
		clientCertPem: string(clientCertPem),
	}, nil
}

func generateSelfSignedCert() (certPem []byte, keyPem []byte, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}

	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serialNumber, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, nil, err
	}

	now := time.Now()
	template := x509.Certificate{
		SerialNumber: serialNumber,
		Subject:      pkix.Name{CommonName: "urnetwork device rpc"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		// loopback SANs keep the certificate well-formed; pinning matches the
		// exact certificate, not the names
		DNSNames:    []string{"localhost"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}

	certDer, err := x509.CreateCertificate(rand.Reader, &template, &template, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	keyDer, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, nil, err
	}

	certPem = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDer})
	keyPem = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDer})
	return certPem, keyPem, nil
}

// pinVerifier returns a tls VerifyPeerCertificate that requires the peer's leaf
// certificate to exactly match pinned.
func pinVerifier(pinned *x509.Certificate) func([][]byte, [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return fmt.Errorf("no peer certificate presented")
		}
		if !bytes.Equal(rawCerts[0], pinned.Raw) {
			return fmt.Errorf("peer certificate does not match pin")
		}
		return nil
	}
}

func parsePinnedCert(certPem []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(certPem)
	if block == nil {
		return nil, fmt.Errorf("invalid certificate PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

// clientTlsConfig builds a client tls.Config that pins the server certificate in
// serverCertPem and, when clientPem is non-empty, presents it as the client
// identity (mTLS).
func clientTlsConfig(log connect.Logger, serverCertPem string, clientPem string) (*tls.Config, error) {
	pinned, err := parsePinnedCert([]byte(serverCertPem))
	if err != nil {
		log.Infof("[dr]client tls: server cert pin parse err (serverCertPem len=%d) = %s", len(serverCertPem), err)
		return nil, err
	}
	config := &tls.Config{
		// server pinning is enforced by VerifyPeerCertificate
		InsecureSkipVerify:    true,
		VerifyPeerCertificate: pinVerifier(pinned),
		// both ends are this sdk, which has spoken TLS 1.3 since Go 1.13
		MinVersion: tls.VersionTLS13,
	}
	if len(clientPem) != 0 {
		cert, err := tls.X509KeyPair([]byte(clientPem), []byte(clientPem))
		if err != nil {
			log.Infof("[dr]client tls: client keypair err (clientPem len=%d) = %s", len(clientPem), err)
			return nil, err
		}
		config.Certificates = []tls.Certificate{cert}
	}
	return config, nil
}

// serverTlsConfig builds a server tls.Config presenting serverPem and, when
// clientCertPem is non-empty, requiring and pinning that client certificate (mTLS).
func serverTlsConfig(log connect.Logger, serverPem string, clientCertPem string) (*tls.Config, error) {
	cert, err := tls.X509KeyPair([]byte(serverPem), []byte(serverPem))
	if err != nil {
		log.Infof("[dlrpc]server tls: server keypair err (serverPem len=%d) = %s", len(serverPem), err)
		return nil, err
	}
	config := &tls.Config{
		Certificates: []tls.Certificate{cert},
		// both ends are this sdk, which has spoken TLS 1.3 since Go 1.13
		MinVersion: tls.VersionTLS13,
	}
	if len(clientCertPem) != 0 {
		pinned, err := parsePinnedCert([]byte(clientCertPem))
		if err != nil {
			log.Infof("[dlrpc]server tls: client cert pin parse err (clientCertPem len=%d) = %s", len(clientCertPem), err)
			return nil, err
		}
		// require a client cert and pin it exactly via VerifyPeerCertificate
		config.ClientAuth = tls.RequireAnyClientCert
		config.VerifyPeerCertificate = pinVerifier(pinned)
	}
	return config, nil
}

// deviceRpcKeepAliveConfig enables OS-level TCP keepalive on the underlying
// connection so a dead peer is reaped by the kernel even when the websocket
// ping/pong layer is disabled (KeepAliveTimeout == 0). When the keepalive
// settings are positive the probe cadence matches the prior raw-TCP transport;
// otherwise the connection falls back to the OS default keepalive parameters.
func deviceRpcKeepAliveConfig(settings *deviceRpcSettings) net.KeepAliveConfig {
	config := net.KeepAliveConfig{Enable: true}
	if 0 < settings.KeepAliveTimeout && 0 < settings.KeepAliveRetryCount {
		interval := settings.KeepAliveTimeout / time.Duration(2*settings.KeepAliveRetryCount)
		config.Idle = interval
		config.Interval = interval
		config.Count = settings.KeepAliveRetryCount
	}
	return config
}

// compile check that WebsocketDeviceRpcDialer conforms to deviceRpcDialer
var _ deviceRpcDialer = (*WebsocketDeviceRpcDialer)(nil)

// Concurrent dials share one failure streak, ending at each successful
// handshake. The address and settings must remain unchanged while dialing.
type WebsocketDeviceRpcDialer struct {
	address      *DeviceRemoteAddress
	tlsConfig    *tls.Config
	tlsConfigErr error
	useMtls      bool
	dialFailed   atomic.Bool
	settings     *deviceRpcSettings
	log          connect.Logger
}

// NewWebsocketDeviceRpcDialer dials the device local at address. If
// serverCertPem is empty the connection is unencrypted (ws://); otherwise it is
// wss:// and the server must present exactly serverCertPem. When clientPem is
// non-empty it is presented as the client identity (mTLS). These are the
// GetClientPem / GetServerCertPem values from GenerateDeviceRpcKeyMaterial.
func NewWebsocketDeviceRpcDialer(address *DeviceRemoteAddress, clientPem string, serverCertPem string, settings *deviceRpcSettings) *WebsocketDeviceRpcDialer {
	log := settings.logger()
	var tlsConfig *tls.Config
	var tlsConfigErr error
	if len(serverCertPem) != 0 {
		// The identity and pin are immutable for the lifetime of a dialer.
		// Parsing them once avoids repeating PEM, ASN.1, and private-key work
		// on every reconnect; gorilla clones the config before each handshake.
		tlsConfig, tlsConfigErr = clientTlsConfig(log, serverCertPem, clientPem)
	}
	return &WebsocketDeviceRpcDialer{
		address:      address,
		tlsConfig:    tlsConfig,
		tlsConfigErr: tlsConfigErr,
		useMtls:      len(serverCertPem) != 0 && len(clientPem) != 0,
		settings:     settings,
		log:          log,
	}
}

// Opens the websocket over a socket with the configured timeout and keepalive.
func (self *WebsocketDeviceRpcDialer) Dial(ctx context.Context) (net.Conn, net.Conn, error) {
	// dial the raw TCP conn with OS-level keepalive enabled; gorilla wraps this
	// conn with TLS for wss, so keepalive persists under encryption.
	netDialer := &net.Dialer{
		Timeout:         self.settings.RpcConnectTimeout,
		KeepAliveConfig: deviceRpcKeepAliveConfig(self.settings),
	}
	return self.dialWithDefault(ctx, netDialer.DialContext, resolveDeviceRpcDefaultAddress)
}

// Uses the same handshake and mux lifecycle with a supplied connector. An
// in-memory test connector can use the fixed authority without opening a port.
func (self *WebsocketDeviceRpcDialer) dial(ctx context.Context, netDialContext func(context.Context, string, string) (net.Conn, error)) (net.Conn, net.Conn, error) {
	return self.dialWithDefault(ctx, netDialContext, func() string { return deviceRpcDefaultAddress })
}

// Resolves the default after verifying that the dial can proceed.
func (self *WebsocketDeviceRpcDialer) dialWithDefault(
	ctx context.Context,
	netDialContext func(context.Context, string, string) (net.Conn, error),
	defaultHostPort func() string,
) (net.Conn, net.Conn, error) {
	dialer := &websocket.Dialer{
		HandshakeTimeout: self.settings.RpcConnectTimeout,
		NetDialContext:   netDialContext,
	}
	if self.tlsConfigErr != nil {
		return nil, nil, self.tlsConfigErr
	}
	var hostPort string
	if self.address != nil {
		hostPort = self.address.HostPort()
	} else {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		hostPort = defaultHostPort()
	}
	scheme := "ws"
	if self.tlsConfig != nil {
		dialer.TLSClientConfig = self.tlsConfig
		scheme = "wss"
	}
	u := url.URL{Scheme: scheme, Host: hostPort, Path: "/"}

	if self.log.V(2).Enabled() {
		self.log.Infof("[dr]dial %s (mtls=%t)", u.String(), self.useMtls)
	}
	carrier, err := connect.DialH1Messages(ctx, u.String(), nil, dialer, connect.H1FramerXlProtocol, int(self.settings.maxFrameBytes()), self.settings.EnableH1Plus && self.useMtls, self.settings.H1PlusStats)
	if err != nil {
		// Reserve the outage before calling the external logger. Error text
		// can change without recovery, and another Dial may finish meanwhile.
		if !self.dialFailed.Swap(true) {
			self.log.Infof("[dr]dial %s err = %s", u.String(), err)
		}
		return nil, nil, err
	}
	self.dialFailed.Store(false)
	self.log.Infof("[dr]dial %s connected", u.String())
	mux := newDeviceRpcMux(ctx, carrier.(deviceRpcWs), self.settings)
	return mux.conns[deviceRpcStreamForward], mux.conns[deviceRpcStreamReverse], nil
}

// compile check that WebsocketDeviceRpcListener conforms to deviceRpcListener
var _ deviceRpcListener = (*WebsocketDeviceRpcListener)(nil)

type WebsocketDeviceRpcListener struct {
	ctx    context.Context
	cancel context.CancelFunc

	address       *DeviceRemoteAddress
	serverPem     string // server identity to present (cert+key); empty => unencrypted
	clientCertPem string // client cert to require + pin (mTLS); optional
	settings      *deviceRpcSettings
	log           connect.Logger

	upgrader websocket.Upgrader

	stateLock  sync.Mutex
	started    bool
	closed     bool
	httpServer *http.Server

	accepts  chan *deviceRpcMux
	serveErr chan error
}

// NewWebsocketDeviceRpcListener listens for device remotes at address. If
// serverPem is empty the server is unencrypted (http/ws://); otherwise it serves
// wss:// presenting the certificate+key in serverPem. When clientCertPem is
// non-empty the server requires and pins that client certificate (mTLS). These
// are the GetServerPem / GetClientCertPem values from GenerateDeviceRpcKeyMaterial.
func NewWebsocketDeviceRpcListener(address *DeviceRemoteAddress, serverPem string, clientCertPem string, settings *deviceRpcSettings) *WebsocketDeviceRpcListener {
	ctx, cancel := context.WithCancel(context.Background())
	return &WebsocketDeviceRpcListener{
		ctx:           ctx,
		cancel:        cancel,
		log:           settings.logger(),
		address:       address,
		serverPem:     serverPem,
		clientCertPem: clientCertPem,
		settings:      settings,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(*http.Request) bool { return true },
		},
		accepts:  make(chan *deviceRpcMux),
		serveErr: make(chan error, 1),
	}
}

func (self *WebsocketDeviceRpcListener) ensureStarted() error {
	return self.ensureStartedFor(self.ctx)
}

// Admits startup only while the accept caller still needs the listener.
func (self *WebsocketDeviceRpcListener) ensureStartedFor(ctx context.Context) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.closed {
		return fmt.Errorf("listener closed")
	}
	if self.started {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// drop any serve error left by a previous listener generation so a fresh
	// listen does not immediately resurface a stale failure.
	select {
	case <-self.serveErr:
	default:
	}

	// listen with OS-level keepalive enabled on accepted connections so a dead
	// peer is reaped by the kernel even when the websocket ping layer is off.
	listenConfig := &net.ListenConfig{
		KeepAliveConfig: deviceRpcKeepAliveConfig(self.settings),
	}
	hostPort := deviceRpcHostPort(self.address)
	netListener, err := listenConfig.Listen(self.ctx, "tcp", hostPort)
	if err != nil {
		self.log.Infof("[dlrpc]listen %s err = %s", hostPort, err)
		return err
	}

	serveMux := http.NewServeMux()
	serveMux.HandleFunc("/", self.handle)
	self.httpServer = &http.Server{
		Handler:           serveMux,
		ReadHeaderTimeout: self.settings.RpcConnectTimeout,
		MaxHeaderBytes:    32 * 1024,
		// handshake/connection failures on this localhost listener are not
		// actionable and a misconfigured client should not spam logs
		ErrorLog: log.New(io.Discard, "", 0),
	}

	useTls := len(self.serverPem) != 0
	if useTls {
		tlsConfig, err := serverTlsConfig(self.log, self.serverPem, self.clientCertPem)
		if err != nil {
			netListener.Close()
			return err
		}
		self.httpServer.TLSConfig = tlsConfig
	}

	self.log.Infof("[dlrpc]listen %s (tls=%t mtls=%t)", hostPort, useTls, len(self.clientCertPem) != 0)
	self.started = true
	// capture the server locally: after a serve error we clear self.httpServer
	// so a later generation can rebind, and this goroutine must not observe that
	// reassignment.
	httpServer := self.httpServer
	go func() {
		var serveErr error
		if useTls {
			serveErr = httpServer.ServeTLS(netListener, "", "")
		} else {
			serveErr = httpServer.Serve(netListener)
		}
		// http.Server.Serve has already closed netListener on return. unless the
		// listener was closed intentionally, allow the next Accept to rebind a
		// fresh listener instead of wedging on the dead one.
		self.stateLock.Lock()
		if !self.closed {
			self.started = false
			self.httpServer = nil
		}
		self.stateLock.Unlock()
		select {
		case self.serveErr <- serveErr:
		default:
		}
	}()
	return nil
}

func (self *WebsocketDeviceRpcListener) handle(w http.ResponseWriter, r *http.Request) {
	var ws deviceRpcWs
	var err error
	if connect.IsFramedUpgrade(r, connect.H1FramerXlProtocol) {
		if !self.settings.EnableH1Plus || !connect.H1PlusAvailable() {
			http.Error(w, "upgrade unavailable", http.StatusUpgradeRequired)
			return
		}
		// The listener's TLS handshake already verifies the exact client
		// certificate pin. Never add an unauthenticated raw upgrade locally.
		if self.clientCertPem == "" || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if err = connect.ValidateFramedUpgradeRequest(r, connect.H1FramerXlProtocol); err != nil {
			http.Error(w, "invalid upgrade", http.StatusBadRequest)
			return
		}
		conn, upgradeErr := connect.AcceptFramedUpgrade(w, r, connect.H1FramerXlProtocol, self.settings.RpcConnectTimeout)
		if upgradeErr != nil {
			return
		}
		ws, err = connect.NewFramedMessageConn(conn, connect.H1FramerXlProtocol, int(self.settings.maxFrameBytes()), self.settings.H1PlusStats)
		if err != nil {
			conn.Close()
			return
		}
	} else {
		ws, err = self.upgrader.Upgrade(w, r, nil)
	}
	if err != nil {
		self.log.Infof("[dlrpc]ws upgrade err = %s", err)
		return
	}
	self.log.Infof("[dlrpc]accept from %s", ws.RemoteAddr())
	// the mux owns the websocket; it lives until torn down by the accepting
	// DeviceLocalRpc or by the listener being closed.
	mux := newDeviceRpcMux(self.ctx, ws, self.settings)
	select {
	case self.accepts <- mux:
	case <-self.ctx.Done():
		mux.close()
	}
}

func (self *WebsocketDeviceRpcListener) Accept(ctx context.Context) (net.Conn, net.Conn, error) {
	if err := self.ensureStartedFor(ctx); err != nil {
		return nil, nil, err
	}
	select {
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-self.ctx.Done():
		return nil, nil, fmt.Errorf("listener closed")
	case err := <-self.serveErr:
		return nil, nil, err
	case mux := <-self.accepts:
		return mux.conns[deviceRpcStreamForward], mux.conns[deviceRpcStreamReverse], nil
	}
}

func (self *WebsocketDeviceRpcListener) Close() error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	if self.closed {
		return nil
	}
	self.closed = true
	self.cancel()
	if self.httpServer != nil {
		return self.httpServer.Close()
	}
	return nil
}
