//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// A file of a readable copy while it lies in the browser, between the core that writes it and the page that saves it (owner
// decision 1534). It is sealed with a key of its own that is only ever in this Worker's memory, so a tab that is closed
// leaves nothing there that anybody can read.
//
//	chunks  ChaCha20-Poly1305 over 1 MiB each, the last one shorter or empty and marked as the last in its nonce. The nonce
//	        counts the chunks, and no other file has the key
//	page    gets the opened file as a Blob, put together a chunk at a time. Where a browser keeps a large Blob is its own
//	        matter, and the Blob goes with the tab

package main

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"syscall/js"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/urnetwork/sidecar"
)

const pageTakeoutChunkByteCount = 1 << 20

// One file's key.
type pageTakeoutSeal struct {
	aead cipher.AEAD
}

func newPageTakeoutSeal() (*pageTakeoutSeal, error) {
	key := make([]byte, chacha20poly1305.KeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, err
	}
	return &pageTakeoutSeal{aead: aead}, nil
}

func (self *pageTakeoutSeal) nonce(index int64, last bool) []byte {
	nonce := make([]byte, chacha20poly1305.NonceSize)
	if last {
		nonce[0] = 1
	}
	binary.BigEndian.PutUint64(nonce[4:], uint64(index))
	return nonce
}

// Writes a file sealed. Not safe for concurrent use.
type pageTakeoutSealer struct {
	seal *pageTakeoutSeal
	file sidecar.StorageFile
	// what the next chunk has so far, and how many chunks are written
	plain  []byte
	sealed []byte
	index  int64
}

func (self *pageTakeoutSealer) Write(p []byte) (int, error) {
	count := 0
	for 0 < len(p) {
		if len(self.plain) == pageTakeoutChunkByteCount {
			// there is more, so it isn't the last
			if err := self.writeChunk(false); err != nil {
				return count, err
			}
		}
		taken := min(len(p), pageTakeoutChunkByteCount-len(self.plain))
		self.plain = append(self.plain, p[:taken]...)
		p = p[taken:]
		count += taken
	}
	return count, nil
}

// Writes the last chunk.
func (self *pageTakeoutSealer) end() error {
	return self.writeChunk(true)
}

func (self *pageTakeoutSealer) writeChunk(last bool) error {
	self.sealed = self.seal.aead.Seal(self.sealed[:0], self.seal.nonce(self.index, last), self.plain, nil)
	if _, err := self.file.WriteAt(self.sealed, self.index*(pageTakeoutChunkByteCount+chacha20poly1305.Overhead)); err != nil {
		return err
	}
	self.index += 1
	self.plain = self.plain[:0]
	return nil
}

var errPageTakeoutSealed = errors.New("a file of the copy isn't as it was written")

// The plain Blob of byteCount bytes that sealed, the browser's own File, holds.
func (self *pageTakeoutSeal) open(sealed js.Value, byteCount int64) (js.Value, error) {
	parts := js.Global().Get("Array").New()
	plain := []byte{}
	for index, start := int64(0), int64(0); ; index += 1 {
		last := byteCount-start <= pageTakeoutChunkByteCount
		count := min(byteCount-start, pageTakeoutChunkByteCount)
		from := index * (pageTakeoutChunkByteCount + chacha20poly1305.Overhead)
		slice, err := callBrowser(sealed, "slice", float64(from), float64(from+count+chacha20poly1305.Overhead))
		if err != nil {
			return js.Null(), err
		}
		buffer, err := awaitBrowser(slice, "arrayBuffer")
		if err != nil {
			return js.Null(), err
		}
		chunk, ok := bytesFromJs(buffer)
		if !ok {
			return js.Null(), errPageTakeoutSealed
		}
		if plain, err = self.aead.Open(plain[:0], self.nonce(index, last), chunk, nil); err != nil {
			return js.Null(), fmt.Errorf("%w: %w", errPageTakeoutSealed, err)
		}
		// a Blob of its own, so that the bytes leave this program's memory
		parts.Call("push", js.Global().Get("Blob").New([]any{bytesToJs(plain)}))
		start += count
		if last {
			return js.Global().Get("Blob").New(parts), nil
		}
	}
}
