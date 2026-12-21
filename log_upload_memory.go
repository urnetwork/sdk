package sdk

// The deflate writer of a log upload's zip (owner 2026-12-20: count, wait,
// one writer).
//
// The zip's deflate writer is the upload's large allocation: at archive/zip's
// level, 748,160 bytes when made and a history of 327,680 more on its first
// entry (compress/flate's fast encoder). One upload makes one deflate writer,
// its own, and resets it for each entry (newSharedDeflateZipWriter), rather
// than taking archive/zip's process-wide pool's: that one was the upload's
// only writer too, as each entry took back the one the entry before it
// returned, but at the upload's end the pool kept it and its history, counted
// nowhere, until the second collection after it. The log export and the
// diagnostic bundle write their zips the same way.

import (
	"archive/zip"
	"compress/flate"
	"io"
)

// The deflate level of every entry: archive/zip's own (its pooled
// compressor's flate.NewWriter(w, 5)), so the zips are what they were.
const uploadLogsDeflateLevel = 5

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
