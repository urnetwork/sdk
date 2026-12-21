package sdk

// The memory a log upload holds while it zips and posts (owner 2026-12-20:
// count, wait, one writer; owner 2026-12-21: count the post like a dial;
// owner 2026-12-19: count all, limit the big).
//
// The zip's deflate writer is the upload's large allocation: at archive/zip's
// level, 748,160 bytes when made and a history of 327,680 more on its first
// entry (compress/flate's fast encoder), beside the zip's own write buffer and
// the read buffer of the entry being written. No ledger held it, and on the
// iOS packet tunnel's 32-MiB target it is about the whole connect ledger.
//
// So one upload makes one deflate writer, its own, and resets it for each
// entry (newSharedDeflateZipWriter), rather than taking archive/zip's
// process-wide pool's: that one was the upload's only writer too, as each
// entry took back the one the entry before it returned, but at the upload's
// end the pool kept it and its history, counted nowhere, until the second
// collection after it. The log export and the diagnostic bundle write their
// zips the same way.
//
// And where the upload runs on a device with a ledger
// (DeviceLocal.UploadLogs), its zip waits for its memory in the device's
// connect ledger before it plans and makes the writer, as large work
// (connect.ReserveLargeWorkMemory), and gives it back once the zip is
// written, failed or not. The connect ledger is the control plane's, where
// every API operation counts and its large ones wait; the upload ends in an
// API post. That ledger is 1 MiB at 32 MiB, so the zip holds all of it and
// counts the rest beside it, and the carrier dials and the API answers that
// want room in it wait while it zips.
//
// The post that follows (Api.postLogsZip) streams the zip from its file over a
// connection of its own: the api's stream transport (connect
// HttpPostStreamWithStrategyRaw) is a client for one request, so every post
// dials and makes a TLS handshake, and the connection's buffers live until it
// returns. It was counted nowhere. So the post holds, in the same ledger, the measures of the strategy's API
// work (connect ClientStrategySettings): its connection's
// ApiTlsHandshakeMemoryByteCount, the TLS 1.3 handshake with the hybrid key
// share and the HTTP/2 setup, as a dial holds it, and beside it its stream's
// ApiRequestMemoryByteCount, as a request counts its own: the stream, its TLS
// records, goroutines and answer.
//   - Before it dials it waits for the handshake's memory as large work
//     (connect.ReserveLargeWorkMemory), holding nothing, and counts the
//     stream's, small work, from then until it returns.
//   - Once its connection is up (httptrace GotConn) the handshake's
//     reservation becomes a count of the same size. The connection stays the
//     post's, and its HTTP/2 setup is live until the post returns: a loopback
//     TLS HTTP/2 post held 66,120 B of heap while it streamed (the framer's
//     write buffer 18,432 B, the body scratch 16,384 B, bufio's 8 KiB) and two
//     goroutines beside its own, more than the stream's count alone. But a
//     stream is small work: it holds no room and no turn of the ledger, so a
//     slow upload never holds back the carrier dials, over the memory
//     backstop's line too, for as long as it takes on the network.
//   - Both go back when the post returns, done, failed or canceled, before its
//     callback runs, so a callback that uploads again never waits on room its
//     own post holds.
//
// The zip's memory goes back before the post waits, and the post holds
// nothing while it waits, so an upload never waits for room while it holds
// some (no hold and wait), and what it holds waits on nothing in the ledger.
// The zip's wait ends with the device's context, the post's with the device's
// or the api's, and the error that ends a wait ends the upload or the post,
// with nothing held.
//
// A process with no device, or a device with no ledger (no memory target, a
// desktop), zips and posts at once, counted nowhere: the platforms differ only
// by their budgets.

import (
	"archive/zip"
	"compress/flate"
	"context"
	"io"
	"net/http/httptrace"
	"sync"

	"github.com/urnetwork/connect"
)

// The deflate level of every entry: archive/zip's own (its pooled
// compressor's flate.NewWriter(w, 5)), so the zips are what they were.
const uploadLogsDeflateLevel = 5

// What one upload's zip holds at most while it writes: its deflate writer at
// uploadLogsDeflateLevel and the writer's history (748,160 and 327,680
// bytes), the zip's write buffer with its writer (4,160) and the read buffer
// of the entry being written (4,096), measured cold by
// TestUploadLogsZipMemoryIsTheZipsWriterAndBuffers.
const uploadLogsZipMemoryByteCount ByteCount = 748160 + 327680 + 4160 + 4096

// Where an upload's zip and post wait for their memory: the ledger, the
// backstop whose turns they take over its line, the context the waits end
// with, and what the post holds. A nil memory, or one without a ledger, zips
// and posts at once.
type uploadLogsMemory struct {
	ctx      context.Context
	ledger   *connect.TransferMemoryBudget
	backstop *connect.MemoryBackstop
	// what the post holds for its connection's handshake
	// (ClientStrategySettings.ApiTlsHandshakeMemoryByteCount) and for its
	// stream (ApiRequestMemoryByteCount)
	postHandshakeByteCount ByteCount
	postStreamByteCount    ByteCount
}

