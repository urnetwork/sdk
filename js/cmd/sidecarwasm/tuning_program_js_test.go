//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"errors"
	"syscall/js"
	"testing"

	"github.com/urnetwork/sidecar/tuning"
)

// What the tuning's program says crosses whole and in order, and why it is gone is what the screens tell apart.
func TestTuningProgramPort(t *testing.T) {
	sent, closeCount, receive := []string{}, 0, js.Value{}
	send := js.FuncOf(func(_ js.Value, args []js.Value) any {
		array := js.Global().Get("Uint8Array").New(args[0])
		message := make([]byte, array.Length())
		js.CopyBytesToGo(message, array)
		sent = append(sent, string(message))
		return nil
	})
	defer send.Release()
	end := js.FuncOf(func(js.Value, []js.Value) any {
		closeCount++
		return nil
	})
	defer end.Release()
	function := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if name := args[0].String(); name != "tuning" {
			t.Errorf("the program %q was asked for", name)
		}
		receive = args[1]
		return map[string]any{"send": send, "close": end}
	})
	defer function.Release()
	js.Global().Set(pageProgramFunctionName, function)
	defer js.Global().Delete(pageProgramFunctionName)
	for word, is := range map[string]error{"offline": tuning.ErrProgramOffline, "unverified": tuning.ErrProgramOutdated, "lost": tuning.ErrProgramGone} {
		port, err := openPageTuningProgram(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		sent = nil
		port.Send([]byte("one"))
		port.Send([]byte("two"))
		for _, text := range []string{"three", "four"} {
			array := js.Global().Get("Uint8Array").New(len(text))
			js.CopyBytesToJS(array, []byte(text))
			receive.Invoke(array.Get("buffer"))
		}
		receive.Invoke(word)
		if len(sent) != 2 || sent[0] != "one" || sent[1] != "two" {
			t.Fatalf("%q was sent", sent)
		}
		for _, text := range []string{"three", "four"} {
			if message, err := port.Next(); err != nil || string(message) != text {
				t.Fatalf("%q, %v", message, err)
			}
		}
		if _, err := port.Next(); !errors.Is(err, is) {
			t.Fatalf("%s: %v", word, err)
		}
	}
	port, err := openPageTuningProgram(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	port.Close()
	if _, err := port.Next(); !errors.Is(err, tuning.ErrProgramGone) || closeCount != 1 {
		t.Fatalf("%v, closed %d times", err, closeCount)
	}
}
