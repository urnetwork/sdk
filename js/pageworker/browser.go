//go:build js && wasm

// Package pageworker is what the Go programs of ur.io's page Worker share: how Go waits on the browser (this file), the
// browser's disk that a member's storage is kept on (disk.go), and the byte streams between two of the programs
// (stream.go). The page's own program is cmd/sidecarwasm, and the one that has the store is cmd/sidecarstorewasm.
//
// js/wasm runs one thread: a goroutine blocked on a channel hands the thread back to the event loop, so a promise or an
// IndexedDB request resolves while Go waits, but a js.FuncOf callback runs on the event loop itself, and one that blocked
// would hold the loop that has to resolve what it waits for, and the Worker would deadlock. So every callback here only
// sends, without waiting, on a channel with room for its one answer, and returns; and nothing here may be called from
// inside a js.FuncOf callback: a callback that needs the store or the key store starts a goroutine and returns.
//
// Each wait releases its callbacks once answered. Safe for concurrent use from goroutines.
package pageworker

import (
	"errors"
	"syscall/js"
)

// A browser call failed: a rejected promise, a request's error event or an aborted transaction. The browser's own
// error is kept as its name, a QuotaExceededError or an AbortError, never its message, which may carry a value.
var ErrCall = errors.New("browser call failed")

// One answer from a callback: the value it carried, or the failure.
type answer struct {
	value js.Value
	err   error
}

// The name of a DOMException or Error, or its type for anything else.
func browserErrorName(value js.Value) string {
	if value.Type() == js.TypeObject {
		if name := value.Get("name"); name.Type() == js.TypeString {
			return name.String()
		}
	}
	return value.Type().String()
}

// A failure with the browser's name for it, ErrCall to errors.Is.
type CallError struct {
	Name string
}

func (self *CallError) Error() string {
	return ErrCall.Error() + ": " + self.Name
}

func (self *CallError) Is(target error) bool {
	return target == ErrCall
}

// A failure carrying the browser's error name.
func NewCallError(value js.Value) error {
	return &CallError{Name: browserErrorName(value)}
}

// Whether err is the browser's error of this name.
func IsCallError(err error, name string) bool {
	var callError *CallError
	return errors.As(err, &callError) && callError.Name == name
}

// Calls method of value, an error the browser throws at once answered as one. A method that is not there panics, as
// js.Value.Call does.
func Call(value js.Value, method string, args ...any) (result js.Value, err error) {
	defer func() {
		switch thrown := recover().(type) {
		case nil:
		case js.Error:
			result, err = js.Undefined(), NewCallError(thrown.Value)
		default:
			panic(thrown)
		}
	}()
	return value.Call(method, args...), nil
}

// Calls method of value and waits for its promise, from a goroutine, never a callback.
func Await(value js.Value, method string, args ...any) (js.Value, error) {
	promise, err := Call(value, method, args...)
	if err != nil {
		return js.Undefined(), err
	}
	return AwaitPromise(promise)
}

// Waits for a promise to settle, from a goroutine, never a callback.
func AwaitPromise(promise js.Value) (js.Value, error) {
	answers := make(chan answer, 1)
	var resolved, rejected js.Func
	settle := func(value answer) {
		select {
		case answers <- value:
		default:
		}
	}
	resolved = js.FuncOf(func(this js.Value, args []js.Value) any {
		value := js.Undefined()
		if 0 < len(args) {
			value = args[0]
		}
		settle(answer{value: value})
		return nil
	})
	rejected = js.FuncOf(func(this js.Value, args []js.Value) any {
		reason := js.Undefined()
		if 0 < len(args) {
			reason = args[0]
		}
		settle(answer{err: NewCallError(reason)})
		return nil
	})
	defer resolved.Release()
	defer rejected.Release()
	promise.Call("then", resolved, rejected)
	settled := <-answers
	return settled.value, settled.err
}

// Waits for a promise that rejects with an Error whose message is a word of ours: "" once it resolved.
func AwaitWord(promise js.Value) string {
	_, word := AwaitNumber(promise)
	return word
}

// As AwaitWord, for a promise that resolves to a number: 0 for anything else.
func AwaitNumber(promise js.Value) (number float64, word string) {
	type answer struct {
		number float64
		word   string
	}
	answers := make(chan answer, 1)
	resolved := js.FuncOf(func(_ js.Value, args []js.Value) any {
		settled := answer{}
		if 0 < len(args) && args[0].Type() == js.TypeNumber {
			settled.number = args[0].Float()
		}
		answers <- settled
		return nil
	})
	rejected := js.FuncOf(func(_ js.Value, args []js.Value) any {
		answers <- answer{word: args[0].Get("message").String()}
		return nil
	})
	defer resolved.Release()
	defer rejected.Release()
	promise.Call("then", resolved, rejected)
	settled := <-answers
	return settled.number, settled.word
}

// A Go byte slice as a fresh Uint8Array.
func BytesToJs(value []byte) js.Value {
	array := js.Global().Get("Uint8Array").New(len(value))
	js.CopyBytesToJS(array, value)
	return array
}

// A Uint8Array's or ArrayBuffer's bytes, copied into Go, or false for any other value.
func BytesFromJs(value js.Value) ([]byte, bool) {
	if value.Type() != js.TypeObject {
		return nil, false
	}
	if value.InstanceOf(js.Global().Get("ArrayBuffer")) {
		value = js.Global().Get("Uint8Array").New(value)
	}
	if !value.InstanceOf(js.Global().Get("Uint8Array")) {
		return nil, false
	}
	copied := make([]byte, value.Get("byteLength").Int())
	js.CopyBytesToGo(copied, value)
	return copied, true
}