// An upload's memory in ledger, with backstop's turns over its line, whose
// waits end with ctx. The post's sizes are the strategy's defaults, which the
// stream transport is built on too.
func newUploadLogsMemory(ctx context.Context, ledger *connect.TransferMemoryBudget, backstop *connect.MemoryBackstop) *uploadLogsMemory {
	settings := connect.DefaultClientStrategySettings()
	return &uploadLogsMemory{
		ctx:                    ctx,
		ledger:                 ledger,
		backstop:               backstop,
		postHandshakeByteCount: max(0, settings.ApiTlsHandshakeMemoryByteCount),
		postStreamByteCount:    max(0, settings.ApiRequestMemoryByteCount),
	}
}

// The device's connect ledger and backstop, for an upload that runs on the
// device; the waits end when the device closes.
func (self *DeviceLocal) uploadLogsMemory() *uploadLogsMemory {
	return newUploadLogsMemory(self.ctx, self.transferMemory.dialBudget(), self.transferMemory.memoryBackstop())
}

// Waits for the zip's memory, as large work, and returns its release, which
// may be called more than once; or the error that ended the wait, with
// nothing held.
func (self *uploadLogsMemory) reserve() (release func(), err error) {
	if self == nil || self.ledger == nil {
		return func() {}, nil
	}
	return connect.ReserveLargeWorkMemory(self.ctx, self.ledger, self.backstop, uploadLogsZipMemoryByteCount)
}

// httpPostStreamRaw, holding the post's memory while each call runs (see the
// file header). A nil memory, or one without a ledger, returns it as it is.
func (self *uploadLogsMemory) countPost(httpPostStreamRaw connect.HttpPostStreamRawFunction) connect.HttpPostStreamRawFunction {
	if self == nil || self.ledger == nil {
		return httpPostStreamRaw
	}
	return func(ctx context.Context, requestUrl string, body io.Reader, byJwt string) ([]byte, error) {
		postCtx, release, err := self.reservePost(ctx)
		if err != nil {
			return nil, err
		}
		// given back on every way out, a panic too, before the post's
		// callback runs
		defer release()
		return httpPostStreamRaw(postCtx, requestUrl, body, byJwt)
	}
}

// Waits for the post's memory within ctx and the memory's own context, as the
// file header says, and returns ctx with the trace that turns the handshake's
// reservation into a count once the connection is up, and the release, which
// gives back all of it and may be called more than once; or the error that
// ended the wait, with nothing held.
func (self *uploadLogsMemory) reservePost(ctx context.Context) (postCtx context.Context, release func(), err error) {
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(self.ctx, cancel)
	defer stop()
	releaseHandshake, err := connect.ReserveLargeWorkMemory(waitCtx, self.ledger, self.backstop, self.postHandshakeByteCount)
	if err != nil {
		return ctx, func() {}, err
	}
	self.ledger.Count(self.postStreamByteCount)
	post := &uploadLogsPostMemory{
		memory:           self,
		releaseHandshake: releaseHandshake,
	}
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: post.gotConn}), post.release, nil
}

// What one post holds in its upload's ledger (reservePost). Safe for
// concurrent use.
type uploadLogsPostMemory struct {
	memory *uploadLogsMemory
	// gives back the handshake's reservation; may be called more than once
	releaseHandshake func()

	stateLock sync.Mutex
	// the handshake's reservation became a count
	connected bool
	released  bool
}

// The post's connection is up: its handshake's reservation becomes a count of
// the same size, counted before the reservation goes so the ledger never
// shows less. A later connection of the post, one net/http dials again when
// its first was refused before it carried the stream, is covered by the count.
func (self *uploadLogsPostMemory) gotConn(httptrace.GotConnInfo) {
	converted := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.connected || self.released {
			return false
		}
		self.connected = true
		// the ledger calls back nothing
		self.memory.ledger.Count(self.memory.postHandshakeByteCount)
		return true
	}()
	if converted {
		self.releaseHandshake()
	}
}

// The post returned: what it holds goes back. Safe to call more than once.
func (self *uploadLogsPostMemory) release() {
	connected, released := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		released := self.released
		self.released = true
		return self.connected, released
	}()
	if released {
		return
	}
	self.releaseHandshake()
	if connected {
		self.memory.ledger.Uncount(self.memory.postHandshakeByteCount)
	}
	self.memory.ledger.Uncount(self.memory.postStreamByteCount)
}

// A zip writer to w whose deflate entries share one deflate writer, made at
// the first and reset for each after it, and dropped with the zip writer.
// Its entries are written one at a time, as a zip.Writer's always are.
func newSharedDeflateZipWriter(w io.Writer) *zip.Writer {
	zipWriter := zip.NewWriter(w)
	var deflateWriter *flate.Writer
	zipWriter.RegisterCompressor(zip.Deflate, func(entryWriter io.Writer) (io.WriteCloser, error) {
		if deflateWriter == nil {
			var err error
			deflateWriter, err = flate.NewWriter(entryWriter, uploadLogsDeflateLevel)
			if err != nil {
				return nil, err
			}
		} else {
			deflateWriter.Reset(entryWriter)
		}
		// the zip closes it at the entry's end, which flushes the entry's
		// last block into entryWriter and closes nothing under it
		return deflateWriter, nil
	})
	return zipWriter
}
