//go:build !ios_extension && (!js || sidecar_page)

// The web engines that phones and ur.io build and run Go apps in (sidecar DESIGN-COMPUTE.md section 58, CO-194). An iPhone
// app may not make machine code and Android has no wazero that does, so the system's web engine runs the compiler, the
// linker and the Go app, each in a hidden web view that the app opens for it (GoAppEngineHost). On ur.io it is a frame that
// belongs to no origin, beside the page Worker that this file then runs in. The app holds the web view or the frame alone.
// The page in it is ours, goapp/engine.html, and speaks by messages (goapp/worker.mjs lists them), which only this file
// reads.
//
// An engine does one thing at a time: a program of the toolchain (runTool), any number after one another, or one Go app
// (runApp). Both take a context, and ending it ends the program at once, whatever it is doing: the page is asked, and where
// it doesn't answer, the engine is closed.
package sdk

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/sidecar"
)

// The version of the messages that this file speaks.
const goAppEngineVersion = 2

// How long a stopped engine has to say so before it is closed. The page answers at once, since nothing runs on its thread.
const goAppStopTimeout = 900 * time.Millisecond

// What the app gives the sdk for Go apps: hidden web views.
type GoAppEngineHost interface {
	// Whether the app came with the Go toolchain, or can find out as ur.io does. Asked once. An app without it runs Go apps
	// and builds none.
	HasGoToolchain() bool
	// Opens a hidden web view with an empty store of its own, loads page and nothing else in it, and passes messages on.
	// Returns at once; messages sent before the page is ready wait for it. Only an engine opened to build, with toolchain
	// set, answers the page's own requests for the toolchain's files (goapp/worker.mjs, want). On ur.io page is empty: the
	// site serves it.
	OpenGoAppEngine(page []byte, toolchain bool, listener GoAppEngineListener) GoAppEngine
}

// One open web view. Any thread; both return at once.
type GoAppEngine interface {
	// Passes one message to the page, in order. The app copies it before it returns.
	Send(message []byte)
	// Ends the web view and whatever runs in it.
	Close()
}

// What the app tells the sdk of one engine: the page's messages in order, from one thread at a time.
type GoAppEngineListener interface {
	Received(message []byte)
	// Once, last: closed, lost (its process ended, by a crash or for want of memory) or unsupported (the phone's web
	// engine is too old).
	Ended(reason string)
}

// Why an engine is gone.
const (
	goAppEngineClosed      = "closed"
	goAppEngineLost        = "lost"
	goAppEngineUnsupported = "unsupported"
	// closed here, with a program that was stopped
	goAppEngineStopped = "stopped"
)

var (
	errGoAppEngineLost        = errors.New("the web engine ended")
	errGoAppEngineStopped     = fmt.Errorf("%w with the program that was stopped", errGoAppEngineLost)
	errGoAppEngineUnsupported = errors.New("this device's web engine is too old for Go apps")
	errGoAppToolsGone         = errors.New("the Go tools aren't in this browser. Build again to download them")
)

// The JSON head of a message, either way. The bytes follow it.
type goAppMessageHead struct {
	Type    string `json:"type"`
	Version int    `json:"version,omitempty"`
	Run     *int   `json:"run,omitempty"`

	// tool and start
	Module             string          `json:"module,omitempty"`
	Args               []string        `json:"args,omitempty"`
	Environment        []string        `json:"environment,omitempty"`
	Files              []goAppFileHead `json:"files,omitempty"`
	Areas              json.RawMessage `json:"areas,omitempty"`
	PipeAreas          []string        `json:"pipeAreas,omitempty"`
	MaxMemoryByteCount int64           `json:"maxMemoryByteCount,omitempty"`
	MaxFileByteCount   int64           `json:"maxFileByteCount,omitempty"`

	// a tool's outputs: paths out, files back
	Outputs json.RawMessage `json:"outputs,omitempty"`

	// ready and loaded: what is to be downloaded of the toolchain, and what of it has come
	ToolsByteCount int64 `json:"toolsByteCount,omitempty"`
	DoneByteCount  int64 `json:"doneByteCount,omitempty"`
	ByteCount      int64 `json:"byteCount,omitempty"`
	MaxByteCount   int64 `json:"maxByteCount,omitempty"`

	// output, 1 or 2; and open, one of the pipe's
	Stream           uint32 `json:"stream,omitempty"`
	DroppedByteCount int64  `json:"droppedByteCount,omitempty"`

	// open, and call and answer
	Area string `json:"area,omitempty"`
	Name string `json:"name,omitempty"`
	Id   uint32 `json:"id,omitempty"`

	// ended has a word here where a refusal has one, and a number where the program exited; answer has a number
	Code    json.RawMessage   `json:"code,omitempty"`
	Reason  string            `json:"reason,omitempty"`
	Message string            `json:"message,omitempty"`
	Stats   *goAppEngineStats `json:"stats,omitempty"`
}

