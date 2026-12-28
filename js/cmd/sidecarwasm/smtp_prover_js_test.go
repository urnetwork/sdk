//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// This Worker's end of the proof's own program, with this test for worker.js and the program.

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"sync/atomic"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The program that worker.js opens.
type testProofProgram struct {
	openCount, closeCount atomic.Int32
	// what the program was asked, one after the other
	requests chan []byte
	// the Worker's function for the program's messages
	receive js.Value
}

// worker.js's function until the test ends. answer gives a request's answer, a word for why the program is gone, or nil
// while it works.
func newTestProofProgram(t *testing.T, answer func(request []byte) any) *testProofProgram {
	t.Helper()
	program := &testProofProgram{requests: make(chan []byte, 8)}
	send := js.FuncOf(func(_ js.Value, args []js.Value) any {
		array := js.Global().Get("Uint8Array").New(args[0])
		request := make([]byte, array.Length())
		js.CopyBytesToGo(request, array)
		program.requests <- request
		switch answered := answer(request).(type) {
		case []byte:
			reply := js.Global().Get("Uint8Array").New(len(answered))
			js.CopyBytesToJS(reply, answered)
			program.receive.Invoke(reply.Get("buffer"))
		case string:
			program.receive.Invoke(answered)
		}
		return nil
	})
	end := js.FuncOf(func(js.Value, []js.Value) any {
		program.closeCount.Add(1)
		return nil
	})
	function := js.FuncOf(func(_ js.Value, args []js.Value) any {
		if name := args[0].String(); name != "proof" {
			t.Errorf("the program %q was asked for", name)
		}
		program.openCount.Add(1)
		program.receive = args[1]
		return map[string]any{"send": send, "close": end}
	})
	js.Global().Set(pageProgramFunctionName, function)
	t.Cleanup(func() {
		js.Global().Delete(pageProgramFunctionName)
		for _, one := range []js.Func{function, send, end} {
			one.Release()
		}
	})
	return program
}

func (self *testProofProgram) check(t *testing.T, when string, openCount int32, closeCount int32) {
	t.Helper()
	if self.openCount.Load() != openCount || self.closeCount.Load() != closeCount {
		t.Errorf("%s: the program was opened %d times and closed %d times", when, self.openCount.Load(), self.closeCount.Load())
	}
}

// The program gets the statement and the witness whole, answers with the proof, makes the next one too, and ends a while
// after the last. The next mail opens it again. The witness doesn't outlive the call.
func TestPageProofProgramMakesProofs(t *testing.T) {
	program := newTestProofProgram(t, func(request []byte) any {
		return append([]byte{1}, "proof of "+string(request[4:])...)
	})
	prover := newPageProofProgram(50 * time.Millisecond)
	program.check(t, "before the first mail", 0, 0)
	prove := func() {
		t.Helper()
		witness := []byte("the keys")
		proof, err := prover.prove(context.Background(), []byte("statement, "), witness)
		if err != nil || string(proof) != "proof of statement, the keys" {
			t.Fatalf("the proof is %q: %v", proof, err)
		}
		if strings.Trim(string(witness), "\x00") != "" {
			t.Error("the witness was left in memory")
		}
		if request := <-program.requests; binary.BigEndian.Uint32(request) != uint32(len("statement, ")) {
			t.Errorf("the request is %q", request)
		}
	}
	prove()
	prove()
	program.check(t, "after two proofs", 1, 0)
	for deadline := time.Now().Add(10 * time.Second); program.closeCount.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	program.check(t, "a while after the last proof", 1, 1)
	prove()
	program.check(t, "at the next mail", 2, 1)
}

// No proof is an error, for a part that the program can't prove, a program that worker.js can't get, wouldn't run or
// doesn't know, and a page without one. The next proof is asked for as if nothing had been.
func TestPageProofProgramWithoutAProof(t *testing.T) {
	ctx := context.Background()
	prover := newPageProofProgram(time.Hour)
	if proof, err := prover.prove(ctx, nil, nil); !errors.Is(err, errPageProofProgram) || proof != nil {
		t.Errorf("without worker.js's function: %d octets, %v", len(proof), err)
	}
	var answer any
	program := newTestProofProgram(t, func([]byte) any { return answer })
	for _, vector := range []struct {
		answer    any
		err       error
		openCount int32
	}{
		{answer: []byte{0}, err: errPageProofRefused, openCount: 1},
		{answer: []byte{1}, err: errPageProofRefused, openCount: 1},
		{answer: []byte{}, err: errPageProofRefused, openCount: 1},
		{answer: "offline", err: errPageProofProgram, openCount: 1},
		{answer: "unverified", err: errPageProofProgram, openCount: 2},
		{answer: []byte{1, 2}, openCount: 3},
	} {
		answer = vector.answer
		proof, err := prover.prove(ctx, []byte("s"), []byte("w"))
		if !errors.Is(err, vector.err) || (err == nil) != (len(proof) != 0) {
			t.Errorf("%v: %d octets, %v", vector.answer, len(proof), err)
		}
		if word, ok := vector.answer.(string); ok && !strings.Contains(err.Error(), word) {
			t.Errorf("%v isn't told: %v", vector.answer, err)
		}
		program.check(t, "answered so", vector.openCount, 0)
	}
}

// A mail taken back or a page that closes stops the proof, which only the program's end can, and a proof that waited
// for its turn is never asked for.
func TestPageProofProgramStopsWithItsMail(t *testing.T) {
	var answer any
	program := newTestProofProgram(t, func([]byte) any { return answer })
	prover := newPageProofProgram(time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 2)
	prove := func() {
		_, err := prover.prove(ctx, []byte("s"), []byte("w"))
		ended <- err
	}
	go prove()
	<-program.requests
	go prove()
	cancel()
	for range 2 {
		select {
		case err := <-ended:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("a stopped proof: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the proof goes on")
		}
	}
	program.check(t, "after the stop", 1, 1)
	if len(program.requests) != 0 {
		t.Error("the proof that waited was asked for")
	}
	answer = []byte{1, 2}
	if proof, err := prover.prove(context.Background(), []byte("s"), []byte("w")); err != nil || len(proof) != 1 {
		t.Errorf("the next mail's proof: %d octets, %v", len(proof), err)
	}
	program.check(t, "at the next mail", 2, 1)
}

// Every network the page opens proves its member's mail, and measures this browser for a mail only.
func TestPageNetworksProveTheirOwnMail(t *testing.T) {
	settings := sidecar.DefaultSidecarSettings()
	if settings.Connect.SmtpSender.ProverMeasureOnSend {
		t.Error("every other host measures at a mail only")
	}
	if err := configurePageSmtpProver(settings); err != nil {
		t.Fatal(err)
	}
	if settings.Connect.SmtpProver == nil || len(settings.Connect.SmtpProver.KeySet()) == 0 || !settings.Connect.SmtpSender.ProverMeasureOnSend {
		t.Error("the page's Sidecar has no prover, or measures it at once")
	}
}
