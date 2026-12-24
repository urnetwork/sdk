//go:build js && wasm && sidecar_page

// The page leg's fetch (leg_page_fetch_js.go): a large body reaches the browser whole while the heap holds one piece of
// it, an answer reads as net/http's does, and a request that ends early sends nothing or is aborted.

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"syscall/js"
	"testing"
)

// The browser's fetch for one test: answer sees each request's url and options, and answers a promise.
func pageFetchTestBrowser(t *testing.T, answer func(url string, options js.Value) js.Value) pageFetchTransport {
	t.Helper()
	transport, fetch := http.DefaultTransport, js.Global().Get("fetch")
	stub := js.FuncOf(func(this js.Value, args []js.Value) any { return answer(args[0].String(), args[1]) })
	http.DefaultTransport = &http.Transport{}
	js.Global().Set("fetch", stub)
	t.Cleanup(func() {
		http.DefaultTransport = transport
		js.Global().Set("fetch", fetch)
		stub.Release()
	})
	return newPageFetchTransport(defaultPageFetchSettings())
}

// A body of byteCount, made as it is read.
type pageFetchTestBody struct {
	left   int
	closed bool
}

func (self *pageFetchTestBody) Read(p []byte) (int, error) {
	if self.left == 0 {
		return 0, io.EOF
	}
	count := min(len(p), self.left)
	for i := range count {
		p[i] = byte((self.left - i) * 7)
	}
	self.left -= count
	return count, nil
}

func (self *pageFetchTestBody) Close() error {
	self.closed = true
	return nil
}

func pageFetchTestRequest(t *testing.T, ctx context.Context, body io.ReadCloser, byteCount int) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, "https://evs.pagetest.example/segment", body)
	if err != nil {
		t.Fatal(err)
	}
	request.ContentLength = int64(byteCount)
	request.Header.Set("Content-Type", "application/octet-stream")
	return request
}

func TestPageFetchHoldsAPieceOfALargeBody(t *testing.T) {
	const byteCount = 8*1024*1024 + 17
	var sent js.Value
	method, contentType := "", ""
	transport := pageFetchTestBrowser(t, func(url string, options js.Value) js.Value {
		sent, method, contentType = options.Get("body"), options.Get("method").String(), options.Get("headers").Call("get", "content-type").String()
		init := js.Global().Get("Object").New()
		init.Set("status", 201)
		init.Set("headers", map[string]any{"Content-Length": "5", "X-Stored": "yes"})
		return js.Global().Get("Promise").Call("resolve", js.Global().Get("Response").New("kept\n", init))
	})
	body := &pageFetchTestBody{left: byteCount}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	response, err := transport.RoundTrip(pageFetchTestRequest(t, t.Context(), body, byteCount))
	if err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if took := after.TotalAlloc - before.TotalAlloc; 1024*1024 < took {
		t.Errorf("a body of %d bytes took %d of the heap", byteCount, took)
	}
	answer, err := io.ReadAll(response.Body)
	if err != nil || string(answer) != "kept\n" || response.StatusCode != http.StatusCreated || response.Status != "201 Created" || response.ContentLength != 5 || response.Header.Get("X-Stored") != "yes" {
		t.Errorf("the answer reads as %+v, %q, %v", response, answer, err)
	}
	if err := response.Body.Close(); err != nil || !body.closed {
		t.Errorf("the bodies closed %t, %v", body.closed, err)
	}
	wanted, _ := io.ReadAll(&pageFetchTestBody{left: byteCount})
	if got, ok := bytesFromJs(sent); !ok || !bytes.Equal(got, wanted) || method != http.MethodPut || contentType != "application/octet-stream" {
		t.Errorf("the browser was given %d other bytes by %s as %q", len(got), method, contentType)
	}
}

