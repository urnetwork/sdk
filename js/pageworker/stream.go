//go:build js && wasm

// Byte streams between two Go programs of one Worker, each a net.Conn. A program can't wait inside the other's call, and a
// call back and forth would grow the browser's stack, so a stream goes over a message channel, which hands each message
// over in a turn of its own:
//
//	an ArrayBuffer   a piece of the stream
//	a number         how many bytes the other side's reader took. A writer waits while a window's worth is not taken
//	null             the end: what came before it is still read
//
// A program that ends sends no null, so whoever starts it says so (Link.Ended).

package pageworker

import (
	"context"
	"errors"
	"net"
	"sync"
	"syscall/js"
)

const (
	streamPieceByteCount  = 64 * 1024
	streamWindowByteCount = 1024 * 1024
)

// The global functions that the page's program and another one take each other's streams by: the store's, and the one of
// the person's own cloud.
const (
	PageFunctionName      = "urnetworkSidecarPageConnect"
	StoreFunctionName     = "urnetworkSidecarStoreConnect"
	PageCloudFunctionName = "urnetworkSidecarPageCloudConnect"
	CloudFunctionName     = "urnetworkSidecarCloudConnect"
)

// The other program isn't there.
var ErrLinkEnded = errors.New("page worker: the other program isn't running")

// This program's streams to one other program. Safe for concurrent use.
type Link struct {
	// the global function that the other program takes a stream's port by
	other string

	stateLock sync.Mutex
	streams   map[*stream]bool
}

// A link to the program that takes streams by the global function other.
func NewLink(other string) *Link {
	return &Link{other: other, streams: map[*stream]bool{}}
}

// Takes the other program's streams by the global function own, each served on a goroutine of its own.
func (self *Link) Serve(own string, serve func(conn net.Conn)) {
	js.Global().Set(own, js.FuncOf(func(_ js.Value, args []js.Value) any {
		conn := self.add(args[0])
		go serve(conn)
		return nil
	}))
}

// Opens a stream to the other program, which has to run.
func (self *Link) Dial(ctx context.Context) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	take := js.Global().Get(self.other)
	if take.Type() != js.TypeFunction {
		return nil, ErrLinkEnded
	}
	channel := js.Global().Get("MessageChannel").New()
	conn := self.add(channel.Get("port1"))
	take.Invoke(channel.Get("port2"))
	return conn, nil
}

// Ends every stream, for a program that is gone, and takes its function away.
func (self *Link) Ended() {
	js.Global().Delete(self.other)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	for stream := range self.streams {
		stream.end()
	}
}

// This program's end of the stream over port.
func (self *Link) add(port js.Value) net.Conn {
	conn, inner := net.Pipe()
	added := &stream{port: port, inner: inner, changed: make(chan struct{}, 1), took: make(chan struct{}, 1)}
	self.stateLock.Lock()
	self.streams[added] = true
	self.stateLock.Unlock()
	added.receive = js.FuncOf(added.received)
	port.Set("onmessage", added.receive)
	var both sync.WaitGroup
	both.Go(added.read)
	both.Go(added.write)
	go func() {
		both.Wait()
		port.Set("onmessage", js.Null())
		port.Call("close")
		added.receive.Release()
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.streams, added)
	}()
	return conn
}

// One stream: what its port brings goes into inner, and what inner's other end writes goes to its port.
type stream struct {
	port    js.Value
	inner   net.Conn
	receive js.Func
	// one waiting mark each: pieces or their end came, and the other side took some or is gone
	changed chan struct{}
	took    chan struct{}

	stateLock sync.Mutex
	pieces    [][]byte
	ended     bool
	// sent, and not taken yet
	waitingByteCount int
}

// One message of the port's, on the event loop: it only notes it.
func (self *stream) received(_ js.Value, args []js.Value) any {
	data := args[0].Get("data")
	switch data.Type() {
	case js.TypeNull:
		self.end()
	case js.TypeNumber:
		self.stateLock.Lock()
		self.waitingByteCount -= data.Int()
		self.stateLock.Unlock()
		mark(self.took)
	default:
		piece, ok := BytesFromJs(data)
		if !ok {
			return nil
		}
		self.stateLock.Lock()
		self.pieces = append(self.pieces, piece)
		self.stateLock.Unlock()
		mark(self.changed)
	}
	return nil
}

// Nothing more comes.
func (self *stream) end() {
	self.stateLock.Lock()
	self.ended = true
	self.stateLock.Unlock()
	mark(self.changed)
	mark(self.took)
}

func mark(changed chan struct{}) {
	select {
	case changed <- struct{}{}:
	default:
	}
}

// Hands on what came, until its end or until this side closed.
func (self *stream) read() {
	defer self.inner.Close()
	for {
		self.stateLock.Lock()
		pieces, ended := self.pieces, self.ended
		self.pieces = nil
		self.stateLock.Unlock()
		for _, piece := range pieces {
			if _, err := self.inner.Write(piece); err != nil {
				return
			}
			self.port.Call("postMessage", len(piece))
		}
		if ended {
			return
		}
		<-self.changed
	}
}

// Sends what this side writes, until it closes or the other side is gone.
func (self *stream) write() {
	// read waits for pieces that may never come
	defer self.end()
	defer self.port.Call("postMessage", js.Null())
	piece := make([]byte, streamPieceByteCount)
	for {
		n, err := self.inner.Read(piece)
		if err != nil || !self.room(n) {
			return
		}
		buffer := BytesToJs(piece[:n]).Get("buffer")
		self.port.Call("postMessage", buffer, []any{buffer})
	}
}

// Waits until n more bytes may go, false once the other side is gone.
func (self *stream) room(n int) bool {
	for {
		self.stateLock.Lock()
		ended := self.ended
		fits := self.waitingByteCount == 0 || self.waitingByteCount+n <= streamWindowByteCount
		if fits {
			self.waitingByteCount += n
		}
		self.stateLock.Unlock()
		if ended || fits {
			return !ended
		}
		<-self.took
	}
}
