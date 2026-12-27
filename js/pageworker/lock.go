//go:build js && wasm && sidecar_page

// The browser's Web Locks, which every tab and Worker of the origin shares and which go with the Worker that holds them, also
// with one that ended without a word.

package pageworker

import (
	"errors"
	"syscall/js"
)

// Takes the Web Lock name until release, which returns once it is free again. held is false where another has it: nobody is
// waited for. Both from a goroutine, never a callback.
func HoldLock(name string) (release func(), held bool, err error) {
	locks := js.Global().Get("navigator").Get("locks")
	if locks.IsUndefined() {
		return nil, false, errors.New("this browser has no locks")
	}
	// the lock is held for as long as the promise that the callback answers is open
	var end js.Value
	opened := js.FuncOf(func(_ js.Value, args []js.Value) any {
		end = args[0]
		return nil
	})
	holds := js.Global().Get("Promise").New(opened)
	opened.Release()
	granted := make(chan bool, 1)
	callback := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if len(args) == 0 || !args[0].Truthy() {
			granted <- false
			return nil
		}
		granted <- true
		return holds
	})
	request, err := Call(locks, "request", name, map[string]any{"ifAvailable": true}, callback)
	if err != nil {
		callback.Release()
		return nil, false, err
	}
	ended := make(chan struct{})
	var refusal error
	go func() {
		defer close(ended)
		_, refusal = AwaitPromise(request)
		callback.Release()
	}()
	select {
	case held = <-granted:
	case <-ended:
		// a browser that refuses to ask calls nothing back
		select {
		case held = <-granted:
		default:
			return nil, false, refusal
		}
	}
	if !held {
		return nil, false, nil
	}
	return func() {
		end.Invoke()
		<-ended
	}, true, nil
}
