//go:build js && wasm && (sidecar_http || sidecar_page)

// How Go waits on the browser in the page Worker: package pageworker's calls by the names used here, and the waits on
// IndexedDB, which only this program has. The same holds for all of them: from a goroutine, never from a js.FuncOf callback.

package main

import (
	"fmt"
	"syscall/js"

	"github.com/urnetwork/sdk/js/pageworker"
)

type browserCallError = pageworker.CallError

var (
	errBrowserCall = pageworker.ErrCall
	browserError   = pageworker.NewCallError
	isBrowserError = pageworker.IsCallError
	callBrowser    = pageworker.Call
	awaitBrowser   = pageworker.Await
	awaitPromise   = pageworker.AwaitPromise
	bytesToJs      = pageworker.BytesToJs
	bytesFromJs    = pageworker.BytesFromJs
)

// What call answers, an error the browser throws at once answered as one: for what is no method of a value, as a
// constructor is.
func tryBrowser(call func() js.Value) (result js.Value, err error) {
	defer func() {
		switch thrown := recover().(type) {
		case nil:
		case js.Error:
			result, err = js.Undefined(), browserError(thrown.Value)
		default:
			panic(thrown)
		}
	}()
	return call(), nil
}

// One answer from a callback: the value it carried, or the failure.
type browserAnswer struct {
	value js.Value
	err   error
}

// Waits for an IDBRequest's success or error event and returns its result, from a goroutine, never a callback.
func awaitRequest(request js.Value) (js.Value, error) {
	answers := make(chan browserAnswer, 1)
	var succeeded, failed js.Func
	succeeded = js.FuncOf(func(this js.Value, args []js.Value) any {
		select {
		case answers <- browserAnswer{value: request.Get("result")}:
		default:
		}
		return nil
	})
	failed = js.FuncOf(func(this js.Value, args []js.Value) any {
		// the request's own error; its transaction aborts too
		select {
		case answers <- browserAnswer{err: browserError(request.Get("error"))}:
		default:
		}
		return nil
	})
	defer succeeded.Release()
	defer failed.Release()
	request.Set("onsuccess", succeeded)
	request.Set("onerror", failed)
	answer := <-answers
	request.Set("onsuccess", js.Null())
	request.Set("onerror", js.Null())
	return answer.value, answer.err
}

// Waits for an IDBTransaction to commit, which for a readwrite one with durability strict is when its writes are on
// the disk, or to fail or abort, which leaves none of them (§22.9's no torn writes). From a goroutine, never a
// callback.
func awaitTransaction(transaction js.Value) error {
	answers := make(chan browserAnswer, 1)
	var completed, failed js.Func
	completed = js.FuncOf(func(this js.Value, args []js.Value) any {
		select {
		case answers <- browserAnswer{}:
		default:
		}
		return nil
	})
	failed = js.FuncOf(func(this js.Value, args []js.Value) any {
		err := transaction.Get("error")
		answer := browserAnswer{err: fmt.Errorf("%w: AbortError", errBrowserCall)}
		if !err.IsNull() && !err.IsUndefined() {
			answer = browserAnswer{err: browserError(err)}
		}
		// an error event then an abort event: the first answer stands
		select {
		case answers <- answer:
		default:
		}
		return nil
	})
	defer completed.Release()
	defer failed.Release()
	transaction.Set("oncomplete", completed)
	transaction.Set("onerror", failed)
	transaction.Set("onabort", failed)
	answer := <-answers
	transaction.Set("oncomplete", js.Null())
	transaction.Set("onerror", js.Null())
	transaction.Set("onabort", js.Null())
	return answer.err
}
