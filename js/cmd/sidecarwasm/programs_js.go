//go:build js && wasm && sidecar_page

// ur.io's programs in the page Worker (DESIGN-COMPUTE §29.6, §29.9, §29.10, §29.11; R-PROG-2; PROG-M13-19): the part
// that puts the root's programs page host (sidecar's program_page_leg.go) over the network's Sidecar, so the Harness
// screen on ur.io's pages lists, shows, runs, stops, stars, exports, imports, trusts and schedules the person's
// programs here, a full member device running the apps' Harness (CO-48, HARN-M13-04), whose runs start in this page's
// own Harness (harness_js.go carries their events to the page).
//
//   - Requests: the page's program_* operations reach the page host before sidecarworker sees them (components_js.go),
//     having come through the key origin's frame, which takes a message only from ur.io's page at its exact origin, so
//     each is the person's act in the page.
//   - programImport(requestJson, file): T17's sheet of a file the person dropped onto ur.io's Harness. file is the drop's
//     Blob or File, or its bytes as a Uint8Array or ArrayBuffer. One larger than the reader's compressed limit is
//     refused too_large before a byte of it is read; any other is streamed from the Blob into the page host, which reads
//     it in memory through every reader check and never past that limit and one byte. Nothing is written to the page's
//     storage: this leg has no disk to stage an archive on, so the reader stages in memory alone (the root's
//     newAgentxStaging), under the same limits as on every leg. Answers the reply's JSON.
//   - programExport(requestJson): {op: program_export, review}: exactly what that review's sheet showed, written to
//     memory, answering {reply, blob}, the reply's JSON and, where it is ok, the archive as a Blob of the .agentx media
//     type for the page to hand the browser as a download; nothing of it is kept here.
//   - Live status (program-progress-page-leg; DESIGN-UI.md "Program progress and activity", UI-27, UI-28):
//     program_status answers the member's own programs' v1 status objects, the JSON the sdk's Programs().Status
//     answers natively, and program_subscribe follows them, coalesced to at most twice a second, each change posted as
//     a message of kind program_status (sidecar.ProgramPageStatusMessage) through the Worker's event function, the
//     one the Harness's events take (harness_js.go), which worker.js passes to the frame and on to the page at its
//     exact origin. Each read and each post waits on programsAuthorized: this network must be a page opened as one of
//     the member's devices (not a quick burner, an ephemeral visitor or a read-only page's enrollment), its identity
//     standing in its config replica, admitted, online or offline, and reading the member's own vault under its
//     consent, as recordReadable reads a log. Sign-out ends the replica, so the next check refuses and a subscription
//     is retired, its last message saying so; nothing is posted after.
//
// ur.io serves no share and runs no schedule (§29.10, §29.11): the page host refuses ur.io as a schedule's runner and
// has no operation that serves a share, and this leg builds no share server. It registers from this file, so main.go
// names no program. On close the page host drops its held reviews and refuses from then on.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"syscall/js"

	"github.com/urnetwork/sidecar"

	"github.com/urnetwork/sdk/js/sidecarworker"
)

// The part's name in the network's status.
const pageProgramsComponentName = "programs"

// The global's calls for the archives a page drops and downloads.
const (
	pageProgramsImportCallName = "programImport"
	pageProgramsExportCallName = "programExport"
)

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:       pageProgramsComponentName,
		start:      startPagePrograms,
		operations: sidecar.ProgramPageOperation,
	})
	registerPageCall(pageProgramsImportCallName, func(worker *pageWorker, args []js.Value) js.Value {
		requestJson, ok := stringArgument(args)
		var file js.Value
		if 1 < len(args) {
			file = args[1]
		}
		return newBrowserPromise(func() (js.Value, error) {
			if !ok {
				return js.Undefined(), errPageCall("programImport takes its request as a JSON string")
			}
			return js.ValueOf(string(worker.programImport(worker.ctx, []byte(requestJson), file))), nil
		})
	})
	registerPageCall(pageProgramsExportCallName, func(worker *pageWorker, args []js.Value) js.Value {
		requestJson, ok := stringArgument(args)
		return newBrowserPromise(func() (js.Value, error) {
			if !ok {
				return js.Undefined(), errPageCall("programExport takes its request as a JSON string")
			}
			reply, blob := worker.programExport(worker.ctx, []byte(requestJson))
			return js.ValueOf(map[string]any{"reply": string(reply), "blob": blob}), nil
		})
	})
}

// The network's programs page host.
type pagePrograms struct {
	host *sidecar.ProgramPageHost
}

var _ pageRequestHandler = (*pagePrograms)(nil)

// The page host over the network's Sidecar: its program list, runs in its Harness, export, import, standing approvals,
// config and status feed, each read at the request that needs it, its status behind the network's authorization and
// posted through the Worker's event function.
func startPagePrograms(network *pageNetwork) (pageComponent, error) {
	args := network.local.ProgramPageHostArgs()
	args.Authorized = network.programsAuthorized
	args.Port = pageHarnessEventPort{}
	return newPagePrograms(args)
}

// Nil while this network may read its member's own programs' status (see the file header); the refusal otherwise.
func (self *pageNetwork) programsAuthorized() error {
	if self.ephemeral || !self.memberDevice {
		return sidecar.ErrEvsUnauthorized
	}
	config, _, err := self.standingReplica()
	if err != nil {
		return err
	}
	state := config.State()
	own := self.admittedMember(state)
	if own == nil {
		return sidecar.ErrEvsUnauthorized
	}
	vault, ok := sidecar.NewRecordAuthView(state).Vault(own.MemberId)
	if !ok || !self.recordReadable(vault) {
		return sidecar.ErrEvsUnauthorized
	}
	return nil
}

