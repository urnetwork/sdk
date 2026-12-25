//go:build js && wasm && sidecar_page

// The page leg's fetch. net/http's js transport reads a request's whole body into the Worker's heap before it sends it,
// growing as it goes, so an 8 MiB segment took about three times its size there, and linear memory never shrinks. A
// large body whose length is known goes into the browser's own buffer a piece at a time here instead; every other
// request is net/http's (§18.8's uploads row; owner decision 815).

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall/js"
)

var errPageUploadLength = errors.New("a request's body is not of the length it names")

type pageFetchSettings struct {
	// A body of at least this many bytes is handed over in pieces.
	UploadByteCount int64
	// How much of a body the heap holds at once.
	PieceByteCount int
}

func defaultPageFetchSettings() *pageFetchSettings {
	return &pageFetchSettings{UploadByteCount: 256 * 1024, PieceByteCount: 64 * 1024}
}

// net/http's default transport, which on js carries no custom dialer and so goes out as one fetch, and this file's
// fetch for a large body.
type pageFetchTransport struct {
	settings *pageFetchSettings
}

func newPageFetchTransport(settings *pageFetchSettings) pageFetchTransport {
	return pageFetchTransport{settings: settings}
}

// The headers net/http takes for fetch's options (mode, credentials, redirect) and never sends.
const (
	pageFetchOptionPrefix   = "js.fetch:"
	pageFetchRedirectOption = pageFetchOptionPrefix + "redirect"
)

// One request, through the default transport as it stands now, or in pieces. fetch follows a redirect before any client
// here sees it, so one that carries a credential or a body fails at a redirect instead: neither leaves the address it is
// for, whatever its caller's own rule is.
func (self pageFetchTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	carries := request.Header.Get("Authorization") != "" || request.Body != nil && request.Body != http.NoBody
	if carries && request.Header.Get(pageFetchRedirectOption) == "" {
		request = request.Clone(request.Context())
		if request.Header == nil {
			request.Header = make(http.Header)
		}
		request.Header.Set(pageFetchRedirectOption, "error")
	}
	if _, ok := http.DefaultTransport.(*http.Transport); !ok || request.Body == nil || request.ContentLength < self.settings.UploadByteCount {
		return http.DefaultTransport.RoundTrip(request)
	}
	return self.upload(request)
}

// The request as net/http's js transport sends it, its errors and its answer's fields the same.
func (self pageFetchTransport) upload(request *http.Request) (*http.Response, error) {
	defer request.Body.Close()
	ctx := request.Context()
	body, err := self.body(ctx, request)
	if err != nil {
		return nil, err
	}
	controller := js.Global().Get("AbortController").New()
	options := js.Global().Get("Object").New()
	headers := js.Global().Get("Headers").New()
	options.Set("method", request.Method)
	options.Set("credentials", "same-origin")
	for name, values := range request.Header {
		if option, ok := strings.CutPrefix(name, pageFetchOptionPrefix); ok {
			options.Set(option, request.Header.Get(name))
			continue
		}
		for _, value := range values {
			headers.Call("append", name, value)
		}
	}
	options.Set("signal", controller.Get("signal"))
	options.Set("headers", headers)
	options.Set("body", body)
	stop := context.AfterFunc(ctx, func() { controller.Call("abort") })
	answer, err := awaitBrowserCall(func() js.Value { return js.Global().Call("fetch", request.URL.String(), options) })
	if err != nil {
		stop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("net/http: fetch() failed: %w", err)
	}
	return self.response(request, answer, stop)
}

// The body in a buffer of the browser's.
func (self pageFetchTransport) body(ctx context.Context, request *http.Request) (js.Value, error) {
	buffer, err := callBrowser(func() js.Value { return js.Global().Get("Uint8Array").New(request.ContentLength) })
	if err != nil {
		return js.Undefined(), err
	}
	piece := make([]byte, self.settings.PieceByteCount)
	for at := int64(0); ; {
		if err := ctx.Err(); err != nil {
			return js.Undefined(), err
		}
		count, err := request.Body.Read(piece)
		if request.ContentLength < at+int64(count) {
			return js.Undefined(), errPageUploadLength
		}
		if 0 < count {
			js.CopyBytesToJS(buffer.Call("subarray", at), piece[:count])
			at += int64(count)
		}
		if err == io.EOF && at == request.ContentLength {
			return buffer, nil
		}
		if err == io.EOF {
			return js.Undefined(), errPageUploadLength
		}
		if err != nil {
			return js.Undefined(), err
		}
	}
}

// The browser's answer as net/http tells it, its body read as it is asked for until stop ends the request's hold on it.
func (self pageFetchTransport) response(request *http.Request, answer js.Value, stop func() bool) (*http.Response, error) {
	header := http.Header{}
	for entries := answer.Get("headers").Call("entries"); ; {
		next := entries.Call("next")
		if next.Get("done").Bool() {
			break
		}
		header.Add(next.Get("value").Index(0).String(), next.Get("value").Index(1).String())
	}
	response := &http.Response{StatusCode: answer.Get("status").Int(), Header: header, ContentLength: -1, Request: request, Body: http.NoBody}
	response.Status = fmt.Sprintf("%d %s", response.StatusCode, http.StatusText(response.StatusCode))
	if stream := answer.Get("body"); stream.Truthy() {
		response.Body = &pageFetchBody{ctx: request.Context(), reader: stream.Call("getReader"), stop: stop}
	} else {
		stop()
	}
	if strings.EqualFold(header.Get("Content-Encoding"), "gzip") {
		// the browser has decoded it, and leaves the header
		header.Del("Content-Encoding")
		header.Del("Content-Length")
		response.Uncompressed = true
	} else if length := header.Get("Content-Length"); length != "" {
		count, err := strconv.ParseInt(length, 10, 64)
		if err != nil || count < 0 {
			response.Body.Close()
			return nil, fmt.Errorf("net/http: invalid Content-Length header: %q", length)
		}
		response.ContentLength = count
	}
	if answer.Get("redirected").Bool() {
		if at, err := url.Parse(answer.Get("url").String()); err == nil {
			response.Request = request.Clone(request.Context())
			response.Request.URL = at
		}
	}
	return response, nil
}

// An answer's body, a chunk of the browser's at a time.
type pageFetchBody struct {
	ctx    context.Context
	reader js.Value
	stop   func() bool
	chunk  []byte
	err    error
}

func (self *pageFetchBody) Read(p []byte) (int, error) {
	for len(self.chunk) == 0 {
		if self.err != nil {
			return 0, self.err
		}
		next, err := awaitBrowserCall(func() js.Value { return self.reader.Call("read") })
		switch {
		case err != nil && self.ctx.Err() != nil:
			self.err = self.ctx.Err()
		case err != nil:
			self.err = err
		case next.Get("done").Bool():
			self.err = io.EOF
		default:
			self.chunk, _ = bytesFromJs(next.Get("value"))
		}
	}
	count := copy(p, self.chunk)
	self.chunk = self.chunk[count:]
	return count, nil
}

func (self *pageFetchBody) Close() error {
	self.stop()
	if self.err == nil {
		self.err = http.ErrBodyReadAfterClose
		// a body read to its end has nothing to cancel, and nobody waits for this one's end
		go awaitBrowserCall(func() js.Value { return self.reader.Call("cancel") })
	}
	self.chunk = nil
	return nil
}
