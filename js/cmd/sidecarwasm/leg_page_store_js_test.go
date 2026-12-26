//go:build js && wasm && sidecar_page && !sidecar_page_whole

// The way between the page's program and the store's (leg_page_store_js.go, js/pageworker/stream.go), over a real message
// channel. Both ends are in this one program: a test plays worker.js and the store's program.

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sdk/js/pageworker"
	"github.com/urnetwork/sidecar"
)

// More than a stream's window, which is 1 MiB.
const testProgramStreamByteCount = 3 * 1024 * 1024

// A link to a program that serves its streams with serve.
func testProgramLink(t *testing.T, serve func(conn net.Conn)) *pageworker.Link {
	t.Helper()
	name := "testProgram" + sidecar.NewId().String()
	pageworker.NewLink(name+"Back").Serve(name, serve)
	t.Cleanup(func() { js.Global().Delete(name) })
	return pageworker.NewLink(name)
}

func testProgramDial(t *testing.T, link *pageworker.Link) net.Conn {
	t.Helper()
	conn, err := link.Dial(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// What one side writes arrives whole and in order, both ways at once, and the end of one side is the other's.
func TestProgramStreamCarriesBothWays(t *testing.T) {
	served := make(chan error, 1)
	conn := testProgramDial(t, testProgramLink(t, func(conn net.Conn) {
		_, err := io.Copy(conn, conn)
		conn.Close()
		served <- err
	}))
	sent := make([]byte, testProgramStreamByteCount)
	for i := range sent {
		sent[i] = byte(i ^ i>>8 ^ i>>16)
	}
	written := make(chan error, 1)
	go func() {
		_, err := conn.Write(sent)
		written <- err
	}()
	received := make([]byte, len(sent))
	if _, err := io.ReadFull(conn, received); err != nil {
		t.Fatal(err)
	}
	if err := <-written; err != nil || !bytes.Equal(received, sent) {
		t.Fatalf("the bytes came back changed, or were not all sent: %v", err)
	}
	conn.Close()
	if err := <-served; err != nil {
		t.Fatalf("the other side's end: %v", err)
	}
}

// A side that nobody reads at the other end waits, and keeps no more than a window of it in memory. What it did send is
// read after it closed.
func TestProgramStreamWaitsForItsReader(t *testing.T) {
	read := make(chan struct{})
	readByteCount := make(chan int64, 1)
	conn := testProgramDial(t, testProgramLink(t, func(conn net.Conn) {
		<-read
		n, _ := io.Copy(io.Discard, conn)
		readByteCount <- n
	}))
	if err := conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	n, err := conn.Write(make([]byte, testProgramStreamByteCount))
	if !errors.Is(err, os.ErrDeadlineExceeded) || n == 0 || testProgramStreamByteCount/2 < n {
		t.Fatalf("%d bytes went to a reader that doesn't read, %v", n, err)
	}
	close(read)
	conn.Close()
	if got := <-readByteCount; got != int64(n) {
		t.Fatalf("%d bytes arrived of the %d that were sent", got, n)
	}
}

// A program that ended says nothing itself: whoever started it ends its streams, and no new one goes to it.
func TestProgramStreamEndsWithItsProgram(t *testing.T) {
	link := testProgramLink(t, func(net.Conn) {})
	conn := testProgramDial(t, link)
	link.Ended()
	if _, err := conn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("a stream to a program that ended reads %v", err)
	}
	if _, err := link.Dial(t.Context()); !errors.Is(err, pageworker.ErrLinkEnded) {
		t.Fatalf("a new stream to it: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := testProgramLink(t, func(net.Conn) {}).Dial(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("a stream that nobody waits for: %v", err)
	}
}

// Each word that worker.js says of a program that doesn't start is an error with a name, and no word is a running program.
func TestPageProgramStartNamesWhyItFailed(t *testing.T) {
	if err := runPageProgram(t.Context(), pageStoreProgramName); !errors.Is(err, sidecar.ErrStorageUnsupported) {
		t.Fatalf("a page that starts no programs: %v", err)
	}
	var word, asked string
	start := js.FuncOf(func(_ js.Value, args []js.Value) any {
		asked = args[0].String()
		if word == "" {
			return js.Global().Get("Promise").Call("resolve")
		}
		return js.Global().Get("Promise").Call("reject", js.Global().Get("Error").New(word))
	})
	js.Global().Set(pageProgramStartFunctionName, start)
	t.Cleanup(func() {
		js.Global().Delete(pageProgramStartFunctionName)
		start.Release()
	})
	for _, c := range []struct {
		word string
		want error
	}{
		{"offline", sidecar.ErrStorageProgramOffline},
		{"unverified", sidecar.ErrStorageProgramOutdated},
		{"failed", sidecar.ErrStorageStoreUnreachable},
		{"ended", sidecar.ErrStorageStoreUnreachable},
		{"", nil},
	} {
		word = c.word
		if err := runPageProgram(t.Context(), pageStoreProgramName); !errors.Is(err, c.want) || asked != "store" {
			t.Errorf("%q of the program %q is %v", c.word, asked, err)
		}
	}
}