// The page host over args.
func newPagePrograms(args *sidecar.ProgramPageHostArgs) (*pagePrograms, error) {
	host, err := sidecar.NewProgramPageHost(args)
	if err != nil {
		return nil, err
	}
	return &pagePrograms{host: host}, nil
}

// The page host's reply.
func (self *pagePrograms) HandleJson(ctx context.Context, requestJson []byte) []byte {
	return self.host.HandleJson(ctx, requestJson)
}

// Closes the page host.
func (self *pagePrograms) Close() {
	self.host.Close()
}

// The opened network's programs part, nil where none started or a quick burner is open.
func (self *pageWorker) programs() *pagePrograms {
	network := self.current()
	if network == nil || network.burner != nil {
		return nil
	}
	for _, entry := range network.components {
		if entry.name == pageProgramsComponentName {
			programs, _ := entry.component.(*pagePrograms)
			return programs
		}
	}
	return nil
}

// A refusal of requestJson with the page Worker's code, its id repeated where it reads.
func pageProgramsRefusal(requestJson []byte, code string) []byte {
	request := &struct {
		Id string `json:"id"`
	}{}
	id := ""
	if json.Unmarshal(requestJson, request) == nil && pageRequestIdReadable(request.Id) {
		id = request.Id
	}
	encoded, err := json.Marshal(&sidecarworker.Reply{Id: id, Code: code})
	if err != nil {
		return []byte(`{"ok":false,"code":"failed"}`)
	}
	return encoded
}

// programImport: file's bytes reviewed for import, refused too_large unread where it says it is past the bound.
func (self *pageWorker) programImport(ctx context.Context, requestJson []byte, file js.Value) []byte {
	programs := self.programs()
	if programs == nil {
		return pageProgramsRefusal(requestJson, sidecarworker.CodeUnavailable)
	}
	limit := programs.host.ArchiveMaxByteCount()
	if file.Type() != js.TypeObject {
		return pageProgramsRefusal(requestJson, sidecarworker.CodeInvalid)
	}
	if file.InstanceOf(js.Global().Get("Blob")) {
		if limit < int64(file.Get("size").Float()) {
			return pageProgramsRefusal(requestJson, sidecarworker.CodeTooLarge)
		}
		reader := newPageBlobReader(file)
		defer reader.Close()
		return programs.host.HandleImportJson(ctx, requestJson, reader)
	}
	if !file.InstanceOf(js.Global().Get("Uint8Array")) && !file.InstanceOf(js.Global().Get("ArrayBuffer")) {
		return pageProgramsRefusal(requestJson, sidecarworker.CodeInvalid)
	}
	if limit < int64(file.Get("byteLength").Float()) {
		return pageProgramsRefusal(requestJson, sidecarworker.CodeTooLarge)
	}
	data, ok := bytesFromJs(file)
	if !ok {
		return pageProgramsRefusal(requestJson, sidecarworker.CodeInvalid)
	}
	return programs.host.HandleImportJson(ctx, requestJson, &pageBytesReader{data: data})
}

// programExport: the reply's JSON and, where it is ok, the archive as a Blob of the .agentx media type; null otherwise.
func (self *pageWorker) programExport(ctx context.Context, requestJson []byte) ([]byte, js.Value) {
	programs := self.programs()
	if programs == nil {
		return pageProgramsRefusal(requestJson, sidecarworker.CodeUnavailable), js.Null()
	}
	reply, archive := programs.host.HandleExportJson(ctx, requestJson)
	if archive == nil {
		return reply, js.Null()
	}
	parts := js.Global().Get("Array").New(bytesToJs(archive))
	options := js.ValueOf(map[string]any{"type": sidecar.AgentxMediaType})
	return reply, js.Global().Get("Blob").New(parts, options)
}

// A byte slice read once.
type pageBytesReader struct {
	data []byte
}

// The next bytes.
func (self *pageBytesReader) Read(p []byte) (int, error) {
	if len(self.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, self.data)
	self.data = self.data[n:]
	return n, nil
}

// A dropped Blob's bytes, pulled from its stream one chunk at a time as the reader asks, so a reader that stops pulls
// nothing more. From a goroutine, never a callback (async_js.go).
type pageBlobReader struct {
	stream  js.Value
	pending []byte
	done    bool
	err     error
}

// The Blob's stream's reader, nothing pulled yet.
func newPageBlobReader(blob js.Value) *pageBlobReader {
	return &pageBlobReader{stream: blob.Call("stream").Call("getReader")}
}

// The browser's chunk is not bytes.
var errPageBlobChunk = errors.New("a dropped file's chunk is not bytes")

// The next bytes, pulling a chunk where none is pending.
func (self *pageBlobReader) Read(p []byte) (int, error) {
	for len(self.pending) == 0 {
		if self.err != nil {
			return 0, self.err
		}
		if self.done {
			return 0, io.EOF
		}
		result, err := awaitPromise(self.stream.Call("read"))
		if err != nil {
			self.err = err
			return 0, err
		}
		if result.Get("done").Bool() {
			self.done = true
			continue
		}
		chunk, ok := bytesFromJs(result.Get("value"))
		if !ok {
			self.err = errPageBlobChunk
			return 0, self.err
		}
		self.pending = chunk
	}
	n := copy(p, self.pending)
	self.pending = self.pending[n:]
	return n, nil
}

// Cancels the stream where the reader stopped before its end, so the browser reads no more of the file.
func (self *pageBlobReader) Close() {
	if !self.done {
		self.done = true
		self.stream.Call("cancel")
	}
	self.pending = nil
}