// The TLS group gate asks every request to an address of the network's to follow no redirect, by net/http's option: a
// large body goes in pieces all the same, and the option reaches fetch as one. Nothing else that carries a credential or a
// body follows a redirect either, asked or not, where a plain read may.
func TestPageFetchKeepsToItsAddress(t *testing.T) {
	const byteCount = 8*1024*1024 + 17
	redirect := ""
	transport := pageFetchTestBrowser(t, func(url string, options js.Value) js.Value {
		redirect = "none"
		if value := options.Get("redirect"); value.Type() == js.TypeString {
			redirect = value.String()
		}
		return js.Global().Get("Promise").Call("resolve", js.Global().Get("Response").New("kept\n"))
	})
	send := func(request *http.Request) uint64 {
		t.Helper()
		redirect = "not sent"
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		response, err := transport.RoundTrip(request)
		if err != nil {
			t.Errorf("a request of %d bytes: %v", request.ContentLength, err)
			return 0
		}
		runtime.ReadMemStats(&after)
		response.Body.Close()
		return after.TotalAlloc - before.TotalAlloc
	}
	for _, gated := range []bool{true, false} {
		request := pageFetchTestRequest(t, t.Context(), &pageFetchTestBody{left: byteCount}, byteCount)
		if gated {
			request.Header.Set(pageFetchRedirectOption, "error")
		}
		if took := send(request); 1024*1024 < took || redirect != "error" {
			t.Errorf("a body of %d bytes, gated %t, took %d of the heap, its redirect %s", byteCount, gated, took, redirect)
		}
	}
	// net/http's own transport takes the rest, which in Node calls no fetch: the option it would hand on is on the request
	http.DefaultTransport = pageFixtureRoundTrip(func(request *http.Request) (*http.Response, error) {
		redirect = request.Header.Get(pageFetchRedirectOption)
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: http.NoBody, Request: request}, nil
	})
	if send(pageFetchTestRequest(t, t.Context(), &pageFetchTestBody{left: 16}, 16)); redirect != "error" {
		t.Errorf("a small body went with the redirect %q", redirect)
	}
	for bearer, want := range map[string]string{"Bearer synthetic": "error", "": ""} {
		read, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://evs.pagetest.example/head", nil)
		if err != nil {
			t.Fatal(err)
		}
		if bearer != "" {
			read.Header.Set("Authorization", bearer)
		}
		if send(read); redirect != want || read.Header.Get(pageFetchRedirectOption) != "" {
			t.Errorf("a read with the credential %q went with the redirect %q", bearer, redirect)
		}
	}
}

// A body that is not of its stated length never leaves, a canceled request is aborted, and a failure names no address.
func TestPageFetchEndsEarly(t *testing.T) {
	const byteCount = 512 * 1024
	asked, aborted := 0, false
	transport := pageFetchTestBrowser(t, func(url string, options js.Value) js.Value {
		asked++
		if asked == 1 {
			return js.Global().Get("Promise").Call("reject", js.Global().Get("TypeError").New("refused "+url))
		}
		// never answers, until the signal says so
		var executor, abort js.Func
		executor = js.FuncOf(func(this js.Value, args []js.Value) any {
			reject := args[1]
			abort = js.FuncOf(func(this js.Value, args []js.Value) any {
				aborted = true
				reject.Invoke(js.Global().Get("Error").New("aborted"))
				return nil
			})
			options.Get("signal").Call("addEventListener", "abort", abort)
			return nil
		})
		t.Cleanup(func() { executor.Release(); abort.Release() })
		return js.Global().Get("Promise").New(executor)
	})
	for _, held := range []int{byteCount - 1, byteCount + 1} {
		body := &pageFetchTestBody{left: held}
		if _, err := transport.RoundTrip(pageFetchTestRequest(t, t.Context(), body, byteCount)); !errors.Is(err, errPageUploadLength) || !body.closed {
			t.Errorf("a body of %d bytes said to be %d ended with %v, closed %t", held, byteCount, err, body.closed)
		}
	}
	if asked != 0 {
		t.Fatalf("%d of them left", asked)
	}
	if _, err := transport.RoundTrip(pageFetchTestRequest(t, t.Context(), &pageFetchTestBody{left: byteCount}, byteCount)); !errors.Is(err, errBrowserCall) || strings.Contains(err.Error(), "evs.") {
		t.Errorf("a failed fetch answered %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan error, 1)
	go func() {
		_, err := transport.RoundTrip(pageFetchTestRequest(t, ctx, &pageFetchTestBody{left: byteCount}, byteCount))
		ended <- err
	}()
	for asked != 2 {
		runtime.Gosched()
	}
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) || !aborted {
		t.Errorf("a canceled request ended with %v, aborted %t", err, aborted)
	}
}