type goAppFileHead struct {
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`
	ByteCount *int   `json:"byteCount,omitempty"`
	Missing   bool   `json:"missing,omitempty"`
}

// What a program took, as its engine measured it.
type goAppEngineStats struct {
	// until its file and all it was given were there and compiled
	LoadMillis int64 `json:"loadMillis"`
	RunMillis  int64 `json:"runMillis"`
	// the most memory it had, since wasm never gives any back
	MemoryByteCount int64 `json:"memoryByteCount"`
	FileByteCount   int64 `json:"fileByteCount"`
}

// What ur.io's page says instead of a size (its goAppEngines.js).
const (
	// this site serves no toolchain
	goAppToolsNone = -1
	// its list couldn't be read now
	goAppToolsUnknown = -2
)

// Four bytes of the head's length, the head, the bytes (goapp/message.mjs).
func encodeGoAppMessage(head *goAppMessageHead, content []byte) ([]byte, error) {
	headBytes, err := json.Marshal(head)
	if err != nil {
		return nil, err
	}
	message := make([]byte, 0, 4+len(headBytes)+len(content))
	message = binary.LittleEndian.AppendUint32(message, uint32(len(headBytes)))
	message = append(message, headBytes...)
	return append(message, content...), nil
}

func decodeGoAppMessage(message []byte) (*goAppMessageHead, []byte, error) {
	if len(message) < 4 {
		return nil, nil, errors.New("a message without a head")
	}
	headByteCount := binary.LittleEndian.Uint32(message)
	if uint64(len(message)-4) < uint64(headByteCount) {
		return nil, nil, errors.New("a message with a part of a head")
	}
	head := &goAppMessageHead{}
	if err := json.Unmarshal(message[4:4+headByteCount], head); err != nil {
		return nil, nil, err
	}
	return head, message[4+headByteCount:], nil
}

type goAppEngineMessage struct {
	head    *goAppMessageHead
	content []byte
}

// One program of the toolchain, run once.
type goAppTool struct {
	// a file of the toolchain
	module      string
	args        []string
	environment []string
	files       []goAppToolFile
	// the paths to bring back
	outputs []string
	// both zero for the engine's own limits
	maxMemoryByteCount int64
	maxFileByteCount   int64
}

// A file that a tool finds at path: the toolchain's file of that name, which the engine gets by itself, or content.
type goAppToolFile struct {
	path    string
	name    string
	content []byte
}

type goAppToolResult struct {
	exitCode int
	stdout   []byte
	stderr   []byte
	// by path; a path the tool wrote nothing to is left out
	outputs map[string][]byte
	stats   goAppEngineStats
}

// One Go app's run.
type goAppRun struct {
	file []byte
	// instead of file, one of the toolchain's, in an engine that was opened to build
	module string
	args   []string
	// the areas that the file may open a stream to, each an import module, and the app's end of its pipe. The file's import
	// list has to lie within them. goapp/pipe.mjs holds the file to the pipe's rules
	pipeAreas []string
	pipe      sidecar.GoAppPipe
	// instead of those, for ur.io's driver: import modules with their functions' names, which make calls
	areas              map[string][]string
	maxMemoryByteCount int64
	maxFileByteCount   int64

	// all three on the run's own goroutine, so they return quickly. The areas that the file's import list names, before it
	// runs; what it prints; and a call, whose answer is given later, once, from any goroutine
	started func(areas []string)
	output  func(stream int, content []byte, droppedByteCount int64)
	call    func(area string, name string, request []byte, answer func(code int32, response []byte))
}

// How a Go app ended: exited with exitCode, or failed, refused or deadlock, with what the engine says of it.
type goAppEnd struct {
	reason   string
	exitCode int
	// refused: a word for why, unknown_import for a file that needs a newer app
	code    string
	message string
	stats   goAppEngineStats
}

// One engine, held by one user at a time.
type goAppWebEngine struct {
	engine GoAppEngine
	// the page's messages, in order; read by the one run there is, or dropped once the engine has ended
	messages chan goAppEngineMessage
	ended    chan struct{}

	// one run at a time
	runLock sync.Mutex
	runId   int

	stateLock sync.Mutex
	endReason string
	// what is still to be downloaded of the toolchain, since the page said that it is ready
	missingToolsByteCount int64
}

// The app's side of an engine, a type of its own so that goAppWebEngine exports nothing to the apps.
type goAppEngineListener struct {
	engine *goAppWebEngine
}

func (self *goAppEngineListener) Received(message []byte) {
	// the binding's bytes are only good during the call
	head, content, err := decodeGoAppMessage(bytes.Clone(message))
	if err != nil {
		// our own page wrote it, so this is a fault of ours: the run that waits ends with the engine
		self.engine.end(goAppEngineLost)
		return
	}
	select {
	case self.engine.messages <- goAppEngineMessage{head: head, content: content}:
	case <-self.engine.ended:
	}
}

func (self *goAppEngineListener) Ended(reason string) {
	self.engine.end(reason)
}

func openGoAppWebEngine(host GoAppEngineHost, toolchain bool) *goAppWebEngine {
	engine := &goAppWebEngine{
		messages:              make(chan goAppEngineMessage, 64),
		ended:                 make(chan struct{}),
		missingToolsByteCount: goAppToolsUnknown,
	}
	engine.engine = host.OpenGoAppEngine(slices.Clone(goAppEnginePage), toolchain, &goAppEngineListener{engine: engine})
	return engine
}

func (self *goAppWebEngine) end(reason string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.endReason == "" {
		self.endReason = reason
		close(self.ended)
	}
}

func (self *goAppWebEngine) hasEnded() bool {
	select {
	case <-self.ended:
		return true
	default:
		return false
	}
}

func (self *goAppWebEngine) isUnsupported() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.endReason == goAppEngineUnsupported
}

func (self *goAppWebEngine) close() {
	self.end(goAppEngineClosed)
	self.engine.Close()
}

func (self *goAppWebEngine) endError() error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	switch self.endReason {
	case goAppEngineStopped:
		return errGoAppEngineStopped
	case goAppEngineUnsupported:
		return errGoAppEngineUnsupported
	default:
		return errGoAppEngineLost
	}
}

func (self *goAppWebEngine) send(head *goAppMessageHead, content []byte) error {
	message, err := encodeGoAppMessage(head, content)
	if err != nil {
		return err
	}
	self.engine.Send(message)
	return nil
}

// Sends a run's first message and reads the page's until the run has ended, handing each other one to handle. When ctx ends
// first, the program is stopped and the engine closed, and its error is the cause. Holds runLock.
func (self *goAppWebEngine) run(ctx context.Context, head *goAppMessageHead, content []byte, handle func(message goAppEngineMessage)) (goAppEngineMessage, error) {
	self.runId += 1
	runId := self.runId
	head.Run = &runId
	if err := self.send(head, content); err != nil {
		return goAppEngineMessage{}, err
	}
	done := ctx.Done()
	var stopTimeout <-chan time.Time
	for {
		select {
		case message := <-self.messages:
			switch {
			case message.head.Type == "ready":
				if message.head.Version != goAppEngineVersion {
					return goAppEngineMessage{}, fmt.Errorf("the engine's page has version %d", message.head.Version)
				}
				self.setToolsByteCount(message.head.ToolsByteCount)
			case message.head.Run == nil || *message.head.Run != runId:
				// of an earlier run
			case message.head.Type == "ended":
				if done == nil {
					// WebKit answers a stop and lets the program run on, with its memory, until its page is gone
					self.end(goAppEngineStopped)
					self.close()
					return goAppEngineMessage{}, context.Cause(ctx)
				}
				return message, nil
			case done != nil:
				handle(message)
			}
		case <-done:
			done = nil
			if err := self.send(&goAppMessageHead{Type: "stop"}, nil); err != nil {
				return goAppEngineMessage{}, err
			}
			timer := time.NewTimer(goAppStopTimeout)
			defer timer.Stop()
			stopTimeout = timer.C
		case <-stopTimeout:
			self.end(goAppEngineStopped)
			self.close()
			return goAppEngineMessage{}, context.Cause(ctx)
		case <-self.ended:
			if done == nil {
				return goAppEngineMessage{}, context.Cause(ctx)
			}
			return goAppEngineMessage{}, self.endError()
		}
	}
}

// Runs one program of the toolchain to its end. An exit code other than zero is a result; an error is a program that did
// not get to its own end.
func (self *goAppWebEngine) runTool(ctx context.Context, tool *goAppTool) (*goAppToolResult, error) {
	self.runLock.Lock()
	defer self.runLock.Unlock()
	outputs, err := json.Marshal(tool.outputs)
	if err != nil {
		return nil, err
	}
	head := &goAppMessageHead{
		Type:               "tool",
		Module:             tool.module,
		Args:               tool.args,
		Environment:        tool.environment,
		Outputs:            outputs,
		MaxMemoryByteCount: tool.maxMemoryByteCount,
		MaxFileByteCount:   tool.maxFileByteCount,
	}
	content := []byte{}
	for _, file := range tool.files {
		fileHead := goAppFileHead{Path: file.path, Name: file.name}
		if file.name == "" {
			byteCount := len(file.content)
			fileHead.ByteCount = &byteCount
			content = append(content, file.content...)
		}
		head.Files = append(head.Files, fileHead)
	}
	result := &goAppToolResult{outputs: map[string][]byte{}}
	ended, err := self.run(ctx, head, content, func(message goAppEngineMessage) {
		if message.head.Type != "output" {
			return
		}
		if message.head.Stream == 2 {
			result.stderr = append(result.stderr, message.content...)
		} else {
			result.stdout = append(result.stdout, message.content...)
		}
	})
	if err != nil {
		return nil, err
	}
	end, err := goAppEndOf(ended.head)
	if err != nil {
		return nil, err
	}
	if end.reason != "exited" {
		return nil, fmt.Errorf("%s %s: %s", tool.module, end.reason, cmp.Or(end.message, end.code))
	}
	result.exitCode = end.exitCode
	result.stats = end.stats
	outputHeads := []goAppFileHead{}
	if err := json.Unmarshal(ended.head.Outputs, &outputHeads); err != nil {
		return nil, err
	}
	rest := ended.content
	for _, outputHead := range outputHeads {
		if outputHead.Missing || outputHead.ByteCount == nil {
			continue
		}
		if *outputHead.ByteCount < 0 || len(rest) < *outputHead.ByteCount {
			return nil, errors.New("a tool's output is cut off")
		}
		result.outputs[outputHead.Path] = rest[:*outputHead.ByteCount]
		rest = rest[*outputHead.ByteCount:]
	}
	return result, nil
}

// What is still to be downloaded of the toolchain before anything builds, in bytes as they are sent: none on a phone, which
// has it in the app, and none on ur.io once the browser has it. Or goAppToolsNone or goAppToolsUnknown, which it also is
// before the first run or read.
func (self *goAppWebEngine) toolsByteCount() int64 {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.missingToolsByteCount
}

func (self *goAppWebEngine) setToolsByteCount(byteCount int64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.missingToolsByteCount = byteCount
}

// Downloads all of that, or nothing where it is more than maxByteCount, which is what the person was told: then the error is
// errGoAppToolsGone, and toolsByteCount the real size. progress, which may be nil, is told on this goroutine as files come.
func (self *goAppWebEngine) loadTools(ctx context.Context, maxByteCount int64, progress func(doneByteCount int64, byteCount int64)) error {
	self.runLock.Lock()
	defer self.runLock.Unlock()
	refused := false
	ended, err := self.run(ctx, &goAppMessageHead{Type: "load", MaxByteCount: maxByteCount}, nil, func(message goAppEngineMessage) {
		if message.head.Type != "loaded" {
			return
		}
		refused = maxByteCount < message.head.ByteCount
		self.setToolsByteCount(message.head.ByteCount - message.head.DoneByteCount)
		if progress != nil {
			progress(message.head.DoneByteCount, message.head.ByteCount)
		}
	})
	if err != nil {
		return err
	}
	end, err := goAppEndOf(ended.head)
	if err != nil {
		return err
	}
	if refused {
		return errGoAppToolsGone
	}
	if end.reason != "exited" {
		return fmt.Errorf("the Go tools didn't download: %s", cmp.Or(end.message, end.code))
	}
	return nil
}

// Reads one file of the toolchain, unpacked: its manifest, which says what else there is.
func (self *goAppWebEngine) readToolchainFile(ctx context.Context, name string) ([]byte, error) {
	self.runLock.Lock()
	defer self.runLock.Unlock()
	ended, err := self.run(ctx, &goAppMessageHead{Type: "read", Name: name}, nil, func(goAppEngineMessage) {})
	if err != nil {
		return nil, err
	}
	end, err := goAppEndOf(ended.head)
	if err != nil {
		return nil, err
	}
	if end.reason != "exited" {
		return nil, fmt.Errorf("%s: %s", name, cmp.Or(end.message, end.code))
	}
	return ended.content, nil
}

// Runs a Go app until it ends or ctx does.
func (self *goAppWebEngine) runApp(ctx context.Context, app *goAppRun) (*goAppEnd, error) {
	self.runLock.Lock()
	defer self.runLock.Unlock()
	areaPairs := [][2]any{}
	for area, names := range app.areas {
		areaPairs = append(areaPairs, [2]any{area, names})
	}
	areas, err := json.Marshal(areaPairs)
	if err != nil {
		return nil, err
	}
	head := &goAppMessageHead{
		Type:               "start",
		Module:             app.module,
		Args:               app.args,
		Areas:              areas,
		PipeAreas:          app.pipeAreas,
		MaxMemoryByteCount: app.maxMemoryByteCount,
		MaxFileByteCount:   app.maxFileByteCount,
	}
	ended, err := self.run(ctx, head, app.file, func(message goAppEngineMessage) {
		switch message.head.Type {
		case "started":
			names := []string{}
			if json.Unmarshal(message.head.Areas, &names) == nil && app.started != nil {
				app.started(names)
			}
			if app.pipe != nil {
				run := message.head.Run
				app.pipe.Attach(func(frames []byte) {
					if !self.hasEnded() {
						self.send(&goAppMessageHead{Type: "pipe", Run: run}, frames)
					}
				})
			}
		case "output":
			if app.output != nil {
				app.output(int(message.head.Stream), message.content, message.head.DroppedByteCount)
			}
		case "open":
			app.pipe.Open(message.head.Area, message.head.Stream)
		case "pipe":
			app.pipe.Write(message.content)
		case "call":
			self.handOn(app, message)
		}
	})
	if err != nil {
		return nil, err
	}
	return goAppEndOf(ended.head)
}

// Gives the app's handler one call. The engine drops an answer to a call that isn't open or of an earlier run, so one that
// comes late, or twice, does nothing.
func (self *goAppWebEngine) handOn(app *goAppRun, message goAppEngineMessage) {
	run := message.head.Run
	id := message.head.Id
	app.call(message.head.Area, message.head.Name, message.content, func(code int32, response []byte) {
		if self.hasEnded() {
			return
		}
		codeJson, _ := json.Marshal(code)
		self.send(&goAppMessageHead{Type: "answer", Run: run, Id: id, Code: codeJson}, response)
	})
}

func goAppEndOf(head *goAppMessageHead) (*goAppEnd, error) {
	end := &goAppEnd{reason: head.Reason, message: head.Message}
	if head.Stats != nil {
		end.stats = *head.Stats
	}
	switch {
	case head.Reason == "exited":
		if err := json.Unmarshal(head.Code, &end.exitCode); err != nil {
			return nil, err
		}
	case 0 < len(head.Code):
		if err := json.Unmarshal(head.Code, &end.code); err != nil {
			return nil, err
		}
	}
	return end, nil
}
