package sdk

// The memory a log upload holds while it zips (owner 2026-12-20: count, wait,
// one writer; owner 2026-12-19: count all, limit the big).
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
// want room in it wait while it zips. The post that follows streams the zip
// from its file through its own connection and holds no room. A process with
// no device, or a device with no ledger (no memory target, a desktop), zips
// at once, counted nowhere: the platforms differ only by their budgets.

import (
	"archive/zip"
	"compress/flate"
	"context"
	"io"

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

// Where an upload's zip waits for its memory: the ledger, the backstop whose
// turns it takes over its line, and the context the wait ends with. A nil
// memory, or one without a ledger, zips at once.
type uploadLogsMemory struct {
	ctx      context.Context
	ledger   *connect.TransferMemoryBudget
	backstop *connect.MemoryBackstop
}

// The device's connect ledger and backstop, for an upload that runs on the
// device; the wait ends when the device closes.
func (self *DeviceLocal) uploadLogsMemory() *uploadLogsMemory {
	return &uploadLogsMemory{
		ctx:      self.ctx,
		ledger:   self.transferMemory.dialBudget(),
		backstop: self.transferMemory.memoryBackstop(),
	}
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
