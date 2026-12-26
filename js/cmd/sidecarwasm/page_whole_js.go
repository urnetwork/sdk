//go:build js && wasm && sidecar_page

// ur.io's two page programs as this one reaches the other (sidecar DESIGN.md §18.10): worker.js runs sidecar-whole.wasm in
// the place of sidecar.wasm for a person whose storage moves to a plan's hosted storage, and keeps that choice for the next
// starts (its WholeChoice). The move's page asks for it (sdk's sidecar_storage_move_view_source_part_js.go).

package main

import (
	"context"
	"syscall/js"

	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sdk/js/pageworker"
)

const (
	// worker.js's function: with true it fetches and checks the whole program and starts the page anew, with false the
	// next start runs the first program again.
	pageWholeFunctionName = "urnetworkSidecarWhole"
	// What it says of that program before: {load, kept} in bytes, null for none, and whether it didn't start here.
	pageWholeSizeName   = "urnetworkSidecarWholeSize"
	pageWholeFailedName = "urnetworkSidecarWholeFailed"
)

type pageWholeProgram struct{}

var _ sdk.SidecarPageWhole = pageWholeProgram{}

// See sdk.SidecarPageWhole.
func (self pageWholeProgram) LoadByteCount() int64 {
	size := js.Global().Get(pageWholeSizeName)
	if size.Type() != js.TypeObject || size.Get("load").Type() != js.TypeNumber {
		return 0
	}
	return int64(size.Get("load").Float())
}

// See sdk.SidecarPageWhole.
func (self pageWholeProgram) Failed() bool {
	failed := js.Global().Get(pageWholeFailedName)
	return failed.Type() == js.TypeBoolean && failed.Bool()
}

// See sdk.SidecarPageWhole.
func (self pageWholeProgram) Run(ctx context.Context, heldByteCount int64) (sdk.SidecarPageWholeWord, int64) {
	whole := js.Global().Get(pageWholeFunctionName)
	if whole.Type() != js.TypeFunction {
		return sdk.SidecarPageWholeNone, 0
	}
	type answer struct {
		missingByteCount int64
		word             string
	}
	answers := make(chan answer, 1)
	go func() {
		// to its end, also past ctx: the promise needs its callbacks until then
		missing, word := pageworker.AwaitNumber(whole.Invoke(true, float64(heldByteCount)))
		answers <- answer{missingByteCount: int64(missing), word: word}
	}()
	select {
	case <-ctx.Done():
		return sdk.SidecarPageWholeOffline, 0
	case answer := <-answers:
		switch answer.word {
		case "":
			if 0 < answer.missingByteCount {
				return sdk.SidecarPageWholeRoom, answer.missingByteCount
			}
			return sdk.SidecarPageWholeStarts, 0
		case "offline":
			return sdk.SidecarPageWholeOffline, 0
		case "unverified":
			return sdk.SidecarPageWholeOutdated, 0
		case "lost":
			return sdk.SidecarPageWholeNone, 0
		}
		return sdk.SidecarPageWholeFailed, 0
	}
}

// See sdk.SidecarPageWhole.
func (self pageWholeProgram) Leave() {
	if whole := js.Global().Get(pageWholeFunctionName); whole.Type() == js.TypeFunction {
		go pageworker.AwaitWord(whole.Invoke(false))
	}
}
